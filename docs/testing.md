# Testing and verification

[Documentation](../README.en.md#documentation) · [Contributing](../CONTRIBUTING.md) · [简体中文](testing.zh-CN.md)

Start with `make test` for daily changes. Run commands from the repository root unless noted. [Sandbox safety](#sandbox-isolation) · [Web testing](#web-tests-and-e2e) · [Reproduce CI](#ci-and-local-reproduction) · [Triage flakes](#benchmarks-and-flake-triage)

## Verification strategy

Local `make test` and PR CI share [`tests/test-plan.py`](../tests/test-plan.py). Run affected checks only; don't repeat successful checks without relevant changes. Assert observable outcomes and, for delivery, order, counts, receipts, and writes. Keep the first failure evidence. Don't weaken assertions or retry blindly.

| Scenario | Command | What runs and when to use it |
| --- | --- | --- |
| Daily editing and PRs | `make test` (`make test BASE=main` across branch commits) | [`tests/test-changed.sh`](../tests/test-changed.sh) selects affected docs, infra, Go, first-run, Web, and E2E checks from the Git diff (including untracked files, deletions, and both sides of renames) |
| Preview test plan | `make test PLAN=1` (optional `BASE=main`) | Prints selected checks and reasons without executing tests |
| Targeted debugging | `make test PKG=./internal/proto RUN=TestApply RACE=1` | Delegates directly to [`tests/go-test.sh`](../tests/go-test.sh) in an isolated sandbox for specific Go packages or tests; for Web, run single Vitest files or `e2e/*.spec.mjs` under `web/` |
| Full safety net | `make verify` | Use for test-infra changes, releases, `main` pushes, and scheduled CI; [`tests/verify.py`](../tests/verify.py) runs `gofmt`, `go vet`, docs, infra self-tests, Web unit + build, `first-run`, full Go `-race`, and full E2E, sharing this run’s private build artifacts (failed builds block consumers instead of reusing stale output); ignores `PKG`, `RUN`, `JOBS`, `RACE`, `BASE`, `E2E`, `PLAN`, `MOGU_E2E_JOBS` |
| Stress and repeat | `make test-stress` | [`tests/test-stress.sh`](../tests/test-stress.sh) runs with `MOGU_STRESS=1` across 9 named Go `-race` cases, the concurrent image test (two 5 MiB files; needs Web deps), and heavy E2E suites; pass `PKG=... RUN=... REPEAT=10` for Go-only repeats (empty matches fail) |
| Account-free sandbox demo | `make dev` | Builds `mogu` and `mogud` in a temporary sandbox and starts a loopback daemon with simulated Pi (opens TUI in a terminal; otherwise runs `mogud doctor` and `mogu --check`) |

### Options, sharding, and CPU budget

| Variable | Effect |
| --- | --- |
| `PLAN` | Set `PLAN=1` to preview the `make test` plan and reasons without running tests |
| `BASE` | Git ref for `git merge-base` in `make test` (default `HEAD`; use `BASE=main` across branch commits) |
| `PKG` / `RUN` | Targeted Go package pattern (e.g., `./internal/daemon`, `./internal/tui/...`) and `-run` regex filter |
| `RACE` | `1` forces `-race`, `0` disables it; unset lets `make test` decide from concurrency/lifecycle edits |
| `E2E` | `0` skips affected browser E2E; `1` or unset (default) runs affected `e2e/*.spec.mjs` specs |
| `REPEAT` | Positive integer `-count=N` for targeted `-race` repeats in `make test-stress` |
| `JOBS` | `go-test.sh` shard concurrency (`1..32`); pass `JOBS=1` to disable sharding when checking order sensitivity |
| `MOGU_CPUS` | Logical CPU limit for `local-cpu.sh` (positive integer or `all`) |
| `MOGU_E2E_JOBS` | Concurrent browser sandboxes in `e2e.sh` (`1..8`; default scales with `MOGU_CPUS`, max `6`) |
| `MOGU_E2E_SHOTS` | `0` disables optional E2E screenshots; `1` (default) writes them to `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | Set `MOGU_KEEP_E2E=1` to keep full sandboxes even when tests pass |
| `MOGU_CHROMIUM` | Path to Chromium/Chrome executable (overrides cached Playwright Chromium) |

- **Infrastructure self-tests ([`tests/test-infra.sh`](../tests/test-infra.sh)):** Checks shell syntax and exercises Go execution, planning, orchestration, browser scheduling, and sandbox cleanup without launching a browser; included on runner changes and in `make verify`.
- **Go sharding ([`tests/go-test.sh`](../tests/go-test.sh), [`tests/test-shards.py`](../tests/test-shards.py)):** Hot packages (`./internal/daemon`, `./internal/tui`, plus `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` when targeted alone) compile once and balance top-level tests using cached timings under `GOCACHE/mogu-shards` (load balancing only; never selects which tests run).
- **CPU budget ([`tests/local-cpu.sh`](../tests/local-cpu.sh)):** On Linux with `taskset`, interactive checks default to `ceil(available/2)` CPUs at `nice -n 10`. With more than two CPUs, `make verify` reserves `ceil(available/8)` CPUs and uses the rest at `nice -n 5`; with four or fewer budgeted CPUs, Web units finish before builds start. `MOGU_CPUS` never widens an existing affinity mask.

### Selection and fallback rules

- **Go packages:** Production edits run the package and its transitive reverse dependencies from `go list` (falling back to `./...` if discovery fails); test-only edits do not expand reverse dependencies. `./internal/archtest` runs unless all Go edits qualify for exact case selection.
- **Exact cases:** Only function-body edits in `*_test.go` qualify; Go AST must identify ordinary tests or trace test-only helpers to callers. Single names use anchored `go test -run` and confirm the exact test starts; multiple names are verified against the test binary’s list. Missing names widen to the whole package; test failures propagate without retry.
- **Automatic `-race`:** Production edits in `internal/daemon`, `internal/daemon/backend/pi`, and `internal/daemon/backend/codex`, plus `internal/daemon` lifecycle tests prefixed `route_`, `binding_`, or `logical_`, enable `-race`. Elsewhere the planner checks concurrency/lifecycle packages and synchronization before and after the edit without spreading `-race` to all reverse dependencies.
- **Web units, types, and E2E:** Single-source edits run [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) to combine related tests and explicit guards (`security.test.ts`, `backend-boundary.test.ts`, `themes.test.ts`; missing guards fail the run); multiple sources or no matches run all Web units. Local `npm run typecheck` reuses incremental analysis under `node_modules` only when it acquires a nonblocking `flock`, otherwise running uncached. E2E runs mapped specs, falling back to all E2E on unmapped `web/src/` sources or missing mapped specs.

## Sandbox isolation

Never call real models, read personal credentials or sessions, hit real quota endpoints, or touch a running external daemon (`mogud`). Always isolate `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, and `CODEX_HOME`.

- **Sandbox helper ([`tests/e2e-env.sh`](../tests/e2e-env.sh)):** Source in a dedicated Bash shell (sourcing twice in the same shell fails). It strips exported caller variables while keeping Go build caches (`GOCACHE`, `GOMODCACHE`) and browser/sandbox knobs (`MOGU_KEEP_E2E`, `MOGU_CHROMIUM`, `PLAYWRIGHT_BROWSERS_PATH`, `PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`); creates a private `/tmp/mogu-e2e.*` root (`MOGU_E2E`); isolates `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`, `CLAUDE_CONFIG_DIR`, and XDG paths; and points `PI_BIN` to `tests/fake_rpc.py`. It leaves `CODEX_HOME` uncreated unless a fixture creates it so Pi-only tests cannot discover a host Codex install.
- **Managed sandbox daemon:** `mogu_daemon_start` starts the sandbox copy of `mogud` on `127.0.0.1:0` with `--no-plan-usage` (never forwarding arbitrary flags). `mogu_daemon_stop` delegates to [`tests/e2e-stop.py`](../tests/e2e-stop.py), verifying Linux `pidfd` plus `/proc/<pid>/exe`, `/proc/<pid>/cwd`, and `PPid` so PID reuse cannot signal an external daemon.
- **Diagnostics and cleanup:** Passing runs auto-clean. Failures prune binaries, caches, and state while preserving top-level `*.log`, `*.err`, `*.out`, `*.txt`, `wire.jsonl`, and `shots/`. Override `mogu_e2e_stop` for extra children instead of replacing the `EXIT` trap, and never stop or restart a daemon you did not start.

| Fake backend | Role |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | Deterministic Pi JSONL RPC fixture (no real Pi, model, or tool calls) |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | Offline Codex App Server JSONL peer (refuses to run outside `/tmp/mogu-e2e.*`) |
| [`tests/fake_agy_acp.py`](../tests/fake_agy_acp.py) | Offline Antigravity CLI (`agy models` and `agy acp` JSON-RPC 2.0) fixture writing SQLite + protobuf sessions under the isolated store root |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | Minimal blank Pi RPC fixture (writes header/settings only before the first prompt; rejects unknown models) |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | In-process fake driver for unit and execution tests (deterministic IDs, capabilities, idle-proof errors) |

## Web tests and E2E

`web/` is a standalone npm project; [`web/package.json`](../web/package.json) requires Node.js `^22.22.2 || ^24.15.0 || >=26.0.0` (CI uses Node 22). Pure-Go builds of `mogu` and `mogud` without embedded Web do not need Node; `make build` embeds Web assets and requires Node.js and npm. Start at the repository root:

```sh
cd web
npm ci
npm test                 # Vitest unit tests (including contract.test.ts and backend-boundary.test.ts)
npm run typecheck        # vue-tsc --noEmit (types only)
npm run build            # vue-tsc --noEmit && vite build
```

- **Protocol and boundary guards:** `TestWebProtocolTypesUpToDate` in `internal/proto/gen_ts_test.go` verifies `web/src/protocol/types.generated.ts` matches Go definitions (run `go generate ./internal/proto` at the repository root when stale). `web/tests/contract.test.ts` checks protocol constants, RPC/event maps, and field constraints; `web/tests/backend-boundary.test.ts` prevents backend or provider names from leaking into client code or copy.
- **Browser E2E ([`web/scripts/e2e.sh`](../web/scripts/e2e.sh), [`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh)):** Uses cached Playwright Chromium or `MOGU_CHROMIUM` and never downloads a browser. Unless given this run’s artifacts, it builds `mogud` and Vite output once (prebuilding the shared RPC fixture before parallel sandboxes), then isolates each selected file in its own sandbox daemon and browser: `codex-live.spec.mjs` runs solo first, followed by the longest suites up to `MOGU_E2E_JOBS` in parallel. Suites that install plugins, restart daemons, or use custom backend configs (`worker.spec.mjs`, `tools.spec.mjs`, `journey.spec.mjs`, `summary.spec.mjs`, `plugin-actions.spec.mjs`, `codex-live.spec.mjs`, `multi-backend.spec.mjs`) can therefore be mixed freely on the command line. Run from `web/`:

```bash
# Full suite (matches full CI scope, screenshots disabled)
MOGU_E2E_SHOTS=0 npm run e2e

# Key regression subset
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs

# Single spec or dual-backend routes suite
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

## CI and local reproduction

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) runs on `push` (`main` and `v*` tags), `pull_request` to `main`, a daily `schedule`, and manual `workflow_dispatch` (optional `stress`). PRs cancel superseded runs and use change-based verification; `main`, `v*`, scheduled runs, manual triggers, and `ci.yml` edits run the full gate:

- `plan`: on PRs, runs `tests/test-plan.py --range <base>...HEAD --no-go-list` to set job flags and write the summary; non-PR events set `mode=full`.
- `docs`: installs `lua5.4` and runs `python3 tests/check-docs.py`.
- `test`: full mode runs `tests/verify.py --only go`; PR mode runs `tests/test-changed.sh --range <base>...HEAD --only infra,go,first-run --ci-go-checks` (including affected `gofmt` and `go vet`).
- `web`: installs `npm ci` on Node 22; full mode runs `tests/verify.py --only web`; PR mode runs `tests/test-changed.sh --range <base>...HEAD --only web,e2e --ci-web-build`.
- `stress`: runs `make test-stress MOGU_CPUS=all` only when `stress` is enabled on manual dispatch.

Reproduce locally (requires local sockets and a Linux filesystem supporting sandbox ownership checks):

```bash
# Reproduce PR incremental verification for the current branch (add PLAN=1 to preview)
make test BASE=main

# Reproduce full main / scheduled / pre-release verification (logs in private /tmp/mogu-verify-*)
make verify

# Run the offline first-run check alone (GOPROXY=off, in a fresh unsourced shell)
bash tests/first-run.sh
```

`tests/first-run.sh` builds binaries once, then verifies `mogud init --backend`, `mogud doctor`, and a first simulated reply in parallel across isolated sandboxes for `pi`, `codex`, `agy`, and `codex,pi`.

## PTY and multi-backend checks

For manual TUI visual inspection, run [`tests/ptyshot/main.go`](../tests/ptyshot/main.go) against a sandbox daemon in a fresh Bash shell at the repository root (keep the daemon running until the last screenshot):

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

The following specialized scripts sit outside `make verify`; run each from the repository root (each creates a fresh sandbox with fake processes and cached Go dependencies):

| Command | Scope | Extra requirements |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | Discovery, cross-instance sends, and cold reopen | Go, Python |
| `bash tests/multi-backend-e2e.sh` | Wraps `tests/multi-backend/cross-client.sh --section-one`: TUI + Chromium cross-instance handoff, privacy probes, cold reopen after restart | Web deps, `MOGU_CHROMIUM` (default `/usr/bin/google-chrome-stable`) |
| `bash tests/multi-backend/cross-client.sh` | Full dual-backend TUI + Chromium cross-client suite | Web deps, `MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | Offline backup, corrupt/future-schema refusal, and rollback to `3c1007f` | Git history containing `3c1007f` and its build deps |
| `bash tests/multi-backend/trace/retention.sh` | Chromium + PTY retention during remote writer handoff | Web deps, `MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY routing, restart draft retention, `--session` file open, Pi thinking levels, automatic history load | Go, Python |

## Benchmarks and flake triage

Run benchmarks inside an isolated Bash shell with fixed iterations via `bash tests/local-cpu.sh`, and compare `ns/op` and `B/op` on the same machine (pair performance checks with `-race` tests covering retained snapshots and patch reconstruction):

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

`BenchmarkTranscriptStreaming` compares uncached and cached TUI rendering across 50 and 100 turns; `BenchmarkMultiBackendColdOpenPi` measures cold-opening an 800-message Pi session through `mogud`.

To triage flakes: pin `MOGU_CPUS` (e.g., `make verify MOGU_CPUS=8`) for consistent load; run `make test PKG=./internal/daemon JOBS=1` to check order sensitivity; use `make test-stress PKG=... RUN=... REPEAT=10` for targeted `-race` repeats; and keep first-failure logs and sandboxes with `MOGU_KEEP_E2E=1`. Mark unresolved issues as unconfirmed rather than treating a green rerun as a fix.

## Open issues and acceptance criteria

These checks fall outside routine CI. Accept only redacted evidence from separately authorized native checks using isolated test data:

- **Mogu MCP for Antigravity CLI (blocked).** An offline 1.6.4 check found a synthetic header marker in the SQLite WAL after cancellation; keep `mcpServers` empty. Before enabling, confirm in an isolated test matching the real service boundary that synthetic header values are absent from native storage, WAL, forks, backups, and logs, and that authorization expires on writer exit; native `ask_question` does not prove Mogu MCP support.
- **Model picker and sidebar titles (native verification pending).** Verify `agy models` output and latency in an authenticated test environment so a new draft shows available models within its 6-second budget. Using an unnamed multi-turn conversation with a short first input and a changed preview, verify the first input appears before opening after restart, after opening, and after reconnect, without listing starting a writer.
- **[Tool switches](configuration.md#antigravity-cli-tool-switches) (end-to-end verification pending).** Five exact names were checked offline on 1.6.4, with `manage_task` and `search_web` taken from the CLI’s built-in migration guide; isolated tests cover pending exclusions, custom names, TUI/Web confirmation, backup conflicts, and snapshots for new and resumed writers. Native verification in an authorized environment still needs to confirm actual `toolCall.name` values and hook triggering (including after uninstall); a failed `PreToolUse` hook does not guarantee execution is blocked.
- **Local architecture check (environment note).** `TestBackendBoundaries` scans even Git-ignored temporary Go files under `bin/`. If only a local checkout fails while a clean copy passes, inspect the reported path and move temporary generation outside the repository rather than weakening the guard.
