# Contributing to Mogu

[Documentation](README.en.md#documentation) · [Testing](docs/testing.md) · [简体中文](CONTRIBUTING.zh-CN.md)

We welcome [issues and pull requests](https://github.com/yaocccc/mogu). For larger changes, especially [roadmap](README.en.md#roadmap) work, open an issue to discuss the approach first. Report security issues privately under the [security policy](SECURITY.md#reporting-a-vulnerability).

## Build and try without an account

On Linux with pidfd support, install Go 1.26+ (see `go.mod`), Bash, `make`, `git`, and Python 3.9+ (`python3`). Try this from the repository root without a model account or Node.js:

```sh
make dev
```

This starts an isolated service and simulated Pi in a temporary directory. Send `hello` and exit with `/quit` to clean up. Without a terminal, the demo exits after `mogud doctor` and `mogu --check` pass.

To produce `bin/mogu` and `bin/mogud` with embedded Web, install [Node.js and npm](docs/testing.md#web-tests-and-e2e) as well, then run `make build`.

## Where to edit and how to verify

| Area | Primary locations |
| --- | --- |
| Daemon (`mogud`) and backend adapters | `cmd/mogud`, `internal/daemon/**` (backend/provider logic lives under `internal/daemon/backend/` only) |
| Terminal UI (TUI) and headless client | `cmd/mogu`, `internal/tui/**`, `internal/client` |
| Web client and experimental Android wrapper | `web/` (see [Web development and verification](web/README.md#develop)) |
| Protocol, display models, and encrypted transport | `internal/proto` (v16), `internal/view`, `internal/secure`, `internal/endpoint` |
| Architecture guards, test sandboxes, and docs | `internal/archtest`, `tests/`, `docs/`, `examples/` |

Run `make test` from the repository root. It selects checks using the same rules as PR CI. Backend tests use isolated sandboxes and fake programs, not personal logins or sessions.

| Goal | Command |
| --- | --- |
| See which checks would run | `make test PLAN=1` |
| Check the whole branch, including committed changes | `make test BASE=main` |
| Run one Go package, e.g. the protocol package | `make test PKG=./internal/proto` |
| Verify test infrastructure changes or a release in full | `make verify` |

See the [testing guide](docs/testing.md) for case filters, stress testing, isolation, Web E2E, PTY scripts, and CI reproduction.

## Architecture and boundaries

`internal/archtest/` (`deps_test.go`, `backend_test.go`, `backend_boundary_test.go`) and `web/tests/backend-boundary.test.ts` enforce strict layering:

- **Pure clients:** `cmd/mogu`, `internal/tui/**`, and `internal/client` never import `internal/daemon`; `cmd/mogud` and `internal/daemon/**` never import `client`, `tui`, or Bubble Tea; `examples/**` imports nothing from this module.
- **Peer backends:** backend- and provider-specific logic lives exclusively under `internal/daemon/backend/`. Core daemon, TUI, and Web branch on capabilities and interfaces only; backend kind tokens (auto-scanned from `backend/*.go`) and hardcoded provider names are forbidden outside `internal/daemon/backend/` and in production Web sources.
- **Isolated dependencies:** direct imports of `modernc.org/sqlite` are restricted to `internal/daemon/catalog` and the read-only `internal/daemon/backend/agy/store` adapter (transitive closure guarded by `deps_test.go`); `gopher-lua` is restricted to `internal/daemon/plugin/...`; `github.com/modelcontextprotocol/go-sdk` is restricted to `internal/daemon/mcp/...`.
- **Pre-1.0 evolution policy:** do not retain legacy data formats, old protocol fallbacks, or data migrations. Keep native Pi/Codex/Antigravity CLI history reading, the delivery ledger (receipts and settlement), and consistent backups before destructive changes.
- **Protocol synchronization:** bump `proto.Version` for incompatible changes (rejecting mismatches at handshake); ignore unknown fields and events within a version. Update [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md) and [docs/protocol.md](docs/protocol.md) (including the protocol index) in the same commit, run `go generate ./internal/proto` from the repository root to regenerate `web/src/protocol/types.generated.ts` (from `internal/proto` and `internal/view`), and update the RPC and event maps in `web/src/protocol/types.ts` as needed.

Read [Architecture](docs/architecture.md) and [Backend integration](docs/backends.md) for full dependency tables, session/catalog/MCP internals, and the new-backend checklist; see [AGENTS.md](AGENTS.md) for AI agent invariants.

## Documentation

Keep every topic in a single authoritative document and link rather than duplicating. Update matching bilingual pairs in the same change:

- Home pages: `README.md` (Chinese default) and `README.en.md` (English)
- Contributing guides: `CONTRIBUTING.zh-CN.md` and `CONTRIBUTING.md`
- Topic guides: `docs/*.zh-CN.md` paired with `docs/*.md`
- Web guide: `web/README.md` (bilingual on one page, Chinese first)

Link new guides from the [README documentation table](README.en.md#documentation) and the Chinese home page. Run `python3 tests/check-docs.py` in a Git checkout (requires Python 3.9+, `luac`, `sh`, and Bash) to validate local links, heading anchors, fenced code syntax (`json`/`jsonl`/`sh`/`bash`/`lua`), table widths, bilingual heading and inline-term mirrors, and protocol index completeness against all non-test `internal/proto/*.go` files (such as [proto.go](internal/proto/proto.go) and [routes.go](internal/proto/routes.go)).

## Source release checklist

Record every user-visible change under **Unreleased** in [CHANGELOG.md](CHANGELOG.md), and tag releases manually with SemVer (`vMAJOR.MINOR.PATCH`). During `0.x`, bump the minor version for breaking changes and document impact and backup steps; from `v2` onward, follow Go major-version module path rules (`/v2`).

Before tagging or publishing a source archive:

1. In the release commit, set [internal/version/version.go](internal/version/version.go), [web/package.json](web/package.json), and the root package version in [web/package-lock.json](web/package-lock.json) to the tag without `v`, and move **Unreleased** into a dated section in `CHANGELOG.md`.
2. In a clean checkout of that commit, run full verification `make verify` (see [CI and local reproduction](docs/testing.md#ci-and-local-reproduction)).
3. Verify `bin/mogud --version` and `bin/mogu --version` (`mogu` also prints `proto.Version`, which changes only on incompatible protocol changes).
4. State supported backends (Pi, native Codex App Server, and Antigravity CLI), tested platform (Linux), and [known limitations](docs/configuration.md#known-limitations), separating simulated tests, offline handshakes, and any real inference checks.
5. Include only `bin/mogu` and `bin/mogud` in the CLI archive (`bin/ptyshot` is a dev tool). For an experimental Android release, increment `versionCode` in `web/android/app/build.gradle`, run `make apk`, and verify APK version, signature validity, and signer continuity before attaching it separately; never publish the keystore.
6. Exclude build outputs (`bin/`), sandboxes, daemon/client state, credentials, caches, session files, and personal backend directories from source archives.
7. Verify `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` work on the tagged source; do not list binary download links until binaries ship, and confirm Chinese and English docs match cleanly.
