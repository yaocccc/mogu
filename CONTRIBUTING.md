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
examples/           standalone protocol client, Lua plugins and a sample systemd service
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

Bump `proto.Version` for incompatible protocol changes and reject version mismatches during the handshake. Within a version, receivers ignore unknown fields and events. Update the [English](docs/protocol.md) and [Chinese](docs/protocol.zh-CN.md) specs and the user guide index ([English](docs/guide.md#protocol-overview), [Chinese](docs/guide.zh-CN.md#协议概览)) in the same change.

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
| Docs only | Run `python3 tests/check-docs.py` only; skip Go and Web suites. |
| L1 · Editing | A focused test (`make test PKG=... RUN=...`, a single Vitest or E2E spec) or `make test-fast`. For concurrency, use `make test-race` on the same filter or add `RACE=1`; avoid full suites while iterating. |
| L2 · Feature complete | `make test-changed` (or `BASE=main` across committed branch changes): expands Go reverse dependencies, runs affected doc or `make test-infra` checks and Web unit tests, and prints affected browser specs. Add `E2E=1` or run the suggested `e2e/*.spec.mjs` when changing browser UI. |
| L3 · Merge candidate | Run `make verify` once on the stable tree, without other heavy jobs. It runs docs, Web unit tests, Web build (with type checking), full Go `-race`, and browser E2E. |
| L4 · CI or release | Also check formatting (`gofmt`), `make build test-infra`, `go vet ./...`, and `tests/first-run.sh`. For a release, also follow the release checklist. |
| On-demand · Stress & repeat | `make test-stress` (large bursts, dense layout sweeps, long history/archive clicks, `MOGU_BENCH=1`), or `make test-stress PKG=... RUN=... REPEAT=10` for targeted flake investigation. |

`make test` and `make test-race` run all Go packages by default. Filter by package and test name regex with `make test PKG=./internal/daemon RUN=Compact`, or check a subtree with `make test-race PKG=./internal/tui/...`.

[Incremental checks](tests/test-changed.sh) compare the working tree with `HEAD` by default (staged, unstaged and non-ignored new files), or with `git merge-base` when `BASE=main` is set for multi-commit branches. Run `npm ci` in `web/` first for Web checks.

- `make test-fast` stays on directly changed focused Go cases and Vitest related tests without expanding Go reverse dependencies or running infra/browser checks. Setting `RUN` replaces fast selection with a Go test name filter.
- `make test-changed` uses `go list` to expand Go reverse dependencies automatically, narrows `tests/` script edits to `make test-infra` or the relevant fake-backend consumers (only `go.mod`, `go.sum` or core sandbox edits run all Go packages), runs `python3 tests/check-docs.py` on doc/protocol edits, and reports affected `e2e/*.spec.mjs` specs (running them when `E2E=1` is set).
- `make test-stress` opts into `MOGU_STRESS=1` and `MOGU_BENCH=1` (large streaming bursts, dense hover sweeps, heavy history/archive runs) or high-frequency race repeats via `REPEAT=N`; routine edits and PR CI skip these.

[`make verify`](tests/verify.py) checks docs, Web unit tests, the Web build (including type checking), the full Go race suite (which runs every Go test without duplicating a separate non-race pass), and browser E2E. It ignores `PKG`, `RUN`, `JOBS` and `MOGU_E2E_JOBS`. Any failed check fails the command. Find each check’s log and exit code in the private temporary directory printed by the runner.

Use `make test JOBS=1` to disable [Go test sharding](tests/test-shards.py) when debugging test order.

**CPU budget.** With Linux `taskset`, Make builds, tests and Web E2E default to the first half of the allowed logical CPUs (rounded up) and run at lower priority. Use `make test MOGU_CPUS=4` for a tighter budget or `MOGU_CPUS=all` for all allowed CPUs. `JOBS` changes only sharding. Other platforms have no guaranteed hard limit. Direct `go` commands bypass the wrapper; to apply it, for example, run `bash tests/local-cpu.sh go vet ./...`.

For reproduction, fix the [CPU budget](tests/local-cpu.sh), e.g. `make verify MOGU_CPUS=8`. Keep the first failure, isolate the case and check order and load. Mark unresolved failures as such; a passing rerun does not change the original result.

### Reproduce CI checks

Run from the repository root in a **dedicated Bash shell**. [tests/e2e-env.sh](tests/e2e-env.sh) replaces the exported environment, preserves Go caches, clears client addresses and credentials and sets `PI_BIN` to the fake Pi. It isolates `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR` and `CODEX_HOME`. The Codex directory stays absent until a fixture creates it, so Pi tests cannot accidentally discover a local Codex installation.

[CI](.github/workflows/ci.yml) triggers on `push` only for `main` and `v*` tags, on `pull_request` to `main`, and on manual `workflow_dispatch`, avoiding duplicate runs on PR branches and automatically cancelling superseded PR runs. Pull requests skip unaffected jobs by changed paths (docs-only runs `docs`, Web-only skips Go, TUI-only skips Web), while `main`, release tags and manual dispatches run the full suite. The Go job checks formatting, builds binaries, runs `make test-infra`, `go vet ./...`, sharded `make test-race MOGU_CPUS=all`, and `tests/first-run.sh`; the stress job runs only when `stress` is selected on `workflow_dispatch`. `make test-infra` builds the sandbox daemon and checks exit cleanup and PID validation with `tests/e2e-env-test.sh`; it does not need a browser. The tests need local sockets and a Linux filesystem with verifiable ownership of the sandbox and its ancestors.

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
make build test-infra
go vet ./...
make test-race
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

On `main` pushes, release tags, and pull requests touching Web or daemon code, CI runs all `e2e/*.spec.mjs` with the runner’s Chrome, screenshots disabled and the runner’s full CPU budget (`MOGU_CPUS=all`). The full run builds once and gives each suite its own sandboxed daemon and simulated Pi and Codex backends.

Run these commands from `web/`. Tests use cached Playwright Chromium or the executable in `MOGU_CHROMIUM` without downloading a browser. Set `MOGU_KEEP_E2E=1` to keep successful sandboxes. Heavy bulk-history and full-archive-click stress modes run only with `MOGU_STRESS=1`.

```bash
# Full suite (same scope as CI)
MOGU_E2E_SHOTS=0 npm run e2e

# Key regressions only (Bash, serial)
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs
```

A protocol change must update `web/src/protocol/types.ts` in the same change; `npm test` fails when a Go method, event, error code or JSON field is missing there, when an interface there has a field that its Go struct lacks, or when a field's type or optionality there differs from its Go definition. Deliberate differences are listed with their reasons in `web/tests/contract.test.ts`.

## Documentation

Update the docs affected by your change. Keep both languages in sync for the project README, contribution guide, user guide, protocol, notifications and both sections of the Web README. Link new docs from the [project README](README.md#documentation) and check relative paths, heading anchors and examples.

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
8. Install instructions cover `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`. Check that both still work from the tagged source; do not document binary downloads until releases actually publish them.
9. Check that the English and Chinese documents match.
