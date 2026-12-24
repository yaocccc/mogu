# Testing and verification

[简体中文](testing.zh-CN.md) · [Documentation](../README.md#documentation) · [Contributing](../CONTRIBUTING.md) · [Architecture](architecture.md) · [Web development](../web/README.md#develop)

Practical reference for Mogu's sandboxed change-based verification, Make targets, CPU budget, CI parity, Web/E2E suites, PTY/multi-backend integration checks, and benchmarks. Run commands from the repository root unless noted.

## Sandbox isolation

Never touch real models, personal credentials or sessions, real quota endpoints, or a running user daemon. Always isolate `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, and `CODEX_HOME`.

- **Sandbox helper ([`tests/e2e-env.sh`](../tests/e2e-env.sh)):** Source in a dedicated Bash shell (sourcing twice in the same shell fails). It strips the caller's exported environment while preserving Go build caches (`GOCACHE`, `GOMODCACHE`) and browser/sandbox variables (`MOGU_KEEP_E2E`, `MOGU_CHROMIUM`, `PLAYWRIGHT_BROWSERS_PATH`, `PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`). It creates a private `/tmp/mogu-e2e.*` root (`MOGU_E2E`), sets isolated `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`, `CLAUDE_CONFIG_DIR`, and XDG paths, and points `PI_BIN` to `tests/fake_rpc.py`. It leaves `CODEX_HOME` uncreated until a fixture creates it so Pi-only tests cannot accidentally discover a host Codex installation.
- **Managed sandbox daemon:** `mogu_daemon_start` launches the sandbox copy of `mogud` on `127.0.0.1:0` and always passes `--no-plan-usage` (never forwarding arbitrary flags). `mogu_daemon_stop` delegates to [`tests/e2e-stop.py`](../tests/e2e-stop.py), which verifies the Linux `pidfd` plus `/proc/<pid>/exe`, `/proc/<pid>/cwd`, and `PPid` so PID reuse can never signal another daemon.
- **Failure diagnostics and trap rules:** Sandboxes auto-clean on success. On failure, the exit trap prunes binaries, caches, and state while keeping top-level logs (`*.log`, `*.err`, `*.out`), PTY captures (`*.txt`), `wire.jsonl`, and `shots/`. Set `MOGU_KEEP_E2E=1` before sourcing or running a command to keep full sandboxes on success too. Never replace the `EXIT` trap (override `mogu_e2e_stop` for extra children) and never stop or restart a daemon you did not start.

| Fake backend | Role |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | Deterministic Pi JSONL RPC fixture (no Pi, model, or tool calls) |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | Offline Codex App Server JSONL peer (refuses to run outside `/tmp/mogu-e2e.*`) |
| [`tests/fake_agy_acp.py`](../tests/fake_agy_acp.py) | Offline Antigravity CLI (`agy models` and `agy acp` JSON-RPC 2.0) fixture writing SQLite + protobuf conversation files under the isolated store root |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | Minimal blank Pi RPC fixture (writes header/settings only until a prompt arrives; rejects unknown models) |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | In-process fake driver for unit and execution tests (deterministic IDs, capabilities, idle-proof errors) |

## Verification strategy

Mogu follows one unified rule — **verify what changed** — replacing manual multi-tier escalation and duplicate runs. Checks that already passed with no relevant changes are not re-run. Preserve first-failure evidence, assert observable outcomes and delivery side effects (request order, counts, receipts, and writes), and never weaken assertions or mask flakes with blind retries.

| Workflow | Command | Scope and selection rules |
| --- | --- | --- |
| Daily editing & PRs | `make test` (`make test BASE=main` across branch commits) | [`tests/test-changed.sh`](../tests/test-changed.sh) invokes [`tests/test-plan.py`](../tests/test-plan.py) (`--format shell`, alongside `--format text`, `json`, and `github-output`) to analyze the Git diff (including adds, deletes, renames, and untracked files) and automatically runs: `tests/check-docs.py` for docs; `tests/test-infra.sh` for test-runner changes; focused case-level or package-level Go tests plus transitive reverse deps and `internal/archtest`; automatic `-race` for concurrency and session-lifecycle edits; Web `vitest related` + static guards + `npm run typecheck`; and only affected `e2e/*.spec.mjs` specs. Conservatively widens to full package or full suite when impact is uncertain. |
| Preview test plan | `make test PLAN=1` (with optional `BASE=main`) | Prints the computed test plan, selected checks, and reasons without running tests. |
| Targeted debugging | `make test PKG=... [RUN=...] [RACE=1]` | Delegates directly to [`tests/go-test.sh`](../tests/go-test.sh) in an isolated sandbox for specific Go packages or tests; for Web, run single Vitest files or `e2e/*.spec.mjs` directly under `web/`. |
| Full safety net | `make verify` | Runs [`tests/verify.py`](../tests/verify.py) full gates: `gofmt -l .`, overlapping parallel pre-gates when >2 CPUs and `taskset` are available (`go vet ./...`, `tests/check-docs.py`, `tests/test-infra.sh`, Web `npm test` → `npm run build`, and `tests/first-run.sh`), plus parallel CPU-split full `MOGU_E2E_SHOTS=0 npm run e2e` + full Go `-race`. Used for test-infrastructure changes, releases, `main` pushes, and daily scheduled CI; not required locally for normal PRs. |
| Stress & repeat | `make test-stress` | Runs [`tests/test-stress.sh`](../tests/test-stress.sh) (`MOGU_STRESS=1` Go large-burst/oversized-scan/dense-layout `-race` suites and heavy Web E2E, plus `MOGU_BENCH=1` Web `transcript-bench`), or `make test-stress PKG=... RUN=... REPEAT=10` for targeted `-race` repeats. |

- **Smart selection and conservative fallback:**
  - **Go case-level and dependency selection:** Test-only edits (`*_test.go`) without shared helpers or `init` run only their matching top-level tests with no reverse-dependency expansion. Localized production edits in large packages (`internal/daemon`, `internal/tui`, `internal/daemon/backend/codex`, `internal/daemon/backend/pi`) focus via filename families, symbol references, and protocol constant references; shared core files, deletions, or removed packages conservatively widen to whole-package or full `./...` runs. Every Go edit also runs `./internal/archtest`.
  - **Automatic `-race` detection:** Enabled automatically for concurrency/lifecycle packages (`execution`, `session`, `catalog`, `handoff`, `mcp`, `driver`, `plugin`, `quota`, `pi/runtime`, `pi/pirpc`, `codex/rpc`, `agy`, `agy/store`, `client`, `secure`), `internal/daemon` session-lifecycle files, or any edited Go file containing `sync.*`, `sync/atomic`, `go` goroutines, `make(chan`, `.wg.Go(`, `.ops.Go(`, or `.Lock(`. Pure rendering/parsing/config edits run standard tests. Override explicitly with `RACE=1` or `RACE=0`.
  - **Web and cross-module mapping:** Web source edits run `vitest related` (conservatively falling back to full `npm test` when no tests match), static guards (`security.test.ts`, `backend-boundary.test.ts`, `themes.test.ts`), and `npm run typecheck`; CSS-only or test-only edits skip unrelated typecheck or E2E. Edits to `internal/proto`, `internal/view`, `internal/daemon/backend/*.go`, `examples/plugins/*.lua`, or shared fixtures automatically trigger docs, contract/boundary guards, and affected E2E specs. Deletes and renames evaluate both old and new paths conservatively.

## Make targets and CPU budget

| Target | Purpose |
| --- | --- |
| `make dev` | Builds `mogu` and `mogud` into a temporary sandbox and starts a loopback daemon with simulated Pi (opens TUI in a terminal; otherwise runs `mogud doctor` and `mogu --check`) |
| `make test` | Runs [`tests/test-changed.sh`](../tests/test-changed.sh) smart change-based verification by default (`PLAN=1`, `BASE`, `RACE`, `E2E`, `JOBS`); when `PKG` or `RUN` is set, delegates directly to [`tests/go-test.sh`](../tests/go-test.sh) for targeted Go tests |
| `make verify` | Runs [`tests/verify.py`](../tests/verify.py) full verification gate (`gofmt`, `go vet`, docs, infra self-tests, Web unit+build, `first-run`, full Go `-race`, and full E2E); ignores `PKG`, `RUN`, `JOBS`, `RACE`, `BASE`, `E2E`, `PLAN`, `MOGU_E2E_JOBS` |
| `make test-stress` | Runs [`tests/test-stress.sh`](../tests/test-stress.sh) (`MOGU_STRESS=1`, `MOGU_BENCH=1`), or targeted `-race -count=REPEAT` repeats when `REPEAT` is set |

| Variable | Effect |
| --- | --- |
| `PLAN` | Set `PLAN=1` to preview the `make test` plan and reasons without executing tests |
| `BASE` | Git ref for `git merge-base` in `make test` (default `HEAD`; use `BASE=main` across branch commits) |
| `PKG` | Targeted Go package pattern (e.g., `./internal/daemon`, `./internal/tui/...`, `./...`) |
| `RUN` | Targeted Go `-run` test-name regex filter |
| `RACE` | `1` forces `-race`, `0` disables it; unset lets `make test` decide automatically from concurrency/lifecycle changes |
| `E2E` | `0` skips affected browser E2E; `1` or unset (default) runs affected `e2e/*.spec.mjs` specs automatically |
| `REPEAT` | Positive integer `-count=N` for targeted `-race` repeats in `test-stress` |
| `JOBS` | `1..32` shard concurrency in `go-test.sh`; `JOBS=1` disables sharding |
| `MOGU_CPUS` | Logical CPU limit for `local-cpu.sh` (positive integer or `all`) |
| `MOGU_E2E_JOBS` | `1..8` concurrent browser sandboxes in `e2e.sh` (default scales with `MOGU_CPUS`, max `6`) |
| `MOGU_E2E_SHOTS` | `0` disables optional E2E screenshots; `1` (default) writes them to `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | Set `MOGU_KEEP_E2E=1` to preserve full sandboxes even when tests pass |
| `MOGU_CHROMIUM` | Path to Chromium/Chrome executable (overrides cached Playwright Chromium) |

- **Test infrastructure self-tests ([`tests/test-infra.sh`](../tests/test-infra.sh)):** Builds `bin/mogud` and runs all **5** runner and selector regression suites (no browser needed): `tests/test-plan-test.py`, `tests/test-changed-test.sh`, `tests/verify-test.py`, `tests/e2e-schedule-test.sh`, and `tests/e2e-env-test.sh`. Triggered automatically by `make test` when test scripts change, and always included in `make verify`.
- **Go test sharding ([`tests/go-test.sh`](../tests/go-test.sh), [`tests/test-shards.py`](../tests/test-shards.py)):** Compiles hot packages (`./internal/daemon`, `./internal/tui`, plus `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` when targeted alone) once and balances discovered top-level tests across shards using cached timings under `GOCACHE/mogu-shards` (the cache balances load only and never selects which tests run). Small exact focused lists (up to 25 tests) skip sharding overhead for faster daily feedback. Pass `JOBS=1` (e.g., `make test PKG=./internal/daemon JOBS=1`) to disable sharding when debugging test-order sensitivity.
- **CPU budget ([`tests/local-cpu.sh`](../tests/local-cpu.sh)):** On Linux with `taskset`, Make builds, tests, and Web E2E default to the first `ceil(available/2)` allowed logical CPUs under `nice -n 10` without widening an existing affinity mask. Override with `MOGU_CPUS=4` or `MOGU_CPUS=all`. Direct `go` commands bypass the wrapper unless run as `bash tests/local-cpu.sh go ...`.

## CI and local reproduction

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) triggers on `push` to `main` and `v*` tags, `pull_request` to `main`, a daily `schedule`, and `workflow_dispatch` (with an optional `stress` boolean input). Pull requests cancel superseded runs and share [`tests/test-plan.py`](../tests/test-plan.py) with local `make test`, while `main`, `v*` tags, daily scheduled runs, manual triggers, and `ci.yml` edits execute full verification:

- `plan` — on PRs, runs `tests/test-plan.py --range <base>...HEAD` to compute job flags and write the test plan to the run summary; non-PR events set `mode=full`.
- `docs` — installs `lua5.4` and runs `python3 tests/check-docs.py`.
- `test` — in full mode, runs `gofmt -l .`, `go vet ./...`, `make build`, `bash tests/test-infra.sh`, `make test PKG=./... RACE=1`, and `bash tests/first-run.sh`; in PR incremental mode, runs `tests/test-changed.sh --range <base>...HEAD --only infra,go,first-run --ci-go-checks` for only affected formatting/vet, infra self-tests, Go cases/packages (with auto `-race`), and first-run checks.
- `web` — runs Node 22 `npm ci`; in full mode, runs `npm test`, `npm run build`, and full `MOGU_E2E_SHOTS=0 npm run e2e`; in PR incremental mode, runs `tests/test-changed.sh --range <base>...HEAD --only web,e2e --ci-web-build` for affected `vitest related`, build, and targeted `e2e/*.spec.mjs` specs.
- `stress` — runs `make test-stress MOGU_CPUS=all` only on `workflow_dispatch` when `stress` is enabled.

Reproduce PR CI or full CI locally (requires local sockets and a Linux filesystem supporting sandbox ownership checks):

```bash
# Reproduce PR incremental verification for the current branch (add PLAN=1 to preview)
make test BASE=main

# Reproduce full main / scheduled / release verification (logs written to private /tmp/mogu-verify-*)
make verify
```

To run the offline first-run check alone (`GOPROXY=off`), run `bash tests/first-run.sh` in a separate unsourced shell; it builds the binaries once and verifies `mogud init --backend`, `mogud doctor`, and a first simulated reply in parallel across isolated sandboxes for `pi`, `codex`, `agy`, and `pi,codex --default codex`.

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
# Full suite (matches full CI scope, screenshots disabled)
MOGU_E2E_SHOTS=0 npm run e2e

# Key regression subset (auto-isolated per file when mixed with isolated specs)
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs

# Single spec or dual-backend routes suite
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

- **Scheduling and isolation:** `e2e.sh` builds `mogud` and Vite output once (prebuilding the shared RPC fixture when running multiple sandboxes in parallel). In full runs, `e2e-schedule.sh` runs `codex-live.spec.mjs` solo first, then launches the longest suites early across up to `MOGU_E2E_JOBS` concurrent sandboxes. On the command line, specs that install plugins, restart daemons, or need custom backend configs — `worker.spec.mjs`, `tools.spec.mjs`, `journey.spec.mjs`, `summary.spec.mjs`, `plugin-actions.spec.mjs`, `context.spec.mjs`, `codex-live.spec.mjs`, and `multi-backend.spec.mjs` (`--routes`) — can be combined freely with other specs: `e2e.sh` automatically isolates each selected file into its own sandbox, running `codex-live.spec.mjs` solo first and the rest in parallel up to `MOGU_E2E_JOBS`.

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

- **Flake triage:** Fix `MOGU_CPUS` (e.g., `make verify MOGU_CPUS=8`) for reproducible load, run `make test PKG=./internal/daemon JOBS=1` to check order sensitivity, and use `make test-stress PKG=... RUN=... REPEAT=10` for targeted `-race` repeats. Keep the first failure's logs and diagnostics (`MOGU_KEEP_E2E=1`); mark unresolved issues as unconfirmed rather than treating a green rerun as a fix.

## Open issues and acceptance criteria

These checks fall outside routine CI or are not yet reproducible on demand. Accept only redacted evidence from separately authorized native checks with isolated test data.

- **Mogu MCP for Antigravity CLI (blocked).** An offline 1.6.4 check found a synthetic header marker in the SQLite WAL after cancellation. Keep `mcpServers` empty until [gate M](design/agy-implementation.md#release-boundaries) is met and authorization is shown to expire on writer exit. Native `ask_question` does not demonstrate Mogu MCP support.
- **Model picker and sidebar titles (native verification pending).** Compare the output and latency of `agy models` in an authenticated test environment with the choices shown in a new draft within its 6-second budget. Use an unnamed multi-turn conversation with a short first input and a changed preview. Verify that the first input appears before opening after restart, after opening and after reconnect. Listing must not start a writer.
- **[Tool switches](configuration.md#antigravity-cli-tool-switches) (end-to-end verification pending).** Five exact tool names were checked offline on 1.6.4. Verify in both TUI and Web that controls are read-only without opt-in, settings stay per instance and changes affect only new or resumed writers. A failed `PreToolUse` hook may allow execution.
- **Intermittent Pi `/context` failure (resolved).** The `TestPluginSessionSecondaryPiWire` race (async `readPresentation` `Actions`/`Intents` revision bump and non-zero `pendingHistorySeq` after a failed proof) has been fixed and verified 40/40 under `GOMAXPROCS=2` with `-race -count=40` while preserving the `Partial` assertion.
- **Local architecture check (environment-specific).** `TestBackendBoundaries` scans even Git-ignored temporary Go sources under `bin/`. A clean copy passed. If only the original checkout fails, inspect the reported path and move generation outside the repository rather than weakening the guard.
