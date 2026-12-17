import argparse
import asyncio
import inspect
import json
import os
import shutil
import tempfile
import time
import urllib.request

import psutil
from goygram import GoyGram


def peak_rss_mib() -> float:
    mi = psutil.Process(os.getpid()).memory_info()
    peak = getattr(mi, "peak_wset", mi.rss)
    return peak / (1024 * 1024)


def percentile_ms(sorted_s: list[float], p: float) -> float:
    if not sorted_s:
        return 0.0
    idx = int((len(sorted_s) - 1) * p)
    return sorted_s[idx] * 1000.0


def reset_server(base_url: str) -> None:
    req = urllib.request.Request(f"{base_url}/reset", method="POST")
    with urllib.request.urlopen(req, timeout=5) as resp:
        resp.read()


def profile_text(i: int) -> str:
    head = "msg-%06d-" % i
    k = i % 5
    if k == 0:
        return "ok"
    if k == 1:
        return "hello benchmark message"
    if k == 2:
        return head + "x" * 54
    if k == 3:
        return head + "x" * 502
    return head + "x" * 4086


async def _maybe_await(value):
    if inspect.isawaitable(value):
        return await value
    return value


async def run_cold(base_url: str) -> dict:
    c = GoyGram(bot_token="123456:BENCHTOKEN", bot_base=base_url)
    try:
        t0 = time.perf_counter()
        await _maybe_await(c.get_me())
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
        return {
            "library": "goygram 1.0.0 (pip, black box)",
            "cold_getme_ms": elapsed_ms,
            "peak_rss_mib": peak_rss_mib(),
        }
    finally:
        try:
            await _maybe_await(c.close())
        except Exception:
            pass


async def run_botapi(base_url: str) -> dict:
    state_dir = tempfile.mkdtemp(prefix="goygram-bench-")
    c = GoyGram(bot_token="123456:BENCHTOKEN", bot_base=base_url, bot_offset_path=os.path.join(state_dir, "offset"))
    try:
        seq_n = 500
        for i in range(50):
            await _maybe_await(c.send_msg(chat_id=424242, text=profile_text(i)))
        lat_seq: list[float] = []
        t_seq0 = time.perf_counter()
        for i in range(seq_n):
            t0 = time.perf_counter()
            await _maybe_await(c.send_msg(chat_id=424242, text=profile_text(i)))
            lat_seq.append(time.perf_counter() - t0)
        seq_elapsed = time.perf_counter() - t_seq0
        lat_seq.sort()

        conc_workers = 32
        conc_total = 2000
        lat_conc: list[float] = [0.0] * conc_total
        next_idx = 0

        async def worker() -> None:
            nonlocal next_idx
            while True:
                i = next_idx
                if i >= conc_total:
                    return
                next_idx += 1
                t0 = time.perf_counter()
                await _maybe_await(c.send_msg(chat_id=424242, text=profile_text(i)))
                lat_conc[i] = time.perf_counter() - t0

        t_conc0 = time.perf_counter()
        await asyncio.gather(*(worker() for _ in range(conc_workers)))
        conc_elapsed = time.perf_counter() - t_conc0
        lat_conc.sort()

        reset_server(base_url)
        handled = 0

        async def on_msg(message) -> None:
            nonlocal handled
            text = getattr(message, "text", None) or ""
            chat = getattr(message, "chat", None)
            chat_id = getattr(chat, "id", 424242)
            await _maybe_await(c.send_msg(chat_id=chat_id, text=text))
            handled += 1

        c.on_msg(on_msg)
        loop = asyncio.get_running_loop()
        run_task = loop.create_task(_maybe_await(c.run()))
        t_disp0 = time.perf_counter()
        deadline = t_disp0 + 120.0
        while handled < 1000 and time.perf_counter() < deadline:
            await asyncio.sleep(0.01)
        disp_elapsed = time.perf_counter() - t_disp0
        try:
            await _maybe_await(c.stop())
        except Exception:
            pass
        run_task.cancel()

        return {
            "library": "goygram 1.0.0 (pip, black box)",
            "seq_n": seq_n,
            "seq_rps": seq_n / seq_elapsed,
            "seq_p50_ms": percentile_ms(lat_seq, 0.50),
            "seq_p95_ms": percentile_ms(lat_seq, 0.95),
            "seq_p99_ms": percentile_ms(lat_seq, 0.99),
            "conc_workers": conc_workers,
            "conc_n": conc_total,
            "conc_rps": conc_total / conc_elapsed,
            "conc_p50_ms": percentile_ms(lat_conc, 0.50),
            "conc_p95_ms": percentile_ms(lat_conc, 0.95),
            "conc_p99_ms": percentile_ms(lat_conc, 0.99),
            "dispatch_n": handled,
            "dispatch_ms": disp_elapsed * 1000.0,
            "dispatch_mps": (handled / disp_elapsed) if disp_elapsed > 0 else 0.0,
            "peak_rss_mib": peak_rss_mib(),
        }
    finally:
        try:
            await _maybe_await(c.close())
        except Exception:
            pass
        shutil.rmtree(state_dir, ignore_errors=True)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--mode", choices=["botapi", "cold", "netflow"], default="botapi")
    parser.add_argument("--url", required=True)
    args = parser.parse_args()
    if args.mode == "netflow":
        res = asyncio.run(run_netflow(args.url))
    elif args.mode == "cold":
        res = asyncio.run(run_cold(args.url))
    else:
        res = asyncio.run(run_botapi(args.url))
    print(json.dumps(res, indent=2))




async def run_netflow(base_url: str) -> dict:
    state_dir = tempfile.mkdtemp(prefix="goygram-net-")
    burst: list[float] = []
    c = GoyGram(bot_token="123456:BENCHTOKEN", bot_base=base_url, bot_offset_path=os.path.join(state_dir, "offset"))
    await _maybe_await(c.send_msg(chat_id=424242, text="warmup"))
    for i in range(200):
        t0 = time.perf_counter()
        await _maybe_await(c.send_msg(chat_id=424242, text="n%d" % i))
        burst.append((time.perf_counter() - t0) * 1000)
    reconnect: list[float] = []
    for i in range(20):
        cold = GoyGram(bot_token="123456:BENCHTOKEN", bot_base=base_url, bot_offset_path=os.path.join(state_dir, "offset%d" % i))
        t0 = time.perf_counter()
        await _maybe_await(cold.send_msg(chat_id=424242, text="r%d" % i))
        reconnect.append((time.perf_counter() - t0) * 1000)
    t_inf = time.perf_counter()
    await asyncio.gather(*[_maybe_await(c.send_msg(chat_id=424242, text="i%d" % i)) for i in range(32)])
    inflight_ms = (time.perf_counter() - t_inf) * 1000
    burst.sort()
    reconnect.sort()
    return {
        "scenario": "goygram-botapi-net",
        "library": "goygram (pip, black box)",
        "rpc_burst_ms": {"n": 200, "median": burst[100], "p95": burst[189]},
        "reconnect_first_rpc_ms": {"median": reconnect[10]},
        "inflight_batch_ms": {"n": 32, "ms": inflight_ms},
    }


if __name__ == "__main__":
    main()
