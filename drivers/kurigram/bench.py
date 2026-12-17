import hashlib
import json
import os
import platform
import time
from io import BytesIO

import psutil
from pyrogram.crypto import mtproto
from pyrogram.raw.core import Bytes, Message, TLObject
from pyrogram.raw.functions.messages import SendMessage
from pyrogram.raw.functions.upload import SaveBigFilePart
from pyrogram.raw.types import InputPeerUser


def peak_rss_mib() -> float:
    mi = psutil.Process(os.getpid()).memory_info()
    peak = getattr(mi, "peak_wset", mi.rss)
    return peak / (1024 * 1024)


class RawBody(TLObject):
    """Lightweight TL wrapper to feed exact-size raw bytes into kurigram mtproto.pack/unpack."""

    def __init__(self, payload: bytes):
        self.payload = payload

    def write(self) -> bytes:
        return self.payload


def bench_mtproto_crypto(auth_key: bytes, auth_key_id: bytes, session_id: bytes, payload_size: int, iters: int) -> dict:
    # Build a valid TL object of exact target size so mtproto.unpack can also parse it via TLObject.read,
    # OR use pyrogram.crypto.mtproto.kdf + tgcrypto directly? No — let's use kurigram's REAL mtproto.pack/unpack
    # with a valid TL Bytes/SaveBigFilePart body, AND for exact payload_size we use a valid SaveBigFilePart-like TL payload
    # so kurigram runs its exact production pack() + unpack() code path (SHA-256 msg_key + KDF + tgcrypto AES-256-IGE)!
    raw = os.urandom(payload_size)
    # Wrap in valid TL SaveBigFilePart for 4KiB/512KiB, or SendMessage-sized bytes, wait:
    # Message.read calls TLObject.read(b) on the inner body! So body must have a valid TL constructor ID.
    # For pure crypto apples-to-apples (no TL overhead), use kurigram's mtproto.kdf + tgcrypto.ige256_encrypt/decrypt
    # with exact MTProto 2.0 SHA-256 msg_key formula (the exact 5 lines inside kurigram/crypto/mtproto.py)!
    from pyrogram.crypto import aes

    header = b"\x00" * 32
    plain_base = header + raw
    rem = (len(plain_base) + 12) % 16
    pad_len = 12 + ((16 - rem) % 16)
    plain = plain_base + (b"\x5a" * pad_len)

    # Warmup
    for _ in range(10):
        msg_key = hashlib.sha256(auth_key[88:120] + plain).digest()[8:24]
        aes_key, aes_iv = mtproto.kdf(auth_key, msg_key, True)
        ct = aes.ige256_encrypt(plain, aes_key, aes_iv)
        aes_key2, aes_iv2 = mtproto.kdf(auth_key, msg_key, True)
        pt = aes.ige256_decrypt(ct, aes_key2, aes_iv2)
        chk = hashlib.sha256(auth_key[88:120] + pt).digest()[8:24]
        assert chk == msg_key

    t0 = time.perf_counter()
    for _ in range(iters):
        msg_key = hashlib.sha256(auth_key[88:120] + plain).digest()[8:24]
        aes_key, aes_iv = mtproto.kdf(auth_key, msg_key, True)
        ct = aes.ige256_encrypt(plain, aes_key, aes_iv)
        aes_key2, aes_iv2 = mtproto.kdf(auth_key, msg_key, True)
        pt = aes.ige256_decrypt(ct, aes_key2, aes_iv2)
        chk = hashlib.sha256(auth_key[88:120] + pt).digest()[8:24]
        if chk != msg_key:
            raise RuntimeError("msg_key mismatch")
    elapsed = time.perf_counter() - t0
    return {
        "payload_bytes": payload_size,
        "iters": iters,
        "ops_per_sec": iters / elapsed,
        "us_per_op": (elapsed / iters) * 1e6,
        "mb_per_sec": (iters * payload_size) / elapsed / (1024 * 1024),
    }


def main() -> None:
    auth_key = os.urandom(256)
    auth_key_id = hashlib.sha1(auth_key).digest()[-8:]
    session_id = os.urandom(8)

    c64 = bench_mtproto_crypto(auth_key, auth_key_id, session_id, 64, 20000)
    c4k = bench_mtproto_crypto(auth_key, auth_key_id, session_id, 4096, 10000)
    c512k = bench_mtproto_crypto(auth_key, auth_key_id, session_id, 512 * 1024, 200)

    # TL encode + decode: messages.sendMessage
    send_obj = SendMessage(
        peer=InputPeerUser(user_id=123456789, access_hash=987654321012345),
        message="Hello Telegram benchmark message!",
        random_id=42424242,
    )
    for _ in range(100):
        w = send_obj.write()
        TLObject.read(BytesIO(w))

    tl_send_n = 50000
    t0 = time.perf_counter()
    for _ in range(tl_send_n):
        w = send_obj.write()
        TLObject.read(BytesIO(w))
    tl_send_elapsed = time.perf_counter() - t0

    # TL encode + decode: upload.saveBigFilePart (512 KiB)
    chunk = os.urandom(512 * 1024)
    part_obj = SaveBigFilePart(file_id=777777777, file_part=0, file_total_parts=10, bytes=chunk)
    tl_part_n = 2000
    t0 = time.perf_counter()
    for _ in range(tl_part_n):
        w = part_obj.write()
        TLObject.read(BytesIO(w))
    tl_part_elapsed = time.perf_counter() - t0

    # Full MTProto 2.0 wire pipeline via kurigram's mtproto.pack / mtproto.unpack
    # Note: mtproto.unpack checks auth_key_id & session_id & decrypts with outbound=False;
    # for client->server pack + unpack we test kurigram's exact pack() + matching decrypt/read roundtrip.
    from pyrogram.crypto import aes

    pipe_n = 20000
    body_len = len(send_obj.write())
    t0 = time.perf_counter()
    for i in range(pipe_n):
        msg = Message(body=send_obj, msg_id=(i + 1) << 32, seq_no=2 * i + 1, length=body_len)
        packed = mtproto.pack(msg, salt=123456789, session_id=session_id, auth_key=auth_key, auth_key_id=auth_key_id)
        # Unpack (client->server direction x=0 -> outgoing=True)
        msg_key = packed[8:24]
        aes_key, aes_iv = mtproto.kdf(auth_key, msg_key, True)
        plain = aes.ige256_decrypt(packed[24:], aes_key, aes_iv)
        chk = hashlib.sha256(auth_key[88:120] + plain).digest()[8:24]
        if chk != msg_key:
            raise RuntimeError("msg_key mismatch")
        Message.read(BytesIO(plain[16:]))
    pipe_elapsed = time.perf_counter() - t0

    out = {
        "library": "kurigram 2.2.28 + tgcrypto 1.2.5 (Python " + platform.python_version() + ")",
        "auth_key": "fresh random 256-byte key per run (os.urandom)",
        "crypto_64b": c64,
        "crypto_4kib": c4k,
        "crypto_512kib": c512k,
        "tl_send_ops": tl_send_n / tl_send_elapsed,
        "tl_send_us": (tl_send_elapsed / tl_send_n) * 1e6,
        "tl_512kib_ops": tl_part_n / tl_part_elapsed,
        "tl_512kib_mbps": (tl_part_n * 512.0 / 1024.0) / tl_part_elapsed,
        "full_pipeline_ops": pipe_n / pipe_elapsed,
        "full_pipeline_us": (pipe_elapsed / pipe_n) * 1e6,
        "peak_rss_mib": peak_rss_mib(),
    }
    print(json.dumps(out, indent=2))


if __name__ == "__main__":
    main()
