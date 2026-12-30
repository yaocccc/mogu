# Mogu configuration

[Home](../README.en.md) · [User guide](guide.md) · [Web and mobile](../web/README.md#use) · [简体中文](configuration.zh-CN.md)

[Backends](#choosing-backends) · [Pair a phone](#pairing-and-remote-access) · [Troubleshooting](#troubleshooting) · [CLI](#command-line-and-environment) · [Run at login](#systemd) · [Backup and upgrades](#backup-and-restore)

## Where and when settings apply

The default directory is `~/.config/mogu/`. **`mogud.json` lives on the service host, `tui.json` on the terminal machine, and Web preferences in the browser.** With multiple hosts, shared settings and `/reload` in the terminal target the [current chat host](guide.md#starting-and-connecting). Check the hostname before saving.

| Change | Where | Scope and timing |
| --- | --- | --- |
| Language, theme | `/setting appearance` or Web Settings → Appearance | This client, on save |
| Terminal keys | [`tui.json`](#tuijson) | Local, reopen `mogu` |
| [Backends](#choosing-backends), [listeners](#private-network), pairing exemptions, idle timeouts, plugin proxy | [`mogud.json`](#mogudjson) | All clients, restart `mogud` |
| [Subagents](#subagent-profiles), [backend tools](#backend-tools) | Settings → Subagents / Backend tools | Shared, next session process startup |
| [Quota](#plan-usage-and-accounts), [plugin switches](plugins.md#install-and-enable) | Settings → Plan quota / Plugins | Shared, on save |
| [Approval trust](#approvals-and-trust) | `mogud.json` | Reread for each new approval |
| [Telegram notifications](notifications.md#setup) | `plugins/config.json` | Enable the plugin, then [reload](plugins.md#reload) |

Run commands from the repository root. Omit `bin/` for programs on your `PATH`. **Merge the example fields into existing files rather than replacing them.**

## Choosing backends

Sign in to each native tool as the service user and check it can reply independently. For Codex or Antigravity CLI alone, select it explicitly. You don't need Pi.

### mogud init

Run `bin/mogud init` for an interactive setup, or specify the tool:

| Tool | Command | Default native directory |
| --- | --- | --- |
| Codex | `bin/mogud init --backend codex` | `CODEX_HOME` or `~/.codex`, must already exist |
| Pi | `bin/mogud init --backend pi` | `PI_CODING_AGENT_DIR` or `~/.pi/agent` |
| Antigravity CLI | `bin/mogud init --backend agy` | `~/.gemini/antigravity-cli`, not the desktop app's `~/.gemini/antigravity` |

`init` only creates `mogud.json`. It never overwrites it. For an existing file, preview the entries and merge the ones you need into `backends`:

```sh
bin/mogud init --backend codex,pi --dry-run
```

`--dry-run` writes nothing and previews Pi if no tool is specified. Use `init --state-dir DIR` or `doctor --state-dir DIR` for a custom directory.

- **Explicit `backends`:** Only listed instances with `enabled` set to `true` run. `[]` disables all and fails `doctor`.
- **Omitted `backends`:** Pi is enabled. Startup also discovers Codex and Antigravity CLI if their programs and directories are available and ownership checks pass. Authenticated clients can browse their history. `--auto-backends=false` disables extra discovery, keeping Pi.

### mogud doctor

1. Run `bin/mogud doctor` on the host. Look for `available` on each required backend. It checks permissions, listener syntax, executables, storage, and enabled plugins' files, configuration, and Lua syntax offline. It doesn't inspect running flags or verify sign-in. For scripts, use `--json`: exit `0` passes, `1` indicates a problem.
2. Start or restart `bin/mogud`. Run `bin/mogu --check` in another terminal to verify connectivity and protocol compatibility. **Send a message to test the model.**

## mogud.json

Enable only Codex and require even local Web clients to pair:

```json
{
  "backends": [{"id": "codex", "driver": "codex", "enabled": true}],
  "localWebAutoConnect": false
}
```

The optional file must be owned by the service user, at most 64 KiB, not a symlink or writable by group or others. Use `0600`. No comments, duplicate keys, or `null`. Unknown keys, including the old `defaultBackend`, are ignored.

While running, use `flock mogud.json.lock vi mogud.json` in the state directory to avoid concurrent UI writes. Run `mogud doctor` afterwards. Startup flags take precedence.

**After manual edits**, `/reload` or `SIGHUP` applies only `plugins`, plugin configuration and code, `planUsage`, and `handoff.maxBytes`. A failed plugin may keep its old version. Check the [reload result](plugins.md#reload). Trust rules are reread for approvals. For anything else, including `delegates`, wait for tasks to finish and restart.

| Field | Defaults and limits |
| --- | --- |
| `backends` | Each entry uses a unique `id`, `driver` (`pi`, `codex`, `agy`), and `enabled`. [Automatic discovery if omitted](#mogud-init) |
| `listen`, `localWebAutoConnect` | Loopback only, embedded Web skips pairing (`true`). See [access scope](#pairing-and-remote-access) |
| `idleTimeout` | Release processes after `"2h"` idle, preserving history. `"0"` disables all automatic release |
| `maxIdleInstances`, `minIdleDuration` | Above `20` idle processes, release those idle for at least `"1h"`. A count of `0` disables only the count limit. The minimum doesn't extend the timeout |
| `handoff.maxBytes` | [Handoffs](guide.md#hand-off-to-another-backend) default to 32 KiB. Example: `{"handoff":{"maxBytes":65536}}`. Integer `1`–`16777216`, still subject to message limits |
| `delegates`, `planUsage` | No [subagent profiles](#subagent-profiles) by default. [Quota tracking](#plan-usage-and-accounts) defaults to `false` |
| `plugins` | Empty by default. Up to 16 distinct case-sensitive [Lua plugin](plugins.md) IDs. Use `tgNotify`, not a `notify` field |
| `pluginHttpProxy` | Plugin HTTP only. Direct by default, ignores system proxies. Specify host and port, no credentials, path, or query. [Proxy format and limits](notifications.md#proxy) |
| `trustAll`, `trustedDirectories`, `backendTrust` | No automatic approvals by default. See [trust scope](#approvals-and-trust) |

<a id="multi-instance-short-identifiers-and-svg-attribution"></a>

### Two accounts for one tool

Sign in separately and give each instance its own absolute path:

```json
{
  "backends": [
    {"id": "codex-work", "driver": "codex", "name": "Work", "short": "C1", "root": "/home/alice/.codex-work", "enabled": true},
    {"id": "codex-home", "driver": "codex", "name": "Home", "short": "C2", "root": "/home/alice/.codex-home", "enabled": true}
  ]
}
```

- **Rename with `name`, not `id`.** Changing the ID doesn't move sessions and may leave history read-only. Restore the original ID and `root` after accidental edits, then restart. [Copying directories may not restore identity](#backup-and-restore).
- `root` is the native directory. Use a command on `PATH` or a trusted absolute path for `bin`. Don't let projects or pages supply either, or put credentials here.
- `short` changes only terminal session and quota labels. Use 1–3 columns, at most 16 bytes, without whitespace, control, or invisible formatting characters. [Web icon credits: Pi and Lobe Icons](../web/public/THIRD_PARTY_NOTICES.txt)

### Approvals and trust

The default is one manual approval. After a successful approval with Trust this session, supported pending and future requests in that session are approved for all clients until `mogud` restarts. Nothing is written to configuration.

Persistent rules apply in order. **A later rule can't undo an earlier grant.**

1. `trustAll: true` covers Codex and Antigravity CLI in all directories for all clients.
2. `trustedDirectories` matches exact canonical absolute session paths, not subdirectories or symlink aliases. **It selects sessions, not the files a command can access.**
3. If neither matches, check the same rules under `backendTrust.codex` or `backendTrust.agy` by tool type, not instance ID.

Rules don't cover Pi, ambiguous permission choices, Codex MCP `ask_question` approvals, or [questionnaire answers](guide.md#questionnaires-and-dialogs). Mogu sends only one-time approvals. Removing a rule doesn't revoke past approvals or clear session trust.

## tui.json

Change language with `/setting appearance`. For custom keys, edit `tui.json` on the terminal machine, reopen `mogu`, and check `/help`. This binds `F3` to sidebar focus and `F4` to fork:

```json
{
  "language": "zh",
  "keybindings": {"mogu.sidebar.focus": "f3", "app.session.fork": "f4"}
}
```

| Field | Values |
| --- | --- |
| `language` | `"zh"`, `"en"`. Defaults to Chinese if the first nonempty `LC_ALL`, `LC_MESSAGES`, or `LANG` starts with `zh` |
| `theme` | `"gradient-classic"` by default, `"random"` picks at startup |
| `messageStyle` | `"style1"` border, `"style2"` tint (default), `"style3"` left marker and bubbles |
| `linkClick` | `"open"` locally (default) or `"copy"` |
| `keybindings` | [Action name](../internal/tui/config/defaults.json) mapped to a key, array of keys, or `[]` to unbind |
| `hiddenPluginSidebar` | Hidden card IDs, e.g. `["todo.tasks"]`. Default `[]` |

The client manages connections, grouping, and model preferences. Credentials live separately. If startup fails after edits, revert them and check JSON, theme names, and key syntax.

## Pairing and remote access

**Pair only trusted devices. They can run tools with the service user's permissions.** Keep invitations, QR codes, PINs, and verification codes private.

| Device | Connection |
| --- | --- |
| Local terminal | Same user and state directory: `bin/mogu` uses private `daemon.sock`, no pairing |
| Local browser | Open the printed URL. Loopback skips pairing by default, so other local users or port-forwarding users may have access. On shared hosts, set `"localWebAutoConnect": false`, restart, and pair from step 2 |
| Phone or computer on a trusted LAN | [Private network](#private-network). The phone's `127.0.0.1` isn't your computer |
| Untrusted network | [SSH tunnel](#ssh-tunnel) or trusted HTTPS/WSS proxy. Don't expose the port publicly |

### Private network

1. Put the computer's actual private IPv4 address in `mogud.json`, check configuration, and restart. Example:

   ```json
   {"listen": ["192.168.1.20:8765"]}
   ```

2. In another terminal on the host, run `bin/mogud --pair`. It shares the first private address, otherwise loopback.
3. **Embedded Web:** Scan with the phone camera or open the link. **Go-only build:** The QR code is a WebSocket URL, not a page. Scan, paste, or enter the address and PIN in [standalone Web or Android](../web/README.md#pair-a-browser). **Terminal:** Add daemon requires an existing local or authorized connection. Otherwise use Web or SSH into the host and run `mogu` there.
4. **Press `y` on the host only if both six-digit codes match.** Reject with `n`. Close the pairing window with `Esc` or `Ctrl+C`. Reopen if expired.

**Revoke on the host. Removing a client entry doesn't revoke access.** Look up the device ID and substitute it for `DEVICE_ID`:

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

<details>
<summary>Listeners and pairing exemptions</summary>

- `listen` accepts an array or comma-separated string. Omitted or private-only lists retain `127.0.0.1:8765` and `[::1]:8765` when available. Specifying loopback or using `--listen` limits binding to listed addresses.
- Up to 8 explicit addresses: loopback, `localhost`, or private IPv4 (`10/8`, `172.16/12`, `192.168/16`). No `0.0.0.0`, `::`, public IPs, or other hostnames. Port `0` picks a random port. Any explicit bind failure prevents startup.
- Prefixing a private address with `trust@` lets **anyone reaching that listener** use embedded Web without pairing, including via TCP forwarding. The receiving listener matters, not source IP or forwarding headers. Don't mix modes on one address. Exemptions use memory-only credentials, register no device, and don't affect standalone Web, terminal, or tool approvals.
- [Noise encryption](protocol.md#transport-encryption) doesn't protect HTTP pages. `mogud` has no built-in TLS. The terminal allows `ws://` only on loopback or private IPv4. Other addresses and non-loopback connections from HTTPS pages require `wss://`.

</details>

<details>
<summary>PINs, proxies, and non-interactive pairing</summary>

- The 43-character case-sensitive PIN lasts 2 minutes. All devices share 5 attempts, not refunded on disconnect. The PIN alone doesn't grant access. Codes can't protect against an intermediary who knows the PIN.
- `bin/mogud --pair --url https://mogu.example.com/` changes only the invitation. An HTTP(S) root implies same-origin `/ws`. WS(S) preserves the path. Plaintext is limited to loopback and private IPv4. No credentials, queries, or fragments. [Standalone Web](../web/README.md#develop) accepts `#daemon=…&pin=…`.
- With redirected I/O, `Link:` is the native link and `WebUI:` the optional page. Approve with the matching code and a newline. Over a private connection, `mogud pair` supports `open`, `status`, `approve CODE`, `cancel`, `list`, and `revoke ID`. Place `--state-dir DIR` after the subcommand and before positional arguments.

</details>

### SSH tunnel

Bind only to loopback remotely. Run this locally and keep it open:

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

The ports differ, so embedded Web won't auto-connect. Generate an invitation **on the remote host**, compare codes, and approve:

- Browser: `bin/mogud --pair --url http://127.0.0.1:18765/`. Open the link locally.
- Already connected local terminal client: `bin/mogud --pair --url ws://127.0.0.1:18765/ws`. Pair with Add daemon. Check locally with `bin/mogu --url ws://127.0.0.1:18765/ws --check`.

### EasyTier TUN-less mobile

Forward TCP on the phone from `127.0.0.1:8765` to the host's private listener, e.g. `10.147.83.2:8765`. On the host, share embedded Web with `bin/mogud --pair --url http://127.0.0.1:8765/`.

### Follow on startup

Enable `★` in the host menu with `⋯` or `→`. It tracks active and pending sessions, not transcripts. Remote hosts require persistent pairing. Terminal and Web save preferences separately. Removing the last terminal bookmark clears local credentials, aliases, and follow preferences without revoking the device.

## Troubleshooting

| Symptom | Check first |
| --- | --- |
| `init` can't write | Existing file, directory ownership and `0700` mode, symlinks, hard-link support |
| `doctor` says `unavailable` | Service user's `PATH`, native directories, and permissions, especially under systemd |
| `mogu --check` fails or UI connects to the wrong host | Service running, same local user and state directory, `--url` and `MOGU_URL`. Without an address, checks run locally but the UI may restore the last host |
| Missing model | Check `enabled` and sign-in. Reopen `/model`. Pi only previews local configuration before startup. Antigravity CLI needs `agy models` (6-second draft timeout) |
| Missing Web page or pairing failure | `go install` doesn't embed Web. Check address, port, page scheme, and PIN expiry |
| Edits have no effect | Check host, flag overrides, and [when settings apply](#where-and-when-settings-apply). [Plugins](plugins.md#troubleshooting) · [Notifications](notifications.md#troubleshooting) |
| Missing history | Check All projects and Archived in `/resume`, host, native directories, and instance ID. Don't delete the index to rescan |
| Unknown delivery or blocked writes | [Check the original receipt](#recovery). Don't resend |
| Index error | Stop writes, preserve the database and backups, and follow [recovery steps](#backup-and-restore) |

### Recovery

**Timeout doesn't mean non-delivery.** [Check receipts and history](guide.md#sending-messages). Custom clients should [query](protocol.md#routed-submissions) the original `operationId`. Don't retry with a different ID. After a crash, verify the old process exited. A PID alone isn't enough.

Once idle and the original process has exited, the service tries to reconcile native records. Insufficient evidence or unsupported backends may leave `reconciliation_required`. Don't clear it manually. [Delivery ledger](architecture.md#session-model-and-delivery-ledger)

Pi lists may skip lines over 64 MiB. Strict reads allow 256 MiB per JSONL record; recovery checks allow 512 MiB per file. `invalid Pi stdout frame` means invalid output (272 MiB per line), not necessarily a corrupt file. Oversized `get_entries` may interrupt full refreshes. Don't truncate or append to incomplete history. Start a new session with a summary if needed.

## More settings

### Subagent profiles

In `/setting delegates`, add a profile, name it, describe its purpose, select an instance and model, and save. In the terminal description field, `Enter` inserts a newline and `Ctrl+S` finishes editing. **You still need to save.** The description guides the parent's choice, not the child's prompt.

[Try it](guide.md#subagents) in a new Pi or Codex session. Deleting a profile doesn't delete sessions. After manual edits, the UI refuses to overwrite changes until restart.

```json
{
  "delegates": {
    "review": {"backend": "codex", "model": "gpt-5.4", "description": "Review changes for regressions"}
  }
}
```

Use an enabled instance ID for `backend` and a unique model ID or `provider/model` for `model`. `description` is required, `thinking` optional. Names use 1–128 ASCII letters, digits, or `._-`, start with a letter or digit, and can't differ only by case.

### Backend tools

Use `/setting backend-tools` to disable tools per instance. **Filtering isn't permission isolation.**

- Pi: Select a suggestion or enter an exact name such as `mcp__mogu__ask_question`. Case-sensitive, no wildcards. Re-enabling doesn't override native arguments.
- Codex: `web_search`, `update_plan`, `request_user_input`, `view_image`, `shell_tool`. The last controls `exec_command` and `write_stdin`.

### Antigravity CLI tool switches

1. Select a suggestion or enter the exact `toolCall.name` received by `PreToolUse`. Case-sensitive, no wildcards. Switches only save preferences.
2. Verify the service can find a trusted `python3` on `PATH`. Review the [hook template](../internal/daemon/backend/agy/hooks.json), choose Install hook, and confirm the host and path. The default is `~/.gemini/config/hooks.json`, or `config/hooks.json` under the parent of a custom `root`. Instances using one file share the hook.
3. New processes receive `MOGU_AGY_DISABLED_TOOLS` without a service restart. Uninstall requires separate confirmation, removes only the matching `mogu-tools` entry, and retains preferences.

Replacement creates a `hooks.json.mogu-*.bak` backup (`0600`). Avoid concurrent edits. Name conflicts, untrusted paths, symlinks, invalid or duplicate-key JSON, and files over 1 MiB are rejected. **The model still sees tools. Missing, failed, or timed-out hooks may allow calls.**

### Plan usage and accounts

Enable tracking per service in `/setting quota` or Web Settings → Plan quota. It's off by default. Opening settings doesn't query usage. Once enabled, polling runs about every minute even without clients. Switching off doesn't prevent `usage.plans` subscriptions. **Use `--no-plan-usage` to block all quota queries.** Settings become read-only and quota credentials and caches aren't read.

- Pi uses existing OAuth access directly at `chatgpt.com` and `api.anthropic.com` without proxies or token refresh. Failures may use a 24-hour cache.
- Codex uses read-only App Server `account/rateLimits/read`. Antigravity CLI uses `agy usage --json`, requiring the default directory and a signed-in account, not just `GEMINI_API_KEY`. Neither caches to disk in Mogu.
- `accounts.list` is independent of quota and reads Pi `auth.json` or Codex `account/read` only with subscribers. Antigravity CLI doesn't provide it. Authenticated clients may see names and emails, not keys, tokens, account IDs, or paths.

## Command line and environment

See `bin/mogud --help` and `bin/mogu --help` for all options. Both accept `--version`.

### mogud options

- `--state-dir DIR` sets the state directory. `--cwd DIR` sets the default project directory (otherwise the launch directory). `--listen` replaces all listeners without adding loopback.
- Repeat `--backend-bin ID=VALUE` or `--backend-root ID=VALUE` to override an enabled instance's executable or absolute directory. Each `--backend-arg ID=VALUE` adds one argument or value. See allowed [Pi](../internal/daemon/backend/pi/args.go) and [Antigravity CLI](../internal/daemon/backend/agy/args.go) arguments.
- `--idle-timeout` overrides the idle limit. `--pair` pairs with a running service. `--url` changes only the invitation address.

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

### mogu options

- `--url` overrides `MOGU_URL`. Explicit addresses use `--token`, then `MOGU_TOKEN`, then credentials saved for the exact address. The first two aren't persisted.
- `--cwd DIR` selects a directory on the host. The local default is the current directory. Remote connections try a project containing the client's current directory, then the service default.
- `--continue` (`-c`) requires an exact directory match. `--session FILE` opens a Pi session by host file path. They're mutually exclusive. Failed remote restoration normally warns and tries locally; either flag makes it fail instead.
- `--check` checks connectivity and protocol only, without restoring the last host or starting follow connections.

### Environment variables

| Variable | Purpose |
| --- | --- |
| `MOGU_STATE_DIR` | Each side's state directory. Service `--state-dir` takes precedence |
| `MOGU_TOKEN` | Private local credential on the service, pairing credential for an explicit terminal address. **Don't interchange them or put secrets on the command line** |
| `PI_BIN`, `PI_CODING_AGENT_DIR`, `CODEX_HOME` | Pi executable, Pi and Codex native directories. Instance `bin` and `root` take precedence |
| `GEMINI_API_KEY` | Non-interactive authentication only when Antigravity CLI requires `gemini-api-key` |
| `EDITOR`, `VISUAL` | Local editors tried in order, then `vi` |

## systemd

Stop the foreground service. Install the [user unit](../examples/systemd/mogud.service) as the regular user who owns the native data. These commands **overwrite files with the same names**:

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogu bin/mogud "$HOME/.local/bin/"
install -m 0644 examples/systemd/mogud.service "$HOME/.config/systemd/user/"
```

The example runs in the home directory with `--listen 127.0.0.1:8765`. Remove that flag and value to use file settings. User services don't load interactive shell settings. Check `PATH` and native directories. Don't put credentials in the unit.

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
"$HOME/.local/bin/mogu" --check
```

Use `systemctl --user enable mogud.service` for startup at login, `systemctl --user disable --now mogud.service` to stop and disable, and `journalctl --user -u mogud.service` for logs. Redact before sharing.

## State directory and security

The current user must own this directory. Use `0700`, never a symlink. **Run one service per directory.** Don't edit runtime files or publish credentials, authentication hashes, logs, or project data.

| File | Contents |
| --- | --- |
| `daemon.json`, `daemon.sock`, `daemon.lock`, `token` | Local discovery, private connection, instance lock, and credentials. Discovery also contains secrets |
| `paired-devices.json`, client `daemon-tokens.json` | Paired devices and authentication hashes on the host, credentials on the client (`0600`) |
| `sessions/index.sqlite` and adjacent files | Session identity, metadata, receipts, and backups, not transcripts |
| `projects.json`, `worktrees/` | Projects and checkouts, possibly uncommitted code |
| `backend-tools.json`, `plugin-usage.json` | Disabled tools and quota source preferences |
| `plugins/`, `plugins/config.json`, `plugin-data/` | Code, private configuration, and state |
| `context-v1.json`, `cache/` | Recent Codex context usage and Pi quota cache |

[Browser credentials](../web/README.md#pair-a-browser) are stored by origin. An encrypted connection can't replace a trusted page.

## Backup and restore

**Backing up Mogu alone won't restore conversations.** Mogu owns the index and receipts. Native tools own transcripts.

1. **Stop writes.** Save drafts separately, let tasks finish, note pending operation IDs, and stop `mogud`. Verify backend processes exited and independent CLIs stopped writing.
2. **Back up both** the entire state directory and [native directories](#mogud-init) together, honoring `root` overrides. Preserve permissions and SQLite `-wal`, `-shm`, and related files. Protect backups like credentials.
3. **Inspect a copy offline.** Extract into a separate directory (`0700`), keeping originals. Restore a standalone pre-upgrade snapshot as `sessions/index.sqlite` (`0600`), without unrelated logs or temporary `.backup-v*` files. Starting the service writes to the index.
4. **Check identity.** Match binaries, instances, and native directories. Paths affect identity. Codex also checks device number and inode. Recreating the same path may not allow writes under old IDs. Don't force an index onto different history.
5. **Review access.** Old backups may restore revoked devices and old [approval trust](#approvals-and-trust). Check listeners and pairing exemptions. Start one service under network isolation, check `mogud pair list`, and [revoke retired devices again](#private-network). Verify session IDs, transcripts, and receipts before reopening access or sending.

For readable v1–v13 indexes, Mogu saves a consistent snapshot including committed WAL data in `sessions/backup-v<ver>-*.sqlite`, then creates an empty schema 14 index. Rediscovery **doesn't restore** old logical IDs, aliases, archive status, preferences, parent links, or the deduplication ledger.

Startup stops if the backup fails, the index is damaged, unrecognized, or too new, or the database is missing but backups and logs remain. Preserve the files. Don't delete the database or logs or downgrade in place.

## Upgrade, rollback, and uninstall

- **Upgrade:** Read the [changelog](../CHANGELOG.md), retain old binaries and Web files, then [stop writes and back up](#backup-and-restore). Replace `mogud`, `mogu`, and Web together from one version. Run `mogud doctor`, start one service, run `mogu --check`, and verify history and pending operations separately.
- **Roll back:** Stop the new service, save current data separately, and restore matching old binaries, Web files, state, and native snapshots. Snapshots exclude later work.
- **Uninstall:** Revoke retired devices and stop the service. Disable and remove the systemd user unit, then run `systemctl --user daemon-reload`. Remove binaries and Web files, not history or indexes.

## Compatibility

Tested on Linux and Chrome/Chromium. Protocol versions must match (currently `16`). Check `mogu --version`. Old 7-digit PINs no longer work; paired devices don't need to pair again.

## Known limitations

Offline checks can't verify real accounts or models. The Lua API is experimental; status bar plugin slots aren't implemented. Pi quota endpoints may change. Noise hasn't been independently audited. Use SSH or trusted HTTPS/WSS on untrusted networks.
