# Declarative tool views and Worker

[Documentation](../README.en.md#documentation) · [Lua plugins](plugins.md) · [简体中文](tool-views.zh-CN.md)

Declarative tool views add structured summary cards, on-demand detail pages, and working usage totals for **existing tool calls** without installing tools, running commands, or modifying conversations. Native tool details (**View ↗**) always stay available separately to inspect raw arguments, output, and details.

Lua builds plain data tables only during `onLoad`; the background service (`mogud`) validates and freezes them once, then evaluates live updates and cold history in Go **without running Lua** or exposing raw tool data to the plugin. Clients that opt in render evaluated blocks; clients that do not negotiate declarative tool views receive no `display` payload (not even `@host`) and render every call natively (see [Tool results and views](guide.md#tool-results-and-views), [Protocol](protocol.md#declarative-tool-views), and [Architecture](architecture.md#plugins-tool-views-and-worker)).

## Worker and built-in templates

Mogu ships only one built-in tool-view template: native Codex collaboration (`codex:worker`). Pi Worker has no built-in template and uses the opt-in [`worker.lua`](../examples/plugins/worker.lua) example plugin.

| Tool / key | Built-in template | Source | What it provides | Plugin required |
| --- | --- | --- | --- | --- |
| Native Codex collaboration (`codex:worker`) | Yes ([`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)) | `@host` (reserved) | Summary card (up to 6 tasks, status badges, completion count) and built-in `task` Inspector page in live and reopened sessions. No usage projection and no separate recordings. | No |
| Pi Worker (`pi:worker`) | None | `worker` plugin ([`worker.lua`](../examples/plugins/worker.lua)) | Batch card, on-demand `task` Inspector page, and live usage accounting. | Yes (opt-in) |
| All other tools | None | Optional user plugin | Dedicated native views for edits, diffs, images, and shell output; generic cards/details for everything else (including `ask_question`, `web_search`, `fetch_content`, `get_search_content`, `source_check`, `web_enable`, `obs_recall`, and `update_plan`). | Optional |

Mogu never installs or enables `worker.lua` automatically. Without it, Pi `worker` calls render as generic cards and their tasks' token usage is excluded from working totals. Codemode nested calls continue to display `worker` with original arguments, unaffected by `worker.lua`.

### Pi Worker setup

1. **Install the script.** Review [`worker.lua`](../examples/plugins/worker.lua) on the service host. Follow the first two [installation steps](plugins.md#install-and-enable) with `id=worker` on the first line. This adds views only, not the Pi Worker tool itself.

2. **Enable the plugin.** Run `/setting plugins` in the TUI or open **Settings → Plugins** on the Web and enable **Worker** (applies immediately); or add `"worker"` to `plugins` in `mogud.json` and [reload](plugins.md#reload).
3. **Verify.** Confirm `pi:worker` appears in plugin details. Every declaration in `worker.lua` matches `details.kind == "worker-ui"` (the Pi extension defines these snapshot fields, not Mogu).

Once enabled, `worker.lua` provides:

- **Batch card.** Starts expanded, counts tasks by `.mode` (prefixed with `Collected ` for continuation snapshots), shows `details.controlErrors` on the original call, and lists up to 12 tasks. Each row displays status marker, title, last activity preview, preset, turns, latest input (`↑`, `.usage.lastInput`), cumulative output (`↓`), and elapsed time (previews may show results or other activity; timers prefer saved finish or snapshot timestamps).
- **Task Inspector (`task` view).** Clicking a row opens a read-only Inspector addressed by saved `.index` (never its array position in `details.tasks`), showing objective, status, model, thinking level, usage, collapsible context and constraints, activity counts, last 5 activities (identified by `.id`, expandable locally), and allowlisted report fields. It reads the saved tool snapshot rather than a live recording; background task receipts do not update earlier cards.
- **Usage accounting.** Independently maps live snapshots into working totals.

**Disable or suppress.** To remove it completely, turn off **Worker** in `/setting plugins` or Web **Settings → Plugins**. To keep the plugin loaded while dropping its card and usage rules, set `{"worker":{"toolViews":false}}` in `<state-dir>/plugins/config.json` and run `/reload`. Either way, Pi `worker` returns to the generic card without task usage.

## Registering views

The sections below are for plugin developers. Call these declaration APIs during `onLoad` (passing one plain data table per call):

| Declaration API | Purpose |
| --- | --- |
| `mogu.tools.register` | Summary card and optional [named views](#cards-and-named-views) for Pi, Codex, or Antigravity CLI (`agy`) tool calls. |
| `mogu.tools.usage` | [Working totals](#usage-projection) projected from Pi snapshots, independent of display. |
| `mogu.summary.register` (`source`) | Read-only [session summary source](#priority-and-summary-sources) evaluated from the latest matching tool call. |

Save this complete example as `<state-dir>/plugins/audit.lua`. It targets an existing Pi tool `audit` with `details.kind` set to `"audit"` and a `details.jobs` array (for instance `{"index":7,"title":"Parser","summary":"Passed"}` opens **Parser** and displays **Passed**). Omit `mogu.tools.usage` if the tool supplies no usage data.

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

- **Contract and data shape.** Return a table with `id` (matching the file stem) and `description`. `mogu.tools.register` and `mogu.tools.usage` may only be called in `onLoad`, take one plain data table, and return nothing. Use string keys for objects and dense 1-based arrays; avoid functions, cycles, empty tables, and mixed keys. Reusing local tables is safe — post-registration edits have no effect.
- **Driver and tool matching.** Each declaration sets `driver` (nonempty array of distinct drivers: `"pi"`, `"codex"`, `"agy"`; matches the tool item's own driver, not the next turn's model), `tool`, and optional `when`. `tool` matches the case-sensitive suffix after the last dot (`acme.review` matches `review`), with identifiers matching `[A-Za-z0-9_-]{1,128}`. Only Codex accepts an exact MCP address `server/tool` (both segments must be valid identifiers and neither is stripped).

## Priority and summary sources

- **Per-plugin limit and uniqueness.** Each plugin may register at most **16 declarations in total** across `mogu.tools.register` and `mogu.tools.usage`. Repeating a `driver:tool` key for the **same kind** (`card` or `usage`) within one plugin is an error, even with different `when` guards.
- **Cross-plugin precedence.** Across plugins, the **lexically smallest plugin ID** wins independently per kind and `driver:tool` key **before** testing `when` (a false `when` does not fall back to the runner-up). Card and usage may come from different plugins; a card never grants session history access.
- **Built-in `@host` override.** `@host` (`codex:worker`) is reserved and not a configurable plugin. Any enabled plugin declaring a card for `codex:worker` replaces the entire built-in template even when its `when` fails; diffs and images still render natively.
- **Visibility and `"toolViews": false`.** Plugin settings list all declared keys, including shadowed ones. Setting `"toolViews": false` for that plugin in `plugins/config.json` and [reloading](plugins.md#reload), or disabling the plugin, removes its declarative cards, usage, and summary sources so shadowed plugins or `@host` take over.
- **Declarative session summary sources.** In `mogu.summary.register`, supply `source` instead of a Lua `render` callback (for example `source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }`, with optional top-level `when`). Sources count against the separate 8-summary limit and do not compete on `driver:tool` keys; `"toolViews": false` disables `source` summaries while leaving Lua `render` summaries active.
- **Summary source evaluation.** The host selects only the **newest call** matching that tool within the **last 8,192 items**, without passing raw data to Lua. Missing data, a failed `when`, empty blocks, or encoded output over **8 KiB** omits the card without checking older calls. `source.card` allows read-only `blocks` only (no buttons, clicks, collapsible sections/rows, or row keys); timers (`elapsed`) require row scope.

## Cards and named views

`mogu.tools.register` requires `card` (any combination of `title`, `badge`, `blocks`; top-level `expanded = true` suggests starting expanded). Only the summary card is evaluated initially; put longer details under identifier-keyed `views` (each requiring `title` and `blocks`).

- **Whole-call and per-row links.** Whole-call views omit `each` and `key` and open from a `button` (unique stable `key` and `on.click.view`; `label` and `on.click.label` default to each other). Per-row links require the card list's `each` and relative `row.key` to match the target view's `each` and `key` exactly, with `row.on.click.view` and `row.on.click.label`; the view evaluates in the selected row's scope. Click and button labels must be nonblank literal strings (≤256 bytes).
- **Card-only links.** Place `button` outside lists and row clicks on first-level lists only (either may live inside `section`). Nested actions, commands, Lua callbacks, and view-to-view links are not supported.
- **Stable `row.key`.** Always use a stable source ID, never an array index. Row keys are nonnegative integers or nonblank, control-free strings (≤128 bytes) with stable type (`7` and `"7"` collide for uniqueness, yet changing type invalidates existing targets). Uniqueness spans the **entire source array** (including filtered and omitted rows). Missing, invalid, or duplicate keys stay readable but unkeyed with no click target; unkeyed activity rows can expand locally without inheriting fold state across snapshots.
- **Click validation and reconnects.** On click, `mogud` rechecks the subscription, current binding, history access, and parent item, reevaluates the card to confirm visibility, and evaluates **only the requested view** without starting a writer. Reordering preserves identity; after updates or reconnects, clients resolve targets from the current card by session, plugin, parent item, and key, never by guessing row positions.

## Paths, conditions, and values

- **Paths.** Literal object lookups rooted at `arguments` or `details`; inside a row or row-scoped view, `.` is the current element and `.name` is its field. Indexing, wildcards, interpolation, and parent traversal are not supported. Use at most 8 dot-separated components including the root (empty for relative paths); field names match `[A-Za-z0-9_-]{1,128}`. Missing fields and JSON `null` count as absent.
- **Conditions.** Written `{ path = ".status", eq = "done" }` with **one** operator: `eq`, `ne`, `["in"]` (scalar array; quote `in` as a Lua keyword), `exists`, or `nonBlank` (boolean; `nonBlank = true` requires a string with at least one non-whitespace character). Comparisons never coerce types; missing values satisfy `ne`, never `eq` or `["in"]`. Combine with `{ all = { ... } }` or `{ any = { ... } }`.

A **value** is a literal string, an ordered array of values to concatenate, or one of these expressions:

| Expression | Result |
| --- | --- |
| `{ text = "Failed", tone = "danger", bold = true }` | Literal span. Span-producing expressions accept boolean `bold`, `italic`, `underline`, `strike`, `code`, and `tone` (`default`, `muted`, `dim`, `accent`, `success`, `warning`, `danger`). |
| `{ path = ".size", format = "tokens", default = "—" }` | Default `text` renders scalars. `preview` takes a string or array index 0 string, trims whitespace, and clips the first line to 96 Unicode code points (appending `…`). `tokens` abbreviates nonnegative numbers; `tokens_k` (DSL only) rounds to whole thousands with uppercase `K` (`0` → `0K`, positive `< 500` → `<1K`, `650` → `1K`, `2400` → `2K`, millions stay in `K`). `duration` formats nonnegative integer ms; `time` formats Unix ms as UTC RFC 3339; `json` compacts JSON while preserving Unicode escapes. Falls back to optional `default` when empty. |
| `{ path = ".checks", format = "lines" }` | Renders a string as text or an array as `•` lines; skips blank strings, nulls, and empty arrays; other values (including non-empty nested arrays) keep JSON representation. |
| `{ path = ".status", map = { done = { text = "Done", tone = "success" } }, default = "Other" }` | Alternative to `format`: maps text to literal strings or spans; unmapped text uses `default` or passes through. |
| `{ first = { { path = ".title" }, "Untitled" } }` | First candidate that produces spans or a timer. |
| `{ count = "details.jobs", where = { path = ".done", eq = true } }` | Counts array elements matching the optional condition. |
| `{ last = ".activities", where = { path = ".type", eq = "tool" }, select = ".label", format = "preview", tone = "accent" }` | Scans the required `last` array backwards for the last element matching optional `where` and outputs only its required `select` field (relative path or `.`). Outputs nothing when unmatched or when `select` is missing (does not search earlier matches). Supports the same `format` and styles as `path`, not `map` or `default`. |
| `{ countBy = "details.tasks", key = ".mode", missing = "task" }` | Optional `when` gates the whole expression. Groups non-null elements by relative `key` in first-appearance order as `<count> <key>` (e.g. `3 executor 1 review`). Keys must be nonempty short identifiers; missing/invalid keys use optional literal `missing` (or are skipped); over 64 groups falls back; outputs nothing when empty; accepts span styles. |
| `{ elapsed = { from = ".started", to = ".ended" } }` | Supplies the first valid timer per card or row without inline text. Uses positive Unix ms; missing or nonpositive `to` means running. Allowed in card or row scope (row scope only in summary sources), never in view titles, markers, or hints. |

## Blocks

Cards, named views, sections, and rows all take block arrays; every block requires `kind` and accepts optional `when`:

| `kind` | Fields |
| --- | --- |
| `line`, `heading`, `field` | `spans`, `text`, or `label` + `value` respectively (value expressions; labels evaluate to plain text). |
| `text`, `markdown`, `code` | `value` (only `text` keeps span styles; `markdown` supports inline emphasis, bold, strike, and code only — no HTML or active links), optional `max_lines` (1–65,536). |
| `output` | Tool item text output (no path or value), optional `max_lines` (1–65,536). |
| `section` | `title` (plain text after evaluation), `blocks`, optional boolean `collapsed` (disallowed in summary sources). |
| `button` | Card only: `key`, `on.click`, optional `label`. |
| `list` | `each` (array path), `row` table, optional `max_rows` or `tail` (mutually exclusive, 1–64). |

Lists filter by `row.when` first: `max_rows` takes the first matches (default 64) and `tail = 5` takes the last five **in source order**. Use at most two list levels (a row-scoped view already starts one level down).

- **Row fields and interaction.** `spans` (title), `meta` (secondary text), `marker` (leading icon), and `hint` (short preview) are value expressions; `markerLabel` evaluates to plain text for hover/accessibility. Only exact `[loading]` in `marker` requests a loading indicator. Choose either `row.on.click` (open named view) or `row.collapsed = true` (fold existing `blocks` with required `spans`), never both; expanding folded rows reveals already-loaded data only.
- **Read-only checklists.** Clients render a list as a read-only checklist only when every row has just body text and a marker, no actions or other content, and every marker is exact `✓`, `☐`, or `[loading]` (`[loading]` replaces the box with a loading indicator). Only untruncated summary cards containing a single read-only checklist show completion progress; both TUI and Web can collapse any summary card.

## Usage projection

`mogu.tools.usage` maps **snapshots, not deltas**. Use `driver = { "pi" }`; all paths and conditions must address `details` or its rows. `mogud` updates working totals from Pi snapshots even if no card is opened; this neither subscribes to plan quotas nor alters native Codex statistics.

- **Identity.** Require `each`, `index`, `live`, and optional `batch` (single path or ordered path array). The task key combines tool name, first nonempty `batch` string (falling back to tool call ID), and nonnegative integer index (if both IDs are missing nothing counts; IDs must be safe and ≤4,096 bytes; missing index defaults to `0`; invalid indices are skipped).
- **`live` and bounds.** Require `input`, `output`, `turns` paths: working totals track the latest `input` (may shrink), highest cumulative `output`, and ignore snapshots whose turn count decreases; counters are nonnegative integers (missing/invalid read as `0`). The observer selects declarations at run reset. Caps: 1,000,000,000 (1B) per token counter, 1,000,000 (1M) turns, 256 live records, 64 KiB raw and 64 KiB encoded JSON; exceeding the budget drops the entire batch.

## Limits and troubleshooting

| Scope | Limit |
| --- | --- |
| Per plugin | 16 tool-view declarations (`register` + `usage`); 8 session summaries (separate limit). |
| Per declaration | 64 KiB encoded JSON, 2,048 JSON values, 256 declaration nodes (including literal map spans). JSON nesting depth: **32** in the Lua encoder, **64** in the Go `toolview` parser (built-in templates). |
| Per input document (`arguments`, `details`) | 2 MiB, 65,536 JSON values, nesting depth 64. |
| Evaluation work budget | 65,536 steps and 4 MiB work bytes. |
| Encoded display output | **8 KiB** per card (tool card or summary source); **64 KiB** per Inspector named view result. |
| Summary source scan window | Newest matching call within the last **8,192** items. |
| Usage projection | 256 live records, 64 KiB raw and 64 KiB encoded JSON, 1B per token counter, 1M turns. |

| Symptom | Main troubleshooting path |
| --- | --- |
| Registration fails (`onLoad` failure) | Unknown fields, unsupported types, unsafe control characters, or invalid branches (even behind a false `when`) reject registration. Check `/setting plugins` or Web **Settings → Plugins** and [reload](plugins.md#reload); failed reloads keep the previous working plugin, while a failed first load provides no view. |
| Card missing or clipped | Limit rows (`max_rows` / `tail`) and lines (`max_lines`) early. `mogud` compacts styles, shortens text, or omits rows to fit the 8 KiB / 64 KiB cap; cards that still exceed the cap, render empty, or fail to match fall back to native rendering. View read failures never alter the original tool result. |
| Declaration shadowed by another plugin | Check declared keys in plugin details; across plugins the lexically smallest ID wins. Use `"toolViews": false` or disable the winning plugin to yield the key. |

Implementation: [registration](../internal/daemon/plugin/tool_views.go), [declaration grammar](../internal/daemon/toolview/compile.go), [named views](../internal/daemon/toolview/named.go), [usage](../internal/daemon/toolview/usage.go), [wire types](../internal/view/tool_display.go).
