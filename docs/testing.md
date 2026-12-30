# Testing and verification

[Documentation](../README.en.md#documentation) · [Contributing](../CONTRIBUTING.md) · [简体中文](testing.zh-CN.md)

Start with `make test` for daily changes. Run commands from the repository root unless noted. [Sandbox isolation](#sandbox-isolation) · [Web tests and E2E](#web-tests-and-e2e) · [CI and local reproduction](#ci-and-local-reproduction) · [Benchmarks and flake triage](#benchmarks-and-flake-triage)

## Verification strategy

Local `make test` and PR CI share [`tests/test-plan.py`](../tests/test-plan.py) to run only affected checks without repeating unchanged passing suites. Assert observable outcomes and, for delivery paths, verify order, counts, receipts, and writes. Keep first-failure evidence; never weaken assertions or retry blindly.

| Scenario | Command | Coverage |
| --- | --- | --- |
| Daily editing and PRs | `make test` (add `BASE=main` across commits) | [`tests/test-changed.sh`](../tests/test-changed.sh) selects docs, infra, Go, first-run, Web, and E2E from the Git diff (including untracked files, deletions, and both sides of renames) |
| Preview test plan | `make test PLAN=1` (optional `BASE=main`) | Prints selected checks and reasons without executing |
| Targeted debugging | `make test PKG=./internal/proto RUN=TestApply RACE=1` | Runs the requested Go scope via [`tests/go-test.sh`](../tests/go-test.sh) in a sandbox; for Web, run a single Vitest file or `e2e/*.spec.mjs` under `web/` |
| Full safety net | `make verify` | Use for test-infra edits, releases, `main`, and scheduled CI; [`tests/verify.py`](../tests/verify.py) runs `gofmt`, `go vet`, docs, infra self-tests, Web unit + build, `first-run`, full Go `-race`, and full E2E |
| Stress and repeat | `make test-stress` | [`tests/test-stress.sh`](../tests/test-stress.sh) runs with `MOGU_STRESS=1` across 9 Go `-race` cases, the dual 5 MiB image test (needs Web deps), and heavy E2E; add `PKG=... RUN=... REPEAT=10` for Go-only repeats (empty matches fail) |

`make verify` shares this run’s private build artifacts, blocking downstream checks on build failure rather than reusing stale output, and ignores `PKG`, `RUN`, `JOBS`, `RACE`, `BASE`, `E2E`, `PLAN`, and `MOGU_E2E_JOBS`. For the account-free sandbox demo (`make dev`), see [Build and try without an account](../CONTRIBUTING.md#build-and-try-without-an-account).

### Options, sharding, and CPU budget

| Variable | Effect |
| --- | --- |
| `PLAN` / `BASE` | `PLAN=1` previews the plan only; `BASE` sets the `git merge-base` ref (default `HEAD`; `BASE=main` for branch commits) |
| `PKG` / `RUN` / `RACE` | Targeted Go package pattern, `-run` regex, and race flag (`1` on, `0` off, unset = auto) |
| `E2E` | `0` skips affected browser E2E; `1` or unset runs planned specs |
| `REPEAT` / `JOBS` | `-race -count=N` repeats in `test-stress`; `go-test.sh` shard concurrency (`1..32`; `JOBS=1` disables sharding) |
| `MOGU_CPUS` | Logical CPU limit for `local-cpu.sh` (positive integer or `all`; never widens existing affinity) |
| `MOGU_E2E_JOBS` / `MOGU_E2E_SHOTS` | Concurrent `e2e.sh` sandboxes (`1..8`; scales with `MOGU_CPUS`, max `6`); `0` disables screenshots, `1` writes to `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` / `MOGU_CHROMIUM` | `1` keeps passing sandboxes too; overrides cached Playwright Chromium/Chrome path |

- **Infrastructure self-tests ([`tests/test-infra.sh`](../tests/test-infra.sh)):** Checks shell syntax, Go execution, planning, orchestration, browser scheduling, and sandbox cleanup without launching a browser; included on runner changes and in `make verify`.
- **Go sharding ([`tests/go-test.sh`](../tests/go-test.sh), [`tests/test-shards.py`](../tests/test-shards.py)):** Hot packages (`./internal/daemon`, `./internal/tui`, plus `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` when targeted alone) compile once and balance shards via cached timings in `GOCACHE/mogu-shards` (the cache never chooses which tests run).
- **CPU budget ([`tests/local-cpu.sh`](../tests/local-cpu.sh)):** On Linux with `taskset`, interactive checks default to `ceil(available/2)` CPUs (`nice -n 10`). With more than two CPUs, `make verify` reserves `ceil(available/8)` CPUs (`nice -n 5`); with four or fewer budgeted CPUs, Web units finish before builds start.

### Selection and fallback rules

- **Go packages and cases:** Production edits run the package and its transitive reverse dependencies via `go list` (falling back to `./...` on discovery failure); test-only edits skip reverse dependencies. `./internal/archtest` runs unless every Go edit qualifies for exact selection. Only function-body edits in `*_test.go` qualify for AST narrowing; missing names widen to the package, and failures propagate without retry.
- **Automatic `-race`:** Enabled for production edits in `internal/daemon`, `internal/daemon/backend/pi`, and `internal/daemon/backend/codex`, `internal/daemon` lifecycle tests prefixed `route_`, `binding_`, or `logical_`, and concurrency or synchronization edits, without spreading to all reverse dependencies.
- **Web and E2E:** Single-source edits run [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) to combine related unit tests with explicit guards (`security.test.ts`, `backend-boundary.test.ts`, `themes.test.ts`; missing guards fail), while multiple sources or no match run all Web units; unmapped `web/src/` files or missing mapped specs run all E2E.

## Sandbox isolation

Never call real models, read personal credentials or sessions, hit real quota endpoints, or touch a running external service (`mogud`). Always isolate `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, and `CODEX_HOME`.

- **Sandbox helper ([`tests/e2e-env.sh`](../tests/e2e-env.sh)):** Source in a fresh Bash shell (sourcing twice in one shell fails). It clears exported variables while keeping Go caches and browser/sandbox knobs, isolates `HOME`, state, and XDG directories under a private `/tmp/mogu-e2e.*` root (`MOGU_E2E`), and points `PI_BIN` to `tests/fake_rpc.py`. `CODEX_HOME` stays uncreated unless a fixture creates it so Pi-only tests cannot discover a host Codex install.
- **Safe start/stop:** `mogu_daemon_start` runs the sandbox `mogud` on `127.0.0.1:0` with `--no-plan-usage` (never forwarding arbitrary flags). `mogu_daemon_stop` delegates to [`tests/e2e-stop.py`](../tests/e2e-stop.py), verifying Linux `pidfd` plus `/proc/<pid>/exe`, `/proc/<pid>/cwd`, and `PPid` so PID reuse cannot signal an external daemon.
- **Diagnostics and cleanup:** Passing runs auto-clean; failures keep only top-level `*.log`, `*.err`, `*.out`, `*.txt`, `wire.jsonl`, and `shots/`. Override `mogu_e2e_stop` for extra children instead of replacing the `EXIT` trap.

| Fake backend | Role |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | Deterministic Pi JSONL RPC fixture (no real model or tool calls) |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | Offline Codex App Server peer (refuses to run outside `/tmp/mogu-e2e.*`) |
| [`tests/fake_agy_acp.py`](../tests/fake_agy_acp.py) | Offline Antigravity CLI (`agy models`/`agy acp`) fixture writing isolated SQLite + protobuf sessions |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | Minimal blank Pi RPC fixture (writes header/settings only before the first prompt; rejects unknown models) |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | In-process fake driver for unit and execution tests (deterministic IDs, capabilities, idle-proof errors) |

## Web tests and E2E

`web/` is a standalone npm project; [`web/package.json`](../web/package.json) requires Node.js `^22.22.2 || ^24.15.0 || >=26.0.0` (CI uses Node 22). Pure-Go builds of `mogu` and `mogud` without embedded Web do not need Node; `make build` embeds Web and requires Node.js and npm. Start from the repository root:

```sh
cd web
npm ci
npm test                 # Vitest unit tests (including contract.test.ts and backend-boundary.test.ts)
npm run typecheck        # vue-tsc --noEmit (types only)
npm run build            # vue-tsc --noEmit && vite build
```

- **Protocol and boundary guards:** `TestWebProtocolTypesUpToDate` in `internal/proto/gen_ts_test.go` checks `web/src/protocol/types.generated.ts` (run `go generate ./internal/proto` at the repository root if stale); `web/tests/contract.test.ts` and `web/tests/backend-boundary.test.ts` guard protocol mappings and backend name boundaries.
- **Browser scheduling ([`web/scripts/e2e.sh`](../web/scripts/e2e.sh), [`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh)):** Uses cached Playwright Chromium or `MOGU_CHROMIUM` and never downloads a browser. It builds `mogud` and Vite once, then runs each selected file in its own sandbox (`codex-live.spec.mjs` solo first, others in parallel up to `MOGU_E2E_JOBS`), so any specs can be freely mixed. Run from `web/`:

```bash
MOGU_E2E_SHOTS=0 npm run e2e         # Full suite (matches CI, screenshots disabled)
npm run e2e -- e2e/smoke.spec.mjs    # One or more selected specs
bash scripts/e2e.sh --routes         # Dual-backend routes suite
```

## CI and local reproduction

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) runs on `push` (`main` and `v*` tags), `pull_request` to `main`, daily `schedule`, and manual `workflow_dispatch` (optional `stress`). PRs cancel superseded runs and run incremental checks; all other triggers and `ci.yml` edits run the full gate:

