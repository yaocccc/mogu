# Contributing to Mogu

[中文](CONTRIBUTING.zh-CN.md) · [README](README.md) · [Documentation](docs/README.md)

The daemon (`mogud`) runs Pi and native Codex App Server. The TUI (`mogu`), [browser](web/README.md) and third-party clients all use the [public protocol](docs/protocol.md). This guide covers local development, testing and source releases.

Mogu is open source and developed iteratively. Issues and pull requests are welcome at <https://github.com/yaocccc/mogu>. For larger changes, especially anything in the [roadmap](README.md#roadmap), please open an issue first so the direction can be discussed before you write the code.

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
internal/threads    session ordering
internal/statefile  state file operations
internal/require    test assertions
internal/client     WebSocket client library, no UI
internal/tui/**     Bubble Tea UI, rendering, input, themes, tui.json
internal/archtest   dependency direction tests
examples/           standalone client, backend configurations and webhook receiver
web/                browser client (Vue 3, Tailwind CSS; its own npm project, see web/README.md)
tests/              fake Pi and Codex, e2e-env.sh sandbox, ptyshot (PTY screenshot tool)
```

`internal/archtest` enforces these rules; update it when you add a package:

- `view` imports no other package of this module; `proto` imports only `view`; `endpoint` imports only `proto` and `view`.
- `cmd/mogud` and `internal/daemon/**` never depend on `client`, `tui` or Bubble Tea.
- `internal/client` never depends on `tui`, `daemon` or Bubble Tea; `cmd/mogu` and `internal/tui/**` never depend on `internal/daemon`.
- `examples/**` imports no package of this module: an example client depends only on the protocol.
- `driver`, `execution` and `catalog` stay independent of the native adapters. Keep SQLite in `internal/daemon/catalog`. The protocol, display model, drivers and clients have no SQLite dependency.
- The native backend stores the conversation. The catalog tracks identities, aliases and operation receipts. A cross-instance send creates an independent session. See [handoff and recovery](docs/protocol.md#handoff-disclosure) before changing dispatch.

Keep additions to the public protocol backward compatible. Clients ignore unknown fields and events. Bump `proto.Version` only for incompatible changes. When changing the protocol, update the [English](docs/protocol.md) and [Chinese](docs/protocol.zh-CN.md) specifications and the [user guide index](docs/guide.md#protocol-overview) in the same change. Keep the [minimal client](examples/minimal-client/main.go) independent of this module.

## Build

```sh
make build          # bin/mogu and bin/mogud
```

## Test in isolation

For local iteration, run these commands at the repository root. `make` creates and cleans up the test sandboxes automatically.

```bash
make test-fast                              # Focused feedback after an edit
make test-fast RACE=1                       # Same scope, with the Go race detector
make test-changed                           # Directly edited packages; also accepts RACE=1
make test PKG=./internal/daemon RUN=Compact  # Filter by package and test name regex
make test PKG=./internal/tui/...            # Run a package subtree
make test                                   # All Go tests
make test-race                              # All race tests; also accepts PKG and RUN
```

`make test-changed` compares the working tree with `HEAD`, including staged and non-ignored untracked files. It tests directly edited Go packages, not their dependents. Changes to `go.mod`, `go.sum` or shared test code under `tests/`, or removing a whole package, trigger all Go tests. Web code changes also run `npm test` (run `npm ci` in `web/` first). Add `RACE=1` to run Go tests with the race detector instead of running them twice.

`make test-fast` narrows that scope to top-level tests in edited `*_test.go` files and in `x_test.go` next to an edited `x.go`. Missing siblings, resource edits and deletions fall back to the whole package. For Web source edits it tries Vitest related tests, falling back to all unit tests if none match. An explicit `RUN` takes precedence over automatic filtering. Shared helpers may affect tests outside this selection. Neither incremental target runs browser tests or replaces a full regression run before merging.

Full runs and exact `PKG=./internal/daemon` or `PKG=./internal/tui` selections compile each of these packages once and shard its tests across independent sandboxes based on CPU count. Go schedules the other packages. `RUN` and package patterns use native `go test`. Successful runs save only top-level test names and timings in `GOCACHE/mogu-shards` to balance future runs, never to skip tests. Use `make test JOBS=1` to disable sharding when investigating order-dependent failures.

**Keeping the desktop responsive:** On Linux with `taskset`, Make builds, tests and Web E2E share the first half of the allowed logical CPUs (rounded up) at lower priority. Use `make test MOGU_CPUS=4` for a smaller budget, or `MOGU_CPUS=all` for all allowed CPUs. `JOBS` changes sharding, not the CPU budget. Other platforms have no guaranteed hard limit. Direct `go` commands bypass the wrapper; use e.g. `bash tests/local-cpu.sh go vet ./...` to apply it.

### Reproduce CI checks

Run from the repository root in a **dedicated Bash shell**. [tests/e2e-env.sh](tests/e2e-env.sh) replaces the exported environment, preserves Go caches, clears client addresses and credentials and sets `PI_BIN` to the fake Pi. It isolates `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR` and `CODEX_HOME`. The Codex directory stays absent until a fixture creates it, so Pi tests cannot accidentally discover a local Codex installation.

[CI](.github/workflows/ci.yml) checks formatting, builds the binaries and runs vet and both test modes on pushes and pull requests. The tests need local sockets and a Linux filesystem with verifiable ownership of the sandbox and its ancestors.

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
make build
go build ./...
go vet ./...
go test -count=1 ./...
GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s
```

Use [fake Pi](tests/fake_rpc.py), [fake Codex](tests/fake_codex_app_server.py), temporary data and fake HTTP transports. Never use live models, personal credentials, real quota endpoints or personal session data. Isolate `HOME` as well as `MOGU_STATE_DIR`.

### Manual check against a sandbox daemon

Use a fresh Bash shell at the repository root. Keep the daemon running through the last screenshot. The exit trap stops only the sandbox process started by this shell.

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
make build
go build -o bin/ptyshot ./tests/ptyshot
trap mogu_daemon_stop EXIT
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

Run these optional checks from the repository root. Each script creates a fresh sandbox with simulated native processes. They use cached Go dependencies.

| Check | Command | Additional requirements |
| --- | --- | --- |
| Discovery, cross-instance sends and cold reopen | `bash cmd/mogud/testdata/native-wire.sh` | Go and Python |
| TUI and browser on the same daemon | `bash tests/multi-backend-e2e.sh` | Web dependencies and a browser executable via `MOGU_CHROMIUM` (default `/usr/bin/google-chrome-stable`) |
| Offline backup and rollback | `bash tests/multi-backend/rollback.sh` | Git history including `3c1007f` and its build dependencies |

### Web client

`web/` is a separate npm project (Node 20.19 or newer); building `mogu` and `mogud` never needs Node. CI runs the first block on every push and pull request. Start from the repository root in a new shell. See [Web development](web/README.md#develop).

```sh
cd web
npm ci
npm test                 # unit tests, including the check of src/protocol/types.ts against the Go sources
npm run build            # type check, then the static site
```

From `web/`, the browser tests start isolated daemons with simulated Pi and Codex processes. They use a local Playwright Chromium cache or `MOGU_CHROMIUM`. They never download a browser and run outside CI.

```sh
npm run e2e              # every e2e/*.spec.mjs; screenshots stay in the sandbox directory it prints
```

A protocol change must update `web/src/protocol/types.ts` in the same change; `npm test` fails when a Go method, event, error code or JSON field is missing there.

## Documentation

Update both languages together for the project README, this guide, the [documentation index](docs/README.md), user guide, protocol and notifications. The Web README includes a Chinese section. Record new features in both README timelines using the first commit date in Beijing time. Leave unscheduled plans undated. Link new pages from the index and verify local paths, heading anchors and examples.

Check protocol names against [proto.go](internal/proto/proto.go), [routes.go](internal/proto/routes.go) and [pairing.go](internal/proto/pairing.go).

## Source release checklist

There is no release automation. Before tagging or publishing a source archive:

1. Start from a clean copy of the source (for example a fresh clone or an export into a temporary directory), not your working tree.
2. In that copy run the full isolated test block above, then the sandbox `--check`.
3. Confirm the versions: `bin/mogud --version` (daemon version in `internal/daemon/server.go`) and `bin/mogu --version` (protocol version, `proto.Version`). Bump the protocol version only for incompatible changes, and say so in the release notes.
4. State which backends are supported (Pi and native Codex App Server), which platforms were tested (Linux) and which [limitations](docs/guide.md#known-limitations) remain. Distinguish fixture tests, offline handshakes and any real inference checks.
5. Ship `bin/mogu` and `bin/mogud` only if you publish binaries; `bin/ptyshot` is a development tool and is not part of a release.
6. Exclude build output (`bin/`), sandboxes, daemon and client state, secrets, caches, session files and all personal backend directories from source archives.
7. Keep `LICENSE` unchanged, including the existing copyright notice, and keep the "ported from pi-goui" comments in the source.
8. Install instructions cover `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`. Check that both still work from the tagged source; do not document binary downloads until releases actually publish them.
9. Check that the English and Chinese documents match.
