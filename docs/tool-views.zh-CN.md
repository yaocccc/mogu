# 声明式工具视图与 Worker

[文档](../README.md#文档) · [Lua 插件](plugins.zh-CN.md) · [English](tool-views.md)

声明式工具视图为**已有工具调用**提供结构化摘要卡片、按需详情页和运行中用量统计，不安装工具、不执行命令，也不改写对话。原生工具详情（**查看 ↗**）始终独立可用，用于核对原始参数、输出和详情。

Lua 仅在 `onLoad` 中构造纯数据表，后台服务（`mogud`）一次性校验并冻结声明，随后实时更新与冷读历史全部在 Go 侧求值，**不再回调 Lua**，也不把原始工具数据传给插件。选择接收视图的客户端渲染求值后的标准块；未协商视图的客户端收不到 `display` 字段（含 `@host`）并全部按原生渲染（见[工具结果与视图](guide.zh-CN.md#工具结果与视图)、[协议](protocol.zh-CN.md#声明式工具视图)与[架构设计](architecture.zh-CN.md#插件工具视图与-worker)）。

## Worker 与内置模板

Mogu 只内置一份工具视图模板：原生 Codex 协作（`codex:worker`）。Pi Worker 无内置模板，需按需启用示例插件 [`worker.lua`](../examples/plugins/worker.lua)。

| 工具 / 键 | 内置模板 | 来源 | 能力说明 | 是否需要插件 |
| --- | --- | --- | --- | --- |
| 原生 Codex 协作（`codex:worker`） | 有（[`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)） | `@host`（保留值） | 实时与重开会话中展示摘要卡片（最多 6 个任务、状态徽章、完成计数）及内置 `task` 详情页；不含用量投影，无单独记录。 | 否 |
| Pi Worker（`pi:worker`） | 无 | `worker` 插件（[`worker.lua`](../examples/plugins/worker.lua)） | 批次卡片、按需 `task` 详情页与实时用量统计。 | 是（按需启用） |
| 其他所有工具 | 无 | 可选用户插件 | 编辑、diff、图片与终端输出使用客户端原生专门视图；其余工具（含 `ask_question`、`web_search`、`fetch_content`、`get_search_content`、`source_check`、`web_enable`、`obs_recall`、`update_plan`）使用通用卡片与详情。 | 可选 |

Mogu 绝不自动安装或启用 `worker.lua`。未启用时，Pi `worker` 调用显示为通用卡片，其任务 token 用量不计入运行中统计。Codemode 嵌套调用仍按普通嵌套调用展示 `worker` 与原始参数，不受 `worker.lua` 影响。

### 启用 Pi Worker

1. **安装脚本。** 在服务主机审阅 [`worker.lua`](../examples/plugins/worker.lua)。按[安装说明](plugins.zh-CN.md#安装并启用)的前两步操作，把示例第一行改成 `id=worker`。这只添加视图，不会给 Pi 安装 Worker 工具。

2. **开启插件。** 在终端（TUI）运行 `/setting plugins` 或在 Web 打开「设置 → 插件」，启用 **Worker**（立即生效）；或把 `"worker"` 加入 `mogud.json` 的 `plugins` 列表后[重载](plugins.zh-CN.md#重载)。
3. **验证生效。** 在插件详情中确认列出 `pi:worker`。`worker.lua` 的全部声明均以 `details.kind == "worker-ui"` 匹配（快照字段由 Pi 扩展定义，不由 Mogu 定义）。

启用后提供三项能力：

- **批次卡片。** 默认展开，按 `.mode` 统计任务数（续接快照带 `Collected ` 前缀），在原调用上显示 `details.controlErrors`，列出最多 12 个任务。每行显示状态标记、标题、最后一条活动预览，以及预设、轮次、最新输入（`↑`，`.usage.lastInput`）、累计输出（`↓`）和耗时（预览可能是结果或其他活动；计时优先使用保存的结束时间或快照时间）。
- **任务详情页（`task` 视图）。** 点击任务行按保存的 `.index` 打开只读 Inspector（不依赖 `details.tasks` 数组下标），按快照已有内容显示目标、状态、模型、思考级别、用量、可折叠上下文与约束、活动统计、最近 5 条活动（按 `.id` 标识、本地展开）和白名单报告字段。该页读取工具保存的快照而非实时记录；后台任务回执不会更新旧卡片。
- **用量统计。** 独立将实时快照计入运行中统计。

**关闭与回退。** 彻底停用请在 `/setting plugins` 或 Web「设置 → 插件」关闭 **Worker**；若需保留插件但关闭其卡片与用量规则，在 `<状态目录>/plugins/config.json` 添加 `{"worker":{"toolViews":false}}` 并执行 `/reload`。两种方式都会让 Pi `worker` 恢复通用卡片并停止任务用量统计。

## 注册视图

以下面向插件开发者。在 `onLoad` 中使用下列声明接口（每次传入一张纯数据表）：

| 声明接口 | 用途 |
| --- | --- |
| `mogu.tools.register` | 为 Pi、Codex 或 Antigravity CLI（`agy`）工具调用提供摘要卡片与可选[命名视图](#卡片与命名视图)。 |
| `mogu.tools.usage` | 从 Pi 快照提取[运行中统计](#用量投影)，不依赖卡片展示。 |
| `mogu.summary.register`（`source`） | 只读的[会话摘要来源](#优先级与摘要来源)，直接从最近一次匹配的工具调用求值。 |

将以下完整示例保存为 `<状态目录>/plugins/audit.lua`。它面向已有的 Pi 工具 `audit`（要求 `details.kind` 为 `"audit"` 且含 `details.jobs` 数组；例如 `{"index":7,"title":"Parser","summary":"Passed"}` 打开后标题为 **Parser**、正文为 **Passed**）。无需用量统计时省去 `mogu.tools.usage` 即可。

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

- **契约与数据结构。** 返回表必填 `id`（与文件名去扩展名一致）和 `description`。`mogu.tools.register` 与 `mogu.tools.usage` 只能在 `onLoad` 中调用，每次接收一张纯数据表且无返回值。用字符串键表示对象、从 `1` 开始的连续下标表示数组；禁止函数、循环引用、空表和混合键。复用局部表安全，注册后再修改不影响声明。
- **驱动与工具名匹配。** 每份声明自带 `driver`（非空不重复数组：`"pi"`、`"codex"`、`"agy"`；按工具项自身驱动匹配，不看下一轮选模）、`tool` 和可选 `when`。`tool` 匹配最后一个点后的区分大小写名称（如 `acme.review` 匹配 `review`），标识符须匹配 `[A-Za-z0-9_-]{1,128}`。仅 Codex 支持精确 MCP 地址 `server/tool`（两段均须合法且不截断）。

## 优先级与摘要来源

- **单插件限额与唯一性。** 每插件在 `mogu.tools.register` 与 `mogu.tools.usage` 中**合计最多 16 份声明**。同插件在**同一类**（`card` 或 `usage`）重复注册 `driver:tool` 键即报错，即使 `when` 不同。
- **跨插件优先级。** 跨插件时，按类别和 `driver:tool` 键各自独立由**插件 ID 字典序最小者**胜出，且**先选定提供者再判断 `when`**（条件不满足不回退到次优）。卡片和用量可分别来自不同插件；卡片不授予会话历史读取权限。
- **内置 `@host` 覆盖。** `@host`（`codex:worker`）为保留值，不是可配置插件。任何已启用插件为 `codex:worker` 声明卡片即整体替换内置模板，即使 `when` 未命中也不回退；diff 与图片仍由客户端原生渲染。
- **可见性与 `"toolViews": false`。** 插件设置列出全部已声明键（含被遮蔽项）。在 `plugins/config.json` 为该插件设 `"toolViews": false` 并[重载](plugins.zh-CN.md#重载)，或直接停用该插件，均可移除其声明式卡片、用量与摘要来源，使被遮蔽插件或 `@host` 重新生效。
- **声明式会话摘要来源。** 在 `mogu.summary.register` 中用 `source` 替代 Lua `render`（如 `source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }`，可选顶层 `when`）。摘要来源计入单独的 8 项摘要限额，不参与 `driver:tool` 键竞争；`"toolViews": false` 会禁用 `source` 摘要，但不影响 Lua `render` 摘要。
- **摘要来源求值规则。** 宿主只在**最近 8,192 项**中选取匹配该工具的**最新一次调用**，原始数据不传给 Lua。数据缺失、`when` 不满足、块为空或编码后超 **8 KiB** 时省略卡片，不回退更早调用。`source.card` 仅允许只读 `blocks`（禁用按钮、点击、可折叠分区/行与行键）；计时器（`elapsed`）仅限行作用域。

## 卡片与命名视图

`mogu.tools.register` 必填 `card`（`title`、`badge`、`blocks` 任意组合；顶层 `expanded = true` 建议初始展开）。初始只求值摘要卡片；较长内容放入以标识符命名的 `views`（每项必填 `title` 与 `blocks`）。

- **整次调用与单行跳转。** 整次调用用 `button` 打开不含 `each` 和 `key` 的视图（必填唯一稳定 `key` 和 `on.click.view`，`label` 与 `on.click.label` 可互为默认）。单行跳转要求卡片列表的 `each` 与相对 `row.key` 同目标视图的 `each`、`key` 完全一致，填写 `row.on.click.view` 与 `row.on.click.label`，视图在选中行作用域内求值。点击与按钮标签须为非空白字面字符串（≤256 字节）。
- **仅卡片可链接。** `button` 放在列表外，行点击仅限第一层列表，两者均可放进 `section`。不支持嵌套操作、命令、Lua 回调或视图间跳转。
- **稳定的 `row.key`。** 始终用数据源稳定 ID，不用数组下标。行键为非负整数或无控制字符的非空白字符串（≤128 字节）；类型须稳定（`7` 和 `"7"` 算重复，改类型会使旧目标失效）。查重覆盖**整个源数组**（含被过滤与省略的行）。缺失、无效或重复的键仍可读，但无键也无点击目标；无键活动行可在本地展开，但不跨快照继承折叠状态。
- **点击鉴权与重连。** 点击时，`mogud` 重新校验订阅、当前绑定、历史读取权限与父项，再重算卡片确认目标仍可见，并在不启动写者的前提下**只求值所选视图**。重排不改身份；更新或重连后按同一会话、插件、父项和键从当前卡片重新解析目标，绝不按行号猜测。

## 路径、条件与值

- **路径。** 从 `arguments` 或 `details` 起逐层查找对象字段；行内或行级视图中 `.` 指当前元素，`.name` 指其字段。不支持数组下标、通配符、插值或上级访问。按点分隔最多 8 段（含根，相对路径根为空段）；字段名匹配 `[A-Za-z0-9_-]{1,128}`。缺失与 JSON `null` 均视为不存在。
- **条件。** 写作 `{ path = ".status", eq = "done" }`，只选**一种**比较：`eq`、`ne`、`["in"]`（标量数组；`in` 是 Lua 关键字须加引号与方括号）、`exists` 或 `nonBlank`（布尔值；`nonBlank = true` 要求含至少一个非空白字符的字符串）。比较不做类型转换；缺失值满足 `ne`，绝不满足 `eq` 或 `["in"]`。用 `{ all = { ... } }` 或 `{ any = { ... } }` 组合。

**值**可为字面字符串、按序拼接的值数组，或下列表达式之一：

| 表达式 | 结果 |
| --- | --- |
| `{ text = "Failed", tone = "danger", bold = true }` | 字面片段。生成片段的表达式均支持布尔样式 `bold`、`italic`、`underline`、`strike`、`code` 和 `tone`（`default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`）。 |
| `{ path = ".size", format = "tokens", default = "—" }` | 默认 `text` 展示标量；`preview` 取字符串或数组首项字符串，去首尾空白并截断首行至 96 Unicode 码点（截断加 `…`）；`tokens` 缩写非负数；`tokens_k`（仅 DSL）按千四舍五入加大写 `K`（`0` → `0K`，正数 `< 500` → `<1K`，`650` → `1K`，`2400` → `2K`，百万以上仍用 `K`）；`duration` 格式化非负整数毫秒；`time` 将 Unix 毫秒转为 UTC RFC 3339；`json` 压缩空白并保留原 Unicode 转义。结果为空时回退可选 `default`。 |
| `{ path = ".checks", format = "lines" }` | 字符串按文本显示，数组逐项以 `•` 分行显示；跳过空白字符串、null 与空数组，其他值（含非空嵌套数组）保留 JSON。 |
| `{ path = ".status", map = { done = { text = "Done", tone = "success" } }, default = "Other" }` | 替代 `format`，将文本映射到字面字符串或片段；未命中用 `default`，未设则保留原文。 |
| `{ first = { { path = ".title" }, "Untitled" } }` | 取首个产生片段或计时器的候选。 |
| `{ count = "details.jobs", where = { path = ".done", eq = true } }` | 统计满足可选条件的数组元素数。 |
| `{ last = ".activities", where = { path = ".type", eq = "tool" }, select = ".label", format = "preview", tone = "accent" }` | 从后往前查找必填 `last` 数组中最后一个满足可选 `where` 的元素，只输出其必填 `select` 字段（相对路径或 `.`）。无匹配或选中项缺 `select` 时不输出且不继续向前查找。支持与 `path` 相同的 `format` 和样式，不支持 `map` 或 `default`。 |
| `{ countBy = "details.tasks", key = ".mode", missing = "task" }` | 可选 `when` 控制整个表达式。按相对字段 `key` 对非 null 元素分组，按首次出现顺序显示为 `<数量> <key>`（如 `3 executor 1 review`）。key 须为非空短标识符；缺失/无效用可选字面 `missing`（未设则跳过）；超 64 组整体回退；空时不输出；支持片段样式。 |
| `{ elapsed = { from = ".started", to = ".ended" } }` | 每张卡片或每行仅取首个有效计时器，不生成行内文本。使用正整数 Unix 毫秒，`to` 缺失或非正表示运行中。仅允许卡片或行作用域（摘要来源仅限行作用域），不可用于视图标题、标记或提示。 |

## 块

卡片、命名视图、分区和行均使用块数组；每个块必填 `kind`，可选 `when`：

| `kind` | 字段 |
| --- | --- |
| `line`、`heading`、`field` | 分别为 `spans`、`text`、`label` + `value`（均为值表达式；标签求值为纯文本）。 |
| `text`、`markdown`、`code` | `value`（仅 `text` 保留片段样式；`markdown` 仅支持行内斜体、粗体、删除线和代码，不支持 HTML 或可点击链接），可选 `max_lines`（1–65,536）。 |
| `output` | 工具项文本输出（无需路径或值），可选 `max_lines`（1–65,536）。 |
| `section` | `title`（求值为纯文本）、`blocks`、可选布尔 `collapsed`（摘要来源禁用）。 |
| `button` | 仅卡片：`key`、`on.click`、可选 `label`。 |
| `list` | `each`（数组路径）、`row` 表、可选 `max_rows` 或 `tail`（二选一，范围 1–64）。 |

列表先按 `row.when` 过滤：`max_rows` 取前 N 项（默认 64），`tail = 5` 取最后 5 项且**保持源顺序**。列表最多两层（单行视图已占一层）。

- **行字段与交互。** `spans`（标题）、`meta`（辅助文字）、`marker`（前置图标）、`hint`（简短预览）均为值表达式；`markerLabel` 求值为悬停/读屏纯文本。仅 `marker` 精确为 `[loading]` 时请求加载指示。`row.on.click`（打开命名视图）与 `row.collapsed = true`（配合必填 `spans` 折叠已有 `blocks`）二选一；展开折叠行只显示已加载数据，无逐条拉取接口。
- **只读清单。** 仅当列表每行都只有正文与标记、无操作或其他内容，且标记精确为 `✓`、`☐` 或 `[loading]` 时，客户端渲染为只读清单（`[loading]` 用加载指示替代复选框）。只有未截断且仅含一个只读清单的摘要卡片才显示完成进度；TUI 和 Web 均可折叠任意摘要卡片。

## 用量投影

`mogu.tools.usage` 映射**快照而非增量**，统计请用 `driver = { "pi" }`，路径和条件只能引用 `details` 或其行。即使无人打开卡片，`mogud` 也会从 Pi 快照更新运行中统计；这既不订阅套餐额度，也不改变原生 Codex 统计。

- **任务标识。** 必填 `each`、`index`、`live`；可选 `batch`（单路径或有序路径数组）。标识由工具名、首个非空 `batch` 字符串（否则用工具调用 ID）和非负整数编号组成（两者皆缺时不统计；ID 须安全且 ≤4,096 字节；缺失编号默认 `0`，无效编号跳过）。
- **`live` 与上限。** 必填 `input`、`output`、`turns` 路径：运行中取最新 `input`（可减少）和最高累计 `output`，忽略轮数倒退的快照；计数器为非负整数（缺失/无效按 `0`）。观察器在运行重置时选定声明。单 token 计数上限 1,000,000,000（10 亿），轮数上限 1,000,000（100 万），单次投影最多 256 条记录、原始与编码后 JSON 各限 64 KiB，超限时整批舍弃。

## 限制与排错

| 范围 | 上限 |
| --- | --- |
| 单个插件 | 16 份工具视图声明（`register` + `usage`）；8 项会话摘要（独立限额）。 |
| 单份声明 | 编码后 JSON 64 KiB、2,048 个 JSON 值、256 个声明节点（含映射中的字面片段）；JSON 嵌套深度：Lua 编码器 **32**，Go `toolview` 解析器 **64**（内置模板）。 |
| 单份输入（`arguments`、`details`） | 2 MiB、65,536 个 JSON 值、嵌套深度 64。 |
| 求值预算 | 65,536 步和 4 MiB 处理量。 |
| 编码后展示输出 | 每张卡片 **8 KiB**（工具卡片或摘要来源）；每次 Inspector 命名视图 **64 KiB**。 |
| 摘要来源扫描窗口 | 最近 **8,192** 项中最新一次匹配调用。 |
| 用量投影 | 256 条记录、原始与编码后 JSON 各 64 KiB、单 token 10 亿、轮数 100 万。 |

| 现象 | 排查主路径 |
| --- | --- |
| 注册失败（显示 `onLoad` 失败） | 未知字段、不支持类型、不安全控制字符或无效分支（即使被 `when` 隐藏）均会拒绝注册。在 `/setting plugins` 或 Web「设置 → 插件」查看状态并[重载](plugins.zh-CN.md#重载)；重载失败保留旧可用插件，首次失败无视图。 |
| 卡片未显示或被截断 | 尽早用 `max_rows` / `tail` 和 `max_lines` 控量。`mogud` 会压缩样式、截断文字或省略行以适配 8 KiB / 64 KiB 上限；仍超限、为空或不匹配时回退原生渲染。视图读取失败不影响原始工具结果。 |
| 声明被另一插件遮蔽 | 在插件详情查看已声明键；跨插件按 ID 字典序最小者胜出。可用 `"toolViews": false` 或停用高优先级插件让出该键。 |

实现：[注册](../internal/daemon/plugin/tool_views.go)、[声明语法](../internal/daemon/toolview/compile.go)、[命名视图](../internal/daemon/toolview/named.go)、[用量](../internal/daemon/toolview/usage.go)、[协议类型](../internal/view/tool_display.go)。
