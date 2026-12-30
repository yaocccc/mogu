# Contributing to Mogu

[简体中文](CONTRIBUTING.zh-CN.md) · [README](README.md) · [Documentation](README.md#documentation) · [Architecture](docs/architecture.md) · [Testing](docs/testing.md)

This guide covers repository layout, development workflow, documentation standards, and source releases. `mogud` runs Pi, native Codex App Server, and Antigravity CLI (`agy acp`); `mogu` (TUI), [Mogu Web](web/README.md#use), and third-party clients all connect through the [public protocol](docs/protocol.md).

Issues and pull requests are welcome at <https://github.com/yaocccc/mogu>. For larger changes—especially [roadmap](README.md#roadmap) work—open an issue to align on direction first. Never report vulnerabilities publicly; follow the [security policy](SECURITY.md).

## Requirements

- Linux (the only platform tested so far).
- Go 1.26 (see `go.mod`).
- Bash, `make`, `git`, and `python3` for isolated sandboxes, temporary repositories, and fake backend fixtures.

Standard test suites use simulated Pi, Codex, and Antigravity CLI processes with no real model accounts or credentials. See the [Testing guide](docs/testing.md#web-tests-and-e2e) for Node.js (`^22.22.2 || ^24.15.0 || >=26.0.0`) and Chromium requirements for `web/`.

## Repository layout

```text
cmd/mogud           daemon entry point (started manually, never by clients)
cmd/mogu            terminal UI (pure protocol client)
internal/proto      public WebSocket protocol v16: methods, events, wire DTOs
internal/view       display models produced by the daemon and rendered by clients
internal/endpoint   state directory paths and local discovery record (daemon.json)
internal/secure     Noise NNpsk0 encrypted transport and record framing
internal/daemon/**  peer backends, driver/execution/catalog, handoff, MCP, plugins, toolview, quota, WS
internal/filematch  shared @file completion ranking
internal/statefile  atomic state-file read/write helpers
internal/maputil    small map helpers
internal/version    shared project version and Git build revision
internal/require    test-only assertion helpers
internal/client     headless WebSocket client library (no UI)
internal/tui/**     Bubble Tea terminal client, rendering, input, themes, tui.json
internal/archtest   dependency-direction and backend-boundary guard tests
examples/           standalone protocol client, Lua plugins, and systemd user unit
web/                Vue 3 + Tailwind CSS v4 + TypeScript SPA (see web/README.md)
tests/              fake Pi/Codex/AGY, e2e-env.sh sandbox, sharded runners, ptyshot, check-docs.py
docs/               bilingual guides, protocol reference, architecture, backends, and testing
```

## Architecture and boundaries

The architecture guards in `internal/archtest/` (`deps_test.go`, `backend_test.go`, `backend_boundary_test.go`) and `web/tests/backend-boundary.test.ts` enforce strict layering:

- **Pure clients:** `cmd/mogu`, `internal/tui/**`, and `internal/client` never import `internal/daemon`; `cmd/mogud` and `internal/daemon/**` never import `client`, `tui`, or Bubble Tea; `examples/**` imports nothing from this module.
- **Peer backends:** backend- and provider-specific logic lives exclusively under `internal/daemon/backend/`. Core daemon, TUI, and Web branch on capabilities and interfaces only; backend kind tokens (auto-scanned from `backend/*.go`) and hardcoded provider names are forbidden in string literals outside `internal/daemon/backend/` and across production Web sources.
- **Isolated dependencies:** `modernc.org/sqlite` direct imports are restricted to `internal/daemon/catalog` and the read-only `internal/daemon/backend/agy/store` adapter (transitive closure guarded by `deps_test.go`); `gopher-lua` is restricted to `internal/daemon/plugin/...`; `github.com/modelcontextprotocol/go-sdk` is restricted to `internal/daemon/mcp/...`.
- **Pre-1.0 evolution policy:** do not retain legacy data formats, old protocol fallbacks, or data migrations. Always keep native Pi/Codex/Antigravity CLI history reading, the delivery ledger (receipts and settlement), and backups before destructive changes.
- **Protocol synchronization:** bump `proto.Version` for incompatible changes (rejecting mismatches at handshake); ignore unknown fields and events within a version. Update [docs/protocol.md](docs/protocol.md), [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md) (including the protocol index), and the Web types in the same change. Run `go generate ./internal/proto` from the repository root to regenerate `web/src/protocol/types.generated.ts` from `internal/proto` and `internal/view`. Update the RPC and event maps in `web/src/protocol/types.ts` as needed.

For full dependency tables, session/catalog/MCP architecture, and the new-backend checklist, read [Architecture](docs/architecture.md) and [Backend integration](docs/backends.md). For AI agent context and invariants, see [AGENTS.md](AGENTS.md).

## Build and try without an account

```sh
make build          # bin/mogu and bin/mogud with embedded Web (requires Node.js and npm)
make dev            # runs a sandboxed loopback demo with simulated Pi (no account needed)
```

`make dev` creates a temporary home, state directory, and working directory with simulated Pi (requiring Bash, Linux with pidfd, and Python 3.9+ with pidfd). Send `hello` directly, then use `/quit` to stop the daemon and clean up. Without a TTY, it runs `mogud doctor` and `mogu --check` and exits.

## Verification

Run checks from the repository root using isolated sandboxes only (`HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`, and fake backends). Verification follows one rule — verify what changed — using the same selection engine locally and in PR CI:

| Scenario | Scope | Command |
| --- | --- | --- |
| Daily editing & PRs | Affected docs, infrastructure checks, whole Go packages and reverse dependencies (exact cases only for proven test-only changes), automatic `-race`, Web units, static guards, type checks and E2E | `make test` (`BASE=main` across branch commits; `PLAN=1` to preview) |
| Targeted debugging | Specific Go packages/tests (or single Vitest / `e2e/*.spec.mjs` under `web/`) | `make test PKG=... [RUN=...] [RACE=1]` |
| Full safety net | Full `gofmt`, `go vet`, docs, infra self-tests, Web unit + build, `first-run`, full Go `-race`, and all E2E | `make verify` (test-infra changes, releases, `main`, daily CI) |
| On-demand · Stress | Go and Web stress suites with Web dependencies installed, or Go-only repeats (an empty selection fails) | `make test-stress` or `make test-stress PKG=... RUN=... REPEAT=10` |

See the [Testing guide](docs/testing.md) for sandbox details (`tests/e2e-env.sh`), CPU budgets (`MOGU_CPUS`), CI reproduction, Web E2E isolation rules, PTY/multi-backend scripts, and benchmarks.

## Documentation

Keep every topic in a single authoritative document and link rather than duplicating. Update all affected bilingual pairs (`README`, `CONTRIBUTING`, `docs/*.md` + `docs/*.zh-CN.md`, and both sections of `web/README.md`) in the same change. Link new guides from the [README documentation table](README.md#documentation).

Run `python3 tests/check-docs.py` from a Git checkout (requires Python 3.9+, `luac`, `sh`, and Bash). It validates local links, heading anchors, fenced code syntax (`json`/`jsonl`/`sh`/`bash`/`lua`), table widths, EN/ZH heading & technical-term mirrors, and the protocol index against all non-test `internal/proto/*.go` files (such as [proto.go](internal/proto/proto.go) and [routes.go](internal/proto/routes.go)).

## Source release checklist

Record every user-visible change under **Unreleased** in [CHANGELOG.md](CHANGELOG.md). Releases are tagged manually with SemVer (`vMAJOR.MINOR.PATCH`). During `0.x`, bump the minor version for breaking changes and document impact and backup steps. From `v2` onward, follow Go major-version module path rules (`/v2`).

Before tagging or publishing a source archive:

1. In the release commit, set [internal/version/version.go](internal/version/version.go), [web/package.json](web/package.json), and the root package version in [web/package-lock.json](web/package-lock.json) to the tag without `v`, and move **Unreleased** into a dated section in `CHANGELOG.md`.
2. In a clean checkout of that commit, run full verification (`make verify`; see [CI and local reproduction](docs/testing.md#ci-and-local-reproduction)).
3. Verify `bin/mogud --version` and `bin/mogu --version` (note `mogu` also prints `proto.Version`, which changes only on incompatible protocol changes).
4. State supported backends (Pi, native Codex App Server, and Antigravity CLI), tested platform (Linux), and [known limitations](docs/configuration.md#known-limitations), clearly separating simulated tests, offline handshakes, and any real inference checks.
5. Include only `bin/mogu` and `bin/mogud` in the CLI archive (`bin/ptyshot` is a dev tool). For an experimental Android release, increment `versionCode` in `web/android/app/build.gradle`, run `make apk`, and verify the APK version, signature and signer continuity before attaching it separately. Never publish the keystore.
6. Exclude build output (`bin/`), sandboxes, daemon/client state, secrets, caches, session files, and personal backend directories from source archives.
7. Verify both `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` work against the tagged source; do not list binary download links until releases actually ship them.
8. Confirm English and Chinese documentation match cleanly.
