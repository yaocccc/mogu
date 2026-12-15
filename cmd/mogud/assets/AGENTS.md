# Mogu state directory

This is the Mogu state directory (default `~/.config/mogu`, or `MOGU_STATE_DIR` / `--state-dir`). mogud creates this file at startup whenever it is missing and never overwrites it: edit it freely; if you delete it, the next start restores the default. It guides coding agents that help the user configure Mogu or build add-ons. The full reference is the Mogu user guide (`docs/guide.md` in <https://github.com/yaocccc/mogu>); prefer the guide of the installed version (`mogud --version`) when it disagrees with this file.

## Rules

- Never print, copy, log or commit secrets: `token`, `daemon.json`, `paired-devices.json`, `daemon-tokens.json`, `plugins/config.json` (and any leftover `plugins/tgNotify.json`) and Pi/Codex logins.
- Keep the directory mode `0700` and not a symlink; keep secret files `0600`.
- Do not edit daemon-owned state: `daemon.json`, `daemon.lock`, `daemon.sock`, `token`, `paired-devices.json`, `sessions/`, `projects.json*`, `dashboard/`, `plugin-data/`, `cache/`, `context-v1.json`, `daemon-tokens.json`. Use the Mogu clients or protocol instead.
- Pi and Codex sessions, settings and logins belong to those backends, not to this directory.
- Preserve unrelated keys and user edits. Treat the examples below as snippets, not replacement files.

## Editable configuration

### `mogud.json` (daemon, read at startup)

Optional. Must be a regular file owned by the daemon user (prefer `0600`), at most 64 KiB, strict JSON: unknown or duplicate keys and `null` are rejected. Command-line flags take precedence.

```json
{
  "listen": ["127.0.0.1:8765"],
  "backends": [
    {"id": "pi", "driver": "pi", "enabled": true}
  ],
  "defaultBackend": "pi"
}
```

List only the backends the user wants; an entry without `"enabled": true` is disabled. Other keys: `publicUrl`, `webUrl`, `handoff.maxBytes`, `plugins` (see Lua plugins), `trustedDirectories`, `trustAll`. `trustAll` and `trustedDirectories` auto-approve Codex requests; never enable them unless the user explicitly asks and understands the risk. While a client may be saving trust, edit with `flock mogud.json.lock $EDITOR mogud.json` on Linux.

Restart mogud for startup settings such as `listen` or `backends`. Trust settings are reread for each new approval. `plugins` and `handoff.maxBytes` apply without a restart via `/reload` (see below). A startup error names the bad key or file; fix it rather than deleting state.

### `tui.json` (terminal client)

Client-only preferences: `theme`, `sidebarPosition`, `dashboard`, `dashboardWelcome`, `language`, `linkClick`, `messageStyle`, `keybindings`. Most are also editable with `/setting`. Restart `mogu` after editing by hand.

```json
{
  "language": "en",
  "keybindings": {"app.session.new": "ctrl+n", "app.thinking.toggle": []}
}
```

Validate JSON without printing its contents (keep secrets out of output):

```sh
python3 -c 'import json,sys; json.load(open(sys.argv[1]))' mogud.json && echo ok
```

Use the same command for `tui.json`.

## Lua plugins (trial)

mogud can run small Lua plugins that react to turn events, add slash commands (such as `/failed` or `/todo`), save per-plugin state, show Dashboard cards and meters, and provide text and button rows in the Dashboard and sidebar in the TUI and Web clients. Configuration stays JSON; Lua is only plugin code. If the installed version's guide differs from this section, follow the guide. Use only the API below; do not invent others.

Plugins are trusted local code running inside mogud, not a sandbox. They get no filesystem, shell, environment, `require` or timers, and no network except `mogu.http.post` (see below). Events carry only metadata, never prompts, replies or credentials, unless a plugin subscribes with `{ payload = true }` (see below). A plugin can read every value in its own `plugins/config.json` group, including credentials, and can send them and subscribed event content to any public HTTPS address, so read a plugin's source before enabling it; there is no per-ID permission. Plugins do receive command arguments, so tell users not to type secrets there. A command's result goes only to the client that ran it; cards are shown to every client viewing the Dashboard, and sidebar items to every connected client. Never put secrets in any of them.

### Files and enabling

- Use `-- @version 1.0.0` in the leading comments to report the version without running the plugin. Keep the returned table's `version` consistent. Use up to 48 ASCII letters, digits or `. + _ -`, starting with a digit.
- Use a leading `-- @name` for the display name, `-- @description` for the default description and `-- @descriptionZh` for Simplified Chinese. The ID stays case-sensitive.
- Source: `plugins/<id>.lua` or `plugins/<id>/init.lua` in this directory (exactly one), at most 64 KiB. Files and their directories must be owned by the daemon user, not group/world writable, and not symlinks. Create `plugins/` with mode `0700`.
- `<id>` matches `[a-z][a-zA-Z0-9_-]{0,31}` (case-sensitive, e.g. `quota`); the file name, the returned `id` and the `plugins` entry must be identical. Every card or sidebar item name matches `[a-z][a-z0-9_-]{0,31}`. Command names match `[\p{L}\p{N}_-]{1,32}`: letters (including Chinese and uppercase), digits, `_` and `-`; case-sensitive; no spaces, dots, colons or slashes.
- Nothing loads automatically. Write the file, then ask the user before enabling it. Enable by adding the ID to the `plugins` list (at most 16) in `mogud.json`, e.g. `{"plugins": ["failures"]}`; merge it into existing keys and keep any IDs already listed.
- Settings: all plugins share the private `plugins/config.json` (`0600`, owned by the daemon user, not a symlink, at most 64 KiB), grouped by plugin ID, e.g. `{"tgNotify": {"tg_token": "…", "tg_chat": "…"}, "myPlugin": {"foo": 123}}`. Each group is a JSON object; nested objects, arrays, strings, numbers and booleans are allowed, `null` and duplicate keys are not. From `setup` on, `mogu.config` is the plugin's own group as a separate table (empty without the file or group); it cannot see other groups. Edit by merging only the relevant group and keep the others; it may hold secrets, so never print it. The daemon does not interpret group contents; each plugin validates its own values, so a wrong value affects only that plugin. An invalid file (structure, JSON or permissions) makes `/reload` fail, keeps loaded plugins on their previous version and stops HTTP requests of plugins whose group can no longer be read.
- Check enabled plugins offline with `mogud doctor`. It compiles Lua without executing it. To load one changed plugin for all connected clients, choose it in `/setting plugins` and use **Reload plugin** when available. If loading fails, an existing VM keeps running.
- Apply: ask the user to type `/reload` in the TUI or Web (it reloads the mogud of the current chat for every client), or send SIGHUP to that mogud process only (`kill -HUP <pid>` after confirming the PID, e.g. with `pgrep -u "$USER" -x mogud` or the service manager), or restart mogud. A reload validates `mogud.json` but applies only the `plugins` list, enabled sources with their private configuration (such as `plugins/webhook.json`) and `handoff.maxBytes`; it does not restart Pi or reread `tui.json`. An invalid configuration leaves the current plugins running. A plugin that fails to load keeps its previous version (or stays off); startup and SIGHUP log errors, while `/reload` reports them to the caller. Neither includes raw Lua errors. Removed IDs are unloaded and their `teardown` runs. A successful reload starts a fresh VM, so state in Lua variables resets.

### API

A plugin file returns a table; `id` must equal the file's ID. A complete `plugins/failures.lua`:

```lua
local last = ""
return {
  id = "failures",
  setup = function(mogu)
    mogu.on("turn.failed", function(e) last = e.backend .. " · " .. e.logicalId end)
    mogu.command("failed", function(ctx) -- /failed [clear]
      if ctx.args == "clear" then last = "" end
      ctx:notify(last == "" and "No failed turn" or "Last failed: " .. last)
    end)
    mogu.dashboard.register("failed", {title = "Last failed turn",
      render = function() return last == "" and "None" or last end})
  end,
  teardown = function() end, -- optional
}
```

Register only inside `setup`:

- `mogu.on(event, function(e) ... end)`: one handler per event. Events: `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, `approval.required`. `e` has only `event`, `backend` and `logicalId` (strings).
- `mogu.on(event, fn, { payload = true })`: the same, but `e.payload` is also the standard v1 event with session content (see `docs/notifications.md`). Only in such a callback, while `e.payload` is present, `mogu.http.post(url, { json = table })` can queue one JSON `POST`; it returns `false` elsewhere. `url` is built by the plugin: absolute `https://`, at most 4096 bytes, no user info or fragment, public addresses only (loopback/private/link-local refused, direct connection without environment proxies). It returns only whether the request was queued: no response, retry or redirect. Disabling a plugin or changing its source or config group cancels its pending requests. Never let a plugin send credentials anywhere but their own service or write them to notices, cards or logs.
- `mogu.command(name, function(ctx) ... end)`: up to 16 per plugin; users run `/<name> [args]` in the TUI or Web, even from a new draft, e.g. `mogu.command("记录", ...)` gives `/记录 buy milk`. `/<id>.<name>` always picks this plugin. Client built-in commands win over plugin commands, and plugin commands win over Pi commands of the same name; if two plugins register the same name, users must type `/<id>.<name>`. Prefer distinctive names. `ctx.args` is the argument text (≤4096 bytes, may be empty). `ctx:notify(text)` shows a one-line notice (≤1024 bytes); `ctx:set_editor(text)` offers an unsent draft (≤8192 bytes). Both go only to the client that ran the command; nothing is ever sent to the model automatically. Clients keep an ambiguous name or a name unloaded during the current connection as a draft instead of sending it; after reconnecting, an unknown slash command may go to Pi. The legacy `/plugin:<id>.<name>` form is always reserved and never sent as a prompt.
- `mogu.state.read()` returns a fresh copy of this plugin's JSON object, initially empty. Only a command or event callback may stage a full replacement using `mogu.state.save(table)`. The callback and renderers see the new values. A successful callback and render commit the object atomically to `plugin-data/<id>.json` before publishing the view. Use string keys at the root, nested objects or dense arrays, finite numbers, booleans and UTF-8 strings. Limit the encoded data to 64 KiB and depth 32. Keep secrets out of state. Read the current object in each callback rather than caching tentative changes in globals.
- For interactive Dashboard or sidebar cards, `render` can return `{text = "fallback", actions = {{text = "Write tests", label = "Mark complete", checked = false, action = "complete", args = "1"}}}`. New clients replace the fallback text with at most 10 rows. Use single-line text (≤256 bytes), a label (≤32 bytes), optional single-line arguments (≤4096 bytes) and exactly one primary binding. A `command` names a local slash command. An `action` names a private callback registered in setup with `mogu.action(name, function(ctx) ... end)`, with the same context and name rules as commands and a separate limit of 16. Omit `checked` for a button. A value of `false` makes the whole row clickable. A value of `true` marks it checked, struck through and read-only by default. To let users reopen it, set `canUncheck = true` on the checked row and bind a reopen action. Optionally set `deleteAction = "remove"` on a checkbox row to offer a separate delete control. Register `remove` with `mogu.action` in the same plugin. It receives the row's existing `args`. Bind stable internal task IDs. If every row has a boolean `checked`, return `checklist = true` alongside `text` and `actions` for a Dashboard count. With an empty `actions` table this shows `0/0` and the fallback text.
- `mogu.dashboard.register(name, {title = "...", render = function() return "text" end})`: up to 8 cards; title ≤128 bytes, text ≤2048 bytes, plain text with newlines or the interactive form above. `render` runs after `setup` and after every handled event or command; cards update when text or actions change.
- `mogu.dashboard.meters({title = "QUOTA", render = function() return meters end})`: once per plugin, only in `setup`. Adds one Dashboard meter card; same rules as `mogu.sidebar.footer` below except up to 64 meters. An empty list hides the card; invalid results fail and keep the previous card. Each meter card and each regular card has its own entry under `/setting dashboard`. Registered titles are visible to all clients, even when the widget is empty. Keep secrets out of titles.
- `mogu.sidebar.register(name, {title = "...", render = function() return "text" end})`: up to 2 items per plugin, shown in the main sidebar below the plan and above the footer, also during a conversation and without opening the Dashboard. Names are separate from Dashboard card names. Title: one line, no tab, ≤64 bytes. Text: ≤512 bytes and at most 4 lines; return `""` to hide the item (title included). `render` runs at the same times as Dashboard cards. The text fallback and optional button rows are shared by clients of this mogud. Narrow or low terminals may clip or hide them. If any card or item renders invalid text, that whole call fails and the previous cards and items stay; keep text within the limits (the snippet below fails for notes longer than 4 lines or 512 bytes).

  ```lua
  local note = ""
  -- inside setup:
  mogu.command("note", function(ctx) note = ctx.args; ctx:notify(note == "" and "Cleared" or "Pinned") end)
  mogu.sidebar.register("note", {title = "Note", render = function() return note end})
  ```

- `mogu.usage.subscribe()` / `mogu.accounts.subscribe()`: only in `setup`; declare that the plugin needs plan usage or account metadata. While the plugin is enabled the daemon keeps that data fresh, even without clients. `mogu.usage.plans()` returns `{instanceId, provider, item, label, short?, remainingPercent?, resetAt?, windowMinutes?, credits?, unlimitedCredits?}` items (`item` a stable per-provider key, `remainingPercent` absent when unknown, `resetAt` Unix ms, `windowMinutes` the reported window length, 10080 for a week; every window and every credit balance is its own item), minus the usage sources the user turned off for this plugin in `/setting` → Plugins; `mogu.accounts.list()` returns `{instanceId, driver, provider, type, username?}` items. Both read a local snapshot, return a new table each call, and return an empty table without the matching subscription. Account items may contain usernames or emails; no credentials or session data. A standalone `-- @usage` line in the leading header comments lets users configure the plugin's usage sources while it is off; it does not subscribe, so still call `mogu.usage.subscribe()` in `setup`.
- `mogu.sidebar.footer({title = "QUOTA", render = function() return meters end, details = function() return rows end})`: once per plugin, only in `setup`. Fills the sidebar footer and its hover detail in the TUI and Web (see `examples/plugins/quota.lua`). `render` gets no arguments; read data yourself, e.g. `mogu.usage.plans()` after `mogu.usage.subscribe()`. Return a list of at most 8 meters `{label = ..., short = ..., percent = 0..100, tone = "" | "warning" | "danger", resetAt = ...}` in display order (`short`, `tone`, `resetAt` optional). Title and `titleZh` (optional) ≤64 bytes, labels ≤128, short names ≤16, all one line. `render` runs after `setup`, events, commands and changes of subscribed snapshots (right after `/reload` from cached values). Optional `details` returns up to 64 hover-only text rows `{label = ..., value = ..., tone = ..., resetAt = ...}` (`label` ≤128, `value` ≤64 bytes, one line; `tone`, `resetAt` optional as for meters); with no meters but some details the footer shows only a neutral entry. No meters and no details hide the footer; invalid results fail and keep the previous footer. The lowest plugin ID with a visible footer wins. Without such a plugin clients show no plan usage in the sidebar.
- `mogu.backend.subscribe({driver = "pi", key = "demo.progress", renderer = "todos"})`: in `setup` only. Defaults to the optional Pi extension-state bridge. Alternatively add `source = "tool_result", tool = "update_plan", fields = {steps = "details.plan"}` to project selected public fields of the latest successful top-level result, including from history. Lua never receives the data.
- `mogu.plan.place(function() return "floating" end)`: once per plugin, only in `setup`. The function takes no arguments and must return exactly `"floating"` (top right of the message list) or `"sidebar"`; anything else fails the call and keeps the previous state. Current Web and TUI clients treat a valid value only as "plan enabled" and always show it below the messages, right above the working line; older clients follow the value. The plugin never sees plans or session data. It applies to every client of this mogud; if several plugins set it, the lowest plugin ID wins. Without it (or after unloading) current clients do not show the plan at all; there is no built-in Todo.

Available Lua: `assert error ipairs next pairs select tonumber tostring type`, `math` (no `randomseed`), and `string.byte char len lower reverse sub upper` (no `format`, `rep` or patterns; no `table`, `os`, `io`, `print`, `load`). Each callback has a 100 ms budget; errors and timeouts are contained (the command fails or the card keeps its last text). Output must be valid UTF-8 without control characters other than newline and tab. Each plugin runs serially with a small queue; excess events are dropped.

### Example

The repository's `examples/plugins/` has ready-to-use plugins; each is independent and optional:

- `todo.lua` shares up to eight persistent tasks on this daemon. Use `/todo <text>`, then click a task on the Dashboard or sidebar to complete it. Checked tasks stay in place with a green check and dimmed, struck-through text. Click again to reopen. Use the trailing cross to remove a single task. The `TODO` heading shows the completed count out of the total. `/todo_clear done` removes only completed tasks. `/todo_clear` clears the entire list immediately. Use `/setting plugins` → **Todo** to control Dashboard and sidebar visibility separately on this client. Both default to visible. Setting `dashboard` or `sidebar` to `false` in the daemon's private `todo` group skips that registration for every client.
- `plan.lua`: projects the `update_plan` tool’s `details.plan` as `PLAN` for the current session; current clients always show it below the messages, right above the working line. It has no command: enable or disable it with the plugin setting (`/setting` → Plugins or `mogud.json`).
- `quota.lua`: shows weekly remaining quota percentages under `QUOTA` (`windowMinutes` 10080; at most 8, labeled by instance when several instances report) in the sidebar footer with hover details and reset countdowns, and the same meters (at most 64) as a Dashboard meter card. Other windows and credit balances appear only as hover detail rows, one per item. No commands. Users can turn individual reported items (e.g. `pi-claude`, `pi-fable`) off for this plugin in `/setting` → Plugins; that hides them only here, for every client.
- `devFlow.lua`: `/review [focus]`, `/debug <symptom or log>`, `/handoff [next]` fill structured prompt drafts.

Keep secrets out of tasks. To install one, copy it to `plugins/<id>.lua` only if that file does not exist yet (never replace an existing plugin), ask the user, then enable the ID as above.

## Other extensions

Keep the user's add-ons here under `add-ons/<name>/` (create it with mode `0700`). This is only an organizing convention: nothing there runs until the user wires it up as below. Never put secrets in add-on code; read them from the environment.

- **Agent tools, commands and prompts**: write a Pi extension, skill or prompt template (see Pi's documentation) and load it explicitly through mogud, which passes these options to every Pi instance:

  ```sh
  mogud -- --extension "$HOME/.config/mogu/add-ons/my-tool/index.ts"
  ```

  Adapt the path and add the option to the user's existing startup command. `--skill` and `--prompt-template` work the same way. In Pi sessions, Mogu forwards unknown `/commands` to Pi, except registered plugin commands and the reserved `/plugin:` prefix.
- **Notifications**: use the `tgNotify` plugin to send Telegram messages. Copy `examples/plugins/tgNotify.lua` to `<state-dir>/plugins/tgNotify.lua` (`0600`, only if absent), ask the user to write their own bot token and chat ID into the `"tgNotify"` group of `<state-dir>/plugins/config.json` (exactly `tg_token` and `tg_chat`; keep other groups; never ask them to paste the token to you), and add `"tgNotify"` to `plugins`. Without the file or group, or with both values empty, nothing is sent; a malformed value makes only `tgNotify` fail to load, and an invalid file stops delivery. Suggest writing large chat IDs as strings. An older `plugins/tgNotify.json` is no longer read: have the user move its two values into that group, `/reload`, then delete the old file. `mogud.json` no longer accepts `notify`, and the old `webhook` plugin is gone: remove `notify`, `"webhook"`, `plugins/webhook.lua` and `plugins/webhook.json`. The plugin itself validates `tg_token` and `tg_chat` from `mogu.config`, subscribes with `mogu.on("<event>", send, { payload = true })`, builds the message from `e.payload`, and queues it with `mogu.http.post("https://api.telegram.org/bot" .. token .. "/sendMessage", { json = { chat_id = ..., text = ... } })`. No call means no message, so filter or reword in Lua; Telegram limits `text` to 4096 characters. The daemon has no Telegram-specific code, so a copy under another ID with its own group works the same. Scripts written for older daemons (`mogu.http.post("sendMessage", ...)`) no longer work: update daemon and script together, and if the user customized their copy, help merge it instead of overwriting it. Messages include session content (input, final reply, questions), so add this only when the user asks:

  ```json
  {"tg_token": "<bot token>", "tg_chat": "<chat id>"}
  ```
- **Custom clients, bots and scripts**: talk to mogud over the public WebSocket protocol (`docs/protocol.md`). Local scripts use the private socket; remote ones pair with `mogud --pair`. A connected client can run agent tools with the daemon user's permissions.

Do not install or start add-ons, change Pi or Codex settings, or grant extra permissions without the user's consent. Restart mogud after changing its startup arguments.
