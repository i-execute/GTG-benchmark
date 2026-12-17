use std::env;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};

use grammers_crypto::{aes, decrypt_data_v2, encrypt_data_v2, AuthKey};
use grammers_tl_types::{enums, functions, types, Deserializable, Identifiable, Serializable};
use serde_json::json;
use sha2::{Digest, Sha256};
use sysinfo::{Pid, ProcessesToUpdate, System};
use teloxide::prelude::*;
use teloxide::types::ChatId;
use url::Url;

fn current_rss_mib() -> f64 {
    let mut sys = System::new();
    let pid = Pid::from_u32(std::process::id());
    sys.refresh_processes(ProcessesToUpdate::Some(&[pid]), true);
    if let Some(proc) = sys.process(pid) {
        return proc.memory() as f64 / (1024.0 * 1024.0);
    }
    0.0
}

fn percentile_ms(sorted: &[Duration], p: f64) -> f64 {
    if sorted.is_empty() {
        return 0.0;
    }
    let idx = ((sorted.len() - 1) as f64 * p) as usize;
    sorted[idx].as_secs_f64() * 1000.0
}

fn profile_text(i: usize) -> String {
    let head = format!("msg-{:06}-", i);
    match i % 5 {
        0 => "ok".to_string(),
        1 => "hello benchmark message".to_string(),
        2 => head + &"x".repeat(54),
        3 => head + &"x".repeat(502),
        _ => head + &"x".repeat(4086),
    }
}

async fn run_netflow(base_url: &str) -> serde_json::Value {
    let api_url = Url::parse(base_url).unwrap();
    let http = reqwest::Client::builder()
        .pool_max_idle_per_host(128)
        .timeout(Duration::from_secs(15))
        .build()
        .unwrap();
    let bot = Bot::with_client("123456:BENCHTOKEN", http.clone()).set_api_url(api_url.clone());
    bot.get_me().await.unwrap();
    let mut burst = Vec::with_capacity(200);
    for _ in 0..200 {
        let t0 = Instant::now();
        bot.get_me().await.unwrap();
        burst.push(t0.elapsed());
    }
    let mut reconnect = Vec::with_capacity(20);
    for _ in 0..20 {
        let cold_http = reqwest::Client::builder()
            .pool_max_idle_per_host(1)
            .timeout(Duration::from_secs(15))
            .build()
            .unwrap();
        let cold = Bot::with_client("123456:BENCHTOKEN", cold_http).set_api_url(api_url.clone());
        let t0 = Instant::now();
        cold.get_me().await.unwrap();
        reconnect.push(t0.elapsed());
    }
    let t_inf = Instant::now();
    let mut handles = Vec::with_capacity(32);
    for _ in 0..32 {
        let bot = bot.clone();
        handles.push(tokio::spawn(async move { bot.get_me().await.unwrap(); }));
    }
    for handle in handles {
        handle.await.unwrap();
    }
    let inflight_ms = t_inf.elapsed().as_secs_f64() * 1000.0;
    burst.sort();
    reconnect.sort();
    json!({
        "scenario": "teloxide-botapi-net",
        "library": env!("CARGO_PKG_NAME"),
        "rpc_burst_ms": {"n": 200, "median": burst[100].as_secs_f64() * 1000.0, "p95": burst[189].as_secs_f64() * 1000.0},
        "reconnect_first_rpc_ms": {"median": reconnect[10].as_secs_f64() * 1000.0},
        "inflight_batch_ms": {"n": 32, "ms": inflight_ms},
    })
}

