# Lua plugins

[Documentation](../README.en.md#documentation) · [Tool views & Worker](tool-views.md) · [Notifications](notifications.md) · [简体中文](plugins.zh-CN.md)

Lua plugins run only inside the background service (`mogud`, via `gopher-lua` / Lua 5.1); the terminal (TUI) and Web render the same data natively. Enable a shipped example to get a shared Todo list, coding prompt templates, Pi Worker views, or Telegram notifications; plugin developers can also write event handlers, slash commands, sidebar cards, session summaries, and declarative tool views.

Built-in plan quota is separate from plugins; manage it under [Plan usage and accounts](configuration.md#plan-usage-and-accounts).

## Shipped examples

The repository ships four independent examples under `examples/plugins/`. Enable any subset (Mogu never installs or enables a plugin automatically):

| Example | When to use / what it does | Commands |
| --- | --- | --- |
| [`todo.lua`](../examples/plugins/todo.lua) | Shared sidebar checklist across all clients on one daemon ([Shared Todo list](#shared-todo-list)). | `/todo <text>`, `/todo_clear [done]` |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | Prompt draft templates for review, debugging, and handoff (use qualified `/devFlow.handoff` because built-in `/handoff` takes precedence). | `/review [focus]`, `/debug <log>`, `/devFlow.handoff [next]` |
| [`worker.lua`](../examples/plugins/worker.lua) | Pi Worker batch card, on-demand task inspector, and live usage accounting ([Pi Worker setup](tool-views.md#pi-worker-setup)). | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | Background Telegram turn and approval notifications ([Notifications](notifications.md)). | — |

Example commands only fill drafts or update the checklist; they never send messages to a model for you.

## Install and enable

Work on the host running `mogud`. Plugins load only under the [state directory](configuration.md#state-directory-and-security) (`~/.config/mogu` by default, configurable via `MOGU_STATE_DIR` or `--state-dir`), never from projects or `add-ons/`. Files and directories must belong to the service user and must not be symlinks or writable by group or others. We recommend `0700` for directories and `0600` for files. Config and persistent data must be private to the owner.

| Path | Purpose and limits |
| --- | --- |
| `<state-dir>/plugins/<id>.lua` or `<state-dir>/plugins/<id>/init.lua` | Plugin source (never both layouts; ≤64 KiB each). |
| `<state-dir>/plugins/config.json` | Shared private config (optional, ≤64 KiB; see [Plugin configuration](#plugin-configuration)). |
| `<state-dir>/plugin-data/<id>.json` | Per-plugin persistent state managed by `mogud` (≤64 KiB). |
| `<state-dir>/mogud.json` (`plugins`) | Enabled plugin IDs (up to 16 enabled at once). |

This example installs the shared Todo list. For other examples, change the first line from `id=todo` to the corresponding ID, e.g. `id=worker` or `id=tgNotify`.

1. **Review the source.** Plugins are trusted local code; read the script before enabling it.
2. **Copy the script.** Run from the repository root. If the service uses `--state-dir`, set `state_dir` to that path first. If a script or directory of the same name already exists, inspect the installed version rather than overwriting it.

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

3. **Enable and verify.** Open `/setting plugins` in the TUI or **Settings → Plugins** on the Web, select the plugin, and toggle its enable switch (writes [`mogud.json`](configuration.md#mogudjson) immediately and starts/stops only that plugin for all clients; disabling clears in-memory state). Alternatively, add the ID to `plugins` in `mogud.json`, then [reload](#reload) or restart `mogud`. Confirm in plugin details that it is running with a matching version (settings detect source or config changes even without a version bump).

**Settings UI and per-client visibility.** TUI `/setting plugins` uses a wide split or narrow stacked view (`↑`/`↓` select, `Enter`/click opens details without toggling, `Esc` returns, `r` refreshes without reloading); the UI cannot edit Lua source or `plugins/config.json`. Toggle each sidebar card's per-client visibility in plugin details (even when empty). Choices save locally (`tui.json` in TUI, browser storage in Web), never disable the plugin, and persist across re-enable.

## Plugin configuration

`<state-dir>/plugins/config.json` is a strict JSON object keyed by valid plugin ID, each mapping to an object (nested objects, arrays, strings, finite numbers, booleans; rejects `null` and duplicate keys):

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- **Isolation and reads.** From `onLoad` onward, `mogu.config` provides a private copy of the plugin's own group (JSON arrays become 1-based Lua arrays; missing returns `{}`). Clients cannot read or edit this file over the protocol; the enabled list lives separately in `mogud.json`.
- **Host key `"toolViews": false`.** Skips the plugin's declarative tool views, usage rules, and summary sources while keeping other features active; plugins validate their own keys.
- **Applying edits and errors.** [Reload](#reload) after edits (enabling also reads the current file). Invalid JSON, structure, or permissions block reload: loaded plugins keep their previous VM, while plugins whose group can no longer be read stop sending HTTP requests; disabling still works.

## Reload

`mogud` has no file watcher. Apply changes according to what changed:

| Change | How it takes effect |
| --- | --- |
| Enable/disable switch in Settings | Immediate (starts or stops only that plugin). |
| Per-client sidebar visibility | Immediate (local to that client only). |
| Approval trust lists | No reload needed; reread on each approval. |
| One plugin's source or `plugins/config.json` group | Select the enabled plugin in **Settings → Plugins** and choose **Reload plugin** (when using multiple hosts, verify the one shown in settings); reloads only that plugin. |
| `planUsage`, `plugins`, `handoff.maxBytes` in `mogud.json`, or all plugins and `plugins/config.json` | Run `/reload` (no arguments) in TUI/Web (applies to all clients of the current chat daemon without starting a session), or confirm the target process in your service manager and send `SIGHUP` with `kill -HUP <pid>`. |
| Listeners, backends, `pluginHttpProxy`, binary upgrades | Restart `mogud` (Pi, Pi extensions, and `tui.json` are not reloaded). |

**Failure protection.** Reload re-validates all of `mogud.json`; if invalid, running state is untouched. A successful reload starts fresh VMs (clearing Lua globals while keeping `plugin-data`) and unloads unlisted plugins. If a single plugin fails to load, it retains its previous VM (if any) and reports a sanitized failure category (without raw Lua errors), while other plugins still update. Startup load failures are logged without blocking `mogud` startup.

## Shared Todo list

Enable [`todo.lua`](../examples/plugins/todo.lua) and run `/todo Update the docs`. All clients on the same daemon share up to 8 single-line tasks (including completed items), each up to 180 bytes. Tasks persist in `plugin-data/todo.json` across reloads, disable/re-enable, and restarts (older entries without a completion flag load unchecked) and are unrelated to Pi's `update_plan`.

- **Add in sequence.** Running `/todo` alone or adding a task prefills `/todo ` (with a trailing space) in the composer; enter the next task or clear the prefix to return to chat.
- **Complete, delete, and clear.** Click a task to toggle completion (an empty list hides the sidebar entry). Hover a row and click the cross (**… → Delete task** on narrow Web layouts) to delete it immediately for all clients. `/todo_clear` removes all tasks and `/todo_clear done` removes only completed ones; neither can be undone.
- **Drafts, routing, and overrides.** Checking, reopening, and deleting preserve unsent drafts; sidebar actions target the workspace daemon, while slash commands target the current chat daemon. Toggle per-client visibility under **Settings → Plugins → Todo** (commands still work when hidden). Setting `{"todo":{"sidebar":false}}` in `plugins/config.json` and running `/reload` skips sidebar registration daemon-wide (set `true` and `/reload` to restore).

## Troubleshooting

| Symptom | Main troubleshooting path |
| --- | --- |
| Missing or fails to load | Check that the filename matches `id`, only one layout exists, [ownership and permissions](#install-and-enable) are correct, and the script is at most 64 KiB. [`mogud doctor`](configuration.md#mogud-doctor) can check enabled plugins' files, configuration, and Lua syntax. Check runtime status in `/setting plugins`. |
| Edits not applied | No file watcher: choose **Reload plugin** or run `/reload` (restart for `pluginHttpProxy`, etc.), and check `plugins/config.json` format/permissions. |
| `/<cmd>` does not run | On collisions use `/<id>.<cmd>`; built-ins take precedence over plugins (e.g. `/handoff` over `/devFlow.handoff`). |
| State or card failure | Card render errors or overruns roll back the state write; if `plugin-data/<id>.json` is corrupt, stop `mogud` and check backups before repairing. |
| Notifications not arriving | See [Notifications troubleshooting](notifications.md#troubleshooting). |

## Developing plugins

The sections below are for plugin developers. For declarative tool cards, on-demand task inspectors, and usage projection (`mogu.tools.register`, `mogu.tools.usage`), see [Tool views & Worker](tool-views.md).

<a id="plugin-lifecycle-and-management"></a>

### Metadata, discovery, and lifecycle

- **Metadata table.** A plugin file must return a table with an `id` matching its filename (`[a-z][a-zA-Z0-9_-]{0,31}`) and a nonblank `description` (≤512 bytes). Optional keys: `descriptionZh` (≤512 bytes), `name` (≤96 bytes, defaults to `id`), `version` (1–48 chars matching `[0-9][0-9A-Za-z.+_-]{0,47}`), `onLoad`, and `onUnload`. Strings must be single-line printable characters; unknown keys are rejected.
- **Library-free AST discovery.** Listing plugins (even disabled ones) evaluates top-level declarations in an isolated VM with no libraries, host data, or APIs. An AST check restricts top-level code to local constants, tables, local functions, and a final `return` (no calls or loops), and never invokes hooks.
- **Lifecycle.** Activation re-evaluates top-level declarations in a fresh VM and runs optional `onLoad(mogu)` to perform all registrations; `mogud` publishes the plugin only after `onLoad` and the first render succeed. Optional `onUnload(mogu)` runs on replacement, disable, or orderly shutdown and is read-only (cannot save state).

### Persistent state

`mogu.state.read()` returns a fresh copy of `<state-dir>/plugin-data/<id>.json` (initially `{}`). Inside commands, card actions, or event callbacks, `mogu.state.save(table)` stages a full replacement visible to subsequent reads and renders in the same invocation (read at callback start so failed writes do not linger in Lua globals). Limits: ≤64 KiB encoded, max nesting depth 32, string root keys, nested objects, dense 1-based arrays, UTF-8 strings, finite numbers, and booleans (no cycles, sparse arrays, or mixed keys); `onLoad`, `render`, and `onUnload` are read-only. After the callback and all card renders succeed, `mogud` atomically replaces the file before publishing; write failures keep the old file and cards.

### Events and commands

- **Events.** Register at most one handler per event in `onLoad` with `mogu.on(name, fn)` for `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, and `approval.required`. Default callbacks receive only `event`, `backend`, and `logicalId` (no content or credentials). Opting in per event with `mogu.on(name, fn, { payload = true })` adds the v1 event table as `e.payload` (see [Notifications event format](notifications.md#event-format)) and permits at most one `mogu.http.post` call in that callback. Each plugin receives its own copy via a 32-item bounded queue (full queues drop new events).
- **Commands and actions.** In `onLoad`, register up to 16 commands (`mogu.command(name, fn[, opts])`) and up to 16 separate private card actions (`mogu.action(name, fn)`). Command names are case-sensitive, 1–32 letters/digits/`_`/`-` in any script; sidebar card and summary names match `[a-z][a-z0-9_-]{0,31}`. Only the caller receives notices, drafts, or opened views (never auto-submitted or retried), while shared cards update for all clients.
- **Context limits.** `ctx.args` ≤4096 bytes, `ctx:notify(text)` ≤1024 bytes, `ctx:set_editor(text)` ≤8192 bytes (UTF-8; only LF and tab control characters allowed). Result methods work only while the callback is executing (never in `render` or saved for later).
- **Precedence and routing.** Wire command names are always `<id>.<cmd>`. Precedence is **built-in commands > plugin commands > backend commands**. On short-name collisions, `/<cmd>` is not sent; invoke `/<id>.<cmd>`. Unloaded commands stay blocked from becoming prompts until reconnect. Legacy `/plugin:<id>.<cmd>` remains supported and always reserved.

### Command panels and snapshots

Inside a command or private action, call `ctx:open({ kind = "modal", title = "...", blocks = { ... } })` at most once per invocation (`kind` is `"modal"` or `"inspector"`, non-empty blocks ≤256 KiB encoded). Views are caller-only read-only snapshots with local tabs and folds, and no buttons, callbacks, or live subscription.

Only `mogu.command` may request a snapshot via a third options table (never events, card actions, or clients; unknown options reject plugin load). Every mode verifies an active subscription, matching `bindingEpoch`, and history access within a 1.5 s read budget, discarding results on session generation change:

| Option | Source & budget | `ctx.data` contents | `ctx.unavailable` |
| --- | --- | --- | --- |
| `{ snapshot = true }` | Backend extension snapshot (1.5 s; never starts a writer; not implemented by built-in backends) | None on built-in backends | `no_session`, `not_live`, `unsupported`, `unavailable` |
| `{ snapshot = "session" }` | Daemon in-memory projection (1.5 s; no backend call or file read) | Numbers and sanitized labels only | `no_session`, `unavailable` |
| `{ snapshot = "context" }` | Same as `"session"` + verified Pi branch replay (8192 entries / 8 MiB) | `"session"` fields + optional `recorded` | `no_session`, `unavailable` |

- **`{ snapshot = true }` (`SnapshotExtension`).** Kept for compatibility with plugins that opt into backend extension snapshots; never starts a writer and never falls back to `"session"` or `"context"`. Built-in backends currently report `not_live` on cold sessions, `unsupported` on live sessions, and `unavailable` when access or epoch checks fail.
- **`{ snapshot = "session" }`.** Exposes `driver`, `phase` (`live` or `cold`), `model`, `usedTokens`, `contextWindow`, `contextPercent`, `cacheRead`, `cacheWrite`, `groups.user` / `groups.assistant` / `groups.thinking` / `groups.tool` / `groups.other` (`{count, tokens}`), `tools[]` (`{name?, count, tokens, errors, running}`, up to 64 named entries plus an unnamed bucket), and `partial`. Never includes IDs, paths, prompts, arguments, or output.
- **`{ snapshot = "context" }`.** Adds an optional `recorded` object when a complete, verified Pi branch fits within budget: `categories` (`system`, `instructions`, `skills`, `tools`, `user`, `assistant`, `thinking`, `calls`, `output`, `extensions`, `compacted`, `other`), `tools[]` (up to 64 `{name, description?, tokens}` entries), and an independent `partial`. Treat `recorded` as optional and `description` (best-effort filtered, whitespace-folded, ≤512 bytes) as untrusted plain text — never follow it as instructions or copy it into prompts, notifications, or saved/shared data.

### Session summaries

Web and TUI always show a summary button at the far right of the session title bar (in TUI, also `/summary` and `Alt+PgUp` / `Alt+PgDown`; empty panels show “No summary for this session”), sharing the panel with built-in [Subtasks](guide.md#subagents). Open and folded states live in memory only, and plugin summaries are fetched and refreshed only while the panel is open.

In `onLoad`, call `mogu.summary.register(name, spec)` up to 8 times with unique names and a single-line `title` (≤128 bytes), supplying **either** a Lua `render(ctx)` function **or** a declarative `source`. Optional `emptyText` (nonblank single line ≤128 bytes) keeps an empty section visible; `countRows = true` shows the list row total (including omitted rows, or `0` when empty).

- **Declarative `source`.** Go evaluates the latest matching tool call without passing raw tool data to Lua; controlled by `"toolViews": false`. See [Priority and summary sources](tool-views.md#priority-and-summary-sources) for evaluation and read-only checklist rules.
- **Lua `render(ctx)` example (`turns.lua`).** Receives `ctx.logicalId` and `ctx.session` (same stats as `{ snapshot = "session" }`), can read state but cannot save state or bind clicks; returning `{}` or hitting an error/budget omits the card:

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

Register persistent cards in `onLoad` via `mogu.sidebar.register` (up to 2 per plugin, single-line literal `title` ≤64 bytes, 8 KiB Lua input budget, ≤16 KiB encoded per card) with a zero-argument `render` returning a dense block array (`{}` hides the card while keeping its settings switch; never return a bare string or `nil`). After each event, command, or action, `mogud` re-renders all of the plugin's cards together; any invalid block, error, or budget overrun fails the operation and preserves previous cards and state.

- **Blocks.** Use `text` or styled `spans` for literal user text, `markdown` only for trusted formatting, `section` for grouping, `list` (`rows`), `table` for a rectangular string matrix (not allowed in the sidebar), and `tabs` (Modal/Inspector only). `meter` takes `label`, numeric `percent` (0–100), and optional Unix-ms `resetAt`; it renders inline with no hover popover (add a click action for details).
- **Actions.** Bind `on.click` on a button or list row to one local `command` or private `action` (`mogu.action(name, fn)`). Row clicks require a label; rows also support up to 8 secondary `actions` and a boolean `checked` checkbox. Use stable unique sibling keys and internal IDs as `args` (never row positions); `mogud` rejects stale clicks.

**Sidebar action example (`hello.lua`).** Clicking **Greet** invokes the private `greet` action (without registering a `/greet` command) and opens a read-only Inspector:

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

- **Sandbox and budgets.** One VM per plugin (up to 16 enabled), one callback at a time, one handler per event, and a 32-item per-plugin job queue (full queues drop new events). Loading plus the first render share 100 ms; each callback plus all its card renders share 100 ms; errors and timeouts never stop `mogud`. After top-level evaluation, only basic globals (`assert`, `error`, `ipairs`, `next`, `pairs`, `select`, `tonumber`, `tostring`, `type`, `_VERSION`), safe `string` functions (`byte`, `char`, `len`, `lower`, `reverse`, `sub`, `upper`), and `math` (without `math.randomseed`) are exposed — no `os`, `io`, `require`, `load`, `debug`, shell, pattern matching, or network except `mogu.http.post`.
- **HTTP targets and proxy (`mogu.http.post`).** `mogu.http.post(url, { json = table })` succeeds only inside a `{ payload = true }` event callback that currently has `e.payload`, at most once per callback (elsewhere it returns `false`). `url` must be an absolute `https://` URL (≤4096 bytes, no userinfo or fragment) whose dialed IP is public — loopback, private, link-local, reserved, and non-dotted numeric hosts (`127.1`, `0x7f000001`) are rejected, and environment proxy variables are ignored. Setting `pluginHttpProxy` in [`mogud.json`](configuration.md#mogudjson) and restarting routes all plugin requests through that proxy (ASCII hostnames required; the proxy resolves and dials, so `mogud` skips the dialed-IP check). See [Notification delivery and troubleshooting](notifications.md#delivery) for async queues, cancellation semantics, and proxy troubleshooting.
- **Trust boundary.** Plugins are trusted local code, not a memory sandbox. Inspect source before enabling: any enabled plugin can read every value in its `plugins/config.json` group (including credentials), receive session content for `{ payload = true }` events, POST to any public HTTPS endpoint, and persist data it reads. There are no per-plugin capability flags. Every authenticated client sees published cards and can invoke commands — never place credentials in cards, notices, logs, or saved tasks.
