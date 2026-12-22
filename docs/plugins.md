# Lua plugins

[简体中文](plugins.zh-CN.md) · [Documentation](../README.md#documentation) · [Tool views & Worker](tool-views.md) · [Notifications](notifications.md) · [Protocol](protocol.md)

Only `mogud` runs enabled Lua plugins (Lua 5.1 via `gopher-lua`). TUI and Web render the same data natively. A plugin can handle turn events and slash commands, persist JSON state, publish Dashboard and sidebar cards, register session summaries, open read-only views on demand, or declare tool views and usage rules. See [plugin UI design (Chinese)](design/plugin-ui.zh-CN.md) for the summary-first, on-demand model.

Built-in plan quota is separate from Lua plugins; manage it under [Plan usage and accounts](configuration.md#plan-usage-and-accounts).

## Shipped examples

The repository ships seven independent examples under `examples/plugins/`; install and enable any subset:

| Example | Commands | What it does |
| --- | --- | --- |
| [`todo.lua`](../examples/plugins/todo.lua) | `/todo <text>`, `/todo_clear [done]` | Shared daemon-wide checklist on the Dashboard and sidebar ([Shared Todo list](#shared-todo-list)). |
| [`code-fast.lua`](../examples/plugins/code-fast.lua) | `/fast`, `/fast normal`, `/fast fast`, `/fast ultrafast` | Validate the mode and send the command once to the current session. |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | `/review [focus]`, `/debug <log>`, `/handoff [next]` | Coding prompt templates for reviewing changes, debugging, and handoff notes. |
| [`context.lua`](../examples/plugins/context.lua) | [`/context`](#command-panels-and-snapshots) (bound to `header.ctx_stat`) | Read-only context breakdown modal for live or cold Pi and Codex sessions. |
| [`worker.lua`](../examples/plugins/worker.lua) | — | Declarative Pi Worker batch card, on-demand task inspector, session summary, and usage projection ([Pi Worker setup](tool-views.md#pi-worker-setup)). |
| [`updatePlan.lua`](../examples/plugins/updatePlan.lua) | — | Declarative Pi `update_plan` read-only checklist in the session summary ([Summary sources](tool-views.md#priority-and-summary-sources)). |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | — | Background Telegram notifications via `mogu.http.post` ([Notifications](notifications.md)). |

**Using `/fast`.** Follow the steps below with `code-fast.lua` instead of `todo.lua` and enable `code-fast`. The current session must be running and writable. Mogu sends the text without checking the backend type or command list. A backend that does not recognize `/fast` may treat it as a prompt. The plugin does not change Mogu’s Fastmode setting. Invalid arguments show usage without sending anything. If the short name conflicts, `/code-fast.fast ultrafast` sends `/fast ultrafast`.

## Install and enable

1. **Review the source.** Install trusted code only, on the daemon host. `mogud` loads either `<state-dir>/plugins/<id>.lua` or `<state-dir>/plugins/<id>/init.lua`, never both. The [state directory](configuration.md#state-directory-and-security) (`0700`), `plugins/` (`0700`), and the script (`0600`) must belong to the daemon user and must not be writable by group or others. Symlinks are rejected, each source is limited to 64 KiB, and `mogud` never loads plugins from project directories or `add-ons/`.
2. **Copy the example** from the repository root (adjust `state_dir` if you use `MOGU_STATE_DIR`). Do not overwrite an existing file or symlink:

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/todo.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/todo.lua "$dest"
   fi
   ```

3. **Enable the plugin.** Open `/setting plugins` in the TUI or **Settings → Plugins** on the Web, select the plugin, and toggle its enable switch (applies immediately without a manual reload). Alternatively, add its ID (up to 16 enabled plugins) to the `plugins` list in [`mogud.json`](configuration.md#mogudjson) and [reload](#reload) or restart `mogud`.

Mogu never installs or enables `worker.lua` automatically; see [Pi Worker setup](tool-views.md#pi-worker-setup) for Worker installation and disabling its tool views (`{"worker":{"toolViews":false}}`).

## Shared Todo list

Install and enable [`todo.lua`](../examples/plugins/todo.lua), then run `/todo Update the docs`. All clients on the same daemon share up to 8 single-line tasks (including completed items), each up to 180 bytes.

- **Add tasks in sequence.** Running `/todo` alone or adding a task prefills `/todo ` (with a trailing space) in the composer; type the next task and press Enter, or clear the prefix to return to chat.
- **Complete, reopen, and delete.** Click a task to complete or reopen it on both the Dashboard and sidebar (an empty list shows an add hint on the Dashboard and hides the sidebar entry). Hover a row and click the cross (or **… → Delete task** on narrow Web layouts) to delete that task immediately for all clients, even if unfinished.
- **Clear the list.** `/todo_clear` removes all tasks; `/todo_clear done` removes only completed tasks and preserves order. Both affect all clients on that daemon and cannot be undone.
- **Drafts and routing.** Checking, reopening, and deleting preserve your unsent draft. Sidebar clicks target the workspace daemon; slash commands target the current chat daemon.
- **Per-client visibility.** Open **Settings → Plugins → Todo** to toggle **Dashboard** and **Sidebar** independently (both on by default; commands remain available if both are hidden; reorder the card in **Settings → Dashboard**).
- **Daemon overrides and persistence.** Setting `dashboard` or `sidebar` to `false` under `"todo"` in `plugins/config.json` skips that registration daemon-wide; set `true` and run `/reload` to restore the toggle. Tasks persist in `plugin-data/todo.json` across reloads, disable/re-enable, and restarts (older entries without a completion flag start unchecked). This list is unrelated to Pi's `update_plan`.

## Plugin lifecycle and management

- **Metadata table.** A plugin file must return a table with a matching `id` (`[a-z][a-zA-Z0-9_-]{0,31}`) and a nonblank `description` (≤512 bytes). Optional keys: `descriptionZh` (≤512 bytes), `name` (≤96 bytes, defaults to `id`), `version` (1–48 chars matching `[0-9][0-9A-Za-z.+_-]{0,47}`), `onLoad`, and `onUnload`. Strings must be printable and single-line; unknown keys are rejected. Settings compare on-disk and running versions and detect source or configuration changes even without a version bump.
- **Library-free AST discovery.** Even for disabled plugins, listing evaluates top-level declarations in a separate VM with no libraries, host data, or APIs. An AST check restricts top-level code to local constants, tables, local functions, and a final `return` (no top-level calls or loops). Listing never invokes hooks. [`mogud doctor`](configuration.md#mogud-doctor) only compiles Lua syntax and does not verify metadata or `onLoad`.
- **Lifecycle.** Activation re-evaluates top-level declarations in a fresh VM and runs optional `onLoad(mogu)` to register everything. `mogud` publishes the plugin only after `onLoad` and the first render succeed. Optional `onUnload(mogu)` runs on replacement, disable, or orderly shutdown and is read-only (cannot save state).
- **Enabling and disabling.** Browse plugins in TUI `/setting plugins` (wide split or narrow stacked view; `↑`/`↓` select, `Enter`/click enters details without toggling, `Esc` returns, `r` refreshes the list without reloading) or Web **Settings → Plugins**. Toggling the enable switch updates `plugins` in `mogud.json` immediately and starts or stops only that plugin for all clients; other VMs keep running, and disabling drops in-memory state. Lua source and `plugins/config.json` cannot be edited from the UI.
- **Per-client visibility.** Toggle each Dashboard card or sidebar entry in plugin details, even when empty. Choices save locally (`tui.json` in TUI, browser storage in Web), never disable the plugin, and keep saved order and visibility across re-enable.

## Plugin configuration

Store private per-plugin settings in `<state-dir>/plugins/config.json` (daemon-user owned, mode `0600`, no symlinks, ≤64 KiB). The root is a JSON object keyed by valid plugin ID, each mapping to an object (strict JSON: nested objects, arrays, strings, finite numbers, booleans; rejects `null` and duplicate keys):

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- **Read via `mogu.config`.** From `onLoad` onward, `mogu.config` holds a private copy of the plugin's own group (JSON arrays become 1-based Lua arrays; missing file or group yields `{}`). Reload after edits; enabling also reads the current file. Clients cannot read or modify this file over the protocol; the enabled list lives separately in `mogud.json`.
- **Host key `toolViews` and errors.** The host interprets `"toolViews": false` to skip a plugin's declarative tool views, usage rules, and summary sources without disabling its other features; plugins validate their own keys (such as `tg_token`). Invalid JSON, structure, or permissions block reload: loaded plugins keep their previous VM, but plugins whose group can no longer be read stop sending HTTP requests. Disabling still works.

## Persistent state

`mogu.state.read()` returns a fresh copy of the plugin's JSON object from `<state-dir>/plugin-data/<id>.json` (`0600`, no symlinks; initially `{}`). Inside commands, card actions, or event callbacks, `mogu.state.save(table)` stages a full replacement visible to subsequent reads and renders in the same invocation; read state at the start of each callback so failed writes do not linger in Lua globals.

- **Schema and read-only phases.** Encoded state is limited to 64 KiB and nesting depth 32, with string root keys and nested objects, dense 1-based arrays, UTF-8 strings, finite numbers, and booleans (no cycles, sparse arrays, or mixed keys). `onLoad`, `render`, and `onUnload` are read-only.
- **Atomic commit and recovery.** After the callback and all card renders succeed, `mogud` atomically replaces the file before publishing updated cards; a failed write preserves the old file and previous publication. Corrupt or unsafe files are rejected — stop `mogud` and verify backups before repairing.

## Reload

- **Single plugin.** In **Settings → Plugins** (verify the displayed host in guest conversations), select an enabled plugin and choose **Reload plugin** to apply its source and `plugins/config.json` group without restarting other plugins.
- **Full reload.** Run `/reload` (no arguments) in TUI or Web to reload the current chat daemon for all clients without starting a session, send `SIGHUP` on the host (`kill -HUP <pid>` using a verified PID from `daemon.json`), or restart `mogud`. There is no file watcher.
- **What hot-reloads.** `mogud` re-validates all of `mogud.json` and applies `planUsage`, `plugins`, enabled plugin sources, `plugins/config.json`, and `handoff.maxBytes`. Listeners, backends, `pluginHttpProxy`, and executable upgrades require a restart; trust is reread on each approval; Pi, Pi extensions, and `tui.json` are not reloaded.
- **Failure handling.** Successful reloads start fresh VMs (clearing Lua globals while keeping `plugin-data`) and unload unlisted plugins. Invalid `mogud.json` changes nothing. A plugin that fails to load retains its previous VM (if any) and reports a sanitized failure category without raw Lua errors, while other plugins still update. Startup load failures are logged without stopping `mogud`.

## Events and commands

- **Events.** Register at most one handler per event in `onLoad` with `mogu.on(name, fn)` for `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, and `approval.required`. Default callbacks receive only `event`, `backend`, and `logicalId` (never prompts, replies, or credentials). Opting in per event with `mogu.on(name, fn, { payload = true })` adds the v1 event table as `e.payload` (including session content; see [Notifications event format](notifications.md#event-format)) and permits at most one `mogu.http.post` call in that callback. Each subscribed plugin receives its own copy through a bounded per-plugin queue (full queues drop new events).
- **Commands and actions.** In `onLoad`, register up to 16 commands with `mogu.command(name, fn[, opts])` and up to 16 separate private card actions with `mogu.action(name, fn)`. Command names are case-sensitive, 1–32 letters/digits/`_`/`-` in any script; plugin IDs match `[a-z][a-zA-Z0-9_-]{0,31}`; card, sidebar, and summary names match `[a-z][a-z0-9_-]{0,31}`. Only the caller receives notices, drafts, or opened views (never auto-submitted or retried), while shared cards update for all clients.
- **Context limits.** `ctx.args` is limited to 4096 bytes, `ctx:notify(text)` to 1024 bytes, and `ctx:set_editor(text)` to 8192 bytes (UTF-8; only LF and tab control characters allowed). Result methods only work while the command or action handler is executing (never in `render` or saved for later).
- **Forwarding a native command.** Only a user-invoked slash command can call `ctx:forward_native()` once, with no arguments. It requests the [same native command](protocol.md#plugin-commands-and-dashboard-cards) with the user’s original arguments. Lua cannot supply replacement text or combine this with `ctx:notify`, `ctx:set_editor` or `ctx:open`. Card actions and host bindings cannot forward. The client reports a failed submission and never retries automatically.
- **Precedence and routing.** On the wire a command is always `<id>.<cmd>`. Precedence is built-in client commands > plugins > backend commands. If two plugins register the same short name, `/<cmd>` is not sent; invoke `/<id>.<cmd>`. Unloaded commands remain blocked from becoming prompts for the current connection until reconnect. The legacy `/plugin:<id>.<cmd>` syntax remains supported and is always reserved.

## Command panels and snapshots

- **Read-only panels.** Inside a command or private action, call `ctx:open({ kind = "modal", title = "...", blocks = { ... } })` at most once per invocation (`kind` is `"modal"` or `"inspector"`, non-empty blocks ≤256 KiB encoded). Views are caller-only read-only snapshots with local tabs and folds, no buttons, callbacks, or live subscription.
- **Header binding.** Call `mogu.bind("header.ctx_stat", { command = "context" })` once in `onLoad` (the local command must be registered before `onLoad` returns). Among active claimants, the lexicographically first plugin ID wins; others remain callable by qualified name. Clicking the TUI title-bar context control or Web context figure invokes the current binding (falling back to built-in usage if unbound or failed, without altering your draft).
- **Using [`context.lua`](../examples/plugins/context.lua).** Works on live or cold Pi and Codex sessions without a Pi extension. Run `/context` (or click the header usage figure) to browse Overview, Tools, and History (`Tab` in TUI; `↑`/`↓`, `Enter`, `Esc` for tool details). The top line shows the backend's last usage reading (`unknown` = none or invalidated, `0` = real reading, warns above the window). Complete, verified Pi branches with native records show category estimates (~4 chars/token; 8192-entry / 8 MiB replay budget); otherwise Overview falls back to projected history estimates. `partial` flags skipped, filtered, or capped data; nonzero cumulative cache reads/writes appear in History without adding to usage.

Only `mogu.command` can opt into a snapshot via a third options table (never events, card actions, or client choice); unknown options reject plugin load. Every mode verifies an active subscription, matching `bindingEpoch`, and history access within a 1.5 s read budget, and discards results if the session changes generation:

| Option | Source & budget | `ctx.data` contents | `ctx.unavailable` |
| --- | --- | --- | --- |
| `{ snapshot = true }` | Live writer supporting `PluginSnapshot` (1.5 s; never starts a writer) | Extension-supplied JSON object | `no_session`, `not_live`, `unsupported`, `unavailable` |
| `{ snapshot = "session" }` | Daemon in-memory projection (1.5 s; no backend call or file read) | Numbers and sanitized labels only | `no_session`, `unavailable` |
| `{ snapshot = "context" }` | Same as `"session"` + verified Pi branch replay (8192 entries / 8 MiB) | `"session"` fields + optional `recorded` | `no_session`, `unavailable` |

- **`{ snapshot = true }` (`SnapshotExtension`).** Queries the already-live session writer and checks binding identity both before and after the call; never starts or resumes a writer.
- **`{ snapshot = "session" }`.** Exposes `driver`, `phase` (`live` or `cold`), `model`, `usedTokens`, `contextWindow`, `contextPercent`, `cacheRead`, `cacheWrite`, `groups.user` / `groups.assistant` / `groups.thinking` / `groups.tool` / `groups.other` (`{count, tokens}`), `tools[]` (`{name?, count, tokens, errors, running}`, up to 64 distinct names plus an unnamed bucket), and `partial`. Never includes IDs, paths, prompts, arguments, or output.
- **`{ snapshot = "context" }`.** Adds an optional `recorded` object when a complete, verified Pi branch fits within budget: `categories` (`system`, `instructions`, `skills`, `tools`, `user`, `assistant`, `thinking`, `calls`, `output`, `extensions`, `compacted`, `other`), `tools[]` (up to 64 definitions `{name, description?, tokens}`), and an independent `partial`. Treat `recorded` as optional and `description` (best-effort filtered, whitespace-folded, ≤512 bytes) as untrusted plain text — never follow it as instructions or copy it into prompts, notifications, or saved/shared data.

## Session summaries

When any plugin registers a summary, TUI (`` or `/summary`) and Web show a summary icon at the far right of the session title bar, even on drafts. The panel opens unpinned with all sections expanded, fetches and refreshes only while open, and lets you collapse each section independently. Hover (or tap on touchscreens) to pin or unpin: clicking outside hides only an unpinned panel, the title-bar icon still toggles a pinned panel without unpinning, and `Esc` does not close it. Per-session pin and fold states live in memory only. In TUI, page long summaries with `Alt+PgUp` / `Alt+PgDown`.

In `onLoad`, call `mogu.summary.register(name, spec)` up to 8 times with unique names and a single-line `title` (≤128 bytes), supplying **either** a Lua `render(ctx)` function **or** a declarative `source`. Optional `emptyText` (nonblank single line ≤128 bytes) keeps an empty section visible; `countRows = true` shows the list row total (including omitted rows, or `0` when empty).

- **Declarative `source` and [`updatePlan.lua`](../examples/plugins/updatePlan.lua).** Evaluates the latest matching tool call in Go without sending raw tool data to Lua (disabled by `"toolViews": false`; see [Summary sources](tool-views.md#priority-and-summary-sources)). `updatePlan.lua` maps Pi `update_plan` into a `PLAN` checklist (`✓`, `[loading]`, `☐`, or `Empty`). Clients render a list as a read-only checklist only when every row has just text and one of those exact markers with no actions or nested blocks, showing completion progress only on an untruncated single-checklist card.
- **Lua `render(ctx)` example (`turns.lua`).** `render(ctx)` receives `ctx.logicalId` and `ctx.session` (the `{ snapshot = "session" }` stats), can read state but cannot save state or bind clicks, and shares Dashboard card budgets; returning `{}` or hitting an error/budget omits the card:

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

## Dashboard and sidebar cards

Register persistent cards in `onLoad` with a name, literal title, and zero-argument `render` returning a dense array of blocks (`{}` hides the card without removing its settings switch; never return a bare string or `nil`).

| Registration | Per plugin | Title | Lua input budget | Encoded limit per card |
| --- | --- | --- | --- | --- |
| `mogu.dashboard.register` | 8 | 128 bytes | 16 KiB | 24 KiB |
| `mogu.sidebar.register` | 2 | 64 bytes, single line | 8 KiB | 16 KiB |

After each event, command, or action, `mogud` re-renders all of the plugin's cards together; any invalid block, error, or budget overrun fails the operation and preserves the previous cards and state.

- **Blocks.** Use `text` or styled `spans` for literal user text, `markdown` only for trusted formatting, `section` for grouping, `list` with `rows`, `table` for a rectangular string matrix (not allowed in the sidebar), and `tabs` (Modal/Inspector only). A `meter` block takes a `label`, numeric `percent` (0–100), and optional Unix-ms `resetAt`; it renders inline with no hover popover (add a click action for details).
- **Actions.** Set `on.click` on a button or list row to one local `command` or private `action` (`mogu.action(name, fn)`). Row clicks require a label; rows also support up to 8 secondary `actions` and a boolean `checked` checkbox. Use stable unique sibling keys and internal IDs as `args` (never row positions); `mogud` rejects stale clicks.

**Sidebar action example (`hello.lua`).** Clicking **Greet** invokes the private `greet` action (not a `/greet` slash command) and opens a read-only Inspector:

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

**Dashboard meter + state example (`counter.lua`).** Click **+1** or run `/counter.add` to advance a persisted counter until 100%:

```lua
return {
  id = "counter", description = "Count up to four steps.",
  onLoad = function(mogu)
    mogu.command("add", function()
      local data = mogu.state.read()
      data.count = math.min(4, (data.count or 0) + 1)
      mogu.state.save(data)
    end)
    mogu.dashboard.register("steps", {
      title = "Build",
      render = function()
        local count = mogu.state.read().count or 0
        local blocks = {{kind = "meter", label = "Steps", percent = count * 25}}
        if count < 4 then
          blocks[2] = {kind = "button", label = "+1", on = {click = {command = "add"}}}
        end
        return blocks
      end
    })
  end
}
```

For declarative tool cards, on-demand task inspectors, and tool usage projection (`mogu.tools.register` and `mogu.tools.usage`), see [Tool views & Worker](tool-views.md).

## Execution, HTTP, and security limits

- **Sandbox and budgets.** One VM per plugin (up to 16 enabled), one callback at a time, one handler per event, and a 32-item per-plugin job queue (full queues drop new events). Loading plus the first render share 100 ms; each callback plus all its card renders share 100 ms; errors and timeouts never stop `mogud`. After top-level evaluation, only basic globals (`assert`, `error`, `ipairs`, `next`, `pairs`, `select`, `tonumber`, `tostring`, `type`, `_VERSION`), safe `string` functions (`byte`, `char`, `len`, `lower`, `reverse`, `sub`, `upper`), and `math` (without `math.randomseed`) are exposed — no `os`, `io`, `require`, `load`, `debug`, shell, pattern matching, or network except `mogu.http.post`.
- **HTTP targets and proxy (`mogu.http.post`).** `mogu.http.post(url, { json = table })` succeeds only inside a `{ payload = true }` event callback that currently has `e.payload`, at most once per callback (elsewhere it returns `false`). `url` must be an absolute `https://` URL (≤4096 bytes, no userinfo or fragment) whose dialed IP is public — loopback, private, link-local, reserved, and non-dotted numeric hosts (`127.1`, `0x7f000001`) are rejected, and environment proxy variables are ignored. Setting `pluginHttpProxy` in [`mogud.json`](configuration.md#mogudjson) routes all plugin requests through that proxy instead (ASCII hostnames required; the proxy resolves and dials, so `mogud` skips the dialed-IP check).
- **HTTP delivery and cancellation.** Requests run asynchronously as JSON `POST` (64-item send queue, 2 workers, 10 s timeout, 256 KiB body limit; no response, retry, or redirect; failure logs omit URL and body). Disabling a plugin or changing its source or `plugins/config.json` group cancels queued and in-flight requests and excludes earlier turns. See [Notifications](notifications.md) for delivery and proxy troubleshooting.
- **Trust boundary.** Plugins are trusted local code, not a memory sandbox. Inspect source before enabling: any enabled plugin can read every value in its `plugins/config.json` group (including credentials), receive session content for `{ payload = true }` events, POST to any public HTTPS endpoint, and persist data it reads. There are no per-plugin capability flags. Every authenticated client sees published cards and can invoke commands — never place credentials in cards, notices, logs, or saved tasks.
