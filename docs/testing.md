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
| Daily editing & PRs | `make test` (`make test BASE=main` across branch commits) | [`tests/test-changed.sh`](../tests/test-changed.sh) uses [`tests/test-plan.py`](../tests/test-plan.py) to select docs, infrastructure, Go, first-run, Web and browser checks from the Git diff, including untracked files, deletions and both sides of renames. |
| Preview test plan | `make test PLAN=1` (with optional `BASE=main`) | Prints the computed test plan, selected checks, and reasons without running tests. |
| Targeted debugging | `make test PKG=... [RUN=...] [RACE=1]` | Delegates directly to [`tests/go-test.sh`](../tests/go-test.sh) in an isolated sandbox for specific Go packages or tests; for Web, run single Vitest files or `e2e/*.spec.mjs` directly under `web/`. |
| Full safety net | `make verify` | Use for test infrastructure changes, releases, `main` pushes and scheduled CI, not as a required second step for ordinary PRs. [`tests/verify.py`](../tests/verify.py) shares private builds from this run with first-run, infrastructure and browser checks. A failed build blocks its consumers; it never falls back to older artifacts. |
| Stress & repeat | `make test-stress` | Requires Web dependencies and a browser. With `MOGU_STRESS=1`, all nine named Go `-race` cases and the concurrent image test (two 5 MiB files) must pass. Heavy browser suites cover live streams, history and archive. `make test-stress PKG=... RUN=... REPEAT=10` runs Go repeats only and fails if no package matches the requested tests or subtests. |

- **Selection and fallback:**
  - **Go packages:** Production edits run the entire package and its transitive reverse dependencies from `go list`, never a test-name regex. If dependency discovery fails, run `./...`. Test-only changes do not expand reverse dependencies. The `./internal/archtest` guard is included unless all Go changes qualify for exact selection.
  - **Exact cases:** Only body edits in `*_test.go` qualify. The Go AST must identify ordinary tests or trace test-only helpers to their users. Ambiguity or a whole-package requirement wins over narrowing. For one name, anchored `go test -run` must show the exact test starting; for several names, every name must appear in the test binary’s list. Missing names widen to the package. Test failures propagate without retry.
  - **Automatic `-race`:** Production edits in the exact packages `internal/daemon`, `internal/daemon/backend/pi` and `internal/daemon/backend/codex` enable race detection even when synchronization fields are declared in another file. Lifecycle tests in `internal/daemon` with the prefixes `route_`, `binding_` or `logical_` also run with `-race`. Elsewhere the planner checks concurrency and lifecycle packages and synchronization in both versions of the code. Not every reverse dependency inherits `-race`. Override with `RACE=1` or `RACE=0`.
  - **Web units:** For a single source, [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) combines related tests and explicit guards (`security.test.ts`, `backend-boundary.test.ts`, `themes.test.ts`) in one Vitest run. Missing requested guards fail the run. No related matches or multiple sources select all Web units.
  - **Types and browsers:** Local `npm run typecheck` reuses incremental analysis under `node_modules` only when it obtains a nonblocking `flock`; otherwise it runs uncached. Browser checks use mapped specs; an unmapped `web/src/` source or missing mapped spec selects all E2E.

## Make targets and CPU budget

| Target | Purpose |
| --- | --- |
| `make dev` | Builds `mogu` and `mogud` into a temporary sandbox and starts a loopback daemon with simulated Pi (opens TUI in a terminal; otherwise runs `mogud doctor` and `mogu --check`) |
| `make test` | Runs [`tests/test-changed.sh`](../tests/test-changed.sh) smart change-based verification by default (`PLAN=1`, `BASE`, `RACE`, `E2E`, `JOBS`); when `PKG` or `RUN` is set, delegates directly to [`tests/go-test.sh`](../tests/go-test.sh) for targeted Go tests |
| `make verify` | Runs [`tests/verify.py`](../tests/verify.py) full verification gate (`gofmt`, `go vet`, docs, infra self-tests, Web unit+build, `first-run`, full Go `-race`, and full E2E); ignores `PKG`, `RUN`, `JOBS`, `RACE`, `BASE`, `E2E`, `PLAN`, `MOGU_E2E_JOBS` |
| `make test-stress` | Runs [`tests/test-stress.sh`](../tests/test-stress.sh) (`MOGU_STRESS=1`), or Go-only `-race -count=REPEAT` repeats when `REPEAT` is set |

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

