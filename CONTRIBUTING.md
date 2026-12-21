# Contributing to Mogu

[中文](CONTRIBUTING.zh-CN.md) · [README](README.md) · [Documentation](README.md#documentation)

This guide covers development, testing and source releases. `mogud` runs Pi and native Codex App Server; the TUI (`mogu`), [browser](web/README.md) and third-party clients connect through the [public protocol](docs/protocol.md).

Mogu is open source and developed iteratively. Issues and pull requests are welcome at <https://github.com/yaocccc/mogu>. For larger changes, especially anything in the [roadmap](README.md#roadmap), please open an issue first so the direction can be discussed before you write the code.

Do not report vulnerabilities in public issues, pull requests or discussions. Follow the [security policy](SECURITY.md).

## Requirements

- Linux (the only platform tested so far)
- Go 1.26 (see `go.mod`)
- Bash, `make`, `git` and `python3` for the sandbox, temporary repositories and backend fixtures

The standard test suites use simulated Pi and Codex processes without real model accounts or credentials. See [Web client](#web-client) for Node and browser requirements.

## Layout and dependency rules

```
cmd/mogud           daemon entry point (started by hand, never by the client)
cmd/mogu            terminal client (pure client)
internal/proto      WebSocket protocol: methods, events, data types
internal/view       display model produced by the daemon, rendered by clients
internal/endpoint   state directory and discovery record (daemon.json)
internal/daemon/**  native adapters, execution, catalog, projections, Git, notifications, WS
internal/filematch  shared @file ranking
internal/statefile  state file operations
internal/require    test assertions
internal/client     WebSocket client library, no UI
internal/tui/**     Bubble Tea UI, rendering, input, themes, tui.json
internal/archtest   dependency direction tests
examples/           standalone protocol client, backend configs and Lua plugins
web/                browser client (Vue 3, Tailwind CSS; its own npm project, see web/README.md)
tests/              fake Pi and Codex, e2e-env.sh sandbox, ptyshot (PTY screenshot tool)
```

`internal/archtest` enforces these rules; update it when you add a package:

- `view` imports no other package of this module; `proto` imports only `view`; `endpoint` imports only `proto` and `view`.
- `cmd/mogud` and `internal/daemon/**` never depend on `client`, `tui` or Bubble Tea.
- `internal/client` never depends on `tui`, `daemon` or Bubble Tea; `cmd/mogu` and `internal/tui/**` never depend on `internal/daemon`.
- `examples/**` imports no package of this module: the [minimal client](examples/minimal-client/main.go) uses only the public protocol.
- `driver`, `execution` and `catalog` stay independent of the native adapters. Keep SQLite in `internal/daemon/catalog`. The protocol, display model, drivers and clients have no SQLite dependency.

All backends are peers. They implement the same required core interface and declare optional capabilities. The mogud core (`internal/daemon` outside `backend/`), TUI and Web determine feature support only from those declarations. Keep all backend- and model-provider-specific code in `internal/daemon/backend`.

The native backend stores conversations; the catalog tracks identities, aliases and operation receipts. A cross-instance send creates a separate session. Read [handoff disclosure](docs/protocol.md#handoff-disclosure) before changing dispatch.

On Linux each Pi session writer has its own child subreaper, started from the same executable through `/proc/self/exe`. Pi still exchanges RPC directly with the daemon. The helper waits for all its descendants, including tools that detach during shutdown. An unconfirmed cleanup must block writer handoff. Sessionless probes run directly.

Before 1.0, do not preserve old data formats, old protocol behavior or fallbacks for older clients. Do not write migrations. Keep the delivery ledger (receipts and settlement) that prevents duplicate prompt delivery, support for reading native Pi and Codex history files, and backups before destructive changes.

Bump `proto.Version` for incompatible protocol changes and reject version mismatches during the handshake. Within a version, receivers ignore unknown fields and events. Update the [English](docs/protocol.md) and [Chinese](docs/protocol.zh-CN.md) specs and the user guide index ([English](docs/guide.md#protocol-overview), [Chinese](docs/guide.zh-CN.md#协议概览)) in the same change. Exception for this phased task: do not write design documents (`TASK.md` is a working file). Limit user documentation changes to removing passages about deleted behavior and making updates required by `tests/check-docs.py`.

## Build

```sh
make build          # bin/mogu and bin/mogud
```

## Try Mogu without an account

Run `make dev` from the repository root. It builds both programs using your Go caches (the first build may need to download Go dependencies) and starts a loopback daemon with a temporary home, state and project. It uses only simulated Pi, with no model calls or access to your backend accounts or sessions. The sandbox requires Bash, Linux with pidfd support, and Python 3.9 or newer with pidfd support.

In a terminal, press Enter to confirm the temporary project, then send `hello` to see a simulated reply. Use `/quit` to exit; the daemon stops and the temporary project is deleted. With no terminal, the command runs `mogud doctor` and `mogu --check` and exits without opening the TUI.

## Test in isolation

Run at the repository root. Choose checks by risk; a narrower pass is not evidence that the next level passed.

| When | What to run |
| --- | --- |
| L1 · Editing | A focused test or `make test-fast`. For concurrency, use `make test-race` with the same filter or add `RACE=1` to incremental checks. |
| L2 · Feature complete | `make test-changed` plus affected consumers and browser specs. For runner or sandbox changes, add `make test-infra` (selection, CPU split, scheduling, failure handling and sandbox lifecycle). |
| L3 · Merge candidate | Run `make verify` once on the stable tree, without other heavy jobs. This covers the five checks below, not all of CI. |
| L4 · CI or release | Check formatting, build, vet, infrastructure, first run, docs and the Web build (including type checking) as described below. For a release, also follow the release checklist. |

`make test` and `make test-race` run all Go packages by default. Filter by package and test name regex with `make test PKG=./internal/daemon RUN=Compact`, or check a subtree with `make test-race PKG=./internal/tui/...`.

`make verify` ignores `PKG` and `RUN`. It checks the docs and Web unit tests first, then runs Go tests followed by race tests alongside browser E2E. It reserves one third of the CPU budget for E2E (rounded down, minimum 2, maximum 5). It runs serially if the CPU budget or affinity support is insufficient. A failure does not stop the remaining checks, but makes the command fail. Each run prints a private temporary directory containing full logs (`.log`) and exit codes (`.exit`) for each check.

**Incremental checks.** Both targets compare the working tree with `HEAD` (including staged, unstaged and non-ignored new files). They do not run browser tests or trace reverse Go dependencies. Check docs separately with `python3 tests/check-docs.py`. Install Web dependencies with `npm ci` in `web/` before checks that need them.

- `make test-changed` runs directly changed Go packages and, for Web changes, all Web unit tests. Edits to `go.mod`, `go.sum`, non-documentation files under `tests/`, or removal of a Go package select all Go packages.
- `make test-fast` selects top-level cases in changed `*_test.go` files or the sibling `x_test.go` of a changed `x.go`. Missing tests, no recognizable Test or Fuzz, resources and deletions normally select the whole package. Shared helpers can affect other tests.
- For Web source-only changes (`.ts`, `.vue`, `.js` under `web/src/`) or test-only changes (`*.test.ts` under `web/src/` or `web/tests/`), the fast target uses Vitest related tests. Source changes also run security, backend-boundary and theme scans. Tests under `web/src/` also trigger the theme scan, even for test-only changes. Mixed Web changes, deletions, other resources or no matches run all Web unit tests. A nonempty `RUN` disables fast selection and filters Go tests.

**Files with extra consumers:**

| Change | Additional selection |
| --- | --- |
| `cmd/mogud/assets/AGENTS.md` | Tests for `cmd/mogud` (embedded template). Other `*.md`, `docs/` and root `LICENSE*` files are skipped. |
| `examples/plugins/*.lua` | Plugin package and daemon tests. The fast target narrows the daemon to plugin and tool-usage examples. |
| `internal/proto/proto.go`, `internal/proto/routes.go`, non-test Go files in `internal/view/` | `web/tests/contract.test.ts`; all Web unit tests if Web files also changed. |
| Non-test Go files directly in `internal/daemon/backend/` | `web/tests/backend-boundary.test.ts` derives backend names from filenames; all Web unit tests if Web files also changed. |
| `tests/multi-backend/trace/mixed.json` | All Go packages and all Web unit tests. |

**Sharding.** Full runs and exact selections of `./internal/daemon` or `./internal/tui` compile each of those packages once and run shards in separate sandboxes. Selecting only `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` allows up to three shards; otherwise these two use native Go scheduling. Exact package selections can shard simple top-level filters (such as `RUN=Compact` and those from `test-fast`); subtest filters, complex regexes and package patterns use native `go test`. Successful unfiltered runs save top-level test names and timings in `GOCACHE/mogu-shards` to balance shards, never to skip tests. Set `JOBS=1` to debug test order without sharding.

**CPU budget.** With Linux `taskset`, Make builds, tests and Web E2E default to the first half of the allowed logical CPUs (rounded up) and run at lower priority. Use `make test MOGU_CPUS=4` for a tighter budget or `MOGU_CPUS=all` for all allowed CPUs. `JOBS` changes only sharding. Other platforms have no guaranteed hard limit. Direct `go` commands bypass the wrapper; to apply it, for example, run `bash tests/local-cpu.sh go vet ./...`.

For comparable timings, use a fixed budget (e.g. `make verify MOGU_CPUS=8`); use `make verify MOGU_CPUS=all` for local throughput. `make verify` ignores external `JOBS` and `MOGU_E2E_JOBS`. With CPU affinity, budgets of 8 and 16 give Go/E2E splits of 6/2 and 11/5 respectively. Record the tree, environment, CPU split, per-gate and total times, and exit codes. Compare medians only across equivalent runs. Keep the first failure, isolate the case and check order and load before attributing it to product, test or environment. Mark unresolved failures as such; a passing rerun never makes the original run green.

### Reproduce CI checks

Run from the repository root in a **dedicated Bash shell**. [tests/e2e-env.sh](tests/e2e-env.sh) replaces the exported environment, preserves Go caches, clears client addresses and credentials and sets `PI_BIN` to the fake Pi. It isolates `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR` and `CODEX_HOME`. The Codex directory stays absent until a fixture creates it, so Pi tests cannot accidentally discover a local Codex installation.

[CI](.github/workflows/ci.yml) checks formatting, builds the binaries and runs the infrastructure checks, vet and both Go test modes on pushes and pull requests. `make test-infra` builds the sandbox daemon and checks exit cleanup and PID validation with `tests/e2e-env-test.sh`; it does not need a browser. The tests need local sockets and a Linux filesystem with verifiable ownership of the sandbox and its ancestors.

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
make build test-infra
go vet ./...
go test -count=1 ./...
GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s
```

Use [fake Pi](tests/fake_rpc.py), [fake Codex](tests/fake_codex_app_server.py), temporary data and fake HTTP transports. Never use live models, personal credentials, real quota endpoints or personal session data. Isolate `HOME` as well as `MOGU_STATE_DIR`.

After the Go dependencies are cached, run `bash tests/first-run.sh` from the repository root in a separate shell that has not sourced the sandbox. It runs offline and checks a first simulated reply for Pi-only, Codex-only and dual-backend setups. CI runs it in a separate step.

### Pi streaming benchmarks

In the isolated shell above, keep the iteration counts fixed so each run grows the reply by the same amount. Compare `ns/op` and `B/op` across runs on the same machine.

```bash
bash tests/local-cpu.sh go test ./internal/daemon/backend/pi/session -run '^$' -bench '^BenchmarkStreamAppend$' -benchmem -benchtime=500x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkPublishTailDelta$' -benchmem -benchtime=200x -count=5
```

The first benchmark appends batches to 256 KiB of text, thinking or tool arguments. The second publishes one character at a time against 100 and 10,000 history items, without network or rendering costs. Keep the race tests for retained snapshots and patch reconstruction alongside these measurements.

### Manual check against a sandbox daemon

Use a fresh Bash shell at the repository root. Keep the daemon running through the last screenshot. The exit trap stops only the sandbox daemon started by this shell. It removes the sandbox on success and keeps only top-level logs, PTY captures, wire traces and screenshots on failure. Set `MOGU_KEEP_E2E=1` before sourcing the helper or running a test script to keep the entire sandbox. Do not replace the exit trap.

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

See [ptyshot](tests/ptyshot/main.go) for keyboard and mouse steps. Report what you checked. Never stop or restart a daemon you did not start for the test.

### Backend integration checks

These checks are outside `make verify`. Choose by the affected behavior and run from the repository root. Each script creates a fresh sandbox with simulated native processes and uses cached Go dependencies.

| Check | Command | Additional requirements |
| --- | --- | --- |
| Discovery, cross-instance sends and cold reopen | `bash cmd/mogud/testdata/native-wire.sh` | Go and Python |
| Cross-instance handoff in the TUI and browser, then cold reopen after daemon restart | `bash tests/multi-backend-e2e.sh` | Web dependencies and a browser executable via `MOGU_CHROMIUM` (default `/usr/bin/google-chrome-stable`) |
| Offline backup and rollback | `bash tests/multi-backend/rollback.sh` | Git history including `3c1007f` and its build dependencies |

### Web client

`web/` is a separate npm project. CI uses Node 22. Use 22.22.2 or later in the 22.x line. The lockfile also allows Node 24.15+ in the 24.x line and Node 26 or newer. Building `mogu` and `mogud` does not need Node. Run these commands from the repository root in a new shell; [CI](.github/workflows/ci.yml) runs the same npm checks on pushes and pull requests. See [Web development](web/README.md#develop).

```sh
cd web
npm ci
npm test                 # unit tests, including the check of src/protocol/types.ts against the Go sources
npm run build            # type check, then the static site
```

On every push and pull request, CI runs all `e2e/*.spec.mjs` with the runner’s Chrome, screenshots disabled and a two-CPU budget. The full run builds once and gives each suite its own sandboxed daemon and simulated Pi and Codex backends.

Run these commands from `web/`. Tests use cached Playwright Chromium or the executable in `MOGU_CHROMIUM` without downloading a browser. Set `MOGU_KEEP_E2E=1` to keep successful sandboxes.

```bash
# Full suite (same scope and budget as CI)
MOGU_E2E_SHOTS=0 MOGU_CPUS=2 npm run e2e

# Key regressions only (Bash, serial)
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs
```

A protocol change must update `web/src/protocol/types.ts` in the same change; `npm test` fails when a Go method, event, error code or JSON field is missing there, when an interface there has a field that its Go struct lacks, or when a field's type or optionality there differs from its Go definition. Deliberate differences are listed with their reasons in `web/tests/contract.test.ts`.

## Documentation

Update both languages for the project README, contribution guide, user guide, protocol and notifications. Keep both language sections of the Web README in sync. In both README roadmaps, use the first commit date in Beijing time for implemented features; leave unscheduled plans undated. Link new docs from the [project README](README.md#documentation) and check relative paths, heading anchors and examples.

CI runs `python3 tests/check-docs.py` to check local links, anchors, examples, mirrored docs and the protocol index. Run it from a Git checkout with Python 3.9+, Lua 5.4's `luac`, `sh` and Bash. It checks example syntax without executing examples.

Check protocol names against [proto.go](internal/proto/proto.go), [routes.go](internal/proto/routes.go) and [pairing.go](internal/proto/pairing.go).

## Source release checklist

Record each user-visible change under **Unreleased** in the [changelog](CHANGELOG.md). Release manually using SemVer tags (`vMAJOR.MINOR.PATCH`). While on `0.x`, bump the minor version for breaking changes and document the impact and backup requirements. From `v2` onward, follow Go's major-version module path rules (for example, a `/v2` suffix).

Before tagging or publishing a source archive:

1. In the release commit, set [the shared Go version](internal/version/version.go) and [the Web package version](web/package.json) to the tag without the `v`. Update the root package version in [the npm lockfile](web/package-lock.json) as well. Move **Unreleased** into a dated version entry. A source version alone does not imply that a release exists.
2. In a clean checkout of that commit, run the full isolated test block above, the sandbox `--check`, the first-run test and the documentation check.
3. Confirm the project version with `bin/mogud --version` and `bin/mogu --version`. The independent protocol version (`proto.Version`) printed by `mogu` changes only for incompatible protocol changes; document them in the changelog.
4. State which backends are supported (Pi and native Codex App Server), which platforms were tested (Linux) and which [limitations](docs/guide.md#known-limitations) remain. Distinguish fixture tests, offline handshakes and any real inference checks.
5. Ship `bin/mogu` and `bin/mogud` only if you publish binaries; `bin/ptyshot` is a development tool and is not part of a release.
6. Exclude build output (`bin/`), sandboxes, daemon and client state, secrets, caches, session files and all personal backend directories from source archives.
7. Keep `LICENSE` unchanged, including the existing copyright notice, and keep the "ported from pi-goui" comments in the source.
8. Install instructions cover `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`. Check that both still work from the tagged source; do not document binary downloads until releases actually publish them.
9. Check that the English and Chinese documents match.
