# Mogu (蘑菇)

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[Quick start](#build-and-run) · [Documentation](#documentation) · [简体中文](README.md)

Ask Codex to run tests on your computer, close the terminal, then check the results and answer questions on your phone. Mogu's background service `mogud` runs [Pi](https://pi.dev/), Codex, or Antigravity CLI on your machine. Keep it running to continue the same session in a terminal or browser.

<a id="demo"></a>

[![One session in the terminal, browser, and phone](docs/media/mogu-poster.webp)](https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b)

[15-second demo](docs/media/mogu.mp4) (English, simulated session)

<a id="requirements"></a>

## Build and run

Tested on Linux only. **Install a release** with Go 1.26+; no clone or Node.js needed:

```sh
go install github.com/yaocccc/mogu/cmd/mogud@latest
go install github.com/yaocccc/mogu/cmd/mogu@latest
```

`@latest` prefers the highest stable version tag. Go installs of **v0.5.0 and earlier** omit Web. Later releases embed Web by default; for a terminal-only setup, add `-tags noweb` after `go install`. Add `$GOBIN` (default `$(go env GOPATH)/bin`) to `PATH` and omit `bin/` below. Use the same version for both programs.

<details>
<summary>Build the latest Web client from source or try Mogu without an account</summary>

Also install Git, Bash, and Make:

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
```

- **Try it without an account:** Run [`make dev`](CONTRIBUTING.md#build-and-try-without-an-account), send `hello`, and exit with `/quit`. The simulation also needs Python 3.9+ and Linux with pidfd support.
- **Build from source:** Install [Node.js and npm](docs/testing.md#web-tests-and-e2e). Run `make build` to get `bin/mogud` with the Web client and `bin/mogu` for the terminal.

</details>

**Upgrading?** [Stop writes and back up both Mogu state and native history](docs/configuration.md#backup-and-restore) before starting. Older indexes may be rebuilt.

**Terminal 1: Start the service.** Sign in to one tool and check that `pi`, `codex`, or `agy` can reply on its own. On first use, run `bin/mogud init`, choose the tool, and confirm with `y`. Already configured? [Check the backend list](docs/configuration.md#choosing-backends) instead. Omitting it enables Pi by default.

<a id="security-and-data"></a>

On a shared host, [require Web pairing](docs/configuration.md#pairing-and-remote-access) first. By default, other local users and people reaching the loopback port through forwarding can also act with the service account's permissions.

```sh
bin/mogud doctor && bin/mogud
```

**Terminal 2: Open a session.** Leave terminal 1 running. From the same repository directory, run:

```sh
bin/mogu --check && bin/mogu
```

Or open the printed Web address. Check the chat host, choose a model with `/model`, and send “Just say hello without using tools” (charges may apply). Exit the terminal client with `/quit`, then reopen it and use `/resume` to find the session. To stop the service, press `Ctrl+C` in terminal 1. [No reply?](docs/configuration.md#troubleshooting)

## Documentation

- **Use:** [User guide](docs/guide.md#english) · [Shortcuts](docs/guide.md#key-bindings) · [Web and Android](web/README.md#use) · [Pair a phone or use SSH](docs/configuration.md#pairing-and-remote-access)
- **Configure:** [Settings](docs/configuration.md#english) · [Run at login](docs/configuration.md#systemd) · [Backup and upgrades](docs/configuration.md#backup-and-restore)
- **Extend:** [Lua plugins](docs/plugins.md#english) · [Telegram notifications](docs/notifications.md#english) · [Tool views and Worker](docs/tool-views.md#english)
- **Develop:** [Contributing](CONTRIBUTING.md#english) · [Architecture](docs/architecture.md#english) · [Add a backend](docs/backends.md#english) · [Protocol](docs/protocol.md#english) · [Testing](docs/testing.md#english)

## Roadmap

Improve Web, Android, plugins, multi-host workflows, and [Antigravity CLI support](docs/testing.md#open-issues-and-acceptance-criteria). Explore more backends and authenticated relays.

[Known limitations](docs/configuration.md#known-limitations) · [Changelog](CHANGELOG.md#english) · [Security policy](SECURITY.md#reporting-a-vulnerability)
