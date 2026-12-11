# Mogu User and Reference Guide

[简体中文](guide.zh-CN.md) · [Back to README](../README.md) · [Protocol](protocol.md) · [Contributing](../CONTRIBUTING.md) · [Roadmap](roadmap.md)

Mogu is a daemon-plus-client interface for coding agents. Source: <https://github.com/yaocccc/mogu> (Go module `github.com/yaocccc/mogu`). **Only the [Pi](https://pi.dev/) backend is supported today.**

- **`mogud`**: the long-running daemon. It manages running Pi sessions (processes, write locks, session projections, queued messages, extension dialogs) and exposes one WebSocket protocol.
- **`mogu`**: the terminal UI (Bubble Tea), a **pure client**. It never reads session files, never starts Pi and never touches the daemon host's file system; all data and actions go through the protocol, so it can run on a different machine from the daemon.

Mogu uses Pi's native JSONL session files. Its daemons share a per-user session write lock in `~/.config/mogu/locks`, so two Mogu daemons never write the same session at once; other programs (such as `pi` started by hand) do not take part in that lock, so do not let them write a session Mogu has open. The project list is `projects.json` in the state directory. More clients, plugins, backends and multi-machine setups are planned; see the [roadmap](roadmap.md).

Contents: [Build and run](#build-and-run) · [State directory and security](#state-directory-and-security) · [Session model](#session-model) · [Usage](#usage) · [Client settings](#client-settings-tuijson) · [Protocol overview](#protocol-overview) · [Development and testing](#development-and-testing) · [Known limitations](#known-limitations) · [License and provenance](#license-and-provenance)

## Build and run

Requires Go 1.26+ and an executable `pi` on the daemon host. Developed and tested on Linux only.

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build   # builds bin/mogu and bin/mogud; never starts or restarts services

# terminal 1: start the daemon by hand (foreground, Ctrl+C to stop)
bin/mogud

# terminal 2: start the UI; you can also run it from any project directory
bin/mogu
```

Alternatively, `go install github.com/yaocccc/mogu/cmd/mogu@latest` and `go install github.com/yaocccc/mogu/cmd/mogud@latest` install both programs into `$(go env GOPATH)/bin`; run them as `mogud` and `mogu`.

The daemon must be started manually; `mogu` never launches it. When no daemon is running, `mogu` asks you to start `mogud` in another terminal and exits with status 1. `bin/mogu --check` only checks the connection: on success it prints the `daemon.info` JSON and exits with 0.

### mogud flags

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `listen` in `mogud.json`, otherwise `127.0.0.1:8765` | One or more TCP listen addresses, comma separated (at most 8; duplicates dropped), e.g. `127.0.0.1:8765,192.168.31.141:8765`. Each host must be loopback (`127.0.0.1`, `::1`, `localhost`) or a literal private IPv4 address (`10/8`, `172.16/12`, `192.168/16`); wildcards (`0.0.0.0`, `::`), public addresses and host names are refused, and if one address cannot be bound the daemon does not start. Port `0` picks a random port. Listeners on private addresses speak plain `ws://`: see [Private network](#private-network-plain-ws) |
| `--token` | empty | Private token for local clients on the private socket only; never accepted over TCP. When both are set, `--token` wins over `MOGU_TOKEN`; the environment variable is recommended so the token does not show up in process lists. With neither, the `token` file in the state directory is read or generated |
| `--pi` | `$PI_BIN`, otherwise `pi` on `PATH` | Pi executable |
| `--agent-dir` | `$PI_CODING_AGENT_DIR`, otherwise Pi's default | Pi agent directory (sessions, settings, model catalog) |
| `--cwd` | the daemon's working directory | Default project directory (`defaultCwd` in `daemon.info`) |
| `--idle-timeout` | `10m` | Idle sessions without subscribers stop Pi and release the write lock after this long; `0` disables |
| `--no-plan-usage` | `false` | Disable plan usage: no quota credentials or caches are read and no quota endpoints are called |
| `--state-dir` | `$MOGU_STATE_DIR`, otherwise `~/.config/mogu` | Private state directory |
| `--version` | | Print the version |
| `--pair` | | Pair a device with the **running** daemon and wait (see [Pairing](#pairing)); with `--public-url`, `--web-url` |

`mogud pair open|status|approve CODE|cancel|list|revoke ID [--state-dir DIR]` are the same host-only controls as separate commands. They and `--pair` talk only to the private socket.

The daemon serves only its WebSocket endpoints (`/ws`, `/pair`) and `/healthz`; it does not serve the WebUI. Serve the WebUI's static files (`web/dist`) with any web server on **another port** (see [web/README.md](../web/README.md)).

#### mogud.json

Optional settings in the state directory (`~/.config/mogu/mogud.json` by default). Flags win over it; it wins over the defaults. Unknown fields, malformed JSON, a symlink or a file others can write stop `mogud` with an error naming the file:

```json
{
  "listen": ["127.0.0.1:8765", "192.168.31.141:8765", "10.147.83.2:8765"],
  "publicUrl": "ws://192.168.31.141:8765/ws",
  "webUrl": "http://192.168.31.141:8080/"
}
```

- `listen`: as `--listen` (an array, or one comma-separated string).
- `publicUrl`, `webUrl`: defaults of `mogud --pair --public-url` and `--web-url`.

Arguments after `--` are passed to every Pi instance, but only startup configuration options are accepted (such as `--provider`, `--model`, `--thinking`, `--extension`/`-e`, `--skill`, `--no-extensions`, `--offline`; see [cmd/mogud/args.go](../cmd/mogud/args.go) for the full list). Mode and session options and positional arguments are rejected:

```sh
bin/mogud -- --no-extensions --thinking high
```

### mogu flags

| Flag | Description |
| --- | --- |
| `--url` | Daemon WebSocket URL: `wss://` (trusted TLS proxy), or `ws://` to a loopback address (SSH tunnel) or a literal private IPv4 address ([Private network](#private-network-plain-ws)). Falls back to `MOGU_URL`; without either, `mogu` uses this machine's daemon over its private socket |
| `--token` | Paired device credential (`mogu_dev_…`) for an explicit URL; wins over `MOGU_TOKEN` (the environment variable is recommended). Without either, the credential remembered for exactly that URL is used. The local private token is never sent to an explicit URL |
| `--cwd` | Project directory on the daemon host; when given, it alone picks the startup project. Default: the current directory with local discovery; with an address (`--url` or `MOGU_URL`), the daemon's default directory, but a registered project containing this client's current directory is preferred (see the project header below) |
| `--session` | Open this session file on the daemon host |
| `--continue`, `-c` | Open the most recent session of the current project (not with `--session`) |
| `--check` | Check the connection without entering the UI |
| `--version` | Print the protocol version |

### Pairing

The local TUI needs no setup: it reaches this machine's daemon through the private socket. Every other client — a TUI on another machine, the WebUI (even on the same machine) or a script — gets its own device credential by pairing. Pairing is always started on the daemon host and confirmed on both sides.

1. Make the daemon reachable: put a trusted HTTPS/WSS reverse proxy in front of it (devices then use, for example, `wss://mogu.example.com/ws`), use an [SSH tunnel](#ssh-tunnel), or, on a trusted private network, let it listen on a private address ([Private network](#private-network-plain-ws)). Clients accept plain `ws://` only to a loopback or literal private IPv4 address.
2. On the daemon host, with `mogud` already running:

   ```sh
   bin/mogud --pair --public-url wss://mogu.example.com/ws --web-url https://mogu-web.example.com/
   ```

   It prints a 7-digit PIN, a link and a QR code, then waits. The PIN is single-use and valid for at most 2 minutes; after 5 wrong PINs (from all devices together) the window closes.
   - With `--web-url`, the link and the QR code open the WebUI with the address and PIN prefilled in the URL fragment (`#daemon=…&pin=…`), which browsers do not send to the server. Scan it with a phone's camera.
   - Without `--web-url`, the link is the daemon address itself (`wss://…/ws#pin=…`). Paste it into the TUI or WebUI, or scan the QR code with the WebUI's built-in scanner; a phone's camera app cannot open it.
   - Without `--public-url`, the link uses `publicUrl` from `mogud.json`, otherwise the daemon's first private listen address (its other private addresses are printed as “Also reachable at”), otherwise its loopback address, which works only on this machine. Without `--web-url`, `webUrl` from `mogud.json` is used.
   - Bad addresses (from flags or `mogud.json`) are refused before a window opens.
   - The QR code is drawn locally and never uploaded.
3. On the device, open **+ Add daemon** (TUI daemon list or WebUI), paste the link or enter the address and PIN, optionally a name, check the target address, and submit.
4. The device and the host show the same 6-digit check code. Compare them, then type the code on the host to approve. Only then does the device receive its credential: the PIN only requests pairing and never grants access by itself.

#### Private network (plain ws://)

On a trusted LAN or an encrypted overlay network (e.g. EasyTier), the daemon can listen on its private addresses directly, without a proxy or tunnel, and serve devices over plain `ws://`:

```sh
bin/mogud --listen 127.0.0.1:8765,192.168.31.141:8765,10.147.83.2:8765
# WebUI static files on another port, e.g.:
python3 -m http.server 8080 --bind 192.168.31.141 --directory web/dist
# pair (the daemon's first private address is shared by default):
bin/mogud --pair --web-url http://192.168.31.141:8080/
```

The Go client and the TUI accept `wss://` to any host, and `ws://` only to loopback or to a literal private IPv4 address (`10/8`, `172.16/12`, `192.168/16`); no allow-list is needed. Plain `ws://` to a public address or a host name is refused; connections to private addresses use no proxy, refuse redirects and check that they reached exactly the address in the URL. The WebUI looks only at its own page: an `https://` page must use `wss://` (except `ws://` to loopback); an `http://` page may use `ws://` or `wss://` to any host, and only shows a plaintext warning for non-loopback `ws://`, so whether that network can be trusted is your call. Page and daemon use different ports. `mogud --pair` accepts `--public-url ws://PRIVATE-IP:PORT/ws` and `--web-url http://PRIVATE-IP:PORT/`. A page served over `https://` cannot open a plain `ws://` daemon on another host (browsers block mixed content): use an `http://` WebUI on the private network, or `wss://`. Scan the QR code with the phone's camera app or paste the link: the WebUI's in-page scanner needs HTTPS.

**Security.** Mogu does not encrypt plain `ws://`/`http://`. Anyone who can see or redirect traffic on that network segment can read the PIN, the device credential and everything in the sessions, or impersonate the daemon to a device that is pairing. TCP still accepts only paired device credentials, and every device needs host approval. Use this only on a network you trust or one that is encrypted end to end (an overlay such as EasyTier encrypts between its peers, not on the LAN behind them); on the internet or any untrusted network, use `wss://` or an SSH tunnel. Never forward these ports to the internet.

`Esc` or `Ctrl+C` in `mogud --pair` cancels the pairing window only; the daemon keeps running. Without an interactive terminal, use the separate commands `mogud pair open`, `mogud pair status`, `mogud pair approve 123456` and `mogud pair cancel`.

**Remember the credential** is off by default. When off, the daemon is added to the list and the TUI keeps its credential only in memory until it exits, so you pair again later. When on, the TUI keeps it in `daemon-tokens.json` (`0600`) on the client machine and the WebUI in this browser. Adding a daemon never switches the current connection or session; switch to it from the daemon list at the bottom left (TUI and WebUI). One TUI or WebUI tab keeps one daemon connection at a time: switching closes the old connection and opens the new one, while the old daemon keeps running its sessions and background work; switching back restores that daemon's tabs and drafts.

List and revoke paired devices on the host; revoking disconnects the device at once:

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

Upgrading: clients that used the daemon token remotely must pair again. That token is now accepted only on the private socket.

#### Phone: EasyTier without a TUN interface

Suppose the host's overlay IP is `10.147.83.2`. Nginx serves the static `web/dist` on **8888**; `mogud` serves `/ws` and `/pair` on **8765**. Allow both TCP ports on the overlay interface, not on the public internet. You can keep the Nginx configuration at `~/.config/mogu/web/nginx.conf`; never serve `~/.config/mogu` as the document root.

Without a TUN interface the phone browser does not route to the overlay IP directly. Set up **two TCP forwards** in EasyTier on the phone:

| Listen on the phone | Forward to | Purpose |
| --- | --- | --- |
| `127.0.0.1:65535` | `10.147.83.2:8888` | Web page |
| `127.0.0.1:8765` | `10.147.83.2:8765` | Daemon |

Open `http://127.0.0.1:65535/` on the phone. For a pairing QR code run this **on the host**, using both addresses as seen **by the phone browser**:

```sh
bin/mogud --pair --public-url ws://127.0.0.1:8765/ws --web-url http://127.0.0.1:65535/
```

On upgrade from a single-port deployment the approved device records migrate, but saved client addresses do not change port automatically. Change the daemon address from the web port to the new WS port; pair again if the client has no credential for the new address. Bind both phone forwards to loopback, not `0.0.0.0`.

#### SSH tunnel

Leave `mogud` on the remote host's loopback interface. In a local terminal, forward a local port (replace `user@host`):

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

On the remote host, run `bin/mogud --pair --public-url ws://127.0.0.1:18765/ws` (the address as seen from your machine) and pair with that address. Then check the connection and omit `--check` to start the UI:

```sh
bin/mogu --url ws://127.0.0.1:18765/ws --check
```

### Environment variables

| Variable | Used by | Description |
| --- | --- | --- |
| `MOGU_STATE_DIR` | both | State directory, default `~/.config/mogu` |
| `MOGU_TOKEN` | both | mogud: private token for the local socket; mogu: paired device credential for `MOGU_URL` |
| `MOGU_URL` | mogu | Daemon URL, overrides local discovery |
| `PI_BIN` | mogud | Pi executable |
| `PI_CODING_AGENT_DIR` | mogud | Pi agent directory |

## State directory and security

The state directory (default `~/.config/mogu`) must have mode `0700` and must not be a symlink:

| File | Description |
| --- | --- |
| `daemon.json` | Discovery record: PID, URL (first loopback listen address) and URLs (all listen addresses), private socket path, token, agent directory, start time. `0600`, removed when the daemon exits cleanly |
| `mogud.json` | Optional daemon settings ([mogud.json](#mogudjson)) |
| `paired-devices.json` | Paired devices of this daemon (hashes only), `0600` |
| `daemon.sock` | Private Unix socket (`0600`) for local clients and the host-only pairing controls |
| `token` | Persistent token (generated when neither `--token` nor `MOGU_TOKEN` is given), `0600` |
| `daemon.lock` | Single-instance lock: one daemon per state directory |
| `projects.json` (+ `projects.json.lock`) | Project list of this daemon user, `0600`; replaced atomically under the lock |
| `dashboard/` | Dashboard snapshots and dedup ledgers, separated per agent directory; contains project paths, model names and usage, never conversation text |
| `tui.json` | Client preferences (see below), read and written only by `mogu` |
| `cache/quota-v1/`, `cache/claude-quota-v1/` | Per-account plan usage caches for Codex and Claude (valid for 24 hours, rebuilt automatically) |

Session write locks live in `~/.config/mogu/locks` (subdirectories `locks/` and `claims/`). This path is per user and **does not follow** `--state-dir` or `MOGU_STATE_DIR`, so daemons started with different state directories still exclude each other. Only Mogu daemons use it; it does not stop other programs from writing a session file.

When used remotely, `tui.json` lives on the machine running `mogu`; everything else lives on the machine running `mogud`.

Paired devices are stored per daemon instance in its state directory, in `paired-devices.json` (`0600`). It holds only each device's ID, label, approval time and a hash of its credential, never PINs, check codes or credentials. Earlier versions kept it in `~/.config/mogud/pairing/<instance>/paired-devices.json`; when the state directory has no `paired-devices.json`, `mogud` checks that file, moves it in atomically and then removes it and its empty directories. An unsafe or malformed legacy file stops the daemon instead of silently dropping devices.

- On TCP, `GET /ws` accepts only paired device credentials: `Authorization: Bearer <credential>` or, from browsers, the WebSocket subprotocols `mogu.v1, mogu.auth.<credential>`. URL query tokens and the private token are refused; failures get 401. `GET /pair` is the pairing WebSocket. `GET /healthz` needs no authentication and returns `{"ok":true,"protocol":1,"auth":1}`.
- The private token works only on `daemon.sock`. Tokens and credentials are never logged or included in error messages, and `mogud --help` does not show them.
- **Anyone holding a credential can run Pi and its tools (read and write files, run commands) with the daemon user's permissions. Mogu is not a sandbox.** Pair only trusted devices and revoke lost ones.
- The daemon has no built-in TLS. It listens on loopback, and optionally on literal private IPv4 addresses with plain `ws://` ([Private network](#private-network-plain-ws)): use those only on a trusted or encrypted private network. Otherwise reach it from another machine through a trusted HTTPS/WSS reverse proxy or an SSH tunnel.

### Plan usage (outbound requests)

Enabled by default. While a client is connected, the daemon reads the official OAuth logins configured for Pi on the host and queries the quota endpoints of `chatgpt.com` (Codex) and `api.anthropic.com` (Claude) at most once a minute each, over HTTPS only, without proxies or redirects, and without refreshing credentials. These endpoints are not public APIs and may change at any time. On failure it falls back to its own per-account caches in the state directory (`cache/quota-v1/`, `cache/claude-quota-v1/`, valid for 24 hours). Clients only receive display data, never OAuth credentials. To turn this off, start `mogud --no-plan-usage`: no credentials or caches are read and no requests are made.

## Session model

- **The daemon only manages running sessions** (sessions with a Pi instance). `sessions.live` lists only those; several clients can attach to the same running session and see the same content; extension dialogs go to whoever answers first.
- **Each client manages which sessions it has open**: tabs, drafts, scrolling and folding are client state that the daemon does not record.
- **A new session starts as a local draft**: `Ctrl+N`, `+ New session` and `/new` do not create a daemon session. The first send creates it (starts Pi, writes the session file) and applies the model and thinking level chosen while drafting. Session files that never got a conversation are removed when their Pi stops.
- **History opens read-only**: a session that is not running is a read-only preview of its file; no Pi, no write lock. The first write action (such as sending) takes the lock and starts Pi. A session held by another Mogu daemon stays read-only and the UI names the holder. Programs outside Mogu (such as `pi` started by hand) are not detected; do not write the same session from them at the same time.
- **Closing a tab means unsubscribing**: an idle session stops as soon as the daemon confirms it is idle; a running task continues in the background, shows a normal-to-dim sweep across its title in `RECENTS`, and is reclaimed after it finishes and stays idle for `--idle-timeout`. A disconnect is not a close: the session stays until the idle timeout, and tabs are restored from session files on reconnect.
- When the daemon exits it stops every Pi process it started. Operations with an unknown outcome (timeouts, Pi exiting unexpectedly) are reported explicitly and never retried automatically.

## Usage

### Dashboard (empty-session home)

A blank draft, or a loaded session without messages, shows the Dashboard; sending switches straight back to the conversation. It contains an activity heatmap, today's numbers, the Git worktree of the current project, model and token usage over the last 7 days, project activity, weekly activity, plan usage and shortcuts. Cards sit side by side on wide terminals and in one column on narrow ones; scroll for more cards and hover a heatmap cell for its date and turns.

History statistics cover **all projects on the daemon host** and use the daemon's local calendar day; the worktree card queries the directory selected by that client. All clients looking at the Dashboard share one background scan and one snapshot, refreshed at most about once a minute. A client unsubscribes when it switches to a conversation, hides every history widget or disconnects; once the last subscriber leaves, no new scans start. Viewing the Dashboard never starts Pi, creates sessions or calls a model. Any client holding the token can subscribe to these cross-project statistics, so do not hand the token to untrusted clients.

Choose **Dashboard** in `/setting` to preview a local layout. `Enter` or `Space` toggles a widget; `[` moves it up and `]` moves it down. In “Welcome message…”, `Ctrl+S` keeps the text in the draft; leave it blank to hide the heading. “Restore default layout” resets the draft’s widget order and visibility, not its welcome message. Back on the Dashboard page, choose **Apply and save** or press `Ctrl+S` to save all changes together. `Esc` discards the draft and returns to Settings. None of these preferences change what other clients receive.

### Sidebar

On the left by default (change with `sidebarPosition` in `tui.json` or **Sidebar position** in `/setting`). From top to bottom:

- **Project header**: current project name and session count. Click it (or `/project`) to open the project list below: `↑↓` to select, `Enter` to switch, `→` or click `⋯` for pin/rename/delete, and the last row adds a project (name + path). Projects are stored in `projects.json` in the daemon's state directory; which project is selected is client state. At startup the client selects the project of its workspace: the one whose directory is the launch directory or its deepest parent (compared by whole path components, e.g. `/a/foo` does not contain `/a/foobar`; nothing is resolved on either machine), the most recently used one if several share that directory. The project's own directory is then used, also when you start in a subdirectory. With an address and no `--cwd`, this client's current directory is tried first and the daemon's default directory second; a local path is never registered on the daemon by itself. This selection belongs to this client: it does not mark the project as used or change other clients. If no project contains the directory, the main pane shows a "Set up a project" form for the launch directory (`--cwd`, the local directory, or the daemon's default with an address). `--continue` waits for this choice. While the list is open, a reorder from another client keeps the highlighted row and the `⋯` menu on the same project.
- **RECENTS**: sessions of the current project, indented by branch. Working titles stay at normal brightness except for a dim band moving left to right; a static `?` marks sessions waiting for an answer; hover for details; sessions can be deleted here.
- **+ New session** and the **open session cards**.
- **Todo**: plan steps of the current session (`update_plan`); hover for the full goal and status; hidden once everything is done.
- **Footer**: a fixed bottom row. On the left, a dot and right arrow (`● ›`, or `● name ›` once the daemon is named) show the connection (green when connected, the error color when disconnected) and open the `DAEMON` list, styled like the project list: each daemon takes two rows, its name and then its address and connection state. The `⋯` at the top right of an entry names it; a saved address can also be deleted there, after confirmation, which removes only this client's saved address and name and does not affect the daemon or its sessions. A separate `+ Add daemon` button sits at the bottom of the list. An empty name restores the default. Names are stored only in this client's `tui.json` under `daemonAliases` (at most 40 characters, keyed by `local` for local discovery or by the WebSocket address). `+ Add daemon` opens the pairing form ([Pairing](#pairing)): address or share link, 7-digit PIN (hidden), optional name and “Remember the device credential” (off by default). Once the host approves, the address is saved to `daemonBookmarks` in `tui.json` (and the credential to `daemon-tokens.json` only when remembered); nothing connects automatically and the current session is unchanged. A daemon saved without its credential can be paired again. Choose another daemon in the list to switch to it (the local daemon is always listed): the TUI keeps one connection at a time, closes the old one and connects to the new one; the old daemon keeps running its sessions, and switching back restores its tabs and drafts. A daemon without a usable credential opens the pairing form instead; a refused credential asks you to pair again. Plan usage, when available, follows the selector and is right-aligned; the selector is shown even without plan usage. Open settings with `/setting`.
- **Plan Usage**: the middle of the footer shows **remaining** plan quota right-aligned, independent of the current session, always as `12% | 42% | 12%` (dim separators; low quotas keep their warning colors). When it does not fit, the leading whole percentages remain and ` | …` marks the rest; numbers are never cut. Hover the middle for about 200 ms to see progress bars and reset countdowns. It appears only for plans with a known remaining percentage; a missing reset time is omitted.

On narrow terminals the sidebar hides automatically, and `Tab` toggles a full-screen sidebar.

Drag the sidebar's divider (the pointer turns into a resize arrow over it) to change its width: at least 24 columns, and the conversation keeps at least 40. The width lasts until this client exits; it is not saved, and a smaller terminal narrows it without forgetting it.

### Model panel

- Open with `Ctrl+L`, a click on the footer model name, `/model`, or `/thinking` without arguments. Models are grouped by provider; `↑/↓` to select, `Enter` applies the model and closes the panel, `Tab` switches between enabled and all models. Click the `Thinking` or `Fastmode` row to expand its options, or scroll on the row to cycle. Inside the panel, `←/→` change the thinking level and `Alt+←/→` the Fastmode tier; `Esc` first closes a dropdown, then the panel.
- **Codex Fastmode**: `openai-codex` offers `normal`, `fast` and `ultrafast`. The running Pi needs the `codex-fast` and `pi-ui` extensions; without them the row is hidden. The footer shows the multiplier of the actual tier, with no suffix for `normal`; the tier actually served for `ultrafast` depends on the extension and model. The setting is shared by every client of one daemon; with no suitable Pi it is only kept in daemon memory (no Pi is started for it) and the next supporting Pi saves it. Concurrent saves may return `busy`.
- Without a local model catalog (such as `models-store.json` in the agent directory), drafts and sessions that are not running may show `select model(—)` in the footer; the real model appears once the session starts.

### Inspect tool results

Expand a tool card (click its header, or press `Ctrl+O` for all cards), then hover just inside its upper-right corner and click `View ↗`. Scroll inside the inspector to read the full result without losing your place in the conversation. Press `Esc` or click `Close ×` to return. The inspector sits beside the conversation; drag its left border to resize it (at least 20 columns, leaving the conversation 40; kept until the client exits, not saved). While a divider is held, the panes are clipped rather than reflowed, and they reflow on release; dragging a divider never selects or copies text. On narrow terminals (below 60 columns) the inspector uses the whole screen and has no border to drag.

Worker batches show each task’s status, activity, usage and result as updates arrive. Click a **task row** (anywhere on it, or `View ↗` at its right end; the batch header has no button) to open that task’s own conversation in the inspector, read-only: titled `Read-only · <task>`, rendered like the main session (Markdown, thinking, tool cards), with a status line such as `Live · read-only · <model>`. While the task runs it updates about every half second and follows the end; scroll up to stop following, scroll back to the end to follow again. With the pointer over the pane (or on a narrow screen), `Ctrl+O` and `Ctrl+T` expand tool cards and show thinking in the recording only, not in the main session; click a block to fold it. `View ↗` on a tool card in the recording opens it on a nested page: `Esc` or `← Back` returns, and `Esc` on the task page closes the inspector, leaving your place and draft in the main session as they were. Leading items of a very long recording are left out with a note; a recording without a complete end shows “Incomplete recording” with the original error at its end.

Reading a recording needs the session’s Pi to be running with the Worker and pi-ui extensions (the daemon reads it through Pi and never starts Pi for it). Otherwise, or when the task saved no recording or it is missing, unreadable or invalid, the page falls back to `Brief details · <task>`, built from the batch card, with the reason. Recordings of Worker tasks inside a recording only have the brief page.

### Fork from a turn

Hover one of your messages in a saved session and click `[Fork from here]` on its header (in the empty space left of a short bubble, otherwise over the right end of its top border). `/fork` lists the session's turns instead, newest first (`Turn N · <message>`, with the reply as detail); choose one with `Enter`. `app.session.fork` opens the same list but is unbound by default. There is no confirmation: the daemon copies the conversation up to the end of that turn's reply (it stops before your next message) into a new session file in the same directory, named `[n]<original name>`. The fork opens cold in a new, focused tab with an empty input; it is listed in the history under its source. The source tab, its running task, scroll position and draft stay as they were.

The button is hidden while a popup, form or project picker is open, while the sidebar has focus, while a fork is being created, on drafts and the Dashboard, on terminals lower than 8 rows or too narrow, when the inspector fills the screen, and where a toast, the model panel, a sidebar tooltip or the inspector covers it. A fork is refused, with the reason, when the turn is still running, its reply did not finish, the conversation changed meanwhile (choose again), the message is not in the current conversation, another process writes the session, or the daemon is too old for forking. If the connection drops while a fork is being created, the result is unknown and it is not retried; check the history list.

### Key bindings

Defaults are listed below; `/help` shows the bindings actually in effect.

| Scope | Key | Action |
| --- | --- | --- |
| Input | `Enter` | Send; steer while running |
| | `Alt+Enter` | Queue a follow-up while running (sent after this turn) |
| | `Ctrl+J`, `Shift+Enter` | New line |
| | `Ctrl+G` | Edit the current draft on the machine running `mogu`. Mogu uses `$EDITOR`, then `$VISUAL` if unset, then `vi`. For a GUI editor, use its wait option (e.g. `EDITOR='code --wait'`). Save and close to return the text to the input without sending it. If editing fails, the original draft is kept. |
| | `Esc` | Abort the run (closes completion/overlays first) |
| | `Ctrl+V` (`Alt+V` on Windows/WSL) | Paste from the system clipboard: images attach as `[imageN]`, copied files become images or `@path` references, text is inserted |
| | `Ctrl+C` | Clear input; press twice on empty input to quit the client |
| | `Ctrl+C`, `Ctrl+X` (with a mouse selection) | Copy the selection again (before clearing or quitting) |
| | `Alt+↑` | Pull queued messages back into the input |
| | `↑` (empty input) | Recall sent messages |
| Session | `Ctrl+N` | New session in the current project (created on first send) |
| | `Ctrl+↑` / `Ctrl+↓` | Previous / next open session |
| | `Ctrl+D` | Close the current tab (tasks keep running); quits when only an empty draft is left |
| | `F2` | Rename the current session or the selected sidebar item |
| | (unbound) | `app.session.fork`: fork from a turn (same as `/fork`) |
| Model | `Ctrl+L` | Open the footer model panel (or click the footer model name) |
| | `Ctrl+P` / `Shift+Ctrl+P` | Next / previous model |
| | `Shift+Tab` | Cycle thinking levels |
| View | `Ctrl+T` | Show/hide thinking |
| | `Ctrl+O` | Expand/collapse all tool cards |
| | `PgUp` / `PgDn` | Page |
| | `Ctrl+Home` / `Ctrl+End` | Jump to the top / back to the latest and follow |
| Sidebar | `Tab` | Focus the sidebar (`↑↓` select, `Enter` open, `Esc` back); accepts a completion when one is shown |
| | `Alt+S` | Show/hide the sidebar |
| | `Delete`, `Ctrl+D`, `Ctrl+Backspace` | Delete the selected session while the sidebar is focused (with confirmation) |
| | `Ctrl+R` | Rename the selected session in the sidebar or resume list |

Mouse: click sidebar items, tool cards, overlay options and the footer model; hover your message to fork from it; hover history and plan steps for details; scroll with the wheel. While the conversation overflows, scrolling it (wheel, `PgUp`/`PgDn`, jumping to the top or the latest, or dragging a selection past its edge) shows a scrollbar in its last column for under a second; it is not a click target and is never copied. Scrollbar and divider dragging are ported from pi-goui (MIT). Typing `/` opens command completion; `@` completes files in the current session's directory, or a new draft's project directory (on the daemon host).

**Paste images and files.** `Ctrl+V` (`app.clipboard.pasteImage`) reads the system clipboard with `wl-paste` (Wayland) or `xclip` (X11), so images and file-manager copies work in any terminal. An image attaches as an `[imageN]` marker at the caret; only images whose marker is still in the text are sent (renumbered in order), so deleting a marker drops the image, and `Ctrl+C` clears them all. Copied image files attach the same way; other copied files become `@path` references to paths on this machine, which a daemon on another host may not see. Without a helper the terminal's clipboard (OSC 52) is asked for text. Sending waits for a clipboard read in flight; a message with its images must stay under the daemon's 16 MiB frame limit, otherwise the image is not attached or the draft is kept. A failed send returns the images along with the text. Ported from pi-goui (MIT).

**Select and copy.** Drag with the left button over the conversation, the inspector (including a Worker task's conversation) or your draft in the input box. The text is highlighted while you drag and copied when you release, with a "Copied" notice; `Ctrl+C` (or `Ctrl+X`) copies the selection again instead of clearing the input or quitting. Dragging past the bottom of the conversation or the inspector scrolls it. A click that does not move still folds a block or opens a task, on release, so a drag never folds a card. Selection copies only: the caret and the draft stay as they are, and any other key or click ends it. Copied conversation text is what is on screen: frames, padding at line ends and Mogu's buttons are left out, while text inside nested cards is copied as shown. A draft copies exactly as typed: soft wraps join, line breaks and trailing spaces stay, and the placeholder is never copied. The input box does not scroll while you drag. Copying uses OSC 52, so the terminal must allow it (over SSH and tmux it may need `set -g set-clipboard on`); hold `Shift` to use the terminal's own selection instead. Text selection is ported from pi-goui (MIT).

**Files and links.** Links and file paths in messages, in the conversation and in a Worker task's conversation, show a hand pointer; tool details have none. A click (a press and release without moving; never a drag or a `Shift` click) acts on them, as chosen under **Clicking files and links** in `/setting` (`linkClick` in `tui.json`). **Open** (the default): an `http`/`https` link opens in the browser (`xdg-open` on Linux and the BSDs, `open` on macOS; other systems show an error), and a regular file opens in `$EDITOR`, else `$VISUAL`, else `vi`, which takes over the terminal until you quit it. Relative paths are taken from the session's directory and a `:line[:column]` suffix is ignored. The variable may name a program or a simple command line such as `code --wait`; quotes group words, nothing is expanded, and no shell runs. Other schemes, network paths (`//host/…`) and directories are refused. **Copy**: the link or path is copied with OSC 52. Everything opens on the machine running `mogu`. With a remote daemon, a matching path opens the **local** file, not the remote one. If the file is missing locally, Mogu copies the path and tells you; it never asks the daemon to open anything. Ported from pi-goui (MIT).

### Slash commands

| Command | Description |
| --- | --- |
| `/new` | New session (local draft) |
| `/project`, `/cd` | Choose, add or manage projects in the sidebar |
| `/resume`, `/sessions` | Browse and resume past sessions. The TUI and Web client load recent messages first; scroll up to fetch older pages. An oversized item is shown as a placeholder until you request its contents. Older daemons still send the full transcript. |
| `/model` | Open the model panel (model, thinking level, Fastmode) |
| `/thinking [level]` | Open the model panel; with an argument, set the thinking level directly |
| `/name <name>`, `/rename` | Rename the current session |
| `/fork` | Fork from a turn into a new session (opens in a new tab) |
| `/delete` | Permanently delete the current session (with confirmation) |
| `/close` | Close the current tab (running tasks continue on the daemon) |
| `/compact [instructions]` | Compact the context |
| `/abort` | Abort the current run |
| `/setting` | Open client preferences (not Pi's `/settings`). Under **Theme**, browsing only previews colors; `Enter` applies and saves, `Esc` returns without applying. Under **Dashboard**, preview the layout and greeting; `Ctrl+S` applies both, `Esc` discards the draft. `Enter` on sidebar position, language, message style or link clicks switches and saves in place. |
| `/help`, `/hotkeys` | Key and command reference |
| `/quit` | Quit the client (the daemon and tasks keep running) |

Other `/commands` (extensions, prompt templates, skills) are sent to Pi unchanged. Drafts and sessions that are not running only complete built-in commands.

## Client settings `tui.json`

Stored in the state directory of the client machine (default `~/.config/mogu/tui.json`) and only affects that client:

```json
{
  "theme": "gradient-classic",
  "sidebarPosition": "left",
  "dashboard": [{"id": "worktree"}, {"id": "weekly-activity", "hidden": true}],
  "dashboardWelcome": "",
  "language": "en",
  "linkClick": "open",
  "messageStyle": "style2",
  "keybindings": {
    "app.session.new": "ctrl+n",
    "tui.input.newLine": ["ctrl+j"],
    "app.thinking.toggle": []
  }
}
```

- `theme`: built-in theme name, default `gradient-classic`; saved under **Theme** in `/setting`.
- `sidebarPosition`: `left` (default) or `right`; any other value is reported at startup and treated as left. Saved under **Sidebar position** in `/setting`.
- `dashboard`: ordered widget list; known widgets that are not listed are appended in default order. `dashboardWelcome` sets the welcome message, `""` hides it. Also editable under **Dashboard** in `/setting`.
- `language`: UI language, `en` or `zh`; saved by `/setting`. When it is missing or not one of these values, the client's locale decides: the first non-empty of `LC_ALL`, `LC_MESSAGES`, `LANG` selects Chinese if its language part is `zh` (such as `zh_CN.UTF-8`), otherwise English; with none set, English. The language only changes Mogu's own client UI text. Your messages, model replies, tool output, session and project names, notices from the daemon or Pi extensions (except the known facts the daemon sends with a `code`, such as auto-naming, context compaction, hidden sensitive files and Worker/Codex settings, whose wording follows the language while names, paths and reasons stay as sent), and Pi's own command descriptions are shown as they are.
- `linkClick`: what clicking a file or link in a message does, `open` (default) or `copy`; any other value is reported at startup and treated as `open`. Saved by `/setting`.
- `messageStyle`: message list style, `style1` (bordered messages; expanded tool results drop their boxes for a dim tree guide under the call row (`│` on each row, `└` on the last)), `style2` (default; minimal, no borders, soft theme-derived backgrounds on user messages and tool results) or `style3` (user messages use the selected session card’s background, while assistant replies use the terminal background; left markers show ownership: at the column edge for agent replies and beside the right-aligned bubble for your messages; expanded tool results use the same dim `│`/`└` guide as `style1`); any other value is reported at startup and treated as `style2`. Saved by `/setting`. In every style the messages and input box share a centered column: full width up to 110 cells, then 110 plus 80% of the extra pane width, capped at 180.
- `keybindings`: action name → one key or a list of keys; an empty list unbinds. Action names and defaults are in [internal/tui/config/defaults.json](../internal/tui/config/defaults.json).

Saving one setting keeps every other entry in the file.

## Protocol overview

To write your own client, start with the [protocol guide](protocol.md): it covers connecting, messages, the session flow, errors and compatibility. This section is a compact index. The authoritative definitions are [internal/proto/proto.go](../internal/proto/proto.go) (methods, events, parameters, error codes) and [internal/view/view.go](../internal/view/view.go) and [internal/view/dashboard.go](../internal/view/dashboard.go) (display data); this is only an index. The current protocol version is 1.

- One WebSocket per client: `GET /ws`, JSON text frames, authentication as above (pairing: [internal/proto/pairing.go](../internal/proto/pairing.go)).
- Frames: request `{"id":N,"method":"...","params":{...}}`; response `{"id":N,"result":...}` or `{"id":N,"error":{"code","message"}}`; event `{"event":"...","data":...}`. Every request gets exactly one response; receivers ignore unknown fields and events.
- `session.subscribe` returns a `Snapshot` (full by default, recent items only when a byte budget is requested and supported), followed by `session.patch` events with consecutive `Revision`s. Frames to one connection are totally ordered and the snapshot response precedes later patches. Clients apply patches with `proto.Snapshot.Apply`; on `ErrResync` (revision gap or mismatched item) they subscribe again. Connections that cannot keep up are dropped; reconnect and resubscribe.
- Error codes: `bad_request`, `unknown_method`, `not_found` (the handle was reclaimed; `session.open` the file again), `busy`, `read_only`, `backend`, `unknown`, `internal`, `shutting_down`. **`unknown` means the outcome is unknown; clients must not retry automatically.**

| Category | Methods |
| --- | --- |
| daemon | `daemon.info`, `daemon.shutdown` |
| Session lists | `sessions.live` (running sessions), `sessions.list`, `sessions.dirs`, `sessions.rename`, `sessions.delete` |
| Projects | `projects.list`, `projects.add`, `projects.use`, `projects.rename`, `projects.pin`, `projects.delete` |
| No Pi needed | `models.preview`, `fs.dirs`, `fs.files`, `fs.git` (`withLines:true` also returns worktree line counts) |
| Codex Fastmode | `fast.get`, `fast.set` (the daemon's desired tier; a session's actual tier is `SessionMeta.fast`) |
| Dashboard | `dashboard.subscribe` (returns the full current snapshot at once), `dashboard.unsubscribe`; per connection, independent of sessions, idempotent |
| Plan usage | `usage.plans` (the daemon host's quotas, no session needed) |
| Session handles | `session.new`, `session.open`, `session.close`, `session.subscribe`, `session.unsubscribe` |
| Session actions | `session.prompt`, `session.abort`, `session.dequeue`, `session.compact`, `session.models`, `session.setModel`, `session.thinkingLevels`, `session.setThinking`, `session.commands`, `session.dialog` |

| Event | Sent to | Description |
| --- | --- | --- |
| `sessions.live` | all connections | Running sessions (full replacement) |
| `sessions.changed` | all connections | History on disk changed; call `sessions.list` again |
| `projects.changed` | all connections | Project list (full replacement) |
| `fast.changed` | all connections | Desired Codex Fastmode tier and options |
| `dashboard.changed` | Dashboard subscribers | Full snapshot replacement, not a delta. The subscribe response precedes later events. `revision` is only comparable within one daemon lifetime; resubscribe after reconnecting |
| `usage.changed` | all connections | Plan quotas (full replacement) |
| `session.patch` | subscribers | Session delta |
| `session.notify` | subscribers | Extension notification; known facts add optional `code`/`params` |
| `session.editor` | subscribers | Extension sets the input text |
| `session.closed` | subscribers | The handle is gone (session deleted, or a session without conversation stopped) |

## Development and testing

See the [contributing guide](../CONTRIBUTING.md) for building, isolated testing, dependency rules and release checks. In short:

- Tests must isolate `HOME`, `MOGU_STATE_DIR` and `PI_CODING_AGENT_DIR` and use a fake Pi instead of real models; development also needs `git` and `python3`.
- `tests/fake_rpc.py`: a fake Pi with history, streaming replies, extension dialogs, plans, status/widget fixtures; it only writes under `$MOGU_TEST_DIR`.
- `tests/fake_daemon_cases.py`: a fault-injection proxy around `fake_rpc.py` (event floods, identity drift, incomplete command catalogs, delayed stats).
- `tests/fake_daemon_blank.py`: a minimal fake Pi without history that writes session files the way Pi does.
- `tests/e2e-env.sh`: creates an isolated sandbox and provides `mogu_daemon_start` / `mogu_daemon_stop` (which only touch the sandbox daemon).
- `tests/ptyshot`: runs a program in a PTY, injects keys and mouse events and prints plain-text screenshots (step syntax in its header comment). It is a development tool, not a release artifact.

```sh
. tests/e2e-env.sh                 # temporary HOME, state and agent directories
go build -o bin/ ./cmd/... ./tests/ptyshot
mogu_daemon_start               # starts bin/mogud in the background with the fake Pi
cd "$MOGU_E2E/proj"
"$MOGU_SRC/bin/ptyshot" -w 120 -h 36 -- "$MOGU_SRC/bin/mogu" -- \
    wait:1200 text:hello key:enter wait:1500 shot
mogu_daemon_stop
```

## Known limitations

- Pi is the only backend; tested on Linux only.
- Not implemented yet: embedded terminal, image previews, third-party card plugins.
- No built-in TLS; remote access needs your own SSH tunnel or HTTPS/WSS reverse proxy, plus pairing.
- Plan usage depends on non-public endpoints and may break.

## License and provenance

MIT licensed; see [LICENSE](../LICENSE) (the original copyright notice is kept). Parts of the code are adapted from the MIT-licensed pi-goui project; its copyright notice is kept in `LICENSE`, and the affected source files say so in their comments.
