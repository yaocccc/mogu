# Mogu 架构

[English](architecture.md) · [文档导航](../README.zh-CN.md#文档) · [贡献指南](../CONTRIBUTING.zh-CN.md) · [后端接入](backends.zh-CN.md) · [协议](protocol.zh-CN.md)

本文说明 Mogu 的运行拓扑、受测试守护的依赖边界、会话与投递不变量、本机 MCP 服务以及插件与工具视图的职责拆分。重点记录架构契约和易误解的边界行为，不重复代码本身已表达的实现细节。

## 系统拓扑

每个状态目录只允许运行一个由人工或 systemd 启动的 `mogud` 进程，通过 `daemon.lock` 互斥；客户端绝不拉起或托管 daemon。

```text
+--------------------+   +--------------------+   +--------------------+
|  mogu (Go TUI)     |   |  web/ (Vue 3 SPA)  |   |  第三方客户端      |
+---------+----------+   +---------+----------+   +---------+----------+
          | Unix socket (0600)     | TCP /ws (Noise NNpsk0) |
          | daemon.sock            | + /pair (设备配对认证)  |
          | mogu.rpc.v13           | mogu.noise.v1,         |
          |                        | mogu.rpc.v13           |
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

- **纯协议客户端。** `mogu`（Bubble Tea TUI）、`web/`（Vue 3 SPA）和第三方客户端仅通过公开的 WebSocket JSON RPC v13 协议（`internal/proto`）与 `mogud` 通信，不直接访问 daemon 主机文件、不启动后端，也不依赖私有通道。
- **宿主安全与进程回收。** 状态目录权限为 `0700`，`daemon.json`、`token` 与 `paired-devices.json` 为 `0600`，凭据与认证哈希绝不进入日志或错误文本。在 Linux 上，每个 Pi 会话写者拥有独立的 child subreaper（通过 `/proc/self/exe` 启动），确保脱离进程组的子工具全部回收后才允许写者交接；无会话探测则直接执行。
- **同级后端设计。** Pi、原生 Codex App Server 与 Antigravity CLI（`agy acp`）在 `internal/daemon/backend` 中地位平等，Fake 后端仅用于测试。daemon 核心与客户端只依据能力声明判断支持范围，不按后端或模型提供方身份分支。

### 传输方式与状态归属

| 传输方式 | 端点与子协议 | 认证与安全不变量 |
| --- | --- | --- |
| 本机 Unix socket | `daemon.sock`（`0600`）、`mogu.rpc.v13` | 本机 TUI 使用主 token 认证，无需配对。 |
| 远程 / 浏览器 TCP | `/ws`（`mogu.noise.v1`、`mogu.rpc.v13`） | Noise `NNpsk0` 加密搭配已配对设备凭据（`AuthVersion = 2`，经 `/pair` 配对）。绝不回退明文，客户端也不会因未认证的 `4401` 关闭而删除凭据。详见[传输加密](protocol.zh-CN.md#传输加密)。 |

| 归属方 | 状态与职责 |
| --- | --- |
| `mogud` | 原生 agent 进程、项目登记、SQLite 会话索引（`sessions/index.sqlite`）、操作回执与尾部栅栏、Lua 插件及插件状态、后端工具禁用项、套餐额度开关与共享历史快照。 |
| 客户端（`mogu`、`web/`） | 打开的标签、未发送草稿、滚动与折叠位置、主题、模型/思考/速度偏好、活跃视图缓存，以及侧栏与详情面板（Inspector）的本地布局。 |

## 模块与依赖边界

依赖方向与后端中立性由 `internal/archtest/`（[`deps_test.go`](../internal/archtest/deps_test.go)、[`backend_test.go`](../internal/archtest/backend_test.go)、[`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go)）以及 [`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts) 中的自动化测试强制校验。

| 层级 / 规则 | 强制契约 |
| --- | --- |
| 共享契约 | `internal/view` 零模块依赖；`internal/proto` 只导入 `internal/view`；`internal/secure/...` 只导入 `internal/proto` 和 `internal/view`；`internal/endpoint` 只导入 `internal/proto`、`internal/view` 和 `internal/statefile`。 |
| 叶子工具包 | `internal/filematch`、`internal/maputil`、`internal/statefile`、`internal/version`、`internal/require`、`internal/tui/threads`、`internal/daemon/handoff`、`internal/daemon/plugin/...`、`internal/daemon/mcp/...`、`internal/daemon/backend/activity`、`internal/daemon/backend/fsutil`、`internal/daemon/backend/procutil`、`internal/daemon/backend/tooldefs`、`internal/daemon/driver/contextdata` 以及 `examples/...` 均零模块依赖。仅有的白名单例外：`internal/daemon/quota` -> `internal/statefile`；`internal/daemon/toolview` -> `internal/view`、`internal/daemon/backend/tooldefs`；`internal/daemon/backend/pi/native` -> `internal/daemon/driver/contextdata`；`internal/daemon/backend/stdiorpc` -> `internal/daemon/backend/procutil`。 |
| daemon / 客户端隔离 | `cmd/mogud` 与 `internal/daemon/...` 禁止导入 `internal/client`、`internal/tui` 或 Bubble Tea。`cmd/mogu`、`internal/tui/...` 与 `internal/client` 禁止导入 `internal/daemon`；`internal/client` 同时排除 `internal/tui` 与 Bubble Tea，便于非 Go 客户端镜像其结构。 |
| 单一归属依赖 | `modernc.org/sqlite` 的直接导入仅限 `internal/daemon/catalog` 与只读的 `internal/daemon/backend/agy/store` 适配包（其自身不得依赖 `catalog`、`execution`、`backend/pi`、`backend/codex` 或 `plugin`；传递依赖仅限 `internal/daemon/catalog/...`、`internal/daemon/backend/agy/...`、`internal/daemon/backend`、`internal/daemon` 与 `cmd/mogud`；其余后端、`driver`、`execution`、`handoff`、`plugin` 及客户端继续禁止）。`gopher-lua` 仅限 `internal/daemon/plugin/...`，且只有 `internal/daemon` 可导入 `internal/daemon/plugin/...`。`github.com/modelcontextprotocol/go-sdk` 的直接导入仅限 `internal/daemon/mcp/...`。生产包禁止导入测试辅助包（`internal/require`、`internal/secure/securetest`）。 |
| 中立 daemon 核心 | `internal/daemon/driver`、`internal/daemon/execution` 与 `internal/daemon/catalog` 不得（含传递依赖）导入 `backend` 或 `session`，并由 AST 检查禁止在中立包中拼装原始 `"type"` 键的 map 线格式信封。 |
| 后端与提供方隔离 | 后端目录外的 Go 文件不得导入 `internal/daemon/backend/<subpkg>`，仅 `tooldefs` 和 `backend_boundary_test.go` 中 `fixtureImports` 明确列出的测试导入例外。后端目录外的生产 Go 代码和全部 Web 生产源码不得硬编码后端标识或模型提供方名称。后端标识从 `internal/daemon/backend/*.go` 的注册文件名提取。 |

校验方式：

- `deps_test.go` 遍历整个模块的 `go list -deps` 传递依赖闭包。
- `backend_test.go` 与 `backend_boundary_test.go` 直接解析 Go 源码 AST（覆盖未跟踪文件与非当前构建标签）。
- `backend-boundary.test.ts` 解析全部生产 Web 源码中的未编译 Vue SFC、HTML、SVG、CSS、JSON 与 TypeScript/JavaScript AST。

新增包时同步核对 `internal/archtest`。

### 1.0 前演进策略

1.0 之前不保留旧存储格式、旧协议兼容回退或原地迁移代码：

- 不兼容的协议变更直接提升 `proto.Version` 并在握手阶段拒绝版本不符的连接；同一版本内，接收方忽略未知字段和事件。
- 无论怎么演进都必须守住三条底线：保持读取 Pi、Codex 与 Antigravity CLI 原生历史文件、保留投递账本、在任何破坏性索引重建前先做原子备份。

## 会话模型与投递账本

### 三种生命周期：逻辑会话、句柄与写者

Mogu 将三种寿命不同的对象严格拆开：

- **逻辑会话（`logicalId`）。** 索引库中的持久身份，跨重启与重连标识同一段对话谱系。每个逻辑会话至多关联一个可选原生引用（`catalog.NativeRef`，存放在同一行 `sessions` 中，由其 `CHECK` 与 `UNIQUE(native_key)` 约束强制）；草稿尚未提交前可以暂时没有原生引用，多个配置实例别名也不会产生多个原生会话。
- **句柄（`session`）。** 面向客户端的临时绑定，承接 RPC 与事件订阅；句柄寿命可长于写者，在下次写入时重新挂载写者。运行时查找索引（[`handle_registry.go`](../internal/daemon/handle_registry.go) 管理的 `handles`、`byLogical`、`files`）与展示投影（`live`、`listed`）严格分离；未发布的私有草稿保持在 `byLogical` 之外，仅通过 `recoveryHandle` 或 `files` 参与恢复与冲突保护。
- **原生写者（`execution.Session`）。** 附带单调递增 `bindingEpoch`（绑定代次）的活跃后端进程。同一 daemon 内每个原生会话最多一个写者，冷读绝不启动或恢复写者。Mogu 只假定单 daemon，不加跨进程会话锁。

执行与结算相互独立。轮次结束后回执可能尚未写入，回执已写入也不能证明写者空闲。后端查询在会话 actor 外执行，结果返回时核对客户端代次和事件序号，丢弃过期结果。迟到的回执只归原操作。

### 存储归属与索引库

会话正文归创建它的原生后端所有，`mogud` 不把正文写入自有数据库，也不拼接多端历史：

- `sessions/index.sqlite`（schema v14，`application_id = 0x4d4f4755`，WAL 模式，1 个写连接加最多 4 个只读连接）仅存会话身份、元数据、操作回执与尾部栅栏，共三张表：`sessions`（逻辑会话、其唯一原生绑定与设置凭证）、`operations`（投递与创建账本，含派发时间、尾部栅栏和进行中的创建意图）、`meta`（摘要密钥、列表代次与发现根目录指纹）。别名不落库：同类型、同原生存储的已启用实例均可读取该会话，写入仍只走记录的归属实例。
- 拒绝损坏、应用标识不符或版本不受支持的索引。旧版索引（v1–v13）先做一致备份，通过完整性检查后才重建空的 v14 索引。后续从原生历史重新发现会话，不迁移旧账本，详见[停写、备份与恢复](configuration.zh-CN.md#停写备份与恢复)。

### 投递账本与崩溃恢复

超时或写者崩溃绝不代表用户输入没有送达：

- 派发前，`RegisterOperation` 写入带密钥的 HMAC-SHA256 `request_digest` 用于幂等登记。
- 进入 `send_attempting` 后若写者退出或超时，回执会落为 `unknown`（或 `accepted` 叠加 `terminal_unknown`）。
- 解除尾部围栏只能依赖冷读历史核对（Pi 使用 `driver.BranchEvidence`，Codex 使用 `driver.ReceiptEvidence`），或显式人工确认叠加原生空闲证明。`mogud` 绝不自动重发结果不明的输入。

### 直接发送与原生注入

`session.submit` 只有一种发送方式。daemon 不维护等待派发的队列，`session.abort` 也不会把输入留到以后发送。

- 空闲时，按本次请求的 `routeId`、可选 `thinking` 和 `speed` 启动轮次。运行中只允许匹配 `activeRoute` 和 `activeThinking` 的原生注入，不带速度也不改设置。不匹配或忙且无法注入时，在写入前拒绝。
- Codex 通过 `turn/steer` 携带 `expectedTurnId`；Pi 使用 `streamingBehavior: 'steer'`，原生 `queued` 应答表示后端接收，不是 Mogu 队列；agy 在同一会话再发 `session/prompt`，两次 RPC 分别返回结果。不能普遍保证输入命中特定轮次。
- 停止检查期间拒绝新提交。执行停止前复核写者和目标，写入前复核尝试身份和停止状态。进入 `send_attempting` 后，停止不代表未送达。
- `pendingOperations` 跟踪回执，不用于调度。投递不明时用原 `operationId` 查询，绝不自动重发。
- 控制操作（如 `session.compact`、冷写者打开阶段的 `session.commands` 与 `session.fork`）不形成等待队列：手动压缩仅在现有活跃、空闲且已发布的写者上立即执行（冷会话与未发布草稿直接返回 `unavailable` 且不启动写者），单会话同时最多只允许一个活跃压缩操作，重复或不兼容的并发控制请求一律立即返回 `busy`（`session.fork` 作为例外沿用 `unavailable` / `fork_changed` 错误契约，提示调用方在压缩或写者打开完成后重新选择轮次）。

### 跨实例交接

逻辑会话永久归属单一后端实例，`session.submit` 不能改投其他实例。`internal/daemon/handoff` 与 `internal/daemon/native_handoff.go` 通过只读 `session.handoff` 准备交接草稿：

- 准备交接仅读取源会话经核验一致的历史快照，向客户端返回长度受限且经净化的 Markdown 草稿（默认 `32 KiB`，可通过 `handoff.maxBytes` 配置），由客户端填入「新会话」草稿（已有未发送草稿时提醒确认取消或覆盖）待用户核对后显式提交。
- `session.handoff` 绝不启动目标写者、不提交 prompt，也不修改源会话。自动脱敏凭据并将存在歧义的消息替换为 `[redacted]`。详见[交接摘要](protocol.zh-CN.md#交接摘要)。

### 空闲写者回收

写者寿命与客户端订阅完全解耦：退订不会停止正在执行的轮次，保持订阅也不会保活空闲写者。

- 写者默认在空闲 `2h` 后进入可回收状态；当空闲写者数量超过 `20` 个时按 FIFO 提前施压回收（至少满足 `minIdleDuration = 1h`）。
- 回收采用失败封闭策略：关闭写者前复查待答对话框、未结算回执以及原生空闲状态（`ConfirmIdle`，Codex 与 Antigravity CLI 额外核查 `BackgroundIdle`）；只要无法确认空闲，就保留写者。

## 本机 MCP 服务（ask_question）

三个原生后端共用 `internal/daemon/backend/questionnaire/form.go` 中的问卷状态机。`mogud` 通过[本机 MCP 服务](../internal/daemon/mcp/service.go)按[写者授权](../internal/daemon/mcp.go)为 Pi 和 Codex 提供 `ask_question` 与子会话工具。

### 传输与安全

- **按需启停的回环监听。** 单一 HTTP 监听绑定在 `127.0.0.1:0`、路径为 `/mcp`；在首个写者获得授权时启动，在最后一个授权撤销后关闭。
- **Streamable HTTP MCP。** 基于 `github.com/modelcontextprotocol/go-sdk/mcp` 实现，支持有状态的 `2025-06-18`、`2025-11-25` 以及无状态的 `2026-07-28`。
- **严格请求校验。** 请求的 `Host` 必须严格匹配监听地址，且不得携带 `Origin` 头。每个获得授权的写者拥有独立的不透明会话 ID 与 32 字节随机 Bearer token，采用 SHA-256 常量时间比对校验。
- **即时取消。** 一旦 HTTP 连接断开，或写者退出/关闭导致授权撤销，进行中的工具调用会立即取消。

### 子会话归属

创建时把直属关系（`delegatedBy`）与分叉来源（`parentLogicalId`）分开记录。daemon 按写者授权确定调用方，按持久归属校验角色和目标，不信任工具参数声明的身份。只允许一层父子关系，不允许脱离。派发与回传复用现有会话、路由和投递账本，不新增公开 RPC 或任务队列。账本区分父会话派发与用户输入；结果摘要通过键控摘要匹配原生历史，不把回复正文写入索引。

普通 `sessions.list` 查询在分页前排除直属子会话，只有索引明确记录父会话已永久删除时才例外。父会话归档或不在当前页均不算删除。客户端用 `sessions.live` 聚合父行的子任务状态，摘要按 `delegatedBy` 分页读取已发布的目录条目和已知派发终态，无需打开子会话或读取原生历史。创建中的会话仍参与归属检查和删除预检。父会话永久删除时必须确认整组，按[删除协议](protocol.zh-CN.md#改名删除与隐藏)先检查再执行。

过滤只影响展示，不改变投递或原生历史。内部派发可以确定回报来源，重放时隐藏它还须核实原生用户条目的游标。Pi 先关联首条提交或已确认的插入槽位与完整回显，再在已核实的历史区间内核对唯一的原生时间戳，自动重试也一样。不靠正文、条数或位置推断归属。写者获准的精确工具名只适用于该写者的输出。`meta` 按逻辑会话保存原生标识，不存正文。冷读只查询当前投影中的 ID。

停止后恢复输入和生成交接草稿时跳过已确认的内部回报。分叉仅向核实复制的原生用户条目传递标记。证据缺失或冲突时保留原文。

[子会话设置](protocol.zh-CN.md#子会话设置)只管理 `delegates`。写盘成功后 daemon 发布新快照；每个写者启动时固定一份，用于生成 `create_subagent` 的参数说明和处理后续调用。编辑或删除配置不会改变已授权写者的派发目标。

### 问卷契约与处理泵

共享的 `questionnaire.Form` 处理答题、切页、校验与确认。MCP 工具 [`ask_question`](../internal/daemon/mcp/question.go) 通过 [`Inbox`](../internal/daemon/backend/questionnaire/questions.go) 打开问卷。原生后端可以提供选项说明、限制自由输入或允许跳题；这些[问卷快照](protocol.zh-CN.md#5-回答对话框)字段不是 MCP 工具入参。

| 维度 | 契约 |
| --- | --- |
| MCP 题目 | `questions` 包含 1–16 题。每题只接受必填的 `question`（≤ 4 KiB）与可选的 `label`（≤ 128 B）、`options`（1–16 项，每项 ≤ 1 KiB）、`multiSelect`。选项仅为建议，始终允许自由输入。单选返回字符串，多选返回 1–64 个字符串。 |
| MCP 大小与并发 | 每条答案清洗后 ≤ 8 KiB。按规范化紧凑 JSON 的 UTF-8 字节数计算，完整入参 ≤ 16 KiB，清洗后完整响应 ≤ 64 KiB。同一会话拒绝并发 `ask_question` 调用。 |
| 超时与保活 | MCP 问卷等待人工回答无内置超时，只要调用方携带 `progressToken` 每 20s 推送一次 `notifications/progress`；Codex 原生请求沿用 5 分钟超时与 `serverRequest/resolved` 撤回。 |
| 确认与隐私 | 单题问卷回答后直接提交（校验失败原地提示 `problem`）；多题问卷以内部的 `"Review answers"` 确认步骤收尾；问卷答案绝不发往通知插件，会话信任、目录信任与 `trustAll` 绝不代答普通问卷。 |

### 各后端问卷接入方式

- **Pi**（`internal/daemon/backend/pi/mcp.go`、`internal/daemon/backend/pi/mcp.mjs`）：
  - 通过 `--extension` 注入临时的 `mogu.js` 扩展与 `0600` 权限的 `connection.json`（按工具名分别过滤，如 `mcp__mogu__ask_question`；没有可用工具或设置了 `--no-mcp` 时跳过）。
  - 注册隐藏服务 `"mogu"` 并直接暴露获准工具；调用 `ask_question` 时经 `questionnaire.Inbox` 与 `questionnaire.Form` 直接弹出问卷，无需额外审批。
- **Codex**（`internal/daemon/backend/codex/questions.go`、`internal/daemon/backend/codex/dialogs.go`、`internal/daemon/backend/codex/mcp.go`、`internal/daemon/backend/codex/mcp_approval.go`）：
  - **原生问卷：** 只要实例未在后端工具设置中禁用 `request_user_input`，即在 `thread/start` 与 `thread/resume` 时通过写者级 `config` 启用 `features.default_mode_request_user_input = true`，将原生 `item/tool/requestUserInput`（支持 1–16 题、阻塞或非阻塞模式、选项说明与自由输入；严格拒绝 `isSecret: true`）转换为共享 `questionnaire.Form` 通用问卷，并将答案按原始问题 ID 编码回原生 `answers` 结构。
  - **本机 MCP 注入：** 保留按写者通过 `config.mcp_servers` 注入临时随机服务名 `"mogu_<rand>"`（`tool_timeout_sec: 86400`），通过 `_meta`（`threadId`、`turn_id`、`callId`）与参数深度匹配关联活跃 `mcpCall`，并将 `mcpServer/elicitation/request` 转为一次性 5 分钟确认框（`CanApproveOnce: false`，审批信任不自动放行，回复省略 `_meta` 避免持久化永久授权）。
- **Antigravity CLI**（`internal/daemon/backend/agy/elicitation.go`）：
  - 固定发送 `mcpServers: []` 且绝不调用 `OpenRequest.IssueMCP`。参见 [MCP 验收条件](testing.zh-CN.md#遗留问题与验收条件)。
  - 在 ACP `initialize` 声明 `clientCapabilities.elicitation.form: {}`（不声明 `url`），将原生 `elicitation/create`（`mode: "form"`，支持单选、多选、文本、布尔与可选/默认值）经共享 `questionnaire.Form` 转为通用问卷并按原始 Schema 类型回传 `accept` / `decline` / `cancel`；不支持的 URL 模式、密码字段或复杂嵌套 Schema 直接返回 `-32602`。

## 插件、工具视图与 Worker

扩展体系让受控求值停留在 `mogud` 侧、让 TUI 与 Web 保持纯声明式渲染。编写指南见 [Lua 插件](plugins.zh-CN.md)、[工具视图](tool-views.zh-CN.md) 与 [通知](notifications.zh-CN.md)。

- **受限 Lua 宿主。** 插件在 `mogud` 内的 Lua 5.1（`gopher-lua`）沙箱中运行，须在 `mogud.json` 中显式启用；仅开放受限标准库，单次操作限时 100ms，配置与状态文件严格限定为 `0600` 属主权限。插件只产出语义内容块（详情面板（Inspector）/命令面板页面、侧栏条目、会话摘要），布局、焦点与键盘导航归客户端所有。
- **预编译声明式工具视图。** `internal/daemon/toolview` 在 `onLoad` 阶段将声明一次性编译为静态匹配与投影规则，读取实时轮次或冷读历史时全部在 Go 侧求值，渲染期间绝不回调 Lua。提供者选择先于条件求值（已启用插件声明同一后端和工具时，即使条件未命中也会覆盖内置 `@host` 卡片），且客户端始终保留独立查看原始工具入参与输出的能力。
- **Worker 拆分。** 原生 Codex 协作调用使用唯一的内置 `@host` 模板（[`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)）。Pi Worker 没有内置视图，启用可选的声明式插件 [`examples/plugins/worker.lua`](../examples/plugins/worker.lua) 后即可获得批次卡片、按需加载的任务详情页与用量投影。
