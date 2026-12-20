# 声明式工具视图：Lua 参考

[English](tool-views.md) · [安装并启用插件](guide.zh-CN.md#安装并启用插件) · [查看工具结果](guide.zh-CN.md#查看工具结果) · [客户端协议](protocol.zh-CN.md#声明式工具视图)

工具视图描述**已有的工具调用**，不安装工具、不执行命令、不改写对话。Lua 在 `onLoad` 中构造纯数据表。daemon 校验并固定声明，随后对实时更新和历史记录求值，**不再调用 Lua**，也不把工具数据传给插件。选择接收工具视图的客户端渲染求值结果，不接收模板；其他客户端沿用原生渲染。

| 每次调用只传一张表 | 用途 |
| --- | --- |
| `mogu.tools.register` | 为 Pi 或 Codex 提供摘要卡片和可选的[命名视图](#卡片与命名视图)。 |
| `mogu.tools.usage` | 从 Pi 快照提取[运行中和首页统计](#用量投影)，不依赖展示。 |
| `mogu.tools.transcript` | 声明[只读 Pi 记录](#只读子会话)读取器和可选的消息布局。 |

**迁移。** 将 `setup`、`mogu.tools.view` 改为 `onLoad`、`mogu.tools.register`。将原先预构建的 `detail` 内容移到命名 `views` 中，用 `row.on.click` 取代 `row.open`。删除 `genericDetail`：宿主始终保留原生工具详情。原来内嵌的 `usage` 和 `subsession` 分别改用 `mogu.tools.usage` 和 `mogu.tools.transcript` 独立注册。没有旧接口适配层。

## 试用 review.lua

按[安装步骤](guide.zh-CN.md#安装并启用插件)将 [review.lua](../examples/plugins/review.lua) 放到 `<state-dir>/plugins/review.lua`，在 daemon 上启用 `review`，再打开包含匹配工具的 Pi 或 Codex 对话。以下是工具项字段示例，**不是**要发送的命令：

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

卡片显示 **Review · src/parser.go**、警告色徽标、关注点和最多三条带位置的问题。缺少 `details.findings` 时改为预览两行输出。选择 **Open report**，才在 Inspector 中加载目标、关注点、更长的问题列表和输出。核对原文请用独立的原生工具详情入口。仅使用 devFlow 的 `/review` 提示词不会产生这个工具。

## 试用 worker.lua

按[安装步骤](guide.zh-CN.md#安装并启用插件)将 [worker.lua](../examples/plugins/worker.lua) 放到 `<state-dir>/plugins/worker.lua`，启用 `worker`（**Worker**）；参见[具体命令](guide.zh-CN.md#pi-worker-示例)。设置会列出 `pi:worker` 和 `worker.transcript`。各项声明都检查 `details.kind == "worker-ui"`。会话摘要中的 **WORKERS** 显示最新批次里正在运行的任务标题和预设，最多 12 项；没有运行中的任务时显示 **WORKERS 0** 和 `No running worker`。快照字段由 Pi 扩展定义，不由 Mogu 定义。

1. **批次卡片。** 按模式统计任务数，显示控制错误和最多 12 个任务。每行显示状态标记、标题、最后一条活动预览，以及预设、轮次、最新输入（`↑`，`.usage.lastInput`）、累计输出（`↓`）和耗时。预览可能是结果或其他活动，不一定是参数。计时优先使用保存的结束时间或快照时间。
2. **选择任务。** Inspector 按保存的 `.index` 定位，不用它在 `details.tasks` 中的位置。按快照已有内容显示目标、状态、模型、思考级别、用量、约束、活动统计、最近五条活动及选定的报告字段。活动用 `.id` 标识。即使没有记录，活动正文也可在本地展开。
3. **选择「完整记录」**（TUI 中为 **F8 · 完整记录**）。有入口且明确选择后才请求记录。请求和报告布局读取记录中的消息，不反向填充任务快照。

实时用量独立计入运行中统计；`completed`、`failed`、`blocked` 和 `cancelled` 任务可计入首页历史。Mogu 不自动安装或启用该示例。没有这些或等效声明时，Pi `worker` 使用通用卡片，没有记录入口，也不计任务用量。Codemode 嵌套调用仍按普通方式展示。Codex 协作使用独立的[内置模板](#内置模板与优先级)。

## 注册视图

将以下完整插件保存为 `plugins/audit.lua`。它面向已有的 Pi 工具 `audit`，要求 `details.kind` 为 `"audit"`，且有 `details.jobs` 数组。例如，任务 `{"index":7,"title":"Parser","summary":"Passed"}` 打开后标题为 **Parser**，正文为 **Passed**。工具不提供用量和记录桥时，省去最后两次调用即可。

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

- 插件返回表必填 `id`（文件名去掉扩展名）和 `description`。三个注册函数都只能在 `onLoad` 中调用，每次只接收一张数据表，无返回值。用字符串键表示对象，从 1 开始的连续下标表示数组。不要使用函数、循环引用、空表或混合键。可以复用局部表；注册后再修改不影响声明。
- 每份声明都有自己的 `driver`、`tool` 和可选的 `when` 条件。驱动是非空、不重复的数组（`"pi"`、`"codex"`），记录只允许 `{ "pi" }`。按工具项自身的驱动匹配，不看下一轮的模型选择。
- `tool` 匹配最后一个点之后的名称，区分大小写，例如 `acme.review` 匹配 `review`。标识符须匹配 `[A-Za-z0-9_-]{1,128}`。只有 Codex 支持精确的 MCP 地址 `server/tool`；两段都必须是标识符，均不可省略。

## 内置模板与优先级

每个插件三类声明**合计最多 16 份**。同一插件在**同一类**中重复注册 `driver:tool` 键会报错，即使条件不同也一样。跨插件时，每类、每个键独立按插件 ID 字典序取最小者，**再**判断 `when`。条件不满足不尝试下一名。卡片、用量、记录读取器可以分别来自三个插件。卡片不授予记录或会话历史读取权限。

唯一的内置模板是 [Codex 协作](../internal/daemon/toolview/defaults/collab.json)：`codex:worker` 且 `details.kind` 为 `worker-ui`。它提供卡片和命名任务视图，不提供用量或记录。其来源 `@host` 为保留值，不是可配置的插件。胜出的插件卡片整体替换内置模板，即使条件不满足也一样。其他工具（包括 `pi:worker`）均无内置模板。diff、图片和 `ask_question` 问答弹窗等仍由客户端原生渲染。

设置列出声明的键和 RPC 名称，包括被遮蔽的声明。若想保留插件的其他功能，可在 `plugins/config.json` 中配置对应分组，例如 `{"review":{"toolViews":false}}`，再执行 `/reload`。这与停用插件一样，会移除该插件的全部三类声明，其他插件或内置卡片可重新生效。

**会话摘要来源。** [updatePlan.lua](../examples/plugins/updatePlan.lua) 在 `mogu.summary.register` 中用 `source = {driver = {"pi"}, tool = "update_plan", card = {blocks = blocks}}` 替代 Lua 渲染函数。可加顶层 `when`。来源单独计入摘要限额，不参与上述键竞争；`toolViews:false` 禁用来源，不影响 Lua 摘要。

宿主仅在最近 8192 项中取该工具最新一项，原始数据不传给 Lua。数据缺失、条件不满足或块为空、超过 8 KiB 时不显示，不回退到更早调用。`card` 只含只读 `blocks`，不支持点击、折叠或行键；计时器仅用于行内。

## 卡片与命名视图

`mogu.tools.register` 必须提供 `card`，其中 `title`、`badge`、`blocks` 可任意组合。顶层 `expanded=true` 建议初始展开。初始只求值摘要。较长内容放入 `views`，用标识符命名，每个视图必填 `title` 和 `blocks`。

- **整次调用：** 用 `button` 打开不含 `each` 和 `key` 的视图。按钮须提供唯一、稳定的标识符 `key` 和 `on.click.view`。可见的 `label` 与 `on.click.label` 可互为默认值。
- **单行：** 卡片列表的 `each` 和相对路径 `row.key` 必须与视图的 `each`、`key` 分别完全一致。填写 `row.on.click.view` 和 `row.on.click.label`。标题和正文都能读取选中行。点击标签和按钮标签都须为非空白的字面字符串，最多 256 字节。
- **只有卡片能链接。** 按钮放在列表外，行点击仅用于第一层列表，两者都可放在分区中。不支持嵌套操作、命令、Lua 回调或视图间跳转。

用数据源中的稳定 ID，不用数组位置。行键可取非负整数或不含控制字符、最多 128 字节的非空白字符串。类型须稳定：`7` 和 `"7"` 算重复，但改变类型会使旧目标失效。查重覆盖**整个源数组**，包括被过滤和省略的行。缺失、无效或重复的键不影响阅读，但对应行无键，也没有点击目标。无键的活动行仍可在本地展开，但不应跨快照继承折叠状态。

点击时，daemon 重新检查订阅、当前绑定、历史读取权限和父项，再对卡片求值，确认目标仍可见。只读 Inspector 按最新数据**只求值所选视图**，不启动写者、不读取记录。重排不改变任务身份。更新或重连后，从同一会话、插件、父项和键对应的当前卡片重新取目标。目标隐藏、过期或无权访问时，不能按位置猜测。核对原文仍可使用独立的原生工具详情入口。

## 路径、条件与值

路径从 `arguments` 或 `details` 开始，逐层查找对象字段。行内的 `.` 指当前元素，`.name` 指它的字段。不支持数组下标、通配符、插值或回到上级。按点分隔最多八段，含根（相对路径的根为空段）；字段名与工具名的字符和长度限制相同。字段缺失和 JSON null 都视为不存在。

条件如 `{path=".status", eq="done"}`，只选一种比较：`eq`、`ne`、`["in"]`（标量数组）、`exists` 或 `nonBlank`（后两者为布尔值）。`nonBlank=true` 要求字段是含非空白字符的字符串。字符串、数字、布尔值比较时不转换类型。缺失值满足 `ne`，不满足 `eq` 或集合成员判断。用 `{all={...}}` 或 `{any={...}}` 组合条件。`in` 是 Lua 关键字，须按示例加引号和方括号。

**值**可以是字符串、按序拼接的值数组或下列表达式：

| 表达式 | 结果 |
| --- | --- |
| `{text="Failed", tone="danger", bold=true}` | 字面文本片段。生成片段的表达式支持布尔样式 `bold`、`italic`、`underline`、`strike`、`code`；`tone` 可取 `default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`。 |
| `{path=".size", format="tokens", default="—"}` | 默认格式 `text` 展示标量。`preview` 取字符串或数组首项中的字符串，去除首尾空白后展示首行，最多 96 个 Unicode 码点，截断时加 `…`。`tokens` 缩写非负数；`tokens_k`（仅 DSL）按千四舍五入为整数并加大写 `K`（`0` → `0K`，大于零且小于 500 → `<1K`，`650` → `1K`，`2400` → `2K`，百万以上仍用 `K`）；`duration` 接收非负整数毫秒，`time` 将 Unix 毫秒转为 UTC RFC 3339 时间，`json` 压缩 JSON 空白，保留原有的 Unicode 转义。要直接显示可读文字，请对字符串字段或列表元素使用 `text`。结果为空时使用可选默认值。 |
| `{path=".checks", format="lines"}` | 字符串显示为文本，数组逐项以 `•` 开头分行显示。跳过空白字符串、null 和空数组；其它值（含非空嵌套数组）保留 JSON 表示。 |
| `{path=".status", map={done={text="Done",tone="success"}}, default="Other"}` | 用 `map` 代替 `format`，将文本映射到字面字符串或字面片段。未匹配时用 `default`，未设默认值则保留原文。 |
| `{first={{path=".title"}, "Untitled"}}` | 取首个产生片段或计时器的候选。 |
| `{count="details.jobs", where={path=".done",eq=true}}` | 统计满足可选条件的数组元素数。 |
| `{last=".activities", where={path=".type",eq="tool"}, select=".label", format="preview", tone="accent"}` | 在必填的 `last` 路径所指数组中从后往前查找最后一个满足可选 `where`（相对数组元素）的元素，只显示其必填的 `select` 字段（相对路径或 `.`）。无值或无匹配时不输出。支持与 `path` 相同的 `format` 和样式，不支持 `map` 或 `default`。选中项缺少该字段时，不再向前查找。 |
| `{countBy="details.tasks", key=".mode", missing="task"}` | 可选 `when` 控制整个计数表达式，不逐项筛选。将数组中非 null 元素按相对字段 `key` 分组，按首次出现顺序显示为 `<数量> <key>`，例如 `3 executor 1 review`。key 须为非空短标识符；缺失或无效时使用可选字面值 `missing`，未设置则跳过该元素。超过 64 组时整个表达式回退。结果为空时不输出。支持片段样式。 |
| `{elapsed={from=".started",to=".ended"}}` | 每张卡片或每行只取首个有效计时器，不生成行内文本。使用正整数 Unix 毫秒；结束时间缺失或非正表示仍在运行。放在卡片或行内，不要放在视图标题、标记或提示中。 |

## 块

卡片、命名视图、分区、行、记录页首、介绍和消息布局均使用块数组。每个块必填 `kind`，可带 `when`。工具声明只支持下列块：

| `kind` | 字段 |
| --- | --- |
| `line`、`heading`、`field` | 分别用 `spans`、`text`、`label` 加 `value`，均为值表达式。标签最终为纯文本。 |
| `text`、`markdown`、`code` | 用 `value`，仅 `text` 保留片段样式。Markdown 仅支持行内斜体、粗体、删除线和代码，不支持 HTML 或可点击链接。 |
| `output` | 直接使用工具项的文本输出，无须路径或值。与上面三种一样，可用 `max_lines`（1–65,536）。 |
| `section` | `title`（求值后为纯文本标签）、`blocks`、可选布尔值 `collapsed`。 |
| `button` | 仅用于卡片：`key`、`on.click` 和可选的 `label`。 |
| `list` | `each`（数组路径）、`row` 表，可选 `max_rows` 或 `tail`，不能同时使用。 |

列表先按 `row.when` 过滤。`max_rows` 取前几条匹配项（默认 64 条）；`tail=5` 取最后五条匹配项，**保持源顺序**，不按时间排序。两种限制均为 1–64。列表最多两层。单行视图、记录页首和介绍已占用一层。

- `spans` 提供行标题，`meta` 提供辅助文字，`marker` 是前置图标，`hint` 是简短预览，均使用值表达式。`markerLabel` 求值为纯文本，用作标记的悬停和读屏标签。只有 `marker` 的文本精确为 `[loading]` 时才请求加载指示，其他位置按字面显示。
- 只有整个列表的每一行都仅含正文和标记、没有操作或其他内容，且标记文本精确为 `✓`、`☐` 或 `[loading]` 时，客户端才将列表显示为只读清单。`✓` 显示为已勾选，`☐` 显示为未勾选，`[loading]` 用加载指示替代复选框。只有未截断且仅含一个只读清单的摘要卡片才显示完成进度。两端都可折叠任意摘要卡片。
- `row.key` 标识行。用 `row.on.click` 打开命名视图，或用 `row.collapsed=true` 配合必填的 `spans` 折叠已有 `blocks`，两者不可并用。展开活动只展示已加载的数据，没有逐条读取活动的接口。

## 只读子会话

`mogu.tools.transcript` 独立于卡片，仅适用于扩展已实现 [v1 记录桥](protocol.zh-CN.md#子会话桥-v1)的 Pi 工具。读取器本身不创建按钮。

- **查找任务。** 提供 `each`、相对路径 `index` 和 `ref`，以及固定的 `rpc`，匹配 `^[a-z][a-z0-9_]*\.transcript$`（最多 128 字节）。提取规则（含顶层 `when`、可选条件 `active` 和路径 `model`）只能依赖 `details` 及其行。仍可能产生消息的任务应标为活跃，默认不活跃。
- **提供记录入口。** 所选视图的 `each`、`key` 必须与读取器的 `each`、`index` 分别匹配。任务须位于源数组前 64 项，且有整个数组中唯一的显式非负整数编号，不按位置回退。`ref` 必须指向原生 v1 记录描述符，不能是文件名。daemon 对展示路径隐藏该引用。符合条件的 Pi 任务可提供独立的完整记录入口；引用缺失或格式错误不妨碍查看任务。
- **明确选择后才读取。** Inspector 不包含记录消息。[原生读取器](protocol.zh-CN.md#7-子会话记录)会再次校验权限、会话绑定和描述符。读取需要当前运行的 Pi 会话提供匹配的授权。仅有历史记录不能获得授权，打开卡片或视图也不会启动 Pi。记录不可用或不完整时，仍可独立查看快照和原生工具详情。
- **页面布局。** 可选的 `header` 和 `intro` 是在所选任务作用域内求值的展示块，也可使用 `arguments`。页首先于介绍显示；即使已有用户消息而省略介绍，页面也保留页首。设 `collapseTools=true` 可初始折叠记录中的工具调用和结果。

`messages` 可定义 `user`、`assistant` 或两者，每项必填 `source`、`when` 和 `blocks`。`json` 要求整条消息是一个满足条件的 JSON 对象；`json_line` 取首个内容为匹配对象的行。路径只能相对该对象或嵌套行，`output` 指匹配到的 JSON。不允许读取父工具参数、快照或设置点击操作。原文始终保留，未匹配、布局为空或超限时回退到原文。

## 用量投影

`mogu.tools.usage` 映射快照，不是增量。统计用量请用 `driver = { "pi" }`。所有提取路径和条件都只能使用 `details` 或其行。即使无人打开卡片，daemon 也会统计 Pi 事件和历史。不读取记录、不订阅套餐额度，也不改变原生 Codex 统计。

- 必填 `each`、`index`，并至少提供 `live` 或 `final` 之一。任务编号应为稳定、唯一的非负整数。标识由工具名、首个非空 `batch` 字符串（否则取工具调用 ID）和任务编号组成。两种 ID 都缺失时不统计。ID 必须安全且不超过 4,096 字节。只有实时统计在编号缺失时默认用零；无效编号会被跳过。
- `live` 必填 `input`、`output`、`turns` 三个路径。一次运行中的工作统计取最新输入（可减少）和最高累计输出，忽略轮数倒退的快照。计数器要求非负整数，缺失或无效按零处理。观察器在运行重置时选定声明。
- `final` 必须提供行条件 `when` 和指向原生用量对象的 `usage` 路径。按实际数据提供非负整数 `turns`、`input`、`output`、`cacheRead`、`cacheWrite`。可选的 `model` 会去掉提供方前缀。`at` 是正整数 Unix 毫秒时间戳（最大 253402300799999）：批次 ID 非空时必填，否则缺失时用所在历史条目的时间。
- `batch`、`final.model`、`final.at` 和 `final.usage` 可用单一路径或有序路径数组。首个存在的用量对象必须有效；若后备对象轮数为零且没有正的 token 计数，则忽略它。首页历史按工具、任务标识和时间戳去重。声明变更后可重新扫描未修改的 Pi 历史；停用插件不会清除已经记入的活动。
- 每个 token 计数上限为 10 亿，轮数上限为 100 万。单次投影的实时和历史记录合计最多 256 条，模型名最多 256 字节，原始投影和 JSON 编码后的投影各限 64 KiB。超过投影预算时整批舍弃，不计入部分结果。

## 限制与排错

- 每份声明编码后最多 64 KiB、2,048 个 JSON 值、256 个声明节点（包括数组项和映射中的字面片段），JSON 编码深度上限 32。仅 256 节点上限对 `messages` 单独计数（两个角色合计）。未知字段、不支持的类型、不安全的控制字符和无效分支都会导致注册失败，即使分支被条件隐藏也一样。未捕获的注册错误显示为 `onLoad` 失败。检查[插件状态并重载](guide.zh-CN.md#重载插件与设置)。重载失败保留原来可用的插件；首次加载失败则没有视图。
- 每份输入 JSON（`arguments`、`details`）最多 2 MiB、65,536 个值、深度 64。求值预算为 65,536 步和 4 MiB 处理量。编码后**每张卡片限 8 KiB**，**每次 Inspector 结果限 64 KiB**（含记录元数据）。尽早限制行数。daemon 可合并重复样式、截短文字或省略行。卡片仍超限、为空或不匹配时，客户端沿用原生渲染。视图读取失败不改变原始结果。
- 记录布局：daemon 从新到旧处理已保留的消息（单条文本最多 2 MiB），整批共享 65,536 步和 4 MiB 处理量。每条 `display` 编码后不得超过 64 KiB，且不能超出记录回复的剩余预算。不会为了布局挤掉原文。

实现：[注册](../internal/daemon/plugin/tool_views.go)、[声明语法](../internal/daemon/toolview/compile.go)、[命名视图](../internal/daemon/toolview/named.go)、[记录](../internal/daemon/toolview/transcript.go)、[用量](../internal/daemon/toolview/usage.go)、[协议类型](../internal/view/tool_display.go)。
