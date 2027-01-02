# 声明式工具视图与 Worker / Declarative tool views and Worker

## 简体中文

[English](#english) · [文档](../README.md#文档) · [Lua 插件](plugins.md) · [启用 Worker](#启用-pi-worker) · [注册视图](#注册视图) · [表达式](#路径条件与值) · [排障](#限制与排障)

视图为**已有工具调用**添加卡片、详情与用量，不安装工具、不执行命令、不改对话。原生详情始终可用：[查看 ↗](guide.md#工具结果与视图)。

`mogud` 在 `onLoad` 校验并冻结 Lua 数据表。实时更新和历史均由 Go 求值，不回调 Lua，也不向插件传原始工具数据。未协商视图时不发 `display`（含 `@host`），客户端按原生渲染。[协议](protocol.md#声明式工具视图) · [架构](architecture.md#插件工具视图与-worker)

### Worker 与内置模板

| 工具 / 键 | 来源 | 说明 |
| --- | --- | --- |
| Codex 协作 `codex:worker` | 唯一内置 [`@host` 模板](../internal/daemon/backend/tooldefs/codex/card-collab.json) | 摘要最多 6 个任务、状态和完成数，附 `task` 详情。无用量投影或单独记录 |
| Pi Worker `pi:worker` | 可选 [`worker.lua`](../examples/plugins/worker.lua) | 批次卡片、`task` 详情和实时用量。未启用时显示通用卡片，不计任务用量 |
| 其他工具 | 客户端原生或插件 | 编辑、diff、图片、终端输出有专门视图；其余默认用通用卡片和详情 |

Codemode 嵌套调用仍显示 `worker` 和原始参数。

#### 启用 Pi Worker

1. 审阅并[安装插件](plugins.md#安装并启用)（`id=worker`），打开 **Worker**。此操作不会给 Pi 安装工具。
2. 在插件详情核对 `pi:worker`。视图匹配 Pi 扩展快照中的 `details.kind == "worker-ui"`。
3. 关闭插件可恢复通用卡片并停止统计。只关视图和用量：在 `plugins/config.json` 设 `{"worker":{"toolViews":false}}` 并 `/reload`。

**批次卡片**默认展开，按 `.mode` 计数，续接快照加 `Collected ` 前缀。原调用显示 `details.controlErrors`。最多 12 行：状态、标题、活动预览、预设、轮次、最新输入 ↑ `.usage.lastInput`、累计输出 ↓ 和耗时（优先保存的结束或快照时间）。

**点击任务**按保存的 `.index` 而非 `details.tasks` 下标打开只读 `task`。显示目标、状态、模型、思考、用量、可折叠上下文与约束、活动统计、最近 5 条活动（按 `.id` 展开）及允许的报告字段。后台回执不改旧卡片；实时用量独立统计。

### 注册视图

在 `onLoad` 调用，每次传一张纯数据表：

| 接口 | 用途 |
| --- | --- |
| `mogu.tools.register` | 为 Pi、Codex 或 Antigravity CLI（`agy`）工具提供卡片与可选[命名视图](#卡片与命名视图)。 |
| `mogu.tools.usage` | 从 Pi 快照提取[运行中统计](#用量投影)，不依赖卡片展示。 |
| `mogu.summary.register`（`source`） | 只读[会话摘要来源](#优先级与摘要来源)，直接对最近一次匹配调用求值。 |

例：保存为 `<状态目录>/plugins/audit.lua`。匹配 Pi 的 `audit` 工具，要求 `details.kind == "audit"` 和 `details.jobs`。无用量数据时省略 `mogu.tools.usage`。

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

- 返回表须有与文件名一致的 `id` 和 `description`。两种 `mogu.tools` 接口无返回值。对象用字符串键，数组从 `1` 连续编号。禁止函数、循环引用、空表和混合键。表可复用，注册后修改无效。
- 声明指定 `driver`（`"pi"`、`"codex"`、`"agy"` 的非空无重复列表）、`tool` 和可选 `when`。按工具项驱动匹配，不看下轮模型。`tool` 匹配最后一点后的区分大小写后缀（`acme.review` → `review`），须符合 `[A-Za-z0-9_-]{1,128}`。仅 Codex 支持精确 `server/tool`，两段均须合法且不截断。

### 优先级与摘要来源

1. 每插件 `register` 和 `usage` 合计最多 16 项。同类 `card` 或 `usage` 不得重复 `driver:tool`，即使 `when` 不同。
2. 跨插件按类别和键分别选择 ID 字典序最小者。**先选提供者再判 `when`，不命中不回退。** 插件声明 `codex:worker` 卡片就覆盖 `@host`。卡片不授予历史权限，diff 和图片仍用原生视图。
3. 设置显示全部键，包括被遮蔽项。停用插件或设 `"toolViews": false` 并[重载](plugins.md#重载)即可让出。

`mogu.summary.register` 可用 `source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }` 代替 Lua `render`，可选顶层 `when`。

- `source` 独立限 8 项，不竞争 `driver:tool`。`"toolViews": false` 禁用 `source`，不影响 `render`。
- 只查最近 8,192 项中最新匹配调用。缺失、条件不符、空块或超过 8 KiB 就省略，不再前查。`source.card` 仅限只读 `blocks`；禁按钮、点击、折叠分区或行、行键。`elapsed` 只允许在行内使用。

### 卡片与命名视图

`mogu.tools.register` 必填 `card`（`title`、`badge`、`blocks` 可组合）。顶层 `expanded = true` 建议初始展开。先求值卡片，点击才加载 `views` 中具名详情（标识符命名，必填 `title` 和 `blocks`）。

| 跳转 | 要求 |
| --- | --- |
| 整次调用 | 列表外 `button`，唯一稳定 `key` 和 `on.click.view`。`label` 与 `on.click.label` 互为默认。目标无 `each` 或 `key` |
| 单行 | 仅第一层列表。`each` 与相对 `row.key` 须与目标 `each` 和 `key` 一致。设置 `row.on.click.view`、`row.on.click.label`。按行求值 |

- 两种跳转均可放进 `section`。标签为非空白字面串，≤256 字节。不支持嵌套操作、命令、Lua 回调或视图间跳转。
- `row.key` 用稳定 ID 而非数组下标：非负整数或无控制符的非空白字符串（≤128 字节）。全数组查重，含过滤和省略行。`7` 与 `"7"` 算重复，改类型使旧目标失效。无效或重复键仍可读但不可跳转。无键活动行可展开，不跨快照保留折叠状态。
- 点击时服务复查订阅、绑定、历史权限与父项。重算卡片确认目标可见后只求值所选视图，不启动写者。更新或重连按会话、插件、父项和键定位，不按行号。

### 路径、条件与值

- **路径。** 从 `arguments` 或 `details` 逐层查找对象字段；行内或行级视图 `.` 指当前元素、`.name` 指字段。不支持下标、通配符、插值或上级访问；按点最多 8 段（含根），字段名匹配 `[A-Za-z0-9_-]{1,128}`；缺失与 JSON `null` 均视为不存在。
- **条件。** `{ path = ".status", eq = "done" }` 仅选一种比较：`eq`、`ne`、`["in"]`（标量数组，加引号因 `in` 为 Lua 关键字）、`exists` 或 `nonBlank`（布尔值；`nonBlank = true` 须为含非空白字符的字符串）。不做类型转换；缺失满足 `ne`，不满足 `eq`/`["in"]`。用 `{ all = { ... } }` 或 `{ any = { ... } }` 组合。

**值**可为字面字符串、按序拼接的值数组，或以下表达式：

| 表达式 | 结果 |
| --- | --- |
| `{ text = "Failed", tone = "danger", bold = true }` | 字面片段。片段表达式支持布尔 `bold`、`italic`、`underline`、`strike`、`code` 和 `tone`（`default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`）。 |
| `{ path = ".size", format = "tokens", default = "—" }` | 默认 `text` 展示标量；`preview` 取字符串或数组首项字符串，去首尾空白并截首行至 96 码点（加 `…`）；`tokens` 缩写非负数；`tokens_k`（仅 DSL）按千四舍五入加 `K`（`0`→`0K`，正数 `< 500`→`<1K`，`650`→`1K`，`2400`→`2K`，百万以上仍用 `K`）；`duration` 格式化非负整数毫秒；`time` 转 Unix 毫秒为 UTC RFC 3339；`json` 压缩空白并保留 Unicode 转义。空时回退可选 `default`。 |
| `{ path = ".checks", format = "lines" }` | 字符串显示为文本，数组逐项以 `•` 分行；跳过空白串、null 与空数组，其他值（含非空嵌套数组）保留 JSON。 |
| `{ path = ".status", map = { done = { text = "Done", tone = "success" } }, default = "Other" }` | 替代 `format`，将文本映射到字面串或片段；未命中用 `default`，否则保留原文。 |
| `{ first = { { path = ".title" }, "Untitled" } }` | 取首个产生片段或计时器的候选。 |
| `{ count = "details.jobs", where = { path = ".done", eq = true } }` | 统计满足可选条件的数组元素数。 |
| `{ last = ".activities", where = { path = ".type", eq = "tool" }, select = ".label", format = "preview", tone = "accent" }` | 倒序找 `last` 数组中最后一个满足可选 `where` 的元素，输出必填 `select`（相对路径或 `.`）；无匹配或选中项缺 `select` 时不输出且不继续前查。支持 `format` 与样式，不支持 `map`/`default`。 |
| `{ countBy = "details.tasks", key = ".mode", missing = "task" }` | 可选 `when` 控制整体。按相对 `key` 对非 null 元素分组并按首现顺序显示 `<数量> <key>`（如 `3 executor 1 review`）；key 须为非空短标识符，缺失/无效用可选 `missing`（未设跳过）；超 64 组整体回退；空不输出；支持样式。 |
| `{ elapsed = { from = ".started", to = ".ended" } }` | 每卡或每行仅取首个有效计时器（正整数 Unix 毫秒，`to` 缺失或非正表示运行中），不生成行内文本。仅允许卡片或行作用域（摘要来源仅行作用域），不可用于视图标题、标记或提示。 |

### 块

卡片、视图、分区和行均用块数组（必填 `kind`，可选 `when`）：

| `kind` | 字段 |
| --- | --- |
| `line`、`heading`、`field` | 分别为 `spans`、`text`、`label` + `value`（值表达式；标签为纯文本）。 |
| `text`、`markdown`、`code` | `value`（仅 `text` 保留样式；`markdown` 仅行内斜体、粗体、删除线和代码，无 HTML/链接），可选 `max_lines`（1–65,536）。 |
| `output` | 工具项文本输出（无路径或值），可选 `max_lines`（1–65,536）。 |
| `section` | `title`（纯文本）、`blocks`、可选布尔 `collapsed`（摘要来源禁用）。 |
| `button` | 仅卡片：`key`、`on.click`、可选 `label`。 |
| `list` | `each`（数组路径）、`row` 表、可选 `max_rows` 或 `tail`（二选一，1–64）。 |

列表先按 `row.when` 过滤：`max_rows` 取前 N 项（默认 64），`tail = 5` 取最后 5 项且**保持源顺序**；最多两层（单行视图已占一层）。

- **行字段与交互。** `spans`（标题）、`meta`（辅助文字）、`marker`（前置图标）、`hint`（预览）均为值表达式；`markerLabel` 为悬停/读屏纯文本；仅 `marker` 精确为 `[loading]` 时请求加载指示。`row.on.click` 与 `row.collapsed = true`（配合必填 `spans` 折叠已加载 `blocks`）二选一。
- **只读清单。** 当每行仅有正文与精确标记 `✓`、`☐` 或 `[loading]` 且无操作或其他内容时，客户端渲染为只读清单；未截断且仅含单个清单的摘要卡片显示完成进度，TUI 与 Web 均可折叠摘要卡片。

### 用量投影

`mogu.tools.usage` 只读 Pi **快照，不累加增量**。须用 `driver = { "pi" }`，路径和条件只引用 `details` 或其行。无需打开卡片，不订阅套餐额度，不影响 Codex。

- 必填 `each`、`index`、`live`。键由工具名、批次 ID 和编号组成。可选 `batch`（路径或有序数组）取首个非空字符串，否则用调用 ID。两者皆缺则不计，ID 须安全且 ≤4,096 字节。编号为非负整数，缺失取 `0`，无效则跳过。
- `live` 必填 `input`、`output`、`turns` 路径（非负整数，缺失或无效取 `0`）。取最新输入和最高累计输出，忽略轮数倒退的快照。运行重置时选定声明，超预算整批舍弃。

### 限制与排障

| 范围 | 上限 |
| --- | --- |
| 单个插件 | 16 份工具视图声明（`register` + `usage`）；8 项会话摘要（独立）。 |
| 单份声明 | 编码后 JSON 64 KiB、2,048 值、256 节点（含映射字面片段）；嵌套深度：Lua 编码器 **32**、Go `toolview` 解析器 **64**（内置模板）。 |
| 单份输入（`arguments`、`details`） | 2 MiB、65,536 值、深度 64。 |
| 求值预算 | 65,536 步、4 MiB 处理量。 |
| 展示输出 | 每卡 **8 KiB**（工具卡片或摘要来源）；每次 Inspector 视图 **64 KiB**。 |
| 摘要来源扫描窗口 | 最近 **8,192** 项中最新匹配调用。 |
| 用量投影 | 256 条记录、原始与编码 JSON 各 64 KiB、单 token 10 亿（1,000,000,000）、轮数 100 万（1,000,000）。 |

| 现象 | 排查主路径 |
| --- | --- |
| 注册失败（报 `onLoad` 失败） | 未知字段、不支持类型、不安全控制字符或无效分支（即使 `when` 为假）都会拒绝注册。在 `/setting plugins` 查看状态并[重载](plugins.md#重载)；重载失败保留旧插件，首次失败无视图。 |
| 卡片缺失或被截断 | 尽早用 `max_rows`/`tail` 和 `max_lines` 控量；超 8 KiB / 64 KiB、为空或不匹配时回退原生渲染，视图读取失败不影响原始结果。 |
| 声明被遮蔽 | 在插件详情核对声明键（跨插件 ID 字典序最小胜出），用 `"toolViews": false` 或停用高优先级插件让出。 |

实现：[注册](../internal/daemon/plugin/tool_views.go)、[声明语法](../internal/daemon/toolview/compile.go)、[命名视图](../internal/daemon/toolview/named.go)、[用量](../internal/daemon/toolview/usage.go)、[协议类型](../internal/view/tool_display.go)。

## English

<a id="declarative-tool-views-and-worker"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Lua plugins](plugins.md#english) · [Enable Worker](#pi-worker-setup) · [Register views](#registering-views) · [Expressions](#paths-conditions-and-values) · [Troubleshooting](#limits-and-troubleshooting)

Views add cards, details, and usage to **existing tool calls**. They don't install tools, run commands, or change conversations. Native details stay available via [View ↗](guide.md#tool-results-and-views).

`mogud` validates and freezes Lua tables at `onLoad`. Go evaluates live updates and history without calling Lua or passing raw tool data to plugins. Clients that don't negotiate views get no `display` (including `@host`) and render natively. [Protocol](protocol.md#declarative-tool-views) · [Architecture](architecture.md#plugins-tool-views-and-worker)

### Worker and built-in templates

| Tool / key | Source | Details |
| --- | --- | --- |
| Codex collaboration `codex:worker` | The only built-in [`@host` template](../internal/daemon/backend/tooldefs/codex/card-collab.json) | Up to 6 tasks, status badges, completion count, and `task` details. No usage projection or separate recordings |
| Pi Worker `pi:worker` | Optional [`worker.lua`](../examples/plugins/worker.lua) | Batch card, `task` details, and live usage. Without it: generic card, no task usage |
| Other tools | Native client or plugins | Dedicated views for edits, diffs, images, and terminal output. Others default to generic cards and details |

Nested Codemode calls still show `worker` and original arguments.

#### Pi Worker setup

1. Review and [install](plugins.md#install-and-enable) the plugin (`id=worker`). Enable **Worker**. This doesn't install the Pi tool.
2. Check for `pi:worker` in plugin details. Views match `details.kind == "worker-ui"` in the Pi extension's snapshot.
3. Disable the plugin for generic cards without usage. To suppress views and usage only, set `{"worker":{"toolViews":false}}` in `plugins/config.json` and `/reload`.

**Batch cards** start expanded, count tasks by `.mode`, and prefix continuation snapshots with `Collected `. The original call shows `details.controlErrors`. Up to 12 rows show status, title, last activity, preset, turns, latest input ↑ `.usage.lastInput`, cumulative output ↓, and elapsed time (prefer saved finish or snapshot time).

**Click a task** to open the read-only `task` view by saved `.index`, not its `details.tasks` array position. It shows objective, status, model, thinking, usage, collapsible context and constraints, activity counts, last 5 activities (expand by `.id`), and allowlisted report fields. Background receipts don't update old cards. Live usage is independent.

### Registering views

Call in `onLoad` with one plain data table per call:

| API | Purpose |
| --- | --- |
| `mogu.tools.register` | Summary card and optional [named views](#cards-and-named-views) for Pi, Codex, or Antigravity CLI (`agy`) calls. |
| `mogu.tools.usage` | [Working totals](#usage-projection) projected from Pi snapshots, independent of display. |
| `mogu.summary.register` (`source`) | Read-only [session summary source](#priority-and-summary-sources) evaluated from the latest matching call. |

Example: save as `<state-dir>/plugins/audit.lua` for a Pi `audit` tool with `details.kind == "audit"` and `details.jobs`. Omit `mogu.tools.usage` if there's no usage data.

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

- Return a table with `id` matching the filename stem and a `description`. Both `mogu.tools` APIs return nothing. Use string object keys and dense 1-based arrays. No functions, cycles, empty tables, or mixed keys. Reuse tables freely; edits after registration have no effect.
- Declare `driver` (a nonempty list of distinct `"pi"`, `"codex"`, `"agy"` values), `tool`, and optional `when`. Match the item's own driver, not the next model. Match `tool` by case-sensitive suffix after the final dot (`acme.review` → `review`), using `[A-Za-z0-9_-]{1,128}`. Only Codex supports exact `server/tool` with two valid, untruncated parts.

### Priority and summary sources

1. Up to 16 `register` and `usage` declarations combined per plugin. No duplicate `driver:tool` within `card` or `usage`, even with different `when`.
2. Across plugins, the lexicographically first plugin ID wins per category and key. **Choose the provider before evaluating `when`. No fallback on mismatch.** A plugin's `codex:worker` card replaces `@host`. Cards grant no history access. Diffs and images stay native.
3. Settings lists all keys, including shadowed ones. Disable the plugin or set `"toolViews": false` and [reload](plugins.md#reload) to release a key.

`mogu.summary.register` can replace Lua `render` with `source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }` and optional top-level `when`.

- `source` has a separate limit of 8, outside `driver:tool` competition. `"toolViews": false` disables `source`, not `render`.
- Check only the latest matching call in the newest 8,192 items. Omit on absence, failed conditions, empty blocks, or size over 8 KiB. Never scan back further. `source.card` allows read-only `blocks` only. No buttons, clicks, collapsible sections or rows, or row keys. `elapsed` is row-only.

### Cards and named views

`mogu.tools.register` requires `card` (combine `title`, `badge`, and `blocks`). Top-level `expanded = true` suggests starting expanded. Evaluate the card first. Load named `views` on click only. Each uses an identifier and requires `title` and `blocks`.

| Link | Requirements |
| --- | --- |
| Whole call | `button` outside lists, unique stable `key` and `on.click.view`. `label` and `on.click.label` default to each other. Target has neither `each` nor `key` |
| Single row | First-level lists only. `each` and relative `row.key` must match target `each` and `key` exactly. Set `row.on.click.view` and `row.on.click.label`. Evaluate in row scope |

- Both links can live in `section`. Labels are nonblank literals ≤256 bytes. No nested actions, commands, Lua callbacks, or cross-view jumps.
- Use stable source IDs for `row.key`, not array positions: nonnegative integers or nonblank control-free strings ≤128 bytes. Check duplicates across the entire array, including filtered or omitted rows. `7` and `"7"` collide. Type changes invalidate old targets. Invalid or duplicate keys stay readable but unlinkable. Unkeyed activity rows expand locally without preserving fold state across snapshots.
- On click, the service rechecks subscription, binding, history access, and parent item. Recompute the card to confirm visibility, then evaluate only the selected view. No writer startup. Updates and reconnects resolve by session, plugin, parent item, and key, never row position.

### Paths, conditions, and values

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

### Blocks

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

### Usage projection

`mogu.tools.usage` reads Pi **snapshots, not deltas**. Requires `driver = { "pi" }`. Paths and conditions use only `details` or its rows. No open card or quota subscription required. Codex stats stay unchanged.

- Require `each`, `index`, and `live`. Key by tool name, batch ID, and index. Optional `batch` (path or ordered array) takes the first nonempty string or falls back to call ID. Skip if both are missing. IDs must be safe and ≤4,096 bytes. Use a nonnegative integer index; missing defaults to `0`, invalid skips.
- `live` needs `input`, `output`, and `turns` paths (nonnegative integers, missing/invalid becomes `0`). Keep the latest input and highest cumulative output. Ignore snapshots with decreasing turns. Select declarations at run reset. Drop the whole batch on budget overrun.

### Limits and troubleshooting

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