async fn run_botapi(base_url: &str, cold: bool) -> serde_json::Value {
    let http = reqwest::Client::builder()
        .pool_max_idle_per_host(128)
        .timeout(Duration::from_secs(15))
        .build()
        .unwrap();
    let api_url = Url::parse(base_url).unwrap();
    let bot = Bot::with_client("123456:BENCHTOKEN", http.clone()).set_api_url(api_url);

    if cold {
        let t0 = Instant::now();
        bot.get_me().await.unwrap();
        return json!({
            "cold_getme_ms": t0.elapsed().as_secs_f64() * 1000.0,
            "current_rss_mib": current_rss_mib(),
        });
    }

    // 1. Sequential sendMessage (50 warmup + 500 timed)
    let seq_n = 500usize;
    for i in 0..50 {
        bot.send_message(ChatId(424242), profile_text(i)).await.unwrap();
    }
    let mut lat_seq = Vec::with_capacity(seq_n);
    let t_seq0 = Instant::now();
    for i in 0..seq_n {
        let t0 = Instant::now();
        bot.send_message(ChatId(424242), profile_text(i)).await.unwrap();
        lat_seq.push(t0.elapsed());
    }
    let seq_elapsed = t_seq0.elapsed();
    lat_seq.sort();

    // 2. Concurrent sendMessage (32 workers, 2000 total)
    let conc_workers = 32usize;
    let conc_total = 2000usize;
    let next_idx = Arc::new(AtomicUsize::new(0));
    let t_conc0 = Instant::now();
    let mut handles = Vec::with_capacity(conc_workers);
    for _ in 0..conc_workers {
        let bot = bot.clone();
        let next_idx = next_idx.clone();
        handles.push(tokio::spawn(async move {
            let mut local = Vec::new();
            loop {
                let i = next_idx.fetch_add(1, Ordering::Relaxed);
                if i >= conc_total {
                    break;
                }
                let t0 = Instant::now();
                bot.send_message(ChatId(424242), profile_text(i)).await.unwrap();
                local.push(t0.elapsed());
            }
            local
        }));
    }
    let mut lat_conc = Vec::with_capacity(conc_total);
    for h in handles {
        lat_conc.extend(h.await.unwrap());
    }
    let conc_elapsed = t_conc0.elapsed();
    lat_conc.sort();

    // 3. End-to-End getUpdates (1000 updates in batches of 100) -> teloxide Update decode & dispatch -> send_message
    let _ = http.post(format!("{}/reset", base_url)).send().await;
    let mut handled = 0usize;
    let mut offset = 0i32;
    let t_disp0 = Instant::now();
    while handled < 1000 {
        let updates = bot
            .get_updates()
            .offset(offset)
            .limit(100)
            .timeout(0)
            .await
            .unwrap();
        if updates.is_empty() {
            break;
        }
        for upd in updates {
            offset = (upd.id.0 as i32) + 1;
            if let teloxide::types::UpdateKind::Message(msg) = upd.kind {
                let text = msg.text().unwrap_or("");
                bot.send_message(msg.chat.id, text).await.unwrap();
                handled += 1;
            }
        }
    }
    let disp_elapsed = t_disp0.elapsed();

    json!({
        "library": "teloxide 0.17.0 (rustc --release)",
        "traffic": "5 text profiles (2B/23B/64B/512B/4096B) cycled per message; input updates carry entities on 2 of 5 profiles; end-to-end echoes input to output",
        "seq_n": seq_n,
        "seq_rps": seq_n as f64 / seq_elapsed.as_secs_f64(),
        "seq_p50_ms": percentile_ms(&lat_seq, 0.50),
        "seq_p95_ms": percentile_ms(&lat_seq, 0.95),
        "seq_p99_ms": percentile_ms(&lat_seq, 0.99),
        "conc_workers": conc_workers,
        "conc_n": conc_total,
        "conc_rps": conc_total as f64 / conc_elapsed.as_secs_f64(),
        "conc_p50_ms": percentile_ms(&lat_conc, 0.50),
        "conc_p95_ms": percentile_ms(&lat_conc, 0.95),
        "conc_p99_ms": percentile_ms(&lat_conc, 0.99),
        "dispatch_n": handled,
        "dispatch_ms": disp_elapsed.as_secs_f64() * 1000.0,
        "dispatch_mps": handled as f64 / disp_elapsed.as_secs_f64(),
        "current_rss_mib": current_rss_mib(),
    })
}

fn make_server_packet(plain: &[u8], key: &AuthKey) -> Vec<u8> {
    // MTProto 2.0 server->client (x = 8) so grammers_crypto::decrypt_data_v2 validates and decrypts it.
    let raw_key = key.to_bytes();
    let x = 8usize;
    let mut h = Sha256::new();
    h.update(&raw_key[88 + x..88 + x + 32]);
    h.update(plain);
    let msg_key_large = h.finalize();
    let mut msg_key = [0u8; 16];
    msg_key.copy_from_slice(&msg_key_large[8..24]);

    let mut ha = Sha256::new();
    ha.update(msg_key);
    ha.update(&raw_key[x..x + 36]);
    let sha_a = ha.finalize();

    let mut hb = Sha256::new();
    hb.update(&raw_key[40 + x..40 + x + 36]);
    hb.update(msg_key);
    let sha_b = hb.finalize();

    let mut aes_key = [0u8; 32];
    aes_key[..8].copy_from_slice(&sha_a[..8]);
    aes_key[8..24].copy_from_slice(&sha_b[8..24]);
    aes_key[24..32].copy_from_slice(&sha_a[24..32]);

    let mut aes_iv = [0u8; 32];
    aes_iv[..8].copy_from_slice(&sha_b[..8]);
    aes_iv[8..24].copy_from_slice(&sha_a[8..24]);
    aes_iv[24..32].copy_from_slice(&sha_b[24..32]);

    let mut out = Vec::with_capacity(24 + plain.len());
    out.extend_from_slice(&key.key_id());
    out.extend_from_slice(&msg_key);
    out.extend_from_slice(plain);
    aes::ige_encrypt(&mut out[24..], &aes_key, &aes_iv);
    out
}

