# Testing and verification

[简体中文](testing.zh-CN.md) · [Documentation](../README.md#documentation) · [Contributing](../CONTRIBUTING.md) · [Architecture](architecture.md) · [Web development](../web/README.md#develop)

Practical reference for Mogu's sandboxed verification tiers, Make targets, CPU budget, CI parity, Web/E2E suites, PTY/multi-backend integration checks, and benchmarks. Run commands from the repository root unless noted.

## Sandbox isolation

Never touch real models, personal credentials or sessions, real quota endpoints, or a running user daemon. Always isolate `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, and `CODEX_HOME`.

- **Sandbox helper ([`tests/e2e-env.sh`](../tests/e2e-env.sh)):** Source in a dedicated Bash shell (sourcing twice in the same shell fails). It strips the caller's exported environment while preserving Go build caches (`GOCACHE`, `GOMODCACHE`) and browser/sandbox variables (`MOGU_KEEP_E2E`, `MOGU_CHROMIUM`, `PLAYWRIGHT_BROWSERS_PATH`, `PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`). It creates a private `/tmp/mogu-e2e.*` root (`MOGU_E2E`), sets isolated `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`, `CLAUDE_CONFIG_DIR`, and XDG paths, and points `PI_BIN` to `tests/fake_rpc.py`. It leaves `CODEX_HOME` uncreated until a fixture creates it so Pi-only tests cannot accidentally discover a host Codex installation.
- **Managed sandbox daemon:** `mogu_daemon_start` launches the sandbox copy of `mogud` on `127.0.0.1:0` and always passes `--no-plan-usage` (never forwarding arbitrary flags). `mogu_daemon_stop` delegates to [`tests/e2e-stop.py`](../tests/e2e-stop.py), which verifies the Linux `pidfd` plus `/proc/<pid>/exe`, `/proc/<pid>/cwd`, and `PPid` so PID reuse can never signal another daemon.
- **Failure diagnostics and trap rules:** Sandboxes auto-clean on success. On failure, the exit trap prunes binaries, caches, and state while keeping top-level logs (`*.log`, `*.err`, `*.out`), PTY captures (`*.txt`), `wire.jsonl`, and `shots/`. Set `MOGU_KEEP_E2E=1` before sourcing or running a command to keep full sandboxes on success too. Never replace the `EXIT` trap (override `mogu_e2e_stop` for extra children) and never stop or restart a daemon you did not start.

| Fake backend | Role |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | Deterministic Pi JSONL RPC fixture (no Pi, model, or tool calls) |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | Offline Codex App Server JSONL peer (refuses to run outside `/tmp/mogu-e2e.*`) |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | Minimal blank Pi RPC fixture (writes header/settings only until a prompt arrives; rejects unknown models) |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | In-process fake driver for unit and execution tests (deterministic IDs, capabilities, idle-proof errors) |

## Verification tiers

Choose checks by risk. A narrower pass is never evidence that a broader tier passed. Preserve first-failure evidence, assert observable outcomes and delivery side effects (request order, counts, receipts, and writes), and never weaken assertions or mask flakes with blind retries.

| Tier | When | What to run and what it covers |
| --- | --- | --- |
| `L0` | Docs only | `python3 tests/check-docs.py` — checks local links, anchors, fenced `json`/`jsonl`/`sh`/`bash`/`lua` syntax (via `luac`, without executing), GFM table widths, EN/ZH mirror outline and inline terms, and `internal/proto` wire values in `docs/protocol.md` / `docs/protocol.zh-CN.md`. Requires a Git checkout, Python 3.9+, Lua 5.4 `luac`, `sh`, and Bash. |
| `L1` | Daily editing | Focused Go tests (`make test PKG=... RUN=...`), a single Vitest file, a single `e2e/*.spec.mjs`, or `make test-fast` (directly changed focused Go cases + `vitest related`; no reverse-dep expansion, infra, or E2E). Add `-race` or `RACE=1` for concurrency edits. |
| `L2` | Feature complete | `make test-changed` (`BASE=main` across multi-commit branches via `git merge-base`): `go list` transitive reverse-dep expansion, narrows `tests/` edits to `make test-infra` or affected fake-backend consumers (only `go.mod`, `go.sum`, or core sandbox edits run all Go packages), runs `check-docs.py` on doc/protocol/example-plugin edits, runs Web unit/contract/boundary tests when cross-read files change, and prints affected `e2e/*.spec.mjs` specs (runs them with `E2E=1`). |
| `L3` | Merge candidate | `make verify` ([`tests/verify.py`](../tests/verify.py)): runs `docs` → Web `npm test` → Web `npm run build` (includes `vue-tsc`) → parallel CPU-split `MOGU_E2E_SHOTS=0 npm run e2e` + `make test-race` (runs every Go test without duplicating a non-race pass; falls back to serial with ≤2 CPUs or no `taskset`). Ignores `PKG`, `RUN`, `JOBS`, and `MOGU_E2E_JOBS`; writes per-gate logs and exit codes to a private `/tmp/mogu-verify-*` directory. |
| `L4` | CI / release parity | Also run `gofmt -l .`, `make build test-infra`, `go vet ./...`, `bash tests/first-run.sh`, and follow the [source release checklist](../CONTRIBUTING.md#source-release-checklist) for releases. |
| On-demand | Stress & repeat | `make test-stress` (`MOGU_STRESS=1` Go large-burst/oversized-scan/dense-layout `-race` suites and heavy Web E2E, plus `MOGU_BENCH=1` Web `transcript-bench`), or `make test-stress PKG=... RUN=... REPEAT=10` for targeted `-race` repeats. |

## Make targets and CPU budget

| Target | Purpose |
| --- | --- |
| `make dev` | Builds `mogu` and `mogud` into a temporary sandbox and starts a loopback daemon with simulated Pi (opens TUI in a terminal; otherwise runs `mogud doctor` and `mogu --check`) |
| `make test` | Runs sandboxed Go tests (`-count=1`) via [`tests/go-test.sh`](../tests/go-test.sh); accepts `PKG`, `RUN`, `JOBS` |
| `make test-race` | Same as `make test` with `-race -timeout=600s` |
| `make test-fast` | Runs `tests/test-changed.sh --fast` (directly changed focused Go cases + `vitest related`; `RUN` overrides focused discovery) |
| `make test-changed` | Runs [`tests/test-changed.sh`](../tests/test-changed.sh) (reverse Go deps, docs, `test-infra`, Web unit/contract/boundary tests, E2E suggestions or `E2E=1`) |
| `make test-infra` | Builds `mogud` and runs all **4** runner self-tests (no browser needed): `tests/test-changed-test.sh`, `tests/verify-test.py`, `tests/e2e-schedule-test.sh`, and `tests/e2e-env-test.sh` |
| `make verify` | Runs [`tests/verify.py`](../tests/verify.py) merge-candidate gate; ignores `PKG`, `RUN`, `JOBS`, `MOGU_E2E_JOBS` |
| `make test-stress` | Runs [`tests/test-stress.sh`](../tests/test-stress.sh) (`MOGU_STRESS=1`, `MOGU_BENCH=1`), or targeted `-race -count=REPEAT` repeats when `REPEAT` is set |

| Variable | Effect |
| --- | --- |
| `PKG` | Go package pattern (e.g., `./internal/daemon`, `./internal/tui/...`) |
| `RUN` | Go `-run` test-name regex filter (in `test-fast`, replaces focused discovery) |
| `BASE` | Git ref for `git merge-base` in `test-changed` / `test-fast` (default `HEAD`) |
| `RACE` | Set `RACE=1` to run `test-race` in `test-changed` / `test-fast` |
| `E2E` | Set `E2E=1` to run suggested `e2e/*.spec.mjs` specs in `test-changed` |
| `REPEAT` | Positive integer `-count=N` for targeted `-race` repeats in `test-stress` |
| `JOBS` | `1..32` shard concurrency in `go-test.sh`; `JOBS=1` disables sharding |
| `MOGU_CPUS` | Logical CPU limit for `local-cpu.sh` (positive integer or `all`) |
| `MOGU_E2E_JOBS` | `1..8` concurrent browser sandboxes in `e2e.sh` (default scales with `MOGU_CPUS`, max `6`) |
| `MOGU_E2E_SHOTS` | `0` disables optional E2E screenshots; `1` (default) writes them to `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | Set `MOGU_KEEP_E2E=1` to preserve full sandboxes even when tests pass |
| `MOGU_CHROMIUM` | Path to Chromium/Chrome executable (overrides cached Playwright Chromium) |

- **Go test sharding ([`tests/go-test.sh`](../tests/go-test.sh), [`tests/test-shards.py`](../tests/test-shards.py)):** Compiles hot packages (`./internal/daemon`, `./internal/tui`, plus `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` when targeted alone) once and balances discovered top-level tests across shards using cached timings under `GOCACHE/mogu-shards` (the cache balances load only and never selects which tests run). Pass `JOBS=1` (e.g., `make test JOBS=1`) to disable sharding when debugging test-order sensitivity.
- **CPU budget ([`tests/local-cpu.sh`](../tests/local-cpu.sh)):** On Linux with `taskset`, Make builds, tests, and Web E2E default to the first `ceil(available/2)` allowed logical CPUs under `nice -n 10` without widening an existing affinity mask. Override with `MOGU_CPUS=4` or `MOGU_CPUS=all`. Direct `go` commands bypass the wrapper unless run as `bash tests/local-cpu.sh go ...`.

## CI and local reproduction

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) triggers on `push` to `main` and `v*` tags, `pull_request` to `main`, and `workflow_dispatch` (with an optional `stress` boolean input). Pull requests cancel superseded runs and path-filter jobs (`docs`, `test`, `web`, and `e2e` inside `web`) so unaffected suites are skipped, while `main`, `v*` tags, and manual runs execute all standard jobs:

- `docs` — installs `lua5.4` and runs `python3 tests/check-docs.py`.
- `test` — runs `gofmt -l .`, `make build test-infra MOGU_CPUS=all`, `go vet ./...`, `make test-race MOGU_CPUS=all`, and `bash tests/first-run.sh`.
- `web` — runs Node 22 `npm ci`, `npm test`, `npm run build`, and (when `e2e` is triggered) `MOGU_E2E_SHOTS=0 MOGU_CPUS=all npm run e2e` with the runner's Chrome.
- `stress` — runs `make test-stress MOGU_CPUS=all` only on `workflow_dispatch` when `stress` is enabled.

Run the Go CI checks locally from the repository root in a **dedicated Bash shell** (requires local sockets and a Linux filesystem supporting sandbox ownership checks):

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
make build test-infra
go vet ./...
make test-race
```

After Go dependencies are cached, run `bash tests/first-run.sh` in a **separate unsourced shell**. It runs offline (`GOPROXY=off`) and checks `mogud init --backend`, `mogud doctor`, and a first simulated reply for `pi`, `codex`, and `pi,codex --default codex`.

## Web tests and E2E

`web/` is a separate npm project. [`web/package.json`](../web/package.json) requires Node `^22.22.2 || ^24.15.0 || >=26.0.0` (CI uses Node 22). Building `mogu` and `mogud` does not require Node. Run from `web/`:

```sh
cd web
npm ci
npm test                 # Vitest unit tests, including contract.test.ts and backend-boundary.test.ts
npm run typecheck        # vue-tsc --noEmit (types only)
npm run build            # vue-tsc --noEmit && vite build
```

`web/tests/contract.test.ts` fails whenever `web/src/protocol/types.ts` drifts from `internal/proto` or `internal/view` (missing methods, events, error codes, or mismatched fields/types/optionality). `web/tests/backend-boundary.test.ts` guards against leaking backend or provider names into client logic or copy.

Browser E2E ([`web/scripts/e2e.sh`](../web/scripts/e2e.sh) and [`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh)) builds `mogud` and Vite output once, then runs each suite in its own isolated sandbox daemon with fake backends. It uses cached Playwright Chromium or `MOGU_CHROMIUM` and never downloads a browser. Run from `web/`:

```bash
# Full suite (CI scope, screenshots disabled)
MOGU_E2E_SHOTS=0 npm run e2e

# Key regression subset (serial)
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs

# Single spec or dual-backend routes suite
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

- **Scheduling and isolation:** In full runs, `e2e-schedule.sh` runs `codex-live.spec.mjs` solo first, then launches the longest suites early across up to `MOGU_E2E_JOBS` concurrent sandboxes. On the command line, `context.spec.mjs`, `codex-live.spec.mjs`, and `multi-backend.spec.mjs` (`--routes`) require solo runs and cannot be combined with other specs. When combined with other selected files, `worker.spec.mjs`, `tools.spec.mjs`, `journey.spec.mjs`, and `summary.spec.mjs` cause `e2e.sh` to automatically isolate each file into its own serial sandbox.

## PTY and multi-backend checks

For manual TUI visual verification, run [`tests/ptyshot/main.go`](../tests/ptyshot/main.go) against a sandbox daemon in a fresh Bash shell at the repository root (keep the daemon running until the last screenshot):

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
make build
go build -o bin/ptyshot ./tests/ptyshot
mogu_daemon_start
bin/mogu --check
cd "$MOGU_E2E/proj"
for size in 80x24 120x36; do
  "$MOGU_SRC/bin/ptyshot" -w "${size%x*}" -h "${size#*x}" -- "$MOGU_SRC/bin/mogu" -- \
    wait:1000 key:ctrl+n wait:1200 shot
done
mogu_daemon_stop
```

The following specialized integration scripts live outside `make verify`. Run them from the repository root; each creates a fresh sandbox with fake native processes and uses cached Go dependencies:

| Command | Scope | Extra requirements |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | Discovery, cross-instance sends, and cold reopen | Go, Python |
| `bash tests/multi-backend-e2e.sh` | Wrapper for `tests/multi-backend/cross-client.sh --section-one`: TUI + Chromium cross-instance handoff, privacy probes, cold reopen after daemon restart | Web deps, `MOGU_CHROMIUM` (default `/usr/bin/google-chrome-stable`) |
| `bash tests/multi-backend/cross-client.sh` | Dual-backend TUI + Chromium cross-client suite | Web deps, `MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | Offline backup, corruption/future-schema refusal, and rollback to `3c1007f` | Git history containing `3c1007f` and its build deps |
| `bash tests/multi-backend/bench/native.sh` | 31-session synthetic multi-backend workload and cold reopen | Go, Python |
| `bash tests/multi-backend/trace/retention.sh` | Chromium + PTY retention during remote writer handoff | Web deps, `MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY routing, restart draft retention, `--session` file open, Pi thinking settings, automatic history load | Go, Python |
| `bash tests/context-preview.sh /tmp/context-preview` | TUI `/context` PTY capture and privacy assertions against `examples/plugins/context.lua` | Go, Python |

## Benchmarks and flake triage

Run the Pi streaming microbenchmarks inside the isolated Bash shell with fixed iteration counts and `bash tests/local-cpu.sh`, then compare `ns/op` and `B/op` on the same machine:

```bash
bash tests/local-cpu.sh go test ./internal/daemon/backend/pi/session -run '^$' -bench '^BenchmarkStreamAppend$' -benchmem -benchtime=500x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkPublishTailDelta$' -benchmem -benchtime=200x -count=5
```

`BenchmarkStreamAppend` appends batches to 256 KiB of text, thinking, or tool arguments; `BenchmarkPublishTailDelta` publishes single-character deltas against 100 and 10,000 history items without network or rendering overhead. Pair performance checks with `-race` tests covering retained snapshots and patch reconstruction.

- **Flake triage:** Fix `MOGU_CPUS` (e.g., `make verify MOGU_CPUS=8`) for reproducible load, run `make test JOBS=1` to check order sensitivity, and use `make test-stress PKG=... RUN=... REPEAT=10` for targeted `-race` repeats. Keep the first failure's logs and diagnostics (`MOGU_KEEP_E2E=1`); mark unresolved issues as unconfirmed rather than treating a green rerun as a fix.
