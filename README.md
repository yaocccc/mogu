# Mogu (蘑菇)

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

English | [简体中文](README.zh-CN.md) · [Quick start](#build-and-run) · [Web client](web/README.md#use) · [Documentation](#documentation) · [Roadmap](#roadmap)

Mogu is an open-source, lightweight, flexible agent orchestrator. A daemon runs your coding agents and keeps their sessions alive; clients connect over one open WebSocket JSON protocol so you can close a terminal and resume later, follow a live session from several devices, or build your own client.

<a id="demo"></a>

https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b

15-second demo · Simulated session · [MP4 file](docs/media/mogu.mp4)

> Mogu is under active development. Both the terminal and Web clients support [Pi](https://pi.dev/) RPC, native Codex App Server, and Antigravity CLI (`agy acp`). See [Choosing backends](docs/configuration.md#choosing-backends) before starting if you need a specific setup.

Source: <https://github.com/yaocccc/mogu> (Go module `github.com/yaocccc/mogu`). It builds two binaries:

- **`mogud`**: the daemon. Manages Pi RPC, native Codex App Server, and Antigravity CLI (`agy acp`) processes, keeps live session state and operation receipts, hosts optional Lua plugins, and serves one WebSocket protocol (RPC v16).
- **`mogu`**: the terminal UI. A pure protocol client—it never reads daemon host files or launches agents itself, so it works identically locally or over the network.

## Requirements

- Linux (the only platform developed and tested so far).
- Go 1.26+, `make`, [Node.js and npm](docs/testing.md#web-tests-and-e2e) for `make build`. The pure-Go `go install` option below omits the embedded Web client.
- Install and configure `pi`, `codex`, `agy`, or any combination on the daemon host; Mogu never logs in for you.

## Build and run

### 1. Build or install

**From a checkout** (builds `bin/mogud` and `bin/mogu`; check out a tag first to pin a version):

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build
```

`make build` strips the symbol table and debug information by default (`-s -w`). To keep them for debugging, run `make build LDFLAGS=`.

**Or with `go install`** (replace `@latest` with a tag such as `@v0.5.0` in both commands to pin a release; put `$GOBIN` or `$(go env GOPATH)/bin` on `PATH` and omit `bin/` below):

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

### 2. Choose a backend

Verify that each native CLI you want to use can answer a simple prompt on the daemon host. If you already have `mogud.json`, skip initialization; otherwise run **one** command to make your backend choice explicit:

| Backends | Command |
| --- | --- |
| Pi only | `bin/mogud init --backend pi` |
| Codex only (no Pi required) | `bin/mogud init --backend codex` |
| Antigravity CLI only | `bin/mogud init --backend agy` |
| Codex and Pi | `bin/mogud init --backend codex,pi` |

Run `bin/mogud init` interactively, or add `--dry-run` to preview JSON without writing. Initialization is optional and never overwrites an existing file. Without an explicit `backends` list, `mogud` enables Pi and auto-discovers Codex and Antigravity CLI at startup if their executables and storage directories are available. The TUI and Web each remember the last model you explicitly picked per daemon. A new draft without a selection uses that exact model on the same instance if available, otherwise the first available model in catalog order. See [Choosing backends](docs/configuration.md#choosing-backends).

### 3. Start the daemon and send a first message

Terminal 1 — run the offline local check, then start `mogud` in the foreground (`Ctrl+C` to stop):

```sh
bin/mogud doctor && bin/mogud
```

Terminal 2 — verify connectivity and protocol compatibility, then launch the TUI:

```sh
bin/mogu --check && bin/mogu
```

Without `--url` or `MOGU_URL`, `--check` tests the local daemon over its private Unix socket (no pairing), while interactive `mogu` may reconnect to the last daemon used. Neither starts `mogud` or tests a model.

- You can start chatting without adding a project. Use `bin/mogu --cwd /path/to/project` to specify a directory on the daemon host, or `/project` to add or switch projects. Check the connected host in the daemon menu at the top of the sidebar.
- Press `Ctrl+L` to pick a model, then send a simple prompt such as “Reply with hello without using tools.” The first send creates the session and may incur charges. Use `/resume` to reopen history and `/help` for shortcuts.

Want to try the TUI without a model account? Run [`make dev`](CONTRIBUTING.md#build-and-try-without-an-account) for a sandboxed demo with a simulated backend.

### 4. Optional: run the browser client

With `make build`, open the Web URL printed by `mogud` (normally `http://127.0.0.1:8765/`). No second server or local pairing is needed. **Anyone who can reach the loopback port**, including other local users and SSH forwarders, can control the daemon. Set `"localWebAutoConnect": false` in `mogud.json` and restart to require pairing on loopback.

For another device, configure a [reachable listener](docs/configuration.md#private-network), run `bin/mogud --pair`, and open the link or scan the QR code. Press `y` on the host only if the six-digit codes match. Private listeners require pairing by default. Prefix an address with `trust@` only if everyone who can reach it, including through forwards, should have Web access as the daemon user. See the [Web guide](web/README.md#use) for standalone hosting. To package the client for Android, run [`make apk`](web/README.md#android-apk).

## Features

[![The same Mogu session in a terminal, a desktop browser, and a mobile browser](docs/media/mogu-poster.webp)](#demo)

- **Persistent multi-session workspace:** tabbed sessions, streaming Markdown, tool cards, direct sends even during a compatible run, abort, and per-turn [forking](docs/guide.md#fork-from-a-turn). Disconnecting never stops running turns; multiple clients can follow the same session live.
- **Peer multi-backend routing:** choose the model, thinking level and next-turn native Codex speed locally in `/model`. Sessions stay on one instance. To switch instances, use `/handoff`, review the independent draft with its sanitized Markdown [handoff excerpt](docs/configuration.md#choosing-backends), then submit explicitly.
- **Multi-daemon tracking and quota:** built-in [plan quota](docs/configuration.md#plan-usage-and-accounts) (off by default), and live sessions from daemons you [follow on startup](docs/configuration.md#follow-on-startup).
- **Interactive dialogs & unified questionnaires:** answer backend approvals, inputs, and single- or multi-step [questionnaires](docs/guide.md#questionnaires-and-dialogs) (Pi MCP `ask_question`, native Codex `request_user_input`, and native Antigravity CLI ACP forms) from TUI or Web (first answer wins).
- **Extensible Lua plugins & declarative tool views:** opt-in daemon-side [Lua plugins](docs/plugins.md) (shared Todo, prompt templates, [Telegram notifications](docs/notifications.md), and declarative [tool views & Worker](docs/tool-views.md)) shared natively across TUI and Web.
- **Desktop & mobile Web client:** responsive drawer layout, file previews in assistant replies, and per-client local preferences.

## Security and data

- **Mogu is not a sandbox.** Any paired device can run enabled agents and tools with the daemon user’s privileges. Pair only trusted devices and revoke lost ones via `mogud pair revoke`. See [Pairing and remote access](docs/configuration.md#pairing-and-remote-access).
- **Back up state and native histories together.** `mogud` keeps config, credentials, and the session index in `~/.config/mogu` (`MOGU_STATE_DIR`), while Pi, Codex, and Antigravity CLI store conversation bodies. [Stop writes and back up both](docs/configuration.md#backup-and-restore) before upgrading or migrating, and never let another daemon or standalone CLI write the same session concurrently.
- **WebSocket encryption is not HTTPS.** `mogud` listens on loopback by default and encrypts all TCP WebSockets with Noise even over `ws://`, with no plaintext fallback. An `http://` Web page can still be tampered with in transit—use HTTP only on loopback or a trusted network, and use a trusted HTTPS/WSS reverse proxy or an [SSH tunnel](docs/configuration.md#ssh-tunnel) elsewhere. See [Private network](docs/configuration.md#private-network) and [Transport encryption](docs/protocol.md#transport-encryption).
- **Plan quota outbound control.** Built-in quota is off by default, but third-party clients may subscribe to `usage.plans` directly; start `mogud` with `--no-plan-usage` to block all quota queries.

## Bring your own client

Any language with JSON and WebSocket support can talk to `mogud`. The [protocol guide](docs/protocol.md) covers connection, Noise transport encryption, subscriptions, routed submissions, receipt recovery, and the full wire index. See [minimal-client](examples/minimal-client/main.go) for a standalone Go client with zero Mogu package imports.

## Philosophy

- **Protocol first.** Every daemon capability goes through one documented WebSocket + JSON protocol; official clients have no private channel.
- **Small, clear core.** The daemon owns processes, state, and delivery safety; clients own presentation and preferences.
- **Yours to customize.** Like Pi, Mogu favors composable extensions and replaceable clients over locked-in workflows.

## Roadmap

See [CHANGELOG.md](CHANGELOG.md) for released changes and [known limitations](docs/configuration.md#known-limitations) for current gaps. Discuss larger changes in an issue first (see [Contributing](CONTRIBUTING.md)).

| Direction | Today | Goal |
| --- | --- | --- |
| More clients | TUI and Web share [protocol v16](docs/protocol.md) with local preferences | Improve Web and the experimental Android client on equal footing with third-party clients |
| Plugin system | Trial: opt-in Lua plugins for events, commands, state, cards, summaries, and [declarative tool views](docs/tool-views.md) | Expand safe plugin-driven integrations and UI blocks |
| More backends | Peer Pi, native Codex App Server, and Antigravity CLI (`agy acp`) adapters behind `driver.Driver` | Expand Antigravity CLI optional capabilities (see [open checks](docs/testing.md#open-issues-and-acceptance-criteria)) and evaluate additional backends such as Claude Code without breaking the protocol |
| Multi-machine & relay | Multi-daemon sidebar, follow-on-startup, direct LAN/SSH/TLS proxy | Richer cross-daemon views and authenticated relay support |

## Documentation

| Audience / Task | Start here |
| --- | --- |
| **Daily use (TUI)** | [User guide](docs/guide.md) (new sessions, sidebar, `/model`, shortcuts, commands, `tui.json`) |
| **Browser client** | [Web guide](web/README.md#use) (setup, pairing, mobile layout, file previews, Web dev) |
| **Configuration & operations** | [Configuration & operations](docs/configuration.md) (backends, `mogud.json`, CLI flags, pairing, SSH/LAN, quota, systemd, backup, troubleshooting) |
| **Plugins, Worker & notifications** | [Lua plugins](docs/plugins.md) · [Tool views & Worker](docs/tool-views.md) · [Telegram notifications](docs/notifications.md) |
| **Third-party clients & wire spec** | [Protocol guide & index](docs/protocol.md) · [Minimal Go client](examples/minimal-client/main.go) |
| **Architecture & adding a backend** | [Architecture & MCP](docs/architecture.md) · [Backend integration](docs/backends.md) · [Contributing](CONTRIBUTING.md) |
| **Testing & AI agent context** | [Testing guide](docs/testing.md) · [AGENTS.md](AGENTS.md) |
| **Security & releases** | [Security policy](SECURITY.md) · [Changelog](CHANGELOG.md) |

## License

[MIT](LICENSE).
