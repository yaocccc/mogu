# Mogu 架构

[文档](../README.md#文档) · [后端接入](backends.zh-CN.md) · [协议](protocol.zh-CN.md) · [English](architecture.md)

后台服务 `mogud` 管理后端进程、会话和投递。终端与 Web 通过[公开协议](protocol.zh-CN.md)操作会话，保留各自的界面状态。改代码前，按下表找到相应的约束和入口。

| 想查什么 | 章节 | 代码入口 |
| --- | --- | --- |
| 进程拓扑、传输方式与客户端边界 | [系统拓扑](#系统拓扑) | `cmd/mogud/`、`cmd/mogu/`、`web/` |
| 包依赖方向、单归属依赖与后端隔离 | [模块与依赖边界](#模块与依赖边界) | `internal/archtest/`、[`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts) |
| 会话生命周期、索引、投递账本、交接与回收 | [会话模型与投递账本](#会话模型与投递账本) | `internal/daemon/`（`catalog/`、`execution/`、`handoff/`） |
| 本机 MCP、子会话归属与三端问卷接入 | [本机 MCP 服务（ask_question）](#本机-mcp-服务ask_question) | `internal/daemon/mcp/`、`internal/daemon/backend/questionnaire/` |
| Lua 插件宿主、工具视图与 Worker 拆分 | [插件、工具视图与 Worker](#插件工具视图与-worker) | `internal/daemon/plugin/`、`internal/daemon/toolview/` |

## 系统拓扑

每个状态目录只运行一个由人工或 systemd 启动的后台服务（`mogud`），由 `daemon.lock` 互斥；客户端绝不拉起或托管 daemon。

```text
+--------------------+   +--------------------+   +--------------------+
|  mogu (终端 TUI)   |   |  web/ (Web SPA)    |   |  第三方客户端      |
+---------+----------+   +---------+----------+   +---------+----------+
          | Unix socket (0600)     | TCP /ws (Noise NNpsk0) |
          | daemon.sock            | + /pair (设备配对认证)  |
          | mogu.rpc.v16           | mogu.noise.v1,         |
          |                        | mogu.rpc.v16           |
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

- **纯协议客户端。** 终端（TUI，`mogu`）、Web（`web/`）和第三方客户端只通过公开 WebSocket JSON RPC v16 协议（`internal/proto`）与 `mogud` 通信，不直接读主机文件、不启动后端，也没有私有通道。
- **宿主安全与进程回收。** 状态目录 `0700`，`daemon.json`、`token`、`paired-devices.json` 为 `0600`，凭据与认证哈希绝不进入日志或错误文本。Linux 上每个 Pi 写者由独立 child subreaper（经 `/proc/self/exe` 启动）托管，确保脱离进程组的子工具回收完毕后再交接；无会话探测直接执行。
- **同级后端。** Pi、原生 Codex App Server 与 Antigravity CLI（`agy acp`）在 `internal/daemon/backend` 下地位平等，Fake 后端仅用于测试。daemon 核心与客户端只按能力声明判断，不按后端或模型提供方分支。

### 传输方式与状态归属

| 传输方式 | 端点与子协议 | 认证与不变量 |
| --- | --- | --- |
| 本机 Unix socket | `daemon.sock`（`0600`）、`mogu.rpc.v16` | 本机终端（TUI）用主 token 认证，无需配对。 |
| 远程 / 浏览器 TCP | `/ws`（`mogu.noise.v1`、`mogu.rpc.v16`） | Noise `NNpsk0` + 已配对设备凭据（`AuthVersion = 3`，经 `/pair` 获取）。不回退明文，不因未认证的 `4401` 删除凭据。详见[传输加密](protocol.zh-CN.md#传输加密)。 |

| 归属方 | 状态与职责 |
| --- | --- |
| `mogud` | 原生 agent 进程、项目登记、SQLite 索引（`sessions/index.sqlite`）、操作回执与尾部栅栏、Lua 插件与状态、后端工具禁用项、套餐额度开关、共享历史快照。 |
| 客户端（`mogu`、`web/`） | 打开的标签、草稿、滚动与折叠位置、主题、模型/思考/速度偏好、活跃视图缓存，以及侧栏与详情面板（Inspector）布局。 |

## 模块与依赖边界

依赖方向与后端中立性由 `internal/archtest/`（[`deps_test.go`](../internal/archtest/deps_test.go)、[`backend_test.go`](../internal/archtest/backend_test.go)、[`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go)）与 [`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts) 自动校验：分别检查全模块 `go list -deps` 传递闭包、Go 源码 AST（含未跟踪文件与非当前构建标签），以及 Web 源码全部未编译资源与 TS/JS AST。新增包时须同步核对 `internal/archtest`。

| 层级 / 规则 | 强制契约 |
| --- | --- |
| 共享契约 | `internal/view` 零模块依赖；`internal/proto` 仅导入 `internal/view`；`internal/secure/...` 仅导入 `internal/proto`、`internal/view`；`internal/endpoint` 仅导入 `internal/proto`、`internal/view`、`internal/statefile`。 |
| 叶子工具包 | `internal/filematch`、`internal/maputil`、`internal/statefile`、`internal/version`、`internal/require`、`internal/tui/threads`、`internal/daemon/handoff`、`internal/daemon/plugin/...`、`internal/daemon/mcp/...`、`internal/daemon/backend/activity`、`internal/daemon/backend/fsutil`、`internal/daemon/backend/procutil`、`internal/daemon/backend/tooldefs`、`internal/daemon/driver/contextdata` 与 `examples/...` 均零模块依赖。白名单例外：`internal/daemon/quota` -> `internal/statefile`；`internal/daemon/toolview` -> `internal/view`、`internal/daemon/backend/tooldefs`；`internal/daemon/backend/pi/native` -> `internal/daemon/driver/contextdata`；`internal/daemon/backend/stdiorpc` -> `internal/daemon/backend/procutil`。 |
| daemon / 客户端隔离 | `cmd/mogud` 与 `internal/daemon/...` 禁止导入 `internal/client`、`internal/tui` 或 Bubble Tea；`cmd/mogu`、`internal/tui/...`、`internal/client` 禁止导入 `internal/daemon`；`internal/client` 同时排除 `internal/tui` 与 Bubble Tea，便于非 Go 客户端镜像。 |
| 单一归属依赖 | `modernc.org/sqlite` 直接导入仅限 `internal/daemon/catalog` 与只读 `internal/daemon/backend/agy/store`（其自身不得依赖 `catalog`、`execution`、`backend/pi`、`backend/codex` 或 `plugin`；传递依赖仅限 `internal/daemon/catalog/...`、`internal/daemon/backend/agy/...`、`internal/daemon/backend`、`internal/daemon`、`cmd/mogud`）。`gopher-lua` 仅限 `internal/daemon/plugin/...`，仅 `internal/daemon` 可桥接它。`github.com/modelcontextprotocol/go-sdk` 直接导入仅限 `internal/daemon/mcp/...`。生产包禁止导入 `internal/require`、`internal/secure/securetest`。 |
| 中立 daemon 核心 | `internal/daemon/driver`、`internal/daemon/execution`、`internal/daemon/catalog` 禁止（含传递）导入 `backend` 或 `session`，AST 禁止其中拼装含原始 `"type"` 键的 map 线格式信封。 |
| 后端与提供方隔离 | 后端目录外 Go 文件禁止导入 `internal/daemon/backend/<subpkg>`（仅 `tooldefs` 与 `backend_boundary_test.go` 中 `fixtureImports` 测试白名单例外）。后端目录外生产 Go 代码与全部生产 Web 源码不得硬编码后端标识或模型提供方名称（后端标识从 `internal/daemon/backend/*.go` 文件名提取）。 |

### 1.0 前演进策略

- 不保留旧存储格式、旧协议回退或原地迁移代码；不兼容协议变更提升 `proto.Version` 并在握手期拒绝，同版本内忽略未知字段与事件。
- 演进底线不变：持续读取 Pi、Codex、Antigravity CLI 原生历史；保留投递账本；破坏性索引重建前先做一致原子备份。

## 会话模型与投递账本

### 三种生命周期：逻辑会话、句柄与写者

- **逻辑会话（`logicalId`）。** 索引中的持久对话身份，跨重启与重连不变。每行 `sessions` 至多绑定一个可选原生引用（`catalog.NativeRef`，由 `CHECK` 与 `UNIQUE(native_key)` 强制）；未发布草稿可暂缺原生引用，多实例别名不会派生多个原生会话。
- **句柄（`session`）。** 面向客户端的临时 RPC/订阅绑定，寿命可长于写者，下次写入时重新挂载。运行时查找索引（[`handle_registry.go`](../internal/daemon/handle_registry.go) 的 `handles`、`byLogical`、`files`）与展示投影（`live`、`listed`）严格分离；未发布私有草稿不进 `byLogical`，仅借 `recoveryHandle` 或 `files` 参与恢复与冲突保护。
- **原生写者（`execution.Session`）。** 带单调递增 `bindingEpoch` 的活跃后端进程。单 daemon 内每个原生会话最多一个写者，冷读绝不启动或恢复写者，不加跨进程会话锁。

执行与结算相互独立：轮次结束不等于回执已落盘，回执已落盘也不证明写者空闲。后端查询在会话 actor 外执行，返回时校验客户端代次与事件序号并丢弃过期结果；迟到回执只归原操作。

### 存储归属与索引库

正文归创建它的原生后端所有，`mogud` 不存正文、不拼接多端历史：

- `sessions/index.sqlite`（schema v14，`application_id = 0x4d4f4755`，WAL，1 写 + 最多 4 只读连接）仅存三张表：`sessions`（逻辑身份、唯一原生绑定与设置凭证）、`operations`（投递/创建账本、派发时间、尾部栅栏与进行中的创建意图）、`meta`（摘要密钥、列表代次与发现根指纹）。别名不落库：同类型、同原生存储的已启用实例均可冷读，写入只走归属实例。
- 拒绝损坏、应用标识不符或版本不受支持的索引。v1–v13 旧索引先做一致备份并通过完整性检查后再重建空 v14，随后从原生历史重新发现，不迁移旧账本，见[停写、备份与恢复](configuration.zh-CN.md#停写备份与恢复)。

### 投递账本与崩溃恢复

超时或写者崩溃绝不代表用户输入未送达：

- 派发前 `RegisterOperation` 写入带密钥的 HMAC-SHA256 `request_digest` 用于幂等登记。
- 进入 `send_attempting` 后写者退出或超时，回执落为 `unknown`（或 `accepted` 叠加 `terminal_unknown`），`mogud` 绝不自动重发。
- 解除尾部栅栏只能靠冷读历史对账（Pi 用 `driver.BranchEvidence`，Codex 用 `driver.ReceiptEvidence`），或显式人工确认叠加原生空闲证明。

### 直接发送与原生注入

`session.submit` 是唯一发送入口；daemon 无待发队列，`session.abort` 也不暂存后续输入：

- 空闲时按本次 `routeId`、可选 `thinking` 和 `speed` 启动轮次；运行中仅允许完全匹配 `activeRoute` 与 `activeThinking` 的原生注入（不带 `speed`、不改设置），否则在写入前拒绝。各后端注入行为与不保证命中特定轮次的约束见[路由提交](protocol.zh-CN.md#路由提交)。
- 停止检查期间拒绝新提交；停止前复核写者与目标，写入前复核尝试身份与停止状态。进入 `send_attempting` 后，停止不代表未送达。`pendingOperations` 仅跟踪回执，不用于调度。
- 控制操作（`session.compact`、冷写者打开期的 `session.commands` 与 `session.fork`）不排队：手动压缩仅在活跃、空闲且已发布写者上立即执行（冷会话与未发布草稿直接返回 `unavailable` 且不启动写者），单会话最多一个活跃压缩；并发冲突立即返回 `busy`（`session.fork` 沿用 `unavailable` / `fork_changed` 契约，提示重选轮次）。

### 跨实例交接

逻辑会话永久归属单一实例，`session.submit` 不能改投他处。`internal/daemon/handoff` 与 `internal/daemon/native_handoff.go` 通过只读 `session.handoff` 读取经核验一致的源历史快照，生成受容量限制（默认 `32 KiB`，可配 `handoff.maxBytes`）且自动脱敏的 Markdown 草稿（歧义消息替换为 `[redacted]`），由客户端填入新会话草稿并经用户核对后显式提交。它绝不启动目标写者、不提交 prompt、不修改源会话，详见[交接摘要](protocol.zh-CN.md#交接摘要)。

### 空闲写者回收

写者寿命与客户端订阅解耦：退订不停止运行，订阅也不保活写者。

- 默认空闲 `2h` 可回收；全局空闲写者超 `20` 个时按 FIFO 施压回收（至少满 `minIdleDuration = 1h`）。
- 失败封闭：关闭前复查待答对话框、未结算回执与原生空闲状态（`ConfirmIdle`，Codex 与 Antigravity CLI 额外核查 `BackgroundIdle`）；无法确认空闲即保留写者。

## 本机 MCP 服务（ask_question）

三个原生后端共用 `internal/daemon/backend/questionnaire/form.go` 的问卷状态机；`mogud` 通过[本机 MCP 服务](../internal/daemon/mcp/service.go)按[写者授权](../internal/daemon/mcp.go)为 Pi 与 Codex 提供 `ask_question` 及子会话工具。

### 传输与安全

- **按需回环监听。** 单监听绑定 `127.0.0.1:0`（路径 `/mcp`），首个写者授权时启动，最后一个授权撤销后立即关闭。
- **Streamable HTTP MCP。** 基于 `github.com/modelcontextprotocol/go-sdk/mcp`，支持有状态 `2025-06-18`、`2025-11-25` 及无状态 `2026-07-28`。
- **请求校验与取消。** `Host` 须精确匹配监听地址且禁止 `Origin` 头；每个写者持独立不透明会话 ID 与 32 字节随机 Bearer token（SHA-256 常量时间校验）。连接断开或写者退出/关闭撤销授权时，进行中的工具调用立即取消。

### 子会话归属

- **单层直属关系。** 创建时把直属归属（`delegatedBy`）与分叉来源（`parentLogicalId`）分开记录。daemon 按写者授权确定调用方，按持久归属校验角色与目标，不信任工具参数自报身份；只允许一层、不允许脱离。派发与回传复用现有会话、路由与投递账本，不新增公开 RPC 或队列；结果摘要用键控摘要匹配原生历史，不把回复正文写入索引。
- **列表、汇总与整组删除。** 普通 `sessions.list` 在分页前排除直属子会话（仅父会话已被永久删除的旧记录除外；归档或未在当前页不算删除）。客户端用 `sessions.live` 在父行聚合子任务状态，摘要按 `delegatedBy` 分页读取已发布条目与已知派发终态，不打开子会话或读原生历史。创建中会话仍参与归属与删除预检；永久删除父会话须按[删除协议](protocol.zh-CN.md#改名删除与隐藏)先预检再整组确认。
- **重放过滤与证据。** 过滤仅影响展示，不改投递与原生历史。重放隐藏内部回报须核实原生用户条目游标：Pi 关联首条提交或已确认插入槽位与完整回显，再在已核实历史区间核对唯一原生时间戳（自动重试同），绝不按正文、条数或位置推断；写者获准的精确工具名只作用于该写者输出；`meta` 按逻辑会话存原生标识不存正文，冷读只查当前投影中的 ID。停止恢复输入与生成交接草稿跳过已确认内部回报；分叉仅向核实复制的原生用户条目传递标记；证据缺失或冲突时保留原文。
- **配置快照。** [子会话设置](protocol.zh-CN.md#子会话设置)只管理 `delegates`。写盘后发布新快照，每个写者启动时固定一份用于 `create_subagent` 参数说明与后续调用；编辑或删除配置不影响已运行写者。

### 问卷契约与处理泵

共享 `questionnaire.Form` 负责答题、切页、校验与确认；MCP 工具 [`ask_question`](../internal/daemon/mcp/question.go) 经 [`Inbox`](../internal/daemon/backend/questionnaire/questions.go) 打开问卷。原生后端可额外提供选项说明、禁自由输入或允许跳题，这些[问卷快照](protocol.zh-CN.md#5-回答对话框)字段不是 MCP 入参。

| 维度 | 契约 |
| --- | --- |
| MCP 题目 | `questions` 含 1–16 题；每题仅接受必填 `question`（≤ 4 KiB）及可选 `label`（≤ 128 B）、`options`（1–16 项，每项 ≤ 1 KiB）、`multiSelect`。选项仅为建议，始终允许自由输入；单选返回字符串，多选返回 1–64 个字符串。 |
| 大小与并发 | 单条清洗答案 ≤ 8 KiB；规范紧凑 JSON 的 UTF-8 字节数：入参 ≤ 16 KiB，清洗响应 ≤ 64 KiB。同会话拒绝并发 `ask_question`。 |
| 超时与保活 | MCP 问卷无内置人工超时，带 `progressToken` 时每 20s 推 `notifications/progress`；Codex 原生请求沿用 5 分钟超时与 `serverRequest/resolved` 撤回。 |
| 确认与隐私 | 单题答完直接提交（校验失败原地提示 `problem`）；多题以内部 `"Review answers"` 确认收尾。答案绝不发往通知插件；会话信任、目录信任与 `trustAll` 绝不代答普通问卷。 |

### 各后端问卷接入方式

| 后端 | 代码入口 | 接入通道与核心约束 |
| --- | --- | --- |
| Pi | `internal/daemon/backend/pi/`（`mcp.go`、`mcp.mjs`） | 经 `--extension` 注入临时 `mogu.js` 与 `0600` `connection.json`（按工具名过滤，如 `mcp__mogu__ask_question`；无可用工具或设 `--no-mcp` 时跳过）；注册隐藏服务 `"mogu"` 直接暴露获准工具，`ask_question` 经 `questionnaire.Inbox` + `questionnaire.Form` 弹出，无需额外审批。 |
| Codex | `internal/daemon/backend/codex/`（`questions.go`、`dialogs.go`、`mcp.go`、`mcp_approval.go`） | **原生问卷：** 未禁用 `request_user_input` 时，在 `thread/start`/`thread/resume` 的写者级 `config` 启用 `features.default_mode_request_user_input = true`，将 `item/tool/requestUserInput`（1–16 题，拒 `isSecret: true`）映射到 `questionnaire.Form` 并按原问题 ID 回填 `answers`。<br>**本机 MCP：** 按写者经 `config.mcp_servers` 注入临时随机服务名 `"mogu_<rand>"`（`tool_timeout_sec: 86400`），用 `_meta`（`threadId`、`turn_id`、`callId`）与参数深度匹配关联 `mcpCall`，将 `mcpServer/elicitation/request` 转为一次性 5 分钟确认框（`CanApproveOnce: false`，回复省略 `_meta` 防持久化授权）。 |
| Antigravity CLI | `internal/daemon/backend/agy/elicitation.go` | 固定发 `mcpServers: []` 且绝不调用 `OpenRequest.IssueMCP`（见 [MCP 验收条件](testing.zh-CN.md#遗留问题与验收条件)）。ACP `initialize` 仅声明 `clientCapabilities.elicitation.form: {}`（不声明 `url`），将 `elicitation/create`（`mode: "form"`，支持单/多选、文本、布尔与可选/默认值）经 `questionnaire.Form` 转为通用问卷并按 Schema 回传 `accept` / `decline` / `cancel`；URL 模式、密码字段或复杂嵌套 Schema 直接返回 `-32602`。 |

## 插件、工具视图与 Worker

受控求值停留在 `mogud`，终端（TUI）与 Web 保持纯声明式渲染；开发与配置见[插件](plugins.zh-CN.md)、[工具视图](tool-views.zh-CN.md)与[通知](notifications.zh-CN.md)。

- **受限 Lua 宿主。** 插件运行在 `mogud` 的 Lua 5.1（`gopher-lua`）沙箱中，须在 `mogud.json` 显式启用；开放受限标准库，单次操作限时 100ms，配置与状态文件严格 `0600`。插件只产出语义内容块（详情面板/命令面板、侧栏、会话摘要），布局、焦点与键盘导航归客户端。
- **预编译声明式工具视图。** `internal/daemon/toolview` 在 `onLoad` 一次性编译为静态匹配与投影规则，实时轮次与冷读历史均在 Go 侧求值，渲染期绝不回调 Lua。提供者选择先于条件求值（已启用插件声明同后端和工具时，即使条件未命中也覆盖内置 `@host` 卡片）；客户端始终保留查看原始入参与输出的入口。
- **Worker 拆分。** 原生 Codex 协作调用使用唯一内置 `@host` 模板（[`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)）；Pi Worker 无内置视图，启用可选插件 [`examples/plugins/worker.lua`](../examples/plugins/worker.lua) 即获得批次卡片、按需详情页与用量投影。
