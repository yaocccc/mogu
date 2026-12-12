# Mogu (蘑菇)

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

English | [简体中文](README.zh-CN.md)

Mogu aims to be an open-source agent orchestrator that is easy to use, lightweight and flexible. A daemon runs your coding agents and keeps their sessions alive. Clients connect to it over one open protocol, so you can close a terminal and pick up later, follow the same session from several places at once, or write a client of your own.

> **Status:** early and under active development. The daemon (`mogud`), TUI (`mogu`) and WebUI support Pi and native Codex App Server. Pi is the default. The daemon automatically discovers local Codex at startup. See the [setup and recovery guide](docs/guide.md#choosing-backends). Feedback and contributions are welcome.

Source: <https://github.com/yaocccc/mogu> (Go module `github.com/yaocccc/mogu`). It builds two programs:

- **`mogud`**: the daemon. It manages [Pi](https://pi.dev/) RPC and native Codex App Server processes, holds session write locks, keeps the live session state, and serves one WebSocket protocol.
- **`mogu`**: the terminal UI. It is a pure client: it never reads session files or starts Pi itself. Everything goes through the protocol, so it can also connect to a daemon on another machine.

## Philosophy

- **Protocol first.** Everything the daemon can do is available through one public WebSocket + JSON protocol. Any program that speaks it is a full client, and the official terminal client has no private channel.
- **Small, clear core.** The daemon owns processes, locks and session state; clients only render and send requests over one documented protocol.
- **Yours to customize.** Like Pi, Mogu is meant to be shaped by its users: the interface, behavior and integrations should be things you can extend or replace, not fixed choices.
- **A different path.** Mogu does not try to be another T3 Code, Orca or Paseo. It is closer in spirit to Pi, for people who like to tailor their own tools.

## Bring your own client

A Mogu client can be anything: a terminal UI, a web page, a mobile app, an editor plugin, a script, a chat bot. If it speaks the protocol, it can list and open sessions, stream replies, send prompts, steer, abort and answer extension dialogs, with the same capabilities as `mogu`. You do not need Go or any code from this repository, just a WebSocket library and a JSON parser in any language.

- [Protocol guide](docs/protocol.md) ([简体中文](docs/protocol.zh-CN.md)): connecting, messages, the session flow, errors and compatibility rules.
- [Minimal client](examples/minimal-client/main.go): a working client in about a hundred lines that imports nothing from this module.

The protocol is at version 1 and still growing, in backward-compatible ways only.

## Features

- Multiple sessions with tabs, streaming Markdown, tool cards, steering and follow-up messages, and abort.
- Sessions keep running after a client disconnects. Busy sessions finish in the background, and reconnecting restores your tabs.
- Several clients can follow one session and see the same state.
- Model, thinking level, and (with the optional extension) Codex fast mode, plus extension dialogs and questionnaires.
- An empty session shows a dashboard with activity, token and model usage, the Git worktree, and plan usage.
- Projects, history, and sidebar Todo items. Display settings, including the UI language (English or Simplified Chinese), are local to each client (`/setting`).
- Choose a model in the usual picker. Sending within the same backend instance continues the native session. Sending across instances creates a new session in the same tab with a visible Markdown copy of public conversation text and your new request. Switching back creates another independent session. Pi JSONL and Codex threads store the history. A private SQLite index holds references and receipts. Mogu daemons take a per-user write lock (`~/.config/mogu/locks`), so two Mogu daemons never write the same session at once. Other programs (such as `pi` started by hand) do not take part in that lock; do not let them write a session Mogu has open.

## Requirements

- Go 1.26 or newer and `make`, to build from source.
- On the daemon host, install and configure the CLI for each enabled backend: `pi`, `codex`, or both. Mogu does not log in for you.
- Linux. Development and testing happen on Linux; other platforms are untested.

## Build and run

Clone the repository and build from its root:

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build        # creates bin/mogu and bin/mogud
```

Alternatively, install both programs into `$(go env GOPATH)/bin` (the commands below then run as `mogud` and `mogu` instead of `bin/...`):

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

Start the daemon in one terminal. It runs in the foreground; stop it with `Ctrl+C`:

```sh
bin/mogud
```

When `backends` is omitted, `bin/mogud` detects local Codex and scans its history for paired clients. Use `--auto-backends=false` for Pi alone. An explicit `backends` list takes precedence.

From the repository root in a second terminal, check the connection and open the UI:

```sh
bin/mogu --check
bin/mogu
```

`mogu` never starts the daemon. If `mogud` is not running, it says so and exits with status 1. To work in another local project, use `bin/mogu --cwd /path/to/project`.

Options passed to `mogud` after `--` go to every Pi instance. Only startup options such as `--model`, `--thinking`, or `--extension` are accepted:

```sh
bin/mogud -- --thinking high
```

## Security and data

- `mogud` listens on loopback (`127.0.0.1:8765` by default). `--listen` (or `listen` in `mogud.json`) may add literal private IPv4 addresses (`10/8`, `172.16/12`, `192.168/16`) for plain `ws://` on a trusted private network; wildcards, public addresses and host names are refused. **Anyone holding a credential can run the enabled agents and their tools (read and write files, run commands) as the daemon user.** Mogu is not a sandbox.
- The local TUI connects through a private Unix socket in the state directory and needs no pairing. The daemon's private token never travels over TCP.
- Every other client (a remote TUI, the WebUI, scripts) must be **paired**: run `bin/mogud --pair` on the daemon host, enter the 7-digit PIN on the device, compare the 6-digit check code on both sides, and type it on the host to approve. Each device gets its own credential; list and revoke them with `mogud pair list` and `mogud pair revoke ID`. See [Pairing](docs/guide.md#pairing).
- There is no built-in TLS. From another machine, use `wss://` through a trusted TLS reverse proxy, or an SSH tunnel to loopback. The Go client and TUI accept plain `ws://` only to a loopback or literal private IPv4 address, and the WebUI accepts it from an `http://` page; on such a network the PIN, device credentials and sessions are not encrypted, so use it only on a LAN or overlay network you trust ([Private network](docs/guide.md#private-network-plain-ws)). The daemon does not serve the WebUI: serve `web/dist` on another port.
- State lives in `~/.config/mogu` (override with `MOGU_STATE_DIR`): the discovery record, private socket, token, project list (`projects.json`), dashboard and plan usage caches, and client settings (`tui.json`). Session write locks are always in `~/.config/mogu/locks`, whatever the state directory. Daemon settings (`mogud.json`) and paired devices (credential hashes, `paired-devices.json`) are in the state directory too; a devices file left by earlier versions in `~/.config/mogud` is moved in on start. The directory is `0700`; secret files are `0600`. Pi's own data (settings, logins, models and sessions in the Pi agent directory) stays where Pi keeps it.
- Dashboard subscribers see aggregate statistics for **every project** on the daemon host, so pair only trusted devices.
- Plan usage is on by default. While a client is connected, the daemon queries `chatgpt.com` and `api.anthropic.com` with existing Pi OAuth logins, at most once a minute each. Credentials never reach clients. Start with `mogud --no-plan-usage` to turn this off.

## Roadmap

Plans, not a schedule. Details: [docs/roadmap.md](docs/roadmap.md).

0. **More clients**: official web UI, Android and other clients. They use the same public protocol as any third-party client, and you can write your own today. An early browser client is in [web/](web/README.md): run it from source; its cross-backend tests use a real browser and daemon with simulated native processes.
1. **Plugin system**: move custom integrations such as Worker and Codex fast mode into plugins; dashboard content can come from plugins too.
2. **More agent backends**: additional backends beyond Pi and Codex. Claude Code and ACP are not implemented.
3. **Multi-machine deployment**: daemons on several machines, one client connected to many daemons.
4. **Relay**: reach a daemon without a direct connection.

## Documentation

- [User guide](docs/guide.md) ([简体中文](docs/guide.zh-CN.md)): all options, environment variables, session lifecycle, UI, settings, and a method/event index.
- [Protocol](docs/protocol.md) ([简体中文](docs/protocol.zh-CN.md)): how to write your own client.
- [Notifications](docs/notifications.md) ([简体中文](docs/notifications.zh-CN.md)): optional `notify.webhook` in `mogud.json` and the webhook event format. Events contain session content; send them only to a trusted service. A Telegram forwarder for Cloudflare Workers is in [examples/cloudflare-worker](examples/cloudflare-worker/README.md).
- [Roadmap](docs/roadmap.md) ([简体中文](docs/roadmap.zh-CN.md)): planned directions.
- [Contributing](CONTRIBUTING.md) ([简体中文](CONTRIBUTING.zh-CN.md)): development, isolated testing, and release checks.

## License

[MIT](LICENSE). Parts of the code are adapted from the MIT-licensed pi-goui project. Its copyright notice is kept in the license file.
