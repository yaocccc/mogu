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

Clone the repository and build the daemon and terminal client:

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build
```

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

The local client connects over a private Unix socket without pairing. The connection check does not tell you whether a model can reply, and the client does not start the daemon. To open a different project, use `bin/mogu --cwd /path/to/project`.

Choose or add a project. Press `Ctrl+L`, choose a model from the backend you want, and press `Enter` to apply it. Send a simple prompt such as “Reply with hello without using tools.” The first send creates the session. Seeing a reply confirms the full setup works for that model; a real request may incur charges. Use `/resume` to reopen the session or `/help` to find shortcuts.

Prefer installing with Go? Run the following and use `mogu` and `mogud` from your `PATH` instead of the `bin/` paths above. Go installs them in `$GOBIN`, or in `$(go env GOPATH)/bin` if unset.

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

### Run the browser client

Leave `mogud` running. With npm and a [supported Node.js version](CONTRIBUTING.md#web-client), run these commands from the repository root:

```sh
cd web
npm ci
npm run dev
```

Open the URL Vite prints (usually `http://127.0.0.1:5174/`). In another terminal at the repository root, run `bin/mogud --pair`. In the browser, choose **Add daemon** and enter the pairing details. Compare the check code in the browser and on the daemon host before approving on the host. Even a local browser must pair. See the [Web guide](web/README.md#use) for static builds and remote access.

## Features