fn pad_mtproto(plain_len: usize) -> usize {
    let rem = (plain_len + 12) % 16;
    12 + ((16 - rem) % 16)
}

fn bench_mtproto_crypto(key: &AuthKey, payload_size: usize, iters: usize) -> serde_json::Value {
    let base_len = 32 + payload_size;
    let total_plain = base_len + pad_mtproto(base_len);
    let mut template_plain = vec![0x5Au8; total_plain];
    for (i, b) in template_plain[..base_len].iter_mut().enumerate() {
        *b = (i as u8).wrapping_mul(31).wrapping_add(7);
    }
    let server_pkt = make_server_packet(&template_plain, key);

    let mut enc_buf = vec![0u8; total_plain];
    let mut dec_buf = vec![0u8; server_pkt.len()];

    // Warmup
    for _ in 0..10 {
        enc_buf.copy_from_slice(&template_plain);
        let _mk = encrypt_data_v2(&mut enc_buf, key);
        dec_buf.copy_from_slice(&server_pkt);
        let _pt = decrypt_data_v2(&mut dec_buf, key).unwrap();
    }
    let t0 = Instant::now();
    for _ in 0..iters {
        enc_buf.copy_from_slice(&template_plain);
        let _mk = encrypt_data_v2(&mut enc_buf, key);
        dec_buf.copy_from_slice(&server_pkt);
        let _pt = decrypt_data_v2(&mut dec_buf, key).unwrap();
    }
    let elapsed = t0.elapsed();
    json!({
        "payload_bytes": payload_size,
        "iters": iters,
        "ops_per_sec": iters as f64 / elapsed.as_secs_f64(),
        "us_per_op": (elapsed.as_secs_f64() / iters as f64) * 1e6,
        "mb_per_sec": (iters as f64 * payload_size as f64) / elapsed.as_secs_f64() / (1024.0 * 1024.0),
    })
}

