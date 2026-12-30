# Mogu configuration

[Home](../README.en.md) · [User guide](guide.md) · [Web and mobile](../web/README.md#use) · [简体中文](configuration.zh-CN.md)

**Most changes don't require editing a file.** Switch models with [`/model`](guide.md#model-picker) and change the interface with `/setting`. For a first install, just [choose a backend during setup](../README.en.md#build-and-run).

[Choose backends](#choosing-backends) · [Pair a phone](#pairing-and-remote-access) · [Troubleshoot](#troubleshooting) · [CLI options](#command-line-and-environment) · [Run as a service](#systemd) · [Back up and upgrade](#backup-and-restore)

## Where and when settings apply

| Change | Where | Scope and timing |
| --- | --- | --- |
| Language, theme | Terminal `/setting appearance`; Web Settings → Appearance | This client only, on save |
| Terminal shortcuts | Client's [`tui.json`](#tuijson) | This terminal only; reopen `mogu` |
| [Backends](#choosing-backends), [listeners](#private-network), pairing exemptions, idle timeouts, plugin proxy | [`mogud.json`](#mogudjson) on the host | All clients; restart `mogud` |
| [Subagent profiles](#subagent-profiles), [disabled tools](#backend-tools) | Settings → Subagents / Backend tools | All clients, the next time a session process starts. Running processes don't change |
| [Plan quota](#plan-usage-and-accounts), [plugin switches](plugins.md#install-and-enable) | Settings → Plan quota / Plugins | All clients, on save in the UI |
| [Approval trust](#approvals-and-trust) | `mogud.json` | Reread on each new approval; no restart |
| [Telegram notifications](notifications.md#setup) | Host's `plugins/config.json` | Configure and enable the plugin, then [reload](plugins.md#reload) |

The default directory is `~/.config/mogu/`. **Remote use involves two machines:** `mogud.json` lives where tasks run, while `tui.json` lives where you open the terminal. Web preferences stay in the browser. `MOGU_STATE_DIR` can change the directory on either machine. The service's `--state-dir` takes precedence.

**Using multiple hosts?** Shared settings and `/reload` in the terminal apply to the [current chat host](guide.md#starting-and-connecting), not necessarily the workspace host at the top left. Check the host shown in settings before saving.

Commands below run from the repository root after a source build. Omit `bin/` if you installed the programs on your `PATH`. **JSON examples show relevant fields only. Merge them into existing files rather than overwriting them.**

## Choosing backends

Sign in to the native tools you want to use as the account that will run `mogud`. Make sure each can answer a message on its own. To use only Codex or Antigravity CLI, **you don't need Pi**. Choose your backend explicitly.

### mogud init

If you don't have `mogud.json` yet, run one of these on the service host:

| Tool | Initialization command | Default native data directory |
| --- | --- | --- |
| Codex | `bin/mogud init --backend codex` | `CODEX_HOME`, otherwise `~/.codex`. Must already exist |
| Pi | `bin/mogud init --backend pi` | `PI_CODING_AGENT_DIR`, otherwise `~/.pi/agent` |
| Antigravity CLI | `bin/mogud init --backend agy` | `~/.gemini/antigravity-cli`, not the desktop application's `~/.gemini/antigravity` |
| Several tools | `bin/mogud init --backend codex,pi` | A separate directory for each instance |

Run `bin/mogud init` without arguments to choose and confirm interactively. It only creates configuration. It doesn't install tools, sign in, start the service, or overwrite existing files.

**Already have a configuration?** To add Pi, for example, preview the result first, then merge the entries you need into your existing `backends` array. Keep other instances and settings intact:

```sh
bin/mogud init --backend codex,pi --dry-run
```

`--dry-run` doesn't prompt or write files. Without `--backend`, it previews Pi. Put `--state-dir DIR` after `init` or `doctor` for a custom directory.

**What if I omit `backends`?** Mogu enables Pi and looks for `codex` and `agy` at startup. It adds each only if the executable and native directory are available and ownership checks pass. Authenticated clients can browse history on enabled instances. `--auto-backends=false` disables additional discovery but keeps Pi. An explicit `backends` list replaces discovery; `[]` disables everything and fails `doctor`.

### mogud doctor

After saving, check the configuration **on the host**. Look for `available` next to each required backend:

```sh
bin/mogud doctor
```

This checks directory permissions, listener syntax, backend executables and storage, and enabled plugins' files, configuration and Lua syntax offline, using the current account, environment, and on-disk settings. It doesn't start a backend, contact the running service, read its startup flags, or verify login or model access. For scripts, use `bin/mogud doctor --json`. Exit code `0` means success, `1` means a problem was found.

Then start or restart `bin/mogud`. Run `bin/mogu --check` in **another terminal**. Service information confirms connectivity and protocol compatibility. Only sending a simple message confirms the model can reply.

## mogud.json

This example enables only Codex and **requires even a local browser to pair**. The local terminal still uses a private connection without pairing.

```json
{
  "backends": [
    {"id": "codex", "driver": "codex", "enabled": true}
  ],
  "localWebAutoConnect": false
}
```

- The file is optional. It must belong to the service user and must not be a symlink or writable by group or others. Use mode `0600`; maximum 64 KiB. No comments, duplicate keys, or `null`. **Unknown keys are ignored.** For example, the old `defaultBackend` no longer selects a model.
- The UI can also save configuration while the service runs. In the state directory, use `flock mogud.json.lock vi mogud.json` to avoid concurrent writes. Run [`mogud doctor`](#mogud-doctor) afterwards. Startup flags take precedence over the corresponding fields.
- **After manual edits**, `/reload` or `SIGHUP` applies only `plugins`, plugin configuration and code, `planUsage`, and `handoff.maxBytes`. A failed plugin can keep its old version while other changes take effect. Check the [reload result](plugins.md#reload). Trust rules are read on new approvals. Everything else, including manually edited `delegates`, requires a service restart. **Wait for tasks to finish before restarting.**

| Field | Default and purpose |
| --- | --- |
| `backends` | [Automatic discovery](#choosing-backends) if omitted. Each entry needs a unique `id`, a `driver` (`pi`, `codex`, `agy`), and `"enabled": true` to run. Omitting `enabled` disables it |
| `listen`, `localWebAutoConnect` | Loopback only by default; embedded Web skips pairing on loopback by default (`true`). See [access scope](#pairing-and-remote-access) |
| `idleTimeout` | `"2h"`. Release a session process after this much idle time. `"0"` disables all automatic release. History isn't deleted |
| `maxIdleInstances`, `minIdleDuration` | Keep up to `20` idle processes. Above that limit, release processes idle for at least `"1h"`. A count of `0` disables only the count limit. The minimum doesn't extend the timeout |
| `handoff.maxBytes` | [Handoff drafts](guide.md#hand-off-to-another-backend) default to a 32 KiB limit. Use a nested object, e.g. `{"handoff":{"maxBytes":65536}}`. Integer `1`–`16777216`, still subject to the message limit |
| `delegates` | No [subagent profiles](#subagent-profiles) by default |
| `planUsage` | `false` by default. Enables [plan usage tracking](#plan-usage-and-accounts) |
| `plugins` | None loaded by default. Up to 16 distinct, case-sensitive [Lua plugin](plugins.md) IDs. Notifications use `tgNotify`, not a `notify` field |
| `pluginHttpProxy` | Direct by default; ignores system proxies. Plugin HTTP only. Supports `http`, `https`, `socks5`, `socks5h` with host and port, no credentials, path, or query. Use a [trusted proxy](notifications.md#proxy) only |
| `trustAll`, `trustedDirectories`, `backendTrust` | No automatic approvals by default. Read about [trust scope](#approvals-and-trust) first |

<a id="multi-instance-short-identifiers-and-svg-attribution"></a>

### Two accounts for one tool

You can configure several instances of a tool. To separate work and personal Codex accounts, for example, prepare their native directories first and substitute your own **absolute paths**:

```json
{
  "backends": [
    {"id": "codex-work", "driver": "codex", "name": "Work", "short": "C1", "root": "/home/alice/.codex-work", "enabled": true},
    {"id": "codex-home", "driver": "codex", "name": "Home", "short": "C2", "root": "/home/alice/.codex-home", "enabled": true}
  ]
}
```

- `id` identifies the instance, `driver` selects the tool, and `name` is the display label. **To rename the label, change `name`, not `id`.** Changing the ID doesn't move sessions and may leave history read-only. After an accidental edit, restore the original ID and directory settings before restarting. Copying the directory doesn't necessarily [restore session identity](#backup-and-restore).
- `root` overrides the native data directory. Two enabled instances cannot share one directory. `bin` accepts a command on `PATH` or a trusted absolute path. Don't let projects or websites determine either field, and keep login credentials out of this file.
- `short` changes the terminal session and quota symbols, not Web icons, accounts, or routing. Omit it for the default. Custom values must occupy 1–3 columns and at most 16 bytes without whitespace, control, or invisible formatting characters. For bundled Web icons from Pi and Lobe Icons, see [third-party notices](../web/public/THIRD_PARTY_NOTICES.txt).

### Approvals and trust

**Approvals are manual by default.** Approve once for a single request. If you choose Trust this session, after that approval succeeds the service also automatically approves supported pending and future requests in the same session until `mogud` restarts. This doesn't write configuration or affect other sessions in the directory.

Check existing persistent rules in this order. **A lower level cannot undo an earlier grant.**

1. `trustAll: true` covers Codex and Antigravity CLI in all directories for all clients.
2. `trustedDirectories` requires an exact, canonical absolute session path. Subdirectories and symlink aliases don't match. This **selects sessions; it doesn't restrict which files a command can affect**.
3. Only if global rules don't match, check `trustAll` and `trustedDirectories` in `backendTrust.codex` or `backendTrust.agy`. This distinguishes **backend types**, not instance IDs. Existing top-level rules apply to both tools.

Rules don't cover Pi, ambiguous permission choices, Codex MCP `ask_question` approvals, or questionnaire answers. Mogu sends only one-time native approvals. Removing a rule doesn't revoke submitted approvals or clear active session trust. [Approvals versus answers](guide.md#questionnaires-and-dialogs)

## tui.json

Want a Chinese interface? Choose Chinese in `/setting appearance`. To customize keys, edit `~/.config/mogu/tui.json` **on the terminal client machine**. This binds `F3` to sidebar focus and `F4` to forking:

```json
{
  "language": "zh",
  "keybindings": {
    "mogu.sidebar.focus": "f3",
    "app.session.fork": "f4"
  }
}
```

Reopen `mogu` and check `/help` for active bindings. **No need to restart `mogud`.** If the terminal client won't start, check JSON syntax, theme names, and key bindings, and undo recent edits.

| Field | Values |
| --- | --- |
| `language` | `"zh"` or `"en"`. If unset, the first nonempty value among `LC_ALL`, `LC_MESSAGES`, and `LANG` selects Chinese if it starts with `zh` |
| `theme` | Defaults to `"gradient-classic"`; `"random"` chooses once per launch |
| `messageStyle` | `"style1"` borders, `"style2"` soft backgrounds (default), `"style3"` left marks and bubbles |
| `linkClick` | `"open"` (default) opens files and links on the client, `"copy"` only copies |
| `keybindings` | Map [action names](../internal/tui/config/defaults.json) to a key, an array of keys, or `[]` to unbind |
| `hiddenPluginSidebar` | Full IDs of hidden plugin cards, e.g. `["todo.tasks"]`. Defaults to `[]` |

The client maintains connection history (`lastDaemon`, `daemonBookmarks`, `daemonAliases`, `daemonFollowAtStartup`), sidebar grouping (`sidebarByProject`, `expandedProjects`), and model preferences (`lastRoute`, `routeThinking`, `routeSpeed`). Credentials are stored separately. Don't put them in `tui.json`.

## Pairing and remote access

**Pairing allows a device to run tools with the service user's permissions.** Pair only trusted devices. Keep invitation links, QR codes, PINs, and check codes private. Mogu isn't a sandbox.

| Connecting from | Recommended approach |
| --- | --- |
| Local terminal | Use `bin/mogu` under the same account and state directory. It connects through the private `daemon.sock` without pairing |
| Local browser | Open the printed Web address. Loopback skips pairing by default, potentially including other local users and port forwarders. On a shared machine, set `"localWebAutoConnect": false`, restart, then pair starting at step 2 below |
| Phone or computer on the same trusted LAN | [Private network](#private-network), paired by default. Your phone can't reach the computer through the phone's own `127.0.0.1` |
| Untrusted network | Use an [SSH tunnel](#ssh-tunnel) or trusted HTTPS/WSS reverse proxy. Never expose the port directly to the public internet |

### Private network

1. Find the computer's private IPv4 address, e.g. `192.168.1.20`. Substitute **the actual address** below, merge into `mogud.json`, check the configuration, and restart the service:

   ```json
   {"listen": ["192.168.1.20:8765"]}
   ```

2. Check that the device can reach the service. In **another terminal on the service host**, run:

   ```sh
   bin/mogud --pair
   ```

3. Open the invitation according to your build. `--pair` shares the first private address, falling back to loopback.
   - **Embedded Web:** Scan with your phone's camera or open the page link directly.
   - **Go-only build:** The QR code is a WebSocket link, not a page. Scan or paste it in the [standalone page or Android app](../web/README.md#pair-a-browser), or enter the address and one-time PIN manually.
   - **Terminal:** If you're already in `mogu`, use Add daemon to import the invitation. Startup requires access to a local or already authorized service. Without one, use Web or log in to the host over SSH and run `mogu` there.
4. **Compare the six-digit check codes.** Press `y` on the host only if they match exactly. Press `n` for a mismatch. `Esc` or `Ctrl+C` closes the window without stopping the service. Open a new window if it expires.

Lost a device or no longer trust it? Find its ID and revoke it on the host, then remove the saved address on the client:

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

<details>
<summary>Listener scope, risks of skipping pairing, and network limits</summary>

- `listen` accepts an array or a comma-separated string. Omitting it or listing only private addresses keeps `127.0.0.1:8765` and `[::1]:8765` when available. Listing any loopback address or using `--listen` sets the entire list.
- Set up to 8 distinct explicit `host:port` entries. Only loopback, `localhost`, and literal private IPv4 addresses (`10/8`, `172.16/12`, `192.168/16`) are allowed. No `0.0.0.0`, `::`, public IPs, or other hostnames. Port `0` picks a random port. Any explicit bind failure blocks startup.
- Prefixing a private address with `trust@` allows **anyone who can reach that listener** to control embedded Web without pairing, including via TCP forwarding. The receiving listener determines access, not client IP or forwarding headers. Don't list the same address with and without the prefix. Auto-connect uses an in-memory credential, doesn't register a device, and doesn't affect standalone Web, terminal authentication, or tool approvals.
- TCP WebSockets use [Noise encryption](protocol.md#transport-encryption), but an `http://` page itself can be altered. The terminal accepts `ws://` only on loopback or literal private IPv4; other addresses require `wss://`. An HTTPS page also needs `wss://` for non-loopback connections. `mogud` has no built-in TLS.

</details>

<details>
<summary>Invitation links, proxy addresses, and non-interactive pairing</summary>

- A PIN has 43 case-sensitive characters, lasts 2 minutes, and allows 5 attempts shared by all devices. Disconnects don't refund attempts. A PIN alone doesn't grant access. The check code cannot protect against an intermediary who also knows the PIN.
- With a trusted proxy deployed, use `bin/mogud --pair --url https://mogu.example.com/`. `--url` changes only this invitation, not the listener. An HTTP(S) root implies same-origin `/ws`; WS(S) preserves the proxy path. HTTP/WS requires loopback or literal private IPv4. No credentials, query, or fragment in the address. Standalone Web can use `#daemon=…&pin=…`. [Web deployment](../web/README.md#develop)
- With redirected input or output, `Link:` is the native link. A separate Web address appears as `WebUI:`. Approval requires the matching check code followed by a newline. The private connection also supports `mogud pair` with `open`, `status`, `approve CODE`, `cancel`, `list`, or `revoke ID`. Put `--state-dir DIR` after the subcommand and before positional arguments.

</details>

### SSH tunnel

Keep remote `mogud` on loopback only. Open this tunnel locally and leave the terminal running:

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

The ports differ in this example, so embedded Web won't connect automatically. Run `bin/mogud --pair --url http://127.0.0.1:18765/` **on the remote host**. Open the generated link in the local browser, then compare and approve as above.

If you can already open the local terminal client, instead run `bin/mogud --pair --url ws://127.0.0.1:18765/ws` remotely. Pair in Add daemon locally, keep the tunnel open, and check with `bin/mogu --url ws://127.0.0.1:18765/ws --check`.

### EasyTier TUN-less mobile

On the phone, forward one TCP port: bind `127.0.0.1:8765` and forward to the host's private listener, e.g. `10.147.83.2:8765`. For embedded Web, run `bin/mogud --pair --url http://127.0.0.1:8765/` on the host to share the phone-side entry point.

### Follow on startup

Click `⋯` or press `→` in the sidebar host menu to enable Follow on startup (`★`). It tracks other hosts' active and pending session lists without subscribing to conversations. Terminal and Web preferences are separate. Remote hosts need a saved pairing, not temporary credentials. Removing the last terminal bookmark clears that host's local credentials, alias, and follow setting, **not the host's device authorization**.

## Troubleshooting

| Symptom | First check |
| --- | --- |
| `init` refuses to write | Edit existing files directly. Otherwise check directory ownership, `0700` permissions, symlinks, and filesystem hard-link support |
| `doctor` reports `unavailable` | Check `PATH`, native directories, and permissions as the service user. The service environment can differ from your login shell |
| `mogu --check` can't connect | Check that `mogud` is running, both local programs use the same account and state directory, and `--url` and `MOGU_URL` point where you expect |
| Check passes but the UI connects to a different host | Without an explicit address, `--check` checks locally. Interactive startup may restore the last host. Switch at the top left |
| Connected, but missing models | Check that the instance is `enabled` and signed in. Before starting Pi, Mogu only previews local configuration. Antigravity CLI needs `agy models` to work in the service environment (6-second timeout in drafts). Reopen `/model` to refresh |
| Missing Web page or pairing failure | `go install` doesn't embed Web. Check [build type](../README.en.md#build-and-run), listener, port, and page scheme. Start a new pairing window for an expired PIN |
| Edits have no effect | Check the machine, command-line overrides, and [when settings apply](#where-and-when-settings-apply). [Plugin help](plugins.md#troubleshooting) · [Notification help](notifications.md#troubleshooting) |
| History missing | Check All projects and Archived in `/resume`, then the host, native directories, and instance ID. Don't delete the index to force a rescan |
| Unknown send result or blocked writes | [Check the original receipt and history](#recovery). Don't resend |
| Index error prevents startup | Stop writes, preserve the database and all backups, and follow [backup and restore](#backup-and-restore) |

### Recovery

**A timeout doesn't mean non-delivery, and acceptance doesn't mean completion.** `Alt+R` only checks pending receipts for the current terminal session. A missing receipt doesn't prove non-delivery. Reopen by the original session ID and check native history. Custom clients should [look up the original operation](protocol.md#routed-submissions) by `operationId`. Don't resend or retry with another ID while uncertain. After a crash, verify that the old backend processes have exited. A PID alone isn't enough.

<details>
<summary>Writes still blocked, incomplete Pi history, or oversized output</summary>

When a session is idle and its process has exited, the service tries to reconcile native records. Pi checks distinct user inputs and the active branch's last turn. Codex verifies turn IDs and two consistent paginated reads. Unsupported backends or incomplete evidence may leave `reconciliation_required` in place. Don't clear records manually. [Delivery ledger](architecture.md#session-model-and-delivery-ledger)

Pi list scans may skip lines over 64 MiB. Strict reads allow 256 MiB per **individual** JSONL record, with a 512 MiB file limit for recovery verification. `invalid Pi stdout frame` means invalid live output (272 MiB per line), not necessarily file corruption. Oversized `get_entries` may stop full refreshes in the current process. Preserve the file. Don't truncate it or append to incomplete history. If needed, start a separate session and bring over a summary manually.

</details>

## More settings

### Subagent profiles

Open `/setting delegates` → Add profile. Enter a name (e.g. `review`) and purpose, choose an available instance and model, optionally specify a thinking level, then save. In the terminal's description field, `Enter` inserts a line break. `Ctrl+S` only applies the text to the profile being edited; **you still need to select Save**. The description helps the parent choose a profile and isn't sent as the child's prompt.

All clients share profiles. Start a new Pi or Codex session to [try delegation](guide.md#subagents). Removing a profile doesn't delete existing children. Restart after manual `delegates` edits. Until then, the settings page refuses to overwrite these changes.

<details>
<summary>Writing delegates by hand</summary>

Set `backend` to an enabled instance ID and `model` to an available unique model ID or `provider/model` on that instance. `description` is required; `thinking` is optional. Names allow 1–128 ASCII letters, digits, and `._-`, start with a letter or digit, and can't differ only by case.

```json
{
  "delegates": {
    "review": {"backend": "codex", "model": "gpt-5.4", "description": "Review changes for regressions"}
  }
}
```

</details>

### Backend tools

In `/setting backend-tools`, choose an instance, then disable tools. Disabled lists are per instance. Changes apply **the next time a session process starts**, not to running processes. Filtering tools isn't a substitute for permissions or sandboxing.

- **Pi:** Select suggestions or enter exact case-sensitive names such as `mcp__mogu__ask_question`. No wildcards. Re-enabling a tool doesn't override native startup arguments.
- **Codex:** Five switches: `web_search`, `update_plan`, `request_user_input`, `view_image`, and `shell_tool`. The last controls both `exec_command` and `write_stdin`.
- **Antigravity CLI:** For pending changes, check the native hook below.

### Antigravity CLI tool switches

1. Choose suggestions or type the full case-sensitive `toolCall.name` received by `PreToolUse`. No wildcards. Ordinary switches only save preferences; they don't install a hook.
2. To apply filtering, ensure the service's `PATH` resolves a trusted `python3`, review the [hook template](../internal/daemon/backend/agy/hooks.json), and choose Install hook. Verify the host and full path before confirming. The default is `~/.gemini/config/hooks.json`. A custom `root` uses `config/hooks.json` under its parent. Instances using the same file share the hook.
3. Installing or removing it refreshes settings immediately without restarting `mogud`. New processes receive the disabled list in `MOGU_AGY_DISABLED_TOOLS`. Removal requires separate confirmation and removes only the matching `mogu-tools` entry, preserving preferences.

Existing files are backed up as `hooks.json.mogu-*.bak` (`0600`) in the same directory. Name conflicts, untrusted paths, symlinks, invalid or duplicate-key JSON, and files over 1 MiB are rejected. Avoid concurrent edits. **The model still sees the tools.** Calls may pass through if the hook doesn't run, fails, or times out.

### Plan usage and accounts

Enable in terminal `/setting quota` or Web Settings → Plan quota. The master switch and source choices affect the entire service. Tracking is off by default. Opening settings alone doesn't query usage.

When enabled, the service checks roughly once a minute, even without connected clients. **Turning the switch off doesn't prevent third-party clients from subscribing to `usage.plans` directly.** To prohibit all quota queries, start with `--no-plan-usage`. Quota settings become read-only and quota credentials and caches aren't read.

<details>
<summary>Sources, caches, and account visibility</summary>

- Pi uses existing OAuth logins to contact `chatgpt.com` and `api.anthropic.com` directly without a proxy or token refresh. These private APIs may break. A 24-hour cache can cover failures.
- Codex calls `account/rateLimits/read` through a short-lived read-only App Server. Antigravity CLI uses `agy usage --json` only with an existing account login and the default storage directory, not `GEMINI_API_KEY` alone. Mogu doesn't persist a quota cache for either.
- Account metadata via `accounts.list` is independent of quota settings and read only with a subscription. Pi reads existing `auth.json` entries, Codex calls `account/read`, and Antigravity CLI doesn't provide it. Authenticated clients may see usernames and email addresses, not keys, tokens, account IDs, or paths.

</details>

## Command line and environment

### mogud options

| Option | Purpose |
| --- | --- |
| `--state-dir DIR`, `--cwd DIR` | Service state directory and default project directory respectively. The latter defaults to the launch directory |
| `--listen` | Comma-separated addresses replacing the entire [listener list](#private-network). No implicit loopback |
| `--auto-backends=false` | Don't discover additional Codex and Antigravity CLI instances when `backends` is absent |
| `--backend-bin ID=VALUE`, `--backend-root ID=VALUE` | Override an enabled instance's executable or absolute storage directory. Repeatable |
| `--backend-arg ID=VALUE` | Append one allowed startup argument at a time. Pass its value separately as below |
| `--idle-timeout`, `--no-plan-usage` | Override idle timeout; prohibit all quota queries |
| `--pair`, `--url` | [Pair](#pairing-and-remote-access) with an **already running** service; the latter only selects the shared address |
| `--token` | Override the private local connection credential. TCP won't accept it. Keep secrets off the command line |
| `--version` | Show the version and build revision if available |

`--backend-*` takes an instance `id` and won't enable new instances. See allowed [Pi arguments](../internal/daemon/backend/pi/args.go) and [Antigravity CLI arguments](../internal/daemon/backend/agy/args.go) (`--disable-telemetry`, `--sandbox`). To append two options to an instance named `pi`:

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

### mogu options

| Option | Purpose |
| --- | --- |
| `--url` | WebSocket address, overriding `MOGU_URL`. Without either, interactive mode tries the last host, using local discovery on first launch |
| `--token` | Device credential for an explicit address. Overrides `MOGU_TOKEN`, then the saved credential for the exact address. Neither override is saved |
| `--cwd DIR` | Startup directory on the service host. Defaults to the current directory locally. Remote connections prefer a registered project containing the client's current directory, otherwise the host default |
| `--continue`, `-c` | Open the latest session matching the actual working directory exactly. Mutually exclusive with `--session` |
| `--session FILE` | Open a Pi session by file path on the host. Use `/resume` for other history |
| `--check` | Verify connectivity and protocol, then exit. Doesn't restore the last host or start follow connections |
| `--version` | Show client and protocol versions. Use `/setting connection` to compare service and client versions in the UI |

If automatic reconnection to a remote host fails, Mogu warns and tries local discovery without replacing the remembered target. With `--session` or `--continue`, it fails instead to avoid opening a session on the wrong machine.

### Environment variables

| Variable | Purpose |
| --- | --- |
| `MOGU_STATE_DIR` | State directory for `mogud` and `mogu` on their respective machines, default `~/.config/mogu` |
| `MOGU_URL` | Explicit terminal connection address |
| `MOGU_TOKEN` | Service: private local connection credential. Terminal: paired device credential for an explicit address. **Don't mix these up** |
| `PI_BIN`, `PI_CODING_AGENT_DIR`, `CODEX_HOME` | Pi command name or trusted absolute path, then Pi and Codex native directories. Instance `bin` and `root` take precedence |
| `GEMINI_API_KEY` | Non-interactive authentication only when Antigravity CLI asks for `gemini-api-key` |
| `EDITOR`, `VISUAL` | Editor on the terminal client machine, falling back to `vi` |

## systemd

To keep the service running after closing the terminal, install the [sample user service](../examples/systemd/mogud.service) as the regular user who owns the native data. Stop the foreground service first. These commands are for a **new install** and overwrite files with the same names:

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogu bin/mogud "$HOME/.local/bin/"
install -m 0644 examples/systemd/mogud.service "$HOME/.config/systemd/user/"
```

The example runs in the home directory and sets `--listen 127.0.0.1:8765`, overriding `mogud.json`. To use listeners from the file, remove `--listen` and its value from the unit first. Serving embedded Web depends on the installed binary. User services don't read your interactive shell settings. Check `PATH` and native directories, or set absolute `bin` and `root` paths. Keep credentials out of the unit.

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
"$HOME/.local/bin/mogu" --check
```

Use `systemctl --user enable mogud.service` to start at login and `systemctl --user disable --now mogud.service` to stop and disable it. Inspect logs locally with `journalctl --user -u mogud.service`. Redact sensitive data before sharing.

## State directory and security

The state directory must belong to the current user, have mode `0700`, and not be a symlink. **Run only one service per directory.** Don't edit runtime files or publish credentials, pairing hashes, raw logs, or project data.

<details>
<summary>Files to protect and files managed by Mogu</summary>

| File | Purpose |
| --- | --- |
| `mogud.json`, `mogud.json.lock` | Service configuration and write lock |
| `daemon.json`, `daemon.sock`, `daemon.lock`, `token` | Local discovery, private connection, single-service lock, and local credential. The discovery record also contains secrets |
| `paired-devices.json` | Paired devices and authentication hashes. Protect like a private key |
| `sessions/index.sqlite` and neighboring files | Session identities, metadata, receipts, and backups. No conversation bodies |
| `projects.json`, `projects.json.lock`, `worktrees/` | Saved projects, write lock, and created worktrees. Worktrees may contain uncommitted changes |
| `backend-tools.json`, `plugin-usage.json` | Disabled tools per instance and quota source preferences |
| `plugins/`, `plugins/config.json`, `plugin-data/` | Plugin code, private configuration, and state |
| `context-v1.json`, `cache/` | Recent Codex context usage saved on normal shutdown and Pi quota caches |
| Client `tui.json`, `tui.json.lock`, `daemon-tokens.json` | Terminal preferences, write lock, and device credentials keyed by address. Credential file mode `0600` |

Browser credentials are scoped to the page origin in `localStorage`. If unavailable, the browser warns and falls back to the tab's `sessionStorage`. An untrusted page could steal input. An encrypted connection doesn't make a page trustworthy.

</details>

## Backup and restore

**Backing up Mogu alone won't restore conversations.** Mogu owns the index and receipts; native tools own the conversation bodies. Back up both offline at the same point in time.

1. Save unsent drafts separately, wait for tasks to finish, record pending operation IDs, and stop `mogud`. Confirm all backend processes have exited and standalone CLIs aren't writing either.
2. Preserve permissions and back up the entire state directory and all native directories ([default locations](#mogud-init), or actual `root` overrides). Keep SQLite sidecars such as `-wal` and `-shm`. Never copy just the live database. Protect backups like credentials.
3. **Inspect a copy offline first.** Extract to a separate private directory (`0700`), keeping the original intact. To restore a standalone pre-upgrade snapshot, use it as `sessions/index.sqlite` (`0600`). Don't mix in another database's journals or temporary `.backup-v*` files. Starting `mogud` normally updates the index; it isn't a read-only check.
4. **Check instance and storage identity.** Use matching program and data versions. Native paths affect session identity. Codex also checks the device number and inode. Even recreating a directory at the old path may not allow writes under the original IDs. Don't force an old index to point at different history.
5. **Review access before reconnecting.** An old backup can restore revoked devices and old [trust rules](#approvals-and-trust). Check listeners and pairing exemptions. With the network isolated, start one service, review `mogud pair list`, and [revoke retired devices again](#private-network). Verify session IDs, conversation bodies, and receipts before restoring access or sending messages.

**Older indexes may be rebuilt automatically.** For readable v1–v13 indexes, Mogu saves a consistent snapshot including committed WAL data to `sessions/backup-v<ver>-*.sqlite`, then builds an empty schema 14 index. Rediscovering history **doesn't restore** old logical IDs, aliases, archive flags, preferences, parent links, or the deduplication and receipt ledger. Backup failure stops startup.

A corrupt, unrecognized, or newer index, or a missing database with remaining backups or journals, prevents startup. Preserve everything. Don't delete the database or logs or downgrade in place. To disable a backend, set `"enabled": false` and restart instead.

## Upgrade, rollback, and uninstall

- **Upgrade:** Read the [changelog](../CHANGELOG.md), note the current version, keep old binaries and Web assets, and [stop writes and back up](#backup-and-restore). Build and replace `mogud`, `mogu`, and Web from the same revision. Run `mogud doctor`, start one service, run `mogu --check`, and separately review history and pending operations.
- **Roll back:** Stop the new service and save the current data separately. Follow the [restore steps](#backup-and-restore) with matching old binaries, Web files, state, and native snapshots. Snapshots exclude work done after the backup.
- **Uninstall:** Revoke retired devices first, then stop the service. For systemd, disable and remove the user unit and run `systemctl --user daemon-reload`. Remove the installed binaries and Web files. You don't need to delete native history or the index.

## Compatibility

Tested on Linux; browser tests use Chrome/Chromium. Clients and the service must use the same protocol version (currently `16`); see `mogu --version`. Old seven-digit PINs no longer work. Already paired devices don't need to pair again after upgrading. [Build requirements](../README.en.md#build-and-run) · [Test coverage](testing.md#pty-and-multi-backend-checks)

## Known limitations

Simulated and offline checks don't guarantee real account access, model availability, or a fixed CLI version range. The Lua API is experimental; status bar plugin slots aren't implemented. Pi quota APIs may change. Noise transport hasn't had an independent audit. Use SSH or a trusted HTTPS/WSS proxy across untrusted networks.