- **Infrastructure checks ([`tests/test-infra.sh`](../tests/test-infra.sh)):** Checks shell syntax and exercises Go execution, selection, orchestration, browser scheduling and sandbox cleanup without launching a browser. Included for relevant runner changes and in `make verify`.
- **Go test sharding ([`tests/go-test.sh`](../tests/go-test.sh), [`tests/test-shards.py`](../tests/test-shards.py)):** Compiles hot packages (`./internal/daemon`, `./internal/tui`, plus `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` when targeted alone) once and balances discovered top-level tests across shards using cached timings under `GOCACHE/mogu-shards` (the cache balances load only and never selects which tests run). Pass `JOBS=1` (e.g., `make test PKG=./internal/daemon JOBS=1`) to disable sharding when debugging test-order sensitivity.
- **Balanced local runs ([`tests/local-cpu.sh`](../tests/local-cpu.sh)):** `make build`, `make dev` and `make test` default to `ceil(available/2)` CPUs at `nice -n 10` and try `ionice -c 2 -n 6` when available. On Linux with `taskset` and a detected hybrid CPU, they try to leave half the allowed performance CPUs for the desktop. Go tests default to at most 4 shards and browser tests to at most 2 concurrent sandboxes. Use `make test JOBS=6 MOGU_E2E_JOBS=4` for higher concurrency or `MOGU_CPUS=4` to change the CPU budget. `MOGU_CPUS=all` bypasses the balanced limits and uses all allowed CPUs without widening affinity.
- **Full verification:** `make verify` keeps a separate budget. With more than two CPUs it reserves `ceil(available/8)` CPUs by default and uses the rest at `nice -n 5`. With a budget of four or fewer, Web units finish before builds start.

## CI and local reproduction

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) triggers on `push` to `main` and `v*` tags, `pull_request` to `main`, a daily `schedule`, and `workflow_dispatch` (with an optional `stress` boolean input). Pull requests cancel superseded runs and share [`tests/test-plan.py`](../tests/test-plan.py) with local `make test`, while `main`, `v*` tags, daily scheduled runs, manual triggers, and `ci.yml` edits execute full verification:

- `plan` — on PRs, runs `tests/test-plan.py --range <base>...HEAD --no-go-list` to compute job flags and write the test plan to the run summary; non-PR events set `mode=full`.
- `docs` — installs `lua5.4` and runs `python3 tests/check-docs.py`.
- `test` — full mode uses `tests/verify.py --only go`; PR mode uses `tests/test-changed.sh --range <base>...HEAD --only infra,go,first-run --ci-go-checks` with affected formatting and vet checks.
- `web` — installs dependencies with `npm ci` on Node 22. Full mode uses `tests/verify.py --only web`; PR mode uses `tests/test-changed.sh --range <base>...HEAD --only web,e2e --ci-web-build` for selected units, builds and browser specs.
- `stress` — runs `make test-stress MOGU_CPUS=all` only on `workflow_dispatch` when `stress` is enabled.

Reproduce PR CI or full CI locally (requires local sockets and a Linux filesystem supporting sandbox ownership checks):

```bash
# Reproduce PR incremental verification for the current branch (add PLAN=1 to preview)
make test BASE=main

# Reproduce full main / scheduled / release verification (logs written to private /tmp/mogu-verify-*)
make verify
```

To run the offline first-run check alone (`GOPROXY=off`), run `bash tests/first-run.sh` in a separate unsourced shell; it builds the binaries once and verifies `mogud init --backend`, `mogud doctor`, and a first simulated reply in parallel across isolated sandboxes for `pi`, `codex`, `agy`, and `codex,pi`.

## Web tests and E2E

`web/` is a separate npm project. [`web/package.json`](../web/package.json) requires Node `^22.22.2 || ^24.15.0 || >=26.0.0` (CI uses Node 22). Building `mogu` and `mogud` does not require Node. Run from `web/`:

```sh
cd web
npm ci
npm test                 # Vitest unit tests, including contract.test.ts and backend-boundary.test.ts
npm run typecheck        # vue-tsc --noEmit (types only)
npm run build            # vue-tsc --noEmit && vite build
```

