# 声明式工具视图：Lua 参考

[English](tool-views.md) · [安装并启用插件](guide.zh-CN.md#安装并启用插件) · [查看工具结果](guide.zh-CN.md#查看工具结果) · [客户端协议](protocol.zh-CN.md#声明式工具视图)

工具视图描述**已有的工具调用**，不注册后端工具、不执行命令、不改写对话。Lua 只在 `setup` 中提供声明表。daemon 校验并固定声明，随后对实时和历史工具项求值，不调用 Lua，也不把工具数据传给插件。客户端按订阅请求求值后的展示数据，不接收模板。

## 试用 review.lua

按[安装步骤](guide.zh-CN.md#安装并启用插件)将 [review.lua](../examples/plugins/review.lua) 放到 `<state-dir>/plugins/review.lua`，在 daemon 上启用 `review`，再打开包含匹配工具的 Pi 或 Codex 对话。以下是工具项字段示例，**不是**要发送的命令：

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

卡片应显示 **Review · src/parser.go**、警告色徽标、关注点和带位置的问题。卡片最多列出三条问题。缺少 `details.findings` 时改为预览两行输出。详情包含目标、关注点、更长的问题列表和输出，可切换到原始内容核对。仅使用 devFlow 的 `/review` 提示词不会产生这个工具。

## 试用 worker.lua

[worker.lua](../examples/plugins/worker.lua) 是唯一的 Pi Worker 视图。Mogu 没有内置的 Worker 视图，也不会自动安装或启用该示例。按[安装步骤](guide.zh-CN.md#安装并启用插件)放到 `<state-dir>/plugins/worker.lua`，启用 ID `worker`（显示为 **Worker**）；指南中给出了[具体命令](guide.zh-CN.md#pi-worker-示例)。之后插件设置会列出 `pi:worker` 和子会话方法 `worker.transcript`。

它只注册一份声明：驱动 `pi`、工具 `worker`，条件为 `details.kind == "worker-ui"`。卡片、任务索引和用量只读取 Pi Worker 扩展保存在 `details` 中的快照，不读参数、输出文本或对话。`details.tasks`、`transcript`、`usage` 等字段由该扩展定义，而非 Mogu；具体路径以示例源码为准。

- **卡片和详情。** 卡片头部按模式统计任务数，例如 `worker 3 executor 1 review · 41s`，卡片还显示控制错误和最多 12 个任务。每个任务只占一行，例如 `✓ 任务标题 bash command=ls…      normal · 14 turns · ↑420K ↓68K · 12m55s`。Worker 1.0.3 用 `marker` 图标取代可见的状态文字（`markerLabel` 供读屏和悬停）：完成为绿色 `✓`，运行中为主题色加载指示，失败或 blocked 为红色 `!`。标题后不加分隔点，`hint` 是最后一条活动的 label 与 detail 首行摘要，不区分类型，因此不一定是参数，也可能是工具返回摘要或非工具活动，没有则省略。右侧依次为预设 · 轮次 · `↑` 最新已完成模型调用的输入（`.usage.lastInput`，不是累计）和 `↓` 累计输出（缺失为 `—`）· 耗时。有结束时间或快照时间时按记录计时；无采样的运行中任务才使用实时计时。Worker 1.0.4 设置 `genericDetail = true`：批次打开宿主的通用工具详情。其 `detail` 仍作为任务索引，供记录、`header`、`intro` 和降级使用，包含各任务的活动和选定的报告字段。
- **记录。** `subsession.rpc = "worker.transcript"`。任务行用 `open.subsession` 打开（`ref = ".transcript"`、`index = ".index"`、`model = ".modelId"`，排队、运行、取消中或重试中视为活跃）。任务详情开头的 `subsession.header` 用两个 `field` 块显示 **Model**（`.modelId`）和 **Thinking**（`.thinking`）。两者均读取快照中任务的顶层字段，缺项省略，不从预设推断。运行中显示分配的模型，结束后优先显示子进程返回的模型。思考级别为 Worker 设置值。卡片和单条请求、报告消息均不添加这两个字段。记录缺少任务正文时，用 `intro` 补充目标、路径、验收条件等。记录不可用或不完整时，还会显示详情行中已有的活动和报告。
- **用量。** `usage.live` 在运行中计入工作统计；`usage.final` 把已结束（`completed`、`failed`、`blocked`、`cancelled`）的任务计入首页统计。

未启用该插件或关闭其工具视图时，Pi 的 `worker` 调用使用通用卡片，没有记录入口，也不计任务用量。codemode 中的 `tools.worker(...)` 等调用像其他嵌套调用一样列出原始参数，没有 Worker 专用格式。Codex 协作调用使用独立的[内置模板](#内置模板与优先级)。

## 注册视图

为另一个工具编写插件时，完整的 `plugins/tiny.lua` 可以这样写：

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

- `mogu.tools.view(table)` 仅在 `setup` 期间接收一个数据表，无返回值。用字符串键表示对象，从 1 开始的连续下标表示数组。不要使用函数、循环引用、空表或混合键。可以复用局部表；注册后再修改表不影响声明。
- `driver` 是非空数组，可含 `"pi"`、`"codex"`，不可重复。`tool` 是最后一个点之后的名称，区分大小写，须匹配 `[A-Za-z0-9_-]{1,128}`。例如 `acme.review` 匹配 `review`。Codex MCP 使用完整的 `server/tool` 精确匹配，两段分别遵守上述标识符规则，不按后缀匹配。按工具项自身的驱动选择，不看下一轮的模型选择。
- 至少提供 `card`（可含 `title`、`badge`、`blocks`）或 `detail`（块数组）之一。`expanded=true` 建议初始展开卡片。可选的顶层布尔值 `genericDetail=true` 表示详情改用宿主的通用工具详情而非 `detail`；`detail` 仍会投影，供子会话行、页首、介绍和降级使用。可选的 `when` 控制整份声明是否适用。可选的 `subsession` 和 `usage` 见下文。
- 每个插件最多 16 份声明。同一插件重复声明 `driver:tool` 键会报错。跨插件冲突时，每个键**先**按插件 ID 字典序取最小者，**再**判断 `when`，条件不满足也不尝试下一个插件或内置模板。设置中列出运行中插件的声明和子会话方法名，包括被其他插件遮蔽的键。
- 如只想关闭某插件的工具视图，在 `plugins/config.json` 中设置该插件的分组，例如 `{"review":{"toolViews":false}}`，再执行 `/reload`。该插件的视图、子会话和用量声明一并移除，其他功能不受影响。它不再声明的键回退到其他插件或内置模板（如有）。

## 内置模板与优先级

mogud 内嵌了用相同语法编写的模板。即使没有启用任何插件，这些模板也会生效，来源显示为 `@host`。目前只有一份。插件 ID 必须以小写字母开头，因此 `@host` 是保留值，不能配置。

| 键 | 提供内容 |
| --- | --- |
| `codex:worker`，且 `details.kind` 为 `worker-ui` | 原生 Codex 协作的卡片和详情，与 `worker.lua` 无关。 |

- 内置模板只负责展示，不声明子会话或用量，因此从不读取记录或计算 token。没有 `pi:worker` 内置模板，其他工具如 `ask_question`、`web_search`、`fetch_content`、`get_search_content`、`source_check`、`web_enable`、`obs_recall` 和 `update_plan` 也没有：未由插件声明时使用通用详情。`ask_question` 没有专用卡片或详情，只保留弹窗问答。codemode 和原生操作沿用各自视图。
- 对每个 `driver:tool` 键，胜出的已启用插件整体替换内置模板，即使其条件不满足或省略卡片、详情也一样，不做合并。若该键有内置模板，停用该插件或其工具视图即可恢复。
- 没有任何视图的工具（如编辑、diff、图片和终端输出）沿用客户端自身的渲染。不请求 `toolDisplay` 的客户端收不到任何 `display`（包括内置模板），只显示通用详情。

## 路径、条件与值

路径从 `arguments` 或 `details` 开始，逐层查找对象字段。行内的 `.` 指当前元素，`.name` 指它的字段。不支持数组下标、通配符、插值或回到上级。按点分隔最多八段，含根（相对路径的根为空段）；字段名与工具名的字符和长度限制相同。字段缺失和 JSON null 都视为不存在。

条件如 `{path=".status", eq="done"}`，只选一种比较：`eq`、`ne`、`["in"]`（标量数组）或 `exists`（布尔值）。字符串、数字、布尔值比较时不转换类型。缺失值满足 `ne`，不满足 `eq` 或集合成员判断。用 `{all={...}}` 或 `{any={...}}` 组合条件。`in` 是 Lua 关键字，须按示例加引号和方括号。

**值**可以是字符串、按序拼接的值数组或下列表达式：

| 表达式 | 结果 |
| --- | --- |
| `{text="Failed", tone="danger", bold=true}` | 字面文本片段。生成片段的表达式支持布尔样式 `bold`、`italic`、`underline`、`strike`、`code`；`tone` 可取 `default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`。 |
| `{path=".size", format="tokens", default="—"}` | 默认格式 `text` 展示标量。`preview` 取字符串或数组首项中的字符串，去除首尾空白后展示首行，最多 96 个 Unicode 码点，截断时加 `…`。`tokens` 缩写非负数；`tokens_k`（仅 DSL）按千四舍五入为整数并加大写 `K`（`0` → `0K`，小于 500 → `<1K`，`650` → `1K`，`2400` → `2K`，百万以上仍用 `K`）；`duration` 接收非负整数毫秒，`time` 将 Unix 毫秒转为 UTC RFC 3339 时间，`json` 压缩 JSON 空白，保留原有的 Unicode 转义。要直接显示可读文字，请对字符串字段或列表元素使用 `text`。结果为空时使用可选默认值。 |
| `{path=".checks", format="lines"}` | 字符串显示为文本，数组逐项以 `•` 开头分行显示。跳过空白字符串、null 和空数组；其它值（含非空嵌套数组）保留 JSON 表示。 |
| `{path=".status", map={done={text="Done",tone="success"}}, default="Other"}` | 用 `map` 代替 `format`，将文本映射到字面字符串或字面片段。未匹配时用 `default`，未设默认值则保留原文。 |
| `{first={{path=".title"}, "Untitled"}}` | 取首个产生片段或计时器的候选。 |
| `{count="details.jobs", where={path=".done",eq=true}}` | 统计满足可选条件的数组元素数。 |
| `{last=".activities", where={path=".type",eq="tool"}, select=".label", format="preview", tone="accent"}` | 在必填的 `last` 路径所指数组中从后往前查找最后一个满足可选 `where`（相对数组元素）的元素，只显示其必填的 `select` 字段（相对路径或 `.`）。无值或无匹配时不输出。支持与 `path` 相同的 `format` 和样式，不支持 `map` 或 `default`。不支持 `last` 的旧 daemon 会拒绝该声明：先升级并重启 mogud，再更新插件。 |
| `{countBy="details.tasks", key=".mode", missing="task"}` | 将数组中非 null 元素按相对字段 `key` 分组，按首次出现顺序显示为 `<数量> <key>`，例如 `3 executor 1 review`。key 须为非空短标识符；缺失或无效时使用可选字面值 `missing`，未设置则跳过该元素。超过 64 组时整个表达式回退。结果为空时不输出。支持片段样式。 |
| `{elapsed={from=".started",to=".ended"}}` | 每张卡片或每行只取首个有效计时器，不生成行内文本。使用正整数 Unix 毫秒；结束时间缺失或非正表示仍在运行。放在卡片或行内，不要放在独立详情字段中。 |

## 块

`card.blocks`、`detail`、分区和行的正文、子会话页首和介绍都使用块数组。每个块必须有 `kind`，可带 `when`。

| `kind` | 字段 |
| --- | --- |
| `line`、`heading`、`field` | 分别用 `spans`、`text`、`label` 加 `value`，均为值表达式。标签最终为纯文本。 |
| `text`、`markdown`、`code` | 用 `value`，仅 `text` 保留片段样式。Markdown 仅支持行内斜体、粗体、删除线和代码，不支持 HTML 或可点击链接。 |
| `output` | 直接使用工具项的文本输出，无须路径或值。与上面三种一样，可用 `max_lines`（1–65,536）。 |
| `section` | `title`（求值后为纯文本标签）、`blocks`、可选布尔值 `collapsed`。 |
| `list` | `each`（数组路径）、`row` 表、可选的 `max_rows`（1–64，默认 64）。列表最多两层。行可含 `when`、`spans`、`meta`、`marker`、`markerLabel`、`hint`、`blocks`、`collapsed`、`open`。`marker`（前置标记或图标）和 `hint`（标题后可截短的附加信息，不影响子会话标题）是值表达式；`markerLabel` 也是值表达式，求值后取纯文本，仅作标记的读屏和悬停标签。`marker` 片段拼接后的文本精确为 `[loading]`（不含多余空白）时，客户端改画主题色的加载动效（Web 旋转，TUI 盲文动效；不能动画的客户端可静态回退），与工具名或 `markerLabel` 无关；标题、正文等其它位置的同样文本按原样显示。先过滤，再限制行数。 |

任意插件都可设置 `list.row.collapsed = true`，初始显示标题（必填 `spans`）和可选摘要（`hint`），展开后查看 `blocks`（可用任意支持的块类型）。折叠行不能同时声明 `open`。

## 只读子会话

以下示例放在 `setup` 中，假设 Pi 工具的扩展已实现 [v1 记录桥](protocol.zh-CN.md#子会话桥-v1)。这不是内置工具。声明的驱动必须包含 `pi`；Codex 行不会获得记录入口。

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

- `subsession.rpc` 由插件固定声明，不来自工具参数或客户端输入。daemon 在详细模式下以所选任务行为作用域，一起投影可选的 `subsession.header` 和 `intro`。两者都可含列表，不能再带 `open`。两端在子会话页顶部、`intro` 之前只显示一次 `DisplayOpen.header`（`[]DisplayBlock`），随正文滚动。即使记录中已有用户消息而省略 `intro`，仍显示 `header`。没有记录时，`intro` 也可说明任务。
- 任意 Pi 子会话均可独立启用以下两项展示设置。不声明则保持原有显示。设 `collapseTools = true` 可默认折叠记录中的工具调用及结果。
- `subsession.messages` 可配置 `user`、`assistant` 或两者，每项必填 `source`、`when` 和 `blocks`。`json` 要求整条消息是一个满足条件的 JSON 对象；`json_line` 取首个内容为 JSON 对象且满足 `when` 的行。路径只能相对该对象或嵌套行，不能读取父工具参数或快照详情。`output` 指匹配到的 JSON，禁止 `open`。原文仍可展开；未匹配或布局为空时照常显示原文。
- `row.open.subsession.ref` 必填，指向形如 `{"version":1,"id":"457fa3eb-c96e-4a15-897b-23f68c0951cc"}` 的描述符。按任务请求时，未保存记录返回 `not_recorded`，描述符格式错误返回 `invalid`。不接受路径或任意 RPC。
- 可选的 `index` 指向唯一的非负整数，缺失时用原数组中从零开始的位置。无效下标不生成入口。同一下标以首次匹配为准（先卡片后详情）。可选的 `model` 指向字符串。仍可能产生记录的任务应提供 `active` 条件，省略代表不活跃。
- daemon **只用 details** 重新查找可读取的行，遵守条件和行数限制。查找所需路径和条件（包括顶层条件）都必须基于详情而非参数，否则注册失败。用量投影也有同样的限制。打开和轮询复用[已有的只读方法](protocol.zh-CN.md#7-子会话记录)；展示卡片不会启动 Pi 或读取记录。

## 用量投影

在上面的 `audit` 注册前定义此表，再给声明加上 `usage = usage` 字段。映射的是 Pi 工具用量快照，不是增量。它独立于客户端是否请求视图，不订阅套餐额度、不读取任务记录，也不改变原生 Codex 统计。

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

- 必填 `each`、`index`，并至少提供 `live` 或 `final` 之一。下标应为稳定、唯一的非负整数。标识由工具名、首个非空 `batch` 字符串（否则取工具调用 ID）和下标组成。两种 ID 都缺失时不统计。ID 必须安全且不超过 4,096 字节。只有实时统计在下标缺失时默认用零；无效下标会被跳过。
- `live` 的三个路径都必填。一次运行中的工作统计取最新输入（可减少）和最高累计输出，忽略轮数倒退的快照。计数器要求非负整数，缺失或无效按零处理。观察器在运行重置时选定声明。
- `final` 必须提供行条件 `when` 和指向原生用量对象的 `usage` 路径。按实际数据提供非负整数 `turns`、`input`、`output`、`cacheRead`、`cacheWrite`。可选的 `model` 会去掉提供方前缀。`at` 是正整数 Unix 毫秒时间戳：批次 ID 非空时必填，否则缺失时用所在历史条目的时间。
- `batch`、`final.model`、`final.at` 和 `final.usage` 可用单一路径或有序路径数组。首个存在的用量对象必须有效；若后备对象轮数为零且没有正的 token 计数，则忽略它。首页历史按工具、任务标识和时间戳去重。声明变更后可重新扫描未修改的 Pi 历史；停用插件不会清除已经记入的活动。
- 每个 token 计数上限为 10 亿，轮数上限为 100 万。单次投影的实时和历史记录合计最多 256 条，模型名最多 256 字节，原始投影和 JSON 编码后的投影各限 64 KiB。超过投影预算时整批舍弃，不计入部分结果。

## 限制与排错

- 每份声明编码后最多 64 KiB、2,048 个 JSON 值、256 个声明节点（包括数组项和映射中的字面片段），JSON 编码深度上限 32。仅 256 节点上限对 `subsession.messages` 单独计数（两个角色合计）。未知字段、不支持的类型、不安全的控制字符和无效分支都会导致注册失败，即使分支被条件隐藏也一样。未捕获的注册错误显示为 `setup` 失败。检查[插件状态并重载](guide.zh-CN.md#重载插件与设置)。重载失败保留原来可用的插件；首次加载失败则没有视图。
- 每份输入 JSON（`arguments`、`details`）最多 2 MiB、65,536 个值、深度 64。求值预算为 65,536 步和 4 MiB 处理量。卡片与详情编码后分别限 8 KiB、64 KiB；设置 `genericDetail` 时，超限卡片会先合并重复的行样式，不丢弃文字或行。用行数限制控制输出。详情超限时用省略号替换过大的内容，优先保留任务入口；即使索引本身超限也会保留卡片。原始工具结果不变。无匹配、条件不满足或展示内容为空时也沿用原有显示方式。
- 记录布局：daemon 从新到旧处理已保留的消息（单条文本最多 2 MiB），整批共享 65,536 步和 4 MiB 处理量。每条 `display` 编码后不得超过 64 KiB，且不能超出记录回复的剩余预算。不会为了布局挤掉原文。
- 停用插件会移除其声明。子会话读取器和用量只存在于已启用插件的声明中；Mogu 没有为任何工具（包括 Pi `worker`）内置读取器或用量规则。没有声明时，任务行不提供记录入口，也不计用量。

实现：[注册](../internal/daemon/plugin/tool_views.go)、[声明语法](../internal/daemon/toolview/compile.go)、[用量](../internal/daemon/toolview/usage.go)、[协议类型](../internal/view/tool_display.go)。
