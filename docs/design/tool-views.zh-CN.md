# 设计草案：声明式工具视图（Tool View）

状态：**第一、第二部分均已实现。** 第 1–10 节保留设计时的背景、示意语法和迁移清单，其中“现状”“现有”等描述指设计时的代码，不再代表当前行为。编写插件以 [Lua 参考](../tool-views.zh-CN.md)为准；客户端以[公开协议](../protocol.zh-CN.md#声明式工具视图)为准。

第二部分的实际边界：

- Pi Worker 视图只由 [worker.lua](../../examples/plugins/worker.lua) 声明（`pi:worker`，条件 `details.kind == "worker-ui"`，`subsession.rpc = "worker.transcript"`、子会话入口、`intro`、`usage.live` / `usage.final`）。Mogu 不自动安装或启用它，运行时也不依赖该文件存在。未启用时 Pi `worker` 显示为通用卡片，没有记录入口，也不计任务用量。
- daemon、TUI、Web 中的 Worker 专用视图、读取器和用量回退已删除；只读子会话保留为通用能力（`internal/daemon/extensions/subsession`、TUI `child_page.go`、Web `features/subsession`）。旧格式（从输出文本解析 JSON）不再支持。
- 其余手写详情曾迁为内置默认模板：`internal/daemon/toolview/defaults/<tool>.json`，每个文件一份，用插件语法编译，仅做展示（不得声明 `subsession` / `usage`）。来源在协议上为保留值 `@host`，不匹配插件 ID 语法。
- 之后 Pi 与 Codex 共用的 `ask_question`、`web_search`、`fetch_content`、`get_search_content`、`source_check`、`web_enable`、`obs_recall` 七份仅详情模板也已移除，不再特殊处理，默认走通用详情；`ask_question` 的专用历史卡片和详情也已移除，只保留弹窗问答，codemode 和原生操作视图不变。现仅剩 `collab.json`（`codex:worker`，含卡片和详情）。
- 之后 `update_plan` 的内置模板也已移除：未由插件声明时整项走通用卡片和详情。官方 TUI 和 Web 也不再显示输入框上方的计划面板，不再解释 `todos` 渲染器、旧 `SessionMeta.plan` 和 `planPlacement`；这些协议字段、事件和 `mogu.backend.subscribe` 仍保留兼容。下文关于 `update_plan` 和 `todos` 的描述是设计时背景。
- 优先级：启用插件的声明先按插件 ID 字典序解决冲突，再由内置模板填补没人声明的键（`toolview.WithDefaults`）；胜出的插件整体替换该键，条件不满足也不回退。停用所有插件时仍使用内置模板（`toolview.Defaults`，目前仅 `codex:worker`）。
- 与第 8 节的差异：Codex 适配器仍把协作项输出为工具 `worker`（`details.kind = "worker-ui"`），由独立的 `codex:worker` 内置模板显示；这是适配器命名，不是按工具名分支的显示逻辑。协议名 `session.workerTranscript`、转录记录类型名和 `proto.WorkerTranscript*` 原因常量按第 9 节保留。codemode 详情对 `worker()` 调用不再专门格式化，只显示原始参数。
- 声明顶层可选布尔 `genericDetail`，投影为 `ToolDisplay.genericDetail`，默认行为不变；为 true 时详情走宿主通用工具详情，完整投影仍含 `detail`，供子会话任务索引、`subsession.intro` 及缺记录或记录不完整时的降级。worker.lua 1.0.4 启用它，卡片最多 12 个任务；TUI 和 Web 的单任务只读记录按顺序连续展示已有思考和执行，JSON 格式化，不含常规状态栏或模型栏。
- 编辑、diff、图片、终端输出等专用视图不属于模板迁移范围，保持不变。

第一部分落地时的边界（历史记录，其中“保留旧视图”“不默认启用”“原生 Worker 兼容逻辑仍在”已被第二部分取代）：

- 客户端在每次订阅时选择 `toolDisplay:true`，未请求的客户端不接收 `display`。卡片、详情编码后分别限 8 KiB、64 KiB；摘要不含详情和子会话介绍。超预算不更改原始条目。
- [验证模板](../../internal/daemon/toolview/templates_test.go)覆盖 Worker、`update_plan`、`web_search`，不默认启用。现有消费者使用列表和分区，暂不引入表格。独立的 [review.lua](../../examples/plugins/review.lua) 演示同时匹配 Pi 和 Codex。
- 只读子会话与用量投影只从 `details` 提取。原生 Worker 兼容逻辑仍在；当前先验证通用能力，完整信息与交互等价留到第二部分逐项核对。

## 1. 背景与目标

现在“Worker 任务视图”是写死在三层里的专用代码：daemon 约 1,100 行、TUI 约 1,800 行、Web 约 1,900 行（均为生产代码实测）。它本质上是“给某个 backend 的某个工具做定制显示”，但这个能力没有通用入口：

- TUI 用硬编码 `switch` 分发工具卡片（`internal/tui/toolviews/cards/dispatch.go`），Web 用编译期注册表（`registerToolCard`）。
- `ask_question`、`update_plan`、`web_search` 等约 8 个详情页在 TUI 和 Web 各手写一份，已出现不一致（`web_enable` 只有 TUI 有）。
- Lua 插件唯一能碰到工具数据的入口是 `mogu.backend.subscribe{source="tool_result"}`：只声明字段路径，Lua 读不到数据，客户端只有一个固定渲染器 `todos`。

这项工作分两部分，主次分明：

- **第一部分（核心）：实现通用能力。** 按 backend + 工具名匹配，把工具条目渲染成自定义卡片和详情；附带通用的“只读子会话”能力。分工是 **Mogu 提供底层能力（取数、求值、渲染、子会话、计时、懒加载），Lua 只声明数据来源和展示格式**。这部分独立成立，不依赖 Worker。
- **第二部分（其次）：删除现有的硬编码。** 用第一部分的能力重新表达 Worker 视图（`examples/plugins/worker.lua`，由用户自行安装启用），然后删掉 daemon、TUI、Web 里针对 `worker` 这个工具名写死的代码。

减少代码行数不是目标，也不作为验收依据。

非目标：让 Lua 在渲染时执行代码；让插件读取工具参数、结果或转录正文；替换 diff、终端输出、图片这类内置专用视图。

### 1.1 怎样算“通用”

只用 Worker 一个消费者验证，很容易做出一套改了名字的 Worker 专用机制。第一部分的验收因此要求：

1. **至少三个形态不同的消费者**都能用同一套模板词汇表达：Worker（带状态的子项列表、计时、子会话入口）、`update_plan`（清单）、`ask_question` 或 `web_search`（键值加分节正文）。后两类现在是 TUI、Web 各手写一份的内置详情页。
2. **求值器和两端渲染器里不出现任何工具名或插件名**，包括 `worker`。
3. **不改 Mogu 源码**就能给一个新工具加上卡片和详情：写一个 Lua 文件、启用即可。
4. **对 backend 中立**：同一份声明能同时用于 Pi 和 Codex 的工具条目。
5. **第三方客户端只靠协议就能渲染**，不需要理解模板语法。

## 2. 设计原则

| 原则 | 含义 |
|---|---|
| 只声明，不执行 | 模板在 `setup` 时一次性注册并冻结；渲染时不调用 Lua。沿用 `backend.subscribe` 的“数据不进 Lua”边界，因此不新增数据外泄路径。 |
| daemon 求值 | 模板在 daemon 用 Go 对 `view.Item` 求值，结果作为展示描述随条目下发。求值器只有一份；客户端只做渲染，第三方客户端拿到的就是可直接画的结构。 |
| 协议只增不改 | `view.Item` 新增可选字段 `display`；不认识它的客户端照常走通用卡片。 |
| 行为归宿主 | 计时、折叠、懒加载、截断、净化、子会话读取都由宿主实现，模板只是打开开关。 |
| 可回退 | 模板不匹配、求值失败或超限时不产出 `display`，条目按现有方式显示。客户端始终保留“查看原始内容”的入口。 |

## 3. Lua API

新增一个注册函数，只能在 `setup` 内调用：

```lua
mogu.tools.view({
  driver   = { "pi", "codex" },            -- 必填，一个或多个 backend
  tool     = "worker",                     -- 必填，工具名（daemon 统一剥离命名空间前缀后精确匹配）
  when     = { path = "details.kind", eq = "worker-ui" },  -- 可选，附加匹配条件
  expanded = true,                         -- 卡片默认展开

  card = {
    title = { "Worker · ", { count = "details.tasks" }, " tasks" },
    badge = { path = "details.status", map = STATUS },
    blocks = {
      { kind = "list", each = "details.tasks", max_rows = 8,
        row = {
          spans = { { path = ".status", map = STATUS_ICON }, " ", { path = ".title" } },
          meta  = { { path = ".preset" }, { elapsed = { from = ".startedAt", to = ".finishedAt" } },
                    { path = ".usage.totalTokens", format = "tokens" } },
          open  = { subsession = { ref = ".transcript" } },   -- 见第 6 节
        } },
    },
  },

  detail = {
    { kind = "field", label = "Batch", value = { path = "details.batchId" } },
    { kind = "list", each = "details.tasks", row = { ... , blocks = {
        { kind = "markdown", value = { path = ".objective" } },
        { kind = "section", title = "Result", collapsed = true,
          blocks = { { kind = "markdown", value = { path = ".result.summary" } } } },
    } } },
  },
})
```

### 3.1 值表达式

模板里凡是出现“值”的位置，都可以写下面任意一种；数组表示依次拼接成多个 span。

| 写法 | 含义 |
|---|---|
| `"文本"` | 字面量 |
| `{ path = "details.a.b" }` | 取数。根只能是 `arguments` 或 `details`；在 `each` 作用域内以 `.` 开头表示相对当前元素 |
| `{ path = …, format = F }` | 格式化。`F` 为 `text`（默认）、`tokens`（紧凑数字）、`duration`（毫秒）、`time`、`json` |
| `{ path = …, map = { 值 = {text=, tone=, bold=…} }, default = … }` | 枚举映射，用于状态图标、徽标 |
| `{ elapsed = { from = P, to = P } }` | 计时。`to` 为空时由客户端按当前时间走表 |
| `{ count = P, where = 条件 }` | 数组计数，用于“3/5 完成”这类汇总 |
| `{ first = { 值1, 值2 } }` | 取第一个非空值，用于兼容新旧字段 |

每个 span 可附带 `tone`（沿用现有 `default/muted/accent/success/warning/danger`）和 `bold/italic/code` 等样式，与 `view.PluginSpan` 一致。

### 3.2 条件

`{ path = P, eq = v }`、`ne`、`in = {…}`、`exists = true|false`，可用 `all = {…}` / `any = {…}` 组合。任何块和行都可带 `when`。

### 3.3 块（block）

| kind | 用途 | 主要字段 |
|---|---|---|
| `line` | 一行富文本 | `spans` |
| `field` | 键值行 | `label`、`value` |
| `heading` | 小标题 | `text` |
| `text` / `markdown` / `code` | 正文 | `value`、`max_lines` |
| `output` | 工具输出文本（即条目的 `text`） | `max_lines` |
| `table` | 表格 | `columns`、`each`、`cells` |
| `list` | 子项列表 | `each`、`max_rows`、`row = { spans, meta, open, blocks }` |
| `section` | 可折叠分节 | `title`、`collapsed`、`blocks` |

`markdown` 沿用插件现有的行内子集，不支持 HTML。`output` 是唯一能引用条目输出文本的方式，模板不能对输出文本取路径。

### 3.4 限制与校验

- 注册时校验整棵模板：未知字段、非法路径、超限一律在 `setup` 报错，插件启用失败并保留旧版本（与现有重载语义一致）。
- 路径深度 ≤ 8；每个插件 ≤ 16 个视图；模板节点 ≤ 256；`each` 嵌套 ≤ 2 层。
- 求值结果上限：卡片 ≤ 8 KiB、详情 ≤ 64 KiB、每个列表 ≤ 64 行（超出由宿主追加“还有 N 项”）。超限截断，不报错。
- 同一 `driver + tool` 被多个插件声明时，插件 ID 字典序最小者生效（与 `backend.subscribe` 的冲突规则一致）。
- 求值结果中的字符串在 daemon 做与 `validText` 相同的校验；客户端仍按现有规则净化 ANSI 和控制字符。

## 4. 协议字段

权威定义以后落在 `internal/view` 与 `internal/proto/proto.go`，这里只给形状。

```go
// view.Item 新增
Display *ToolDisplay `json:"display,omitempty"`

type ToolDisplay struct {
    Plugin   string         `json:"plugin"`             // 产出该描述的插件 ID
    Expanded bool           `json:"expanded,omitempty"` // 卡片默认展开
    Title    []PluginSpan   `json:"title,omitempty"`
    Badge    *PluginSpan    `json:"badge,omitempty"`
    Timer    *DisplayTimer  `json:"timer,omitempty"`
    Blocks   []DisplayBlock `json:"blocks,omitempty"`   // 卡片正文
    Detail   []DisplayBlock `json:"detail,omitempty"`   // 详情；摘要条目中省略
}

type DisplayBlock struct {
    Kind      string         `json:"kind"`
    Label     string         `json:"label,omitempty"`
    Text      string         `json:"text,omitempty"`
    Spans     []PluginSpan   `json:"spans,omitempty"`
    Rows      []DisplayRow   `json:"rows,omitempty"`    // list / table
    Blocks    []DisplayBlock `json:"blocks,omitempty"`  // section
    Collapsed bool           `json:"collapsed,omitempty"`
    Omitted   int            `json:"omitted,omitempty"` // 被截断的行数
}

type DisplayRow struct {
    Spans  []PluginSpan   `json:"spans,omitempty"`
    Meta   []PluginSpan   `json:"meta,omitempty"`
    Timer  *DisplayTimer  `json:"timer,omitempty"`
    Open   *DisplayOpen   `json:"open,omitempty"`
    Blocks []DisplayBlock `json:"blocks,omitempty"`     // 展开后的子内容
}

type DisplayTimer struct { StartedAt, FinishedAt int64 } // 毫秒；FinishedAt 为 0 表示仍在计时
type DisplayOpen  struct { Kind string; Task int }       // Kind 目前只有 "subsession"
```

配套规则：

- **能力协商**：`daemon.info` 增加能力 `toolDisplayV1`；客户端在订阅参数里显式请求才下发 `display`，做法与现有 `lazyToolDetails` 相同。旧客户端和第三方客户端不受影响。
- **懒加载**：摘要条目（`toolSummary`）只带 `Title/Badge/Timer/Blocks`，`Detail` 随完整条目下发。
- **更新**：工具运行中每次 `details` 变化都在 Go 里重新求值，结果有变化才随现有的条目补丁下发，不新增事件。
- **必须同步的内部位置**（调研时确认）：`sameNonText` 的差异比较、`toolSummary`/`deferredItem` 的字段拷贝、`advanceItemSizes` 的字节记账、TUI 的 `Freeze`/`LayoutSnapshot` 缓存键。
- **文档**：`docs/protocol.zh-CN.md`、`docs/protocol.md` 和使用手册索引同步。

## 5. 客户端渲染

- TUI 与 Web 各实现一个通用渲染器，输入是 `ToolDisplay`，输出卡片和详情页。Web 现有 Inspector 的 `Section` 模型与 TUI 的 `DetailHost`（Line/Heading/Output/Value/Field）已经是同一套词汇的两份手抄，可直接作为渲染器的基础。
- 分发优先级：条目带 `display` → 通用渲染器；否则 → 现有内置视图 → 通用回退。
- 详情页始终提供“原始内容”切换，显示未经模板处理的参数和输出。**审批对话框不使用工具视图**，避免模板隐藏关键参数。
- 卡片上标注来源插件 ID。

## 6. 只读子会话（宿主能力）

现状：daemon 通过 Pi 扩展桥调用 `worker.transcript` 增量读取子 agent 的记录，重放成条目，客户端经 `session.workerTranscript` 每 500ms 按 revision 轮询。其中写死了 `toolName == "worker"`。

方案：

- **插件声明入口**：在视图顶层声明读取方式，在行上声明引用。

  ```lua
  subsession = {
    rpc   = "worker.transcript",        -- Pi 扩展桥方法名
    intro = { { kind = "markdown", value = { path = ".objective" } } },  -- 子会话页顶部的任务说明
  },
  ```

  行上的 `open = { subsession = { ref = ".transcript" } }` 指向条目数据里的转录描述符。

- **宿主契约“子会话转录 v1”**：就是 `worker.transcript` 现在说的那套线格式（游标增量、`reset`、头记录和结束记录）。任何 Pi 扩展实现这套契约，就能通过插件声明接入。记录类型名里的 `worker_` 前缀作为历史名字保留，不改线格式。
- **去掉硬编码**：`pirpc/events.go`、`projection.go`、`handle.go` 等处对 `"worker"` 的判断，改为“该工具注册了带 `subsession` 的视图”。现有的 toolId 白名单、`bindingEpoch` 校验、缓存与回收策略不变。
- **协议**：`session.workerTranscript` 的参数和返回值本身已经是通用形状（`toolId + task`），保持不变。是否另加一个中性别名见第 9 节。
- **客户端**：TUI 的 `workerPage` 和 Web 的 `WorkerTaskPage` 改名为通用子会话页。顶部“任务契约面板”不再解析首条用户消息，改为渲染插件声明的 `intro`。
- **Codex**：协作项没有可读的子会话，继续返回 `unsupported`，行为不变。

## 7. 权限与配置

因为 Lua 读不到数据，这里不需要“数据读取授权”。需要用户知情的是两件事：插件会改变工具的显示方式；插件会让 daemon 调用某个 Pi 扩展方法。

- 启用插件即同意其工具视图，沿用 `mogud.json` 的启用列表，不新增授权步骤。
- `/setting plugins` 的插件详情里列出它声明的视图（backend、工具名）和子会话 RPC 方法名。
- `plugins/config.json` 增加开关，可单独关闭：`{"worker": {"toolViews": false}}`，做法与现有 `dashboard`、`sidebar` 开关一致。
- 子会话 RPC 只发往该会话自己的 Pi 进程，只读，方法名须匹配 `^[a-z][a-z0-9_]*\.transcript$`。
- `backend.subscribe` 仍只支持 `pi`；`tools.view` 支持所有 backend。

## 8. 第二部分：删除硬编码

（已完成。以下为设计时的调研与计划，实际结果见文首“第二部分的实际边界”。）

完成标准：除示例插件、测试夹具和已公开的协议名字（`session.workerTranscript`、转录记录类型名）之外，生产代码中不再有按 `worker` 工具名分支的逻辑；安装 `worker.lua` 后，Worker 卡片、详情和子会话页的信息与交互与现在等价。

调研确认的硬编码位置：

- daemon：`backend/pirpc/events.go`（识别 `worker` 工具并生成 `WorkerReport`）、`projection.go`、`handle.go`、`server.go`、`logical_alias.go`、`stream_display.go`，以及 `extensions/worker` 整包。
- TUI：`toolviews/cards/dispatch.go` 的分发、`cards/worker.go`、`detail/worker*.go`、`worker_page.go`、`worker_format.go`，以及 `model.go`、`inspector.go`、`mouse.go`、`selection.go` 等处的 `workerPage` 引用和 `render/frame/presets.go` 的专用配色。
- Web：`features/worker/**`、`tools/workercall.ts`。

各部分的去向：

| 现有部分 | 迁移后 |
|---|---|
| TUI/Web 的 Worker 卡片、简要页 | 删除，由 `examples/plugins/worker.lua` 声明 |
| 子会话读取、重放、轮询 | 保留在宿主，去掉 worker 专名 |
| 任务契约面板（解析首条用户消息） | 删除，改用 `intro` |
| 用量投影（运行中并入状态行、结束后进 Dashboard） | 通用 `usage.live` / `usage.final` 已接入 `WorkingUsageObserver` / `ToolActivityReader`；迁移后移除内置 Worker 回退 |
| Codex 协作项转成 `worker-ui` | 适配器不变；显示依赖同一个模板（见第 9 节问题 2） |
| codemode 详情里对 `worker()` 调用的格式化 | 无法用模板表达，见第 9 节问题 3 |
| 旧格式回退（从输出文本里解析 JSON） | 不再支持，退回通用卡片 |
| `worker` 专用配色 | 改用通用 tone |

## 9. 已确认的决策

1. 模板由 daemon 用 Go 求值，协议只下发展示数据。
2. Codex 协作项 `worker-ui` 使用宿主默认模板，不依赖 Worker 插件。
3. 移除 Web codemode 对 `worker()` 的专用格式化，保留调用原文。
4. 保留 `session.workerTranscript`，不增加别名。
5. 迁移按信息与交互等价验收，允许统一样式，不要求逐像素一致。
6. 表达式按实际消费者需要最小化，不开放任意代码执行。
7. 实时与历史用量采用声明式投影。
8. 其余手写详情（含原先仅 TUI 支持的 `web_enable`）迁往可被插件覆盖的宿主默认模板。

## 10. 建议的落地顺序

第一部分（通用能力）：

1. 协议字段、Go 求值器和两端通用渲染器。用 Go 内注册的模板表达第 1.1 节的三个消费者，确认词汇表够用；与现有显示用 `tests/ptyshot` 和浏览器截图对比。此时内置视图仍在，新旧并存。
2. `mogu.tools.view` 的 Lua 注册与校验、设置页展示、文档。用一个与 Worker 无关的示例插件验证“不改源码就能接入”。
3. 只读子会话泛化：声明入口、宿主契约文档、客户端通用子会话页。

第二部分（删除硬编码），在第一部分验收后进行：

4. 编写 `examples/plugins/worker.lua`，与内置 Worker 视图并排对比，确认信息与交互等价。
5. 删除第 8 节列出的 Worker 专用代码和各处 `"worker"` 判断。
6. 用声明式投影替代 Worker 内置用量回退，删除 daemon 中识别 Worker 数据形状的代码。
7. 其余内置详情页逐个迁到宿主默认模板，删除 TUI、Web 两端按工具名手写的详情页。
