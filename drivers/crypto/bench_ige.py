import argparse
import hashlib
import json
import os
import platform
import time


def xor16(a, b):
    return (int.from_bytes(a, "big") ^ int.from_bytes(b, "big")).to_bytes(16, "big")


def make(lib):
    key = os.urandom(32)
    iv = os.urandom(32)
    if lib == "cryptg":
        import cryptg

        return (
            lambda data: cryptg.encrypt_ige(data, key, iv),
            lambda data: cryptg.decrypt_ige(data, key, iv),
            key,
            iv,
        )
    if lib == "tgcrypto":
        import tgcrypto

        return (
            lambda data: tgcrypto.ige256_encrypt(data, key, iv),
            lambda data: tgcrypto.ige256_decrypt(data, key, iv),
            key,
            iv,
        )
    if lib == "pyaes":
        import pyaes

        aes = pyaes.AES(key)

        def enc(data):
            out = bytearray(len(data))
            c_prev = iv[:16]
            p_prev = iv[16:]
            for off in range(0, len(data), 16):
                p = data[off : off + 16]
                c = bytes(aes.encrypt(xor16(p, c_prev)))[:16]
                out[off : off + 16] = xor16(c, p_prev)
                p_prev = p
                c_prev = bytes(out[off : off + 16])
            return bytes(out)

        def dec(data):
            out = bytearray(len(data))
            c_prev = iv[:16]
            p_prev = iv[16:]
            for off in range(0, len(data), 16):
                c = data[off : off + 16]
                p = bytes(aes.decrypt(xor16(c, p_prev)))[:16]
                out[off : off + 16] = xor16(p, c_prev)
                p_prev = bytes(out[off : off + 16])
                c_prev = c
            return bytes(out)

        return enc, dec, key, iv
    raise SystemExit(f"unknown lib {lib}")


def selftest(lib):
    enc, dec, key, iv = make(lib)
    for n in (64, 4096):
        data = os.urandom(n)
        if dec(enc(data)) != data:
            raise SystemExit(f"{lib}: IGE round trip mismatch at {n}")
    data = os.urandom(4096)
    if lib == "cryptg":
        import tgcrypto

        if enc(data) != tgcrypto.ige256_encrypt(data, key, iv):
            raise SystemExit("cryptg: IGE disagrees with tgcrypto")
    if lib == "tgcrypto":
        import cryptg

        if enc(data) != cryptg.encrypt_ige(data, key, iv):
            raise SystemExit("tgcrypto: IGE disagrees with cryptg")
    if lib == "pyaes":
        import cryptg

        if enc(data) != cryptg.encrypt_ige(data, key, iv):
            raise SystemExit("pyaes: IGE disagrees with cryptg")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--lib", choices=["cryptg", "tgcrypto", "pyaes"], required=True)
    args = parser.parse_args()
    selftest(args.lib)
    enc, dec, _, _ = make(args.lib)
    iters = {
        "cryptg": {"64b": 20000, "4kib": 10000, "512kib": 200},
        "tgcrypto": {"64b": 20000, "4kib": 10000, "512kib": 200},
        "pyaes": {"64b": 2000, "4kib": 100, "512kib": 3},
    }[args.lib]
    out = {"library": f"{args.lib} (Python {platform.python_version()})"}
    for name, size in (("64b", 64), ("4kib", 4096), ("512kib", 512 * 1024)):
        data = os.urandom(size)
        n = iters[name]
        enc(data)
        dec(data)
        start = time.perf_counter()
        for _ in range(n):
            enc(data)
            dec(data)
        el = time.perf_counter() - start
        us = el / n * 1e6
        out[f"ige_{name}"] = {
            "iters": n,
            "payload_bytes": size,
            "us_per_op": us,
            "mb_per_sec": size / us,
        }
    buf = os.urandom(1 << 20)
    sha_iters = 256
    start = time.perf_counter()
    for _ in range(sha_iters):
        hashlib.sha256(buf).digest()
    el = time.perf_counter() - start
    out["sha256_mb_per_sec"] = sha_iters / el
    print(json.dumps(out, indent=2))


if __name__ == "__main__":
    main()
