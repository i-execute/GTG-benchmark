#!/bin/sh
# Stability matrix: N full runs (default 3) with fresh auth keys per run,
# then a median-delta report across runs. Raw per-run data stays in results/raw/.
set -e
HERE=$(cd "$(dirname "$0")" && pwd)
RUNS=${1:-3}
mkdir -p "$HERE/results/raw"
i=1
while [ "$i" -le "$RUNS" ]; do
    echo "==== RUN $i/$RUNS (fresh auth keys) ===="
    sh "$HERE/run_all.sh" "$HERE/results/raw/run$i"
    i=$((i + 1))
done
python3 "$HERE/stability.py" "$HERE"/results/raw/run*
