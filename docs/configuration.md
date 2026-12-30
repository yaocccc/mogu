# Configuration, security, and operations

[简体中文](configuration.zh-CN.md) · [Documentation](../README.md#documentation) · [User guide](guide.md) · [Plugins](plugins.md) · [Protocol](protocol.md)

This reference covers backend setup, daemon and client options, `mogud.json`, pairing and remote access, state files and security boundaries, plan quota, `systemd`, backup and recovery, troubleshooting, and compatibility.

## Choosing backends

- **Auto-discovery.** When `mogud.json` omits `backends`, `--auto-backends=true` (default) enables Pi and checks the daemon’s `PATH` for `codex` and `agy` at startup. Each is enabled independently if its executable resolves to an absolute path and its storage directory exists and passes ownership checks: `CODEX_HOME` (default `~/.codex`) for Codex, `~/.gemini/antigravity-cli` for Antigravity CLI. `mogud` scans their history for paired clients. Discovery never creates directories, edits configuration, or signs you in. Restart `mogud` after setting up a CLI. Pass `--auto-backends=false` to disable it.
- **Explicit instances.** Set up each native CLI on the daemon host (`PI_CODING_AGENT_DIR` for Pi; an existing private `CODEX_HOME` or `~/.codex` for Codex; `agy login` or `GEMINI_API_KEY` and `~/.gemini/antigravity-cli` for Antigravity CLI). Antigravity CLI (`driver: "agy"`) supports CLI storage only (pointing `root` at the Antigravity Desktop directory `~/.gemini/antigravity` is rejected). Mogu never copies credentials, signs you in, or alters native sandboxes. An explicit `backends` list disables auto-discovery, and `[]` disables all instances. Preview configurations with [`mogud init --dry-run`](#mogud-init), back up `<state-dir>/mogud.json` before merging, and restart `mogud`. Optional per-instance `root` (absolute directory) and `bin` (command name or trusted absolute path) override defaults; never take them from a project or browser, place credentials in JSON, or point different instances at the same native store.
- **New drafts.** Discovery enables instances without assigning a draft instance or model. The TUI and Web each remember the last model you explicitly picked per daemon. For a new draft without a selection, the client uses that exact model on the same instance if available, otherwise the first available model in catalog order. Handoff drafts apply this rule only within the target instance. Existing staged choices and session bindings stay intact.
- **Explicit cross-instance handoff and privacy.** A logical session permanently belongs to one backend instance. Selecting a model and thinking level in `/model` applies only to the current tab within the owning instance (a new draft still lets you choose any ready instance before first send, and an unavailable target never falls back silently). To continue on another backend instance, run `/handoff` (or **Handoff to backend…** in Web): `mogud` reads a consistent history snapshot and fills the New session draft (prompting to cancel or overwrite if unsent input exists) with a bounded Markdown excerpt (`handoff.maxBytes`, default 32 KiB, prioritizing the original task, constraints, and recent exchanges) without starting a destination writer or modifying the source session (`Pi A → Codex B → Pi C` leaves three independent sessions once submitted; reopen A to continue it). [Handoff disclosure](protocol.md#handoff-disclosure) masks common credentials in copied history (replacing a value or falling back to `[redacted]` for an entire historical message when separation is unsafe) without altering source history; it cannot catch every secret, so review the draft and confirm the target may receive code and sensitive data before submitting. Past images, reasoning, tool calls, and results are omitted, later handoffs expand earlier handoff text without reading original sessions, and deleting either side leaves the other intact.
- **Archive vs permanent delete.** Archiving keeps native history (and preserves unsent browser drafts by session ID); permanent deletion removes native history irreversibly (and clears drafts and in-memory attachments). A Pi session whose history file is already missing can still be deleted without recreating the file. For Codex, one confirmation deletes every native member including Codex-spawned descendant threads (if deletion is unsupported or forks/attached threads still reference history, confirm archiving separately). Deletion never stops a busy writer—stop it first, then retry. In Web **Archived**, **Clear** permanently deletes eligible archived sessions across all projects, including those outside the search filter.
- **Codex context cache.** On clean shutdown, `mogud` caches context usage for up to 512 recent Codex threads in `<state-dir>/context-v1.json` (identity/history hashes and numeric usage only) and restores a reading only when both thread identity and history version match.

### Antigravity CLI tool switches

In **Settings → Backend tools**, select an instance to save exclusions even before installing a hook. The list suggests `read_file`, `write_file`, `edit_file`, `run_command`, `manage_task`, `search_web`, and native `ask_question` (not Mogu’s MCP tool). It is not a live inventory. For other tools, enter the exact, case-sensitive `toolCall.name` seen by `PreToolUse`, without wildcards.

**Pending** means Mogu saved the preference but cannot yet apply it. A tool switch never writes native configuration. No plugin is needed.

1. Check that the `mogud` service’s `PATH` resolves a trusted `python3` to an absolute path. Review the [native hook template](../internal/daemon/backend/agy/hooks.json).
2. Choose **Install hook** in TUI or Web. Check the daemon host and full file path before confirming (default: Cancel). The default is `~/.gemini/config/hooks.json` on that host. A custom `root` uses `config/hooks.json` in its parent directory. **All instances using this file share the hook**, but each instance keeps its own exclusions.
3. Mogu adds only the top-level `mogu-tools` entry. **Uninstall hook** requires separate confirmation and removes only a matching entry; the saved list returns to pending. Neither action needs a `mogud` restart. Settings refresh immediately. A newly started or resumed writer receives its instance’s snapshot via `MOGU_AGY_DISABLED_TOOLS`; Mogu does not change running writers. Without that variable, the hook permits calls.

Before replacing an existing file, Mogu saves an exact copy alongside it as `hooks.json.mogu-*.bak`. The backup and updated file use mode `0600`. Mogu preserves other entries and refuses conflicting entries, untrusted paths, symlinks, non-regular files, malformed or duplicate-key JSON, and files exceeding 1 MiB. Avoid editing the file concurrently. To manage it manually, back it up, merge or remove just the template entry, then refresh settings.

Tools remain visible to the model. `PreToolUse` denies execution by exact name at call time. Mogu cannot verify that a name exists or that a tool triggers the hook. Missing, failed, or timed-out hooks can let a call through. This does not replace permissions or a sandbox.

## mogud init

Run this optional command on the daemon host to create `mogud.json` for the whole daemon (all projects and clients share enabled instances; model choices stay per tab). Accepts `--state-dir DIR` after the subcommand, overriding `MOGU_STATE_DIR` and `~/.config/mogu`.

```sh
bin/mogud init --backend codex,pi --dry-run
```

- **Preview or non-interactive create.** `--dry-run` prints JSON without prompting or writing (defaults to Pi when `--backend` is omitted). Omit `--dry-run` and pass `--backend` (`pi`, `codex`, `agy`, or comma-separated combinations such as `pi,codex,agy`) to write non-interactively.
- **Interactive mode.** With no arguments, choose backends and confirm with `y`. Declining exits `0` without writing; EOF before confirmation, invalid options, or write failures exit `1`.
- **Never overwrites.** Creates a new state directory as `0700` (must be user-owned and not a symlink) and `mogud.json` as `0600`, published via hard link—it fails if hard links are unsupported or the destination exists (including a dangling symlink). Edit existing files directly under [`mogud.json`](#mogudjson). `mogud init` never installs software, signs you in, or starts `mogud`.

## mogud doctor

```sh
bin/mogud doctor --json
```

Omit `--json` for plain text. Run offline and read-only as the daemon user with the same environment and state directory (`--state-dir DIR` goes after `doctor`). Checks use the current shell and [`mogud.json`](#mogudjson), not a running daemon's flags or environment.

- **Scope.** Verifies state directory ownership/mode, `mogud.json` and listener syntax, enabled backends, executables, and native storage paths (a missing state directory, Pi directory, or explicitly configured Antigravity CLI directory is allowed on first use; pointing Antigravity CLI at the Desktop store fails; a missing Codex directory prevents auto-discovery and fails an explicitly enabled Codex instance). For enabled Lua plugins, checks source, permissions, private configuration, and saved state—**compiling Lua syntax only**, without evaluating top-level code, metadata, or hooks.
- **Exit codes and limits.** Exits `0` on pass and `1` on any failure (including no enabled backend, unavailable instance, or plugin problem; JSON still includes `ok`, `backends`, and `problem`). Never writes files, opens the index, runs a backend, contacts a running daemon, or verifies login, model access, or inference. Verify live connectivity with `mogu --check`.

## mogud options

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `listen` in `mogud.json`, else `127.0.0.1:8765` and, if available, `[::1]:8765` | Replaces the entire listen list, with no automatic loopback. Comma-separated TCP addresses (up to 8 explicit entries, deduplicated), e.g. `127.0.0.1:8765,192.168.31.141:8765`. Each host must be loopback (`127.0.0.1`, `::1`, `localhost`) or a literal private IPv4 (`10/8`, `172.16/12`, `192.168/16`); wildcards (`0.0.0.0`, `::`), public IPs, and hostnames are refused, and any explicitly configured bind failure aborts startup. Port `0` picks an ephemeral port. |
| `--token` | empty | Private token for local clients on `daemon.sock` only (never accepted over TCP). Wins over `MOGU_TOKEN` (prefer the env var to avoid exposing tokens in process lists); if neither is set, reads or generates `<state-dir>/token`. |
| `--backend-bin ID=VALUE` | Instance `bin`; Pi falls back to `$PI_BIN`, then `pi` on `PATH`; Codex falls back to `codex` on `PATH`; Antigravity CLI falls back to `agy` on `PATH` | Override an enabled instance's executable (repeatable). |
| `--backend-root ID=VALUE` | Instance `root`; Pi falls back to `$PI_CODING_AGENT_DIR`, then Pi's default dir; Codex falls back to `$CODEX_HOME`, then `~/.codex`; Antigravity CLI defaults to `~/.gemini/antigravity-cli` | Override an enabled instance's absolute storage root (repeatable). |
| `--backend-arg ID=VALUE` | none | Append one allowlisted startup argument per flag (repeatable; Pi and Antigravity CLI). |
| `--auto-backends` | `true` | Auto-discover local Codex and Antigravity CLI and scan their history when `mogud.json` omits `backends`. |
| `--cwd` | daemon working directory | Default project directory (`defaultCwd` in `daemon.info`). |
| `--idle-timeout` | `2h` | Override `idleTimeout` in `mogud.json`; `0` disables both timeout and count-based writer release. |
| `--no-plan-usage` | `false` | Block all plan quota polling (including direct `usage.plans` subscribers), skip quota credentials and caches, and make daemon quota settings read-only. Account metadata is unaffected. |
| `--state-dir` | `$MOGU_STATE_DIR`, else `~/.config/mogu` | Private state directory. |
| `--version` | | Print project version and available build revision. |
| `--pair` | | Pair a device with the **running** daemon (optional `--url`); see [Pairing and remote access](#pairing-and-remote-access). |

For non-interactive host pairing controls, run `mogud pair` with `open`, `status`, `approve CODE`, `cancel`, `list`, or `revoke ID` (place `--state-dir DIR` after the subcommand and before positional arguments, e.g. `mogud pair revoke --state-dir DIR ID`). Both `--pair` and `mogud pair` communicate exclusively over `daemon.sock`.

Repeatable `--backend-*` flags require an enabled instance `id` (not a driver name) and never enable or discover instances. Pi allows only startup configuration flags (`--provider`, `--model`, `--thinking`, `--extension`/`-e`, `--skill`, `--no-extensions`, `--offline`; full list in [`internal/daemon/backend/pi/args.go`](../internal/daemon/backend/pi/args.go)) and Antigravity CLI allows only `--disable-telemetry` and `--sandbox` ([`internal/daemon/backend/agy/args.go`](../internal/daemon/backend/agy/args.go)); both reject mode/session/permission-bypass options and positional arguments:

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

`make build` and `make mogud` embed the Web UI at `/` on **each** TCP listener, alongside `/ws`, `/pair`, and `/healthz`. Open a printed Web URL. The pure-Go `go install` build has no Web assets; you can still serve `web/dist` separately ([Web guide](../web/README.md)).

### mogud.json

`mogud` reads the optional `<state-dir>/mogud.json` at startup (CLI flags take precedence). It must be a regular file owned by the daemon user (recommended `0600`), not a symlink, not writable by group or others, and ≤64 KiB. Malformed JSON, duplicate keys, and `null` values prevent startup; unknown keys (such as the obsolete `defaultBackend`) are ignored.

```json
{
  "listen": ["192.168.31.141:8765", "10.147.83.2:8765"],
  "trustAll": false,
  "idleTimeout": "2h",
  "maxIdleInstances": 20,
  "minIdleDuration": "1h",
  "trustedDirectories": [],
  "backendTrust": {
    "codex": {
      "trustAll": false,
      "trustedDirectories": []
    },
    "agy": {
      "trustAll": false,
      "trustedDirectories": []
    }
  }
}
```

- `listen`: an array or comma-separated string. If you list only private addresses, `mogud` also binds `127.0.0.1:8765` and, if available, `[::1]:8765`. Listing any loopback address replaces both defaults. An explicit `--listen` replaces the entire list.
- `localWebAutoConnect` (default `true`) allows pairing-free embedded Web on **loopback**. This includes other local accounts and port forwards. Set it to `false` and restart to require pairing on loopback.
- `trust@` before a private address allows pairing-free embedded Web on **that listener**. Other private listeners require pairing. Do not list the same address with and without the prefix. See [Private network](#private-network) before enabling this.
- `backends`: native instance entries with unique `id`, `driver` (`pi`, `codex`, or `agy`), `"enabled": true` to activate (omitting disables), and optional `name`, `short`, `root`, and `bin`. `short` overrides that instance's compact terminal glyph (`π` for Pi, `⌘` for Codex, `△` for Antigravity by default; omitted or empty inherits the driver default, and auto-discovered backends receive driver defaults). Valid `short` values are single-line printable UTF-8, 1–3 terminal display columns wide and ≤16 UTF-8 bytes, with no whitespace, control characters, ANSI sequences, variation selectors, or invisible formatting characters (validated on enabled and disabled entries alike, and preserved across `mogud.json` rewrites). There is no user-configurable `logo` field; configuring `short` never changes Web SVG logos, backend identity, native storage, model routing, permissions, or quota `item` keys. Antigravity CLI supports text and image multi-turn chat, streaming, tool call display, model/thinking selection, native ACP `elicitation/create` form questionnaires, one-time permission prompts (with tiered auto-approval under global `trustAll`/`trustedDirectories`, backend-level `backendTrust.agy`, and in-memory per-session trust, always sending strictly native `allow_once` replies), abort, direct submission during a run, cold SQLite history reopen, read-only handoff, and built-in [plan quota](#plan-usage-and-accounts) (default storage root only); `fork`, `compact`, permanent delete, and Mogu MCP `ask_question` are intentionally disabled.
- `idleTimeout` (default `"2h"`, `"0"` disables all automatic release), `maxIdleInstances` (default `20`, `0` disables only the count cap), `minIdleDuration` (default `"1h"`, protects recently idle writers from count-based release without delaying `idleTimeout`): non-negative Go duration strings and non-negative integer. Writers are released only after rechecking native idle state (Codex also checks tracked commands and loaded threads; Antigravity CLI also checks native SQLite `not_fully_idle` state; detached jobs invisible to native protocols may still be interrupted).
- `handoff.maxBytes`: copied-history byte cap for explicit `session.handoff` drafts (default 32 KiB; integer `1`–`16777216`; frame limits may reduce it further).
- `planUsage`: boolean enabling daemon-wide [plan quota](#plan-usage-and-accounts) tracking (default `false`).
- `plugins`: up to 16 unique case-sensitive Lua plugin IDs matching `[a-z][a-zA-Z0-9_-]{0,31}` (invalid lists abort startup; see [Lua plugins](plugins.md)). Telegram notifications are configured via the `tgNotify` plugin in `plugins/config.json` ([Notifications](notifications.md)); `mogud.json` has no `notify` key.
- `pluginHttpProxy`: optional proxy URL (`http`, `https`, `socks5`, or `socks5h` with host and port; no credentials, path, or query; invalid values abort startup). Unset by default—plugin `mogu.http.post` connects directly and ignores environment proxy variables. **Setting it changes the address check:** `mogud` dials only the proxy (which may be loopback or private), and the proxy resolves hostnames and connects to destinations, so `mogud` no longer verifies that resolved/dialed IPs are public. Unchanged: URLs must be `https://`, literal `localhost` or non-public IPs are refused, destination TLS certificates are verified, hostnames must be ASCII (`xn--` for IDN), and timeouts, queues, and no-retry/no-redirect limits still apply. Tunneling proxies see host and port; TLS-inspecting proxies trusted by the host can read paths and bodies. Name only a trusted proxy and restrict destinations there if needed. Affects plugin HTTP only (plan usage still connects directly); requires restart and prints a startup notice while set.
- `trustAll` (default `false`): **global highest-precedence switch**. When `true`, **automatically approves supported requests in every directory across all approval-trust-capable backends** (Codex and Antigravity CLI) and all clients, overriding backend-level `backendTrust.<kind>.trustAll: false` and empty directory lists. Never answers ordinary questions, Codex MCP `ask_question` prompts, ambiguous multi-`allow_once` prompts, or Pi prompts.
- `trustedDirectories` (default `[]`): **global** exact, clean absolute paths on the daemon host (no descendants or symlink aliases), configured in `mogud.json`. Evaluated after global `trustAll` and covers all approval-trust-capable backends (Codex and Antigravity CLI) whose session working directory matches the path exactly.
- `backendTrust`: optional per-backend-type trust map (for example `backendTrust.codex`, `backendTrust.agy`), each with its own `trustAll` (default `false`) and `trustedDirectories` (default `[]`). Evaluated when the global level does not match; each entry applies **only** to that backend type (other backend types never inherit it). Within a backend scope, `trustAll: true` overrides an empty `trustedDirectories` list. All approval-trust settings cover supported commands, network access, file changes, and permissions (always sending strictly one-time native approvals, never persisting native `allow_always` rules), where directory matching selects sessions, **not** what operations can touch. None answers ordinary questions or ambiguous prompts. **Upgrade note:** existing top-level `trustAll` / `trustedDirectories` now cover both Codex and Antigravity CLI; move them under `backendTrust.codex` if you want auto-approval for Codex only.

**Reload vs restart and locking.** `/reload` (or `SIGHUP`) applies `planUsage`, `plugins` (plus `plugins/config.json`), and `handoff.maxBytes` live ([Reload](plugins.md#reload)). `trustedDirectories`, `trustAll`, and `backendTrust` are reread on each new supported approval (taking effect immediately on live writers without restarting `mogud`; to restore manual approval for a directory, ensure both global top-level `trustAll`/`trustedDirectories` and the backend's `backendTrust.<kind>` do not match; revoking config rules does not undo submitted answers, native grants, or already-granted in-memory session trust). Manual edits to all other keys (`delegates`, `listen`, `backends`, idle settings, `pluginHttpProxy`) require restarting `mogud`. Coordinate manual edits with daemon updates via `flock mogud.json.lock vi mogud.json` from the state directory.

#### Multi-instance short identifiers and SVG attribution

Different instances of the same driver can configure distinct `short` values while sharing the same Web brand logo. Each enabled native instance requires its own distinct native storage directory (`root`): omitting `root` resolves multiple Codex instances to the same `CODEX_HOME` (default `~/.codex`), and `mogud` rejects duplicate native stores at startup:

```json
{
  "backends": [
    {"id": "pi", "driver": "pi", "enabled": true},
    {"id": "codex-work", "driver": "codex", "short": "C1", "root": "/home/alice/.codex-work", "enabled": true},
    {"id": "codex-home", "driver": "codex", "short": "C2", "root": "/home/alice/.codex-home", "enabled": true},
    {"id": "agy", "driver": "agy", "enabled": true}
  ]
}
```

- **Logo vs Short:** Web clients render locally bundled monochrome SVG logos (no remote icon requests, no emoji or text-inside-SVG substitutes), while TUI renders plain Unicode symbols (`π`, `⌘`, `△`, `✦`, `✳`, requiring no Nerd Fonts or emoji selectors) or the configured `short`. Neither is derived from the other.
- **Quota precedence:** Plan quotas use their actual quota source by default (`⌘`/OpenAI, `✳`/Claude, `✦`/Gemini, `△`/Antigravity shared third-party or unknown pools). An explicit `backends[].short` overrides that instance's terminal quota `short` while keeping each quota source's Web `logo`; driver default `short` values (such as Pi's `π`) never override source-specific quota symbols.
- **SVG asset provenance and license notices:** Web brand SVGs are bundled statically in `web/src/ui/brandMarks.ts`: the Pi monogram from `pi.dev/favicon.svg` (`earendil-works/pi`, MIT License) and the OpenAI, Antigravity, Gemini, and Claude monochrome symbols from `@lobehub/icons-static-svg` (`lobehub/lobe-icons`, MIT License; brand marks remain trademarks of their respective owners). The full third-party MIT copyright and permission notices are shipped in [`web/public/THIRD_PARTY_NOTICES.txt`](../web/public/THIRD_PARTY_NOTICES.txt) (copied into `web/dist/THIRD_PARTY_NOTICES.txt` on build).

### Subagent profiles

Use [Settings → Subagents](guide.md#subagents) (`/setting delegates`) in Web or TUI. There are no profiles by default. On save, the daemon validates the model and thinking level for the current directory and updates only `delegates` in `mogud.json`. All clients share the settings. No `mogud` restart is needed; running session processes keep their previous profiles.

To configure profiles by hand, merge this top-level field into `mogud.json`. Use enabled instance IDs as in the example above and substitute available models and thinking levels. Manual edits to `delegates` require restarting `mogud`; until then, the settings page refuses to overwrite those changes.

```json
{
  "delegates": {
    "review": {"backend": "pi", "model": "anthropic/claude-sonnet-4-5", "description": "Review changes for regressions"},
    "implement": {"backend": "codex-work", "model": "gpt-5.4", "thinking": "high", "description": "Implement and test a focused change"}
  }
}
```

Profile names use 1–128 ASCII letters, digits or `._-`, beginning with a letter or digit. Names cannot differ only by case. Each `delegates` entry requires `backend` (instance ID), `model` (a unique model ID within that instance or `provider/model`) and `description`; `thinking` is optional. Parents see sorted names and descriptions in the `profile` parameter of `create_subagent`, without a separate discovery tool. Model routes are checked again in the target directory at dispatch. Without profiles, creation is unavailable, but parents can still list existing children, send messages and interrupt current dispatches.

## mogu options

| Flag | Description |
| --- | --- |
| `--url` | Daemon WebSocket URL: `wss://` (trusted TLS proxy), or `ws://` to loopback (SSH tunnel) or a literal private IPv4 ([Private network](#private-network)). Overrides `MOGU_URL`. Without either, the TUI restores its last successful connection (local discovery on first use). |
| `--token` | Paired device credential (`mogu_dev_…`) for an explicit URL; overrides `MOGU_TOKEN` (prefer the env var). Without either, uses the credential saved for that exact URL. The local private token is never sent to an explicit URL. |
| `--cwd` | Project directory on the daemon host; when set, alone selects the startup project. Default: current directory with local discovery; for remote/explicit URLs, the daemon's default directory unless a registered project contains this client's current directory (see [Sidebar](guide.md#sidebar)). |
| `--session` | Open a Pi session by file path on the daemon host; reopen by `logicalId`. Use `/resume` for other native sessions. |
| `--continue`, `-c` | Open the most recent session whose `cwd` exactly matches the current project path (cannot be combined with `--session`). |
| `--check` | Check the connection and exit without starting the UI. |
| `--version` | Print project version, optional build revision, and protocol version. |

Check client and `mogud` versions in `/setting connection`. Git builds may include a short revision and `-dirty`; compatibility depends on protocol version.

## Pairing and remote access

A TUI using local discovery connects over `daemon.sock` without pairing. Embedded Web can skip pairing on loopback and on explicitly trusted listeners. For other connections, including standalone Web and TUIs with an explicit URL:

1. Choose a reachable address: a trusted HTTPS/WSS reverse proxy or [SSH tunnel](#ssh-tunnel) on untrusted networks, or private IPv4 `ws://` on a trusted [private network](#private-network).
2. With `mogud` running on the daemon host, open a pairing window:

   ```sh
   bin/mogud --pair --url https://mogu.example.com/
   ```

   The one-time invite (`PIN:`) is 43 case-sensitive characters and expires in 2 minutes. All devices share 5 attempts, counted before the handshake response even on disconnect. By default, `mogud --pair` picks the first private listener, otherwise loopback (this machine only). The embedded build shares a link like `http://192.168.31.141:8765/#pin=…` and a matching, locally generated QR code. Without embedded Web the default is a native `ws(s)://…/ws#pin=…` link.

   `--url` overrides only this link and QR code, not the listeners or configuration. An HTTP(S) root URL shares the page and derives the same-origin `/ws`; a WS(S) URL shares a native link and keeps any proxy path. Plain HTTP/WS requires loopback or a literal private IPv4 address. Omit credentials, query and fragment. Standalone Web still accepts explicit `#daemon=…&pin=…` links. Browsers do not send the fragment to the server.
3. Open the embedded link or scan its QR code to request pairing. Alternatively, paste the link in **+ Add daemon** in Web or TUI, or enter the address and paste the PIN. Verify the target before submitting.
4. Compare the 6-digit check codes. On the host press `y` only if they match, `n` to reject, or `Esc`/`Ctrl+C` to cancel the window without stopping the daemon. With redirected input or output, `Link:` stays the native WebSocket link for scripts and `WebUI:` shows the QR target if it differs. Enter the matching code and a newline to approve. The PIN alone never grants access. The check detects another device racing with the PIN, not a MITM who also knows it.

**Credentials and revocation.** Pair only trusted devices (`--token` and `MOGU_TOKEN` apply only to the current run and are never saved). The TUI saves credentials per exact URL in `daemon-tokens.json` (`0600`); if restoring a remote daemon fails, the TUI warns and tries local discovery without overwriting the remembered target—except with `--session` or `--continue`, where it exits with an error to avoid opening on the wrong host. Web stores credentials in page-origin `localStorage` (falling back to tab-only `sessionStorage` with a warning). Revoke untrusted devices immediately on the host, then remove the address from the client:

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

### Follow on startup

Opt in per daemon (separate settings for TUI and [Web](../web/README.md#sessions-and-controls)) from the sidebar daemon menu (`⋯` or `→` → **Follow on startup**, marked `★`). Remote hosts require a saved pairing (`--token`/`MOGU_TOKEN` cannot enable it); local discovery always uses `daemon.sock`. Background connections track session lists without subscribing to conversations, displaying running (`▶`) and waiting (`?`) counts and adding active or waiting sessions to the sidebar. Each connection retries independently (stopping on pairing refusal without deleting the credential); unfollowing closes follow-only connections immediately. The TUI saves followed hosts in `tui.json` (`daemonFollowAtStartup`). `mogu --check` never starts follow connections.

### Private network

On a trusted LAN or encrypted overlay (such as EasyTier), `mogud` can listen directly on private IPv4 addresses over `ws://`; traffic is still encrypted with [Noise](protocol.md#transport-encryption). With embedded Web, no other port is needed:

```sh
# Terminal 1: start the daemon
bin/mogud --listen 127.0.0.1:8765,192.168.31.141:8765

# Terminal 2: share the first private listener
bin/mogud --pair
```

To skip pairing on just one private listener, set this in `mogud.json` and restart:

```json
{"listen": ["trust@192.168.10.20:8765"]}
```

**Anyone who can reach this listener can act as the daemon user.** This includes direct LAN access and TCP forwards. If `10.20.30.40:8765` forwards to `192.168.10.20:8765`, both private addresses work in the browser. Trust applies to the receiving listener, not a client IP or forwarded header. Limit access with firewall or overlay rules. If you only trust the overlay, do not mark a shared LAN listener as trusted.

The embedded page uses an in-memory credential, not the private token or a paired device. This setting does not change tool approvals, standalone Web or TUI authentication.

| Client | Allowed connections |
| --- | --- |
| Go client and TUI | `wss://` to any host; `ws://` only to loopback or literal private IPv4 (`10/8`, `172.16/12`, `192.168/16`). Direct private connections bypass proxies, refuse redirects, and verify peer IP. |
| HTTPS page | `wss://` (browsers allow `ws://` to loopback only; other `ws://` URLs are blocked as mixed content). |
| HTTP page | `ws://` or `wss://` to any host; non-loopback `ws://` warns that the socket is encrypted while the page itself is unprotected. |

Noise protects the PIN, device credentials, and session content (addresses, timing, and packet sizes remain visible). **An HTTP page can be altered in transit to steal what you type or see**—use HTTP only on a trusted network, never forward these ports to the internet, and use HTTPS/`wss://` or an SSH tunnel elsewhere. In-page QR scanning requires a secure context and `BarcodeDetector`.

### EasyTier TUN-less mobile

For embedded Web, one TCP forward on the phone suffices. Bind only `127.0.0.1:8765` on the phone and forward to the host's private listener at `10.147.83.2:8765`. To pair, share the phone-side URL from the host:

```sh
bin/mogud --pair --url http://127.0.0.1:8765/
```

### SSH tunnel

Keep `mogud` bound to loopback on the remote host and forward a local port:

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

With embedded Web, open `http://127.0.0.1:18765/`. Automatic access requires matching listener and browser ports, so this forwarded port requires pairing. On the remote host, run `bin/mogud --pair --url ws://127.0.0.1:18765/ws`, pair from the local TUI (saving the credential), and verify with the tunnel open:

```sh
bin/mogu --url ws://127.0.0.1:18765/ws --check
```

## Environment variables

| Variable | Used by | Description |
| --- | --- | --- |
| `MOGU_STATE_DIR` | both | State directory (default `~/.config/mogu`). |
| `MOGU_TOKEN` | both | `mogud`: local socket token; `mogu`: paired device credential for `--url` or `MOGU_URL`. |
| `MOGU_URL` | `mogu` | Explicit daemon URL (overrides local discovery). |
| `PI_BIN` | `mogud` | Pi executable name on `PATH` or trusted absolute path (relative paths such as `PI_BIN=./bin/pi` are rejected). |
| `PI_CODING_AGENT_DIR` | `mogud` | Pi agent directory. |
| `CODEX_HOME` | `mogud` | Default native storage directory for Codex. |
| `GEMINI_API_KEY` | `mogud` | Optional non-interactive API key used only when Antigravity CLI requests `gemini-api-key` auth (never launches interactive login). |

The TUI client also reads `EDITOR`/`VISUAL` (external file/link opener) and `LC_ALL`/`LC_MESSAGES`/`LANG` (fallback UI language when `language` is unset in `tui.json`).

## State directory and security

The state directory (default `~/.config/mogu`) must be mode `0700`, owned by the daemon user, and not a symlink. Browser preferences, drafts, and credentials live in browser storage; host-side files are split between daemon and client machines:

| File | Machine | Description |
| --- | --- | --- |
| `daemon.json` | Daemon | `0600`; discovery record (PID, listen URLs, socket path, local token, agent dir, start time); removed on clean exit. |
| `mogud.json` | Daemon | Optional daemon settings (`0600` recommended, ≤64 KiB); see [`mogud.json`](#mogudjson). |
| `mogud.json.lock` | Daemon | Write lock coordinating daemon updates (`trustedDirectories`, `plugins`, `planUsage`) and manual `flock` edits. |
| `token` | Daemon | `0600`; persistent local socket token generated when `--token` and `MOGU_TOKEN` are unset. |
| `daemon.sock` | Daemon | `0600`; private Unix socket for local clients and host pairing controls. |
| `daemon.lock` | Daemon | Single-instance lock (one `mogud` per state directory; not a cross-process session lock). |
| `paired-devices.json` | Daemon | `0600`, ≤1 MiB; device IDs, labels, approval times, and **secret** credential hashes (omits PINs, check codes, and raw tokens). |
| `sessions/index.sqlite` | Daemon | `0600` in `sessions/` (`0700`); session identities, metadata, and receipts, plus `-wal`, `-shm`, `-journal`, and `backup-v*` files. |
| `projects.json` (+ `projects.json.lock`) | Daemon | `0600`, ≤4 MiB; unique project name/path list, atomically replaced under lock. |
| `backend-tools.json` | Daemon | Tool exclusions keyed by instance ID and backend kind. |
| `plugin-usage.json` | Daemon | Disabled quota sources and last catalog (no quota values or account data). |
| `plugins/` | Daemon | `0700`; Lua plugin sources (`<id>.lua` or `<id>/init.lua`, `0600`). |
| `plugins/config.json` | Daemon | `0600`, ≤64 KiB; shared per-plugin private configuration alongside `plugins/`. |
| `plugin-data/<id>.json` | Daemon | `0600` in `plugin-data/` (`0700`); daemon-managed per-plugin state (keep backups private). |
| `context-v1.json` | Daemon | Cached Codex context usage (up to 512 threads, written on clean shutdown). |
| `cache/quota-v1/`, `cache/claude-quota-v1/` | Daemon | 24-hour per-account Pi plan quota fallback caches (auto-rebuilt). |
| `tui.json`, `tui.json.lock` | Client | TUI preferences and shared lock protecting preference and credential updates. |
| `daemon-tokens.json` | Client | `0600`; paired device credentials saved by the TUI, keyed by daemon URL. |

- **Not a sandbox.** Authenticated clients can run enabled agents and tools (read/write files, execute commands) with the daemon user's privileges. Pair only trusted devices and revoke lost ones.
- **Protect credential hashes as secrets.** The hashes in `paired-devices.json` also authenticate `mogud` to paired devices: anyone holding them can impersonate the daemon and steal device credentials. Treat the file like a private key. Tokens and credentials never appear in logs, errors, or `--help`.
- **No cross-process session lock.** `daemon.lock` only prevents two daemons from sharing one state directory; never write to the same native session concurrently from another daemon or standalone CLI.
- **Network endpoints.** `mogud` has no built-in TLS; use an HTTPS/WSS reverse proxy or SSH tunnel on untrusted networks. Over TCP ([Transport encryption](protocol.md#transport-encryption)): `GET /ws` requires subprotocols `mogu.noise.v1, mogu.rpc.v16` in exact order, `GET /pair` requires `mogu.noise.v1`, and both select `mogu.noise.v1`. Sending credentials in `Authorization`, subprotocols, or URL queries is rejected (HTTP 401). `/ws` authenticates paired devices or eligible embedded Web clients inside the encrypted channel (never the local token); unknown devices get unauthenticated close code `4401`—never delete credentials on `4401`. `GET /healthz` is unauthenticated and returns `{"ok":true,"protocol":16,"auth":3}`.

## Plan usage and accounts

Plan quota tracking is built in and **off by default**. Enable it in TUI (`/setting quota` or `Ctrl+S` → **Quota**) or Web (**Settings → Plan quota**); the switch writes `planUsage` in `mogud.json` and applies immediately across all clients. Source toggles also apply daemon-wide.

- **Polling and `--no-plan-usage`.** Opening settings does not start polling. When enabled, `mogud` polls roughly once per minute per `(instanceId, provider)` group (even with no clients connected) while its catalog is unknown/empty or at least one item is enabled. Direct `usage.plans` subscribers poll all groups even when tracking is off; polls are shared and scale back when subscribers disconnect. Start `mogud --no-plan-usage` to block both paths, skip quota credentials and caches, and make daemon quota settings read-only.
- **Sources.** **Pi** reads official OAuth logins in its agent directory and queries `chatgpt.com` (Codex) and `api.anthropic.com` (Claude) over direct HTTPS (no proxies, no redirects, no token refresh; unofficial endpoints that may change), falling back to 24h caches (`cache/quota-v1/`, `cache/claude-quota-v1/`). **Native Codex** queries a short-lived read-only App Server (`account/rateLimits/read`) on its `CODEX_HOME` (no writer, login, or token refresh; Codex contacts OpenAI; no Mogu disk cache). **Antigravity CLI** runs its configured executable with `agy usage --json` (no ACP writer, interactive session, login, explicit token refresh, ACP startup flags, or Mogu disk cache) and maps each enabled model-group quota bucket (`5h` to 300 minutes, `weekly` to 10,080 minutes; unknown windows stay duration `0`; disabled or missing-percentage buckets are skipped, and `remaining_amount` is never reported as AI credits). It requires an existing Antigravity CLI account sign-in (unavailable with `GEMINI_API_KEY` authentication or accounts without per-model quota bars). Because `agy usage` does not support `--gemini-dir` or `--app-data-dir`, resolves credentials through shared host storage (such as the OS keyring), and omits account identity from its JSON output, instances with a custom `root` that does not resolve to the daemon's default `~/.gemini/antigravity-cli` fail closed without running `agy`. Command errors, malformed or oversized (>1 MiB) output, untrusted storage, and custom-root rejections fail closed without exposing raw stdout/stderr, credentials, account identities, or paths; without a Mogu disk cache, failed polls clear live values while preserving saved source toggles until the next successful poll. Sources are identified by `(instanceId, provider, item)` (`windowMinutes` determines window length when known), and reports omit credentials, usernames, and account IDs.
- **Account metadata (`accounts.list`).** Independent of `--no-plan-usage` and read only while subscribed. Pi reads explicit entries in `auth.json` offline (provider, `oauth`/`api_key`, stored username/email; never parses tokens). Native Codex calls `account/read` without refreshing tokens. Antigravity CLI does not report account metadata. Usernames and emails are visible to all authenticated clients; keys, tokens, account IDs, and paths are never sent.

## systemd

Linux users can run the optional user unit [`examples/systemd/mogud.service`](../examples/systemd/mogud.service) as the account owning the backends. It pins `--listen 127.0.0.1:8765` (overriding listeners in `mogud.json`) and does not serve Web files or sign in to backends. Stop any foreground daemon first; for a **new** installation from a built checkout:

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogu bin/mogud "$HOME/.local/bin/"
install -m 0644 examples/systemd/mogud.service "$HOME/.config/systemd/user/"
```

Review the unit before starting: `%h` is your home directory (default `WorkingDirectory`). Because the systemd user manager does not source interactive shells, configure `PATH` (including Node, `agy`, and `python3` if required), `PI_CODING_AGENT_DIR`, and `CODEX_HOME` in the unit—or set absolute `bin`/`root` paths in [`mogud.json`](#mogudjson)—and keep credentials out of the unit.

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
"$HOME/.local/bin/mogu" --check
```

Run `systemctl --user enable mogud.service` to start on login, or `systemctl --user disable --now mogud.service` to stop and disable. Inspect logs locally with `journalctl --user -u mogud.service`, and redact paths, project data, pairing details, and secrets before sharing excerpts.

## Backup and restore

The index stores session identities, metadata, and receipts; Pi, Codex, and Antigravity CLI store conversation transcripts. **Back up both at the same point in time:**

1. **Stop writes.** Pause input, let active tasks finish, note unresolved operation IDs, stop `mogud`, confirm backend writers exited, and keep standalone CLIs idle.
2. **Back up offline.** Copy the **entire state directory** preserving permissions—keeping `sessions/index.sqlite` together with `index.sqlite-wal` and `index.sqlite-shm` if present (a clean stop folds WAL into `index.sqlite`; after a crash, recent writes may live only in WAL)—plus every native backend store (`PI_CODING_AGENT_DIR`, `CODEX_HOME`, `~/.gemini/antigravity-cli`, or configured `root`). Protect backups like credentials.
3. **Restore in a separate directory.** Keep the original intact, create a fresh `0700` directory, and restore the full offline backup there. When restoring a standalone pre-upgrade snapshot, copy it to `sessions/index.sqlite` (`0600`) without any foreign `-wal`, `-shm`, or `-journal` files; never restore a temporary `.backup-v*` file or a live database's main file alone.
4. **Verify read-only first.** With a matching daemon binary and native histories, verify session IDs, transcripts, and receipts before resuming writes.

- **WAL and schema-14 automatic rebuild.** `sessions/index.sqlite` runs in WAL mode so reads do not block writes while every confirmed write still syncs to disk; never delete `-wal`/`-shm` or copy the main file alone. On startup, a valid older-schema index (v1–v13) is automatically backed up (including committed WAL changes) to `sessions/backup-v<ver>-*.sqlite` and rebuilt empty as schema 14 (if backup fails, startup aborts without replacing the index). Discovery repopulates sessions only from native histories—old logical IDs, index-only names, archive flags, model/thinking selections, parent-child links, receipts, and dedup records remain only in the backup.
- **Startup refusal and changing backends.** `mogud` refuses to start on a damaged, unversioned, non-Mogu, or future-schema index, or a missing index with leftover backups, temp snapshots, or journals. Never delete the index or downgrade in place; rehearse offline rollbacks with [`tests/multi-backend/rollback.sh`](../tests/multi-backend/rollback.sh). To disable a backend without rolling back, keep the binary and index, set `"enabled": false` and restart.
- **Changing an instance ID does not transfer sessions.** With the same driver and storage root, verified history can still [open read-only](protocol.md#2-get-a-session-handle), but you cannot send or prepare a handoff. Reselecting a route does not help. To resume the original session, restore the original instance ID and storage configuration and restart `mogud`.

## Upgrade, rollback, and uninstall

1. **Pin a revision.** In a separate clean checkout, record current versions and keep old binaries and Web files before building:

   ```sh
   git switch --detach "${REV:?Set REV to a verified tag or commit}"
   make build
   bin/mogud --version
   bin/mogu --version
   ```

2. **Upgrade.** Check release notes, [back up offline](#backup-and-restore), replace `mogud` and `mogu`, rebuild and deploy [Web](../web/README.md) from the same revision, run `mogud doctor`, start one daemon, then verify with `mogu --check` and inspect history and unresolved operations before resuming writes.
3. **Roll back.** Stop the new daemon, archive current state separately, restore matching binaries and Web files together, and restore the pre-upgrade state and native snapshot offline in a separate directory (later work is not included in the snapshot).
4. **Uninstall.** Revoke retiring device pairings, stop `mogud`, disable/remove `mogud.service` with `systemctl --user daemon-reload` if installed, and remove installed binaries and hosted Web files. Keep private backups; uninstalling Mogu does not require deleting Pi, Codex, or Antigravity CLI histories or discarding the index.

## Recovery

- **Blocked writes and uncertain delivery.** **Never resend an uncertain input, even with a new ID.** An ACK is not completion, and a disappearing pending notice does not make writing safe.
  - Reopen the session by ID and check native history before deciding whether to resend. In the TUI, `Alt+R` is read-only. Neither Web nor TUI offers manual acknowledgement.
  - **[Submission failures](protocol.md#routed-submissions).** Restored input is not a retry. A new submission with a distinct ID need not wait for an uncertain receipt, but writer safety and creation checks still apply.
  - **Cold reconciliation and daemon crashes.** After a writer exits, `mogud` keeps the session idle and rereads native history: Pi checks distinct user records in dispatch order and the terminal run on the active branch; Codex verifies the recorded turn ID and requires two identical complete paginated reads; backends without native reconciliation (such as Antigravity CLI) retain the tail fence (`reconciliation_required`). Unreadable history (>512 MiB Pi file or >256 MiB single JSONL record during recovery) prevents reconciliation. Identity changes, pending handoff or creation fences can still prevent sending. **After a `mogud` crash, confirm old Pi, Codex, and Antigravity CLI processes have exited before sending again** (PIDs can be reused, and `mogud` cannot detect orphan writers).
- **Oversized Pi sessions or partial history.** Pi session files may exceed 256 MiB; strict reads limit **each JSONL record** to 256 MiB, while list/activity scans may skip lines over 64 MiB. Pi stdout is capped at 272 MiB per line; `mogud` skips oversized or malformed lines and resumes at the next (`invalid Pi stdout frame` refers to live Pi stdout, not a damaged disk file or exited process—check operation status if an ACK was lost). On an oversized `get_entries` response, `mogud` keeps the existing view and live events (history may be incomplete) and stops requesting full refreshes for that Pi process until restart. Never append to an incomplete Pi session file. Forking and unlocking writes still require complete evidence; if a single disk record exceeds 256 MiB, keep the original file (**never truncate JSONL**) and start a new session with a manual summary.

## Troubleshooting

Run host checks on the `mogud` machine; remote clients have separate settings and credentials.

| Symptom | Next step |
| --- | --- |
| `mogud init` refuses to write | Check effective [state directory](#state-directory-and-security) ownership and mode; edit existing `mogud.json` directly rather than replacing the directory. |
| TUI opened a different daemon than `--check` | Check [`--url` and `MOGU_URL`](#mogu-options); without either, only the TUI remembers the last daemon. Switch via the daemon menu at the top of the [sidebar](guide.md#sidebar). |
| History missing after index rebuild | Verify daemon, project, and [backend storage access](#choosing-backends). Discovery cannot restore index-only metadata or receipts; see [Backup and restore](#backup-and-restore) and never auto-resend uncertain input. |
| `mogu --check` cannot connect | Confirm `mogud` is running and compare `--url`/`MOGU_URL` with the target; local discovery requires the same user and state directory. |
| Connected, but some or all models are missing | [`mogud doctor`](#mogud-doctor) checks local availability, not model access. Check the service’s `PATH`, native storage and login. For Antigravity CLI, verify that `agy models` lists models in the daemon’s environment. New drafts wait up to 6 seconds for that catalog; a failure or timeout omits its models. Reopen `/model` to refresh. |
| Enable only Codex or Antigravity CLI | Preview with [`mogud init --backend codex --dry-run`](#mogud-init) (or `--backend agy`), merge into `mogud.json`, and restart. |
| History missing | Check daemon-host project path, [backend roots](#choosing-backends), archive filter, and [Pi history limits](#recovery). Never delete the index to rescan. |
| Browser or pairing fails | Verify the advertised Web URL and listener, HTTPS/WSS rules, and [pairing](#pairing-and-remote-access) window; open a new window if the PIN expired. |
| Config changes do not apply | Check [reload vs restart scope](#mogudjson) (restart for listeners, backends, or `pluginHttpProxy`); for [plugins](plugins.md#install-and-enable), verify ID, path, permissions, and enabled list. |
| Telegram notifications do not arrive | Follow [notification troubleshooting](notifications.md#troubleshooting) in the daemon log; `mogud` connects directly unless `pluginHttpProxy` is configured. |
| Uncertain delivery or writes blocked | [Check the original receipt](#recovery) before taking action; never resend automatically. |
| Index error on startup | Stop all writers and preserve the index and backups; never delete the index. Follow [Backup and restore](#backup-and-restore). |

## Compatibility

| Component | Tested scope and requirements |
| --- | --- |
| Host | Linux (macOS and Windows are not verified). |
| Build | Go 1.26+ and `make`; [Web builds and tests](testing.md#web-tests-and-e2e) also require Node.js (`^22.22.2 \|\| ^24.15.0 \|\| >=26.0.0`) and npm. |
| Backends (Pi / Codex / Antigravity CLI) | [Backend integration checks](testing.md#pty-and-multi-backend-checks) simulate native processes; offline checks verify CLI initialization (`get_state` / App Server init / `agy acp` initialize) without exercising login or inference. No fixed CLI version range is guaranteed. |
| Browsers | CI tests Chrome and the local suite uses Chromium ([Web tests and E2E](testing.md#web-tests-and-e2e)); other browsers are not guaranteed. |
| Clients | Match **protocol `16`** ([Protocol compatibility](protocol.md#compatibility)); rebuild and deploy static Web files from the same revision when upgrading. Old 7-digit PINs no longer work. Already paired devices do not need to pair again after upgrading. |
| Plugins | Trial [Lua API](plugins.md); test plugins against the target version before upgrading. |

## Known limitations

- Simulated and offline backend checks ([Compatibility](#compatibility)) do not guarantee live model service availability.
- Status-bar plugin slots are not implemented yet; the Lua plugin API is a trial and may change.
- `mogud` has no built-in TLS, and its Noise transport has not been independently audited; serving WebUI over `http://` relies on a [trusted private network](#private-network) (otherwise use an SSH tunnel or HTTPS/WSS reverse proxy).
- Pi plan quota relies on unofficial endpoints and may break at any time.
