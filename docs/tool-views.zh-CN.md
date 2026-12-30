# 声明式工具视图与 Worker

[文档](../README.md#文档) · [Lua 插件](plugins.zh-CN.md) · [English](tool-views.md)

声明式工具视图为**已有工具调用**提供摘要卡片、按需详情页和运行中用量统计，不安装工具、不执行命令，也不改写对话；原生详情（**查看 ↗**）始终独立可用。

Lua 仅在 `onLoad` 构造纯数据表，后台服务（`mogud`）一次校验并冻结后，实时更新与冷读历史全在 Go 侧求值，**不再回调 Lua**，也不把原始工具数据传给插件。未协商视图的客户端收不到 `display`（含 `@host`）并按原生渲染（见[工具结果与视图](guide.zh-CN.md#工具结果与视图)、[协议](protocol.zh-CN.md#声明式工具视图)、[架构设计](architecture.zh-CN.md#插件工具视图与-worker)）。

## Worker 与内置模板

Mogu 仅内置原生 Codex 协作（`codex:worker`）模板；Pi Worker 需按需启用示例插件 [`worker.lua`](../examples/plugins/worker.lua)（Mogu 绝不自动安装或启用）：

| 工具 / 键 | 来源 | 说明 |
| --- | --- | --- |
| 原生 Codex 协作（`codex:worker`） | 内置 `@host`（[`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)） | 无需插件。展示摘要卡片（≤6 任务、状态徽章、完成数）与内置 `task` 详情页；不含用量投影或单独记录。 |
| Pi Worker（`pi:worker`） | [`worker.lua`](../examples/plugins/worker.lua)（按需启用） | 提供批次卡片、按需 `task` 详情页与实时用量统计。未启用时显示为通用卡片，且不计入运行中统计。 |
| 其他工具 | 客户端原生 / 可选插件 | 编辑、diff、图片与终端输出用原生专门视图；其余工具（含 `ask_question`、`web_search`、`fetch_content`、`get_search_content`、`source_check`、`web_enable`、`obs_recall`、`update_plan`）用通用卡片与详情。 |

Codemode 嵌套调用仍按普通嵌套调用展示 `worker` 与原始参数，不受 `worker.lua` 影响。

### 启用 Pi Worker

1. **安装并启用。** 审阅 [`worker.lua`](../examples/plugins/worker.lua)，按[安装并启用](plugins.zh-CN.md#安装并启用)复制（首行改 `id=worker`）并开启 **Worker**（仅添加视图，不给 Pi 安装 Worker 工具）。
2. **验证。** 插件详情列出 `pi:worker`；声明均以 `details.kind == "worker-ui"` 匹配（快照字段由 Pi 扩展定义）。

启用后提供三项能力：

- **批次卡片。** 默认展开，按 `.mode` 统计任务数（续接快照带 `Collected ` 前缀），在原调用显示 `details.controlErrors`，列出最多 12 个任务（含状态标记、标题、最后活动预览、预设、轮次、最新输入 `↑` `.usage.lastInput`、累计输出 `↓` 与耗时；计时优先使用保存的结束或快照时间）。
- **任务详情页（`task`）。** 点击行按保存的 `.index` 打开只读 Inspector（不依赖 `details.tasks` 下标），展示目标、状态、模型、思考级别、用量、可折叠上下文与约束、活动统计、最近 5 条活动（按 `.id` 本地展开）与白名单报告字段。读取的是保存快照而非实时记录；后台回执不更新旧卡片。
- **用量统计。** 独立将实时快照计入运行中统计。

**关闭与回退。** 在设置中关闭 **Worker** 可彻底移除；若需保留插件但关闭其视图与用量，在 `plugins/config.json` 设 `{"worker":{"toolViews":false}}` 并 `/reload`。两种方式均恢复通用卡片并停止任务用量统计。

## 注册视图

以下面向插件开发者。在 `onLoad` 中调用下列声明接口（每次传入一张纯数据表）：

| 接口 | 用途 |
| --- | --- |
| `mogu.tools.register` | 为 Pi、Codex 或 Antigravity CLI（`agy`）工具提供卡片与可选[命名视图](#卡片与命名视图)。 |
| `mogu.tools.usage` | 从 Pi 快照提取[运行中统计](#用量投影)，不依赖卡片展示。 |
| `mogu.summary.register`（`source`） | 只读[会话摘要来源](#优先级与摘要来源)，直接对最近一次匹配调用求值。 |

将以下示例保存为 `<状态目录>/plugins/audit.lua`（面向 Pi 工具 `audit`，要求 `details.kind == "audit"` 且含 `details.jobs`；无用量数据时可省去 `mogu.tools.usage`）：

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

- **契约与数据结构。** 返回表必填 `id`（与文件名一致）和 `description`。两接口仅限 `onLoad` 调用且无返回值；对象用字符串键，数组从 `1` 连续编号，禁止函数、循环引用、空表和混合键；局部表可复用，注册后修改无效。
- **驱动与工具名。** 每份声明指定非空不重复的 `driver`（`"pi"`、`"codex"`、`"agy"`，按工具项自身驱动匹配，不看下一轮选模）、`tool` 和可选 `when`。`tool` 匹配最后一点后的区分大小写后缀（`acme.review` 匹配 `review`），须符合 `[A-Za-z0-9_-]{1,128}`；仅 Codex 支持精确 MCP 地址 `server/tool`（两段均须合法且不截断）。

## 优先级与摘要来源

- **限额与竞争。** 单插件在 `register` 与 `usage` 合计最多 16 份声明；同插件同类（`card` 或 `usage`）重复 `driver:tool` 即报错（即使 `when` 不同）。跨插件按类别与 `driver:tool` 键独立由**插件 ID 字典序最小者**胜出，且**先选提供者再判 `when`**（不命中不回退）。卡片与用量可来自不同插件；卡片不授予历史读取权限。
- **覆盖与禁用。** `@host`（`codex:worker`）为保留内置模板；任何已启用插件声明 `codex:worker` 卡片即整体替换内置模板（`when` 未命中也不回退；diff 与图片仍原生渲染）。设置页列出全部声明键（含被遮蔽项）；通过 `"toolViews": false` + [重载](plugins.zh-CN.md#重载)或停用插件可让出该键。
- **声明式摘要来源。** `mogu.summary.register` 可传 `source` 替代 Lua `render`（如 `source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }`，可选顶层 `when`）。摘要来源占独立 8 项限额，不参与 `driver:tool` 竞争，受 `"toolViews": false` 禁用（Lua `render` 不受影响）。
- **摘要来源求值。** 宿主仅扫描**最近 8,192 项**中最新一次匹配调用；缺失、不满足 `when`、空块或超 **8 KiB** 时省略且不查更早调用。`source.card` 仅限只读 `blocks`（禁按钮、点击、可折叠分区/行与行键），`elapsed` 仅限行作用域。

## 卡片与命名视图

`mogu.tools.register` 必填 `card`（`title`、`badge`、`blocks` 任意组合；顶层 `expanded = true` 建议初始展开）；初始只求值摘要卡片，长详情放入标识符命名的 `views`（每项必填 `title` 与 `blocks`）。

- **卡片链接。** 整次调用用 `button`（列表外，唯一稳定 `key` 与 `on.click.view`，`label` 与 `on.click.label` 互为默认）打开无 `each`/`key` 的视图；单行跳转仅限第一层列表，须使列表 `each` 和相对 `row.key` 与目标视图 `each`/`key` 完全一致，并设 `row.on.click.view` 与 `row.on.click.label`（视图在行作用域求值）。两者均可放进 `section`；标签须为非空白字面串（≤256 字节）。不支持嵌套操作、命令、Lua 回调或视图间跳转。
- **稳定的 `row.key`。** 必须用数据源稳定 ID，不用数组下标。可为非负整数或无控制字符的非空白字符串（≤128 字节）；保持类型稳定（`7` 与 `"7"` 算重复，改类型会使旧目标失效）。查重覆盖**整个源数组**（含过滤/省略行）。缺失、无效或重复的键仍可读但无点击目标；无键活动行可在本地展开，不跨快照继承折叠状态。
- **点击鉴权与重连。** 点击时 `mogud` 复查订阅、当前绑定、历史权限与父项，重算卡片确认目标仍可见后**仅求值所选视图**（不启动写者）。重排不改身份；更新或重连后按会话、插件、父项与键从当前卡片解析，绝不按行号猜测。

## 路径、条件与值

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

## 块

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

## 用量投影

`mogu.tools.usage` 映射**快照而非增量**，须用 `driver = { "pi" }`，路径与条件仅引用 `details` 或其行。即使无人打开卡片也会更新运行中统计，既不订阅套餐额度也不影响原生 Codex 统计。

- **任务标识。** 必填 `each`、`index`、`live`，可选 `batch`（单路径或有序数组）。任务键由工具名、首个非空 `batch` 字符串（否则取工具调用 ID）与非负整数编号组成（两者皆缺不统计；ID 须安全 ≤4,096 字节；缺编号默认 `0`，无效编号跳过）。
- **`live` 计数器。** 必填 `input`、`output`、`turns` 路径（非负整数，缺失/无效按 `0`）：取最新 `input`（可减）与最高累计 `output`，忽略轮数倒退的快照；观察器在运行重置时选定声明。超出下方投影预算时整批舍弃。

## 限制与排障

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
| 注册失败（报 `onLoad` 失败） | 未知字段、不支持类型、不安全控制字符或无效分支（即使 `when` 为假）都会拒绝注册。在 `/setting plugins` 查看状态并[重载](plugins.zh-CN.md#重载)；重载失败保留旧插件，首次失败无视图。 |
| 卡片缺失或被截断 | 尽早用 `max_rows`/`tail` 和 `max_lines` 控量；超 8 KiB / 64 KiB、为空或不匹配时回退原生渲染，视图读取失败不影响原始结果。 |
| 声明被遮蔽 | 在插件详情核对声明键（跨插件 ID 字典序最小胜出），用 `"toolViews": false` 或停用高优先级插件让出。 |

实现：[注册](../internal/daemon/plugin/tool_views.go)、[声明语法](../internal/daemon/toolview/compile.go)、[命名视图](../internal/daemon/toolview/named.go)、[用量](../internal/daemon/toolview/usage.go)、[协议类型](../internal/view/tool_display.go)。
