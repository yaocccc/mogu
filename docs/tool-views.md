# Declarative tool views and Worker

[简体中文](tool-views.zh-CN.md) · [Documentation](../README.md#documentation) · [Plugins](plugins.md) · [Protocol](protocol.md#declarative-tool-views) · [Architecture](architecture.md#plugins-tool-views-and-worker)

A declarative tool view describes an **existing tool call**. It does not install a tool, run commands, or modify the conversation. Lua constructs plain data tables during `onLoad`; `mogud` validates and freezes them once, then evaluates live updates and cold history in Go **without running Lua** or passing raw tool data to the plugin. Clients that opt in render evaluated blocks rather than templates, while other clients keep native rendering. Native tool details (**View ↗**) always remain available separately to inspect raw arguments, output, and details.

| Declaration API | Purpose |
| --- | --- |
| `mogu.tools.register` | Summary card and optional [named views](#cards-and-named-views) for Pi, Codex, or Antigravity CLI (`agy`) tool calls (one table per call). |
| `mogu.tools.usage` | [Working and Dashboard totals](#usage-projection) projected from Pi snapshots, independent of display (one table per call). |
| `mogu.summary.register` (`source`) | Read-only [session summary source](#priority-and-summary-sources) evaluated from the latest matching tool call without a Lua callback. |

## Worker and built-in templates

Mogu ships only one built-in tool-view template: native Codex collaboration (`codex:worker`). Pi Worker has no built-in template and uses the opt-in [`worker.lua`](../examples/plugins/worker.lua) plugin instead.

| Tool / key | Built-in template | Source | What it provides | Plugin required |
| --- | --- | --- | --- | --- |
| Native Codex collaboration (`codex:worker`) | Yes ([`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)) | `@host` (reserved) | Summary card (up to 6 tasks, status badges, completion count) and built-in `task` Inspector page in live and reopened sessions. No usage projection and no separate recordings. | No |
| Pi Worker (`pi:worker`) | None | `worker` plugin ([`worker.lua`](../examples/plugins/worker.lua)) | Batch card, on-demand `task` Inspector page, **WORKERS** session summary, and live + final usage accounting. | Yes (opt-in) |
| All other tools | None | Optional user plugin | Dedicated native client views for edits, diffs, images, and shell output; generic cards/details for everything else (including `ask_question`, `web_search`, `fetch_content`, `get_search_content`, `source_check`, `web_enable`, `obs_recall`, and `update_plan`). | Optional |

- **Without `worker.lua`.** Mogu never installs or enables `worker.lua` automatically. Without `worker.lua` (or equivalent declarations), Pi `worker` calls render as generic tool cards, and their tasks' token usage is excluded from both working totals and Dashboard statistics.
- **Codemode nested calls.** Codemode cards continue to list nested `worker` calls with their original arguments, unaffected by `worker.lua`.
- **Clients without view support.** Clients that do not negotiate declarative tool views receive no `display` payload at all (not even `@host`) and render every call natively. See [Tool results and views](guide.md#tool-results-and-views) and [Protocol](protocol.md#declarative-tool-views).

### Pi Worker setup

1. **Install [`worker.lua`](../examples/plugins/worker.lua)** on the daemon host from the repository root without overwriting an existing file (adjust `state_dir` if your state directory is not the default; see [Install and enable plugins](plugins.md#install-and-enable)):

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/worker.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ] && [ ! -e "$state_dir/plugins/worker/init.lua" ]; then
     install -m 0600 examples/plugins/worker.lua "$dest"
   fi
   ```

2. **Enable `worker` (Worker).**
   - In the TUI: run `/setting plugins`, select **Worker**, and turn on its first toggle (applies immediately).
   - In Web: open **Settings → Plugins**, select **Worker**, and enable it.
   - Or add `"worker"` to `plugins` in `mogud.json`, then [reload](plugins.md#reload) (`/reload`) or restart `mogud`.
3. **Verify.** Plugin details in settings list `pi:worker`. Every declaration in `worker.lua` guards on `details.kind == "worker-ui"`. The Pi extension defines these snapshot fields, not Mogu.

Once enabled, `worker.lua` provides four pieces:

1. **Batch card.** Starts expanded, counts tasks by `.mode` (prefixed with `Collected ` for continuation snapshots), shows `details.controlErrors` on the original call, and lists up to 12 tasks. Each row displays the status marker, title, and last activity preview beside preset, turns, latest input (`↑`, `.usage.lastInput`), cumulative output (`↓`), and elapsed time. The preview may reflect a result or other activity rather than arguments, and timers prefer saved finish or snapshot timestamps.
2. **Task Inspector (`task` view).** Selecting a task row opens a read-only Inspector addressed by the task's saved `.index` (never its array position in `details.tasks`). It shows the objective, status, model, thinking level, usage, collapsible context and constraints, activity counts, the last five activities (identified by `.id`, expandable locally), and allowlisted report fields as available. The page reads the saved tool snapshot rather than a live recording; background task receipts do not update earlier cards.
3. **`WORKERS` session summary.** Lists up to 12 running tasks from the latest batch. Each task occupies two lines: a loading indicator and title, followed by a dim line with preset and role on the left and elapsed time on the right when available. When no tasks are running, it shows **WORKERS 0** and `No running worker`.
4. **Usage accounting.** Independently maps live snapshots into working totals, while `completed`, `failed`, `blocked`, and `cancelled` tasks contribute to Dashboard history.

To keep the plugin loaded while dropping its card, summary source, and usage rules, add `{"worker":{"toolViews":false}}` to `<state-dir>/plugins/config.json` and run `/reload`. To remove it completely, turn off **Worker** in `/setting plugins` or Web **Settings → Plugins**. Either way, Pi `worker` calls return to the generic card without task usage.

## Registering views

Save this complete plugin as `<state-dir>/plugins/audit.lua`. It expects an existing Pi tool named `audit` with `details.kind` set to `"audit"` and a `details.jobs` array. For example, a job `{"index":7,"title":"Parser","summary":"Passed"}` opens **Parser** and displays **Passed**. Omit `mogu.tools.usage` if the tool supplies no usage data.

```lua
return {
  id = "audit",
  description = "Inspect audit jobs and reports.",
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
  end,
}
```

- **Plugin contract.** Return a table with `id` (matching the file stem) and `description`. Both `mogu.tools.register` and `mogu.tools.usage` can only be called during `onLoad`, accept exactly one plain data table, and return nothing. Use string keys for objects and dense arrays starting at `1`; avoid functions, cycles, empty tables, and mixed keys. Reusing local tables is fine — mutations after registration have no effect.
- **Driver matching.** Every declaration has its own `driver`, `tool`, and optional `when` guard. `driver` must be a nonempty array of distinct drivers (`"pi"`, `"codex"`, `"agy"`). Matching checks the tool item's own driver, not the model chosen for the next turn.
- **Tool name matching.** `tool` matches the case-sensitive suffix after the last dot: `acme.review` matches `review`. Identifiers must match `[A-Za-z0-9_-]{1,128}`. Only Codex accepts an exact MCP address `server/tool`; both segments must be valid identifiers and neither is stripped.

## Priority and summary sources

- **Per-plugin limit and uniqueness.** Each plugin may register at most **16 tool-view declarations in total** across `mogu.tools.register` and `mogu.tools.usage`. Within one plugin, repeating a `driver:tool` key for the **same kind** is an error, even with different `when` guards.
- **Cross-plugin precedence.** Across plugins, the **lexically smallest plugin ID** wins independently for each kind (`card` vs `usage`) and each `driver:tool` key **before** testing `when`. A false `when` guard does not try the runner-up. One plugin can supply the card while another supplies usage. A card never grants access to session history.
- **Built-in `@host` override.** `@host` (`codex:worker`) is reserved and not a configurable plugin. Any enabled plugin declaring a card for `codex:worker` replaces the entire built-in template even when its `when` guard fails. Clients still render diffs and images natively.
- **Visibility and `toolViews: false`.** Plugin settings list all declared keys, including shadowed ones. Setting `"toolViews": false` in a plugin's group in `plugins/config.json` (for example `{"worker":{"toolViews":false}}`) and running `/reload` (see [Reload](plugins.md#reload)) suppresses all declarative tool-view cards, usage projections, and summary sources for that plugin while keeping its other features active. Disabling the plugin removes them as well, letting shadowed plugins or `@host` take over.
- **Declarative session summary sources.** In `mogu.summary.register`, a plugin may pass `source` instead of a Lua `render` callback — as in [`updatePlan.lua`](../examples/plugins/updatePlan.lua) (`source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }`) and [`worker.lua`](../examples/plugins/worker.lua) (`WORKERS`). A top-level `when` is optional. Sources count against the separate per-plugin summary limit (8 summaries) and do not compete for the `driver:tool` keys above. `"toolViews": false` disables declarative `source` summaries but leaves Lua `render` summaries active.
- **Summary source evaluation.** The host selects only the **newest call** to that tool within the **last 8,192 items**, without passing raw data to Lua. Missing data, a failed guard, empty blocks, or encoded blocks exceeding **8 KiB** omit the summary card without checking older calls. `source.card` accepts only read-only `blocks` — no buttons, clicks, collapsible sections/rows, or row keys — and timers (`elapsed`) require row scope.

## Cards and named views

`mogu.tools.register` requires `card` with any combination of `title`, `badge`, or `blocks`. Top-level `expanded = true` suggests starting expanded. Only the summary card is evaluated initially. Place longer detail content under `views`, keyed by identifier; each view requires `title` and `blocks`.

- **Whole call.** A `button` opens a view without `each` or `key`. Supply a unique, stable identifier `key` and `on.click.view`. Visible `label` defaults to `on.click.label` if omitted there, and vice versa.
- **One row.** The card list's `each` and relative `row.key` must exactly match the target view's `each` and `key`. Supply `row.on.click.view` and `row.on.click.label`. Both the view's `title` and `blocks` evaluate against the selected row. Click labels and button labels must be nonblank literal strings of at most 256 bytes.
- **Card-only links.** Use `button` outside lists or clicks on first-level rows, including inside `section` blocks. Nested actions, commands, Lua callbacks, and view-to-view links are not supported.

Always use a stable source ID for `row.key`, never an array position. A row key may resolve to a nonnegative integer or a nonblank, control-free string of at most 128 bytes. Keep its type stable: `7` and `"7"` collide for uniqueness, yet changing type invalidates existing targets. Uniqueness is checked across the **entire source array**, including filtered and omitted rows. Missing, invalid, or duplicate keys leave rows readable but unkeyed, with no click target. Unkeyed activity rows can expand locally, but must not inherit fold state across snapshots.

On click, `mogud` rechecks the subscription, current binding, history access, and parent item, then reevaluates the card to verify that the target is still visible. It evaluates **only the requested view** against current data in a read-only Inspector without starting a writer. Reordering never changes task identity. After updates or reconnects, clients resolve targets from the current card for the same session, plugin, parent item, and key. Hidden, stale, or unauthorized targets cannot be recovered by guessing a row position. Native tool details remain a separate way to inspect the original call.

## Paths, conditions, and values

- **Paths.** Literal object lookups rooted at `arguments` or `details`. Inside a row (or row-scoped view), `.` addresses the current element and `.name` addresses a field on it. Indexing, wildcards, interpolation, and parent traversal are not supported. Use at most 8 dot-separated components including the root (empty for relative paths); field names follow the identifier rule (`[A-Za-z0-9_-]{1,128}`). Missing fields and JSON `null` are treated as absent.
- **Conditions.** Written as `{ path = ".status", eq = "done" }` with **exactly one** operator: `eq`, `ne`, `["in"]` (scalar array; quote `in` because it is a Lua keyword), `exists`, or `nonBlank` (both boolean; `nonBlank = true` requires a string containing at least one non-whitespace character). Comparisons on strings, numbers, and booleans perform no type conversion. Missing values satisfy `ne`, never `eq` or `["in"]`. Combine conditions with `{ all = { ... } }` or `{ any = { ... } }`.

A **value** is a literal string, an ordered array of values to concatenate, or one of the following expressions:

| Expression | Result |
| --- | --- |
| `{ text = "Failed", tone = "danger", bold = true }` | Literal span. Span-producing expressions accept boolean `bold`, `italic`, `underline`, `strike`, `code`, and `tone` (`default`, `muted`, `dim`, `accent`, `success`, `warning`, `danger`). |
| `{ path = ".size", format = "tokens", default = "—" }` | Default format `text` renders scalars (use `text` on string fields or list elements for readable text). `preview` takes a string or the string at array index 0, trims whitespace, and shows the first line up to 96 Unicode code points, appending `…` when clipped. `tokens` abbreviates nonnegative numbers; `tokens_k` (DSL only) rounds them to whole thousands with uppercase `K` (`0` → `0K`, positive `< 500` → `<1K`, `650` → `1K`, `2400` → `2K`, millions stay in `K`). `duration` formats nonnegative integer milliseconds; `time` formats Unix milliseconds as UTC RFC 3339; `json` compacts JSON while preserving existing Unicode escapes. Empty results fall back to optional `default`. |
| `{ path = ".checks", format = "lines" }` | Renders a string as text or an array as one `•` entry per value. Skips blank strings, nulls, and empty arrays; other values (including non-empty nested arrays) keep their JSON representation. |
| `{ path = ".status", map = { done = { text = "Done", tone = "success" } }, default = "Other" }` | Alternative to `format`: maps text to literal strings or literal spans. Unmapped text uses `default` if provided, otherwise passes through. |
| `{ first = { { path = ".title" }, "Untitled" } }` | First alternative that produces spans or a timer. |
| `{ count = "details.jobs", where = { path = ".done", eq = true } }` | Number of array elements matching the optional condition. |
| `{ last = ".activities", where = { path = ".type", eq = "tool" }, select = ".label", format = "preview", tone = "accent" }` | Scans the required `last` array from the end for the last element matching optional `where` (relative to the element), and outputs only its required `select` field (relative path or `.`). Produces nothing when absent or unmatched. Supports the same `format` and styles as `path`, but not `map` or `default`. If `select` is missing on the matched element, earlier matches are not searched. |
| `{ countBy = "details.tasks", key = ".mode", missing = "task" }` | Optional `when` gates the whole expression, not individual elements. Groups non-null array elements by relative `key` in order of first appearance and renders each group as `<count> <key>` (for example `3 executor 1 review`). Keys must be nonempty short identifiers; missing or invalid keys use optional literal `missing`, or are skipped if unset. More than 64 groups causes the whole expression to fall back. Produces nothing when empty. Accepts span styles. |
| `{ elapsed = { from = ".started", to = ".ended" } }` | Supplies the first valid timer per card or row rather than inline text. Uses positive Unix milliseconds; missing or nonpositive `to` means running. Allowed in card or row scope (row scope only in summary sources), never in a view title, marker, or hint. |

## Blocks

Cards, named views, sections, and rows all use block arrays. Every block requires `kind` and accepts an optional `when`. Tool declarations support only these block kinds:

| `kind` | Fields |
| --- | --- |
| `line`, `heading`, `field` | `spans`, `text`, or `label` + `value` respectively (each a value expression; labels evaluate to plain text). |
| `text`, `markdown`, `code` | `value` (only `text` preserves span styles; `markdown` supports inline emphasis, bold, strike, and code only — no HTML or active links). Accepts optional `max_lines` (1–65,536). |
| `output` | The tool item's text output (no path or value). Accepts optional `max_lines` (1–65,536). |
| `section` | `title` (plain text after evaluation), `blocks`, and optional boolean `collapsed` (disallowed in summary sources). |
| `button` | Card only: `key`, `on.click`, and optional `label`. |
| `list` | `each` (array path), `row` table, and optionally `max_rows` or `tail` (never both). |

Lists filter by `row.when` first. `max_rows` takes the first matches (default 64); `tail = 5` takes the last five matches **in source order** without sorting by time. Both limits accept 1–64. Use at most two list levels; a row-scoped view starts one level down.

- **Row fields.** `spans` sets the row title, `meta` secondary text, `marker` a leading icon, and `hint` a short preview (all value expressions). `markerLabel` evaluates to plain text for hover and accessibility labels. Only an exact `[loading]` in `marker` requests a loading indicator; elsewhere it renders literally.
- **Read-only checklists.** Clients render a list as a read-only checklist only when every row contains just body text and a marker, with no actions or other content, and every marker is exact `✓`, `☐`, or `[loading]` (`✓` checked, `☐` unchecked, `[loading]` replaces the box with a loading indicator). Only untruncated summary cards containing a single read-only checklist display completion progress. Both TUI and Web can collapse any summary card.
- **Row interaction.** `row.key` identifies the row. Choose `row.on.click` to open a named view or `row.collapsed = true` with required `spans` to fold existing `blocks` — never both. Expanding a folded row reveals data already loaded; there is no per-activity fetch.

## Usage projection

`mogu.tools.usage` maps **snapshots, not deltas**. Use `driver = { "pi" }` for accounting. All paths and conditions must address `details` or its rows. `mogud` accounts for Pi events and history even if no client opens a card. This neither subscribes to plan quotas nor alters native Codex statistics.

- **Identity.** Require `each`, `index`, and at least one of `live` or `final`. Use stable, unique nonnegative integer indices. The task key combines tool name, first nonempty `batch` string (falling back to the tool call ID), and index; without either ID nothing counts. IDs must be safe and at most 4,096 bytes. Missing indices default to `0` for live data only; invalid indices are skipped.
- **`live`.** Requires `input`, `output`, and `turns` paths. During a run, working totals track the latest `input` (may shrink), highest cumulative `output`, and ignore snapshots whose turn count decreases. Counters must be nonnegative integers; missing or invalid values read as `0`. The observer uses the declarations selected at run reset.
- **`final`.** Requires a row condition `when` and a `usage` path pointing to a native usage object with nonnegative integer `turns`, `input`, `output`, `cacheRead`, and `cacheWrite` as available. Optional `model` strips any provider prefix. `at` is a positive integer Unix timestamp in milliseconds (up to `253402300799999`): required when the `batch` ID is nonempty, otherwise falls back to the containing history entry timestamp.
- **Fallbacks and deduplication.** `batch`, `final.model`, `final.at`, and `final.usage` accept a single path or an ordered path array. For `final.usage`, the first present object must be valid; a fallback object with zero turns and no positive token counters is ignored. Dashboard history deduplicates by tool, task identity, and timestamp. Changing declarations can rescan unchanged Pi history; disabling a plugin does not erase already-recorded activity.
- **Bounds.** Each token counter is capped at 1,000,000,000 (1 billion) and turns at 1,000,000 (1 million). One projection allows up to 256 live and final records combined, 256 bytes per model name, and 64 KiB each for raw projection data and encoded JSON. Exceeding the projection budget drops the entire batch rather than keeping a partial tail.

## Limits and troubleshooting

| Scope | Limit |
| --- | --- |
| Per plugin | 16 tool-view declarations (`register` + `usage`); 8 session summaries (separate limit). |
| Per declaration | 64 KiB encoded JSON, 2,048 JSON values, 256 declaration nodes (objects and non-object array entries, including literal map spans). JSON nesting depth: **32** in the Lua table-to-JSON encoder, **64** in the Go `toolview` JSON parser (built-in templates). |
| Per input document (`arguments`, `details`) | 2 MiB, 65,536 JSON values, nesting depth 64. |
| Evaluation work budget | 65,536 steps and 4 MiB work bytes. |
| Encoded display output | **8 KiB** per card (tool card or session summary source); **64 KiB** per Inspector named view result. |
| Summary source scan window | Newest matching call within the last **8,192** items. |
| Usage projection | 256 live + final records, 64 KiB raw and 64 KiB encoded JSON, 256 B model name, 1B per token counter, 1M turns. |

- **Registration failures.** Unknown fields, unsupported types, unsafe control characters, and invalid branches fail registration even when hidden behind a false `when` condition. An uncaught registration error appears as an `onLoad` failure. Inspect plugin status in `/setting plugins` (or Web **Settings → Plugins**) and [reload](plugins.md#reload). A failed reload keeps the previous working plugin; a failed first load provides no view.
- **Display fallback.** Limit rows (`max_rows` / `tail`) and lines (`max_lines`) early. `mogud` may compact repeated styles, shorten text, or omit rows to stay within the 8 KiB card or 64 KiB Inspector cap. If a card still does not fit, renders empty, or fails to match, the client keeps native rendering. A failed view read never changes the original tool result.

Design rationale: [Declarative tool views design note](design/tool-views.zh-CN.md) (Simplified Chinese). Implementation: [registration](../internal/daemon/plugin/tool_views.go), [declaration grammar](../internal/daemon/toolview/compile.go), [named views](../internal/daemon/toolview/named.go), [usage](../internal/daemon/toolview/usage.go), [wire types](../internal/view/tool_display.go).
