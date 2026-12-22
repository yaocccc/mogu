# 声明式工具视图与 Worker

[English](tool-views.md) · [文档导航](../README.zh-CN.md#文档) · [Lua 插件](plugins.zh-CN.md) · [协议](protocol.zh-CN.md#声明式工具视图) · [架构设计](architecture.zh-CN.md#插件工具视图与-worker)

声明式工具视图描述**已有的工具调用**，不安装工具、不执行命令，也不改写对话。Lua 在 `onLoad` 中构造纯数据表，`mogud` 一次性校验并固定声明，随后对实时更新和冷读历史全部在 Go 侧求值，**不再调用 Lua**，也不把原始工具数据传给插件。选择接收工具视图的客户端渲染求值后的标准块，不接收模板；其他客户端沿用原生渲染。工具本身的原生详情入口（**查看 ↗**）始终独立可用，用于核对原始参数、输出和详情数据。

| 声明接口 | 用途 |
| --- | --- |
| `mogu.tools.register` | 为 Pi 或 Codex 工具调用提供摘要卡片和可选的[命名视图](#卡片与命名视图)（每次调用传一张表）。 |
| `mogu.tools.usage` | 从 Pi 快照提取[运行中和首页统计](#用量投影)，不依赖展示（每次调用传一张表）。 |
| `mogu.summary.register`（`source`） | 只读的[会话摘要来源](#优先级与摘要来源)，直接从最近一次匹配的工具调用求值，无需 Lua 回调。 |

## Worker 与内置模板

Mogu 只内置一份工具视图模板：原生 Codex 协作（`codex:worker`）。Pi Worker 没有内置模板，需按需启用可选插件 [`worker.lua`](../examples/plugins/worker.lua)。

| 工具 / 键 | 内置模板 | 来源 | 提供的能力 | 是否需要插件 |
| --- | --- | --- | --- | --- |
| 原生 Codex 协作（`codex:worker`） | 有（[`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)） | `@host`（保留值） | 在实时和重开的会话中展示摘要卡片（最多 6 个任务、状态徽章、完成计数）与内置 `task` 详情页；不含用量投影，也没有单独记录。 | 否 |
| Pi Worker（`pi:worker`） | 无 | `worker` 插件（[`worker.lua`](../examples/plugins/worker.lua)） | 批次卡片、按需加载的 `task` 详情页、**WORKERS** 会话摘要，以及实时 + 最终用量统计。 | 是（按需启用） |
| 其他所有工具 | 无 | 可选用户插件 | 编辑、diff、图片与终端输出使用客户端原生专门视图；其余工具（包括 `ask_question`、`web_search`、`fetch_content`、`get_search_content`、`source_check`、`web_enable`、`obs_recall` 和 `update_plan`）使用通用卡片与详情。 | 可选 |

- **未启用 `worker.lua` 时。** Mogu 绝不自动安装或启用 `worker.lua`。没有 `worker.lua`（或等效声明）时，Pi `worker` 调用显示为通用工具卡片，其任务的 token 用量既不计入运行中统计，也不计入首页统计。
- **Codemode 嵌套调用。** Codemode 卡片仍按普通嵌套调用展示 `worker` 及其原始参数，不受 `worker.lua` 影响。
- **不支持视图的客户端。** 未协商声明式工具视图的客户端收不到任何 `display` 字段（包括 `@host`），所有调用均按原生方式渲染。见[工具结果与视图](guide.zh-CN.md#工具结果与视图)和[协议](protocol.zh-CN.md#声明式工具视图)。

### 启用 Pi Worker

1. **安装 [`worker.lua`](../examples/plugins/worker.lua)。** 在 daemon 主机的仓库根目录运行下列命令，不覆盖已有文件（若状态目录不是默认路径，请替换 `state_dir`；详见[安装并启用插件](plugins.zh-CN.md#安装并启用)）：

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/worker.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ] && [ ! -e "$state_dir/plugins/worker/init.lua" ]; then
     install -m 0600 examples/plugins/worker.lua "$dest"
   fi
   ```

2. **启用 `worker`（Worker）。**
   - TUI：运行 `/setting plugins`，选择 **Worker** 并打开第一项开关（立即生效）。
   - Web：打开 **Settings → Plugins**，选择 **Worker** 并启用。
   - 或在 `mogud.json` 的 `plugins` 列表中加入 `"worker"`，然后[重载](plugins.zh-CN.md#重载)（`/reload`）或重启 `mogud`。
3. **确认生效。** 插件详情中应列出 `pi:worker`。`worker.lua` 中的各项声明均检查 `details.kind == "worker-ui"`；快照字段由 Pi 扩展定义，不由 Mogu 定义。

启用后，`worker.lua` 提供四部分功能：

1. **批次卡片。** 默认展开，按 `.mode` 统计任务数（续接快照带 `Collected ` 前缀），在原调用上显示 `details.controlErrors`，并列出最多 12 个任务。每行展示状态标记、标题和最后一条活动预览，以及预设、轮次、最新输入（`↑`，`.usage.lastInput`）、累计输出（`↓`）和耗时。预览可能是结果或其他活动，不一定是参数；计时优先使用保存的结束时间或快照时间。
2. **任务详情页（`task` 视图）。** 点击任务行按任务保存的 `.index` 打开只读 Inspector（不依赖它在 `details.tasks` 中的数组位置）。按快照已有内容显示目标、状态、模型、思考级别、用量、可折叠的上下文与约束、活动统计、最近五条活动（用 `.id` 标识，可在本地展开详情）及白名单报告字段。该页面读取工具保存的快照，而非实时执行记录；后台任务回执不会更新旧卡片。
3. **`WORKERS` 会话摘要。** 显示最新批次中正在运行的任务，最多 12 项。每项占两行：第一行显示加载图标和任务标题，第二行用淡色在左侧显示预设和角色，有计时数据时在右侧显示耗时。没有运行中的任务时显示 **WORKERS 0** 和 `No running worker`。
4. **用量统计。** 独立将实时快照计入运行中统计；`completed`、`failed`、`blocked` 和 `cancelled` 任务可计入首页历史。

若想保留插件但去掉卡片、摘要来源和用量规则，可在 `<state-dir>/plugins/config.json` 中设置 `{"worker":{"toolViews":false}}` 并执行 `/reload`；若要彻底移除，请在 `/setting plugins` 或 Web **Settings → Plugins** 中关闭 **Worker**。两种情况下 Pi `worker` 调用都会恢复为通用卡片，并不再统计任务用量。

## 注册视图

将以下完整插件保存为 `<state-dir>/plugins/audit.lua`。它面向已有的 Pi 工具 `audit`，要求 `details.kind` 为 `"audit"` 且包含 `details.jobs` 数组。例如任务 `{"index":7,"title":"Parser","summary":"Passed"}` 打开后标题为 **Parser**、正文为 **Passed**。工具不提供用量数据时，省去 `mogu.tools.usage` 调用即可。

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

- **插件契约。** 返回表必填 `id`（与文件名去掉扩展名一致）和 `description`。`mogu.tools.register` 与 `mogu.tools.usage` 都只能在 `onLoad` 中调用，每次只接收一张纯数据表，无返回值。用字符串键表示对象，从 `1` 开始的连续下标表示数组；不要使用函数、循环引用、空表或混合键。可以复用局部表——注册后再修改不影响声明。
- **驱动匹配。** 每份声明都有自己的 `driver`、`tool` 和可选 `when` 条件。`driver` 必须是非空、不重复的数组（`"pi"`、`"codex"`）。按工具项自身的驱动匹配，不看下一轮的模型选择。
- **工具名匹配。** `tool` 匹配最后一个点之后的名称，区分大小写，例如 `acme.review` 匹配 `review`。标识符须匹配 `[A-Za-z0-9_-]{1,128}`。只有 Codex 支持精确的 MCP 地址 `server/tool`；两段都必须是合法标识符，且均不截断。

## 优先级与摘要来源

- **单插件上限与唯一性。** 每个插件在 `mogu.tools.register` 与 `mogu.tools.usage` 中**合计最多注册 16 份工具视图声明**。同一插件在**同一类**中重复注册 `driver:tool` 键会报错，即使 `when` 条件不同也一样。
- **跨插件优先级。** 跨插件时，每类（`card` 与 `usage`）和每个 `driver:tool` 键独立按**插件 ID 字典序最小者**胜出，且**先选定提供者再判断 `when`**。条件不满足不会尝试下一名。卡片和用量可以分别来自两个插件；卡片不授予会话历史读取权限。
- **内置 `@host` 覆盖。** `@host`（`codex:worker`）为保留值，不是可配置的插件。任何已启用插件只要为 `codex:worker` 声明了卡片，就会整体替换内置模板，即使其 `when` 条件未命中也不回退。diff 和图片仍由客户端原生渲染。
- **可见性与 `toolViews: false`。** 插件设置列出所有已声明的键，包括被遮蔽的声明。在 `plugins/config.json` 中为对应插件分组设置 `"toolViews": false`（例如 `{"worker":{"toolViews":false}}`）并执行 `/reload`（见[重载](plugins.zh-CN.md#重载)），即可跳过该插件全部声明式卡片、用量投影与摘要来源，同时保留其其他功能。停用插件同样会移除这些声明，使其他插件或 `@host` 重新生效。
- **声明式会话摘要来源。** 在 `mogu.summary.register` 中可用 `source` 替代 Lua `render` 回调函数——如 [`updatePlan.lua`](../examples/plugins/updatePlan.lua)（`source = { driver = { "pi" }, tool = "update_plan", card = { blocks = blocks } }`）与 [`worker.lua`](../examples/plugins/worker.lua)（`WORKERS`）。支持可选的顶层 `when`。摘要来源单独计入每插件摘要限额（8 项），不参与上述 `driver:tool` 键竞争；`"toolViews": false` 禁用声明式 `source` 摘要，但不影响 Lua `render` 摘要。
- **摘要来源求值规则。** 宿主仅在**最近 8,192 项**中选取匹配该工具的**最新一次调用**，原始数据不传给 Lua。数据缺失、条件不满足、块为空或编码后超过 **8 KiB** 时省略卡片，不回退到更早调用。`source.card` 只允许只读 `blocks`——不支持按钮、点击、可折叠分区/行或行键；计时器（`elapsed`）仅允许放在行作用域内。

## 卡片与命名视图

`mogu.tools.register` 必须提供 `card`，其中 `title`、`badge`、`blocks` 可任意组合。顶层 `expanded = true` 建议初始展开。初始仅求值摘要卡片。较长内容放入 `views`，以标识符命名，每个视图必填 `title` 和 `blocks`。

- **整次调用。** 用 `button` 打开不含 `each` 和 `key` 的视图。按钮须提供唯一、稳定的标识符 `key` 和 `on.click.view`。可见的 `label` 与 `on.click.label` 可互为默认值。
- **单行。** 卡片列表的 `each` 和相对路径 `row.key` 必须与目标视图的 `each`、`key` 分别完全一致。填写 `row.on.click.view` 和 `row.on.click.label`。视图的 `title` 和 `blocks` 都在选中行作用域内求值。点击标签和按钮标签都须为非空白字面字符串，最多 256 字节。
- **只有卡片能链接。** 按钮放在列表外，行点击仅用于第一层列表，两者都可放在 `section` 中。不支持嵌套操作、命令、Lua 回调或视图间跳转。

`row.key` 始终使用数据源中的稳定 ID，不用数组位置。行键可取非负整数或不含控制字符、最多 128 字节的非空白字符串。类型须保持稳定：`7` 和 `"7"` 算重复，但改变类型会使旧目标失效。查重覆盖**整个源数组**，包括被过滤和省略的行。缺失、无效或重复的键不影响阅读，但对应行无键，也没有点击目标。无键的活动行仍可在本地展开，但不应跨快照继承折叠状态。

点击时，`mogud` 重新检查订阅、当前绑定、历史读取权限和父项，再对卡片求值，确认目标仍可见。只读 Inspector 按最新数据**只求值所选视图**，不启动写者。重排不改变任务身份。更新或重连后，客户端从同一会话、插件、父项和键对应的当前卡片重新解析目标。目标隐藏、过期或无权访问时，不能按行号猜测。核对原文仍可使用独立的原生工具详情入口。

## 路径、条件与值

- **路径。** 从 `arguments` 或 `details` 开始逐层查找对象字段。行内（或行级视图内）的 `.` 指当前元素，`.name` 指它的字段。不支持数组下标、通配符、插值或回到上级。按点分隔最多 8 段，含根（相对路径的根为空段）；字段名遵循标识符规则（`[A-Za-z0-9_-]{1,128}`）。字段缺失和 JSON `null` 都视为不存在。
- **条件。** 写作 `{ path = ".status", eq = "done" }`，只选**一种**比较：`eq`、`ne`、`["in"]`（标量数组；`in` 是 Lua 关键字，须加引号和方括号）、`exists` 或 `nonBlank`（后两者为布尔值；`nonBlank = true` 要求字段是含至少一个非空白字符的字符串）。字符串、数字、布尔值比较时不转换类型。缺失值满足 `ne`，绝不满足 `eq` 或 `["in"]`。用 `{ all = { ... } }` 或 `{ any = { ... } }` 组合条件。

**值**可以是字面字符串、按序拼接的值数组，或下列表达式之一：

| 表达式 | 结果 |
| --- | --- |
| `{ text = "Failed", tone = "danger", bold = true }` | 字面文本片段。生成片段的表达式支持布尔样式 `bold`、`italic`、`underline`、`strike`、`code`，以及 `tone`（`default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`）。 |
| `{ path = ".size", format = "tokens", default = "—" }` | 默认格式 `text` 展示标量（要直接显示可读文字，请对字符串字段或列表元素使用 `text`）。`preview` 取字符串或数组首项中的字符串，去除首尾空白后展示首行，最多 96 个 Unicode 码点，截断时加 `…`。`tokens` 缩写非负数；`tokens_k`（仅 DSL）按千四舍五入为整数并加大写 `K`（`0` → `0K`，大于零且 `< 500` → `<1K`，`650` → `1K`，`2400` → `2K`，百万以上仍用 `K`）。`duration` 接收非负整数毫秒；`time` 将 Unix 毫秒转为 UTC RFC 3339 时间；`json` 压缩 JSON 空白并保留原有的 Unicode 转义。结果为空时回退到可选 `default`。 |
| `{ path = ".checks", format = "lines" }` | 字符串显示为文本，数组逐项以 `•` 开头分行显示。跳过空白字符串、null 和空数组；其他值（含非空嵌套数组）保留 JSON 表示。 |
| `{ path = ".status", map = { done = { text = "Done", tone = "success" } }, default = "Other" }` | 代替 `format`，将文本映射到字面字符串或字面片段。未匹配时使用 `default`，未设默认值则保留原文。 |
| `{ first = { { path = ".title" }, "Untitled" } }` | 取首个产生片段或计时器的候选。 |
| `{ count = "details.jobs", where = { path = ".done", eq = true } }` | 统计满足可选条件的数组元素数。 |
| `{ last = ".activities", where = { path = ".type", eq = "tool" }, select = ".label", format = "preview", tone = "accent" }` | 在必填的 `last` 路径所指数组中从后往前查找最后一个满足可选 `where`（相对数组元素）的元素，只输出其必填的 `select` 字段（相对路径或 `.`）。无值或无匹配时不输出。支持与 `path` 相同的 `format` 和样式，不支持 `map` 或 `default`。选中项缺少 `select` 字段时，不再向前查找。 |
| `{ countBy = "details.tasks", key = ".mode", missing = "task" }` | 可选 `when` 控制整个表达式，不逐项筛选。将数组中非 null 元素按相对字段 `key` 分组，按首次出现顺序显示为 `<数量> <key>`（例如 `3 executor 1 review`）。key 须为非空短标识符；缺失或无效时使用可选字面值 `missing`，未设置则跳过该元素。超过 64 组时整个表达式回退。结果为空时不输出。支持片段样式。 |
| `{ elapsed = { from = ".started", to = ".ended" } }` | 每张卡片或每行只取首个有效计时器，不生成行内文本。使用正整数 Unix 毫秒；`to` 缺失或非正表示仍在运行。允许放在卡片或行作用域内（摘要来源中仅限行作用域），不可放在视图标题、标记或提示中。 |

## 块

卡片、命名视图、分区和行均使用块数组。每个块必填 `kind`，可带可选 `when`。工具声明只支持下列块类型：

| `kind` | 字段 |
| --- | --- |
| `line`、`heading`、`field` | 分别用 `spans`、`text`、`label` 加 `value`，均为值表达式；标签求值后为纯文本。 |
| `text`、`markdown`、`code` | 用 `value`（仅 `text` 保留片段样式；`markdown` 仅支持行内斜体、粗体、删除线和代码，不支持 HTML 或可点击链接）。支持可选 `max_lines`（1–65,536）。 |
| `output` | 直接使用工具项的文本输出，无须路径或值。支持可选 `max_lines`（1–65,536）。 |
| `section` | `title`（求值后为纯文本标签）、`blocks`、可选布尔值 `collapsed`（摘要来源中禁用）。 |
| `button` | 仅用于卡片：`key`、`on.click` 和可选 `label`。 |
| `list` | `each`（数组路径）、`row` 表，可选 `max_rows` 或 `tail`（不能同时使用）。 |

列表先按 `row.when` 过滤。`max_rows` 取前几条匹配项（默认 64 条）；`tail = 5` 取最后五条匹配项，**保持源顺序**，不按时间排序。两种限制均为 1–64。列表最多两层；单行视图已占用一层。

- **行字段。** `spans` 提供行标题，`meta` 提供辅助文字，`marker` 是前置图标，`hint` 是简短预览，均使用值表达式。`markerLabel` 求值为纯文本，用作标记的悬停和读屏标签。只有 `marker` 的文本精确为 `[loading]` 时才请求加载指示，其他位置按字面显示。
- **只读清单。** 只有整个列表的每一行都仅含正文和标记、没有操作或其他内容，且每个标记文本精确为 `✓`、`☐` 或 `[loading]` 时，客户端才将列表显示为只读清单（`✓` 已勾选，`☐` 未勾选，`[loading]` 用加载指示替代复选框）。只有未截断且仅含一个只读清单的摘要卡片才显示完成进度。TUI 和 Web 都可折叠任意摘要卡片。
- **行交互。** `row.key` 标识行。用 `row.on.click` 打开命名视图，或用 `row.collapsed = true` 配合必填的 `spans` 折叠已有 `blocks`，两者不可并用。展开折叠行只展示已加载的数据，没有逐条读取活动的接口。

## 用量投影

`mogu.tools.usage` 映射**快照，不是增量**。统计用量请用 `driver = { "pi" }`。所有提取路径和条件都只能使用 `details` 或其行。即使无人打开卡片，`mogud` 也会统计 Pi 事件和历史。这既不订阅套餐额度，也不改变原生 Codex 统计。

- **任务标识。** 必填 `each`、`index`，并至少提供 `live` 或 `final` 之一。任务编号应为稳定、唯一的非负整数。标识由工具名、首个非空 `batch` 字符串（否则取工具调用 ID）和任务编号组成；两种 ID 都缺失时不统计。ID 必须安全且不超过 4,096 字节。只有实时统计在编号缺失时默认用 `0`；无效编号会被跳过。
- **`live`。** 必填 `input`、`output`、`turns` 三个路径。运行中的工作统计取最新 `input`（可减少）和最高累计 `output`，忽略轮数倒退的快照。计数器要求非负整数，缺失或无效按 `0` 处理。观察器在运行重置时选定声明。
- **`final`。** 必须提供行条件 `when` 和指向原生用量对象的 `usage` 路径，按实际数据提供非负整数 `turns`、`input`、`output`、`cacheRead`、`cacheWrite`。可选 `model` 会去掉提供方前缀。`at` 是正整数 Unix 毫秒时间戳（最大 `253402300799999`）：`batch` ID 非空时必填，否则缺失时用所在历史条目的时间。
- **回退与去重。** `batch`、`final.model`、`final.at` 和 `final.usage` 可用单一路径或有序路径数组。对于 `final.usage`，首个存在的用量对象必须有效；若后备对象轮数为零且没有正的 token 计数，则忽略它。首页历史按工具、任务标识和时间戳去重。声明变更后可重新扫描未修改的 Pi 历史；停用插件不会清除已经记入的活动。
- **上限。** 每个 token 计数上限为 1,000,000,000（10 亿），轮数上限为 1,000,000（100 万）。单次投影的实时和历史记录合计最多 256 条，模型名最多 256 字节，原始投影和 JSON 编码后的投影各限 64 KiB。超过投影预算时整批舍弃，不计入部分结果。

## 限制与排错

| 范围 | 上限 |
| --- | --- |
| 单个插件 | 16 份工具视图声明（`register` + `usage`）；8 项会话摘要（独立限额）。 |
| 单份声明 | 编码后 JSON 64 KiB、2,048 个 JSON 值、256 个声明节点（对象及非对象数组项，包括映射中的字面片段）。JSON 嵌套深度：Lua 表转 JSON 编码器上限 **32**，Go `toolview` JSON 解析器上限 **64**（内置模板）。 |
| 单份输入文档（`arguments`、`details`） | 2 MiB、65,536 个 JSON 值、嵌套深度 64。 |
| 求值工作预算 | 65,536 步和 4 MiB 处理量。 |
| 编码后展示输出 | 每张卡片 **8 KiB**（工具卡片或会话摘要来源）；每次 Inspector 命名视图结果 **64 KiB**。 |
| 摘要来源扫描窗口 | 最近 **8,192** 项中最新一次匹配调用。 |
| 用量投影 | 实时 + 最终共 256 条记录、原始和编码后 JSON 各 64 KiB、模型名 256 B、单 token 计数 10 亿、轮数 100 万。 |

- **注册失败。** 未知字段、不支持的类型、不安全的控制字符和无效分支都会导致注册失败，即使分支被 `when` 条件隐藏也一样。未捕获的注册错误显示为 `onLoad` 失败。请在 `/setting plugins`（或 Web **Settings → Plugins**）检查插件状态并[重载](plugins.zh-CN.md#重载)。重载失败保留原来可用的插件；首次加载失败则没有视图。
- **展示回退。** 尽早限制行数（`max_rows` / `tail`）和文本行（`max_lines`）。`mogud` 可合并重复样式、截短文字或省略行以满足 8 KiB 卡片或 64 KiB Inspector 上限。卡片仍超限、为空或不匹配时，客户端沿用原生渲染。视图读取失败不会改变原始工具结果。

设计说明：[声明式工具视图设计笔记](design/tool-views.zh-CN.md)。实现：[注册](../internal/daemon/plugin/tool_views.go)、[声明语法](../internal/daemon/toolview/compile.go)、[命名视图](../internal/daemon/toolview/named.go)、[用量](../internal/daemon/toolview/usage.go)、[协议类型](../internal/view/tool_display.go)。