- `plan` / `docs`: PRs run `tests/test-plan.py --no-go-list` to compute job flags (non-PR sets `mode=full`); `docs` installs `lua5.4` and runs `python3 tests/check-docs.py`.
- `test` / `web`: full mode runs `tests/verify.py --only go|web`; PR mode runs `tests/test-changed.sh --only infra,go,first-run --ci-go-checks` (with `gofmt`/`go vet`) and `--only web,e2e --ci-web-build` (Node 22 + `npm ci`).
- `stress`: runs `make test-stress MOGU_CPUS=all` only when `stress` is enabled on manual dispatch.

Reproduce locally (requires local sockets and a Linux filesystem supporting sandbox ownership checks):

```bash
make test BASE=main      # Reproduce branch PR incremental checks (add PLAN=1 to preview)
make verify              # Reproduce full gate (logs in private /tmp/mogu-verify-*)
bash tests/first-run.sh  # Standalone offline first-run (GOPROXY=off, fresh unsourced shell)
```

`tests/first-run.sh` builds binaries once, then verifies `mogud init --backend`, `mogud doctor`, and a first simulated reply in parallel sandboxes for `pi`, `codex`, `agy`, and `codex,pi`.

## PTY and multi-backend checks

For manual TUI visual inspection, run [`tests/ptyshot/main.go`](../tests/ptyshot/main.go) in a fresh Bash shell at the repository root (keep the daemon running until the last screenshot):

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

