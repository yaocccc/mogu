# Mogu 架构 / Architecture

## 简体中文

[English](#english) · [文档](../README.md#文档) · [后端接入](backends.md) · [协议](protocol.md)

后台服务（`mogud`）负责托管原生后端进程、会话索引与投递账本；终端（TUI，`mogu`）、Web（`web/`）及第三方客户端只通过[公开协议](protocol.md)交互，各自维护界面状态。

### 系统拓扑

每个状态目录只运行一个由人工或 systemd 启动的 `mogud`（`cmd/mogud/`），由 `daemon.lock` 互斥；客户端（`cmd/mogu/`、`web/`）绝不拉起或托管 daemon，也不直接读主机文件或依赖私有通道。

```text
+--------------------+   +--------------------+   +--------------------+
|  mogu (终端 TUI)   |   |  web/ (Web SPA)    |   |  第三方客户端      |
+---------+----------+   +---------+----------+   +---------+----------+
          | Unix socket (0600)     | TCP /ws (Noise NNpsk0) |
          | daemon.sock            | + /pair (设备配对认证)  |
          | mogu.rpc.v17           | mogu.noise.v1,         |
          |                        | mogu.rpc.v17           |
          +------------------------+------------------------+
                                   v
+----------------------------------------------------------------------+
| mogud (每个状态目录单实例，由 daemon.lock 保护)                      |
|  - 执行调度与投递账本 (index.sqlite, WAL)                            |
|  - 同级后端适配: Pi RPC | Codex App Server | AGY ACP                 |
|  - Lua 5.1 插件宿主 + Go 声明式工具视图求值器                        |
|  - 本机 MCP (127.0.0.1:0 /mcp)：ask_question 与子会话工具            |
+---------------+-------------------------+----------------------------+
                | 原生 RPC / JSONL        | stdio / JSONL (Codex, AGY)
                v                         v
        +---------------+         +-------------------------------+
        | Pi 进程       |         | Codex / Antigravity CLI 进程  |
        +---------------+         +-------------------------------+
```

- **宿主安全与进程回收。** 状态目录权限为 `0700`，`daemon.json`、`token`、`paired-devices.json` 为 `0600`，凭据与认证哈希绝不进入日志或错误文本。Linux 上每个 Pi 写者由独立 child subreaper（经 `/proc/self/exe` 启动）托管，确保脱离进程组的子工具全部回收后再交接；无会话探测直接执行。
- **同级后端与能力驱动。** Pi、原生 Codex App Server 与 Antigravity CLI（`agy acp`）在 `internal/daemon/backend` 下地位平等，Fake 后端仅用于测试。daemon 核心与客户端只按能力声明判断，不按后端或模型提供方分支。

#### 传输方式与状态归属

| 传输方式 | 端点与子协议 | 认证与不变量 |
| --- | --- | --- |
| 本机 Unix socket | `daemon.sock`（`0600`）、`mogu.rpc.v17` | 本机终端（TUI）用主 token 认证，无需配对。 |
| 远程 / 浏览器 TCP | `/ws`（`mogu.noise.v1`、`mogu.rpc.v17`） | Noise `NNpsk0` + 已配对设备凭据（`AuthVersion = 3`，经 `/pair` 获取）。不回退明文，不因未认证的 `4401` 删除凭据，见[传输加密](protocol.md#传输加密)。 |

| 归属方 | 状态与职责 |
| --- | --- |
| `mogud` | 原生 agent 进程、项目登记、SQLite 索引（`sessions/index.sqlite`）、操作回执与尾部栅栏、Lua 插件与状态、后端工具禁用项、套餐额度开关、共享历史快照。 |
| 客户端（`mogu`、`web/`） | 打开的标签、草稿、滚动与折叠位置、主题、模型/思考/速度偏好、活跃视图缓存，以及侧栏与详情面板（Inspector）布局。 |

Web 按原 `operationId` 查回执。重连、订阅和手动核对只有在连接代次、标签实例和操作都相同时才共用一次进行中的查询。查询结束即移除，后续核对重新读取，不重发输入。

### 模块与依赖边界

依赖方向与后端中立性由 `internal/archtest/`（[`deps_test.go`](../internal/archtest/deps_test.go) 检查全模块 `go list -deps` 传递闭包，[`backend_test.go`](../internal/archtest/backend_test.go) 与 [`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go) 检查 Go 源码 AST，含未跟踪文件与非当前构建标签）以及 [`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts)（检查全部生产 Web 未编译资源与 TS/JS AST）强制校验。新增包时须同步核对 `internal/archtest`。

| 层级 / 规则 | 强制契约 |
| --- | --- |
| 共享契约 | `internal/view` 零模块依赖；`internal/proto` 仅导入 `internal/view`；`internal/secure/...` 仅导入 `internal/proto`、`internal/view`；`internal/endpoint` 仅导入 `internal/proto`、`internal/view`、`internal/statefile`。 |
| 叶子工具包 | `internal/filematch`、`internal/maputil`、`internal/statefile`、`internal/version`、`internal/require`、`internal/tui/threads`、`internal/daemon/handoff`、`internal/daemon/plugin/...`、`internal/daemon/mcp/...`、`internal/daemon/backend/activity`、`internal/daemon/backend/fsutil`、`internal/daemon/backend/procutil`、`internal/daemon/backend/tooldefs`、`internal/daemon/driver/contextdata` 与 `examples/...` 均零模块依赖。白名单例外：`internal/daemon/quota` -> `internal/statefile`；`internal/daemon/toolview` -> `internal/view`、`internal/daemon/backend/tooldefs`；`internal/daemon/backend/pi/native` -> `internal/daemon/driver/contextdata`；`internal/daemon/backend/stdiorpc` -> `internal/daemon/backend/procutil`。 |
| TUI 侧栏 | [`internal/tui/sidebar`](../internal/tui/sidebar/) 在本模块内只依赖 `internal/proto`、`internal/view`，不依赖 Bubble Tea 或 Lip Gloss。它负责排序、项目归属、活动与已匹配行的字段合并。主机选择、身份匹配、分页和操作目标留在 TUI 根包。[Web 的「进行中」列表](../web/src/features/sidebar/projection.ts)在各主机内按 `liveIndex` 排序，不使用 TUI 的首轮时间回退规则。 |
| 历史展示 | [`internal/daemon/transcript`](../internal/daemon/transcript/) 在本模块内只依赖 `internal/view`，负责工具摘要、延迟占位、文本预览和 JSON 字节预算。daemon 根包选择工具视图并管理分页、订阅和异步加载。 |
| 文件预览与 Git 工作树 | [`internal/daemon/preview`](../internal/daemon/preview/) 与 [`internal/daemon/worktree`](../internal/daemon/worktree/) 均不依赖本模块其他包。前者读取并校验文件，后者核验成员关系、创建工作树并提供删除前的身份核验依据。会话授权、并发限制、预览回包前复检、受限 Git 进程启动、删除围栏和协议转换由 daemon 根包负责。 |
| daemon / 客户端隔离 | `cmd/mogud` 与 `internal/daemon/...` 禁止导入 `internal/client`、`internal/tui` 或 Bubble Tea；`cmd/mogu`、`internal/tui/...`、`internal/client` 禁止导入 `internal/daemon`；`internal/client` 同时排除 `internal/tui` 与 Bubble Tea，便于非 Go 客户端镜像。 |
| 单一归属依赖 | `modernc.org/sqlite` 直接导入仅限 `internal/daemon/catalog` 与只读 `internal/daemon/backend/agy/store`（传递依赖仅限 `internal/daemon/catalog/...`、`internal/daemon/backend/agy/...`、`internal/daemon/backend`、`internal/daemon`、`cmd/mogud`）。`gopher-lua` 仅限 `internal/daemon/plugin/...`，且仅 `internal/daemon` 可桥接。`github.com/modelcontextprotocol/go-sdk` 直接导入仅限 `internal/daemon/mcp/...`。生产包禁止导入 `internal/require`、`internal/secure/securetest`、`internal/daemon/driver/drivertest`。 |
| 中立 daemon 核心 | `internal/daemon/driver`、`internal/daemon/execution`、`internal/daemon/catalog` 禁止直接或间接导入 `backend`、`session` 或公开协议包 `internal/proto`。`execution` 与 `catalog` 不能相互导入，`driver` 也不依赖二者。AST 禁止其中拼装含原始 `"type"` 键的 map 线格式信封。 |
| 后端与提供方隔离 | 后端目录外 Go 文件禁止导入 `internal/daemon/backend/<subpkg>`（仅 `tooldefs` 与 `backend_boundary_test.go` 中 `fixtureImports` 测试白名单例外）。后端目录外生产 Go 代码与全部生产 Web 源码不得硬编码后端标识或模型提供方名称（后端标识从 `internal/daemon/backend/*.go` 文件名提取）。 |
| 适配器依赖方向 | 只有 `backend/<kind>.go` 装配对应适配器；实现可以使用自己的子包和共享辅助包，不能经辅助包访问其他适配器。`backend` 不依赖 `catalog`、`execution`、`handoff`、`plugin`、`preview`、`toolview`、`transcript` 或 `worktree`。daemon 根包、执行控制器和索引用具名接口检查能力，不在类型断言或类型分支中临时声明方法。 |

#### 1.0 前演进策略

- 不保留旧存储格式、旧协议回退或原地迁移代码；不兼容协议变更提升 `proto.Version` 并在握手期拒绝，同版本内忽略未知字段与事件。
- 演进底线不变：持续读取 Pi、Codex、Antigravity CLI 原生历史；保留投递账本；破坏性索引重建前先做一致原子备份。

### 会话模型与投递账本

核心实现位于 `internal/daemon/` 下的 `catalog/`、`execution/` 与 `handoff/`。

#### 三种生命周期：逻辑会话、句柄与写者

- **逻辑会话（`logicalId`）。** 索引中的持久对话身份，跨重启与重连不变。每行 `sessions` 至多绑定一个可选原生引用（`catalog.NativeRef`，由 `CHECK` 与 `UNIQUE(native_key)` 强制）；未发布草稿可暂缺原生引用，多实例别名不会派生多个原生会话。
- **句柄（`session`）。** 面向客户端的临时 RPC/订阅绑定，寿命可长于写者，下次写入时重新挂载。运行时查找索引（[`handle_registry.go`](../internal/daemon/handle_registry.go) 的 `handles`、`byLogical`、`files`）与展示投影（`live`、`listed`）严格分离；未发布私有草稿不进 `byLogical`，仅借 `recoveryHandle` 或 `files` 参与恢复与冲突保护。
- **原生写者（`execution.Session`）。** 带单调递增 `bindingEpoch` 的活跃后端进程。单 daemon 内每个原生会话最多一个写者，冷读绝不启动或恢复写者，不加跨进程会话锁。

每个句柄的 actor 独占运行态，`execution.Controller` 管写者槽，`catalog` 持久化回执。轮次结束、回执落盘和写者空闲是三个独立事实。后端查询在 actor 外执行；返回时核验归属、代次与事件序号，丢弃过期结果。`askActor` 的等待时限覆盖任务交接与回复，过期且尚未开始的读取会跳过。已开始的提交不因调用方离开而回滚。

#### 存储归属与索引库

正文归创建它的原生后端所有，`mogud` 不存正文、不拼接多端历史：

- `sessions/index.sqlite`（schema v14，`application_id = 0x4d4f4755`，WAL，1 写 + 最多 4 只读连接）仅存三张表：`sessions`（逻辑身份、唯一原生绑定与设置凭证）、`operations`（投递/创建账本、派发时间、尾部栅栏与进行中的创建意图）、`meta`（摘要密钥、列表代次与发现根指纹）。别名不落库：同类型、同原生存储的已启用实例均可冷读，写入只走归属实例。
- 拒绝损坏、应用标识不符或版本不受支持的索引。v1–v13 旧索引先做一致备份并通过完整性检查后再重建空 v14，随后从原生历史重新发现，不迁移旧账本，见[停写、备份与恢复](configuration.md#停写备份与恢复)。

#### 投递账本与崩溃恢复

超时或写者崩溃绝不代表用户输入未送达：

- 派发前 `RegisterOperation` 写入带密钥的 HMAC-SHA256 `request_digest` 用于幂等登记。
- 进入 `send_attempting` 后写者退出或超时，回执落为 `unknown`（或 `accepted` 叠加 `terminal_unknown`），`mogud` 绝不自动重发。
- 只有首次成功写入 `send_attempting` 才能派发，回读该状态不授予写许可。回执写入失败只重试账本；迟到的 ACK 只为原操作提供证据，不能重建已脱离的活跃轮次。
- 解除尾部栅栏只能靠冷读历史对账（Pi 用 `driver.BranchEvidence`，Codex 用 `driver.ReceiptEvidence`），或显式人工确认叠加原生空闲证明。

#### 直接发送与原生注入

`session.submit` 是唯一发送入口；daemon 无待发队列，`session.abort` 也不暂存后续输入：

- 空闲时按本次 `routeId`、可选 `thinking` 和 `speed` 启动轮次；运行中仅允许完全匹配 `activeRoute` 与 `activeThinking` 的原生注入（不带 `speed`、不改设置），否则在写入前拒绝。各后端注入行为见[路由提交](protocol.md#路由提交)。
- 停止检查期间拒绝新提交；停止前复核写者与目标，写入前复核尝试身份与停止状态。进入 `send_attempting` 后，停止不代表未送达。`pendingOperations` 仅跟踪回执，不用于调度。
- 控制操作（`session.compact`、冷写者打开期的 `session.commands` 与 `session.fork`）不排队：手动压缩仅在活跃、空闲且已发布写者上立即执行（冷会话与未发布草稿直接返回 `unavailable` 且不启动写者），单会话最多一个活跃压缩；并发冲突立即返回 `busy`（`session.fork` 沿用 `unavailable` / `fork_changed` 契约，提示重选轮次）。

#### 跨实例交接

逻辑会话永久归属单一实例，`session.submit` 不能改投他处。`internal/daemon/handoff` 与 `internal/daemon/native_handoff.go` 通过只读 `session.handoff` 读取经核验一致的源历史快照，生成受容量限制（默认 `32 KiB`，可配 `handoff.maxBytes`）且自动脱敏的 Markdown 草稿（歧义消息替换为 `[redacted]`），由客户端填入新会话草稿并经用户核对后显式提交。它绝不启动目标写者、不提交 prompt 或修改源会话，见[交接摘要](protocol.md#交接摘要)。

#### 空闲写者回收

写者寿命与客户端订阅解耦：退订不停止运行，订阅也不保活写者。

- 默认空闲 `2h` 可回收；全局空闲写者超 `20` 个时按 FIFO 施压回收（至少满 `minIdleDuration = 1h`）。
- 失败封闭：关闭前复查待答对话框、未结算回执与原生空闲状态（`ConfirmIdle`，Codex 与 Antigravity CLI 额外核查 `BackgroundIdle`）；无法确认空闲即保留写者。
- 进程回收不等于存储可信。`driver.BindingReleased` 只判断是否可释放运行时槽；重复关闭同一 `execution.Session` 保留原存储裁决，不能借此发布或丢弃未核实的草稿。

### 本机 MCP 服务（ask_question）

三个原生后端共用 `internal/daemon/backend/questionnaire/form.go` 的问卷状态机；`mogud` 通过[本机 MCP 服务](../internal/daemon/mcp/service.go)按[写者授权](../internal/daemon/mcp.go)为 Pi 与 Codex 提供 `ask_question` 及子会话工具。

#### 传输与安全

- **按需回环监听。** 单监听绑定 `127.0.0.1:0`（路径 `/mcp`），首个写者授权时启动，最后一个授权撤销后关闭。
- **Streamable HTTP MCP。** 基于 `github.com/modelcontextprotocol/go-sdk/mcp`，支持有状态 `2025-06-18`、`2025-11-25` 及无状态 `2026-07-28`。
- **请求校验与取消。** `Host` 须精确匹配监听地址且禁止 `Origin` 头；每个写者持独立不透明会话 ID 与 32 字节随机 Bearer token（SHA-256 常量时间校验）。连接断开或写者退出/关闭撤销授权时，进行中的调用立即取消。

#### 子会话归属

- **单层直属关系。** 创建时把直属归属（`delegatedBy`）与分叉来源（`parentLogicalId`）分开记录。daemon 按写者授权确定调用方，按持久归属校验角色与目标，不信任工具参数自报身份；只允许一层、不允许脱离。派发与回传复用现有会话、路由与投递账本，不新增公开 RPC 或队列；结果摘要用键控摘要匹配原生历史，不把回复正文写入索引。
- **按角色提供指引。** 编排指引只写在父会话获准使用的 MCP 工具说明中，不会授予额外权限。移除最后一个配置后，已有子会话的父会话恢复时仍可管理它们，但没有 `create_subagent`。子会话的派发工具只有用于向父会话汇报的 `send_message`，参数仅含 `message`。
- **派发与追加。** 父会话的 `create_subagent` 和 `send_message` 回执用 `action` 区分主派发（`dispatch`）和追加指令（`steer`），投递结果看 `state`。子会话空闲时可开始新派发；运行中只允许向当前父会话自己的主派发追加。用户轮次、归属不明或不支持追加时返回 `writer_busy`，不会改投新轮次。追加有独立的 `operationId`，只能查账，不能用于中断或归档。父会话中断子会话时，若原生待发队列仅包含已核实的该父会话追加指令，则静默清空且不向父会话返回待发正文；若混入用户输入、后续队列或无法确认归属的条目，则拒绝清空并返回 `writer_busy`，保留给用户按原写者代次与操作 ID 手动停止恢复。
- **按回执查账。** 投递不确定时，单独传原 `operationId` 调用一次 `list_subagents`，不可混用列表参数。结果的 `subagents` 为空数组，`receipt` 返回该次派发或追加的账本状态，不含原生回执、路由或思考设置。只查本父会话对直属子会话的投递，包括已丢弃草稿的回执；查无记录和无权访问均返回 `subagent_not_found`。查询不启动写者、不读历史、不解除投递围栏。查不到不代表未送达，不要轮询或自动重发。
- **归档与复用。** 父会话的 `archive_subagent` 须提供直属子会话的 `logicalId` 和最近一次主派发的 `operationId`。与打开和恢复串行，在已有会话的 actor 内检查活动，再原子核验归属、派发终态、后续用户输入和所有投递围栏。父会话补充的 `steer` 仍归原派发；用户直接发送的 `steer` 可能是独立请求，即使已结束也会使旧派发凭证失效。归档仅设置 `hidden`，不启动写者、不删除历史或工作树。用户恢复前拒绝父会话再次派发。
- **MCP 任务列表。** `list_subagents` 不分页，默认省略已归档且空闲、已结算的子会话。`includeArchived:true` 包含归档历史，归档项标记 `archived:true`。`lastDispatch` 只记录最近一次主派发；即使它已完成，直接用户输入或投递围栏仍可能使子会话显示 `pending:true`。可用 `logicalId` 筛选一个直属子会话。无参数时仍返回完整列表；`compact:true` 仅使用索引和已发布状态，不读原生历史、不查模型目录，`model` 为空，省略结果摘要。
- **结果长度。** 自动回报的脱敏正文最多 8192 字节，截断时以 `… [truncated]` 结尾。完整列表只在摘要与账本中的摘要哈希匹配时返回 `lastDispatch.summary`，最多 2048 字节，截断时标记 `summaryTruncated:true`。两者均保留完整 UTF-8 字符，索引不存正文。
- **列表、汇总与整组删除。** 普通 `sessions.list` 在分页前排除直属子会话（仅父会话已被永久删除的旧记录除外；归档或未在当前页不算删除）。客户端用 `sessions.live` 在父行聚合子任务状态，摘要按 `delegatedBy` 分页读取已发布条目与已知派发终态，不打开子会话或读原生历史。创建中会话仍参与归属与删除预检；永久删除父会话须按[删除协议](protocol.md#改名删除与隐藏)先预检再整组确认。
- **重放过滤与证据。** 过滤仅影响展示，不改投递与原生历史。重放隐藏内部回报须核实原生用户条目游标：Pi 关联首条提交或已确认插入槽位与完整回显，再在已核实历史区间核对唯一原生时间戳（自动重试同），绝不按正文、条数或位置推断。若停止时尚未收到 `HistoryStable`，只在原写者和已核实前缀不变、落盘后缀无分支时保存匹配的回报游标，不推进历史。写者获准的精确工具名只作用于该写者输出；`meta` 按逻辑会话存原生标识不存正文，冷读只查当前投影中的 ID。停止恢复输入与生成交接草稿跳过已确认内部回报；分叉仅向核实复制的原生用户条目传递标记；证据缺失或冲突时保留原文。
- **配置快照。** [子会话设置](protocol.md#子会话设置)只管理 `delegates`。写盘后发布新快照，每个写者启动时固定一份用于 `create_subagent` 参数说明与后续调用；编辑或删除配置不影响已运行写者。

#### 问卷契约与处理泵

共享 `questionnaire.Form` 处理答题、切页、校验与确认；MCP 工具 [`ask_question`](../internal/daemon/mcp/question.go) 经 [`Inbox`](../internal/daemon/backend/questionnaire/questions.go) 打开问卷。原生后端可额外提供选项说明、禁自由输入或允许跳题，这些[问卷快照](protocol.md#5-回答对话框)字段不是 MCP 入参。

| 维度 | 契约 |
| --- | --- |
| MCP 题目 | `questions` 含 1–16 题；每题仅接受必填 `question`（≤ 4 KiB）及可选 `label`（≤ 128 B）、`options`（1–16 项，每项 ≤ 1 KiB）、`multiSelect`。选项仅为建议，始终允许自由输入；单选返回字符串，多选返回 1–64 个字符串。 |
| 大小与并发 | 单条清洗答案 ≤ 8 KiB；规范紧凑 JSON 的 UTF-8 字节数：入参 ≤ 16 KiB，清洗响应 ≤ 64 KiB。同会话拒绝并发 `ask_question`。 |
| 超时与保活 | MCP 问卷无内置人工超时，带 `progressToken` 时每 20s 推 `notifications/progress`；Codex 原生请求沿用 5 分钟超时与 `serverRequest/resolved` 撤回。 |
| 确认与隐私 | 单题答完直接提交（校验失败原地提示 `problem`）；多题以内部 `"Review answers"` 确认收尾。答案绝不发往通知插件；会话信任、目录信任与 `trustAll` 绝不代答普通问卷。 |

#### 各后端问卷接入方式

| 后端 | 代码入口 | 接入通道与核心约束 |
| --- | --- | --- |
| Pi | `internal/daemon/backend/pi/`（`mcp.go`、`mcp.mjs`） | 经 `--extension` 注入临时 `mogu.js` 与 `0600` `connection.json`（按工具名过滤，如 `mcp__mogu__ask_question`；无可用工具或设 `--no-mcp` 时跳过）；注册隐藏服务 `"mogu"` 直接暴露获准工具，`ask_question` 经 `questionnaire.Inbox` + `questionnaire.Form` 弹出，无需额外审批。 |
| Codex | `internal/daemon/backend/codex/`（`questions.go`、`dialogs.go`、`mcp.go`、`mcp_approval.go`） | **原生问卷：** 未禁用 `request_user_input` 时，在 `thread/start`/`thread/resume` 的写者级 `config` 启用 `features.default_mode_request_user_input = true`，将 `item/tool/requestUserInput`（1–16 题，拒 `isSecret: true`）映射到 `questionnaire.Form` 并按原问题 ID 回填 `answers`。<br>**本机 MCP：** 按写者经 `config.mcp_servers` 注入临时随机服务名 `"mogu_<rand>"`（`tool_timeout_sec: 86400`），用 `_meta`（`threadId`、`turn_id`、`callId`）与参数深度匹配关联 `mcpCall`，将 `mcpServer/elicitation/request` 转为一次性 5 分钟确认框（`CanApproveOnce: false`，回复省略 `_meta` 防持久化授权）。 |
| Antigravity CLI | `internal/daemon/backend/agy/elicitation.go` | 固定发 `mcpServers: []` 且绝不调用 `OpenRequest.IssueMCP`（见 [MCP 验收条件](testing.md#遗留问题与验收条件)）。ACP `initialize` 仅声明 `clientCapabilities.elicitation.form: {}`（不声明 `url`），将 `elicitation/create`（`mode: "form"`，支持单/多选、文本、布尔与可选/默认值）经 `questionnaire.Form` 转为通用问卷并按 Schema 回传 `accept` / `decline` / `cancel`；URL 模式、密码字段或复杂嵌套 Schema 直接返回 `-32602`。 |

### 插件、工具视图与 Worker

受控求值停留在 `mogud`（`internal/daemon/plugin/`、`internal/daemon/toolview/`），终端（TUI）与 Web 保持纯声明式渲染；编写与配置见[插件](plugins.md)、[工具视图](tool-views.md)与[通知](notifications.md)。

- **受限 Lua 宿主。** 插件运行在 `mogud` 的 Lua 5.1（`gopher-lua`）沙箱中，须在 `mogud.json` 显式启用；开放受限标准库，单次操作限时 100ms，配置与状态文件严格 `0600`。插件只产出语义内容块（详情面板/命令面板、会话摘要），布局、焦点与键盘导航归客户端。
- **插件换代。** 新 VM 完成 `onLoad` 后发布，任务可以入队；同一插件的旧 VM 完成 `onUnload` 后新 VM 才消费任务。不同插件独立运行。摘要失效回调不阻塞 VM，`Manager.Close` 等待所有 VM 与已发出的回调退出。
- **预编译声明式工具视图。** `internal/daemon/toolview` 在 `onLoad` 一次性编译为静态匹配与投影规则，实时轮次与冷读历史均在 Go 侧求值，渲染期绝不回调 Lua。提供者选择先于条件求值（已启用插件声明同后端和工具时，即使条件未命中也覆盖内置 `@host` 卡片）；客户端始终保留查看原始入参与输出的入口。
- **Worker 拆分。** 原生 Codex 协作调用使用唯一内置 `@host` 模板（[`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)）；Pi Worker 无内置视图，启用可选插件 [`examples/plugins/worker.lua`](../examples/plugins/worker.lua) 即获得批次卡片、按需详情页与用量投影。

## English

<a id="mogu-architecture"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Backends](backends.md#english) · [Protocol](protocol.md#english)

The background service (`mogud`) owns native backend processes, the session index, and the delivery ledger; the terminal client (`mogu`, TUI), Web (`web/`), and third-party clients interact solely over the [public protocol](protocol.md#english) and maintain their own UI state.

### System topology

Each state directory runs a single `mogud` daemon (`cmd/mogud/`) started by an operator or systemd and guarded by `daemon.lock`; clients (`cmd/mogu/`, `web/`) never spawn or manage the daemon, read host files directly, or use private channels.

```text
+--------------------+   +--------------------+   +--------------------+
|  mogu (Go TUI)     |   |  web/ (Web SPA)    |   |  3rd-party client  |
+---------+----------+   +---------+----------+   +---------+----------+
          | Unix socket (0600)     | TCP /ws (Noise NNpsk0) |
          | daemon.sock            | + /pair (device auth)  |
          | mogu.rpc.v17           | mogu.noise.v1,         |
          |                        | mogu.rpc.v17           |
          +------------------------+------------------------+
                                   v
+----------------------------------------------------------------------+
| mogud (single daemon per state directory via daemon.lock)            |
|  - Execution coordinator & delivery ledger (index.sqlite, WAL)       |
|  - Peer backend adapters: Pi RPC | Codex App Server | AGY ACP        |
|  - Lua 5.1 plugin host + Go declarative toolview evaluator           |
|  - Loopback MCP (127.0.0.1:0 /mcp): ask_question and subagent tools  |
+---------------+-------------------------+----------------------------+
                | native RPC / JSONL      | stdio / JSONL (Codex, AGY)
                v                         v
        +---------------+         +-------------------------------+
        | Pi processes  |         | Codex / Antigravity CLI procs |
        +---------------+         +-------------------------------+
```

- **Host security and process hygiene.** The state directory is `0700`; `daemon.json`, `token`, and `paired-devices.json` are `0600`; credentials and auth hashes never enter logs or errors. On Linux, each Pi writer runs under its own child subreaper launched via `/proc/self/exe` so detached tool descendants are reaped before writer handoff; sessionless probes run directly.
- **Peer backends and capabilities.** Pi, native Codex App Server, and Antigravity CLI (`agy acp`) are equal peers under `internal/daemon/backend`; Fake backends are test-only. Daemon core and clients branch on declared capabilities, never on backend or model-provider identity.

#### Transports and state ownership

| Transport | Endpoint & subprotocol | Auth & invariants |
| --- | --- | --- |
| Local Unix socket | `daemon.sock` (`0600`), `mogu.rpc.v17` | Local TUI authenticates with the master token; no pairing required. |
| Remote / browser TCP | `/ws` (`mogu.noise.v1`, `mogu.rpc.v17`) | Noise `NNpsk0` + paired device credentials (`AuthVersion = 3`, via `/pair`). No plaintext fallback; never delete credentials on an unauthenticated `4401` close. See [Transport encryption](protocol.md#transport-encryption). |

| Owner | State and responsibilities |
| --- | --- |
| `mogud` | Native agent processes, registered projects, SQLite catalog (`sessions/index.sqlite`), operation receipts and tail fences, Lua plugins and state, backend tool disables, plan quota toggles, shared history snapshots. |
| Clients (`mogu`, `web/`) | Open tabs, drafts, scroll and fold positions, themes, model/thinking/speed preferences, active view caches, and Sidebar/Inspector layout. |

Web clients look up receipts by the original `operationId`. Reconnects, subscriptions, and manual checks share an in-flight read only for the same connection generation, tab instance, and operation. Subsequent checks read again without resubmitting input.

### Module boundaries

Dependency direction and backend neutrality are enforced by `internal/archtest/` ([`deps_test.go`](../internal/archtest/deps_test.go) walks full-module `go list -deps` transitive closures; [`backend_test.go`](../internal/archtest/backend_test.go) and [`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go) parse Go source ASTs including untracked files and non-matching build tags) and [`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts) (all uncompiled production Web assets and TS/JS ASTs). Update `internal/archtest` whenever adding a package.

| Layer / rule | Enforced contract |
| --- | --- |
| Shared contracts | `internal/view` has zero module dependencies; `internal/proto` imports only `internal/view`; `internal/secure/...` imports only `internal/proto` and `internal/view`; `internal/endpoint` imports only `internal/proto`, `internal/view`, and `internal/statefile`. |
| Utility leaves | `internal/filematch`, `internal/maputil`, `internal/statefile`, `internal/version`, `internal/require`, `internal/tui/threads`, `internal/daemon/handoff`, `internal/daemon/plugin/...`, `internal/daemon/mcp/...`, `internal/daemon/backend/activity`, `internal/daemon/backend/fsutil`, `internal/daemon/backend/procutil`, `internal/daemon/backend/tooldefs`, `internal/daemon/driver/contextdata`, and `examples/...` have zero module dependencies. Allowlist exceptions: `internal/daemon/quota` -> `internal/statefile`; `internal/daemon/toolview` -> `internal/view`, `internal/daemon/backend/tooldefs`; `internal/daemon/backend/pi/native` -> `internal/daemon/driver/contextdata`; `internal/daemon/backend/stdiorpc` -> `internal/daemon/backend/procutil`. |
| TUI sidebar | Within this module, [`internal/tui/sidebar`](../internal/tui/sidebar/) depends only on `internal/proto` and `internal/view`. It uses neither Bubble Tea nor Lip Gloss. It handles ordering, project membership, activity, and field merges for matched rows. The TUI root owns host selection, identity matching, paging, and action targets. The [Web “In progress” list](../web/src/features/sidebar/projection.ts) sorts by `liveIndex` within each host, without the TUI's first-turn time fallback. |
| Transcript display | [`internal/daemon/transcript`](../internal/daemon/transcript/) depends only on `internal/view` within this module. It handles tool summaries, deferred markers, text previews, and JSON byte budgets. The daemon root selects tool views and manages paging, subscriptions, and asynchronous loading. |
| File preview and Git worktrees | [`internal/daemon/preview`](../internal/daemon/preview/) and [`internal/daemon/worktree`](../internal/daemon/worktree/) import no other packages in this module. The former reads and validates files; the latter verifies membership, creates worktrees, and supplies checkout identity evidence before removal. The daemon root owns session authorization, concurrency limits, pre-reply preview checks, restricted Git process launch, deletion fences, and wire conversion. |
| Daemon / client isolation | `cmd/mogud` and `internal/daemon/...` never import `internal/client`, `internal/tui`, or Bubble Tea; `cmd/mogu`, `internal/tui/...`, and `internal/client` never import `internal/daemon`; `internal/client` also excludes `internal/tui` and Bubble Tea so non-Go clients can mirror it. |
| Single-home dependencies | Direct imports of `modernc.org/sqlite` are limited to `internal/daemon/catalog` and the read-only `internal/daemon/backend/agy/store` (transitive closure limited to `internal/daemon/catalog/...`, `internal/daemon/backend/agy/...`, `internal/daemon/backend`, `internal/daemon`, and `cmd/mogud`). `gopher-lua` is limited to `internal/daemon/plugin/...`, and only `internal/daemon` may bridge it. Direct imports of `github.com/modelcontextprotocol/go-sdk` are limited to `internal/daemon/mcp/...`. Production packages cannot import `internal/require`, `internal/secure/securetest`, or `internal/daemon/driver/drivertest`. |
| Neutral daemon core | `internal/daemon/driver`, `internal/daemon/execution`, and `internal/daemon/catalog` cannot import `backend`, `session`, or the public wire package `internal/proto`, even transitively. Neither `execution` nor `catalog` imports the other, and `driver` depends on neither. An AST check forbids raw `"type"` map wire envelopes in neutral packages. |
| Backend & provider isolation | Go files outside the backend tree cannot import `internal/daemon/backend/<subpkg>` (except `tooldefs` and `fixtureImports` test allowlists in `backend_boundary_test.go`). Production Go outside the backend tree and all production Web sources must not hardcode backend kinds or model provider names (kinds are derived from `internal/daemon/backend/*.go` filenames). |
| Adapter dependencies | Only `backend/<kind>.go` assembles its adapter. Implementations may use their own subpackages and shared helpers, never a sibling adapter even through a helper. `backend` does not depend on `catalog`, `execution`, `handoff`, `plugin`, `preview`, `toolview`, `transcript`, or `worktree`. The daemon root, execution controller and catalog use named capabilities rather than declaring methods in type assertions or type switches. |

#### Pre-1.0 evolution policy

- No legacy storage formats, protocol fallbacks, or in-place migration code are kept; incompatible protocol changes bump `proto.Version` and reject mismatches at handshake, while receivers ignore unknown fields and events within a version.
- Three invariants never break: reading native Pi, Codex, and Antigravity CLI histories; preserving the delivery ledger; taking a consistent atomic backup before any destructive catalog rebuild.

### Session model and delivery ledger

Core implementation lives under `internal/daemon/` in `catalog/`, `execution/`, and `handoff/`.

#### Lifecycles: logical session, handle, and writer

- **Logical session (`logicalId`).** Persistent identity in the catalog across restarts and reconnects. Each `sessions` row binds at most one optional native reference (`catalog.NativeRef`, enforced by `CHECK` and `UNIQUE(native_key)`); unpublished drafts may lack one, and multiple instance aliases never create multiple native sessions.
- **Handle (`session`).** Temporary client-facing RPC/subscription binding that can outlive a writer and reattach on the next write. Runtime lookup indexes (`handles`, `byLogical`, `files` in [`handle_registry.go`](../internal/daemon/handle_registry.go)) stay separate from display projections (`live`, `listed`); unpublished private drafts stay out of `byLogical` and remain reachable only via `recoveryHandle` or `files` for recovery and conflict guards.
- **Native writer (`execution.Session`).** Live backend process with a monotonically increasing `bindingEpoch`. At most one writer per native session inside a single daemon; cold reads never start or revive a writer, and no cross-process session lock is held.

Each handle's actor owns its runtime state, `execution.Controller` owns the writer slot, and `catalog` persists receipts. Turn completion, receipt persistence, and writer idleness are independent facts. Backend queries run outside the actor and discard stale results by checking ownership, generation, and event sequence. The `askActor` deadline covers handoff and reply. Expired reads that have not started are skipped; a caller leaving does not roll back a commit already in progress.

#### Storage ownership and catalog

Native backends own transcripts; `mogud` never stores transcript bodies or splices histories together:

- `sessions/index.sqlite` (schema v14, `application_id = 0x4d4f4755`, WAL, 1 writer + up to 4 read-only connections) holds three tables: `sessions` (logical identity, sole native binding, settings certificate), `operations` (delivery/creation ledger, dispatch time, tail fence, active creation intent), and `meta` (digest key, list generation, discovery root pins). Aliases are not persisted: any enabled instance of the same kind on the same native store can cold-read, while writes go only to the recorded owner.
- Damaged indexes, mismatched application IDs, and unsupported versions are rejected. Older v1–v13 indexes are backed up consistently and integrity-checked before rebuilding an empty v14 index, then sessions are rediscovered from native history without migrating old ledgers. See [Backup and restore](configuration.md#backup-and-restore).

#### Delivery ledger and crash recovery

A timeout or writer crash never proves user input was not delivered:

- Before dispatch, `RegisterOperation` records an idempotency entry keyed by an HMAC-SHA256 `request_digest`.
- If the writer exits or times out after entering `send_attempting`, the receipt settles to `unknown` (or `accepted` with `terminal_unknown`); `mogud` never auto-resends.
- Only the original successful transition to `send_attempting` authorizes dispatch. Reading that state back does not. A failed receipt write retries only the ledger update. A late ACK provides evidence for its own operation without reviving a detached turn.
- Lifting a tail fence requires cold history reconciliation (`driver.BranchEvidence` for Pi, `driver.ReceiptEvidence` for Codex) or explicit user acknowledgement paired with native idle proof.

#### Direct submission and native injection

`session.submit` is the sole send entry point; the daemon keeps no waiting queue, and `session.abort` never stages input for later:

- Idle sessions start a turn with the requested `routeId`, optional `thinking`, and optional `speed`; active runs allow only native injection matching `activeRoute` and `activeThinking` (no `speed`, no settings change), rejecting mismatches before writing. See [Routed submissions](protocol.md#routed-submissions) for per-backend steering behavior.
- New submissions are blocked during stop checks; the daemon rechecks writer and target before stopping, and attempt identity and stop state before writing. After `send_attempting`, a stop never proves non-delivery. `pendingOperations` tracks receipts only, never scheduling.
- Control operations (`session.compact`, cold `session.commands` opening, `session.fork`) do not queue: manual compaction runs immediately only on a live, idle, published writer (cold sessions and unpublished drafts fail with `unavailable` without starting a writer), at most one compaction may be active per session, and conflicting concurrent requests fail immediately with `busy` (except `session.fork`, which keeps `unavailable` / `fork_changed` so callers re-select the turn).

#### Cross-instance handoff

A logical session permanently belongs to one instance; `session.submit` cannot redirect it. `internal/daemon/handoff` and `internal/daemon/native_handoff.go` use read-only `session.handoff` to read a verified, consistent source snapshot and produce a bounded (default `32 KiB`, configurable via `handoff.maxBytes`), redacted Markdown draft (replacing ambiguous messages with `[redacted]`) for the client's New session composer and explicit user submission. It never starts a target writer, sends a prompt, or mutates the source session; see [Handoff disclosure](protocol.md#handoff-disclosure).

#### Idle writer release

Writer lifetime is decoupled from subscriptions: unsubscribing never cancels a run, and staying subscribed never keeps a writer alive.

- Writers become eligible after a `2h` default idle timeout, or earlier via FIFO eviction when more than `20` idle writers are open (respecting `minIdleDuration = 1h`).
- Fail-closed: before shutting down a writer, `mogud` rechecks pending dialogs, unsettled receipts, and native idle state (`ConfirmIdle`, plus `BackgroundIdle` on Codex and Antigravity CLI), retaining the writer whenever idle cannot be confirmed.
- Reaping a process does not establish storage integrity. `driver.BindingReleased` determines only whether the runtime slot can be released. Repeated closes of an `execution.Session` preserve the original storage verdict and cannot authorize publishing or discarding an unverified draft.

### Local MCP server (ask_question)

All three native backends share the questionnaire state machine in `internal/daemon/backend/questionnaire/form.go`; `mogud` serves `ask_question` and subagent tools to Pi and Codex via the [local MCP server](../internal/daemon/mcp/service.go) using [per-writer grants](../internal/daemon/mcp.go).

#### Transport and security

- **On-demand loopback listener.** One HTTP listener binds `127.0.0.1:0` at `/mcp`, starts on the first writer grant, and shuts down when the last grant is revoked.
- **Streamable HTTP MCP.** Built on `github.com/modelcontextprotocol/go-sdk/mcp`, supporting stateful `2025-06-18` and `2025-11-25` plus stateless `2026-07-28`.
- **Validation and cancellation.** `Host` must exactly match the bound listener and `Origin` is forbidden. Each writer gets an opaque session ID and a 32-byte random Bearer token checked via constant-time SHA-256 comparison. Disconnects or writer exit/close revoke the grant and cancel in-flight calls immediately.

#### Subagent ownership

- **Single-level ownership.** Creation stores direct ownership (`delegatedBy`) separately from fork ancestry (`parentLogicalId`). The daemon identifies callers from writer grants and verifies role and target against durable ownership rather than tool arguments; only one level is permitted, with no detachment. Dispatch and replies reuse sessions, routes, and the delivery ledger (no new public RPC or task queue); keyed digests match summaries against native history without persisting reply text in the index.
- **Role-specific guidance.** Orchestration guidance lives in the descriptions of the parent's granted MCP tools and adds no permissions. After the last profile is removed, a resumed parent with existing children can still manage them but has no `create_subagent`. A child's only delegation tool is `send_message` for reporting to its parent; it takes only `message`.
- **Dispatch and steer.** Receipts from the parent's `create_subagent` and `send_message` distinguish primary dispatches (`action`: `dispatch`) from follow-up instructions (`steer`). Check `state` for delivery. An idle child can start a new dispatch. While it is running, the parent can steer only its own active primary dispatch. A user turn, ambiguous ownership or lack of steering support yields `writer_busy`, never a fallback to a new turn. A steer's own `operationId` is for lookup only, not interruption or archiving. When a parent interrupts a child, native pending queues are cleared silently (never returning queued text to the parent) only if every pending entry is positively identified as that parent's delegated steer; if user input, follow-up entries, or unattributed slots remain, clearing is refused with `writer_busy` and kept for manual stop recovery under the same writer epoch and operation ID.
- **Receipt lookup.** If delivery is uncertain, call `list_subagents` once with the original `operationId` alone, without any list options. The result has an empty `subagents` array and a `receipt` with the ledger status of that dispatch or steer, excluding the native receipt, route and thinking settings. Only the parent's own submissions to direct children qualify, including receipts for discarded drafts. Missing and unauthorized records both yield `subagent_not_found`. Lookup never starts a writer, reads history or clears a delivery fence. A missing receipt does not prove non-delivery. Do not poll or automatically resend.
- **Archiving and reuse.** The parent's `archive_subagent` requires a direct child's `logicalId` and latest primary dispatch `operationId`. It serializes with open and restore, checks activity in the existing actor if any, then atomically verifies ownership, terminal state, subsequent user input and all delivery fences. A parent's `steer` belongs to the original dispatch. A direct user `steer` can start an independent request, so it invalidates the earlier dispatch for archiving even after it settles. Archiving only sets `hidden`; it neither starts a writer nor removes history or worktrees. Parent dispatch is blocked until the user restores the child.
- **MCP task list.** `list_subagents` is unpaginated and skips settled idle archives by default. Use `includeArchived:true` to see archived history. Archived rows carry `archived:true`. The `lastDispatch` field describes only the latest primary dispatch. Even after it completes, direct user input or a delivery fence can keep the child marked `pending:true`. Filter by `logicalId` for one direct child. With no arguments the list still includes full details. With `compact:true` it uses only the index and published status, reads no native history or model catalog, leaves `model` empty and omits result summaries.
- **Result lengths.** The sanitized automatic report body is capped at 8192 bytes and ends in `… [truncated]` when shortened. The full list returns `lastDispatch.summary` only when its digest matches the ledger. The summary is capped at 2048 bytes and marked `summaryTruncated:true` when shortened. Both preserve complete UTF-8 characters. The index stores no body text.
- **Listing, aggregation, and group deletion.** Ordinary `sessions.list` queries exclude direct children before pagination (except legacy records whose parent is permanently deleted; archiving or page omission does not qualify). Clients aggregate child activity on the parent row via `sessions.live`, paging published entries and known dispatch outcomes by `delegatedBy` without opening children or reading native history. Pending creations still count for ownership and deletion preflight; permanent parent deletion requires group preflight and confirmation under the [deletion protocol](protocol.md#renaming-deleting-and-hiding-sessions).
- **Replay filtering and evidence.** Filtering affects presentation only, never delivery or native history. Hiding internal reports on replay requires a verified native user cursor: Pi pairs the prompt or acknowledged steering slot with a completed echo and a unique native timestamp in the verified interval (including retries), never inferring from text, counts, or position. If Stop precedes `HistoryStable`, matching report cursors are saved only for an unbranched append to the same verified prefix under the same writer, without advancing history. A writer's exact tool grant applies only to its own output; `meta` stores native identifiers per logical session without bodies, and cold reads query only projected IDs. Stop recovery and handoff drafts skip identified internal reports; forks propagate markers only to verified copied native user entries; missing or conflicting evidence leaves originals visible.
- **Configuration snapshot.** [Subagent settings](protocol.md#subagent-settings) manage only `delegates`. After a file write, the daemon publishes a new snapshot; each writer captures one at startup for both the `create_subagent` schema and subsequent calls, so later edits or deletions never redirect running writers.

#### Question contract and pump

Shared `questionnaire.Form` handles answering, navigation, validation, and confirmation; the MCP tool [`ask_question`](../internal/daemon/mcp/question.go) opens a form via [`Inbox`](../internal/daemon/backend/questionnaire/questions.go). Native backends may add option descriptions, disallow free text, or allow skipping; those [questionnaire snapshot](protocol.md#5-answer-dialogs) fields are not MCP inputs.

| Aspect | Contract |
| --- | --- |
| MCP questions | `questions` holds 1–16 items; each accepts only required `question` (≤ 4 KiB) and optional `label` (≤ 128 B), `options` (1–16 entries, ≤ 1 KiB each), `multiSelect`. Options are suggestions and free text is always allowed; single-select returns a string, multi-select returns 1–64 strings. |
| Size & concurrency | Each cleaned answer ≤ 8 KiB; normalized compact JSON UTF-8 bytes: full input ≤ 16 KiB, cleaned response ≤ 64 KiB. Concurrent `ask_question` calls on the same session are rejected. |
| Timeout & keepalive | MCP questionnaires have no built-in answer timeout and emit `notifications/progress` every 20s when `progressToken` is supplied; native Codex requests retain the 5-minute timeout and `serverRequest/resolved` withdrawal. |
| Confirmation & privacy | Single-question forms submit directly (re-prompting inline with `problem` on validation failure); multi-question forms end with an internal `"Review answers"` step. Answers never go to notification plugins; session trust, directory trust, and `trustAll` never auto-answer ordinary questionnaires. |

#### Backend questionnaire integration

| Backend | Code entry points | Channel and key constraints |
| --- | --- | --- |
| Pi | `internal/daemon/backend/pi/` (`mcp.go`, `mcp.mjs`) | Injects an ephemeral `mogu.js` extension and `0600` `connection.json` via `--extension` (filtered per tool, e.g. `mcp__mogu__ask_question`; skipped if none remain or `--no-mcp` is set). Registers hidden server `"mogu"` exposing granted tools directly; `ask_question` opens via `questionnaire.Inbox` + `questionnaire.Form` with no extra approval prompt. |
| Codex | `internal/daemon/backend/codex/` (`questions.go`, `dialogs.go`, `mcp.go`, `mcp_approval.go`) | **Native:** unless `request_user_input` is disabled, enables `features.default_mode_request_user_input = true` via writer-level `config` on `thread/start`/`thread/resume`, maps `item/tool/requestUserInput` (1–16 questions, rejects `isSecret: true`) onto `questionnaire.Form`, and encodes `answers` by original question ID.<br>**Local MCP:** injects ephemeral random server `"mogu_<rand>"` via `config.mcp_servers` (`tool_timeout_sec: 86400`), correlates `mcpCall` via `_meta` (`threadId`, `turn_id`, `callId`) and deep-matched arguments, and maps `mcpServer/elicitation/request` to a one-time 5-minute confirm dialog (`CanApproveOnce: false`; reply omits `_meta` so permanent approval is never persisted). |
| Antigravity CLI | `internal/daemon/backend/agy/elicitation.go` | Always sends `mcpServers: []` and never calls `OpenRequest.IssueMCP` (see [MCP acceptance criteria](testing.md#open-issues-and-acceptance-criteria)). ACP `initialize` advertises only `clientCapabilities.elicitation.form: {}` (no `url`), maps `elicitation/create` (`mode: "form"`, single/multi-select, text, boolean, optional/defaults) via `questionnaire.Form`, and returns typed `accept` / `decline` / `cancel`; URL mode, password fields, or complex nested schemas return `-32602`. |

### Plugins, tool views, and Worker

Bounded evaluation stays in `mogud` (`internal/daemon/plugin/`, `internal/daemon/toolview/`) while TUI and Web remain purely declarative. For authoring and setup, see [Plugins](plugins.md#english), [Tool views](tool-views.md#english), and [Notifications](notifications.md#english).

- **Sandboxed Lua host.** Plugins run in `mogud`'s Lua 5.1 (`gopher-lua`) sandbox with explicit opt-in in `mogud.json`, a restricted standard library, a 100ms per-operation budget, and `0600` config/state files. Plugins emit semantic blocks (Inspector/command pages, summaries); clients own layout, focus, and keyboard navigation.
- **Plugin replacement.** After `onLoad` the new VM is published and can queue jobs, but it processes them only after the previous VM for that plugin finishes `onUnload`. Other plugins run independently. Summary invalidations never block a VM; `Manager.Close` joins all VMs and outstanding callbacks.
- **Compiled declarative tool views.** `internal/daemon/toolview` compiles declarations once during `onLoad` into static match/projection rules and evaluates both live turns and cold history purely in Go, never calling Lua during read or render. Provider selection precedes condition matching (an enabled plugin declaring the same backend and tool overrides built-in `@host` cards even if its condition misses), and clients always keep raw argument/output inspection.
- **Worker split.** Native Codex collaboration uses the sole built-in `@host` template ([`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)). Pi Worker has no built-in view; enabling [`examples/plugins/worker.lua`](../examples/plugins/worker.lua) adds batch cards, on-demand task inspector pages, and usage projection.
