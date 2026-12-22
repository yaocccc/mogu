# Mogu (蘑菇)

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

English | [简体中文](README.zh-CN.md) · [Quick start](#build-and-run) · [Web client](web/README.md#use) · [Documentation](#documentation) · [Roadmap](#roadmap)

Mogu aims to be an open-source agent orchestrator that is easy to use, lightweight and flexible. A daemon runs your coding agents and keeps their sessions alive. Clients connect to it over one open protocol, so you can close a terminal and pick up later, follow the same session from several places at once, or write a client of your own.

<a id="demo"></a>

https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b

15-second demo · Simulated session · [MP4 file](docs/media/mogu.mp4)

> Mogu is under active development. The terminal and browser clients support Pi and native Codex App Server. [Choose a backend](docs/guide.md#choosing-backends) before starting if you need a specific configuration.

Source: <https://github.com/yaocccc/mogu> (Go module `github.com/yaocccc/mogu`). It builds two programs:

- **`mogud`**: the daemon. It manages [Pi](https://pi.dev/) RPC and native Codex App Server processes, keeps the live session state, and serves one WebSocket protocol.
- **`mogu`**: the terminal UI. It is a pure client: it never reads session files or starts an agent itself. Everything goes through the protocol, so it can also connect to a daemon on another machine.

## Requirements

- Go 1.26 or newer and `make`, to build from source.
- On the daemon host, install and configure the CLI for each enabled backend: `pi`, `codex`, or both. Mogu does not log in for you.
- Linux. Development and testing happen on Linux; other platforms are untested.

## Build and run

### 1. Build from source

**From a checkout:** `make build` builds both programs in `bin/` from the checked-out revision. A fresh clone starts on the default branch. For a specific revision, check it out before running `make build`.

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build
```

**Alternatively, install with Go.** `@latest` selects the latest module version, not your checkout. To pin v0.2.0, replace `@latest` with `@v0.2.0` in **both** commands.

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

Put `$GOBIN` (or `$(go env GOPATH)/bin` if unset) on `PATH` and omit `bin/` below.

### 2. Choose a backend

On the daemon host, install the CLI for each backend you want to use and verify it can answer a simple prompt on its own. Configure models or sign in using that CLI if needed; Mogu does not do this for you.

If you already have a `mogud.json`, skip initialization. Otherwise, run **one** of the commands below to make your choice explicit:

| Backends | Command |
| --- | --- |
| Pi only | `bin/mogud init --backend pi` |
| Codex only (no Pi required) | `bin/mogud init --backend codex` |
| Pi and Codex, with Codex as the default | `bin/mogud init --backend pi,codex --default codex` |

Omit `--default codex` to use Pi as the default in the last row. Run `bin/mogud init` instead for interactive setup, or add `--dry-run` to one of the table commands to preview its JSON without writing anything. Initialization is optional and never replaces an existing configuration. Without an explicit backend list, the daemon keeps Pi as the default and discovers Codex if available. See [Choosing backends](docs/guide.md#choosing-backends).

### 3. Start the daemon and send a first message

In the first terminal, run the read-only local check, then start the daemon if the check passes. The check does not verify login, list models, or send a prompt. The daemon runs in the foreground; press `Ctrl+C` to stop it.

```sh
bin/mogud doctor && bin/mogud
```

In a second terminal, from the same directory, check that the daemon is running and the protocol is compatible, then open the terminal UI:

```sh
bin/mogu --check && bin/mogu
```

Without `--url` or `MOGU_URL`, `--check` tests the local daemon (private Unix socket, no pairing), but the interactive client may reconnect to the last daemon. Neither starts the daemon or tests a model.

If **Set up a project** appears, check the directory on the daemon host, edit the name if needed, and press `Enter` to create the project. To start elsewhere, use `bin/mogu --cwd /path/to/project`. An existing parent project can match.

Before sending, click the daemon selector at the bottom of the [sidebar](docs/guide.md#sidebar) to verify the address. In the message box, use `/project` to switch projects or add another directory on that host.

Press `Ctrl+L`, choose a model from the backend you want, and press `Enter` to apply it. Send a simple prompt such as “Reply with hello without using tools.” The first send creates the session. Seeing a reply confirms the full setup works for that model; a real request may incur charges. Use `/resume` to reopen the session or `/help` to find shortcuts.

### Run the browser client

Leave `mogud` running. Use a checkout matching the daemon version. With npm and a [supported Node.js version](CONTRIBUTING.md#web-client), run these commands from the repository root:

```sh
cd web
npm ci
npm run dev
```

Open the URL Vite prints (usually `http://127.0.0.1:5174/`). In another terminal on the daemon host, run `bin/mogud --pair` from the repository root or `mogud --pair` on `PATH`. In the browser, choose **Add daemon** and enter the pairing details. Compare the check code in the browser and on the daemon host before approving on the host. Even a local browser must pair. See the [Web guide](web/README.md#use) for static builds and remote access.

## Features

[![The same Mogu session in a terminal, a desktop browser, and a mobile browser](docs/media/mogu-poster.webp)](#demo)

- Multiple sessions with tabs, streaming Markdown, tool cards, steering and follow-up messages, and abort.
- Sessions keep running after a client disconnects. Busy sessions finish in the background, and reconnecting restores your tabs.
- Choose a model and thinking level. Native Codex speed options depend on the model. Both clients support input, selection and confirmation dialogs.
- Multiple clients can follow the same live session.
- After the host approves a pairing, the TUI and Web save the credential and open that workspace. Both clients can [follow active sessions on startup](docs/guide.md#follow-on-startup) for each daemon you choose.
- On phones, the Web header shows the current daemon and a New session button. The layout adjusts to the keyboard and safe areas. On touch phones, Enter adds a line; tap Send to submit.
- An empty session shows the Dashboard with activity, token and model usage, the Git worktree and plugin cards. Use `/setting dashboard` to move or hide each card independently. Plugins can keep summaries on the Dashboard and in the sidebar. Meters are part of the content, not separate cards.
- With [worker.lua](examples/plugins/worker.lua), select a task in the tool card to load its Inspector with up to five recent activities. The original tool details remain accessible.
- Open `/setting plugins` → **Todo** to choose whether [Shared Todo](docs/guide.md#shared-todo-list) appears on the Dashboard, in the sidebar or both. The `TODO` card shows the completed count. Click a task to show a green check and dim, struck-through text in place. Click again to reopen it. Hover and click the cross at the end of a row to delete just that task. Use `/todo_clear done` to remove completed tasks or `/todo_clear` to clear the list.
- Plan quota is built in and off by default. No `quota.lua` is needed. In the TUI, open `/setting quota` (`Ctrl+S` → **Quota**); on the Web, open **Settings → Plan quota**. Enabling quota and choosing sources affect everyone on that daemon. The sidebar footer and Dashboard `QUOTA` card show weekly percentages remaining, with other windows and balances in the details. Hiding the card or changing the UI language (English or Simplified Chinese) affects only this client.
- A send to the same instance continues the session. Sending to another instance creates a separate session, even when switching back. Its first message includes a Markdown excerpt of public conversation text and the current request. [Review what gets shared](docs/guide.md#choosing-backends) before switching.

## Security and data

- **Pair only devices you trust.** A device with a valid credential can run agents and tools with the daemon user's permissions. Mogu is not a sandbox. See [Pairing and revocation](docs/guide.md#pairing).
- **Keep both state and native history.** Mogu stores its settings, credentials and session index in `~/.config/mogu` by default (override with `MOGU_STATE_DIR`); Pi and Codex keep the conversation history. [Back up both before upgrading or moving data](docs/guide.md#stop-back-up-and-restore). If the index will not open, keep the original files and restore a backup in a separate location. Do not let another daemon or standalone backend write the same session concurrently.
- **Do not confuse WebSocket encryption with HTTPS.** The daemon listens on loopback by default. Its TCP WebSocket connections use Noise even over `ws://`, with no plaintext fallback. The separately served Web page can still be altered in transit if loaded over `http://`. Use a trusted network or loopback for HTTP; across untrusted networks, use a trusted HTTPS/WSS proxy or an [SSH tunnel](docs/guide.md#ssh-tunnel). See [Private network access](docs/guide.md#private-network) and [Transport encryption](docs/protocol.md#transport-encryption).
- Third-party clients can subscribe directly with `usage.plans` even when built-in quota is off or sources are hidden. Start `mogud` with `--no-plan-usage` to block all plan quota queries. See [Plan usage and accounts](docs/guide.md#plan-usage-and-accounts-outbound-requests) for outbound requests and credential handling.
- **Upgrading Lua plugins:** Update the daemon and clients together. Older scripts are incompatible. Back up installed scripts and merge your changes into the current [examples](examples/plugins) before reloading.

## Bring your own client

Use any language with JSON and WebSocket support. The [protocol guide](docs/protocol.md) covers discovery, session updates, submissions and recovery. TCP clients also need the [encrypted transport](docs/protocol.md#transport-encryption); the private Unix socket does not.

The [minimal Go client](examples/minimal-client/main.go) checks the version, lists live sessions and looks up operation receipts without importing any Mogu packages.

## Philosophy

- **Protocol first.** Everything the daemon can do is available through one public WebSocket + JSON protocol. Any program that speaks it is a full client, and the official terminal client has no private channel.
- **Small, clear core.** The daemon owns processes, locks and session state; clients only render and send requests over one documented protocol.
- **Yours to customize.** Like Pi, Mogu is meant to be shaped by its users: the interface, behavior and integrations should be things you can extend or replace, not fixed choices.
- **A different path.** Mogu does not try to be another T3 Code, Orca or Paseo. It is closer in spirit to Pi, for people who like to tailor their own tools.

## Roadmap

See the [changelog](CHANGELOG.md) for released and unreleased changes.

### Future directions

These plans have no scheduled dates. See [known limitations](docs/guide.md#known-limitations) for current gaps and [Contributing](CONTRIBUTING.md) to discuss larger changes in an issue first.

| Direction | Today | Goal |
| --- | --- | --- |
| More clients | The TUI and early Web client share the [public protocol](docs/protocol.md) and store preferences locally | Improve Web and add clients such as Android, keeping third-party clients on equal footing |
| Plugin system | Trial: explicitly enabled Lua plugins run in mogud and can handle turn events, add slash commands such as `/todo`, persist their own data, show interactive summaries and open details on demand. Reload with `/reload`; see the [examples](examples/plugins) ([guide](docs/guide.md#lua-plugins-trial)) | Let users replace integrations or provide dashboard content with plugins |
| More backends | The daemon adapts Pi and native Codex App Server. Clients never access native files or processes | Explore Claude Code and ACP, neither of which is configurable yet, while keeping the protocol backward compatible |
| Multi-machine deployment | Clients keep one foreground workspace. Sessions from every daemon used in this run stay in the Active list; selecting one opens it on its own daemon without changing the workspace. Both the TUI and Web support following selected daemons at startup | Add more cross-daemon views |
| Relay | Direct access works over a trusted private network, an SSH tunnel or a TLS reverse proxy | Relay authenticated WebSocket traffic so clients can reach a daemon without a direct connection |

## Documentation

| I want to… | Start here |
| --- | --- |
| Configure Mogu | [User guide](docs/guide.md) · [Daemon configuration](docs/guide.md#mogudjson) · [Choosing backends](docs/guide.md#choosing-backends) |
| Connect a browser or another device | [Web guide](web/README.md#use) · [Pairing](docs/guide.md#pairing) · [SSH tunnel](docs/guide.md#ssh-tunnel) |
| Work with sessions | [Session lifecycle](docs/guide.md#session-model) · [Fork from a turn](docs/guide.md#fork-from-a-turn) · [Terminal shortcuts](docs/guide.md#key-bindings) |
| Get background notifications | [Set up the Telegram plugin](docs/notifications.md). Notifications may contain session content; send them only to a chat you control. |
| Troubleshoot setup or check support | [Troubleshooting](docs/guide.md#troubleshooting) · [Compatibility](docs/guide.md#compatibility) |
| Maintain Mogu or recover after a failure | [Recovery and maintenance](docs/guide.md#recovery-and-maintenance) · [Backup and restore](docs/guide.md#stop-back-up-and-restore). If a send's outcome is unknown, [check its receipt](docs/guide.md#the-message-ended-but-writes-are-still-blocked) before retrying; never retry automatically. |
| Build a client or contribute | [Protocol guide](docs/protocol.md) · [Methods, events and errors](docs/guide.md#protocol-overview) · [Contributing](CONTRIBUTING.md) · [Web development](web/README.md#develop) |
| Report a vulnerability | [Security policy](SECURITY.md) |
| See what changed | [Changelog](CHANGELOG.md) |

To try the TUI without a model account, run [`make dev`](CONTRIBUTING.md#try-mogu-without-an-account).

## License

[MIT](LICENSE).
