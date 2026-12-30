# Contributing to Mogu

[Documentation](README.en.md#documentation) · [Testing](docs/testing.md) · [简体中文](CONTRIBUTING.zh-CN.md)

We welcome [issues and pull requests](https://github.com/yaocccc/mogu). For larger changes, especially [roadmap](README.en.md#roadmap) work, open an issue to align first. Report vulnerabilities privately under the [security policy](SECURITY.md#reporting-a-vulnerability).

## Build and try without an account

On Linux with pidfd support, install Go 1.26+ (see `go.mod`), Bash, `make`, `git`, and Python 3.9+ (`python3`). Try Mogu from the repository root with no model account or Node.js:

```sh
make dev
```

This starts an isolated service and simulated Pi in a temporary directory. Send `hello`, then exit with `/quit` to clean up automatically. Without a terminal, the demo exits after `mogud doctor` and `mogu --check` pass.

To build `bin/mogu` and `bin/mogud` with embedded Web, also install [Node.js and npm](docs/testing.md#web-tests-and-e2e), then run `make build`.

## Where to edit and verify

- **Locate code:** Use the entry-point table in [AGENTS.md](AGENTS.md), and see [Architecture](docs/architecture.md), [Backend integration](docs/backends.md), and [Web development](web/README.md#develop).
- **Verify locally:** Run `make test` from the repository root (`BASE=main` across branch commits, `PLAN=1` to preview), or `make verify` for test-infra changes and releases. All tests run fake backends in isolated sandboxes; see the [testing guide](docs/testing.md) for case filters, stress runs, Web E2E, PTY scripts, and CI reproduction.

## Architecture and boundaries

Layering and boundaries are enforced by `internal/archtest/` and `web/tests/backend-boundary.test.ts`; see [AGENTS.md](AGENTS.md) and [Architecture](docs/architecture.md) for the full rules (pure clients vs. daemon, backend/provider code isolated in `internal/daemon/backend/`, SQLite/Lua/MCP dependency boundaries, and pre-1.0 no-migration policy).

When changing the public protocol, synchronize everything in the same commit:

- Bump `proto.Version` for incompatible changes (rejecting mismatches at handshake); ignore unknown fields and events within a version.
- Update [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md) and [docs/protocol.md](docs/protocol.md), including the protocol index.
- Run `go generate ./internal/proto` at the repository root to regenerate `web/src/protocol/types.generated.ts`, and update RPC/event maps in `web/src/protocol/types.ts` as needed.

## Documentation

Keep one authoritative page per topic, link instead of duplicating, and update bilingual pairs together:

- `README.md` (Chinese default) and `README.en.md` (English)
- `CONTRIBUTING.zh-CN.md` and `CONTRIBUTING.md`, plus `docs/*.zh-CN.md` and `docs/*.md`
- `web/README.md` (bilingual on one page, Chinese first)

Add new pages to the [documentation index](README.en.md#documentation) and the Chinese home page. Run `python3 tests/check-docs.py` in a Git checkout (requires Python 3.9+, `luac`, `sh`, and Bash) to check links, anchors, fenced code syntax, table widths, bilingual mirrors, and protocol index completeness against `internal/proto/*.go`.

## Source release checklist

Record user-visible changes under **Unreleased** in [CHANGELOG.md](CHANGELOG.md) and tag releases manually with SemVer (`vMAJOR.MINOR.PATCH`). During `0.x`, bump the minor version for breaking changes and document impact and backup steps; from `v2` onward, follow Go `/v2` module path rules. Before tagging or publishing a source archive:

1. In the release commit, set [internal/version/version.go](internal/version/version.go), [web/package.json](web/package.json), and the root version in [web/package-lock.json](web/package-lock.json) to the tag without `v`, and move **Unreleased** into a dated section in `CHANGELOG.md`.
2. Run `make verify` in a clean checkout of that commit (see [CI and local reproduction](docs/testing.md#ci-and-local-reproduction)), and check `bin/mogud --version` and `bin/mogu --version` (`proto.Version` changes only on incompatible protocol changes).
3. In release notes, list supported backends (Pi, native Codex App Server, Antigravity CLI), tested platform (Linux), and [known limitations](docs/configuration.md#known-limitations), separating simulated tests, offline handshakes, and any real inference checks.
4. Include only `bin/mogu` and `bin/mogud` in CLI archives (excluding the dev tool `bin/ptyshot`). Exclude `bin/`, sandboxes, state directories, credentials, caches, session files, and personal backend directories from source archives.
5. For an experimental Android release, increment `versionCode` in `web/android/app/build.gradle`, run `make apk`, and verify version, signature validity, and signer continuity before attaching it separately; never publish the keystore.
6. Confirm `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` work on the tagged source, omit unshipped binary download links, and confirm Chinese and English docs match.
