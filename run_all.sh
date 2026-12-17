#!/bin/sh
# Common benchmark runner. Usage: sh run_all.sh [output-dir]
# Invokes every driver's scenario entrypoints, writes uniform JSON result
# files (one per driver-scenario) plus logs and env.txt into the output dir.
# Fresh random auth keys are generated inside each driver process per run.
set -e
HERE=$(cd "$(dirname "$0")" && pwd)
OUT=${1:-$HERE/results}
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
URL=http://127.0.0.1:8081
cd "$HERE"
{
    echo "date_utc: $(date -u +%FT%TZ)"
    echo "os: $(uname -srm)"
    echo "cpu: $(grep -m1 'model name' /proc/cpuinfo | cut -d: -f2- | sed 's/^ *//')"
    echo "cpu_cores: $(nproc)"
    echo "mem_kb: $(grep MemTotal /proc/meminfo | awk '{print $2}')"
    echo "go: $(go version 2>/dev/null | awk '{print $3}')"
    echo "rustc: $(rustc --version 2>/dev/null)"
    echo "python: $(python3 --version 2>/dev/null | awk '{print $2}')"
} > "$OUT/env.txt"

mkdir -p "$HERE/bin"
(cd "$HERE" && go build -o bin/ ./drivers/gtg/cmd/... ./stand/mockserver)

echo "== stand/mockserver =="
"$HERE/bin/mockserver" -addr 127.0.0.1:8081 > "$OUT/mockserver.log" 2>&1 &
MOCK_PID=$!
sleep 2

echo "== gtg: botapi =="
"$HERE/bin/bench-botapi" -url "$URL" > "$OUT/gtg-botapi.json" 2> "$OUT/gtg-botapi.log"
echo "== gtg: botapi-typed =="
"$HERE/bin/bench-botapi-typed" -url "$URL" > "$OUT/gtg-botapi-typed.json" 2> "$OUT/gtg-botapi-typed.log"
echo "== gtg: cold =="
"$HERE/bin/bench-cold" -url "$URL" > "$OUT/gtg-cold.json" 2> "$OUT/gtg-cold.log"
echo "== gtg: mtproto =="
"$HERE/bin/bench-mtproto" > "$OUT/gtg-mtproto.json" 2> "$OUT/gtg-mtproto.log"
echo "== gtg: mtproto-reuse =="
"$HERE/bin/bench-mtproto-reuse" > "$OUT/gtg-mtproto-reuse.json" 2> "$OUT/gtg-mtproto-reuse.log"
echo "== gtg: ige =="
"$HERE/bin/bench-ige" > "$OUT/gtg-ige.json" 2> "$OUT/gtg-ige.log"
echo "== cryptg: ige =="
"$HERE/drivers/pyenv/bin/python" "$HERE/drivers/crypto/bench_ige.py" --lib cryptg > "$OUT/cryptg-ige.json" 2> "$OUT/cryptg-ige.log"
echo "== tgcrypto: ige =="
"$HERE/drivers/pyenv/bin/python" "$HERE/drivers/crypto/bench_ige.py" --lib tgcrypto > "$OUT/tgcrypto-ige.json" 2> "$OUT/tgcrypto-ige.log"
echo "== pyaes: ige =="
"$HERE/drivers/pyenv/bin/python" "$HERE/drivers/crypto/bench_ige.py" --lib pyaes > "$OUT/pyaes-ige.json" 2> "$OUT/pyaes-ige.log"

echo "== aiogram: botapi =="
"$HERE/drivers/pyenv/bin/python" "$HERE/drivers/aiogram/bench.py" --url "$URL" > "$OUT/aiogram-botapi.json" 2> "$OUT/aiogram-botapi.log"
echo "== aiogram: cold =="
"$HERE/drivers/pyenv/bin/python" "$HERE/drivers/aiogram/bench.py" --mode cold --url "$URL" > "$OUT/aiogram-cold.json" 2> "$OUT/aiogram-cold.log"
echo "== kurigram: mtproto =="
"$HERE/drivers/pyenv/bin/python" "$HERE/drivers/kurigram/bench.py" > "$OUT/kurigram-mtproto.json" 2> "$OUT/kurigram-mtproto.log"

echo "== rust: teloxide botapi =="
(cd "$HERE" && cargo run --release --quiet --manifest-path drivers/rust/Cargo.toml -- --mode botapi --url "$URL") > "$OUT/teloxide-botapi.json" 2> "$OUT/teloxide-botapi.log"
echo "== rust: grammers mtproto =="
(cd "$HERE" && cargo run --release --quiet --manifest-path drivers/rust/Cargo.toml -- --mode mtproto) > "$OUT/grammers-mtproto.json" 2> "$OUT/grammers-mtproto.log"

echo "== goygram: botapi =="
"$HERE/drivers/goygram/.venv/bin/python" "$HERE/drivers/goygram/run.py" --url "$URL" > "$OUT/goygram-botapi.json" 2> "$OUT/goygram-botapi.log" || echo "goygram botapi failed (see log)"
echo "== goygram: cold =="
"$HERE/drivers/goygram/.venv/bin/python" "$HERE/drivers/goygram/run.py" --mode cold --url "$URL" > "$OUT/goygram-cold.json" 2> "$OUT/goygram-cold.log" || echo "goygram cold failed (see log)"

echo "== gtg: botapi-net =="
"$HERE/bin/bench-botapi-net" -url "$URL" > "$OUT/gtg-botapi-net.json" 2> "$OUT/gtg-botapi-net.log"
echo "== aiogram: netflow =="
"$HERE/drivers/pyenv/bin/python" "$HERE/drivers/aiogram/bench.py" --mode netflow --url "$URL" > "$OUT/aiogram-botapi-net.json" 2> "$OUT/aiogram-botapi-net.log"
echo "== goygram: netflow =="
"$HERE/drivers/goygram/.venv/bin/python" "$HERE/drivers/goygram/run.py" --mode netflow --url "$URL" > "$OUT/goygram-botapi-net.json" 2> "$OUT/goygram-botapi-net.log" || echo "goygram netflow failed (see log)"
echo "== rust: teloxide netflow =="
(cd "$HERE" && cargo run --release --quiet --manifest-path drivers/rust/Cargo.toml -- --mode netflow --url "$URL") > "$OUT/teloxide-botapi-net.json" 2> "$OUT/teloxide-botapi-net.log" || echo "teloxide netflow failed (see log)"

kill $MOCK_PID 2>/dev/null || true
echo "raw results in $OUT"
