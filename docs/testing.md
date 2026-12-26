# Testing and verification

[简体中文](testing.zh-CN.md) · [Documentation](../README.md#documentation) · [Contributing](../CONTRIBUTING.md) · [Architecture](architecture.md) · [Web development](../web/README.md#develop)

Practical reference for Mogu's sandboxed change-based verification, Make targets, CPU budget, CI parity, Web/E2E suites, PTY/multi-backend integration checks, and benchmarks. Run commands from the repository root unless noted.

## Sandbox isolation

Never touch real models, personal credentials or sessions, real quota endpoints, or a running user daemon. Always isolate `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, and `CODEX_HOME`.

- **Sandbox helper ([`tests/e2e-env.sh`](../tests/e2e-env.sh)):** Source in a dedicated Bash shell (sourcing twice in the same shell fails). It strips the caller's exported environment while preserving Go build caches (`GOCACHE`, `GOMODCACHE`) and browser/sandbox variables (`MOGU_KEEP_E2E`, `MOGU_CHROMIUM`, `MOGU_BROWSER_WS`, `PLAYWRIGHT_BROWSERS_PATH`, `PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`). It creates a private `/tmp/mogu-e2e.*` root (`MOGU_E2E`), sets isolated `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`, `CLAUDE_CONFIG_DIR`, and XDG paths, and points `PI_BIN` to `tests/fake_rpc.py`. It leaves `CODEX_HOME` uncreated until a fixture creates it so Pi-only tests cannot accidentally discover a host Codex installation.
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
| Daily editing & PRs | `make test` (`make test BASE=main` across branch commits) | [`tests/test-changed.sh`](../tests/test-changed.sh) invokes [`tests/test-plan.py`](../tests/test-plan.py) (`--format shell`, alongside `--format text`, `json`, and `github-output`) to analyze the Git diff (including adds, deletes, renames, and untracked files) and automatically runs: `tests/check-docs.py` for docs; `tests/test-infra.sh` for test-runner changes; local `gofmt -l` plus stdlib-only Go AST analysis via [`tests/internal/goimpact`](../tests/internal/goimpact/main.go) for declaration/package focusing, exported-symbol revdep pruning, exact `internal/archtest` triggers, and per-package `-race` (safe pure packages reuse Go's native cache; bypass with `NOCACHE=1`); single-boot [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) combining `--related` + `--extra` static guards and incremental `npm run typecheck`; and concurrent affected `e2e/*.spec.mjs` specs. Conservatively widens to full suite when impact is uncertain. |
| Preview test plan | `make test PLAN=1` (with optional `BASE=main`) | Prints the computed test plan, selected checks, and reasons without running tests. |
| Targeted debugging | `make test PKG=... [RUN=...] [RACE=1]` | Delegates directly to [`tests/go-test.sh`](../tests/go-test.sh) in an isolated sandbox for specific Go packages or tests (wildcards expand automatically so sharding is never bypassed); for Web, run single Vitest files or `e2e/*.spec.mjs` directly under `web/`. |
| Full safety net | `make verify` | Runs [`tests/verify.py`](../tests/verify.py) under `MOGU_CPU_PROFILE=verify` as a 3-stage zero-oversubscription pipeline: Stage 1 parallel fast pre-gates & single shared builds (`gofmt -l .`, `tests/check-docs.py`, `go vet ./...`, parallel `mogud`/`mogu`/`probe` build → `tests/test-infra.sh` and `tests/first-run.sh`, Web unit/typecheck, and parallel production + `rpcDist` bundles); Stage 2 full-budget Go `-race` alone (`MOGU_GO_VET=off`); Stage 3 full-budget `MOGU_E2E_SHOTS=0 npm run e2e` alone reusing prebuilt artifacts and pooled Chromium servers. Used for test-infrastructure changes, releases, `main` pushes, and daily scheduled CI; not required locally for normal PRs. |
| Stress & repeat | `make test-stress` | Runs [`tests/test-stress.sh`](../tests/test-stress.sh) (`MOGU_STRESS=1` Go large-burst/oversized-scan/dense-layout `-race` suites and heavy Web E2E), or `make test-stress PKG=... RUN=... REPEAT=10` for targeted `-race` repeats. |

- **Smart selection and conservative fallback:**
  - **Go AST impact analysis and revdep pruning ([`tests/internal/goimpact`](../tests/internal/goimpact/main.go)):** Stdlib-only Go analyzer atomically cached by source and toolchain hash under `GOCACHE/mogu-tools/` (falls back to conservative `go list` package expansion if unavailable). Diffs before/after declaration ASTs from Git: pure comment/format edits become semantic no-ops (still checked by local `gofmt -l`); edits to `*_test.go` or production `.go` files build an intra-package call/reference graph to focus reachable top-level tests (including `handle.go` RPC method `switch` dispatch splitting; enabled on larger packages when the focused ratio stays small, else runs the whole package). Across packages, exported-symbol/method revdep pruning skips unaffected consumers under strict "transitive production `.Imports` + 1-hop `TestImports`/`XTestImports`" semantics; backend kinds are auto-discovered from `internal/daemon/backend/<kind>.go` so edits inside a backend subtree focus downstream neutral packages (`internal/daemon`, `cmd/mogud`) onto `<kind>` and registry/multi-backend tests. Removed packages or shared test-harness changes conservatively widen to `./...`.
  - **Exact `internal/archtest` triggering:** Runs full `internal/archtest` only when `go.mod`, `internal/archtest/`, `internal/daemon/backend/*.go` factory files, added/deleted/renamed production `.go` files, or production `import`/build-tags change; focuses on `TestBackendBoundaries` (plus `TestMultiBackendNeutralWire` for `driver`/`execution`/`catalog`) for modified production files outside `backend/` with unchanged imports or test import changes outside `backend/`; skips unchanged-import edits inside `backend/<kind>/` and semantic no-ops.
  - **Per-package `-race` detection and pure-package caching:** Decides `-race` **per package** based on concurrency/lifecycle packages (`execution`, `session`, `catalog`, `handoff`, `mcp`, `driver`, `plugin`, `quota`, `pi/runtime`, `codex/rpc`, `stdiorpc`, `agy`, `agy/store`, `client`, `secure`), session-lifecycle files in `internal/daemon`/`backend/pi`/`backend/codex`, or AST concurrency primitives (`sync.*`, `sync/atomic`, `go` goroutines, `make(chan`, `.wg.Go(`, `.ops.Go(`, `.Lock(`), leaving pure rendering/parsing/config packages in standard mode. Override explicitly with `RACE=1` or `RACE=0`. Verified pure, self-contained Go packages (`PURE_CACHEABLE_GO_PKGS`) may reuse Go's native test cache (`MOGU_TEST_CACHE=1`) in non-race whole-package incremental `make test` runs (`-race`, `make verify`, wildcards, and explicit `PKG`/`RUN` always force `-count=1`); pass `NOCACHE=1` to bypass caching anytime.
  - **Web incremental and cross-module mapping:** Web source edits run single-boot [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) combining `--related` unit tests and `--extra` static guards (conservatively falling back to full `npm test` when `--related` matches 0 files); `web/tests/backend-boundary.test.ts` scopes scanning via `MOGU_BOUNDARY_FILES` to changed production Web files (full scan on `backend/*.go`, Web config, deletes, or guard test edits); `themes.test.ts` triggers only when `web/src/styles/` changes or changed files contain `var(--mg-`; [`web/tsconfig.json`](../web/tsconfig.json) enables `incremental` + `tsBuildInfoFile` for faster `npm run typecheck`. Sub-feature E2E rules map finely (e.g., `FilePreview.vue` / `filePreview.ts` → `e2e/file-preview.spec.mjs`; thinking tests were folded into `e2e/transcript.spec.mjs`). Edits to `internal/proto`, `internal/view`, `internal/daemon/backend/*.go`, `examples/plugins/*.lua`, or shared fixtures automatically trigger docs, contract/boundary guards, and affected E2E specs. Deletes and renames evaluate both old and new paths conservatively.

### AI agent daily test guidelines

AI agents (including multi-agent swarms) follow these 8 rules to keep daily feedback fast, high-signal, and reproducible:

1. **Default to the minimal sufficient scope:** Prefer `make test` (preview with `make test PLAN=1` first) or targeted `make test PKG=... RUN=...` / single Web test files rather than widening unnecessarily.
2. **Never repeat unaffected green checks:** Reuse results of checks that already passed and are unaffected by subsequent edits.
3. **Do not run full regression on every edit:** Never require `make verify` for every small edit, subtask, or commit.
4. **Match test depth to change risk:** Select unit tests, integration tests, `-race`, and browser E2E according to risk (relying on `make test`'s per-package `-race` and affected E2E mapping, overriding with `RACE=1` or `E2E=0` when warranted).
5. **Avoid concurrent duplicate heavy checks across parallel agents:** Multiple parallel agents must not run overlapping full `make verify`, full Go `-race`, or wide E2E runs at once, preventing CPU contention and false timeouts/frame-rate noise.
6. **Centralize milestone full regression:** The lead/coordinator agent runs necessary full regression (`make verify`) uniformly at appropriate milestones (e.g., after multi-branch merges, test-infrastructure changes, or before releases).
7. **Check existing coverage before adding tests:** Look for equivalent coverage first and prefer extending existing test files or table-driven cases instead of adding duplicate suites.
8. **Avoid low-value tests for trivial code:** Do not accumulate brittle or redundant tests for boilerplate or trivial forwarding; focus on observable behavior, boundary contracts, and real regressions.

## Make targets and CPU budget

| Target | Purpose |
| --- | --- |
| `make dev` | Builds `mogu` and `mogud` into a temporary sandbox and starts a loopback daemon with simulated Pi (opens TUI in a terminal; otherwise runs `mogud doctor` and `mogu --check`) |
| `make test` | Runs [`tests/test-changed.sh`](../tests/test-changed.sh) smart change-based verification by default (`PLAN=1`, `BASE`, `RACE`, `E2E`, `JOBS`, `NOCACHE=1`); when `PKG` or `RUN` is set, delegates directly to [`tests/go-test.sh`](../tests/go-test.sh) for targeted Go tests |
| `make verify` | Runs [`tests/verify.py`](../tests/verify.py) 3-stage full verification gate under `MOGU_CPU_PROFILE=verify`; strips and ignores `PKG`, `RUN`, `JOBS`, `RACE`, `BASE`, `E2E`, `PLAN`, `NOCACHE`, `MOGU_E2E_JOBS`, `MOGU_TEST_CACHE`, `MOGU_GO_VET`, `MOGU_PREBUILT_*`, and `MOGU_VITE_CACHE_DIR` |
| `make test-stress` | Runs [`tests/test-stress.sh`](../tests/test-stress.sh) (`MOGU_STRESS=1`), or targeted `-race -count=REPEAT` repeats when `REPEAT` is set |

| Variable | Effect |
| --- | --- |
| `PLAN` | Set `PLAN=1` to preview the `make test` plan and reasons without executing tests |
| `BASE` | Git ref for `git merge-base` in `make test` (default `HEAD`; use `BASE=main` across branch commits) |
| `PKG` | Targeted Go package pattern (e.g., `./internal/daemon`, `./internal/tui/...`, `./...`) |
| `RUN` | Targeted Go `-run` test-name regex filter |
| `RACE` | `1` forces `-race`, `0` disables it; unset lets `make test` decide per package from concurrency/lifecycle changes |
| `E2E` | `0` skips affected browser E2E; `1` or unset (default) runs affected `e2e/*.spec.mjs` specs automatically |
| `NOCACHE` | Set `NOCACHE=1` to bypass pure-package Go test caching in `make test` and force `-count=1` |
| `REPEAT` | Positive integer `-count=N` for targeted `-race` repeats in `test-stress` |
| `JOBS` | `1..32` shard concurrency in `go-test.sh`; `JOBS=1` disables sharding |
| `MOGU_CPU_PROFILE` | `local-cpu.sh` budget profile: `default`/unset uses `ceil(available/2)` (daily runs), `verify` uses `floor(3 * available / 4)` when `>2` CPUs (set automatically by `make verify`); explicit `MOGU_CPUS` always wins |
| `MOGU_CPUS` | Logical CPU limit for `local-cpu.sh` (positive integer or `all`, overrides `MOGU_CPU_PROFILE`) |
| `MOGU_GO_VET` | Set `MOGU_GO_VET=off` to pass `-vet=off` to `go test` (used by `verify.py` and CI after upfront `go vet ./...` passes) |
| `MOGU_E2E_JOBS` | `1..8` concurrent browser sandboxes in `e2e.sh` (default scales with `MOGU_CPUS`, auto max `6`) |
| `MOGU_E2E_SHOTS` | `0` disables optional E2E screenshots; `1` (default) writes them to `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | Set `MOGU_KEEP_E2E=1` to preserve full sandboxes even when tests pass |
| `MOGU_CHROMIUM` | Path to Chromium/Chrome executable (overrides cached Playwright Chromium) |
| `MOGU_BROWSER_WS` | External shared Chromium `wsEndpoint` (injected automatically by `e2e.sh`'s browser pool and preserved by `e2e-env.sh`) |
| `MOGU_PREBUILT_*` | Reuse prebuilt artifacts to skip redundant builds: `MOGU_PREBUILT_MOGUD`, `MOGU_PREBUILT_MOGU`, `MOGU_PREBUILT_PROBE`, `MOGU_PREBUILT_WEB_DIST`, `MOGU_PREBUILT_RPC_DIST` (paired with `MOGU_VITE_CACHE_DIR` for isolated Vite caches) |
| `MOGU_BOUNDARY_FILES` | Newline-separated list of changed production Web files passed to `web/tests/backend-boundary.test.ts` during incremental runs |

- **Test infrastructure self-tests ([`tests/test-infra.sh`](../tests/test-infra.sh)):** Reuses `MOGU_PREBUILT_MOGUD` (or builds `bin/mogud`), syntax-checks 7 shell scripts with `bash -n` plus `tests/test-shards.py` (`--with-loads`), then runs all **6** self-test suites in parallel (no browser needed): `tests/test-plan-test.py`, `tests/test-changed-test.sh`, `tests/verify-test.py`, `tests/e2e-schedule-test.sh`, `tests/e2e-env-test.sh`, and `go test -count=1 ./tests/internal/goimpact`. Triggered automatically by `make test` when test scripts or `tests/internal/goimpact/` change, and always included in `make verify`.
- **Go test sharding ([`tests/go-test.sh`](../tests/go-test.sh), [`tests/test-shards.py`](../tests/test-shards.py)):** Expands full runs and any wildcard pattern (e.g., `PKG=./...`, `./internal/...`) via `go list` before classifying hot vs. unsharded packages so sharding is never bypassed. Only `./internal/daemon` still needs process-level sharding (`internal/tui` and backend packages now run fast unsharded via `t.Parallel()`). Hot packages compile once, plan longest-first (LPT) shards via `tests/test-shards.py --with-loads` using refreshed post-parallelization seed timings and `GOCACHE/mogu-shards` history, and execute inside a unified `wait -n` work-stealing pool with bounded `GOMAXPROCS` (`2..3` per `-race` shard, `GOMAXPROCS` and `-p` capped for remaining packages) to avoid oversubscribing hybrid CPUs (the cache balances load only and never selects which tests run). Exact focused lists under 25 tests skip sharding overhead; pass `JOBS=1` (e.g., `make test PKG=./internal/daemon JOBS=1`) to disable sharding when debugging test-order sensitivity.
- **CPU budget and core ranking ([`tests/local-cpu.sh`](../tests/local-cpu.sh)):** On Linux with `taskset`, reads `/proc/self/status` `Cpus_allowed_list` (never widening an existing affinity mask) and ranks allowed CPUs on hybrid processors by `cpu_capacity` (falling back to `cpufreq/cpuinfo_max_freq`) descending before slicing so default subsets prefer P/E cores over LP-E cores, running under `nice -n 10`. Daily `make test`/`build`/`dev` defaults to `ceil(available/2)`; `make verify` sets `MOGU_CPU_PROFILE=verify` (`floor(3 * available / 4)` when `>2` CPUs); explicit `MOGU_CPUS=4` or `MOGU_CPUS=all` always wins. Direct `go` commands bypass the wrapper unless run as `bash tests/local-cpu.sh go ...`.
- **Three-stage full verification ([`tests/verify.py`](../tests/verify.py)):** When budgeted `>2` CPUs, executes three sequential zero-oversubscription stages: Stage 1 runs fast pre-gates and single shared builds in parallel (`gofmt -l .`, `tests/check-docs.py`, `go vet ./...`, `build-bins` compiling `mogud`/`mogu`/`probe` in parallel and immediately chaining `tests/test-infra.sh` and `tests/first-run.sh`, `web-unit`, `web-tsc`, and `web-dist` building production + `rpcDist` bundles in parallel with isolated `MOGU_VITE_CACHE_DIR`); Stage 2 runs full-budget `tests/go-test.sh test-race` alone (`MOGU_GO_VET=off`) so parallel `-race` tests never starve 100ms Lua budgets; Stage 3 runs full-budget browser E2E alone reusing `MOGU_PREBUILT_*` artifacts and pooled Chromium servers so frame-rate and burst assertions stay deterministic. Falls back to serial execution when `<= 2` CPUs.

## CI and local reproduction

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) triggers on `push` to `main` and `v*` tags, `pull_request` to `main`, a daily `schedule`, and `workflow_dispatch` (with an optional `stress` boolean input). Pull requests cancel superseded runs and share [`tests/test-plan.py`](../tests/test-plan.py) with local `make test`, while `main`, `v*` tags, daily scheduled runs, manual triggers, and `ci.yml` edits execute full verification:

- `plan` — on PRs, runs `tests/test-plan.py --range <base>...HEAD --no-go-list` to compute job flags and write the test plan to the run summary; non-PR events set `mode=full`.
- `docs` — installs `lua5.4` and runs `python3 tests/check-docs.py`.
- `test` — restores/saves `GOCACHE/mogu-shards` shard timings via rolling key `mogu-shards-<os>-<sha>`. In full mode, runs `gofmt -l .`, `go vet ./...`, builds `mogud`/`mogu`/`probe` once in parallel and exports `MOGU_PREBUILT_*`, then runs `tests/test-infra.sh`, `tests/first-run.sh`, and `MOGU_GO_VET=off bash tests/go-test.sh test-race` (all with `MOGU_CPUS=all`); in PR incremental mode, runs `tests/test-changed.sh --range <base>...HEAD --only infra,go,first-run --ci-go-checks` for only affected formatting/vet, infra self-tests, Go cases/packages (with per-package `-race`), and first-run checks.
- `web` — runs Node 22 `npm ci`; in full mode, compiles `mogud` in parallel with `npm test && npm run build`, then runs full `MOGU_E2E_SHOTS=0 npm run e2e` reusing `MOGU_PREBUILT_MOGUD` and `MOGU_PREBUILT_WEB_DIST`; in PR incremental mode, runs `tests/test-changed.sh --range <base>...HEAD --only web,e2e --ci-web-build` for single-boot Vitest, build (reused by E2E), and targeted `e2e/*.spec.mjs` specs.
- `stress` — runs `make test-stress MOGU_CPUS=all` only on `workflow_dispatch` when `stress` is enabled.

Reproduce PR CI or full CI locally (requires local sockets and a Linux filesystem supporting sandbox ownership checks):

```bash
# Reproduce PR incremental verification for the current branch (add PLAN=1 to preview)
make test BASE=main

# Reproduce full main / scheduled / release verification (logs written to private /tmp/mogu-verify-*)
make verify
```

To run the offline first-run check alone (`GOPROXY=off`), run `bash tests/first-run.sh` in a separate unsourced shell; it builds the binaries once (or reuses `MOGU_PREBUILT_MOGUD`/`MOGU_PREBUILT_MOGU`/`MOGU_PREBUILT_PROBE`) and verifies `mogud init --backend`, `mogud doctor`, and a first simulated reply in parallel across isolated sandboxes for `pi`, `codex`, `agy`, and `codex,pi`.

## Web tests and E2E

`web/` is a separate npm project. [`web/package.json`](../web/package.json) requires Node `^22.22.2 || ^24.15.0 || >=26.0.0` (CI uses Node 22). Building `mogu` and `mogud` does not require Node. Run from `web/`:

```sh
cd web
npm ci
npm test                 # Vitest unit tests, including contract.test.ts and backend-boundary.test.ts
npm run typecheck        # Incremental vue-tsc --noEmit (reuses node_modules/.cache/vue-tsc.tsbuildinfo)
npm run build            # vue-tsc --noEmit && vite build
```

`web/tests/contract.test.ts` fails whenever `web/src/protocol/types.ts` drifts from `internal/proto` or `internal/view` (missing methods, events, error codes, or mismatched fields/types/optionality). `web/tests/backend-boundary.test.ts` guards against leaking backend or provider names into client logic or copy (supports `MOGU_BOUNDARY_FILES` in incremental runs to scan only changed files). Incremental runs use [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) to combine related unit tests and static guards in a single Vitest boot.

Browser E2E ([`web/scripts/e2e.sh`](../web/scripts/e2e.sh), [`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh), and [`web/e2e/browser-server.mjs`](../web/e2e/browser-server.mjs)) builds `mogud` and Vite output once (or reuses `MOGU_PREBUILT_*` artifacts) and runs each suite in its own isolated sandbox daemon with fake backends backed by a pooled headless Chromium server. It uses cached Playwright Chromium or `MOGU_CHROMIUM` and never downloads a browser. Run from `web/`:

```bash
# Full suite (matches full CI scope, screenshots disabled)
MOGU_E2E_SHOTS=0 npm run e2e

# Key regression subset (auto-isolated per file, up to MOGU_E2E_JOBS concurrent sandboxes)
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,file-preview,mobile-composer,mobile-nav,worker,themes,tools,shell}.spec.mjs

# Single spec or dual-backend routes suite
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

- **Browser pool, artifact reuse, and scheduling:** `e2e.sh` builds `mogud`, Vite output, and (when multi-sandbox specs need it) the shared RPC fixture once — or reuses caller-provided `MOGU_PREBUILT_MOGUD`, `MOGU_PREBUILT_WEB_DIST`, `MOGU_PREBUILT_RPC_DIST` (and `MOGU_VITE_CACHE_DIR`). Full and multi-spec runs launch a pool of shared headless Chromium servers in parallel with builds ([`web/e2e/browser-server.mjs`](../web/e2e/browser-server.mjs): 2 servers when `MOGU_E2E_JOBS >= 4`, else 1; or reuse `MOGU_BROWSER_WS`), distributing `MOGU_BROWSER_WS` round-robin to isolated sandboxes to avoid cold Chromium launches. In full runs, [`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh) has **no solo barrier** (`codex-live.spec.mjs` runs concurrently in its own sandbox) and schedules LPT `wait -n` suites: heavy isolated specs first (`sidebar.spec.mjs`, then `plugin-actions.spec.mjs`, `transcript.spec.mjs`), batched `worker_batch` (`tools.spec.mjs` + `worker.spec.mjs`), `medium` specs (`codex-live.spec.mjs`, `multi-backend.spec.mjs`, `daemons.spec.mjs`, `mobile-composer.spec.mjs`, `mobile-nav.spec.mjs`, `summary.spec.mjs`, `themes.spec.mjs`), batched `fast_batch` (`dashboard.spec.mjs` + `secure.spec.mjs` + `smoke.spec.mjs` + `viewport.spec.mjs`), and remaining specs. On the command line, specs needing fresh project state, plugins, daemon restarts, or custom backend configs — `worker.spec.mjs`, `tools.spec.mjs`, `journey.spec.mjs`, `summary.spec.mjs`, `plugin-actions.spec.mjs`, `context.spec.mjs`, `codex-live.spec.mjs`, `multi-backend.spec.mjs` (`--routes`), and `sidebar.spec.mjs` — can be combined freely: `e2e.sh` automatically isolates each selected file into its own sandbox and runs them concurrently up to `MOGU_E2E_JOBS`. Single self-seeding specs (`archive.spec.mjs`, `file-preview.spec.mjs`) set `MOGU_NO_PRIMARY_DAEMON=1` to skip starting an unused primary `mogud`.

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
| `bash tests/context-preview.sh /tmp/context-preview` | TUI `/context` PTY capture and privacy assertions against `examples/plugins/context.lua` | Go, Python |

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

- **Mogu MCP for Antigravity CLI (blocked).** An offline 1.6.4 check found a synthetic header marker in the SQLite WAL after cancellation. Keep `mcpServers` empty until [gate M](design/agy-implementation.md#release-boundaries) is met and authorization is shown to expire on writer exit. Native `ask_question` does not demonstrate Mogu MCP support.
- **Model picker and sidebar titles (native verification pending).** Compare the output and latency of `agy models` in an authenticated test environment with the choices shown in a new draft within its 6-second budget. Use an unnamed multi-turn conversation with a short first input and a changed preview. Verify that the first input appears before opening after restart, after opening and after reconnect. Listing must not start a writer.
- **[Tool switches](configuration.md#antigravity-cli-tool-switches) (end-to-end verification pending).** Five exact tool names were checked offline on 1.6.4. Verify in both TUI and Web that controls are read-only without opt-in, settings stay per instance and changes affect only new or resumed writers. A failed `PreToolUse` hook may allow execution.
- **Intermittent Pi `/context` failure (resolved).** The `TestPluginSessionSecondaryPiWire` race (async `readPresentation` `Actions`/`Intents` revision bump and non-zero `pendingHistorySeq` after a failed proof) has been fixed and verified 40/40 under `GOMAXPROCS=2` with `-race -count=40` while preserving the `Partial` assertion.
- **Local architecture check (environment-specific).** `TestBackendBoundaries` scans even Git-ignored temporary Go sources under `bin/`. A clean copy passed. If only the original checkout fails, inspect the reported path and move generation outside the repository rather than weakening the guard.
