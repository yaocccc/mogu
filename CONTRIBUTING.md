# Contributing to Mogu

[中文](CONTRIBUTING.zh-CN.md) · [README](README.md)

Mogu is a daemon (`mogud`) plus a terminal client (`mogu`). Today the only backend is Pi. This guide is for contributors and maintainers of this repository.

Mogu is open source and developed iteratively. Issues and pull requests are welcome at <https://github.com/yaocccc/mogu>. For larger changes, especially anything in the [roadmap](docs/roadmap.md), please open an issue first so the direction can be discussed before you write the code.

## Requirements

- Linux (the only platform tested so far)
- Go 1.26 (see `go.mod`)
- `make`, `git`, `python3` (the tests run fake Pi processes written in Python and create temporary Git repositories)

No real Pi installation, model account or credentials are needed for development or tests.

## Layout and dependency rules

```
cmd/mogud           daemon entry point (started by hand, never by the client)
cmd/mogu            terminal client (pure client)
internal/proto      WebSocket protocol: methods, events, data types
internal/view       display model produced by the daemon, rendered by clients
internal/endpoint   state directory and discovery record (daemon.json)
internal/daemon/**  Pi processes, session locks, projections, projects, Git, WS server
internal/client     WebSocket client library, no UI
internal/tui/**     Bubble Tea UI, rendering, input, themes, tui.json
internal/archtest   dependency direction tests
examples/           example clients that depend only on the protocol
web/                browser client (Vue 3, Tailwind CSS; its own npm project, see web/README.md)
tests/              fake Pi, e2e-env.sh sandbox, ptyshot (PTY screenshot tool)
```

`internal/archtest` enforces these rules; update it when you add a package:

- `view` imports no other package of this module; `proto` imports only `view`; `endpoint` imports only `proto` and `view`.
- `cmd/mogud` and `internal/daemon/**` never depend on `client`, `tui` or Bubble Tea.
- `internal/client` never depends on `tui`, `daemon` or Bubble Tea; `cmd/mogu` and `internal/tui/**` never depend on `internal/daemon`.
- `examples/**` imports no package of this module: an example client depends only on the protocol.

The protocol only grows: new methods, events and fields must stay backward compatible, and receivers ignore unknown ones. Bump `proto.Version` only for incompatible changes. The protocol is a public contract for third-party clients: a change to it must update [docs/protocol.md](docs/protocol.md) and [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md) (and the index in the guide) in the same change, and [examples/minimal-client](examples/minimal-client/main.go) must keep importing nothing from this module. More design constraints are in [AGENTS.md](AGENTS.md).

## Build

```sh
make build          # bin/mogu and bin/mogud
```

## Test in isolation

Always source the sandbox first, **in the same shell** as the commands that follow. It points `HOME`, `MOGU_STATE_DIR` and `PI_CODING_AGENT_DIR` at a temporary directory and unsets `MOGU_URL`, `MOGU_TOKEN` and `PI_BIN`, so nothing reads or writes your real sessions, settings, credentials or daemon.

CI (`.github/workflows/ci.yml`) runs exactly this block on every push and pull request.

```sh
. tests/e2e-env.sh
test -z "$(gofmt -l .)"
make build
go vet ./...
go test -count=1 ./...
GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s
```

Tests must not call real models, read real credentials or OAuth logins, contact plan usage endpoints, or touch the user's state directory and session locks (`~/.config/mogu`), Pi's agent directory or Pi settings. Use the fake Pi (`tests/fake_rpc.py`, `tests/fake_daemon_*.py`), fake HTTP transports and temporary fixtures.

### Manual check against a sandbox daemon

```sh
. tests/e2e-env.sh
make build
mogu_daemon_start --no-plan-usage    # bin/mogud with the fake Pi, inside the sandbox
bin/mogu --check                        # prints daemon.info as JSON
mogu_daemon_stop
```

`mogu_daemon_start` / `mogu_daemon_stop` only manage the daemon recorded in the sandbox state directory. Never stop or restart a daemon you did not start for the test.

For UI changes, build the screenshot tool and drive the client in a PTY:

```sh
go build -o bin/ptyshot ./tests/ptyshot
bin/ptyshot -w 110 -h 32 -- bin/mogu -- wait:1000 key:ctrl+n wait:1200 shot
```

Check at least a small (80×24) and a large terminal, and report what you actually ran.

### Web client

`web/` is a separate npm project (Node 20.19 or newer); building `mogu` and `mogud` never needs Node. CI runs the first block on every push and pull request.

```sh
cd web
npm ci
npm test                 # unit tests, including the check of src/protocol/types.ts against the Go sources
npm run build            # type check, then the static site
```

The browser tests start their own sandbox daemon with the fake Pi. They need a Chromium from the local Playwright cache and never download one, so they are not part of CI:

```sh
npm run e2e              # every e2e/*.spec.mjs; screenshots stay in the sandbox directory it prints
```

A protocol change must update `web/src/protocol/types.ts` in the same change; `npm test` fails when a Go method, event, error code or JSON field is missing there.

## Documentation

English and Chinese documents are maintained together: `README.md` / `README.zh-CN.md`, `docs/guide.md` / `docs/guide.zh-CN.md`, `docs/roadmap.md` / `docs/roadmap.zh-CN.md`, `docs/protocol.md` / `docs/protocol.zh-CN.md`, `CONTRIBUTING.md` / `CONTRIBUTING.zh-CN.md`. Change both languages in the same change. The source of truth for protocol fields is `internal/proto/proto.go`; if code and docs disagree, the code wins and the docs are fixed.

## Source release checklist

There is no release automation. Before tagging or publishing a source archive:

1. Start from a clean copy of the source (for example a fresh clone or an export into a temporary directory), not your working tree.
2. In that copy run the full isolated test block above, then the sandbox `--check`.
3. Confirm the versions: `bin/mogud --version` (daemon version in `internal/daemon/server.go`) and `bin/mogu --version` (protocol version, `proto.Version`). Bump the protocol version only for incompatible changes, and say so in the release notes.
4. Decide what the release contains and write it in the notes: supported backend (Pi only), tested platform (Linux), known gaps from the guide.
5. Ship `bin/mogu` and `bin/mogud` only if you publish binaries; `bin/ptyshot` is a development tool and is not part of a release.
6. Do not include build output (`bin/`), sandbox directories, `tui.json`, `daemon.json`, `token`, caches, session files or anything from a personal `~/.pi`.
7. Keep `LICENSE` unchanged, including the existing copyright notice, and keep the "ported from pi-goui" comments in the source.
8. Install instructions cover `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`. Check that both still work from the tagged source; do not document binary downloads until releases actually publish them.
9. Check that the English and Chinese documents match.
