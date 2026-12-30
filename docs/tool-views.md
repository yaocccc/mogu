# Declarative tool views and Worker

[Documentation](../README.en.md#documentation) · [Lua plugins](plugins.md) · [简体中文](tool-views.zh-CN.md)

Declarative tool views add summary cards, on-demand detail pages, and working usage totals for **existing tool calls** without installing tools, running commands, or altering conversations; native details (**View ↗**) always stay available separately.

Lua builds plain data tables only during `onLoad`; the background service (`mogud`) validates and freezes them once, then evaluates live updates and cold history in Go **without running Lua** or passing raw tool data to the plugin. Clients that do not negotiate declarative tool views receive no `display` payload (not even `@host`) and render natively (see [Tool results and views](guide.md#tool-results-and-views), [Protocol](protocol.md#declarative-tool-views), and [Architecture](architecture.md#plugins-tool-views-and-worker)).

## Worker and built-in templates

Mogu ships only one built-in template: native Codex collaboration (`codex:worker`). Pi Worker uses the opt-in [`worker.lua`](../examples/plugins/worker.lua) example (Mogu never installs or enables it automatically):

| Tool / key | Source | Details |
| --- | --- | --- |
| Native Codex collaboration (`codex:worker`) | Built-in `@host` ([`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)) | No plugin needed. Summary card (≤6 tasks, status badges, completion count) and built-in `task` Inspector page; no usage projection or separate recordings. |
| Pi Worker (`pi:worker`) | [`worker.lua`](../examples/plugins/worker.lua) (opt-in) | Batch card, on-demand `task` Inspector page, and live usage accounting. Renders as a generic card without task usage when disabled. |
| All other tools | Native client / optional plugin | Dedicated native views for edits, diffs, images, and shell output; generic cards/details for everything else (`ask_question`, `web_search`, `fetch_content`, `get_search_content`, `source_check`, `web_enable`, `obs_recall`, `update_plan`). |

Codemode nested calls continue to display `worker` with original arguments, unaffected by `worker.lua`.

### Pi Worker setup

1. **Install and enable.** Review [`worker.lua`](../examples/plugins/worker.lua), copy it per [Install and enable](plugins.md#install-and-enable) (using `id=worker`), and enable **Worker** (adds views only, not the Pi Worker tool itself).
2. **Verify.** Confirm `pi:worker` appears in plugin details; all declarations guard on `details.kind == "worker-ui"` (snapshot fields are defined by the Pi extension).

Once enabled, `worker.lua` provides:

- **Batch card.** Starts expanded, counts tasks by `.mode` (`Collected ` prefix for continuation snapshots), shows `details.controlErrors` on the original call, and lists up to 12 tasks (status marker, title, last activity preview, preset, turns, latest input `↑` `.usage.lastInput`, cumulative output `↓`, and elapsed time preferring saved finish or snapshot timestamps).
- **Task Inspector (`task`).** Clicking a row opens a read-only Inspector addressed by saved `.index` (never its `details.tasks` array index), displaying objective, status, model, thinking level, usage, collapsible context and constraints, activity counts, last 5 activities (locally expandable via `.id`), and allowlisted report fields. Reads the saved snapshot, not a live recording; background receipts do not update earlier cards.
- **Usage accounting.** Independently maps live snapshots into working totals.

**Disable or suppress.** Turn off **Worker** in Settings to remove it completely, or set `{"worker":{"toolViews":false}}` in `plugins/config.json` and `/reload` to drop its views and usage while keeping the plugin loaded. Either way, Pi `worker` falls back to the generic card without task usage.

## Registering views

The sections below are for plugin developers. Call these APIs during `onLoad` (one plain data table per call):

| API | Purpose |
| --- | --- |
| `mogu.tools.register` | Summary card and optional [named views](#cards-and-named-views) for Pi, Codex, or Antigravity CLI (`agy`) calls. |
| `mogu.tools.usage` | [Working totals](#usage-projection) projected from Pi snapshots, independent of display. |
| `mogu.summary.register` (`source`) | Read-only [session summary source](#priority-and-summary-sources) evaluated from the latest matching call. |

Save this example as `<state-dir>/plugins/audit.lua` (targets Pi tool `audit` with `details.kind == "audit"` and `details.jobs`; omit `mogu.tools.usage` when no usage data exists):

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
    }
  end,
}
```

- **Contract and data shape.** Return a table with `id` (matching file stem) and `description`. Both APIs run only in `onLoad` and return nothing; use string keys for objects and dense 1-based arrays, avoiding functions, cycles, empty tables, and mixed keys. Local tables may be reused; post-registration edits have no effect.
- **Driver and tool matching.** Each declaration sets a nonempty array of distinct `driver` values (`"pi"`, `"codex"`, `"agy"`; matched on the item's own driver, not the next turn's model), `tool`, and optional `when`. `tool` matches the case-sensitive suffix after the last dot (`acme.review` matches `review`), matching `[A-Za-z0-9_-]{1,128}`; only Codex accepts an exact MCP address `server/tool` (both segments valid, neither stripped).

## Priority and summary sources

- **Limits and precedence.** Each plugin allows at most 16 declarations across `register` and `usage`; duplicate `driver:tool` keys of the same kind (`card` or `usage`) fail even with different `when` guards. Across plugins, the **lexically smallest plugin ID** wins per kind and `driver:tool` key **before** checking `when` (no fallback on false `when`). Card and usage may come from different plugins; a card never grants history access.
- **Overrides and suppression.** `@host` (`codex:worker`) is reserved; any enabled plugin declaring a `codex:worker` card replaces the entire built-in template (even if `when` fails; diffs and images stay native). Settings list all declared keys (including shadowed ones); `"toolViews": false` + [reload](plugins.md#reload) or disabling the plugin yields the key.
- **Declarative summary sources.** `mogu.summary.register` accepts `source` instead of Lua `render` (e.g. `source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }`, optional top-level `when`). Sources use the separate 8-summary limit, do not compete on `driver:tool`, and are disabled by `"toolViews": false` (Lua `render` stays active).
- **Summary source evaluation.** The host scans only the newest matching call within the **last 8,192 items**; missing data, failed `when`, empty blocks, or output over **8 KiB** omit the card without checking older calls. `source.card` allows read-only `blocks` only (no buttons, clicks, collapsible sections/rows, or row keys); `elapsed` requires row scope.

## Cards and named views

`mogu.tools.register` requires `card` (any mix of `title`, `badge`, `blocks`; top-level `expanded = true` suggests starting expanded). Only the card evaluates initially; put longer content in identifier-keyed `views` (each requiring `title` and `blocks`).

- **Card links.** Whole-call views omit `each`/`key` and open from a `button` outside lists (unique stable `key` and `on.click.view`; `label` and `on.click.label` default to each other). Per-row clicks work only on first-level lists, require matching `each` and relative `row.key` on list and target view, and set `row.on.click.view` and `row.on.click.label` (evaluated in row scope). Both may live inside `section`; labels must be nonblank literal strings (≤256 bytes). Nested actions, commands, Lua callbacks, and view-to-view links are not supported.
- **Stable `row.key`.** Always use a stable source ID, never an array index. Keys are nonnegative integers or nonblank, control-free strings (≤128 bytes) with stable type (`7` and `"7"` collide, yet changing type invalidates old targets). Uniqueness spans the **entire source array** (including filtered/omitted rows). Missing, invalid, or duplicate keys stay readable without click targets; unkeyed activity rows expand locally without carrying fold state across snapshots.
- **Click validation and reconnects.** On click, `mogud` rechecks subscription, current binding, history access, and parent item, reevaluates the card to confirm visibility, and evaluates **only the requested view** without starting a writer. Reordering keeps identity; updates and reconnects resolve from the current card by session, plugin, parent item, and key — never by row position.

## Paths, conditions, and values

- **Paths.** Literal object lookups from `arguments` or `details`; inside a row or row-scoped view, `.` is the current element and `.name` is a field. No indexing, wildcards, interpolation, or parent traversal; at most 8 dot-separated components (including root), field names matching `[A-Za-z0-9_-]{1,128}`; missing fields and JSON `null` count as absent.
- **Conditions.** `{ path = ".status", eq = "done" }` uses one operator: `eq`, `ne`, `["in"]` (scalar array; quote `in` as a Lua keyword), `exists`, or `nonBlank` (boolean; `nonBlank = true` requires a string with non-whitespace). No type coercion; missing satisfies `ne`, never `eq` or `["in"]`. Combine with `{ all = { ... } }` or `{ any = { ... } }`.

A **value** is a literal string, an ordered array of values to concatenate, or one of these expressions:

| Expression | Result |
| --- | --- |
| `{ text = "Failed", tone = "danger", bold = true }` | Literal span. Span expressions accept boolean `bold`, `italic`, `underline`, `strike`, `code`, and `tone` (`default`, `muted`, `dim`, `accent`, `success`, `warning`, `danger`). |
| `{ path = ".size", format = "tokens", default = "—" }` | Default `text` renders scalars; `preview` takes a string or array index 0 string, trims whitespace, and clips line 1 to 96 code points (`…`); `tokens` abbreviates nonnegative numbers; `tokens_k` (DSL only) rounds to whole thousands with `K` (`0`→`0K`, positive `< 500`→`<1K`, `650`→`1K`, `2400`→`2K`, millions stay in `K`); `duration` formats nonnegative ms; `time` formats Unix ms as UTC RFC 3339; `json` compacts JSON preserving Unicode escapes. Falls back to optional `default` when empty. |
| `{ path = ".checks", format = "lines" }` | Renders strings as text or arrays as `•` lines; skips blank strings, nulls, and empty arrays; other values (including non-empty nested arrays) stay JSON. |
| `{ path = ".status", map = { done = { text = "Done", tone = "success" } }, default = "Other" }` | Alternative to `format`: maps text to literal strings or spans; unmapped text uses `default` or passes through. |
| `{ first = { { path = ".title" }, "Untitled" } }` | First candidate that produces spans or a timer. |
| `{ count = "details.jobs", where = { path = ".done", eq = true } }` | Counts array elements matching optional `where`. |
| `{ last = ".activities", where = { path = ".type", eq = "tool" }, select = ".label", format = "preview", tone = "accent" }` | Scans `last` backwards for the last element matching optional `where` and outputs required `select` (relative path or `.`); outputs nothing if unmatched or `select` is missing (does not search earlier matches). Supports `format` and styles, not `map`/`default`. |
| `{ countBy = "details.tasks", key = ".mode", missing = "task" }` | Optional `when` gates the whole expression. Groups non-null elements by relative `key` in first-appearance order as `<count> <key>` (e.g. `3 executor 1 review`); keys must be nonempty short identifiers, missing/invalid use optional `missing` (or skip); >64 groups falls back; empty outputs nothing; accepts span styles. |
| `{ elapsed = { from = ".started", to = ".ended" } }` | First valid timer per card or row (positive Unix ms; missing/nonpositive `to` means running), no inline text. Card or row scope only (row scope only in summary sources); disallowed in view titles, markers, or hints. |

## Blocks

Cards, views, sections, and rows all take block arrays (required `kind`, optional `when`):

| `kind` | Fields |
| --- | --- |
| `line`, `heading`, `field` | `spans`, `text`, or `label` + `value` (value expressions; labels are plain text). |
| `text`, `markdown`, `code` | `value` (only `text` keeps span styles; `markdown` supports inline emphasis, bold, strike, and code only — no HTML/links), optional `max_lines` (1–65,536). |
| `output` | Tool item text output (no path or value), optional `max_lines` (1–65,536). |
| `section` | `title` (plain text), `blocks`, optional boolean `collapsed` (disallowed in summary sources). |
| `button` | Card only: `key`, `on.click`, optional `label`. |
| `list` | `each` (array path), `row` table, optional `max_rows` or `tail` (mutually exclusive, 1–64). |

Lists filter by `row.when` first: `max_rows` takes the first matches (default 64), `tail = 5` takes the last five **in source order**; max two list levels (a row-scoped view already starts one level down).

- **Row fields and interaction.** `spans` (title), `meta` (secondary), `marker` (leading icon), and `hint` (preview) are value expressions; `markerLabel` is plain text for hover/accessibility; only exact `[loading]` in `marker` requests a loading indicator. Choose `row.on.click` or `row.collapsed = true` (folding already-loaded `blocks` with required `spans`), never both.
- **Read-only checklists.** Clients render a read-only checklist only when every row has just text and exact marker `✓`, `☐`, or `[loading]` with no actions or other content; untruncated single-checklist summary cards show completion progress, and both TUI and Web can collapse summary cards.

## Usage projection

`mogu.tools.usage` maps **snapshots, not deltas**, requires `driver = { "pi" }`, and restricts paths and conditions to `details` or its rows. Working totals update even when no card is opened, without subscribing to plan quotas or altering native Codex statistics.

- **Identity.** Require `each`, `index`, `live`, and optional `batch` (single path or ordered array). The task key combines tool name, first nonempty `batch` string (or tool call ID), and nonnegative integer index (nothing counts if both IDs are missing; IDs must be safe ≤4,096 bytes; missing index defaults to `0`, invalid skipped).
- **`live` counters.** Require `input`, `output`, and `turns` paths (nonnegative integers; missing/invalid read as `0`): tracks latest `input` (may shrink) and highest cumulative `output`, ignoring snapshots whose turns decrease; the observer selects declarations at run reset. Exceeding the projection budget below drops the entire batch.

## Limits and troubleshooting

| Scope | Limit |
| --- | --- |
| Per plugin | 16 tool-view declarations (`register` + `usage`); 8 session summaries (separate). |
| Per declaration | 64 KiB encoded JSON, 2,048 values, 256 nodes (including literal map spans); nesting depth: **32** in Lua encoder, **64** in Go `toolview` parser (built-in templates). |
| Per input (`arguments`, `details`) | 2 MiB, 65,536 values, depth 64. |
| Evaluation budget | 65,536 steps, 4 MiB work bytes. |
| Display output | **8 KiB** per card (tool card or summary source); **64 KiB** per Inspector view. |
| Summary source scan window | Newest matching call within the last **8,192** items. |
| Usage projection | 256 records, 64 KiB raw and 64 KiB encoded JSON, 1B (1,000,000,000) per token counter, 1M (1,000,000) turns. |

| Symptom | Main troubleshooting path |
| --- | --- |
| Registration fails (`onLoad` error) | Unknown fields, unsupported types, unsafe control characters, or invalid branches (even behind false `when`) reject registration. Check `/setting plugins` and [reload](plugins.md#reload); failed reloads keep the previous plugin, failed first loads provide no view. |
| Card missing or clipped | Limit rows (`max_rows`/`tail`) and lines (`max_lines`) early; exceeding 8 KiB / 64 KiB, empty output, or non-matches fall back to native rendering, and view failures never alter original tool results. |
| Declaration shadowed | Check declared keys in plugin details (lexically smallest ID wins across plugins); use `"toolViews": false` or disable the winning plugin to yield the key. |

Implementation: [registration](../internal/daemon/plugin/tool_views.go), [declaration grammar](../internal/daemon/toolview/compile.go), [named views](../internal/daemon/toolview/named.go), [usage](../internal/daemon/toolview/usage.go), [wire types](../internal/view/tool_display.go).
