import json
import os
import platform
import statistics
import time

from pyrogram import Client
from pyrogram.raw.functions.users import GetUsers
from pyrogram.raw.types import InputUserSelf


def env_value(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def main() -> None:
    api_id = int(env_value("GTG_API_ID", "0"))
    api_hash = env_value("GTG_API_HASH")
    token = env_value("GTG_BOT_TOKEN")
    if not token:
        home = os.path.expanduser("~")
        path = os.path.join(home, ".gtg", "gtg-live-bot.token")
        if os.path.exists(path):
            token = open(path).read().strip()
    if not api_id or not api_hash or not token:
        print(json.dumps({"scenario": "kurigram-net", "skipped": "missing GTG_API_ID / GTG_API_HASH / GTG_BOT_TOKEN"}))
        return

    def dial() -> Client:
        return Client("bench-net-memory", api_id=api_id, api_hash=api_hash, bot_token=token, in_memory=True)

    def first_rpc(app: Client) -> None:
        app.invoke(GetUsers(id=[InputUserSelf()]))

    fresh = []
    for _ in range(5):
        start = time.perf_counter()
        app = dial()
        app.start()
        first_rpc(app)
        fresh.append((time.perf_counter() - start) * 1000)
        app.stop()

    app = dial()
    app.start()
    burst = []
    for _ in range(100):
        start = time.perf_counter()
        first_rpc(app)
        burst.append((time.perf_counter() - start) * 1000)
    reconnect = []
    for _ in range(5):
        app.disconnect()
        start = time.perf_counter()
        app.connect()
        first_rpc(app)
        reconnect.append((time.perf_counter() - start) * 1000)
    inflight_start = time.perf_counter()
    for _ in range(32):
        first_rpc(app)
    inflight_ms = (time.perf_counter() - inflight_start) * 1000
    app.stop()

    out = {
        "scenario": "kurigram-net",
        "library": "kurigram " + platform.python_version(),
        "samples": 5,
        "fresh_total_ms": {"median": statistics.median(fresh)},
        "rpc_burst_ms": {"n": 100, "median": statistics.median(burst), "p95": sorted(burst)[94]},
        "reconnect_first_rpc_ms": {"median": statistics.median(reconnect)},
        "inflight_batch_ms": {"n": 32, "ms": inflight_ms, "note": "sequential in driver"},
    }
    print(json.dumps(out))


if __name__ == "__main__":
    main()