`TestWebProtocolTypesUpToDate` in `internal/proto/gen_ts_test.go` checks the generated `web/src/protocol/types.generated.ts` against the Go definitions. If it is stale, run `go generate ./internal/proto` from the repository root. `web/tests/contract.test.ts` checks protocol constants, RPC and event mappings, and selected field constraints. `web/tests/backend-boundary.test.ts` guards against leaking backend or provider names into client logic or copy.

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

- **Scheduling and isolation:** Unless given this run’s artifacts, `e2e.sh` builds `mogud` and Vite output once (prebuilding the shared RPC fixture when running multiple sandboxes in parallel). In full runs, `e2e-schedule.sh` runs `codex-live.spec.mjs` solo first, then launches the longest suites early across up to `MOGU_E2E_JOBS` concurrent sandboxes. On the command line, specs that install plugins, restart daemons, or need custom backend configs — `worker.spec.mjs`, `tools.spec.mjs`, `journey.spec.mjs`, `summary.spec.mjs`, `plugin-actions.spec.mjs`, `codex-live.spec.mjs`, and `multi-backend.spec.mjs` (`--routes`) — can be combined freely with other specs: `e2e.sh` automatically isolates each selected file into its own sandbox, running `codex-live.spec.mjs` solo first and the rest in parallel up to `MOGU_E2E_JOBS`.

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
| `bash tests/multi-backend/trace/retention.sh` | Chromium + PTY retention during remote writer handoff | Web deps, `MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY routing, restart draft retention, `--session` file open, Pi thinking settings, automatic history load | Go, Python |

## Benchmarks and flake triage

Run rendering and cold-open benchmarks inside the isolated Bash shell with fixed iteration counts and `bash tests/local-cpu.sh`, then compare `ns/op` and `B/op` on the same machine:

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

`BenchmarkTranscriptStreaming` compares uncached and cached TUI transcript rendering across 50 and 100 turns; `BenchmarkMultiBackendColdOpenPi` measures cold-opening an 800-message Pi session through `mogud`. Pair performance checks with `-race` tests covering retained snapshots and patch reconstruction.

- **Flake triage:** Fix `MOGU_CPUS` (e.g., `make verify MOGU_CPUS=8`) for reproducible load, run `make test PKG=./internal/daemon JOBS=1` to check order sensitivity, and use `make test-stress PKG=... RUN=... REPEAT=10` for targeted `-race` repeats. Keep the first failure's logs and diagnostics (`MOGU_KEEP_E2E=1`); mark unresolved issues as unconfirmed rather than treating a green rerun as a fix.

## Open issues and acceptance criteria

These checks fall outside routine CI or are not yet reproducible on demand. Accept only redacted evidence from separately authorized native checks with isolated test data.

- **Mogu MCP for Antigravity CLI (blocked).** An offline 1.6.4 check found a synthetic header marker in the SQLite WAL after cancellation. Keep `mcpServers` empty until an isolated test matching the real service boundary confirms that synthetic header values are absent from native storage, WAL, forks, backups, and logs, and that authorization expires on writer exit. Native `ask_question` does not demonstrate Mogu MCP support.
- **Model picker and sidebar titles (native verification pending).** Compare the output and latency of `agy models` in an authenticated test environment with the choices shown in a new draft within its 6-second budget. Use an unnamed multi-turn conversation with a short first input and a changed preview. Verify that the first input appears before opening after restart, after opening and after reconnect. Listing must not start a writer.
- **[Tool switches](configuration.md#antigravity-cli-tool-switches) (end-to-end verification pending).** Five exact tool names were checked offline on 1.6.4. Verify in both TUI and Web that controls are read-only without opt-in, settings stay per instance and changes affect only new or resumed writers. A failed `PreToolUse` hook may allow execution.
- **Intermittent Pi snapshot failure (resolved).** The `TestPluginSessionSecondaryPiWire` race (async `readPresentation` `Actions` revision bump and non-zero `pendingHistorySeq` after a failed proof) has been fixed and verified 40/40 under `GOMAXPROCS=2` with `-race -count=40` while preserving the `Partial` assertion.
- **Local architecture check (environment-specific).** `TestBackendBoundaries` scans even Git-ignored temporary Go sources under `bin/`. A clean copy passed. If only the original checkout fails, inspect the reported path and move generation outside the repository rather than weakening the guard.
