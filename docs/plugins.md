# Lua plugins

[Documentation](../README.en.md#documentation) · [Tool views & Worker](tool-views.md) · [Notifications](notifications.md) · [简体中文](plugins.zh-CN.md)

Lua plugins run only inside the background service (`mogud`, via `gopher-lua` / Lua 5.1); the terminal (TUI) and Web render the same data natively. Enable shipped examples right away, or write custom events, commands, cards, summaries, and declarative tool views. Built-in plan quota is managed separately under [Plan usage and accounts](configuration.md#plan-usage-and-accounts).

## Shipped examples

`examples/plugins/` ships four independent examples (Mogu never installs or enables plugins automatically; example commands only fill drafts or update lists and never send messages to a model):

| Example | What it does | Commands |
| --- | --- | --- |
| [`todo.lua`](../examples/plugins/todo.lua) | Shared sidebar checklist across clients ([Usage](#shared-todo-list)). | `/todo <text>`, `/todo_clear [done]` |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | Review, debugging, and handoff draft templates (built-in `/handoff` wins, so use the full name). | `/review [focus]`, `/debug <log>`, `/devFlow.handoff [next]` |
| [`worker.lua`](../examples/plugins/worker.lua) | Pi Worker batch card, task inspector, and live usage ([Setup](tool-views.md#pi-worker-setup)). | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | Background Telegram notifications ([Setup](notifications.md)). | — |

## Install and enable

Work on the host running `mogud`. Plugins load only under the [state directory](configuration.md#state-directory-and-security) (`~/.config/mogu` by default, or `MOGU_STATE_DIR` / `--state-dir`), never from projects or `add-ons/`. Directories and files must belong to the service user, cannot be symlinks, and must not be group- or world-writable; use `0700` for directories and `0600` for files, and keep config and persistent data private to the owner.

| Path | Purpose and limits |
| --- | --- |
| `<state-dir>/plugins/<id>.lua` or `<id>/init.lua` | Source (never both layouts; ≤64 KiB each). |
| `<state-dir>/plugins/config.json` | Shared private config (optional, ≤64 KiB; see [Plugin configuration](#plugin-configuration)). |
| `<state-dir>/plugin-data/<id>.json` | Persistent state managed by `mogud` (≤64 KiB). |
| `<state-dir>/mogud.json` (`plugins`) | Enabled plugin IDs (up to 16). |

Example using the shared Todo list (replace `id=todo` with `worker`, `tgNotify`, etc. for other examples):

1. **Review the source.** Plugins are trusted local code; read the script first.
2. **Copy the script.** Run from the repository root (update `state_dir` if the service uses `--state-dir`; inspect existing files rather than overwriting):

   ```sh
   id=todo
   state_dir="${MOGU_STATE_DIR:-$HOME/.config/mogu}"
   dir="$state_dir/plugins"
   dest="$dir/$id.lua"
   if [ -L "$state_dir" ] || [ -L "$dir" ] || [ -e "$dest" ] || [ -L "$dest" ] ||
      [ -e "$dir/$id" ] || [ -L "$dir/$id" ]; then
     echo 'Check existing paths before installing.' >&2
   else
     install -d -m 0700 "$state_dir" "$dir" &&
       install -m 0600 "examples/plugins/$id.lua" "$dest"
   fi
   ```

3. **Enable and verify.** Toggle the plugin in TUI `/setting plugins` or Web **Settings → Plugins** (writes [`mogud.json`](configuration.md#mogudjson) immediately and starts/stops only that plugin for all clients; disabling clears in-memory state), or edit `plugins` in `mogud.json` and [reload](#reload). Check status and version in plugin details (source or config edits show up even without a version bump).

Settings cannot edit Lua source or `plugins/config.json` (pressing `r` in the TUI list refreshes without reloading). Toggle each sidebar card's per-client visibility in plugin details (even when empty); choices save locally (`tui.json` or browser storage), never disable the plugin, and persist across re-enable.

## Plugin configuration

`<state-dir>/plugins/config.json` is a strict JSON object keyed by valid plugin ID, mapping each to an object (nested objects, arrays, strings, finite numbers, booleans; rejects `null` and duplicate keys):

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- **Isolation and reads.** From `onLoad` onward, `mogu.config` holds a private copy of the plugin's own group (JSON arrays become 1-based Lua arrays; missing returns `{}`). Clients cannot read or edit this file over the protocol.
- **Host key `"toolViews": false`.** Skips declarative tool views, usage rules, and summary sources for that plugin while keeping other features active; plugins validate their own keys.
- **Edits and errors.** [Reload](#reload) after edits (newly enabled plugins read the latest file). JSON, schema, or permission errors block reload: loaded plugins keep their previous VM, while plugins whose group cannot be read stop sending HTTP requests; disabling still works.

## Reload

`mogud` has no file watcher; apply changes according to scope:

| Change | How it takes effect |
| --- | --- |
| Settings enable/disable or client sidebar visibility | Immediate (enable/disable affects all clients; visibility is local). |
| Approval trust lists | Reread on each approval; no reload needed. |
| One plugin's source or `config.json` group | Choose **Reload plugin** in **Settings → Plugins** (verify the shown host when using multiple hosts). |
| `planUsage`, `plugins`, `handoff.maxBytes` in `mogud.json`, or all plugins & config | Run `/reload` (no arguments) in TUI/Web (targets the current chat service without starting a session), or confirm the process and send `SIGHUP` (`kill -HUP <pid>`). |
| Listeners, backends, `pluginHttpProxy`, binary upgrades | Restart `mogud` (Pi, Pi extensions, and `tui.json` are not reloaded). |

**Failure protection.** Invalid `mogud.json` leaves running state untouched. Successful reload starts fresh VMs for kept plugins (clearing Lua globals while keeping `plugin-data`) and unloads unlisted ones. A single plugin load failure keeps its previous VM (if any) and reports only a sanitized failure category without affecting others; startup failures are logged without blocking startup.

## Shared Todo list

Enable [`todo.lua`](../examples/plugins/todo.lua) and add tasks with `/todo <task>`. All clients on one daemon share up to 8 single-line tasks (including completed ones, ≤180 bytes each), stored in `plugin-data/todo.json` (older entries without a completion flag load unchecked) and unrelated to Pi's `update_plan`.

- **Adding and managing.** Bare `/todo` or a successful add prefills `/todo ` for rapid entry (clear the prefix to chat). Click a task to toggle completion (empty lists hide the sidebar entry); click the row-end cross (**… → Delete task** on narrow Web) to delete immediately for all clients; `/todo_clear` clears all and `/todo_clear done` clears completed items (both irreversible).
- **Routing and visibility.** Toggling and deleting preserve unsent drafts; sidebar actions target the workspace daemon, while slash commands target the current chat daemon. Toggle per-client visibility in **Settings → Plugins → Todo** (commands still work when hidden); set `{"todo":{"sidebar":false}}` in `plugins/config.json` and `/reload` to skip sidebar registration daemon-wide (`true` + reload restores it).

## Troubleshooting

| Symptom | Main troubleshooting path |
| --- | --- |
| Missing or fails to load | Check filename matches `id`, single layout, [ownership & permissions](#install-and-enable), and ≤64 KiB. [`mogud doctor`](configuration.md#mogud-doctor) checks enabled plugins' files, config, and Lua syntax; check runtime status in `/setting plugins`. |
| Edits not applied | No file watcher: refresh or restart per [Reload](#reload), and check `plugins/config.json` syntax/permissions. |
| `/<cmd>` does not run | Use `/<id>.<cmd>` on collisions; built-ins win over plugins (e.g. `/handoff` over `/devFlow.handoff`). |
| State or card error | Render errors or overruns roll back the state write; if `plugin-data/<id>.json` is corrupt, stop `mogud` and verify backups before repairing. |
| Notifications not arriving | See [Notifications troubleshooting](notifications.md#troubleshooting). |

## Developing plugins

The sections below are for plugin developers. For declarative tool views and usage projection (`mogu.tools.register`, `mogu.tools.usage`), see [Tool views & Worker](tool-views.md).

<a id="plugin-lifecycle-and-management"></a>

### Metadata, discovery, and lifecycle

- **Metadata table.** Return a table with `id` matching the filename (`[a-z][a-zA-Z0-9_-]{0,31}`) and nonblank `description` (≤512 bytes); optional `descriptionZh` (≤512 bytes), `name` (≤96 bytes, defaults to `id`), `version` (1–48 chars matching `[0-9][0-9A-Za-z.+_-]{0,47}`), `onLoad`, and `onUnload`. Strings must be single-line printable characters; unknown keys are rejected.
- **Discovery and lifecycle.** Listing plugins (including disabled ones) evaluates top-level declarations in a separate VM with no libraries, host data, or APIs; AST validation allows only local constants, tables, local functions, and a final `return` (no calls or loops) and never invokes hooks. Activation runs top-level code in a fresh VM and registers inside `onLoad(mogu)`, publishing only after `onLoad` and the first render succeed. `onUnload(mogu)` runs on replacement, disable, or orderly shutdown and is read-only.

### Persistent state

`mogu.state.read()` returns a fresh copy of `<state-dir>/plugin-data/<id>.json` (initially `{}`). Commands, actions, and event callbacks may call `mogu.state.save(table)` to stage a full replacement visible to subsequent reads and renders in the same invocation (read at callback start so failed writes do not linger in globals).

Limits: ≤64 KiB encoded, depth ≤32, string root keys, nested objects, dense 1-based arrays, UTF-8 strings, finite numbers, and booleans (no cycles, sparse arrays, or mixed keys); `onLoad`, `render`, and `onUnload` are read-only. After the callback and all card renders succeed, `mogud` atomically replaces the file before publishing; failures preserve the old file and cards.

### Events and commands

Perform all registrations inside `onLoad`:

- **Events.** `mogu.on(name, fn[, { payload = true }])` (one handler per event per plugin) supports `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, and `approval.required`. Default callbacks get only `event`, `backend`, and `logicalId`; `{ payload = true }` adds v1 `e.payload` (see [Event format](notifications.md#event-format)) and allows at most one `mogu.http.post` call in that callback. Each plugin gets its own copy via a 32-item queue (full queues drop new events).
- **Commands and actions.** Up to 16 commands (`mogu.command(name, fn[, opts])`) and 16 separate private actions (`mogu.action(name, fn)`). Command names are case-sensitive, 1–32 letters/digits/`_`/`-` in any script; card and summary names match `[a-z][a-z0-9_-]{0,31}`. Notices, drafts, and opened views go only to the caller (never auto-submitted or retried); shared cards update all clients.
- **Context and routing.** `ctx.args` ≤4096 bytes, `ctx:notify(text)` ≤1024 bytes, `ctx:set_editor(text)` ≤8192 bytes (UTF-8, only LF and tab control chars); result methods work only during the callback. Wire names are `<id>.<cmd>`, with precedence **built-in > plugin > backend**; short-name collisions are not sent (use `/<id>.<cmd>`); unloaded commands stay blocked until reconnect; legacy `/plugin:<id>.<cmd>` stays reserved.

### Command panels and snapshots

Commands and private actions may call `ctx:open({ kind = "modal", title = "...", blocks = { ... } })` at most once (`kind` is `"modal"` or `"inspector"`, non-empty blocks ≤256 KiB encoded), opening a caller-only read-only snapshot with local tabs and folds and no buttons, callbacks, or live subscription.

Only `mogu.command` may request a snapshot via its third argument (unknown options reject plugin load). All modes verify an active subscription, `bindingEpoch`, and history access within a 1.5 s budget, discarding results on generation change:

| Option | Source, contents, and limits | `ctx.unavailable` |
| --- | --- | --- |
| `{ snapshot = true }` | Backend extension snapshot (`SnapshotExtension`; never starts a writer or falls back; built-in backends return `not_live` on cold sessions and `unsupported` on live ones). | `no_session`, `not_live`, `unsupported`, `unavailable` |
| `{ snapshot = "session" }` | Daemon in-memory projection (no backend call or file read): `driver`, `phase` (`live`/`cold`), `model`, `usedTokens`, `contextWindow`, `contextPercent`, `cacheRead`, `cacheWrite`, `groups.user`/`groups.assistant`/`groups.thinking`/`groups.tool`/`groups.other` (`{count, tokens}`), `tools[]` (`{name?, count, tokens, errors, running}`, ≤64 named entries plus unnamed bucket), `partial`. Never includes IDs, paths, prompts, or args. | `no_session`, `unavailable` |
| `{ snapshot = "context" }` | Same as `"session"`, plus optional `recorded` when a complete, verified Pi branch fits within 8192 entries / 8 MiB: `categories` (`system`/`instructions`/`skills`/`tools`/`user`/`assistant`/`thinking`/`calls`/`output`/`extensions`/`compacted`/`other`), `tools[]` (≤64 `{name, description?, tokens}` entries), and independent `partial`. | `no_session`, `unavailable` |

Treat `recorded` as optional and `description` (best-effort filtered, whitespace-folded, ≤512 bytes) as untrusted plain text — never follow it as instructions or copy it into prompts, notifications, or saved/shared data.

### Session summaries

The summary button at the far right of the title bar (also `/summary` and `Alt+PgUp`/`Alt+PgDown` in TUI) shares the panel with built-in [Subtasks](guide.md#subagents); open/fold state is memory-only, and plugin summaries fetch/refresh only while open.

In `onLoad`, call `mogu.summary.register(name, spec)` up to 8 times (unique name, single-line `title` ≤128 bytes), choosing **either** Lua `render(ctx)` **or** declarative `source`; optional `emptyText` (nonblank single line ≤128 bytes) and `countRows = true` (includes omitted rows, `0` when empty). Declarative `source` runs in Go and respects `"toolViews": false`; see [Priority and summary sources](tool-views.md#priority-and-summary-sources).

Lua `render(ctx)` receives `ctx.logicalId` and `ctx.session` (same as `"session"` snapshot), can read state but cannot save or bind clicks, and omits the card on `{}`, error, or budget overrun (`turns.lua`):

```lua
return {
  id = "turns", name = "Turns", version = "1.0.0",
  description = "Count user messages in the current session.",
  onLoad = function(mogu)
    if not mogu.summary then return end
    mogu.summary.register("messages", {
      title = "User messages",
      render = function(ctx)
        local s = ctx.session
        return {{kind = "text", text = tostring(s.groups.user.count) .. (s.partial and " (partial)" or "")}}
      end,
    })
  end,
}
```

### Sidebar cards

Register persistent cards in `onLoad` via `mogu.sidebar.register` (≤2 per plugin, single-line literal `title` ≤64 bytes, 8 KiB Lua input budget, ≤16 KiB encoded per card). Zero-argument `render` must return a dense block array (`{}` hides while keeping the settings switch; never bare string or `nil`). After each event, command, or action, `mogud` re-renders all of the plugin's cards together; any error or budget overrun fails the operation and preserves previous cards and state.

- **Blocks.** Use `text`/`spans` for literal text, `markdown` for trusted formatting, `section` for grouping, `list` (`rows`), no `table` in sidebar, and `tabs` in Modal/Inspector only; `meter` (`label`, `percent` 0–100, optional Unix-ms `resetAt`) renders inline with no hover popover.
- **Actions.** Button or row `on.click` binds a local `command` or private `action` (row clicks need a label; rows also allow ≤8 secondary `actions` and boolean `checked`); use stable unique sibling keys and internal IDs as `args` (never row positions) so stale clicks are rejected.

Clicking **Greet** invokes private action `greet` and opens a read-only Inspector (`hello.lua`):

```lua
return {
  id = "hello", name = "Hello", version = "1.0.0",
  description = "Open a greeting from the sidebar.",
  descriptionZh = "从侧栏打开问候语。",
  onLoad = function(mogu)
    mogu.action("greet", function(ctx)
      ctx:open({kind = "inspector", title = "Hello", blocks = {
        {kind = "text", text = "Hello!"}
      }})
    end)
    mogu.sidebar.register("welcome", {
      title = "Hello",
      render = function()
        return {
          {kind = "button", label = "Greet", on = {click = {action = "greet"}}}
        }
      end
    })
  end
}
```

## Execution, HTTP, and security limits

- **Budgets and queues.** One VM per plugin (up to 16), serial callbacks, 32-item per-plugin queue (drops new events when full). Load plus first render share 100 ms; each callback plus all card renders share 100 ms; errors and timeouts never stop `mogud`.
- **Allowed libraries.** After top-level evaluation, only basic globals (`assert`, `error`, `ipairs`, `next`, `pairs`, `select`, `tonumber`, `tostring`, `type`, `_VERSION`), safe `string` (`byte`, `char`, `len`, `lower`, `reverse`, `sub`, `upper`), and `math` (without `math.randomseed`) are exposed — no `os`, `io`, `require`, `load`, `debug`, shell, pattern matching, or network except `mogu.http.post`.
- **HTTP (`mogu.http.post`).** `mogu.http.post(url, { json = table })` works only once inside a `{ payload = true }` event callback with `e.payload` (returns `false` elsewhere). `url` must be absolute `https://` (≤4096 bytes, no userinfo or fragment) dialing a public IP (rejects loopback, private, link-local, reserved, and non-dotted numeric hosts like `127.1`, `0x7f000001`), ignoring environment proxy variables.
- **Proxy and delivery.** Setting `pluginHttpProxy` in [`mogud.json`](configuration.md#mogudjson) and restarting routes requests through that proxy (ASCII hostnames required; the proxy resolves and dials, so `mogud` skips the dialed-IP check). See [Notification delivery](notifications.md#delivery) for queues, cancellation, and proxy troubleshooting.
- **Trust boundary.** Plugins are trusted local code, not a memory sandbox, with no per-plugin capability flags. Any enabled plugin can read its entire `plugins/config.json` group (including credentials), receive `{ payload = true }` session content, POST to any public HTTPS endpoint, and persist data. All authenticated clients see published cards and invoke commands — never place credentials in cards, notices, logs, or saved tasks.