[![The same Mogu session in a terminal, a desktop browser, and a mobile browser](docs/media/mogu-poster.webp)](#demo)

- Multiple sessions with tabs, streaming Markdown, tool cards, steering and follow-up messages, and abort.
- Sessions keep running after a client disconnects. Busy sessions finish in the background, and reconnecting restores your tabs.
- Choose a model and thinking level. Native Codex speed options depend on the model. Pi Fastmode needs optional extensions. Both clients support dialogs and questionnaires.
- Multiple clients can follow the same live session.
- After the host approves a pairing, the TUI and Web save the credential and open that workspace. Both clients can [follow active sessions on startup](docs/guide.md#follow-on-startup) for each daemon you choose.
- On phones, the Web header shows the current daemon and a New session button. The layout adjusts to the keyboard and safe areas. On touch phones, Enter adds a line; tap Send to submit.
- An empty session shows the Dashboard with activity, token and model usage, the Git worktree and plugin cards. Use `/setting dashboard` to move or hide each card independently. Plugins can keep summaries on the Dashboard and in the sidebar. Meters are part of the content, not separate cards.
- With [worker.lua](examples/plugins/worker.lua), select a task in the tool card to load its Inspector with up to five recent activities. Open the full read-only transcript separately when available. The original tool details remain accessible.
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

The [minimal Go client](examples/minimal-client/main.go) checks the version, lists live sessions and looks up operation receipts without importing any Mogu packages. Protocol version 1 accepts backward-compatible additions only.

## Philosophy

- **Protocol first.** Everything the daemon can do is available through one public WebSocket + JSON protocol. Any program that speaks it is a full client, and the official terminal client has no private channel.
- **Small, clear core.** The daemon owns processes, locks and session state; clients only render and send requests over one documented protocol.
- **Yours to customize.** Like Pi, Mogu is meant to be shaped by its users: the interface, behavior and integrations should be things you can extend or replace, not fixed choices.
- **A different path.** Mogu does not try to be another T3 Code, Orca or Paseo. It is closer in spirit to Pi, for people who like to tailor their own tools.

## Roadmap

### Implementation history

Features are grouped by the date of their first commit in this repository, in Beijing time (UTC+8). Release dates may differ.

#### 2026-12-09

- **`mogud` and `mogu`** introduced the Pi RPC backend, terminal tabs, native JSONL history, session write locks, background runs, idle cleanup and reconnection.
- **WebSocket + JSON protocol v1** enabled multiple clients to subscribe to the same session and receive snapshots and patches. The [minimal client](examples/minimal-client/main.go) demonstrated the protocol.
- **The conversation view** added streaming Markdown, model and thinking controls, steering, follow-ups, abort, extension dialogs, questionnaires, Pi Fastmode, Worker cards and a tool inspector.
- **Workspace tools** included projects, history, sidebar Todo and a dashboard with activity, model and token usage, Git changes and plan quotas. Each terminal client could choose English or Simplified Chinese.

#### 2026-12-10

- **[Mogu Web](web/README.md)** added a browser interface with live conversations, tool cards, inline questionnaires, a dashboard, themes and both languages. RECENTS and ACTIVE lists, a thinking visibility toggle and immediate saving of settings followed the same day.
- **Device pairing** introduced PINs, check codes, host approval, QR scanning and revocation. The local TUI gained a private Unix socket. Mogu also added trusted private listeners, separate web hosting and in-place daemon switching.
- **Session history and projects** gained live Worker task conversations, Pi forks from a selected turn, recent-use project ordering and startup workspace matching.
- **The TUI** added selection copying, sidebar resizing, a scroll indicator, file and link actions, clipboard attachments, draft file completion, external editing with `Ctrl+G`, message styles and theme and dashboard previews.

#### 2026-12-11

- **[Paged history](docs/protocol.md#3-subscribe-and-follow)** lets the TUI and Web load recent messages first, page backward on scroll and read oversized items in chunks. Patches keep absolute item indices.

#### 2026-12-12

- **Native Codex App Server support** added local discovery, explicit configuration of multiple Pi and Codex instances, project-based history, model and thinking choices, Codex speed controls, approvals and asynchronous questions.
- **Cross-instance sends** now create independent sessions. The first message carries a public history excerpt and the current request. Sending to the same instance continues the current session. The SQLite index stores identities and receipts for reopening by ID, hiding, restoring, deleting and checking unresolved input. Legacy mixed histories remain readable.
- **Pi queue withdrawal** updates operation receipts. Tool details load on demand. Clients display Codex collaboration calls, agent states and context usage in live and reopened conversations.
- **[Telegram notifications](docs/notifications.md)** for completion, failure, cancellation, input and approval requests, through the `tgNotify` Lua plugin; configure only a bot token and a chat ID.
- **Fuzzy `@` file completion** gained ranking and caching in both clients. The TUI keeps focus when opening live tabs in the background and shows backend names when tabs use different instances. Web preserves drafts and unresolved input during restore and improves running indicators and mobile project switching.
- **Sending messages** in the TUI and Web keeps a prompt visible while the native transcript catches up. Both clients remember Codex speed per model and check that the selected route still supports it.
- **[Codex approvals](docs/protocol.md#5-answer-dialogs)** support one-time and scoped command or host decisions.
- **Codex `/compact`** runs on the native writer and waits for completion. The TUI and Web can fork a native Codex session at a selected turn.

#### 2026-12-13

- **TUI image preview**: rest the pointer on an `[imageN]` marker in a sent message to preview the attachment, using the Kitty graphics protocol first and `ueberzugpp` as a fallback.
- **Large Pi sessions** keep visible history and live updates when their history exceeds the RPC frame budget, and TUI Markdown preserves code layout. Session processing, the TUI and Web are faster.
- **Codex approvals** gained **Trust (directory)**, which persists across restarts for all Codex sessions with that exact working directory. See [configuration and revocation](docs/guide.md#mogudjson). Web follows running and waiting sessions across projects in ACTIVE.
- **New Codex sessions** are named automatically after the first accepted message, and native titles stay in sync; manual names are kept.
- **History and multiple daemons**: the dashboard aggregates history from all Pi and native Codex instances. Sessions from every daemon used during the current run stay in ACTIVE.
- **[Transport encryption](docs/protocol.md#transport-encryption)**: WebSocket over TCP is always encrypted with Noise, PIN pairing uses CPace, and existing pairings stay valid. Web distinguishes connection failures from refused pairings and retries background connections.
- **Cross-process session locks were removed**: within one daemon each session still has at most one writer, and lock files left by earlier versions are ignored. See [state directory](docs/guide.md#state-directory-and-security).
- **Mobile Web** now adapts to the on-screen keyboard and safe areas. The header shows the session's daemon and a New session button. On touch phones, Enter adds a line.
- **Web input history**: as in the TUI, press ↑ in an empty input to recall this session's sent messages and ↓ to return.
- **Pairing and multiple daemons**: after host approval, the TUI and Web save the credential and open the workspace. Web can follow active sessions on selected daemons at startup.

#### 2026-12-14

- **[Experimental Lua plugins](docs/guide.md#lua-plugins-trial)** support live reload, commands, Dashboard and sidebar content, and notifications. Telegram delivery moved into a plugin.
- **TUI and Web** improved Worker previews, tool details, themes and Markdown interactions.

#### 2026-12-15

- **First run** gained `mogud init`, offline `mogud doctor`, shared version reporting and an account-free demo via `make dev`.
- **Session history** supports archive and restore, backend filters and indexed search across pages of 20. Archived entries can be cleaned up once the native history is confirmed missing.
- **Session state** now reflects a Pi abort with retained queued input and keeps draft creation recovery in the originating tab. Web keeps the selected session when pages reorder and preserves workspace history when viewing chats on another daemon.
- **Lua plugins** can persist their own data and render action buttons. [todo.lua](examples/plugins/todo.lua) shares one list between the Dashboard and sidebar.
- **TUI multi-machine support** now reconnects to selected daemons in the background after a restart, lists running and waiting sessions together and shows counts per host.

#### 2026-12-16

- **Codex results** show each file’s changes and outcome in the TUI and Web. Unknown items keep their type and position when available.
- **Plugin controls** include version checks and individual reloads in `/setting plugins` and offline checks in `mogud doctor`.
- **Active** shows incoming questions and approvals from other clients. Select a row marked `?` to open it without switching workspaces.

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
| Configure Mogu | [User guide](docs/guide.md) · [Daemon configuration](docs/guide.md#mogudjson) · Backend examples: [Pi](examples/backends/pi-only.json), [Codex](examples/backends/codex-only.json), [both](examples/backends/pi-and-codex.json) |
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

[MIT](LICENSE). Parts of the code are adapted from the MIT-licensed pi-goui project. Its copyright notice is kept in the license file.
