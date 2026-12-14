# Mogu (蘑菇)

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

English | [简体中文](README.zh-CN.md) · [Quick start](#build-and-run) · [Web client](web/README.md#use) · [Documentation](docs/README.md) · [Roadmap](#roadmap)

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

Clone the repository and build from its root:

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build        # creates bin/mogu and bin/mogud
```

Alternatively, install both programs into `$GOBIN`, which defaults to `$(go env GOPATH)/bin`. With that directory on `PATH`, use `mogud` and `mogu` below.

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

Without a `backends` list, the daemon defaults to Pi and discovers local Codex at startup if its command and storage are available. Paired clients can browse that history. For Pi alone, pass `--auto-backends=false`. An explicit [backend list](docs/guide.md#choosing-backends) takes precedence.

Start the daemon in one terminal. It runs in the foreground until you press `Ctrl+C`.

```sh
bin/mogud
```

The local TUI discovers the daemon in its state directory and connects over a private Unix socket without pairing. The daemon’s private token stays on that socket.

From the repository root in a second terminal, check the connection and open the UI:

```sh
bin/mogu --check
bin/mogu
```

`mogu` never starts the daemon. If `mogud` is not running, it says so and exits with status 1. To work in another local project, use `bin/mogu --cwd /path/to/project`.

Choose or add a project, open the model menu with `Ctrl+L`, then type a message and press `Enter`. The first send creates the session. Use `/resume` to reopen history or `/help` for shortcuts.

Options passed to `mogud` after `--` go to every Pi instance. Only startup options such as `--model`, `--thinking`, or `--extension` are accepted:

```sh
bin/mogud -- --thinking high
```

### Run the browser client

With the daemon running, use Node.js 20.19+ and npm in a second terminal at the repository root.

```sh
cd web
npm ci
npm run dev
```

Open the URL printed by Vite (normally `http://127.0.0.1:5174/`). Run `bin/mogud --pair` from the repository root in another terminal, then choose **Add daemon** in the browser. Compare the codes before approving on the host. See [Mogu Web](web/README.md#use) for static builds and remote access.

## Features

[![The same Mogu session in a terminal, a desktop browser, and a mobile browser](docs/media/mogu-poster.webp)](#demo)

- Multiple sessions with tabs, streaming Markdown, tool cards, steering and follow-up messages, and abort.
- Sessions keep running after a client disconnects. Busy sessions finish in the background, and reconnecting restores your tabs.
- Choose a model and thinking level. Native Codex speed options depend on the model. Pi Fastmode needs optional extensions. Both clients support dialogs and questionnaires.
- Multiple clients can follow the same live session.
- After the host approves a pairing, the TUI and Web save the credential and open that workspace. Web can also follow active sessions on other daemons at startup (opt in per daemon).
- On phones, the Web header shows the current daemon and a New session button. The layout adjusts to the keyboard and safe areas. On touch phones, Enter adds a line; tap Send to submit.
- An empty session shows a dashboard with activity, token and model usage, the Git worktree, and plan usage.
- Projects and history; the [personal `planTodos` example](docs/guide.md#lua-plugins-trial) displays the plan returned by a Pi `update_plan` tool below the messages. Display settings, including the UI language (English or Simplified Chinese), are local to each client (`/setting`).
- A send to the same instance continues the session. Sending to another instance creates a separate session, even when switching back. Its first message includes a Markdown excerpt of public conversation text and the current request. [Review what gets shared](docs/guide.md#choosing-backends) before switching.

## Security and data

- `mogud` listens on loopback (`127.0.0.1:8765` by default). `--listen` (or `listen` in `mogud.json`) may add literal private IPv4 addresses (`10/8`, `172.16/12`, `192.168/16`) for `ws://` on a private network; wildcards, public addresses and host names are refused. **Anyone holding a credential can run the enabled agents and their tools (read and write files, run commands) as the daemon user.** Mogu is not a sandbox.
- Each native session belongs to one backend. Back up Pi JSONL and Codex threads alongside the [offline state directory](docs/guide.md#stop-back-up-and-restore). The SQLite index stores identity references and receipts. Mogu does not lock sessions against other processes: avoid writing the same session from another daemon or a standalone CLI at the same time.
- TCP clients (remote TUIs, browsers and scripts) must be **paired**: run `bin/mogud --pair` on the daemon host, enter the 7-digit PIN on the device, compare the 6-digit check code on both sides, and type it on the host to approve. Each device gets its own credential; list and revoke them with `mogud pair list` and `mogud pair revoke ID`. See [Pairing](docs/guide.md#pairing).
- TCP WebSockets (`/ws`, `/pair`) are always encrypted (Noise, with CPace for PIN pairing), also over plain `ws://`; there is no plaintext fallback. There is no built-in TLS: across the internet use `wss://` through a trusted TLS reverse proxy, or an SSH tunnel to loopback. The Go client and TUI accept plain `ws://` only to a loopback or literal private IPv4 address, and the WebUI accepts it from an `http://` page. A page served over plain `http://` can itself be altered on the network, so use it only on a network you trust ([Private network](docs/guide.md#private-network-plain-ws), [Transport encryption](docs/protocol.md#transport-encryption)). The daemon does not serve the WebUI: serve `web/dist` on another port.
- Upgrading to encrypted transport keeps existing pairings, but old and new versions cannot connect to each other: upgrade `mogud`, remote TUIs and the WebUI files together. `paired-devices.json` must be kept secret: its hashes also authenticate the daemon to its devices.
- State lives in `~/.config/mogu` (override with `MOGU_STATE_DIR`): the discovery record, private socket, token, project list (`projects.json`), dashboard and plan usage caches, and client settings (`tui.json`). Daemon settings (`mogud.json`) and paired devices (credential hashes, `paired-devices.json`) are in the state directory too; a devices file left by earlier versions in `~/.config/mogud` is moved in on start. The directory is `0700`; secret files are `0600`. Pi's own data (settings, logins, models and sessions in the Pi agent directory) stays where Pi keeps it.
- Dashboard history aggregates projects across the daemon’s configured Pi agent directories and native Codex session files. Pair trusted devices only.
- Plan usage is fetched on demand, about once a minute, only while a client explicitly subscribes or an enabled plugin such as `planUsage` subscribes. Each Pi instance queries `chatgpt.com` and `api.anthropic.com` with its existing OAuth logins; native Codex instances ask their own App Server. Credentials never reach clients or plugins. `mogud --no-plan-usage` turns plan usage off for every instance. Account metadata (`accounts.list`) may show usernames or emails to authenticated clients and subscribed plugins. The sidebar footer and the Dashboard show plan usage only with the `planUsage` example plugin, which shows weekly quotas there and other windows and credit balances only in the hover detail, one row each; `/setting` → Plugins can turn each reported item off for that plugin, and an upstream request stops only once no subscriber needs any of its items.

## Bring your own client

A Mogu client can be anything: a terminal UI, a web page, a mobile app, an editor plugin, a script, a chat bot. If it speaks the protocol, it can list and open sessions, stream replies, send prompts, steer, abort and answer extension dialogs, with the same capabilities as `mogu`. You do not need Go or any code from this repository, just a WebSocket library, the Noise/CPace transport described in the [protocol](docs/protocol.md#transport-encryption) (TCP only; the local Unix socket needs none) and a JSON parser in any language.

- [Protocol guide](docs/protocol.md) ([简体中文](docs/protocol.zh-CN.md)): connecting, messages, the session flow, errors and compatibility rules.
- [Minimal client](examples/minimal-client/main.go) checks the version, lists live sessions and can look up an operation receipt. It imports no Mogu packages.

The protocol is at version 1 and still growing, in backward-compatible ways only.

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

### Future directions

These plans have no scheduled dates. See [known limitations](docs/guide.md#known-limitations) for current gaps and [Contributing](CONTRIBUTING.md) to discuss larger changes in an issue first.

| Direction | Today | Goal |
| --- | --- | --- |
| More clients | The TUI and early Web client share the [public protocol](docs/protocol.md) and store preferences locally | Improve Web and add clients such as Android, keeping third-party clients on equal footing |
| Plugin system | Trial: explicitly enabled Lua plugins run in mogud and can handle turn events, add slash commands such as `/todo`, show plain-text Dashboard cards, pin plain text to the sidebar and turn on the session plan (todos), reloaded with `/reload`; see the [examples](examples/plugins) ([guide](docs/guide.md#lua-plugins-trial)) | Let users replace integrations or provide dashboard content with plugins |
| More backends | The daemon adapts Pi and native Codex App Server. Clients never access native files or processes | Explore Claude Code and ACP, neither of which is configurable yet, while keeping the protocol backward compatible |
| Multi-machine deployment | Clients keep one foreground workspace. Sessions from every daemon used in this run stay in the Active list; selecting one opens it on its own daemon without changing the workspace. Web can opt in per daemon to follow its active sessions on startup | Use several machines more fully from one client, e.g. restoring the multi-machine list in the TUI and more cross-daemon views |
| Relay | Direct access works over a trusted private network, an SSH tunnel or a TLS reverse proxy | Relay authenticated WebSocket traffic so clients can reach a daemon without a direct connection |

## Documentation

- **[Documentation by task](docs/README.md)** · [简体中文](docs/README.zh-CN.md) · [Web client](web/README.md)
- [User guide](docs/guide.md) ([简体中文](docs/guide.zh-CN.md)): all options, environment variables, session lifecycle, UI, settings, and a method/event index.
- [Protocol](docs/protocol.md) ([简体中文](docs/protocol.zh-CN.md)): how to write your own client.
- [Notifications](docs/notifications.md) ([简体中文](docs/notifications.zh-CN.md)): the `tgNotify` plugin, its `tg_token` and `tg_chat` in the shared private plugin configuration `plugins/config.json` and the event format passed to Lua. Messages contain session content; send them only to a chat you control.
- [Contributing](CONTRIBUTING.md) ([简体中文](CONTRIBUTING.zh-CN.md)): development, isolated testing, and release checks.

## License

[MIT](LICENSE). Parts of the code are adapted from the MIT-licensed pi-goui project. Its copyright notice is kept in the license file.