fn run_mtproto() -> serde_json::Value {
    let mut key_bytes = [0u8; 256];
    rand::RngCore::fill_bytes(&mut rand::thread_rng(), &mut key_bytes);
    let key = AuthKey::from_bytes(key_bytes);

    let c64 = bench_mtproto_crypto(&key, 64, 20_000);
    let c4k = bench_mtproto_crypto(&key, 4096, 10_000);
    let c512k = bench_mtproto_crypto(&key, 512 * 1024, 200);

    // TL encode + decode: messages.sendMessage
    let send_req = functions::messages::SendMessage {
        no_webpage: false,
        silent: false,
        background: false,
        clear_draft: false,
        noforwards: false,
        update_stickersets_order: false,
        invert_media: false,
        allow_paid_floodskip: false,
        peer: enums::InputPeer::User(types::InputPeerUser {
            user_id: 123456789,
            access_hash: 987654321012345,
        }),
        reply_to: None,
        message: "Hello Telegram benchmark message!".to_string(),
        random_id: 42424242,
        reply_markup: None,
        entities: None,
        schedule_date: None,
        schedule_repeat_period: None,
        send_as: None,
        quick_reply_shortcut: None,
        effect: None,
        allow_paid_stars: None,
        suggested_post: None,
        rich_message: None,
    };

    for _ in 0..100 {
        let bytes = send_req.to_bytes();
        assert_eq!(u32::from_le_bytes(bytes[..4].try_into().unwrap()), functions::messages::SendMessage::CONSTRUCTOR_ID);
        let _ = functions::messages::SendMessage::from_bytes(&bytes[4..]).unwrap();
    }
    let tl_send_n = 50_000usize;
    let t0 = Instant::now();
    for _ in 0..tl_send_n {
        let bytes = send_req.to_bytes();
        assert_eq!(u32::from_le_bytes(bytes[..4].try_into().unwrap()), functions::messages::SendMessage::CONSTRUCTOR_ID);
        let _ = functions::messages::SendMessage::from_bytes(&bytes[4..]).unwrap();
    }
    let tl_send_elapsed = t0.elapsed();

    // TL encode + decode: upload.saveBigFilePart (512 KiB)
    let part_req = functions::upload::SaveBigFilePart {
        file_id: 777777777,
        file_part: 0,
        file_total_parts: 10,
        bytes: vec![0xABu8; 512 * 1024],
    };
    let tl_part_n = 2_000usize;
    let t0 = Instant::now();
    for _ in 0..tl_part_n {
        let bytes = part_req.to_bytes();
        assert_eq!(u32::from_le_bytes(bytes[..4].try_into().unwrap()), functions::upload::SaveBigFilePart::CONSTRUCTOR_ID);
        let _ = functions::upload::SaveBigFilePart::from_bytes(&bytes[4..]).unwrap();
    }
    let tl_part_elapsed = t0.elapsed();

    // Full MTProto 2.0 wire pipeline: TL encode -> encrypt_data_v2 + decrypt_data_v2 -> TL decode
    let sample_body = send_req.to_bytes();
    let sample_base = 32 + sample_body.len();
    let sample_total = sample_base + pad_mtproto(sample_base);
    let mut sample_plain = vec![0x5Au8; sample_total];
    sample_plain[28..32].copy_from_slice(&(sample_body.len() as u32).to_le_bytes());
    sample_plain[32..32 + sample_body.len()].copy_from_slice(&sample_body);
    let server_wire_pkt = make_server_packet(&sample_plain, &key);

    let pipe_n = 20_000usize;
    let mut inner = vec![0u8; sample_total];
    let mut dec_wire = vec![0u8; server_wire_pkt.len()];
    let t0 = Instant::now();
    for i in 0..pipe_n {
        let body = send_req.to_bytes();
        inner[..16].fill(0);
        inner[16..24].copy_from_slice(&(((i as u64) + 1) << 32).to_le_bytes());
        inner[24..28].copy_from_slice(&((2 * (i as u32) + 1)).to_le_bytes());
        inner[28..32].copy_from_slice(&(body.len() as u32).to_le_bytes());
        inner[32..32 + body.len()].copy_from_slice(&body);
        let _mk = encrypt_data_v2(&mut inner, &key);
        dec_wire.copy_from_slice(&server_wire_pkt);
        let pt = decrypt_data_v2(&mut dec_wire, &key).unwrap();
        let body_len = u32::from_le_bytes(pt[28..32].try_into().unwrap()) as usize;
        let payload = &pt[32..32 + body_len];
        assert_eq!(u32::from_le_bytes(payload[..4].try_into().unwrap()), functions::messages::SendMessage::CONSTRUCTOR_ID);
        let _ = functions::messages::SendMessage::from_bytes(&payload[4..]).unwrap();
    }
    let pipe_elapsed = t0.elapsed();

    json!({
        "library": "grammers 0.12.0 (rustc --release)",
        "auth_key": "fresh random 256-byte key per run (rand)",
        "crypto_64b": c64,
        "crypto_4kib": c4k,
        "crypto_512kib": c512k,
        "tl_send_ops": tl_send_n as f64 / tl_send_elapsed.as_secs_f64(),
        "tl_send_us": (tl_send_elapsed.as_secs_f64() / tl_send_n as f64) * 1e6,
        "tl_512kib_ops": tl_part_n as f64 / tl_part_elapsed.as_secs_f64(),
        "tl_512kib_mbps": (tl_part_n as f64 * 512.0 / 1024.0) / tl_part_elapsed.as_secs_f64(),
        "full_pipeline_ops": pipe_n as f64 / pipe_elapsed.as_secs_f64(),
        "full_pipeline_us": (pipe_elapsed.as_secs_f64() / pipe_n as f64) * 1e6,
        "current_rss_mib": current_rss_mib(),
    })
}

#[tokio::main]
async fn main() {
    let args: Vec<String> = env::args().collect();
    let mut mode = "botapi".to_string();
    let mut url = String::new();
    let mut i = 1;
    while i < args.len() {
        match args[i].as_str() {
            "--mode" if i + 1 < args.len() => {
                mode = args[i + 1].clone();
                i += 2;
            }
            "--url" if i + 1 < args.len() => {
                url = args[i + 1].clone();
                i += 2;
            }
            _ => i += 1,
        }
    }
    let out = match mode.as_str() {
        "botapi" => run_botapi(&url, false).await,
        "netflow" => {
            let out = run_netflow(&url).await;
            println!("{}", serde_json::to_string_pretty(&out).unwrap());
            return;
        }
        "cold" => run_botapi(&url, true).await,
        "mtproto" => run_mtproto(),
        _ => panic!("unknown mode: {}", mode),
    };
    println!("{}", serde_json::to_string_pretty(&out).unwrap());
}
