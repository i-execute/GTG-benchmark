# GTG-benchmark

Cross-language benchmarks for Telegram Bot API clients, MTProto codecs and
cryptographic operations. The Go module pins the GTG version in [go.mod](go.mod).

## Build and test

Use the Go toolchain specified in go.mod. Run these commands from the repository root.

```sh
go vet ./...
go test ./...
go test -race ./...
go build ./...
go run ./tools/suite/cmd/suite -help
```

The standalone suite supports paired measurements and report verification.
The cross-language runners below use separate drivers and a local Bot API
server on 127.0.0.1:8081.

## Cross-language matrix

Install stable Rust with Cargo and Python with venv support. On Linux, prepare
the driver environments before running the matrix.

```sh
python3 -m venv drivers/pyenv
drivers/pyenv/bin/python -m pip install psutil aiogram kurigram cryptg tgcrypto pyaes
python3 -m venv drivers/goygram/.venv
drivers/goygram/.venv/bin/python -m pip install psutil goygram
sh run_matrix.sh 3
```

For one pass, run `sh run_all.sh results/raw/run1`. On Windows,
`run_all.ps1` uses `drivers/pyenv/.venv` and writes `results.json`.
The separate `bench-net` command uses live Telegram connections and is
outside the shell matrix.

See [scenario definitions](config/scenarios.json) for workloads. Compare runs
on the same machine with consistent toolchains and concurrency. Keep fresh
allocation and reuse measurements separate. Start with an empty
`results/raw/` directory because the stability report reads all matching
run directories. Check logs for skipped drivers before comparing results.
The matrix prints per-metric variation to standard output. Generated data
and executables stay local.

## License

GNU General Public License, version 3. See [LICENSE](LICENSE).
