# Mogu User and Reference Guide

[简体中文](guide.zh-CN.md) · [Back to README](../README.md) · [Protocol](protocol.md) · [Contributing](../CONTRIBUTING.md) · [Roadmap](../README.md#roadmap) · [Documentation](README.md)

Mogu is a daemon-plus-client interface for coding agents. Source: <https://github.com/yaocccc/mogu> (Go module `github.com/yaocccc/mogu`). It supports [Pi](https://pi.dev/) and native Codex App Server.

- **`mogud`**: the long-running daemon. It manages backend sessions (processes, session projections, queued messages, extension dialogs) and exposes one WebSocket protocol.
- **`mogu`**: the terminal UI (Bubble Tea), a **pure client**. It never reads session files, never starts agents and never touches the daemon host's file system; all data and actions go through the protocol, so it can run on a different machine from the daemon.
- **[Mogu Web](../web/README.md#use)** uses the same protocol. Serve the page separately and pair the browser, even on the daemon host.

Mogu reads native history from Pi JSONL files and Codex threads. Within one daemon each session has at most one writer. Mogu takes no cross-process session lock, so another daemon or program (such as `pi` started by hand) is neither detected nor excluded; do not let them write a session Mogu has open. The project list is `projects.json` in the state directory. More clients, plugins, backends and multi-machine setups are planned; see the [roadmap](../README.md#roadmap).

- **Setup** · [Build and run](#build-and-run) · [Backends](#choosing-backends) · [mogud.json](#mogudjson) · [Pairing](#pairing) · [Environment](#environment-variables)
- **Daily use** · [Sessions](#session-model) · [Usage](#usage) · [Keys](#key-bindings) · [Commands](#slash-commands) · [Client settings](#client-settings-tuijson)
- **Operations** · [State and security](#state-directory-and-security) · [Blocked writes](#the-message-ended-but-writes-are-still-blocked) · [Backups](#stop-back-up-and-restore) · [Notifications](notifications.md)
- **Reference** · [Protocol](#protocol-overview) · [Development and testing](#development-and-testing) · [Known limitations](#known-limitations) · [License](#license-and-provenance)

## Build and run

Build with Go 1.26+ and `make` on Linux. Configure `pi`, `codex` or both on the daemon host. Check [backend discovery](#choosing-backends) before starting to control which histories the daemon scans.

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build   # builds bin/mogu and bin/mogud; never starts or restarts services

# terminal 1: start the daemon by hand (foreground, Ctrl+C to stop)
bin/mogud

# Terminal 2, from the same repository root
bin/mogu --check
bin/mogu
```

Alternatively, `go install github.com/yaocccc/mogu/cmd/mogu@latest` and `go install github.com/yaocccc/mogu/cmd/mogud@latest` install both programs into `$GOBIN` (default `$(go env GOPATH)/bin`); run them as `mogud` and `mogu`.

The daemon must be started manually; `mogu` never launches it. When no daemon is running, `mogu` asks you to start `mogud` in another terminal and exits with status 1. `bin/mogu --check` only checks the connection: on success it prints the `daemon.info` JSON and exits with 0.

## Choosing backends

Run `bin/mogud` without a backend list to keep Pi as the default and discover `codex` on the host PATH at startup. If the executable is available and the existing `CODEX_HOME` (default `~/.codex`) passes storage identity checks, the daemon adds Codex and scans its history. Paired clients can browse these records. Discovery never edits the configuration or signs you in. Use `--auto-backends=false` to disable discovery.

An explicit `backends` list takes precedence. An empty array disables all instances. See the examples for [Pi only](../examples/backends/pi-only.json), [Codex only](../examples/backends/codex-only.json), or [both](../examples/backends/pi-and-codex.json). **Back up the existing `<state-dir>/mogud.json` first** and merge any existing listen and other settings. Use an owner-only regular file (0600) in a private directory (0700). Restart the daemon to apply it.

1. Set up the chosen native CLI on the daemon host first. Pi uses its agent directory (`PI_CODING_AGENT_DIR`); Codex uses an existing private `CODEX_HOME` or `~/.codex`. An instance can set `root` to an absolute native directory and `bin` to an executable name or trusted absolute path. The examples inherit those directories. Do not point different instances at the same store, put backend login credentials in the JSON, or accept these settings from a project or browser. Mogu does not copy logins, start a login flow or change the native sandbox.
2. Use the existing TUI or Web model menu to choose an instance, model and thinking level. The selection stays in this tab until you send. A model change within the same instance keeps the current session. Sending to another instance opens a new native session in this tab. Pi A → Codex B → Pi C leaves three independent sessions. Reopen A to continue that original task. A fresh draft also creates its session on first send. An unavailable route never silently falls back to another instance.
3. A cross-instance send waits for earlier work and native queues to finish. The first ordinary user message contains **a visible Markdown excerpt and the latest request**. There is one inference. Current images use the target’s normal capabilities. Past images, reasoning and tool traffic stay behind. The [`handoff.maxBytes` setting](#mogudjson), model capacity and transport limits bound the excerpt. The original task, user constraints and recent exchanges take priority. Further switches flatten previous handoff text locally. Check that the target may receive public text, including code and potentially sensitive information.
4. Reconnect by session ID. Deleting a source leaves any copied text in other sessions. Deleting the destination leaves the source intact. **Permanent deletion removes native history.** For Codex and legacy mixed sessions, one confirmation covers every native member, including all Codex-spawned descendant threads. This cannot be undone. If an older Codex lacks deletion support or a fork or attached thread still references the history, you can confirm hiding separately. Hiding keeps native history. Restore hidden conversations from **Hidden** in `/resume`. In the browser it closes the tab but keeps its unsent draft by session ID; restore and reopen the session to continue editing. Successful permanent deletion clears the draft and its in-memory attachments, even if no filename is shown. The browser offers **Force delete** only for deletion by file. A busy `logicalId` delete reports the refusal; it cannot stop the run or bypass an unresolved operation.

### Codex context usage

The footer shows the most recent context usage reported by Codex. When the window size is known it shows the percentage and token count. Otherwise it shows only the used tokens. Older conversations without a reading stay blank until Codex reports usage.

On a clean shutdown the daemon caches readings for up to 512 recent threads in `<state-dir>/context-v1.json`. It stores only hashes of thread identities and history fingerprints along with numeric usage. Reopening a conversation restores the reading only when both the native thread and its history version match.

## Startup options and connections

### mogud flags

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `listen` in `mogud.json`, otherwise `127.0.0.1:8765` | One or more TCP listen addresses, comma separated (at most 8; duplicates dropped), e.g. `127.0.0.1:8765,192.168.31.141:8765`. Each host must be loopback (`127.0.0.1`, `::1`, `localhost`) or a literal private IPv4 address (`10/8`, `172.16/12`, `192.168/16`); wildcards (`0.0.0.0`, `::`), public addresses and host names are refused, and if one address cannot be bound the daemon does not start. Port `0` picks a random port. Listeners on private addresses speak plain `ws://`: see [Private network](#private-network-plain-ws) |
| `--token` | empty | Private token for local clients on the private socket only; never accepted over TCP. When both are set, `--token` wins over `MOGU_TOKEN`; the environment variable is recommended so the token does not show up in process lists. With neither, the `token` file in the state directory is read or generated |
| `--pi` | `$PI_BIN`, otherwise `pi` on `PATH` | Pi executable |
| `--auto-backends` | `true` | When `backends` is omitted, also detect local Codex at startup and scan its history |
| `--agent-dir` | `$PI_CODING_AGENT_DIR`, otherwise Pi's default | Pi agent directory (sessions, settings, model catalog) |
| `--cwd` | the daemon's working directory | Default project directory (`defaultCwd` in `daemon.info`) |
| `--idle-timeout` | `10m` | Release the writer when a session without subscribers has been idle this long. `0` disables the timeout |
| `--no-plan-usage` | `false` | Disable plan usage: no quota credentials or caches are read and no quota endpoints are called |
| `--state-dir` | `$MOGU_STATE_DIR`, otherwise `~/.config/mogu` | Private state directory |
| `--version` | | Print the version |
| `--pair` | | Pair a device with the **running** daemon and wait (see [Pairing](#pairing)); with `--public-url`, `--web-url` |

Use `mogud pair` with `open`, `status`, `approve CODE`, `cancel`, `list` or `revoke ID` for separate host controls. Put `--state-dir DIR` after the subcommand and before its argument, e.g. `mogud pair revoke --state-dir DIR ID`. These commands and `--pair` use only the private socket.

The daemon serves only its WebSocket endpoints (`/ws`, `/pair`) and `/healthz`; it does not serve the WebUI. Serve the WebUI's static files (`web/dist`) with any web server on **another port** (see [web/README.md](../web/README.md)).

#### mogud.json

The daemon reads the optional `<state-dir>/mogud.json` at startup. Command-line flags take precedence. Use a regular file owned by the daemon user, preferably mode `0600`. The daemon rejects symlinks, files writable by others, files over 64 KiB, malformed JSON, unknown or duplicate keys and `null` values. The following example assumes the listed IP addresses are assigned to this host.

```json
{
  "listen": ["127.0.0.1:8765", "192.168.31.141:8765", "10.147.83.2:8765"],
  "publicUrl": "ws://192.168.31.141:8765/ws",
  "webUrl": "http://192.168.31.141:8080/",
  "trustAll": false,
  "trustedDirectories": []
}
```

- `listen`: as `--listen` (an array, or one comma-separated string).
- `publicUrl`, `webUrl`: defaults of `mogud --pair --public-url` and `--web-url`.
- `backends` lists native instances. Give each a unique `id`, a `driver` of `pi` or `codex` and `"enabled": true` to activate it. Omitting `enabled` disables that entry. Optional `name`, `root` and `bin` set its label, absolute storage directory and executable. See [examples and discovery](#choosing-backends).
- `defaultBackend` names an enabled instance by ID. It defaults to the first enabled entry. If its model is unavailable, choose a model explicitly.
- `handoff.maxBytes` limits copied history on a cross-instance send. The default is 32 KiB. An explicit integer from 1 through 16777216 sets the cap in bytes. Target context and frame limits can reduce it further.
- `notify.webhook`: optional. `url` receives an HTTP `POST` with a JSON event when a turn completes, fails or is cancelled, or when the agent waits for an answer or approval; `headers` (string to string) are added to each request, e.g. `{"Authorization": "Bearer …"}`. Omitted means notifications are off. Events contain session content (input, final reply, questions), so configure only a trusted service. See [Notifications](notifications.md).
- `plugins`: optional list of Lua plugin IDs to enable, for example `["turns"]`. Nothing loads unless listed. IDs match `[a-z][a-z0-9_-]{0,31}`, at most 16, no duplicates; an invalid list stops mogud from starting. See [Lua plugins (trial)](#lua-plugins-trial).
- `trustedDirectories`: exact, clean absolute paths on the daemon host, for example `["/home/me/work/mogu"]`. **Trust (mogu)** adds only this path after a successful approval. No descendants or symlink aliases. A new session using a reused path inherits the rule; remove it before repurposing the path.
- `trustAll` (default `false`): **automatically approve supported Codex requests in every directory**, even with an empty list. Both settings cover commands, network access, file changes and permissions for all clients. The directory selects sessions, **not** what their operations can affect. Neither option answers ordinary questions or grants permissions to Pi.

`/reload` (or `SIGHUP`) applies `plugins`, `notify` and `handoff.maxBytes` without a restart; see **Reload** under [Lua plugins (trial)](#lua-plugins-trial). Other keys, such as `listen` and `backends`, need a restart.

To revoke, set `trustAll` to `false` and remove the path from `trustedDirectories`. The daemon rereads these settings for new approvals, including on open sessions. This cannot undo submitted answers or separate Codex grants. Avoid editing while a client is saving trust; on Linux use `flock mogud.json.lock vi mogud.json` from the state directory to coordinate with the daemon.

Arguments after `--` are passed to every Pi instance, but only startup configuration options are accepted (such as `--provider`, `--model`, `--thinking`, `--extension`/`-e`, `--skill`, `--no-extensions`, `--offline`; see [cmd/mogud/args.go](../cmd/mogud/args.go) for the full list). Mode and session options and positional arguments are rejected:

```sh
bin/mogud -- --no-extensions --thinking high
```

### mogu flags

| Flag | Description |
| --- | --- |
| `--url` | Daemon WebSocket URL: `wss://` (trusted TLS proxy), or `ws://` to a loopback address (SSH tunnel) or a literal private IPv4 address ([Private network](#private-network-plain-ws)). Overrides `MOGU_URL`. Without either, the TUI restores its last successful connection; on first use it discovers the local daemon |
| `--token` | Paired device credential (`mogu_dev_…`) for an explicit URL; wins over `MOGU_TOKEN` (the environment variable is recommended). Without either, the credential saved for exactly that URL is used. The local private token is never sent to an explicit URL |
| `--cwd` | Project directory on the daemon host; when given, it alone picks the startup project. Default: the current directory with local discovery; with an explicit or restored remote address, the daemon's default directory, but a registered project containing this client's current directory is preferred (see the project header below) |
| `--session` | Open a compatible Pi session by its file path on the daemon host. Use `/resume` to browse other native sessions |
| `--continue`, `-c` | Open the most recent session of the current project (not with `--session`) |
| `--check` | Check the connection without entering the UI |
| `--version` | Print the protocol version |

### Pairing

Restoring a remote daemon uses only the pairing saved for that address. If restoration fails, the TUI tells you and tries the local daemon without overwriting the remembered target. With `--session` or `--continue` it stops instead, so it cannot open a session on the wrong machine. `--check` neither uses nor changes the remembered target.

The local TUI needs no setup: it reaches this machine's daemon through the private socket. Every other client — a TUI on another machine, the WebUI (even on the same machine) or a script — gets its own device credential by pairing. Pairing is always started on the daemon host and confirmed on both sides.

1. Make the daemon reachable: put a trusted HTTPS/WSS reverse proxy in front of it (devices then use, for example, `wss://mogu.example.com/ws`), use an [SSH tunnel](#ssh-tunnel), or, on a trusted private network, let it listen on a private address ([Private network](#private-network-plain-ws)). Clients accept plain `ws://` only to a loopback or literal private IPv4 address.
2. On the daemon host, with `mogud` already running:

   ```sh
   bin/mogud --pair --public-url wss://mogu.example.com/ws --web-url https://mogu-web.example.com/
   ```

   It prints a 7-digit PIN, a link and a QR code, then waits. The PIN is single-use and valid for at most 2 minutes. A window allows 5 attempts from all devices together; an attempt counts as soon as the daemon answers it, even if the device then disconnects.
   - With `--web-url`, the link and the QR code open the WebUI with the address and PIN prefilled in the URL fragment (`#daemon=…&pin=…`), which browsers do not send to the server. Scan it with a phone's camera.
   - Without `--web-url`, the link is the daemon address itself (`wss://…/ws#pin=…`). Paste it into the TUI or WebUI, or scan the QR code with the WebUI's built-in scanner; a phone's camera app cannot open it.
   - Without `--public-url`, the link uses `publicUrl` from `mogud.json`, otherwise the daemon's first private listen address (its other private addresses are printed as “Also reachable at”), otherwise its loopback address, which works only on this machine. Without `--web-url`, `webUrl` from `mogud.json` is used.
   - Bad addresses (from flags or `mogud.json`) are refused before a window opens.
   - The QR code is drawn locally and never uploaded.
3. On the device, open **+ Add daemon** (TUI daemon list or WebUI), paste the link or enter the address and PIN, optionally a name, check the target address, and submit.
4. The device and the host show the same 6-digit check code. Compare them, then type the code on the host to approve. Only then does the device receive its credential: the PIN only requests pairing and never grants access by itself.

`Esc` or `Ctrl+C` in `mogud --pair` cancels the pairing window only; the daemon keeps running. Without an interactive terminal, use the separate commands `mogud pair open`, `mogud pair status`, `mogud pair approve 123456` and `mogud pair cancel`.

Pair only on trusted devices. After pairing or re-pairing, the client automatically saves the credential for that daemon address. The TUI uses `daemon-tokens.json` (mode `0600`); Web uses the page origin's `localStorage`. If persistent storage is unavailable, Web warns you and uses `sessionStorage` for this tab only. If neither is available, allow browser storage and pair again. When a device is no longer trusted, revoke it on the host (below) and remove the address from the client's list. Pair again if the credential is gone. A `--token` or `MOGU_TOKEN` given on the command line is used for that run only and is not saved.

Once the host approves, the client goes straight into the paired daemon's workspace, with no extra Connect step and no return to the list. Afterwards, use the daemon list at the bottom left to switch workspaces; apart from pairing, only an explicit choice there changes the workspace. Sessions from other daemons used in this run stay in the open-session list (see below); in Web, a daemon set to follow active sessions on startup joins it again after a reload. Tasks on the previous daemon keep running. The TUI restores its tabs and drafts when you switch back. See [Web session recovery](../web/README.md#what-it-does) for browser behavior.

List and revoke paired devices on the host; revoking disconnects the device at once:

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

Upgrading: clients that used the daemon token remotely must pair again. That token is now accepted only on the private socket.

Upgrading to encrypted transport (`auth` 2): existing pairings keep working without pairing again, but old and new versions cannot connect to each other and nothing falls back to plaintext. Upgrade `mogud`, remote TUIs and the deployed WebUI files together. The local TUI on the private socket is unaffected. See [Transport encryption](protocol.md#transport-encryption).

#### Private network (plain ws://)

On a trusted LAN or an encrypted overlay network (e.g. EasyTier), the daemon can listen on its private addresses directly, without a proxy or tunnel, and serve devices over `ws://` (the WebSocket content is still encrypted):

```sh
bin/mogud --listen 127.0.0.1:8765,192.168.31.141:8765,10.147.83.2:8765
# WebUI static files on another port, e.g.:
python3 -m http.server 8080 --bind 192.168.31.141 --directory web/dist
# pair (the daemon's first private address is shared by default):
bin/mogud --pair --web-url http://192.168.31.141:8080/
```

The Go client and the TUI accept `wss://` to any host, and `ws://` only to loopback or to a literal private IPv4 address (`10/8`, `172.16/12`, `192.168/16`); no allow-list is needed. Plain `ws://` to a public address or a host name is refused; connections to private addresses use no proxy, refuse redirects and check that they reached exactly the address in the URL. The WebUI looks only at its own page: an `https://` page must use `wss://` (except `ws://` to loopback); an `http://` page may use `ws://` or `wss://` to any host, and for non-loopback `ws://` notes that the connection is encrypted but the `http://` page itself is not protected, so whether that network can be trusted is your call. Page and daemon use different ports. `mogud --pair` accepts `--public-url ws://PRIVATE-IP:PORT/ws` and `--web-url http://PRIVATE-IP:PORT/`. A page served over `https://` cannot open a plain `ws://` daemon on another host (browsers block mixed content): use an `http://` WebUI on the private network, or `wss://`. Scan the QR code with the phone's camera app or paste the link: the WebUI's in-page scanner needs HTTPS.

**Security.** WebSockets to `mogud` are [encrypted](protocol.md#transport-encryption) even over plain `ws://`: the PIN, the device credential and session content cannot be read or altered on the network. Pairing uses CPace, so an observer cannot guess the PIN offline, and each window allows only 5 attempts. This does not protect the WebUI page itself: a page served over plain `http://` can be altered on the network to steal what you type or display. Traffic metadata (addresses, timing, sizes) stays visible. Use plain `http://` only on a network you trust; on the internet, use HTTPS/`wss://` or an SSH tunnel. Never forward these ports to the internet.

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

On the remote host run `bin/mogud --pair --public-url ws://127.0.0.1:18765/ws`. Pair from the local TUI using this address; the credential is saved, so a separate `--check` process can use it. With the tunnel open, verify the connection below. Omit `--check` to enter the TUI.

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
| `CODEX_HOME` | mogud | Default native storage for an enabled Codex instance |

## State directory and security

The state directory (default `~/.config/mogu`) must have mode `0700` and must not be a symlink:

| File | Description |
| --- | --- |
| `daemon.json` | Discovery record: PID, URL (first loopback listener, otherwise the first listener) and URLs (all listen addresses), private socket path, token, agent directory, start time. `0600`, removed when the daemon exits cleanly |
| `mogud.json` | Optional daemon settings ([mogud.json](#mogudjson)) |
| `AGENTS.md` | English guide for coding agents that help write configuration or [Lua plugins](#lua-plugins-trial) (default text: [cmd/mogud/assets/AGENTS.md](../cmd/mogud/assets/AGENTS.md)). mogud creates it at startup whenever it is missing and never overwrites it; edits are kept, and a deleted file is restored on the next start |
| `plugins/` | Lua plugin sources, `plugins/<id>.lua` or `plugins/<id>/init.lua`; only IDs listed in `mogud.json` `plugins` load |
| `paired-devices.json` | Paired devices of this daemon (hashes only), `0600` |
| `daemon.sock` | Private Unix socket (`0600`) for local clients and the host-only pairing controls |
| `token` | Persistent token (generated when neither `--token` nor `MOGU_TOKEN` is given), `0600` |
| `daemon.lock` | Single-instance lock: one daemon per state directory |
| `sessions/index.sqlite` | Native session identities, user metadata, receipts and legacy history references. The daemon user must own `sessions/` (`0700`) and its index, journals and backups (`0600`). [Back up the complete state directory offline](#stop-back-up-and-restore). |
| `projects.json` (+ `projects.json.lock`) | Project list of this daemon user, `0600`; replaced atomically under the lock |
| `dashboard/` | Dashboard snapshots and dedup ledgers, separated per history source; contains project paths, model names and usage, never conversation text |
| `tui.json` | Client preferences (see below), read and written only by `mogu` |
| `daemon-tokens.json` | Device credentials saved by TUI pairing, keyed by daemon address, `0600` |
| `context-v1.json` | Cached [Codex context usage](#codex-context-usage) written on clean shutdown |
| `cache/quota-v1/`, `cache/claude-quota-v1/` | Per-account plan usage caches for Codex and Claude (valid for 24 hours, rebuilt automatically) |

Mogu no longer uses cross-process session locks. `daemon.lock` in the state directory only keeps two daemons from sharing one state directory; daemons with different state directories can still start. Files left in `~/.config/mogu/locks` by earlier versions are ignored and need no cleanup.

The machine running `mogu` stores `tui.json` and `daemon-tokens.json`. The other files in the table live on the daemon host. Browser preferences and drafts use browser storage.

Paired devices are stored per daemon instance in its state directory, in `paired-devices.json` (`0600`). It holds only each device's ID, label, approval time and a hash of its credential, never PINs, check codes or credentials. Earlier versions kept it in `~/.config/mogud/pairing/<instance>/paired-devices.json`; when the state directory has no `paired-devices.json`, `mogud` checks that file, moves it in atomically and then removes it and its empty directories. An unsafe or malformed legacy file stops the daemon instead of silently dropping devices.

- On TCP, `GET /ws` and `GET /pair` require the subprotocol `mogu.noise.v1` and the [encrypted transport](protocol.md#transport-encryption). `/ws` accepts only paired devices, which prove their credential inside the encrypted channel; credentials in headers, subprotocols or URL queries and the private token are refused (HTTP 401), and unknown devices are closed with code 4401. `GET /healthz` needs no authentication and returns `{"ok":true,"protocol":1,"auth":2}`.
- The credential hashes in `paired-devices.json` also authenticate the daemon to its devices: anyone holding them can impersonate the daemon and obtain those devices' credentials. Protect the file like a private key. Encryption does not help with a credential that has already leaked (for example over plain `ws://` in earlier versions): revoke the device and pair again.
- The private token works only on `daemon.sock`. Tokens and credentials are never logged or included in error messages, and `mogud --help` does not show them.
- **Anyone holding a credential can run enabled agents and their tools (read and write files, run commands) with the daemon user's permissions. Mogu is not a sandbox.** Pair only trusted devices and revoke lost ones.
- The daemon has no built-in TLS. It listens on loopback, and optionally on literal private IPv4 addresses ([Private network](#private-network-plain-ws)); WebSockets are encrypted either way, but a WebUI page served over plain `http://` is not protected. Across untrusted networks use a trusted HTTPS/WSS reverse proxy or an SSH tunnel.

### Plan usage (outbound requests)

Enabled by default when the daemon has a Pi agent directory. A Codex-only configuration skips these queries. While a client is connected, the daemon reads the official OAuth logins configured for Pi on the host and queries the quota endpoints of `chatgpt.com` (Codex) and `api.anthropic.com` (Claude) at most once a minute each, over HTTPS only, without proxies or redirects, and without refreshing credentials. These endpoints are not public APIs and may change at any time. On failure it falls back to its own per-account caches in the state directory (`cache/quota-v1/`, `cache/claude-quota-v1/`, valid for 24 hours). Clients only receive display data, never OAuth credentials. To turn this off, start `mogud --no-plan-usage`: no credentials or caches are read and no requests are made.

## Session model

- **The daemon tracks session ownership even when no writer is running.** `sessions.list` includes cold histories; `sessions.live` is for active sessions; several clients can attach to the same running session and see the same content; extension dialogs go to whoever answers first. The TUI shows questions at the end of the scrolling transcript without covering messages. In a card, press `Tab` to answer later or `Esc` to cancel. Click the card or press Enter in an empty composer to resume. Switching sessions preserves your choices and input; the card disappears on timeout or when another client answers.
- **Each client manages which sessions it has open**: tabs, drafts, scrolling and folding are client state that the daemon does not record.
- **A new session starts as a local draft**: `Ctrl+N`, `+ New session` and `/new` do not create a daemon session. The first send creates it on the selected backend and applies the model and thinking level chosen while drafting. Session files that never got a conversation are removed when their Pi stops.
- **Opening history starts no writer**: Codex may use a separate read-only metadata connection. The first write starts the writer. Other daemons and programs (such as `pi` started by hand) are not detected; do not write the same session from them at the same time.
- **Closing a tab means unsubscribing**: when the last subscriber leaves, the daemon stops the writer once it confirms the session is idle; a running task continues in the background, shows a normal-to-dim sweep across its title in `RECENTS`, and is reclaimed after it finishes and stays idle for `--idle-timeout`. A disconnect is not a close: the session stays until the idle timeout, and clients reopen by session ID (verified Pi file for legacy clients).
- When the daemon exits it closes its native bindings. Operations with an unknown outcome (timeouts, Pi exiting unexpectedly) are reported explicitly and never retried automatically.

## Usage

### Dashboard (empty-session home)

A blank draft, or a loaded session without messages, shows the Dashboard; sending switches straight back to the conversation. It contains an activity heatmap, today's numbers, the Git worktree of the current project, model and token usage over the last 7 days, project activity, weekly activity, plan usage and shortcuts. Cards sit side by side on wide terminals and in one column on narrow ones; scroll for more cards and hover a heatmap cell for its date and turns.

History statistics cover **all projects across the daemon's available Pi and native Codex instances** and use the daemon's local calendar day; the worktree card queries the directory selected by that client. All clients looking at the Dashboard share one background scan and one snapshot, refreshed at most about once a minute. A client unsubscribes when it switches to a conversation or disconnects. If it hides every history widget, a client that supports plugins keeps a passive subscription for [plugin cards](#lua-plugins-trial), which starts no scan; once no subscriber needs history, no new scans start. For Codex, the daemon scans `rollout-*.jsonl` and `.jsonl.zst` files under each `CODEX_HOME/sessions/`, not the archive directory. Archiving or deleting a file does not remove activity already counted. It skips damaged compressed files and those requiring a window larger than 8 MiB or expanding beyond 512 MiB. The same working directory in different backends counts as one project, while sessions stay separated by store. Responses without recorded usage add no tokens. Viewing the Dashboard never starts Pi or Codex, creates sessions or calls a model. Any client holding the token can subscribe to these cross-project statistics, so do not hand the token to untrusted clients.

Choose **Dashboard** in `/setting` to preview a local layout. `Enter` or `Space` toggles a widget; `[` moves it up and `]` moves it down. In “Welcome message…”, `Ctrl+S` keeps the text in the draft; leave it blank to hide the heading. “Restore default layout” resets the draft’s widget order and visibility, not its welcome message. Back on the Dashboard page, choose **Apply and save** or press `Ctrl+S` to save all changes together. `Esc` discards the draft and returns to Settings. None of these preferences change what other clients receive.

### Sidebar

On the left by default (change with `sidebarPosition` in `tui.json` or **Sidebar position** in `/setting`). From top to bottom:

- **Project header**: current project name and session count. Click it (or `/project`) to open the project list below: `↑↓` to select, `Enter` to switch, `→` or click `⋯` for pin/rename/delete, and the last row adds a project (name + path). Projects are stored in `projects.json` in the daemon's state directory; which project is selected is client state. At startup the client selects the project of its workspace: the one whose directory is the launch directory or its deepest parent (compared by whole path components, e.g. `/a/foo` does not contain `/a/foobar`; nothing is resolved on either machine), the most recently used one if several share that directory. The project's own directory is then used, also when you start in a subdirectory. With an address and no `--cwd`, this client's current directory is tried first and the daemon's default directory second; a local path is never registered on the daemon by itself. This selection belongs to this client: it does not mark the project as used or change other clients. If no project contains the directory, the main pane shows a "Set up a project" form for the launch directory (`--cwd`, the local directory, or the daemon's default with an address). `--continue` waits for this choice. While the list is open, a reorder from another client keeps the highlighted row and the `⋯` menu on the same project.
- **RECENTS**: sessions of the current project, indented by branch. Working titles stay at normal brightness except for a dim band moving left to right; a static `?` marks sessions waiting for an answer; hover for details; sessions can be deleted here.
- **+ New session** opens a local draft in the current project.
- **Open sessions** use two rows each. The first shows the status and title. Hover to reveal Close on the right. The second shows the project, prefixed with `host · ` when the listed sessions span several daemons and followed by `· backend` when they span several backends. Elapsed time appears on the right while running, including for sessions on other daemons (those need a daemon that reports `workingStartedAt` in `sessions.live`; older daemons show it only for the current conversation). A custom daemon name takes precedence over its hostname. At startup and when switching daemons, the TUI opens all visible live sessions as background tabs, including idle sessions and those from other projects or clients. The current tab stays selected. Starting with `--continue` or a session file still opens that session. Open tabs on the current conversation’s daemon stay subscribed, preventing idle cleanup. Other daemons update the list without streaming conversations. Reconnecting does not reopen closed tabs. If you use several daemons in one run, their sessions stay together in the list. Selecting one only changes the conversation: the workspace daemon, project header and RECENTS stay put, so new sessions and history still use the workspace, while sending, answering and stopping go to the session's own daemon. Saved addresses you have not used are never connected automatically. Closing a session from another daemon only removes it from the local list and does not stop its task. The full multi-machine list is not restored after restarting the client.
- **Todo**: plan steps of the current session (`update_plan`), shown here only when a plugin sets the plan placement to `sidebar` (see **Plan placement** under [Lua plugins](#lua-plugins-trial)); hover for the full goal and status.
- **Footer**: a fixed bottom row. On the left, a dot and right arrow (`● ›`, or `● name ›` once the daemon is named) show the connection (green when connected, the error color when disconnected) and open the `DAEMON` list, styled like the project list: each daemon takes two rows, its name and then its address and connection state. The `⋯` at the top right of an entry names it; a saved address can also be deleted there, after confirmation, which removes only this client's saved address and name and does not affect the daemon or its sessions. A separate `+ Add daemon` button sits at the bottom of the list. An empty name restores the default. Names are stored only in this client's `tui.json` under `daemonAliases` (at most 40 characters, keyed by `local` for local discovery or by the WebSocket address). `+ Add daemon` opens the pairing form ([Pairing](#pairing)): address or share link, 7-digit PIN (hidden), and optional name. Once the host approves, the address is saved to `daemonBookmarks` in `tui.json` and the credential to `daemon-tokens.json`, and the TUI switches straight to that daemon; the previous daemon keeps running its sessions. A daemon whose credential is missing or refused can be paired again. Choose another daemon in the list to switch to it (the local daemon is always listed): the TUI keeps one foreground workspace and connects to the new one; the old daemon keeps running its sessions, and switching back restores its tabs and drafts. A daemon without a usable credential opens the pairing form instead; a refused credential asks you to pair again. Plan usage, when available, follows the selector and is right-aligned; the selector is shown even without plan usage. Open settings with `/setting`.
- **Plan Usage**: the middle of the footer shows **remaining** plan quota right-aligned, independent of the current session, always as `12% | 42% | 12%` (dim separators; low quotas keep their warning colors). When it does not fit, the leading whole percentages remain and ` | …` marks the rest; numbers are never cut. Hover the middle for about 200 ms to see progress bars and reset countdowns. It appears only for plans with a known remaining percentage; a missing reset time is omitted.

**Native Codex titles**: After Codex accepts the first message in a new, unnamed session, Mogu generates a title if the message contains text. This takes one extra background call to the selected model in a read-only temporary thread and may use quota. Mogu sends up to 960 bytes from the start of the message text, without images, and saves the title to the native thread without adding the exchange to the conversation. If generation fails, the first message remains the title. Manual names in Mogu take precedence. Resuming, forking, or handing off across instances does not trigger naming.

On narrow terminals the sidebar hides automatically, and `Tab` toggles a full-screen sidebar.

Drag the sidebar's divider (the pointer turns into a resize arrow over it) to change its width: at least 24 columns, and the conversation keeps at least 40. The width lasts until this client exits; it is not saved, and a smaller terminal narrows it without forgetting it.

### Model panel

- Open with `Ctrl+L`, a click on the footer model name, `/model`, or `/thinking` without arguments. Models are grouped by provider; `↑/↓` to select, `Enter` applies the model and closes the panel, `Tab` switches between enabled and all models. With more than one backend, the panel has a backend filter at the top (All plus one entry per backend) and `Tab`/`Shift+Tab` cycles it; it opens on the backend of the selected model, and filtering only changes what is listed, never the selection. The Web model panel has the same filters. In the TUI, All groups models by backend; the arrow keys skip group headings. Click the `Thinking` or `Fastmode` row to expand its options, or scroll on the row to cycle. Inside the panel, `←/→` change the thinking level and `Alt+←/→` the Fastmode tier; `Esc` first closes a dropdown, then the panel.
- **Thinking**: When switching models or starting a fresh draft, the client restores the last level you chose for that backend and model. If unavailable, it tries `high`, `medium`, then `xhigh`, leaving the level unset if none is supported. TUI and WebUI remember choices separately for each daemon, in `tui.json` and browser local storage respectively.
- Active sessions can load titles from other projects. Opening history shows the recorded model and reasoning effort. An explicit route takes precedence. Without one, the first send can use a unique match for the original backend, provider, model and any recorded effort. If no such match exists, choose a model in the panel.
- **Native Codex speed** appears in the model panel when the model advertises service tiers. `auto` inherits the current Codex thread’s speed setting and `normal` requests standard speed. Use `/fast` or `/ultrafast` to switch tiers. Repeat the same command for standard speed. Like thinking levels, the choice is remembered per daemon, backend instance, provider and model, separately by the TUI (`tui.json`) and the Web UI (browser local storage). It survives client restarts and applies when you reopen sessions or start new ones, but only to new turns, not steering or follow-ups. `normal` is saved as an explicit choice. Choosing `auto` clears it and follows the thread again. A saved level the model no longer supports is ignored.
- **Codex approvals** may offer **Trust (directory)** alongside one-time and narrow native options. Check the full path first. It persists across restarts, applying to eligible pending and future requests from every client with that exact session working directory. See [mogud.json](#mogudjson).
- **Codex async questions** appear in the conversation with choices and free text. Submitting sends your answer to the same model. Cancelling dismisses the question.
- **Pi Fastmode**: `openai-codex` offers `normal`, `fast` and `ultrafast`. The TUI shows the running Pi’s level even when switching models on the same backend. The running Pi needs the `codex-fast` and `pi-ui` extensions; without them the row is hidden. Drafts and switches from native Codex show the daemon’s desired level unless multiple Pi backends offer `openai-codex` and the target is ambiguous. The footer shows the multiplier of the actual tier, with no suffix for `normal`; the tier actually served for `ultrafast` depends on the extension and model. The setting is shared by every client of one daemon; with no suitable Pi it is only kept in daemon memory (no Pi is started for it) and the next supporting Pi saves it. Concurrent saves may return `busy`.
- After changing Pi settings, reopen the model panel in the TUI or WebUI to refresh the routes. Before Pi starts, Mogu previews the local catalog (`models-store.json` and `models.json`) plus any explicit `defaultProvider` and `defaultModel` pair, filtered by `enabledModels`. Restarting `mogud` leaves Pi's catalog unchanged. A running Pi confirms actual availability. If a new draft has no available default route, choose a backend and model manually.

### Inspect tool results

Expand a tool card (click its header, or press `Ctrl+O` for all cards), then hover just inside its upper-right corner and click `View ↗`. Scroll inside the inspector to read the full result without losing your place in the conversation. Press `Esc` or click `Close ×` to return. The inspector sits beside the conversation; drag its left border to resize it (at least 20 columns, leaving the conversation 40; kept until the client exits, not saved). While a divider is held, the panes are clipped rather than reflowed, and they reflow on release; dragging a divider never selects or copies text. On narrow terminals (below 60 columns) the inspector uses the whole screen and has no border to drag.

Native Codex collaboration calls appear as tool cards in both live and reopened conversations. They show the agent states reported by Codex. The Worker recording controls below apply to the Pi extension.

An expanded Worker batch shows one row per task: its status, title, and available runtime metrics. Click a **task row** (anywhere on it, or `View ↗` at its right end; the batch header has no button) to open that task’s own conversation in the inspector, read-only: titled `Read-only · <task>`, rendered like the main session (Markdown, thinking, tool cards), with a status line such as `Live · read-only · <model>`. While the task runs it updates about every half second and follows the end; scroll up to stop following, scroll back to the end to follow again. With the pointer over the pane (or on a narrow screen), `Ctrl+O` and `Ctrl+T` expand tool cards and show thinking in the recording only, not in the main session; click a block to fold it. `View ↗` on a tool card in the recording opens it on a nested page: `Esc` or `← Back` returns, and `Esc` on the task page closes the inspector, leaving your place and draft in the main session as they were. Leading items of a very long recording are left out with a note; a recording without a complete end shows “Incomplete recording” with the original error at its end.

Reading a recording needs the session’s Pi to be running with the Worker and pi-ui extensions (the daemon reads it through Pi and never starts Pi for it). Otherwise, or when the task saved no recording or it is missing, unreadable or invalid, the page falls back to `Brief details · <task>`, built from the batch card, with the reason. Recordings of Worker tasks inside a recording only have the brief page.

### Fork from a turn

Fork on the same backend, regardless of the model selected for the next turn. For a different backend, see [cross-instance sends](#choosing-backends).

Hover one of your messages in a saved session and click `[Fork from here]` on its header (in the empty space left of a short bubble, otherwise over the right end of its top border). `/fork` lists the session's turns instead, newest first (`Turn N · <message>`, with the reply as detail); choose one with `Enter`. `app.session.fork` opens the same list but is unbound by default. There is no confirmation.

- **Pi** requires a compatible session file on the first Pi instance. The daemon copies the conversation through the reply, stopping before your next message, to `[n]<original name>` in the same directory.
- **Codex** forks through the entire selected native turn, including tools and any further input in that turn. Choose a completed turn. This requires a Codex version supporting `thread/fork` with `lastTurnId`. Mixed histories and sessions whose ownership cannot be verified are unsupported.

The fork opens cold in a new, focused tab with an empty input; it is listed in the history under its source. The source tab, its running task, scroll position and draft stay as they were.

The button is hidden while a popup, form or project picker is open, while the sidebar has focus, while a fork is being created, on drafts and the Dashboard, on terminals lower than 8 rows or too narrow, when the inspector fills the screen, and where a toast, the model panel, a sidebar tooltip or the inspector covers it. A fork is refused, with the reason, when the turn is still running, its reply did not finish, the conversation changed meanwhile (choose again), the message is not in the current conversation, the session has no usable writer, or the daemon is too old for forking. If the connection drops while a fork is being created, the result is unknown and it is not retried; check the history list.

### Key bindings

Defaults are listed below; `/help` shows the bindings actually in effect.

| Scope | Key | Action |
| --- | --- | --- |
| Input | `Enter` | Send. During a run, steer if the active route allows it, otherwise queue the next turn when available |
| | `Alt+Enter` | Queue a follow-up when supported, otherwise request the next turn when available |
| | `Ctrl+J`, `Shift+Enter` | New line |
| | `Ctrl+G` | Edit the current draft on the machine running `mogu`. Mogu uses `$EDITOR`, then `$VISUAL` if unset, then `vi`. For a GUI editor, use its wait option (e.g. `EDITOR='code --wait'`). Save and close to return the text to the input without sending it. If editing fails, the original draft is kept. |
| | `Esc` | Abort the run (closes completion/overlays first) |
| | `Ctrl+V` (`Alt+V` on Windows/WSL) | Paste from the system clipboard: images attach as `[imageN]`, copied files become images or `@path` references, text is inserted |
| | `Ctrl+C` | Clear input; press twice on empty input to quit the client |
| | `Ctrl+C`, `Ctrl+X` (with a mouse selection) | Copy the selection again (before clearing or quitting) |
| | `Alt+↑` | Pull queued messages back into the input |
| | `Alt+R` | Run the displayed action. Check an uncertain receipt or resume a paused queue of unsent inputs. The prompt is also clickable |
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

Mouse: click sidebar items, tool cards, overlay options and the footer model; hover your message to fork from it; hover history and plan steps for details; scroll with the wheel. While the conversation overflows, scrolling it (wheel, `PgUp`/`PgDn`, jumping to the top or the latest, or dragging a selection past its edge) shows a scrollbar in its last column for under a second; it is not a click target and is never copied. Scrollbar and divider dragging are ported from pi-goui (MIT). Typing `/` opens command completion; `@` completes files in the current session's directory, or a new draft's project directory (on the daemon host). File completion is fuzzy: `@gitn` finds `.gitignore`, and file-name matches rank before full-path matches; an older daemon falls back to substring matching.

**Paste images and files.** `Ctrl+V` (`app.clipboard.pasteImage`) reads the system clipboard with `wl-paste` (Wayland) or `xclip` (X11), so images and file-manager copies work in any terminal. An image attaches as an `[imageN]` marker at the caret; only images whose marker is still in the text are sent (renumbered in order), so deleting a marker drops the image, and `Ctrl+C` clears them all. Copied image files attach the same way; other copied files become `@path` references to paths on this machine, which a daemon on another host may not see. Without a helper the terminal's clipboard (OSC 52) is asked for text. Sending waits for a clipboard read in flight; a message with its images must stay under the daemon's 16 MiB frame limit, otherwise the image is not attached or the draft is kept. A failed send returns the images along with the text. Ported from pi-goui (MIT).

**Hover to preview images.** Rest the pointer on an `[imageN]` marker in a sent message for about 100 ms. Moving away or scrolling hides the preview. At startup, the TUI queries the terminal for Kitty graphics support. If confirmed, it uses the native protocol without a helper. If there is no confirmation or native display fails, it tries a local `ueberzugpp` on demand (Linux with X11, `DISPLAY` set and `ueberzugpp` on `PATH`). Only the text marker appears if neither is available, the message lacks image data or the image exceeds the size limits. Previews never read files on the daemon host.

**Select and copy.** Drag with the left button over the conversation, the inspector (including a Worker task's conversation) or your draft in the input box. The text is highlighted while you drag and copied when you release, with a "Copied" notice; `Ctrl+C` (or `Ctrl+X`) copies the selection again instead of clearing the input or quitting. Dragging past the bottom of the conversation or the inspector scrolls it. A click that does not move still folds a block or opens a task, on release, so a drag never folds a card. Selection copies only: the caret and the draft stay as they are, and any other key or click ends it. Copied conversation text is what is on screen: frames, padding at line ends and Mogu's buttons are left out, while text inside nested cards is copied as shown. A draft copies exactly as typed: soft wraps join, line breaks and trailing spaces stay, and the placeholder is never copied. The input box does not scroll while you drag. Copying uses OSC 52, so the terminal must allow it (over SSH and tmux it may need `set -g set-clipboard on`); hold `Shift` to use the terminal's own selection instead. Text selection is ported from pi-goui (MIT).

**Files and links.** Links and file paths in messages, in the conversation and in a Worker task's conversation, show a hand pointer; tool details have none. A click (a press and release without moving; never a drag or a `Shift` click) acts on them, as chosen under **Clicking files and links** in `/setting` (`linkClick` in `tui.json`). **Open** (the default): an `http`/`https` link opens in the browser (`xdg-open` on Linux and the BSDs, `open` on macOS; other systems show an error), and a regular file opens in `$EDITOR`, else `$VISUAL`, else `vi`, which takes over the terminal until you quit it. Relative paths are taken from the session's directory and a `:line[:column]` suffix is ignored. The variable may name a program or a simple command line such as `code --wait`; quotes group words, nothing is expanded, and no shell runs. Other schemes, network paths (`//host/…`) and directories are refused. **Copy**: the link or path is copied with OSC 52. Everything opens on the machine running `mogu`. With a remote daemon, a matching path opens the **local** file, not the remote one. If the file is missing locally, Mogu copies the path and tells you; it never asks the daemon to open anything. Ported from pi-goui (MIT).

### Slash commands

| Command | Description |
| --- | --- |
| `/new` | New session (local draft) |
| `/project`, `/cd` | Choose, add or manage projects in the sidebar |
| `/resume`, `/sessions` | Browse and resume past sessions. Open resume and hidden lists refresh when the session list changes; the TUI’s local hide marker is temporary until refresh. The TUI and Web client initially load up to 64 KiB and 100 recent items. Scrolling within two screens of the top prefetches an older page of up to 256 KiB and 256 items. An oversized item that was deferred loads when you scroll near it (one at a time, once streaming updates pause); the reading position does not move. Only a failed read shows a retry at the placeholder: click “Retry” on the Web, or use the numbered `/load-item` command in the TUI. Older daemons still send the full transcript. |
| `/fast`, `/ultrafast` | Toggle native Codex speed, optionally with `on` or `off` |
| `/model` | Open the model panel (model, thinking level, Fastmode) |
| `/thinking [level]` | Open the model panel; with an argument, set the thinking level directly |
| `/name <name>`, `/rename` | Rename the current session |
| `/fork` | Fork from a turn into a new session (opens in a new tab) |
| `/delete` | Confirm permanent deletion of all native histories and Codex subthreads in this session. After a partial deletion, refresh and review the remaining records before confirming again. If the outcome is unknown, check native history first. |
| `/close` | Close the current tab (running tasks continue on the daemon) |
| `/compact [instructions]` | Compact the context. Pi accepts optional instructions. On Codex, use `/compact` without arguments. Success is reported only after compaction finishes. |
| `/abort` | Abort the current run |
| `/recover-input [ID]` | Retrieve held input without sending. Omit the ID to retrieve the only entry or list the IDs if there are several |
| `/setting` | Open client preferences (not Pi's `/settings`). Under **Theme**, browsing previews each palette on the whole interface at once; `Enter` applies and saves, `Esc` restores the previous theme and returns. Under **Dashboard**, preview the layout and greeting; `Ctrl+S` applies both, `Esc` discards the draft. `Enter` on sidebar position, language, message style or link clicks switches and saves in place. |
| `/reload` | Reload the plugins and hot settings of the chat's mogud, for every client. Takes no arguments; does not start a session, restart Pi or reread `tui.json` |
| `/help`, `/hotkeys` | Key and command reference |
| `/quit` | Quit the client (the daemon and tasks keep running) |

`/<command> [args]` runs a daemon [Lua plugin](#lua-plugins-trial) command under the name it registered, also from a draft; `/<id>.<command>` picks the plugin explicitly. Other `/commands` (extensions, prompt templates, skills) are sent to Pi unchanged. Drafts and sessions that are not running only complete built-in and plugin commands.

### Lua plugins (trial)

mogud can run small, explicitly enabled Lua plugins (Lua 5.1 via gopher-lua). A plugin can react to turn events, add slash commands, show plain-text cards on the Dashboard, show plain text in the sidebar of the TUI and Web client and turn on the session plan (todos). Plugins run only inside mogud; clients receive declarative data over the protocol and never run Lua. Configuration stays in JSON.

Command results are only a notice or an unsent draft; you edit and send it yourself. State kept in Lua variables lives in daemon memory: every client sees the same content and it is lost on reload or restart.

To install a plugin you have read, copy it to `~/.config/mogu/plugins/<id>.lua` (or `<state-dir>/plugins/<id>.lua`, mode `0600`) only if that file does not exist yet, add `"<id>"` to the `plugins` list in `mogud.json` while keeping other plugins and keys, then run `/reload` (or restart mogud).

- **Loading**: only `<state-dir>/plugins/<id>.lua` or `<state-dir>/plugins/<id>/init.lua` (not both). The state directory, `plugins/` and the source must be owned by the daemon user and not writable by group or others; symlinks are rejected; sources are limited to 64 KiB. The file returns a table whose `id` equals the configured ID. Project directories and `add-ons/` are never loaded.
- **Reload**: edit the files or `mogud.json`, then type `/reload` in the TUI or Web (it acts on the mogud of the current chat and affects every client), send `SIGHUP` to the mogud process you confirmed (`kill -HUP <pid>`, with the PID from `daemon.json`), or restart it. The whole `mogud.json` is reread and validated, but only the `plugins` list and enabled plugin sources, `notify.webhook` and `handoff.maxBytes` are applied. Listeners, backends and other startup settings still require a restart; trust settings are already reread for each approval. Pi, its extensions and `tui.json` are not reloaded. A successful reload starts a fresh VM, so state kept in Lua variables resets. Unlisted plugins are unloaded (with `teardown`); a plugin that fails to load keeps its previous version while others still update, and `/reload` lists the failures without Lua messages. If `mogud.json` is invalid, nothing changes. A load failure at startup is logged and does not stop mogud. There is no file watcher.
- **Events**: `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, `approval.required`, also without a webhook. Callbacks get only `event`, `backend` and `logicalId`, never prompts, replies or credentials. Events go to a bounded queue per plugin; a full queue drops new events.
- **Commands**: only the caller receives the notice or unsent draft. The client never submits it to a model or retries automatically. Commands can also update shared cards that every client sees. Names are case-sensitive, 1–32 letters, digits, `_` or `-` (any script, e.g. `待办`); plugin IDs and card names keep the lowercase ASCII rule. On the wire a command is always `<id>.<command>`. Built-in client commands win over plugins, and plugins win over Pi commands of the same name. If two plugins register the same name, `/<name>` is not sent; use `/<id>.<name>`. Within one connection a command that was unloaded is still not sent as a prompt; after reconnecting, unknown slash commands go to Pi as usual. The legacy `/plugin:<id>.<command>` form still works and is always reserved: it never becomes a prompt, even on an old daemon.
- **Cards**: title and plain text (no Markdown or HTML) appear after the built-in widgets for every client viewing the Dashboard; cards are recomputed after each event or command.
- **Sidebar**: `mogu.sidebar.register(name, {title = ..., render = function() return text end})` adds an item to the main sidebar, between the plan and the footer, also during a session and without the Dashboard. It is plain text, not clickable, recomputed like cards, and shown for the daemon whose workspace the sidebar is browsing. Returning `""` hides the item. Per plugin at most 2 items; the title is one line without tabs, at most 64 bytes; the text has at most 4 lines and 512 bytes. Long lines are cut with `…`; the TUI shows at most 6 rows (scroll inside with the wheel) and hides the area first on short terminals so navigation stays usable. Every authenticated client sees the items: do not put secrets in them.
- **Plan placement**: `mogu.plan.place(function() return "floating" end)` (only during `setup`, once per plugin) turns on the plan of the current session for every client of this daemon. It must return `"floating"` (a panel at the top right of the message list) or `"sidebar"` (the main sidebar, between the session list and the footer); any other return value fails the call and keeps the previous state. The function takes no arguments and is evaluated like cards. If several plugins set it, the lowest plugin ID wins. The value follows the daemon of the conversation; the plan itself still comes from each session and is never passed to Lua or broadcast. Without such a plugin, on a daemon without `pluginsV1`, or after unloading, the plan is not shown at all; there is no built-in Todo. Older clients ignore the placement and keep their built-in sidebar Todo.
- **Limits**: each plugin has its own VM and runs one callback at a time with a 100 ms budget; errors and timeouts are contained and do not stop mogud. Lua has only basic functions plus parts of `string` and `math`: no `os`, `io`, `require`, `load`, `debug`, network or shell. At most 16 commands, 8 cards and one handler per event per plugin; 4 KiB of arguments, 1 KiB notices, 8 KiB drafts, 128-byte titles and 2 KiB card text.
- **Security**: plugins are trusted local code, not a sandbox (memory use, for example, is not bounded). Install only code you have read. Every authenticated client sees the cards and sidebar items and can run the commands.

The API is documented in the `AGENTS.md` of the state directory (default text: [cmd/mogud/assets/AGENTS.md](../cmd/mogud/assets/AGENTS.md)). mogud creates that file only when missing and never overwrites your edits; delete it to get the text of the current version at the next start.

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

## Recovery and maintenance

### The message ended, but writes are still blocked

Reopen the session by ID and query the original operation or creation ID on the same daemon. **Do not resend an uncertain input**, even with a new ID. An ACK is not completion. In the browser, **Acknowledge uncertainty → Confirm end of waiting** ends your wait; it does not prove non-delivery, unlock writes or resume the queue. A pending notice can disappear before writing is safe.

If the browser cannot find a receipt, use **Retrieve input without sending** to copy the saved input into the draft. Verify delivery in native history before sending again. Images are available only while the page stays open.

After the writer exits, the daemon can unblock an acknowledged send if it can hold the session idle and reread the native history. Only legacy mixed sessions need segment and prefix verification. Pi checks that the nearest user message on the active branch is recent enough for this send and that the terminal reply is no earlier than that message; an interrupted result can mean there was no timely evidence, not that the input never ran. Codex checks the recorded turn ID; a missing turn does not settle an accepted send. An unreadable history (including a Pi file over 512 MiB or a single JSONL record over 256 MiB during recovery checks), changed identity, unresolved handoff or create fence can still block writing. Mogu keeps no cross-process writer marker: after `mogud` crashes, a restarted daemon cannot detect Pi or Codex processes from the previous run that may still be running. Make sure they have exited before sending again. Files that older versions left in `~/.config/mogu/locks` are ignored; they neither block writing nor need cleanup.

On an already bound session, old receipts are checked in the background; use the current daemon status and submit reply, not a cached receipt, to judge readiness. A fresh subscription replaces the pending list. Resume or cancel paused entries explicitly; if writable with an empty queue, send new input normally. The TUI does not need a local model list to send plain text on a selected route.

For routed sends, a recognized refusal before registration (such as `history_checkpoint_unverified`), cancellation before dispatch, or a failed receipt known to mean no write (such as `source_tail_unverified`) can return the text and any attachments still in memory. Neither client resends them automatically. If the browser cannot resubscribe after a revision gap, use **Retry sync**.

The TUI restores input automatically only when it knows it was not written. An `unknown` receipt, a disconnect after sending but before acceptance, a submit refusal with `reconciliation_required`, or an unrecognized failure keeps the text and attachments separate from the editor, by ID in this tab’s memory. Use `/recover-input [ID]` to retrieve without sending. **Check delivery before sending again.**

### Large Pi sessions or incomplete history

`mogud` supports 256 MiB Pi session files. This is not a hard limit on total file size. Strict reads allow up to 256 MiB per JSONL record. Session lists and activity statistics may skip lines over 64 MiB.

Pi stdout has a 272 MiB limit per line. If a line exceeds it, `mogud` discards the line through the next newline and continues processing subsequent messages. If it identifies an oversized `get_entries` response, it keeps the existing view and continues showing live events, but history may be incomplete. Display refreshes stop requesting full history for this Pi process and retry the next time Pi starts.

Forking and restoring write access still require complete evidence. **Do not resend input if the outcome is uncertain.** If a single record on disk exceeds the limit, keep the original file and start a new session with a short manual summary. Do not truncate the JSONL file.

### Stop, back up and restore

The index stores session identities, names, paths and receipts. Pi and Codex store the conversations. **Back up both at the same point in time.**

1. Stop sending input, wait for active work to finish and record any unresolved operation IDs. Stop the daemon and confirm its writers have exited. Keep other clients and native CLIs from writing during the backup.
2. Copy the **entire state directory** to a private location, preserving permissions. Keep `sessions/index.sqlite` with its matching journal files, configuration and device state. Back up the Pi and Codex histories separately. Protect all copies like credentials.
3. To restore, leave the original directory intact and use a separate private directory (`0700`). Restore the complete offline backup there. If using a standalone pre-upgrade snapshot, copy it to `sessions/index.sqlite` (`0600`) without any other database’s journal files. Never use a temporary `.backup-v*` file or a copy of a running database’s main file alone.
4. With a compatible daemon and the matching native histories, check the session IDs, conversation history and operation receipts in isolation before resuming writes.

- To disable one backend, keep the current binary and index. Set that instance's `enabled` to false, choose an enabled `defaultBackend` (or omit the field), and restart. Its unavailable parts remain attached to their legacy mixed sessions. Don't expose their Pi members as standalone histories. Mogu does not lock sessions against standalone `pi` or `codex`.
- Changing only an instance ID can leave a verified single-member conversation readable under its old ID; choose the send route again. The old selection is not migrated.
- The index uses schema 8. Before upgrading a supported older index, the daemon saves a consistent `sessions/backup-v<version>-*.sqlite` snapshot. To roll back, restore a compatible pre-upgrade backup separately. If the index is missing but a backup, temporary snapshot or journal remains, the daemon refuses to create an empty index.
- A damaged, unrecognized or newer index must not be deleted, downgraded in place, or replaced with an empty one. Preserve the damaged copy and use a **separate** private restore location. If the index is lost, rediscovery cannot recover original session IDs, segment order, coverage, aliases, receipts or no-resend fences.
- An old Pi-only binary rejects the new configuration and cannot enforce mixed ownership. Only after restoring a known old config, in a separate state directory, may it access an independently verified **pure-Pi copy**. Never run it with the mixed agent directory, even just to browse. To return to the new version: stop the old copy, restore a compatible binary first, then matched state/config and native stores at their trusted paths. Check session IDs, gaps, ordered histories and operation receipts **read-only before enabling writes**. See the [offline rehearsal script](../tests/multi-backend/rollback.sh).

## Protocol overview

On each connection, check `daemon.info.features` and negotiate `logicalSessionsV1` and `modelRoutesV1` when offered. The `nativeHandoff` advertisement lets a tab stage its own route. See [routed submissions](protocol.md#routed-submissions) for the distinction between the next selection, current writer, queued input and receipt.

During a cross-instance send, Mogu masks common credential values in the copied history. “Check the password field” stays intact and `password=example` becomes `password=[redacted]`. If the value cannot be safely separated, Mogu may mask the whole historical message. Masking is silent and does not block sending. The source history and current request stay unchanged. These rules cannot detect every secret. Only send to trusted backends.

The [protocol guide](protocol.md) explains version 1. Check the [core definitions](../internal/proto/proto.go), [routes and receipts](../internal/proto/routes.go) and [display types](../internal/view/) for exact fields.

- One WebSocket per client: `GET /ws`, one JSON message per frame, carried in encrypted binary records on TCP and as text frames on the private socket; authentication as above (pairing: [internal/proto/pairing.go](../internal/proto/pairing.go)).
- Frames: request `{"id":N,"method":"...","params":{...}}`; response `{"id":N,"result":...}` or `{"id":N,"error":{"code":"...","message":"..."}}`; event `{"event":"...","data":...}`. Every request gets exactly one response; receivers ignore unknown fields and events.
- `session.subscribe` returns a `Snapshot` (full by default, recent items only when a byte budget is requested and supported), followed by `session.patch` events with consecutive `Revision`s. Frames to one connection are totally ordered and the snapshot response precedes later patches. Clients apply patches with `proto.Snapshot.Apply`; on `ErrResync` (revision gap or mismatched item) they subscribe again. Connections that cannot keep up are dropped; reconnect and resubscribe.
- [Errors](protocol.md#errors) include `bad_request`, `conflict`, `unknown_method`, `not_found`, `busy`, `read_only`, `backend`, `unknown`, `internal`, `shutting_down` and `unavailable`. Reopen a reclaimed handle by negotiated `logicalId`. Use `file` only for a compatible Pi session. **Never automatically resend after `unknown`.**

| Category | Methods |
| --- | --- |
| daemon | `daemon.info`, `daemon.shutdown` |
| Session lists (including `logicalIds` title lookup) | `sessions.live` (running sessions), `sessions.list`, `sessions.dirs`, `sessions.rename`, `sessions.delete` |
| Projects | `projects.list`, `projects.add`, `projects.use`, `projects.rename`, `projects.pin`, `projects.delete` |
| No Pi needed | `models.preview`, `fs.dirs`, `fs.files` (`fuzzy:true` for subsequence matching), `fs.git` (`withLines:true` also returns worktree line counts) |
| Native Codex speed | `routes[].speeds`, `session.submit.speed` |
| [Codex approvals](protocol.md#5-answer-dialogs) | `session.dialog` accepts `trustDirectory:true` only when the dialog advertises a `trustDirectory` path |
| Pi Fastmode | `fast.get`, `fast.set` (the daemon's desired tier; a session's actual tier is `SessionMeta.fast`) |
| Dashboard | `dashboard.subscribe` (returns the full current snapshot at once; `passive:true` receives the same snapshots, including plugin cards, without starting history scans), `dashboard.unsubscribe`; per connection, independent of sessions, idempotent |
| Lua plugins (`pluginsV1`) | `daemon.info.pluginCommands`, `plugins.run` (result for the caller only), `Dashboard.pluginCards`, `daemon.info.pluginSidebar`, `daemon.info.planPlacement` |
| Reload | `daemon.reload` (no parameters; the daemon rereads its own `mogud.json` and plugins and returns the active plugins and per-plugin errors) |
| Plan usage | `usage.plans` (the daemon host's quotas, no session needed) |
| Native history (opt-in) | `client.enableFeatures`, `sessions.list`, `sessions.dirs`, `session.open`, `sessions.rename`, `sessions.delete`, `sessions.hide`, `sessions.restore`. See [reopening by ID](protocol.md#feature-negotiation) and [cross-instance sends](protocol.md#handoff-disclosure). |
| Routed input and recovery (opt-in) | `session.selectRoute`, `session.submit`, `session.cancelPending`, `session.resumePending`, `operations.get`, `operations.acknowledge` and [queued input previews](protocol.md#routed-submissions) |
| Paged history and deferred content | `session.history`, `session.itemChunk`. Request a byte budget on `session.subscribe` and optionally set `lazyToolDetails` to load full tool results on expansion. See [paging](protocol.md#3-subscribe-and-follow) |
| Session handles | `session.new`, `session.open`, `session.close`, `session.subscribe`, `session.unsubscribe` |
| Session actions | `session.prompt`, `session.abort`, `session.dequeue`, `session.compact`, `session.models`, `session.setModel`, `session.thinkingLevels`, `session.setThinking`, `session.commands`, `session.dialog`, `session.workerTranscript`, [`session.fork` (Pi and Codex)](#fork-from-a-turn) |

On a routes-enabled connection, the TUI guards `session.abort` with the displayed writer generation when available and the running operation ID when unambiguous. A forced `session.close` can guard the generation too. If a guard no longer matches, nothing stops: the TUI warns without retrying or changing your queue or draft.

| Event | Sent to | Description |
| --- | --- | --- |
| `sessions.live` | all connections | Running sessions (full replacement), with the optional `workingStartedAt` of an active run |
| `sessions.changed` | all connections | History on disk changed; call `sessions.list` again |
| `projects.changed` | all connections | Project list (full replacement) |
| `fast.changed` | all connections | Desired Pi Fastmode tier and options |
| `dashboard.changed` | Dashboard subscribers | Full snapshot replacement, not a delta. The subscribe response precedes later events. `revision` is only comparable within one daemon lifetime; resubscribe after reconnecting |
| `usage.changed` | all connections | Plan quotas (full replacement) |
| `plugins.commandsChanged` | all connections | Plugin command names after a reload (full replacement) |
| `plugins.sidebarChanged` | all connections, no subscription | Plugin sidebar items (full replacement; `[]` clears) |
| `plugins.planChanged` | all connections, no subscription | Plan placement set by a plugin (turns the plan on; `""` hides it) |
| `session.operationChanged` | negotiated session subscribers | Updated operation status |
| `session.patch` | subscribers | Session delta |
| `session.notify` | subscribers | Extension notification; known facts add optional `code`/`params` |
| `session.editor` | subscribers | Extension sets the input text |
| `session.closed` | subscribers | The handle is gone (session deleted, or a session without conversation stopped) |

## Development and testing

See [Contributing](../CONTRIBUTING.md#test-in-isolation) for the full Go and Web checks, fake Pi and Codex processes, and a runnable PTY example. In a dedicated Bash shell, source [tests/e2e-env.sh](../tests/e2e-env.sh) before testing. Verify that `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR` and `CODEX_HOME` all point inside the sandbox. Never use personal sessions or credentials.

## Known limitations

- The production drivers are Pi and Codex App Server. Linux tests exercise simulated native processes; real Codex CLI verification covers offline initialization, not model inference.
- Not implemented yet: embedded terminal, click-to-enlarge images in the TUI, plugin tool cards, status-line slots, clickable plugin sidebar items. Lua plugins are a trial; their API may change.
- The daemon has no built-in TLS. WebSockets are encrypted, but serving the WebUI over plain `http://` relies on a [trusted network](#private-network-plain-ws); otherwise use an SSH tunnel or HTTPS/WSS proxy. The transport encryption has not been independently audited.
- Plan usage depends on non-public endpoints and may break.

## License and provenance

MIT licensed; see [LICENSE](../LICENSE) (the original copyright notice is kept). Parts of the code are adapted from the MIT-licensed pi-goui project; its copyright notice is kept in `LICENSE`, and the affected source files say so in their comments.
