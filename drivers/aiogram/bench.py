import argparse
import asyncio
import json
import os
import platform
import time
import urllib.request

import aiogram

import psutil
from aiogram import Bot, Dispatcher, Router
from aiogram.client.session.aiohttp import AiohttpSession
from aiogram.client.telegram import TelegramAPIServer
from aiogram.types import Message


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


async def run_cold(base_url: str) -> dict:
    api = TelegramAPIServer.from_base(base_url)
    session = AiohttpSession(api=api)
    bot = Bot(token="123456:BENCHTOKEN", session=session)
    try:
        t0 = time.perf_counter()
        await bot.get_me()
        elapsed_ms = (time.perf_counter() - t0) * 1000.0
        return {
            "cold_getme_ms": elapsed_ms,
            "peak_rss_mib": peak_rss_mib(),
        }
    finally:
        await bot.session.close()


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


async def run_botapi(base_url: str) -> dict:
    api = TelegramAPIServer.from_base(base_url)
    session = AiohttpSession(api=api, limit=128)
    bot = Bot(token="123456:BENCHTOKEN", session=session)
    try:
        # 1. Sequential sendMessage (50 warmup + 500 timed)
        seq_n = 500
        for i in range(50):
            await bot.send_message(chat_id=424242, text=profile_text(i))
        lat_seq: list[float] = []
        t_seq0 = time.perf_counter()
        for i in range(seq_n):
            t0 = time.perf_counter()
            await bot.send_message(chat_id=424242, text=profile_text(i))
            lat_seq.append(time.perf_counter() - t0)
        seq_elapsed = time.perf_counter() - t_seq0
        lat_seq.sort()

        # 2. Concurrent sendMessage (32 workers, 2000 total)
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
                await bot.send_message(chat_id=424242, text=profile_text(i))
                lat_conc[i] = time.perf_counter() - t0

        t_conc0 = time.perf_counter()
        await asyncio.gather(*(worker() for _ in range(conc_workers)))
        conc_elapsed = time.perf_counter() - t_conc0
        lat_conc.sort()

        # 3. End-to-End getUpdates (1000 updates in batches of 100) -> aiogram Dispatcher/Router -> sendMessage
        reset_server(base_url)
        dp = Dispatcher()
        router = Router()
        handled = 0

        @router.message()
        async def on_msg(message: Message) -> None:
            nonlocal handled
            await bot.send_message(chat_id=message.chat.id, text=message.text or "")
            handled += 1

        dp.include_router(router)
        offset = 0
        t_disp0 = time.perf_counter()
        while handled < 1000:
            updates = await bot.get_updates(offset=offset, limit=100, timeout=0)
            if not updates:
                break
            for upd in updates:
                await dp.feed_update(bot, upd)
                offset = upd.update_id + 1
        disp_elapsed = time.perf_counter() - t_disp0

        return {
            "library": f"aiogram {aiogram.__version__} (Python {platform.python_version()})",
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
            "dispatch_mps": handled / disp_elapsed,
            "peak_rss_mib": peak_rss_mib(),
        }
    finally:
        await bot.session.close()


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--mode", choices=["botapi", "cold", "netflow"], default="botapi")
    parser.add_argument("--url", required=True)
    args = parser.parse_args()
    if args.mode == "cold":
        res = asyncio.run(run_cold(args.url))
    elif args.mode == "netflow":
        res = asyncio.run(run_netflow(args.url))
    else:
        res = asyncio.run(run_botapi(args.url))
    print(json.dumps(res, indent=2))


async def run_netflow(url: str) -> dict:
    from aiogram import Bot
    from aiogram.client.session.aiohttp import AiohttpSession
    burst = []
    api = TelegramAPIServer.from_base(url)
    session = AiohttpSession(api=api)
    bot = Bot(token="123456:BENCHTOKEN", session=session)
    await bot.get_me()
    for _ in range(200):
        start = time.perf_counter()
        await bot.get_me()
        burst.append((time.perf_counter() - start) * 1000)
    reconnect = []
    for _ in range(20):
        cold = Bot(token="123456:BENCHTOKEN", session=AiohttpSession(api=api))
        start = time.perf_counter()
        await cold.get_me()
        reconnect.append((time.perf_counter() - start) * 1000)
        await cold.session.close()
    inflight_start = time.perf_counter()
    await asyncio.gather(*[bot.get_me() for _ in range(32)])
    inflight_ms = (time.perf_counter() - inflight_start) * 1000
    await bot.session.close()
    burst.sort()
    reconnect.sort()
    return {
        "scenario": "aiogram-botapi-net",
        "library": "aiogram " + aiogram.__version__,
        "rpc_burst_ms": {"n": 200, "median": burst[100], "p95": burst[189]},
        "reconnect_first_rpc_ms": {"median": reconnect[10]},
        "inflight_batch_ms": {"n": 32, "ms": inflight_ms},
    }


if __name__ == "__main__":
    main()