The specialized scripts below sit outside `make verify`; run each from the repository root (each creates a fresh sandbox with fake processes and cached Go dependencies):

| Command | Scope | Extra requirements |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | Discovery, cross-instance sends, and cold reopen | Go, Python |
| `bash tests/multi-backend-e2e.sh` | Wraps `cross-client.sh --section-one`: TUI + Chromium handoff, privacy probes, cold reopen after restart | Web deps, `MOGU_CHROMIUM` (default `/usr/bin/google-chrome-stable`) |
| `bash tests/multi-backend/cross-client.sh` | Full dual-backend TUI + Chromium cross-client suite | Web deps, `MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | Offline backup, corrupt/future-schema refusal, and rollback to `3c1007f` | Git history containing `3c1007f` and build deps |
| `bash tests/multi-backend/trace/retention.sh` | Chromium + PTY retention during remote writer handoff | Web deps, `MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY routing, restart draft retention, `--session` file open, Pi thinking levels, history load | Go, Python |

## Benchmarks and flake triage

Run benchmarks in an isolated Bash shell via `bash tests/local-cpu.sh` with fixed iterations, comparing `ns/op` and `B/op` on the same machine (pair with `-race` tests covering retained snapshots and patch reconstruction):

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

The first compares uncached vs. cached TUI rendering across 50 and 100 turns; the second measures cold-opening an 800-message Pi session through `mogud`.

To triage flakes: pin `MOGU_CPUS` (e.g., `make verify MOGU_CPUS=8`) for steady load; run `make test PKG=./internal/daemon JOBS=1` for order sensitivity; run `make test-stress PKG=... RUN=... REPEAT=10` for `-race` repeats; and keep first-failure diagnostics with `MOGU_KEEP_E2E=1`. Mark unresolved cases as unconfirmed rather than treating a green rerun as a fix.

## Open issues and acceptance criteria

These checks fall outside routine CI; accept only redacted evidence from separately authorized native checks using isolated test data:

- **Mogu MCP for Antigravity CLI (blocked).** An offline 1.6.4 check found a synthetic header marker in the SQLite WAL after cancellation; keep `mcpServers` empty. Before enabling, confirm in an isolated test matching the real boundary that synthetic header values are absent from native storage, WAL, forks, backups, and logs, and that authorization expires on writer exit; native `ask_question` does not prove Mogu MCP support.
- **Model picker and sidebar titles (native verification pending).** Verify `agy models` output and latency in an authenticated test environment so a new draft shows models within its 6-second budget. With an unnamed multi-turn conversation whose preview changed, verify the short first input appears before opening after restart, after opening, and after reconnect, without listing starting a writer.
- **[Tool switches](configuration.md#antigravity-cli-tool-switches) (end-to-end verification pending).** Five exact names were checked offline on 1.6.4, with `manage_task` and `search_web` from the built-in migration guide; native verification in an authorized environment still needs to check actual `toolCall.name` values and hook triggering (including after uninstall). A failed `PreToolUse` hook may still allow execution.
- **Local architecture check (environment note).** `TestBackendBoundaries` scans even Git-ignored temporary Go files under `bin/`. If only a local checkout fails while a clean copy passes, inspect the reported path and move temporary generation outside the repository rather than weakening the guard.
