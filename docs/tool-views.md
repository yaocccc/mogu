# Declarative tool views: Lua reference

[简体中文](tool-views.zh-CN.md) · [Install and enable plugins](guide.md#install-and-enable-plugins) · [Inspect results](guide.md#inspect-tool-results) · [Client protocol](protocol.md#declarative-tool-views)

A tool view describes an **existing tool call**. It does not register a backend tool, run a command or change the conversation. Lua supplies a table once, in `setup`. The daemon validates and freezes it, then evaluates it against live and historical items without calling Lua or passing the tool payload to the plugin. Clients opt in to resolved display data, not templates.

## Try review.lua

[Install](guide.md#install-and-enable-plugins) [review.lua](../examples/plugins/review.lua) as `<state-dir>/plugins/review.lua`, enable `review` on the daemon, and open a Pi or Codex conversation containing a matching tool. For example, these are fields of a tool item, **not** a command to send:

```json
{
  "toolName": "acme.review",
  "arguments": {"target":"src/parser.go","focus":"Empty input"},
  "details": {
    "verdict":"changes_requested",
    "findings":[{"severity":"error","location":"src/parser.go:12","message":"Check length before indexing."}]
  },
  "text": "One issue found."
}
```

Expect **Review · src/parser.go**, a warning badge, the focus and a finding with its location. The card lists at most three findings. If `details.findings` is missing, it previews two lines of output instead. The inspector includes the target, focus, longer list and output. Switch to **Show raw** to check the source. The devFlow `/review` prompt alone does not produce this tool.

## Try worker.lua

[worker.lua](../examples/plugins/worker.lua) is the only Pi Worker view. Mogu has no built-in one and never installs or enables the example. [Install](guide.md#install-and-enable-plugins) it as `<state-dir>/plugins/worker.lua` and enable the ID `worker` (shown as **Worker**); the guide lists the [exact commands](guide.md#pi-worker-example). Plugin settings then list `pi:worker` and the subsession method `worker.transcript`.

It registers one declaration: driver `pi`, tool `worker`, guarded by `details.kind == "worker-ui"`. Its card, task index and usage read only the snapshot that the Pi Worker extension saves in `details`, never the arguments, output text or conversation. The extension, not Mogu, defines fields such as `details.tasks`, `transcript` and `usage`; read the example for the paths it uses.

- **Card and details.** The card header counts tasks by mode, for example `worker 3 executor 1 review · 41s`, and the card shows control errors and up to twelve tasks. Each task takes one line, for example `✓ Task title bash command=ls…      normal · 14 turns · ↑420K ↓68K · 12m55s`. In Worker 1.0.3 the `marker` icon replaces the visible status (`markerLabel` keeps it for screen readers and hover): green `✓` when done, an accent-colored loading indicator while running, red `!` when failed or blocked. The `hint` follows the title without a separator and is the first line of the last activity's label and detail, whatever its type: not necessarily arguments, possibly a tool result summary or non-tool activity, omitted when there is none. The right side shows preset · turns · `↑` input of the latest completed model call (`.usage.lastInput`, not cumulative) and `↓` cumulative output (`—` when missing) · elapsed time. Timers use the recorded finish or snapshot time when available; only running tasks without a sample use the live clock. Worker 1.0.4 sets `genericDetail = true`: the batch opens the host's generic tool details. Its `detail` remains a task index for recordings, `header`, `intro` and fallbacks, with each task's activity and selected report fields.
- **Recordings.** `subsession.rpc = "worker.transcript"`. Rows open with `open.subsession` (`ref = ".transcript"`, `index = ".index"`, `model = ".modelId"`, active while queued, running, cancelling or retrying). Task details start with two `field` blocks in `subsession.header`: **Model** (`.modelId`) and **Thinking** (`.thinking`). Both paths read top-level fields on the snapshot task. Missing values are omitted, never inferred from the preset. Model shows the assigned model during execution and prefers the model returned by the child process afterward. Thinking shows the level set for the Worker. Neither field is added to the card or individual request or report messages. When the recording lacks a task prompt, `intro` supplies the objective, paths, acceptance criteria and other context. An unavailable or incomplete recording also shows any activity and report from the detail row.
- **Usage.** `usage.live` feeds working totals during a run; `usage.final` adds finished tasks (`completed`, `failed`, `blocked`, `cancelled`) to Dashboard statistics.

Without the plugin, or with its tool views turned off, a Pi `worker` call uses the generic card, offers no recording and adds no task usage. Codemode calls such as `tools.worker(...)` are listed like any other nested call with their original arguments; there is no Worker-specific formatting. Codex collaboration uses the separate [built-in template](#built-in-templates-and-precedence).

## Register a view

For a different tool, a complete plugin in `plugins/tiny.lua` could be:

```lua
return {
  id = "tiny",
  setup = function(mogu)
    mogu.tools.view({
      driver = { "pi", "codex" },
      tool = "inspect",
      card = {
        title = { "Inspect · ", { path = "arguments.file", default = "file", code = true } },
        blocks = { { kind = "output", max_lines = 2 } },
      },
      detail = { { kind = "output" } },
    })
  end,
}
```

- `mogu.tools.view(table)` takes exactly one data table during `setup` and returns nothing. Use string-keyed objects and dense arrays starting at 1, not functions, cycles, empty tables or mixed keys. Reusing local tables is fine; later mutations have no effect.
- `driver` is a nonempty array of distinct `"pi"` and/or `"codex"`. `tool` is the case-sensitive name after the last dot, matching `[A-Za-z0-9_-]{1,128}`. For example, `acme.review` matches `review`. For Codex MCP use the exact `server/tool` name (each component follows the same identifier rule); neither server nor tool is stripped for lookup. Selection uses the item's driver, not the next model selection.
- Supply `card` (optional `title`, `badge`, `blocks`), `detail` (block array), or both. `expanded=true` suggests an expanded card. Optional top-level boolean `genericDetail=true` opens the host's generic tool details instead of `detail`; `detail` is still projected for subsession rows, headers, intros and fallbacks. Optional `when` gates the declaration. Optional `subsession` and `usage` are described below.
- At most 16 declarations per plugin. Repeating a `driver:tool` key in one plugin is an error. Across plugins the lexically smallest plugin ID wins per key, **before** testing `when`. A false guard does not try the next plugin or the built-in template. Settings list active declarations and subsession methods, including shadowed keys.
- To disable only a plugin's tool views, set its group in `plugins/config.json`, for example `{"review":{"toolViews":false}}`, then run `/reload`. This removes the plugin's views, subsession readers and usage rules without disabling its other features. Keys it no longer declares fall back to another plugin or a built-in template, if any.

## Built-in templates and precedence

mogud embeds templates written in the same grammar. They apply even when no plugin is enabled and report the source `@host`. Currently there is only one. Plugin IDs must start with a lowercase letter, so `@host` is reserved and cannot be configured.

| Key | Provides |
| --- | --- |
| `codex:worker` when `details.kind` is `worker-ui` | Card and details for native Codex collaboration, independent of `worker.lua`. |

- Built-in templates only display. They declare no subsession or usage, so they never read recordings or count tokens. There is no `pi:worker` template, and none for other tools such as `ask_question`, `web_search`, `fetch_content`, `get_search_content`, `source_check`, `web_enable`, `obs_recall` or `update_plan`: without a plugin view they use generic details. `ask_question` has no dedicated card or details; only its question dialog remains. Codemode and native operations keep their own views.
- For each `driver:tool` key, the winning enabled plugin replaces the whole built-in template, even when its guard fails or it omits a card or details. Nothing is merged. Where a built-in template exists, disable that plugin or its tool views to return to it.
- Tools without any view, such as edits, diffs, images and shell output, keep the client's own rendering. Clients that do not request `toolDisplay` receive no `display`, built-in or not, and show the generic details.

## Paths, conditions and values

Paths are literal object lookups rooted at `arguments` or `details`. Inside a row, `.` means its value and `.name` a field on it. No indexing, wildcards, interpolation or parent traversal. Use at most eight dot-separated components including the root (empty for relative paths); field names follow the tool-name character and length limits. Missing and JSON null are treated as absent.

A condition is `{path=".status", eq="done"}` with exactly one of `eq`, `ne`, `["in"]` (array of scalars) or `exists` (boolean). Compare strings, numbers or booleans without type conversion. Missing values satisfy `ne`, not `eq` or membership. Combine conditions with `{all={...}}` or `{any={...}}`. Quote `in` as shown because it is a Lua keyword.

A **value** is a literal string, an ordered array of values to concatenate, or one of these expressions:

| Expression | Result |
| --- | --- |
| `{text="Failed", tone="danger", bold=true}` | Literal span. Styles on span-producing expressions: boolean `bold`, `italic`, `underline`, `strike`, `code`; `tone` is `default`, `muted`, `dim`, `accent`, `success`, `warning` or `danger`. |
| `{path=".size", format="tokens", default="—"}` | Default format `text` shows scalars. `preview` takes a string or the string at array index 0, trims whitespace and shows the first line, up to 96 Unicode code points, adding `…` when clipped. `tokens` abbreviates nonnegative numbers; `tokens_k` (DSL only) rounds them to whole thousands with an uppercase `K` (`0` → `0K`, below 500 → `<1K`, `650` → `1K`, `2400` → `2K`, millions stay in `K`); `duration` takes nonnegative integer milliseconds, `time` formats Unix milliseconds as UTC RFC 3339, `json` compacts JSON while preserving existing Unicode escapes. Use `text` on strings or list elements for readable text. Empty results use the optional default value. |
| `{path=".checks", format="lines"}` | Shows a string as text or an array as one `•` entry per value. Skips blank strings, nulls and empty arrays. Other values, including nested arrays, retain their JSON representation. |
| `{path=".status", map={done={text="Done",tone="success"}}, default="Other"}` | Instead of `format`, map text to literal strings or literal spans. Unmapped text uses `default` if given, otherwise passes through. |
| `{first={{path=".title"}, "Untitled"}}` | First alternative producing spans or a timer. |
| `{count="details.jobs", where={path=".done",eq=true}}` | Number of array elements matching the optional condition. |
| `{last=".activities", where={path=".type",eq="tool"}, select=".label", format="preview", tone="accent"}` | Searches the array at the required `last` path from the end for the last element matching the optional `where` (relative to the element), and shows only that element’s required `select` field (relative path or `.`). Produces nothing when there is no value or match. Accepts the same `format` and styles as `path`, but not `map` or `default`. A daemon without `last` rejects the declaration: upgrade and restart mogud before updating the plugin. |
| `{countBy="details.tasks", key=".mode", missing="task"}` | Groups non-null elements of the array by the relative `key` field in order of first appearance and shows each group as `<count> <key>`, for example `3 executor 1 review`. Keys must be nonempty short identifiers. Elements with a missing or invalid key use the optional literal `missing`, or are skipped when it is not set. More than 64 groups make the whole expression fall back. Produces nothing when the result is empty. Accepts span styles. |
| `{elapsed={from=".started",to=".ended"}}` | First valid timer per card or row, not inline text. Positive Unix milliseconds; missing or nonpositive finish means running. Use in card or row scope, not a standalone detail field. |

## Blocks

Use arrays of blocks for `card.blocks`, `detail`, section and row bodies, and subsession headers and introductions. Every block has a `kind` and may have `when`.

| `kind` | Fields |
| --- | --- |
| `line`, `heading`, `field` | Respectively `spans`, `text`, or `label` and `value`, each a value expression. Labels become plain text. |
| `text`, `markdown`, `code` | `value`; only `text` retains span styles. Markdown supports inline emphasis, bold, strike and code only, not HTML or active links. |
| `output` | The item's text output, no path or value. Like the previous three kinds, accepts `max_lines` (1–65,536). |
| `section` | `title` (plain label after evaluation), `blocks`, optional `collapsed` boolean. |
| `list` | `each` (array path), `row` table, optional `max_rows` (1–64, default 64). At most two list levels. A row can have `when`, `spans`, `meta`, `marker`, `markerLabel`, `hint`, `blocks`, `collapsed`, `open`. `marker` (leading mark or icon) and `hint` (truncatable text after the title; does not affect the child page title) are value expressions; `markerLabel` is also a value expression, evaluated to plain text and used only as the marker's screen-reader and hover label. When the concatenated text of the `marker` spans is exactly `[loading]` (no extra whitespace), clients draw an animated loading indicator in the accent color instead (spinning on Web, braille animation in the TUI; clients that cannot animate may show a static fallback), regardless of tool name or `markerLabel`; the same text elsewhere, such as the title or blocks, is shown literally. Filtering precedes the row limit. |

Any plugin can set `list.row.collapsed = true` to show a title (required `spans`) and optional summary (`hint`) initially. Expand the row to see its `blocks` of any supported kind. A collapsed row cannot also declare `open`.

## Read-only subsession

This example goes inside `setup` for a Pi tool whose extension implements the [v1 recording bridge](protocol.md#subsession-bridge-v1). It is not a bundled tool. The declaration must include `pi`; Codex rows never get recording actions.

```lua
mogu.tools.view({
  driver = { "pi" }, tool = "audit",
  when = { path = "details.kind", eq = "audit" },
  subsession = {
    rpc = "audit.transcript",
    collapseTools = true,
    messages = {
      assistant = {
        source = "json_line", when = { path = ".kind", eq = "audit" },
        blocks = { { kind = "text", value = { path = ".checks", format = "lines" } } },
      },
    },
    intro = { { kind = "text", value = { path = ".summary" } } },
  },
  card = {
    title = { "Audit · ", { count = "details.jobs" } },
    blocks = { {
      kind = "list", each = "details.jobs",
      row = {
        spans = { path = ".title" }, meta = { path = ".status" },
        open = { subsession = {
          ref = ".recording", index = ".id", model = ".engine",
          active = { path = ".status", ["in"] = { "queued", "running" } },
        } },
      },
    } },
  },
})
```

- `subsession.rpc` is fixed by the plugin, not a tool argument or client input. The daemon projects optional `subsession.header` and `intro` together in detail mode against the selected task row. Both allow lists but no further `open`. Both clients show `DisplayOpen.header` (`[]DisplayBlock`) once at the top of the subsession page, before `intro`. It scrolls with the page and remains included even when a user message in the recording replaces `intro`. Without a recording, `intro` can still explain the task.
- Any Pi subsession can opt into either layout independently. `collapseTools = true` initially folds recorded tool calls and results. Without these options, the recording looks as before.
- Under `subsession.messages`, set `user`, `assistant` or both. Each requires `source`, `when` and `blocks`. `json` requires the whole message to be a JSON object satisfying `when`; `json_line` takes the first line that is a JSON object satisfying `when`. Use only relative paths into that object (or nested rows), not parent arguments or snapshot details. `output` means the matched JSON; `open` is not allowed. The original message remains expandable; no match or empty layout leaves ordinary text.
- `row.open.subsession.ref` is required and points to a descriptor such as `{"version":1,"id":"457fa3eb-c96e-4a15-897b-23f68c0951cc"}`. A missing recording yields `not_recorded`; malformed descriptors yield `invalid` when addressed by task. Neither a path nor an arbitrary RPC is accepted.
- Optional `index` points to a unique nonnegative integer; absent values use the zero-based original array position. Invalid indices suppress the action. The first matching occurrence of an index wins (card before detail). Optional `model` points to a string. Supply an `active` condition for tasks still producing records; absent means inactive.
- The daemon rediscovers eligible rows from **details only**, respecting guards and row limits. Use details, not arguments, for all paths and conditions required by this lookup, including the top-level guard. Registration rejects argument dependencies here and in usage rules. Opening and polling use [the existing read-only method](protocol.md#7-subsession-conversations); rendering a card does not start Pi or read recordings.

## Usage projection

Define this table before registering `audit` above, then add the optional field `usage = usage` to that declaration. This maps Pi tool snapshots, not deltas. It works independently of client display opt-in and does not subscribe to plan usage, read recordings or change native Codex accounting.

```lua
local usage = {
  each = "details.jobs", index = ".id", batch = { "details.group", "details.batchId" },
  live = { input = ".stats.lastInput", output = ".stats.output", turns = ".stats.turns" },
  final = {
    when = { path = ".status", eq = "completed" },
    usage = ".stats", at = ".ended", model = ".engine",
  },
}
```

- Require `each`, `index` and at least one of `live` or `final`. Use stable, unique nonnegative integer indices. The key uses tool name, first nonempty `batch` string (otherwise tool call ID) and index. Without either ID nothing counts. IDs must be safe and at most 4,096 bytes. Missing indices default to zero for live data only; invalid indices are skipped.
- `live` requires all three paths. During a run, working totals use the latest input (can shrink), highest cumulative output, and ignore snapshots with a lower turn count. Counters must be nonnegative integers; missing or invalid values read as zero. The observer uses the declarations selected at run reset.
- `final` requires a row condition `when` and a path to a native `usage` object. Supply nonnegative integer `turns`, `input`, `output`, `cacheRead`, `cacheWrite` as available. Optional `model` drops the provider prefix. `at` is a positive Unix millisecond timestamp: required for a nonempty batch ID, otherwise the containing entry time is the fallback.
- `batch`, `final.model`, `final.at` and `final.usage` accept a path or ordered path array. For usage, the first present object must be valid; a fallback object with zero turns and no positive token counters is ignored. Dashboard history deduplicates by tool, task identity and timestamp. Changing declarations can rescan unchanged Pi history; disabling a plugin does not erase activity already recorded.
- Each token counter is capped at one billion and turns at one million. A projection allows up to 256 live and final records combined, 256 bytes per model name and 64 KiB each for raw projection data and encoded JSON. Exceeding the projection budget drops the entire batch, not just its tail.

## Limits and troubleshooting

- Each declaration: 64 KiB encoded, at most 2,048 JSON values and 256 declaration nodes (including array entries and literal map spans), JSON encoder depth 32. Only the 256-node limit is counted separately for `subsession.messages` (both roles together). Unknown fields, unsupported types, unsafe control characters and invalid branches fail registration even if hidden by a condition. An uncaught registration error appears as a `setup` failure. Check [plugin status and reload](guide.md#reload-plugins-and-settings). A failed reload keeps the previous working plugin; a failed first load provides no view.
- Each input JSON document (`arguments`, `details`): 2 MiB, 65,536 values, depth 64. Evaluation has a 65,536-step and 4 MiB work budget. Encoded card and detail limits are 8 KiB and 64 KiB; with `genericDetail`, an oversized card first shares repeated row styles, without dropping text or rows. Use row and line limits. Oversized detail content is replaced by an ellipsis, preserving task actions where possible. If the index itself exceeds the limit, the card remains available. Raw tool results are unchanged. No match, failed guard or empty display also leaves ordinary rendering in place.
- Recording layouts: the daemon tries retained messages newest first (up to 2 MiB of text per message), sharing 65,536 steps and 4 MiB of work across the batch. Each encoded `display` must fit 64 KiB and the remaining recording reply budget. Layouts never displace original text.
- Disabling the plugin removes its declarations. Subsession readers and usage exist only in active plugin declarations; Mogu has no built-in reader or usage rule for any tool, including Pi `worker`. Without a declaration, rows offer no recording and nothing counts.

Implementation: [registration](../internal/daemon/plugin/tool_views.go), [declaration grammar](../internal/daemon/toolview/compile.go), [usage](../internal/daemon/toolview/usage.go), [wire types](../internal/view/tool_display.go).
