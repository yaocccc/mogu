# Declarative tool views: Lua reference

[简体中文](tool-views.zh-CN.md) · [Install and enable plugins](guide.md#install-and-enable-plugins) · [Inspect results](guide.md#inspect-tool-results) · [Client protocol](protocol.md#declarative-tool-views)

A tool view describes an **existing tool call**. It does not install a tool, run commands or change the conversation. Lua builds plain tables in `onLoad`. The daemon validates and freezes them, then evaluates live updates and history **without running Lua** or sending tool data to the plugin. Clients that opt in render results, not templates. Other clients keep their native rendering.

| One table per call | Purpose |
| --- | --- |
| `mogu.tools.register` | A summary card and optional [named views](#cards-and-named-views) for Pi or Codex. |
| `mogu.tools.usage` | [Working and Dashboard totals](#usage-projection) from Pi snapshots, independent of display. |
| `mogu.tools.transcript` | A [read-only Pi recording](#read-only-subsession) reader and optional message layouts. |

**Migration.** Replace `setup` and `mogu.tools.view` with `onLoad` and `mogu.tools.register`. Move prebuilt `detail` content into named `views` and replace `row.open` with `row.on.click`. Remove `genericDetail`: the host always keeps its native tool details. Register embedded `usage` and `subsession` separately with `mogu.tools.usage` and `mogu.tools.transcript`. There is no compatibility adapter.

## Try review.lua

[Install](guide.md#install-and-enable-plugins) [review.lua](../examples/plugins/review.lua) as `<state-dir>/plugins/review.lua`, enable `review` on the daemon, and open a Pi or Codex conversation containing a matching tool. For example, these are fields of a tool item, **not** a command to send:

```json
{
  "toolName": "review",
  "arguments": {"target":"src/parser.go","focus":"Empty input"},
  "details": {
    "verdict":"changes_requested",
    "findings":[{"severity":"error","location":"src/parser.go:12","message":"Check length before indexing."}]
  },
  "text": "One issue found."
}
```

The card shows **Review · src/parser.go**, a warning badge, the focus and up to three findings with locations. If `details.findings` is absent, it previews two lines of output instead. Select **Open report** to load the target, focus, longer list and output in the Inspector. Use the separate native tool details to check the original. The devFlow `/review` prompt alone does not produce this tool.

## Try worker.lua

[Install](guide.md#install-and-enable-plugins) [worker.lua](../examples/plugins/worker.lua) as `<state-dir>/plugins/worker.lua` and enable `worker` (**Worker**); see the [exact commands](guide.md#pi-worker-example). Settings list `pi:worker` and `worker.transcript`. Each declaration checks `details.kind == "worker-ui"`. The **WORKERS** summary lists up to 12 running tasks from the latest batch, with their titles and presets. If none are running, it shows **WORKERS 0** and `No running worker`. The Pi extension defines the snapshot fields, not Mogu.

1. **Batch card.** Counts tasks by mode, shows control errors and lists up to 12 tasks. The status marker, title and last activity preview sit beside preset, turns, latest input (`↑`, `.usage.lastInput`), cumulative output (`↓`) and elapsed time. The preview may be a result or other activity, not necessarily arguments. Timers prefer saved finish or snapshot times.
2. **Select a task.** The Inspector uses its saved `.index`, not its position in `details.tasks`. It shows the objective, status, model, thinking level, usage, constraints, activity counts, last five activities and selected report fields as available. Activities use `.id` for identity. Expand their text locally, even without a recording.
3. **Select Full transcript** (**F8 · Full recording** in the TUI) if offered. Only this step requests the recording. Request and report layouts format recorded messages; they do not populate the task snapshot.

Separately, live usage contributes to working totals; `completed`, `failed`, `blocked` and `cancelled` tasks can contribute to Dashboard history. Mogu does not install or enable this example automatically. Without these or equivalent declarations, Pi `worker` uses a generic card with no recording or task usage. Codemode nested calls retain their ordinary presentation. Codex collaboration uses a separate [built-in template](#built-in-templates-and-precedence).

## Register a view

Save this complete plugin as `plugins/audit.lua`. It expects an existing Pi tool named `audit` with `details.kind` set to `"audit"` and a `details.jobs` array. For example, a job with `{"index":7,"title":"Parser","summary":"Passed"}` opens **Parser** and shows **Passed**. Omit the last two calls if the tool supplies neither usage nor a recording bridge.

```lua
return {
  id = "audit",
  description = "Inspect audit jobs, reports and recordings.",
  onLoad = function(mogu)
    local driver = { "pi" }
    local match = { path = "details.kind", eq = "audit" }
    local jobs = "details.jobs"
    local title = { path = ".title", default = "Job" }

    mogu.tools.register {
      driver = driver, tool = "audit", when = match,
      card = {
        title = { "Audit · ", { count = jobs } },
        blocks = {
          { kind = "button", key = "report", label = "Open report",
            on = { click = { view = "report" } } },
          { kind = "list", each = jobs, max_rows = 12, row = {
            key = ".index", spans = title, meta = { path = ".status" },
            on = { click = { view = "job", label = "Open job" } },
          } },
        },
      },
      views = {
        report = { title = "Report", blocks = { { kind = "output" } } },
        job = {
          each = jobs, key = ".index", title = title,
          blocks = {
            { kind = "text", value = { path = ".summary" } },
            { kind = "list", each = ".activities", tail = 5, row = {
              key = ".id", spans = { path = ".label" }, collapsed = true,
              blocks = { { kind = "text", value = { path = ".detail" } } },
            } },
          },
        },
      },
    }

    mogu.tools.usage {
      driver = driver, tool = "audit", when = match,
      each = jobs, index = ".index", batch = "details.batchId",
      live = { input = ".stats.lastInput", output = ".stats.output", turns = ".stats.turns" },
      final = {
        when = { path = ".status", eq = "completed" },
        usage = ".stats", at = ".finishedAt", model = ".engine",
      },
    }

    mogu.tools.transcript {
      driver = driver, tool = "audit", when = match,
      each = jobs, index = ".index", ref = ".recording", rpc = "audit.transcript",
      active = { path = ".status", ["in"] = { "queued", "running" } },
      model = ".engine", collapseTools = true,
      header = { { kind = "field", label = "Model", value = { path = ".engine" } } },
      intro = { { kind = "text", value = { path = ".objective" } } },
      messages = {
        assistant = {
          source = "json_line", when = { path = ".kind", eq = "audit" },
          blocks = { { kind = "text", value = { path = ".checks", format = "lines" } } },
        },
      },
    }
  end,
}
```

- The plugin must return its `id` (the file stem) and `description`. Each registration function takes exactly one data table during `onLoad` and returns nothing. Use string keys for objects and dense arrays starting at 1. Avoid functions, cycles, empty tables and mixed keys. Reusing local tables is fine; changes after registration have no effect.
- Every declaration has its own `driver`, `tool` and optional `when` guard. Use a nonempty array of distinct drivers (`"pi"`, `"codex"`); recordings require `{ "pi" }`. Match the item's driver, not the next model choice.
- `tool` matches the case-sensitive name after the last dot: `acme.review` matches `review`. Identifiers match `[A-Za-z0-9_-]{1,128}`. Only Codex accepts an exact MCP address `server/tool`; both parts must be identifiers and neither is stripped.

## Built-in templates and precedence

Each plugin can register **16 declarations in total**. Within a plugin, repeating a `driver:tool` key **for the same kind** is an error, even with different guards. Across plugins the lexically smallest plugin ID wins for each kind and key **before** testing `when`. A false guard does not try the runner-up. One plugin can supply the card, another the usage and a third the recording reader. A card grants neither permission to read recordings nor access to session history.

The only built-in template is [Codex collaboration](../internal/daemon/toolview/defaults/collab.json): `codex:worker` with `details.kind` equal to `worker-ui`. It supplies a card and a named task view, not usage or recordings. Its source `@host` is reserved, not a configurable plugin. A winning plugin card replaces the entire template even if its guard fails. No other tool, including `pi:worker`, has a built-in template. Native rendering such as diffs, images and the `ask_question` dialog remains available.

Settings list declared keys and RPC names, including shadowed ones. To keep a plugin's other features, set its group in `plugins/config.json`, for example `{"review":{"toolViews":false}}`, then run `/reload`. This removes all three kinds for that plugin, as does disabling the plugin. Other winners or the built-in card can take over.

**Session summary sources.** [updatePlan.lua](../examples/plugins/updatePlan.lua) uses `source = {driver = {"pi"}, tool = "update_plan", card = {blocks = blocks}}` instead of a Lua renderer in `mogu.summary.register`. A top-level `when` is optional. Sources count against the separate summary limit and do not compete for the keys above. `toolViews:false` disables sources but not Lua summaries.

The host selects only the newest call to that tool among the last 8192 items, without passing raw data to Lua. Missing data, a failed guard, empty blocks or blocks exceeding 8 KiB omit the card without trying older calls. The `card` accepts only read-only `blocks`: no clicks, collapsing or row keys. Timers require a row.

## Cards and named views

`mogu.tools.register` requires `card`. Give it a `title`, `badge` or `blocks`, in any combination. Top-level `expanded=true` suggests starting expanded. Only the summary is evaluated initially. Put longer content under `views`, indexed by identifier. Each view needs a `title` and `blocks`.

- **Whole call:** a `button` opens a view without `each` or `key`. Give the button a unique, stable identifier `key` and `on.click.view`. Its visible `label` doubles as `on.click.label` if omitted there, and vice versa.
- **One row:** the card list's `each` and relative `row.key` must exactly match the view's `each` and `key`. Supply `row.on.click.view` and `row.on.click.label`. Both title and body see the selected row. Click labels and button labels are nonblank literal strings of at most 256 bytes.
- **Only the card can link.** Use buttons outside lists or clicks on first-level rows, including inside sections. No nested actions, commands, Lua callbacks or links from one view to another.

Use a stable source ID, never an array position. A row key may resolve to a nonnegative integer or a nonblank, control-free string of at most 128 bytes. Keep its type stable: `7` and `"7"` collide for uniqueness, but changing type invalidates the old target. Uniqueness is checked across the **entire source array**, including filtered and omitted rows. Missing, invalid or duplicate keys leave rows readable but unkeyed, with no click target. Unkeyed activity rows can expand locally but must not inherit fold state across snapshots.

On click, the daemon rechecks the subscription, current binding, history access and parent item, then reevaluates the card to verify the target is still visible. It evaluates **only the requested view** against current data in a read-only Inspector, without starting a writer or reading a recording. Reordering does not change task identity. After updates or reconnects, use the current card for the same session, plugin, parent and key. A hidden, stale or unauthorized target cannot be recovered by guessing a position. Native tool details remain a separate way to inspect the original.

## Paths, conditions and values

Paths are literal object lookups rooted at `arguments` or `details`. Inside a row, `.` means its value and `.name` a field on it. No indexing, wildcards, interpolation or parent traversal. Use at most eight dot-separated components including the root (empty for relative paths); field names follow the tool-name character and length limits. Missing and JSON null are treated as absent.

A condition is `{path=".status", eq="done"}` with exactly one of `eq`, `ne`, `["in"]` (array of scalars), `exists` or `nonBlank` (both boolean). `nonBlank=true` requires a string containing a non-whitespace character. Compare strings, numbers or booleans without type conversion. Missing values satisfy `ne`, not `eq` or membership. Combine conditions with `{all={...}}` or `{any={...}}`. Quote `in` as shown because it is a Lua keyword.

A **value** is a literal string, an ordered array of values to concatenate, or one of these expressions:

| Expression | Result |
| --- | --- |
| `{text="Failed", tone="danger", bold=true}` | Literal span. Styles on span-producing expressions: boolean `bold`, `italic`, `underline`, `strike`, `code`; `tone` is `default`, `muted`, `dim`, `accent`, `success`, `warning` or `danger`. |
| `{path=".size", format="tokens", default="—"}` | Default format `text` shows scalars. `preview` takes a string or the string at array index 0, trims whitespace and shows the first line, up to 96 Unicode code points, adding `…` when clipped. `tokens` abbreviates nonnegative numbers; `tokens_k` (DSL only) rounds them to whole thousands with an uppercase `K` (`0` → `0K`, positive values below 500 → `<1K`, `650` → `1K`, `2400` → `2K`, millions stay in `K`); `duration` takes nonnegative integer milliseconds, `time` formats Unix milliseconds as UTC RFC 3339, `json` compacts JSON while preserving existing Unicode escapes. Use `text` on strings or list elements for readable text. Empty results use the optional default value. |
| `{path=".checks", format="lines"}` | Shows a string as text or an array as one `•` entry per value. Skips blank strings, nulls and empty arrays. Other values, including nested arrays, retain their JSON representation. |
| `{path=".status", map={done={text="Done",tone="success"}}, default="Other"}` | Instead of `format`, map text to literal strings or literal spans. Unmapped text uses `default` if given, otherwise passes through. |
| `{first={{path=".title"}, "Untitled"}}` | First alternative producing spans or a timer. |
| `{count="details.jobs", where={path=".done",eq=true}}` | Number of array elements matching the optional condition. |
| `{last=".activities", where={path=".type",eq="tool"}, select=".label", format="preview", tone="accent"}` | Searches the array at the required `last` path from the end for the last element matching the optional `where` (relative to the element), and shows only that element’s required `select` field (relative path or `.`). Produces nothing when there is no value or match. Accepts the same `format` and styles as `path`, but not `map` or `default`. If the selected field is absent, it does not search earlier matches. |
| `{countBy="details.tasks", key=".mode", missing="task"}` | Optional `when` gates the whole expression, not individual elements. Groups non-null elements of the array by the relative `key` field in order of first appearance and shows each group as `<count> <key>`, for example `3 executor 1 review`. Keys must be nonempty short identifiers. Elements with a missing or invalid key use the optional literal `missing`, or are skipped when it is not set. More than 64 groups make the whole expression fall back. Produces nothing when the result is empty. Accepts span styles. |
| `{elapsed={from=".started",to=".ended"}}` | First valid timer per card or row, not inline text. Positive Unix milliseconds; missing or nonpositive finish means running. Use in card or row scope, not a view title, marker or hint. |

## Blocks

Use block arrays in cards, named views, sections, rows, recording headers, introductions and message layouts. Each block requires `kind` and accepts an optional `when`. Tool declarations support only the following kinds:

| `kind` | Fields |
| --- | --- |
| `line`, `heading`, `field` | Respectively `spans`, `text`, or `label` and `value`, each a value expression. Labels become plain text. |
| `text`, `markdown`, `code` | `value`; only `text` retains span styles. Markdown supports inline emphasis, bold, strike and code only, not HTML or active links. |
| `output` | The item's text output, no path or value. Like the previous three kinds, accepts `max_lines` (1–65,536). |
| `section` | `title` (plain label after evaluation), `blocks`, optional `collapsed` boolean. |
| `button` | Card only: `key`, `on.click` and optional `label`. |
| `list` | `each` (array path), `row` table, optionally `max_rows` or `tail`, never both. |

Lists filter by `row.when` first. `max_rows` takes the first matches (default 64); `tail=5` takes the last five matches **in source order**, without sorting by time. Both limits accept 1–64. Use at most two list levels. A row-scoped view, recording header or introduction starts one level down.

- `spans` supplies the row title, `meta` secondary text, `marker` a leading icon and `hint` a short preview. All take value expressions. `markerLabel` becomes the marker's plain-text hover and accessibility label. Only an exact `[loading]` in `marker` requests a loading indicator; elsewhere it is literal text.
- Clients render a list as a read-only checklist only if every row contains just body text and a marker, with no actions or other content. Every marker must be exactly `✓`, `☐`, or `[loading]`. The first two display as checked and unchecked boxes; `[loading]` replaces the box with a loading indicator. Only untruncated summary cards containing just one read-only checklist show completion progress. Both clients can collapse any summary card.
- `row.key` identifies the row. Choose `row.on.click` for a named view or `row.collapsed=true` with required `spans` to fold existing `blocks`. They cannot be combined. Expanding an activity reveals data already loaded; there is no per-activity read.

## Read-only subsession

`mogu.tools.transcript` is independent of the card. Use it only for Pi tools whose extension implements the [v1 recording bridge](protocol.md#subsession-bridge-v1). The reader does not itself create a button.

- **Find the task.** Supply `each`, relative `index` and `ref` paths, and a fixed `rpc` matching `^[a-z][a-z0-9_]*\.transcript$` (at most 128 bytes). Extraction, including the top-level `when`, optional `active` condition and `model` path, can depend only on `details` and its rows. Mark tasks that may still produce messages as active; the default is inactive.
- **Offer a recording.** The selected view's `each` and `key` must match the reader's `each` and `index`. The row must be among the first 64 source entries, with an explicit nonnegative integer index unique across the whole array. No positional fallback. `ref` must point to a native v1 recording descriptor, not a filename. The daemon hides this reference from display paths. An eligible Pi task can offer a separate full recording action; missing or malformed references do not prevent inspecting the task.
- **Read only on explicit selection.** The Inspector contains no recording messages. The [native reader](protocol.md#7-subsession-conversations) checks permission, session binding and descriptor again. A read requires a matching grant from the current running Pi session. History alone cannot grant access, and opening a card or view never launches Pi. If replay is unavailable or incomplete, the snapshot and original tool details remain independent.
- **Page layout.** Optional `header` and `intro` are display blocks scoped to the selected task, so they can also use `arguments`. The header precedes the introduction and remains visible on the page even when a recorded user message makes the introduction redundant. Set `collapseTools=true` to fold recorded tool calls and results initially.

`messages` may define `user`, `assistant` or both. Each requires `source`, `when` and `blocks`. Use `json` for a whole message that is one matching JSON object, or `json_line` for the first line that is a matching object. Paths must be relative to that object or nested rows; `output` means the matched JSON. No parent arguments, snapshot access or click actions. Original text remains available and is the fallback for unmatched, empty or over-budget layouts.

## Usage projection

`mogu.tools.usage` maps snapshots, not deltas. Use `driver = { "pi" }` for accounting. All extraction paths and conditions must use `details` or its rows. The daemon accounts for Pi events and history even if nobody opens a card. This neither reads recordings nor subscribes to plan quotas or changes native Codex statistics.

- Require `each`, `index` and at least one of `live` or `final`. Use stable, unique nonnegative integer indices. The key uses tool name, first nonempty `batch` string (otherwise tool call ID) and index. Without either ID nothing counts. IDs must be safe and at most 4,096 bytes. Missing indices default to zero for live data only; invalid indices are skipped.
- `live` requires `input`, `output` and `turns` paths. During a run, working totals use the latest input (can shrink), highest cumulative output, and ignore snapshots with a lower turn count. Counters must be nonnegative integers; missing or invalid values read as zero. The observer uses the declarations selected at run reset.
- `final` requires a row condition `when` and a path to a native `usage` object. Supply nonnegative integer `turns`, `input`, `output`, `cacheRead`, `cacheWrite` as available. Optional `model` drops the provider prefix. `at` is a positive integer Unix timestamp in milliseconds (up to 253402300799999): required for a nonempty batch ID, otherwise the containing entry time is the fallback.
- `batch`, `final.model`, `final.at` and `final.usage` accept a path or ordered path array. For usage, the first present object must be valid; a fallback object with zero turns and no positive token counters is ignored. Dashboard history deduplicates by tool, task identity and timestamp. Changing declarations can rescan unchanged Pi history; disabling a plugin does not erase activity already recorded.
- Each token counter is capped at one billion and turns at one million. A projection allows up to 256 live and final records combined, 256 bytes per model name and 64 KiB each for raw projection data and encoded JSON. Exceeding the projection budget drops the entire batch, not just its tail.

## Limits and troubleshooting

- Each declaration: 64 KiB encoded, at most 2,048 JSON values and 256 declaration nodes (including array entries and literal map spans), JSON encoder depth 32. Only the 256-node limit is counted separately for `messages` (both roles together). Unknown fields, unsupported types, unsafe control characters and invalid branches fail registration even if hidden by a condition. An uncaught registration error appears as a `onLoad` failure. Check [plugin status and reload](guide.md#reload-plugins-and-settings). A failed reload keeps the previous working plugin; a failed first load provides no view.
- Each input JSON document (`arguments`, `details`): 2 MiB, 65,536 values, depth 64. Evaluation has a 65,536-step and 4 MiB work budget. Encoded limits: **8 KiB per card**, **64 KiB per Inspector result** including recording metadata. Limit rows and lines early. The daemon can compact repeated styles, shorten text or omit rows. If a card still does not fit, is empty, or fails to match, the client keeps native rendering. A failed view read does not change the original result.
- Recording layouts: the daemon tries retained messages newest first (up to 2 MiB of text per message), sharing 65,536 steps and 4 MiB of work across the batch. Each encoded `display` must fit 64 KiB and the remaining recording reply budget. Layouts never displace original text.

Implementation: [registration](../internal/daemon/plugin/tool_views.go), [declaration grammar](../internal/daemon/toolview/compile.go), [named views](../internal/daemon/toolview/named.go), [recordings](../internal/daemon/toolview/transcript.go), [usage](../internal/daemon/toolview/usage.go), [wire types](../internal/view/tool_display.go).
