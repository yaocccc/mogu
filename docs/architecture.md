# Mogu 架构 / Architecture

## 简体中文

[English](#english) · [文档](../README.md#文档) · [后端接入](backends.md) · [协议](protocol.md)

### 系统拓扑

`mogud` 管进程、会话身份和投递回执。`mogu`、Web 和第三方客户端只走[公开协议](protocol.md)，不启动服务或后端，不直接读主机文件。

```text
mogu (TUI) ─── daemon.sock 或 TCP ──┐
Web / 第三方 ── TCP /ws、/pair ─────┤
                                   mogud
              ┌─────────────────────┼──────────────────────┐
          会话索引与账本        后端适配器             Lua / 工具视图
          SQLite + WAL        Pi / Codex / agy            本机 MCP
```

- 用户或 systemd 启动 `cmd/mogud`。每个[状态目录](configuration.md#状态目录与安全)只运行一个服务（`daemon.lock`）。目录 `0700`，`daemon.json`、`token`、`paired-devices.json` 用 `0600`。凭据与认证哈希不进日志或错误。
- Pi RPC、Codex App Server、Antigravity CLI（`agy acp`）同级。服务核心和客户端只看能力，不判断后端或模型提供方；假后端仅用于测试。
- Linux 的 Pi 写者由 `/proc/self/exe` 启动的独立 subreaper 管理，交接前先回收脱离的工具子进程。无会话探测直接运行。

#### 传输方式与状态归属

| 通道 | 约定 |
| --- | --- |
| 同账号终端 | `daemon.sock`（`0600`）上的 `/ws`：`mogu.rpc.v17`，本机私有凭据 |
| TCP `/ws` | `mogu.noise.v1` + `mogu.rpc.v17`，Noise `NNpsk0`，`AuthVersion = 3`。配对设备或受信内嵌 Web 的临时凭据；拒绝本机主 token |
| TCP `/pair` | `mogu.noise.v1`，PIN + 双端核对 6 位校验码，主机批准后才发设备凭据 |
| 服务端 | `sessions/index.sqlite` 只记身份、投影和 `operationId` 账本。正文、历史、工具原始数据和账号凭据归原生后端 |
| 客户端 | 标签、草稿、主题、选模、思考偏好和展示状态；各自保存设备凭据 |

TCP 不回退明文，不因未认证的 `4401` 删凭据。见[传输加密](protocol.md#传输加密)和[配对](configuration.md#配对与远程访问)。

### 模块与依赖边界

新增包或依赖先查 [`internal/archtest/`](../internal/archtest/)：

- [`deps_test.go`](../internal/archtest/deps_test.go) 检查 `go list -deps` 传递闭包。下表省略 `internal/`。
- [`backend_test.go`](../internal/archtest/backend_test.go) 和 [`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go) 检查 Go AST（含未跟踪文件和其他构建标签）；[Web 守卫](../web/tests/backend-boundary.test.ts) 检查生产资源和 TS/JS AST。

| 区域 | 允许的模块内依赖 |
| --- | --- |
| `view`、`proto` | `view` 无依赖；`proto` 只用 `view`。`secure/...` 可用两者，`endpoint` 另可用 `statefile` |
| `filematch`、`maputil`、`statefile`、`version`、`require`、`tui/threads`、`examples/...` | 无 |
| `daemon/{handoff,preview,worktree}`、`daemon/plugin/...`、`daemon/mcp/...`、`daemon/backend/{activity,fsutil,procutil,tooldefs}`、`daemon/driver/contextdata` | 无 |
| `daemon/quota`、`daemon/toolview`、`daemon/transcript` | 分别为 `statefile`；`view` 和 `daemon/backend/tooldefs`；仅 `view` |
| `daemon/backend/pi/native`、`daemon/backend/stdiorpc` | 分别为 `daemon/driver/contextdata` 和 `daemon/backend/procutil` |
| [`tui/sidebar`](../internal/tui/sidebar/) | 只用 `proto`、`view`，禁 Bubble Tea 和 Lip Gloss。负责排序、项目归属、活动与已匹配行合并；选择、匹配、分页和操作留在上层。[Web](../web/src/features/sidebar/projection.ts) 按主机内 `liveIndex` 排序，不按首轮时间回退 |

- **服务与客户端：** `cmd/mogud`、`daemon/...` 不引入 `client`、`tui` 或 Bubble Tea；`cmd/mogu`、`tui/...`、`client` 不引入 `daemon`。`client` 也不用 `tui` 或 Bubble Tea。
- **第三方库：** `modernc.org/sqlite` 仅由 `daemon/catalog` 和只读 `daemon/backend/agy/store` 直接引入；闭包限 `daemon/catalog/...`、`daemon/backend/agy/...`、`daemon/backend`、`daemon`、`cmd/mogud`。`gopher-lua` 限插件包且仅 `daemon` 可桥接；只有 MCP 包直接导入 `github.com/modelcontextprotocol/go-sdk`。生产禁用 `require`、`secure/securetest`、`daemon/driver/drivertest`。
- **中立核心：** `driver`、`execution`、`catalog` 不依赖 `backend`、`session` 或 `proto`，不拼含原生 `"type"` 的信封。`execution` 与 `catalog` 互不依赖，`driver` 不依赖二者。服务根包、执行与索引只用具名能力接口。
- **后端：** 生产 Go（适配层外）与 Web 不硬编码后端或提供方名。后端名取自 `internal/daemon/backend/*.go`。外部不导入 `internal/daemon/backend/<subpkg>`，仅 `tooldefs` 和测试 `fixtureImports` 例外。只有 `backend/<kind>.go` 装配对应适配器；不能经辅助包访问其他适配器。`backend` 不依赖 `catalog`、`execution`、`handoff`、`plugin`、`preview`、`toolview`、`transcript`、`worktree`。
- **服务根包：** 负责授权、并发、受限 Git 进程、预览复检、删除围栏、协议转换，以及工具视图选择、分页、订阅和异步加载。文件校验、工作树成员与身份验证、展示预算分别在 [preview](../internal/daemon/preview/)、[worktree](../internal/daemon/worktree/)、[transcript](../internal/daemon/transcript/)。

#### 1.0 前演进策略

不维护旧格式迁移、协议降级、兼容别名或双写。破坏性协议变更提升 `proto.Version`，同步更新客户端；同版本忽略未知字段和事件。保留原生历史读取和防重账本。破坏性存储变更先[一致备份](configuration.md#停写备份与恢复)，损坏或未知格式拒绝启动。

### 会话模型与投递账本

入口在 `internal/daemon/`：`catalog/` 管持久身份和回执，`execution/` 管运行与投递，`handoff/` 生成交接草稿。

#### 三种生命周期：逻辑会话、句柄与写者

| 对象 | 身份与边界 |
| --- | --- |
| 逻辑会话 | `logicalId` 跨重启和重连不变。`sessions` 行最多绑定一个 `catalog.NativeRef`（`CHECK`、`UNIQUE(native_key)`）。未发布草稿可暂缺引用，别名不产生额外会话 |
| 句柄 `session` | 临时 RPC / 订阅绑定，可比写者长寿。查找索引（[`handles`、`byLogical`、`files`](../internal/daemon/handle_registry.go)）与展示（`live`、`listed`）分开。私有草稿不进 `byLogical`，仅靠 `recoveryHandle` 或 `files` 恢复和防冲突 |
| 写者 `execution.Session` | `bindingEpoch` 单调递增。每个原生会话最多一个写者，无跨进程会话锁。冷读不启动写者，退订不停止任务，订阅不保活 |

句柄 actor 独占运行态，`execution.Controller` 管写者槽，`catalog` 存回执。轮次结束、回执落盘、写者空闲互相独立。后端查询在 actor 外执行，返回时复核归属、代次和事件序号。`askActor` 时限包括交接与回复；跳过未开始的过期读取，不回滚已开始的提交。

#### 存储归属与索引库

`sessions/index.sqlite`：WAL，1 写 + 最多 4 读，`application_id = 0x4d4f4755`，schema 14。

- `sessions` 存身份、原生绑定和设置凭证。别名不落库；同类型和存储的已启用实例可冷读，写入只走归属实例。
- `operations` 存投递和创建账本、派发时间、尾部栅栏及创建意图。`meta` 存摘要密钥、列表代次和发现根指纹。
- 拒绝损坏、应用标识不符或未知版本。v1–v13 经一致备份和完整性检查再建空库；重新发现历史不能恢复旧 ID 或回执。

#### 投递账本与崩溃恢复

1. `RegisterOperation` 用 `operationId` 与 HMAC-SHA256 `request_digest` 幂等登记。
2. 仅首次成功写入 `send_attempting` 才能派发；读回该状态不授予写许可。回执写失败只重试落盘，迟到 ACK 不重建已脱离的轮次。
3. 超时或写者退出可能留下 `unknown` 或 `accepted` + `terminal_unknown`。**按原 ID [查回执](protocol.md#路由提交)，不自动重发。**
4. 只靠冷读对账（Pi 的 `driver.BranchEvidence`、Codex 的 `driver.ReceiptEvidence`）或人工确认加原生空闲证明解除尾部栅栏。

#### 直接发送与原生注入

- `session.submit` 是唯一入口。空闲时用 `routeId` 和可选 `thinking`、`speed`；运行中只允许匹配 `activeRoute`、`activeThinking` 的原生注入，不带 `speed`，不改设置。
- 服务无待发队列。`session.abort` 不暂存输入，`pendingOperations` 只跟踪回执。停止检查期间拒绝新提交；停止前复核写者与目标，写前复核尝试与停止状态。`send_attempting` 后停止不代表未送达。
- `session.compact`、冷开期 `session.commands` 与 `session.fork` 不排队。单会话最多一个手动压缩，仅限已发布的活跃空闲写者，否则 `unavailable`，不启动写者。冲突返回 `busy`；分叉用 `unavailable` / `fork_changed` 提示重选。

#### 跨实例交接

[`native_handoff.go`](../internal/daemon/native_handoff.go) 用只读 `session.handoff` 从一致快照生成脱敏 Markdown，歧义消息替换为 `[redacted]`。`handoff.maxBytes` 默认 `32 KiB`。不改源、不换绑、不启动目标或提交。客户端展示[披露信息](protocol.md#交接摘要)，覆盖草稿前确认，由用户核对后显式发送。

#### 空闲写者回收

默认空闲 `2h`，或超过 `20` 个时按 FIFO 回收空闲满 `minIdleDuration = 1h` 的写者。关闭前复查待答、未结算回执与 `ConfirmIdle`（Codex、Antigravity CLI 另查 `BackgroundIdle`）。无法确认空闲就保留。`driver.BindingReleased` 只决定运行槽释放；重复关闭不改变存储裁决，不发布或丢弃未核实草稿。

### 本机 MCP 服务（ask_question）

三个后端共用 [`questionnaire.Form`](../internal/daemon/backend/questionnaire/form.go)。[本机 MCP](../internal/daemon/mcp/service.go) 按[写者授权](../internal/daemon/mcp.go)为 Pi 和 Codex 提供问卷及派发工具。

#### 传输与安全

- 首次授权时监听 `127.0.0.1:0` 的 `/mcp`，最后一次撤权后关闭。`github.com/modelcontextprotocol/go-sdk/mcp` 提供 Streamable HTTP：`2025-06-18`、`2025-11-25` 有状态，`2026-07-28` 无状态。
- 精确校验 `Host`，拒绝 `Origin`。各写者有独立不透明会话 ID 和 32 字节随机 Bearer 凭据（SHA-256 常量时间校验）。断连或写者退出撤权立即取消在途调用。
- Codex MCP 仅一次审批。Antigravity CLI 在[验收前](testing.md#遗留问题与验收条件)不注入 MCP。

#### 子会话归属

`delegatedBy` 记录直属关系，`parentLogicalId` 只记录分叉。只允许一层，不能脱离。按写者授权和持久归属核验角色及目标，不信任自报身份。复用现有路由和账本，不加 RPC 或队列。**子会话只能用 `send_message` 向父会话回报，参数仅 `message`。**

| 父会话操作 | 条件与结果 |
| --- | --- |
| `create_subagent` | [`delegates`](protocol.md#子会话设置) 写盘后发布；每个写者启动时固定快照。移除最后一份配置后重开父会话仍可管理已有子会话，但不能新建。工具说明不扩大授权 |
| `send_message` | 空闲时新派发（`action: dispatch`），运行中只能向自己的主派发追加（`action: steer`）。用户轮次、归属不明或不支持追加时返回 `writer_busy`，不另开轮次。结果看 `state`，追加 ID 只能查账 |
| `list_subagents` | 不分页。可按 `logicalId` 筛选。`includeArchived:true` 包含默认隐藏的已结算空闲归档项（`archived:true`）。`lastDispatch` 仅指主派发；用户输入或围栏仍可能使 `pending:true`。`compact:true` 仅看索引和已发布状态，`model` 为空，无摘要 |
| `interrupt_subagent` | 须匹配主派发 `operationId`。只清空全部可确认为该父会话追加的原生队列，不返回正文。混有用户输入、后续队列或归属不明时返回 `writer_busy`，由用户按原代次和操作 ID 恢复 |
| `archive_subagent` | 提交 `logicalId` 和最近主派发 `operationId`。与打开、恢复串行，在 actor 内查活动，原子核验归属、终态、后续用户输入和围栏。用户追加即使结束也可能使凭证失效。仅设 `hidden`，不启动写者、不删历史或工作树。仅用户恢复后可再派发 |

- **投递不明：** 仅用原 `operationId` 查一次 `list_subagents`。`subagents` 为空，`receipt` 只含本父会话派发或追加的账本状态（含丢弃草稿），无原生回执、路由或思考设置。不启动写者、读历史或解除围栏。`subagent_not_found` 也可能是无权，未查到不代表未送达。禁止轮询或自动重发。
- **摘要：** 脱敏回报最多 8192 字节，截断加 `… [truncated]`。完整列表仅在键控摘要匹配时给出 `lastDispatch.summary`，最多 2048 字节，截断标 `summaryTruncated:true`。均保留完整 UTF-8 字符，索引不存正文。
- **展示：** `sessions.list` 分页前排除直属子会话（父已永久删除的旧记录除外）。`sessions.live` 聚合父行状态。汇总按 `delegatedBy` 分页读已发布条目与已知终态，不打开会话或读原生历史。[整组删除](protocol.md#改名删除与隐藏)先预检再确认，含创建中的子会话。
- **内部回报：** 只过滤展示。Pi 核实首条提交或插入槽位、完整回显及历史区间内唯一原生时间戳（含重试），不按正文、条数或位置猜测。停止前未收到 `HistoryStable` 时，须原写者和已核实前缀不变、后缀无分支才保存匹配游标，不推进历史。工具名授权限该写者；`meta` 按会话存原生 ID，冷读只查当前投影。停止恢复与交接跳过已核实回报，分叉只传递已核实复制条目的标记。证据不足或冲突时保留原文。

#### 问卷契约与处理泵

共享 `questionnaire.Form` 处理答题、切页、校验与确认；MCP 工具 [`ask_question`](../internal/daemon/mcp/question.go) 经 [`Inbox`](../internal/daemon/backend/questionnaire/questions.go) 打开问卷。原生后端可额外提供选项说明、禁自由输入或允许跳题，这些[问卷快照](protocol.md#5-回答对话框)字段不是 MCP 入参。

| 维度 | 契约 |
| --- | --- |
| MCP 题目 | `questions` 含 1–16 题；每题仅接受必填 `question`（≤ 4 KiB）及可选 `label`（≤ 128 B）、`options`（1–16 项，每项 ≤ 1 KiB）、`multiSelect`。选项仅为建议，始终允许自由输入；单选返回字符串，多选返回 1–64 个字符串。 |
| 大小与并发 | 单条清洗答案 ≤ 8 KiB；规范紧凑 JSON 的 UTF-8 字节数：入参 ≤ 16 KiB，清洗响应 ≤ 64 KiB。同会话拒绝并发 `ask_question`。 |
| 超时与保活 | MCP 问卷无内置人工超时，带 `progressToken` 时每 20s 推 `notifications/progress`；Codex 原生请求沿用 5 分钟超时与 `serverRequest/resolved` 撤回。 |
| 确认与隐私 | 单题答完直接提交（校验失败原地提示 `problem`）；多题以内部 `"Review answers"` 确认收尾。答案绝不发往通知插件；会话信任、目录信任与 `trustAll` 绝不代答普通问卷。 |

#### 各后端问卷接入方式

- **Pi**（`mcp.go`、`mcp.mjs`）：用 `--extension` 注入临时 `mogu.js` 与 `0600` 的 `connection.json`。过滤 `mcp__mogu__ask_question` 等工具；全关或 `--no-mcp` 时跳过。隐藏服务 `"mogu"` 只暴露授权工具，问卷无额外审批。
- **Codex 原生**（`questions.go`、`dialogs.go`）：除非禁用 `request_user_input`，`thread/start`、`thread/resume` 在写者 `config` 设 `features.default_mode_request_user_input = true`。`item/tool/requestUserInput` 限 1–16 题，拒绝 `isSecret: true`，按原题 ID 返回 `answers`。
- **Codex MCP**（`mcp.go`、`mcp_approval.go`）：`config.mcp_servers` 注入 `"mogu_<rand>"`（`tool_timeout_sec: 86400`）。用 `_meta` 的 `threadId`、`turn_id`、`callId` 及完整参数匹配 `mcpCall`。`mcpServer/elicitation/request` 仅弹 5 分钟一次性确认（`CanApproveOnce: false`），回复不带 `_meta`，不持久授权。
- **Antigravity CLI**（`elicitation.go`）：`mcpServers: []`，不调用 `OpenRequest.IssueMCP`。ACP `initialize` 仅声明 `clientCapabilities.elicitation.form: {}`。`elicitation/create` 的 `mode: "form"` 支持单选、多选、文本、布尔、可选和默认值，按类型返回 `accept`、`decline`、`cancel`。`url`、密码或复杂嵌套返回 `-32602`。

### 插件、工具视图与 Worker

- [Lua 插件](plugins.md)由 `internal/daemon/plugin/` 管理。`mogud.json` 显式启用，Lua 5.1 沙箱单次限 100ms，配置和状态 `0600`。新 VM 完成 `onLoad` 即可排队，同插件旧 VM 完成 `onUnload` 后再消费。`Manager.Close` 等待 VM 和回调退出。
- [工具视图](tool-views.md)在 `onLoad` 编译，`internal/daemon/toolview/` 用纯 Go 投影，历史和渲染不回调 Lua。先选提供者再判断条件，保留原始输入输出入口。原生 Codex 协作使用 `@host` [`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)，Pi Worker 需[可选插件](../examples/plugins/worker.lua)。

## English

<a id="mogu-architecture"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Backends](backends.md#english) · [Protocol](protocol.md#english)

### System topology

`mogud` manages processes, session identity, and delivery receipts. `mogu`, Web, and third-party clients use only the [public protocol](protocol.md#english). They never launch services or backends or read host files directly.

```text
mogu (TUI) ─────── daemon.sock or TCP ──┐
Web / third party ─ TCP /ws, /pair ─────┤
                                      mogud
               ┌────────────────────────┼──────────────────────┐
         Catalog + ledger         Backend adapters        Lua / tool views
           SQLite + WAL          Pi / Codex / agy             Local MCP
```

- An operator or systemd starts `cmd/mogud`. One service per [state directory](configuration.md#state-directory-and-security), guarded by `daemon.lock`. Directory mode `0700`; `daemon.json`, `token`, and `paired-devices.json` use `0600`. No credentials or auth hashes in logs or errors.
- Pi RPC, Codex App Server, and Antigravity CLI (`agy acp`) are peers. Core and clients check capabilities, not backend or provider names. Fake backends are for tests only.
- On Linux each Pi writer has a separate subreaper launched via `/proc/self/exe`. It reaps detached tool children before handoff. Sessionless probes run directly.

#### Transports and state ownership

| Channel | Contract |
| --- | --- |
| Same-user terminal | `/ws` over `daemon.sock` (`0600`): `mogu.rpc.v17` and a private local credential |
| TCP `/ws` | `mogu.noise.v1` + `mogu.rpc.v17`, Noise `NNpsk0`, `AuthVersion = 3`. Paired device or temporary trusted embedded Web credential, never the local master token |
| TCP `/pair` | `mogu.noise.v1`, PIN and six-digit code comparison on both ends. Issue device credentials only on host approval |
| Service | `sessions/index.sqlite` stores identity, projections, and the `operationId` ledger. The native backend owns history, raw tool data, and account credentials |
| Clients | Labels, drafts, themes, model and thinking preferences, UI state, and device credentials |

Never fall back to plaintext TCP or erase credentials on an unauthenticated `4401`. See [transport encryption](protocol.md#transport-encryption) and [pairing](configuration.md#pairing-and-remote-access).

### Module boundaries

Check [`internal/archtest/`](../internal/archtest/) before adding packages or dependencies:

- [`deps_test.go`](../internal/archtest/deps_test.go) checks transitive `go list -deps` closures. Paths below omit `internal/`.
- [`backend_test.go`](../internal/archtest/backend_test.go) and [`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go) check Go ASTs, including untracked files and other build tags. The [Web guard](../web/tests/backend-boundary.test.ts) checks production assets and TS/JS ASTs.

| Area | Allowed in-module dependencies |
| --- | --- |
| `view` and `proto` | `view` has none; `proto` imports only `view`. `secure/...` can use both; `endpoint` can also use `statefile` |
| `filematch`, `maputil`, `statefile`, `version`, `require`, `tui/threads`, `examples/...` | None |
| `daemon/{handoff,preview,worktree}`, `daemon/plugin/...`, `daemon/mcp/...`, `daemon/backend/{activity,fsutil,procutil,tooldefs}`, `daemon/driver/contextdata` | None |
| `daemon/quota`, `daemon/toolview`, `daemon/transcript` | Respectively `statefile`; `view` and `daemon/backend/tooldefs`; only `view` |
| `daemon/backend/pi/native`, `daemon/backend/stdiorpc` | Respectively `daemon/driver/contextdata` and `daemon/backend/procutil` |
| [`tui/sidebar`](../internal/tui/sidebar/) | Only `proto` and `view`. No Bubble Tea or Lip Gloss. Sorts, groups by project, and merges activity and matched rows. Selection, matching, paging, and actions stay above it. [Web](../web/src/features/sidebar/projection.ts) uses per-host `liveIndex` without the first-turn fallback |

- **Service and clients:** `cmd/mogud` and `daemon/...` exclude `client`, `tui`, and Bubble Tea. `cmd/mogu`, `tui/...`, and `client` exclude `daemon`. `client` also excludes `tui` and Bubble Tea.
- **Libraries:** Only `daemon/catalog` and read-only `daemon/backend/agy/store` directly import `modernc.org/sqlite`. Its closure is limited to `daemon/catalog/...`, `daemon/backend/agy/...`, `daemon/backend`, `daemon`, and `cmd/mogud`. Only plugins use `gopher-lua`, bridged by `daemon`. Only MCP directly imports `github.com/modelcontextprotocol/go-sdk`. No production imports of `require`, `secure/securetest`, or `daemon/driver/drivertest`.
- **Neutral core:** `driver`, `execution`, and `catalog` exclude `backend`, `session`, and `proto`, and never assemble raw `"type"` envelopes. `execution` and `catalog` are independent; `driver` imports neither. The daemon root, execution, and catalog check named capability interfaces only.
- **Adapters:** Production Go outside adapters and production Web never hard-code backend or provider names. Backend IDs come from `internal/daemon/backend/*.go` filenames. No external imports of `internal/daemon/backend/<subpkg>` except `tooldefs` and test `fixtureImports`. Only `backend/<kind>.go` assembles its adapter. Helpers can't access sibling adapters. `backend` excludes `catalog`, `execution`, `handoff`, `plugin`, `preview`, `toolview`, `transcript`, and `worktree`.
- **Daemon root:** Owns authorization, concurrency limits, restricted Git processes, preview rechecks, deletion fences, wire conversion, view selection, paging, subscriptions, and async loading. [Preview](../internal/daemon/preview/), [worktree](../internal/daemon/worktree/), and [transcript](../internal/daemon/transcript/) handle file checks, worktree membership and identity, and rendering budgets respectively.

#### Pre-1.0 evolution policy

No legacy migrations, protocol fallback, compatibility aliases, or dual writes. Bump `proto.Version` on breaking changes and update clients together. Ignore unknown fields and events within a version. Preserve native history reads and delivery deduplication. Take [consistent backups](configuration.md#backup-and-restore) before destructive rebuilds. Reject corruption or unknown formats.

### Session model and delivery ledger

Within `internal/daemon/`, `catalog/` owns persistent identity and receipts, `execution/` handles execution and delivery, and `handoff/` builds handoff drafts.

#### Lifecycles: logical session, handle, and writer

| Object | Identity and limits |
| --- | --- |
| Logical session | `logicalId` survives restarts and reconnects. A `sessions` row binds at most one `catalog.NativeRef` (`CHECK`, `UNIQUE(native_key)`). Unpublished drafts may lack a reference. Aliases don't create sessions |
| Handle (`session`) | Temporary RPC/subscription binding. Can outlive writers. Lookup indexes ([`handles`, `byLogical`, `files`](../internal/daemon/handle_registry.go)) differ from display projections (`live`, `listed`). Private drafts stay out of `byLogical`; only `recoveryHandle` or `files` support recovery and conflict detection |
| Writer (`execution.Session`) | Monotonic `bindingEpoch`. One writer per native session, no cross-process session lock. Cold reads don't start writers. Unsubscribing doesn't stop tasks; subscribing doesn't keep writers alive |

Each handle actor owns runtime state, `execution.Controller` manages writer slots, and `catalog` saves receipts. Turn completion, receipt persistence, and writer idleness are independent. Query backends outside the actor and recheck ownership, epoch, and event sequence on return. `askActor` deadlines cover handoff and reply. Skip expired reads that haven't started; don't undo started submissions.

#### Storage ownership and catalog

`sessions/index.sqlite`: WAL, one writer and at most four readers, `application_id = 0x4d4f4755`, schema 14.

- `sessions` stores identity, native bindings, and settings proofs. Aliases aren't persisted. Enabled instances sharing type and storage can cold-read; only the owner writes.
- `operations` stores delivery and creation records, dispatch times, tail fences, and creation intents. `meta` stores digest keys, list generations, and discovery-root fingerprints.
- Reject corruption, wrong application IDs, and unknown versions. Back up and integrity-check v1–v13 before starting an empty catalog. Rediscovery can't recover old IDs or receipts.

#### Delivery ledger and crash recovery

1. `RegisterOperation` uses `operationId` and an HMAC-SHA256 `request_digest` for idempotency.
2. Only the first successful write of `send_attempting` authorizes dispatch. Reading it back doesn't. Retry failed receipt persistence only. Late ACKs can't recreate detached turns.
3. Timeouts and writer exits can leave `unknown` or `accepted` + `terminal_unknown`. **[Check receipts](protocol.md#routed-submissions) by original ID. Never resend automatically.**
4. Clear a tail fence only through cold reconciliation (Pi `driver.BranchEvidence`, Codex `driver.ReceiptEvidence`) or explicit confirmation plus native idle proof.

#### Direct submission and native injection

- `session.submit` is the only entry. Idle turns use `routeId` and optional `thinking` and `speed`. Running turns accept native injection only with matching `activeRoute` and `activeThinking`, no `speed` or settings changes.
- No daemon queue. `session.abort` doesn't buffer input; `pendingOperations` tracks receipts only. Reject submissions during stop checks. Recheck writer and target before stopping, attempt and stop state before writing. Stopping after `send_attempting` doesn't prove non-delivery.
- `session.compact`, cold-open `session.commands`, and `session.fork` never queue. One manual compaction per session, only for published live idle writers. Otherwise `unavailable` without starting a writer. Conflicts return `busy`; forks use `unavailable` / `fork_changed` to request reselection.

#### Cross-instance handoff

[`native_handoff.go`](../internal/daemon/native_handoff.go) uses read-only `session.handoff` on a consistent snapshot to prepare redacted Markdown. Ambiguous messages become `[redacted]`. `handoff.maxBytes` defaults to `32 KiB`. No source changes, rebinding, target startup, or submission. Clients show [disclosures](protocol.md#handoff-disclosure) and confirm before replacing drafts. Users review and submit explicitly.

#### Idle writer release

Release after `2h` idle or, above `20` idle writers, in FIFO order after `minIdleDuration = 1h`. Recheck dialogs, unsettled receipts, and `ConfirmIdle` (also `BackgroundIdle` for Codex and Antigravity CLI). Keep writers if idle is uncertain. `driver.BindingReleased` only decides slot release. Repeated closes can't change storage verdicts or publish or discard unverified drafts.

### Local MCP server (ask_question)

All three backends share [`questionnaire.Form`](../internal/daemon/backend/questionnaire/form.go). [Local MCP](../internal/daemon/mcp/service.go) provides questionnaires and delegation to Pi and Codex under [per-writer grants](../internal/daemon/mcp.go).

#### Transport and security

- The first grant opens `/mcp` on `127.0.0.1:0`. The last revocation closes it. `github.com/modelcontextprotocol/go-sdk/mcp` serves Streamable HTTP: stateful `2025-06-18` and `2025-11-25`, stateless `2026-07-28`.
- Require exact `Host`, reject `Origin`. Each writer gets an opaque session ID and a random 32-byte Bearer credential (constant-time SHA-256 check). Disconnects or revocation on writer exit cancel in-flight calls immediately.
- Codex MCP approvals are one-time only. No Antigravity CLI MCP injection until [acceptance criteria](testing.md#open-issues-and-acceptance-criteria) pass.

#### Subagent ownership

`delegatedBy` records direct ownership; `parentLogicalId` records forks only. One level, no detaching. Verify roles and targets from writer grants and persistent ownership, never self-reported identity. Reuse routing and the ledger; no new RPCs or queues. **Children can only report to their parent via `send_message` with `message` alone.**

| Parent operation | Conditions and result |
| --- | --- |
| `create_subagent` | Publish [`delegates`](protocol.md#subagent-settings) after saving. Each writer pins the snapshot at startup. After removing all profiles, reopened parents can still manage children but not create new ones. Tool descriptions grant no permissions |
| `send_message` | Dispatch when idle (`action: dispatch`); while running, steer only the parent's own dispatch (`action: steer`). User turns, uncertain ownership, or unsupported steering return `writer_busy` without starting a turn. Check `state`. Steer IDs are for lookups only |
| `list_subagents` | Unpaged. Filter by `logicalId`. `includeArchived:true` includes otherwise hidden settled idle archives (`archived:true`). `lastDispatch` covers primary dispatch only. User input or fences may still set `pending:true`. `compact:true` uses only indexed and published state, with empty `model` and no summary |
| `interrupt_subagent` | Match the primary `operationId`. Clear the native queue only if every item is a verified parent steer. Never return queued text. Mixed user input, follow-ups, or uncertain ownership return `writer_busy` for user recovery with the original epoch and operation ID |
| `archive_subagent` | Supply `logicalId` and the latest primary `operationId`. Serialize with open and restore, check activity in the actor, then atomically check ownership, terminal state, later user input, and fences. Even completed user steers may invalidate the proof. Set `hidden` only, without starting a writer or deleting history or worktrees. Only user restoration allows reuse |

- **Uncertain delivery:** Call `list_subagents` once with only the original `operationId`. Empty `subagents`; `receipt` contains only this parent's dispatch or steer state (including discarded drafts), no native receipts, routing, or thinking settings. No writer, history read, or fence release. `subagent_not_found` can also mean no access. Absence doesn't prove non-delivery. Never poll or resend automatically.
- **Results:** Redacted reports cap at 8192 bytes with `… [truncated]`. Full lists include `lastDispatch.summary` only on a keyed digest match, capped at 2048 bytes with `summaryTruncated:true`. Both preserve whole UTF-8 characters. No text in the index.
- **Display:** `sessions.list` excludes direct children before paging except old records with permanently deleted parents. `sessions.live` aggregates parent status. Summaries page by `delegatedBy` over published rows and known terminal states without opening sessions or reading native history. [Group deletion](protocol.md#renaming-deleting-and-hiding-sessions) requires preflight then confirmation, including children being created.
- **Internal reports:** Filter display only. Pi verifies initial submission or insertion slot, full echo, and a unique native timestamp in verified history (including retries). Never infer from text, count, or position. Before `HistoryStable`, save a matching cursor at stop only for the original writer with unchanged verified prefix and unbranched suffix. Don't advance history. Tool-name grants are writer-specific. `meta` stores native IDs by session; cold reads check current projection IDs only. Stop recovery and handoff skip verified reports. Forks inherit marks only for verified copies. Keep original text if evidence is missing or conflicting.

#### Question contract and pump

Shared `questionnaire.Form` handles answering, navigation, validation, and confirmation; the MCP tool [`ask_question`](../internal/daemon/mcp/question.go) opens a form via [`Inbox`](../internal/daemon/backend/questionnaire/questions.go). Native backends may add option descriptions, disallow free text, or allow skipping; those [questionnaire snapshot](protocol.md#5-answer-dialogs) fields are not MCP inputs.

| Aspect | Contract |
| --- | --- |
| MCP questions | `questions` holds 1–16 items; each accepts only required `question` (≤ 4 KiB) and optional `label` (≤ 128 B), `options` (1–16 entries, ≤ 1 KiB each), `multiSelect`. Options are suggestions and free text is always allowed; single-select returns a string, multi-select returns 1–64 strings. |
| Size & concurrency | Each cleaned answer ≤ 8 KiB; normalized compact JSON UTF-8 bytes: full input ≤ 16 KiB, cleaned response ≤ 64 KiB. Concurrent `ask_question` calls on the same session are rejected. |
| Timeout & keepalive | MCP questionnaires have no built-in answer timeout and emit `notifications/progress` every 20s when `progressToken` is supplied; native Codex requests retain the 5-minute timeout and `serverRequest/resolved` withdrawal. |
| Confirmation & privacy | Single-question forms submit directly (re-prompting inline with `problem` on validation failure); multi-question forms end with an internal `"Review answers"` step. Answers never go to notification plugins; session trust, directory trust, and `trustAll` never auto-answer ordinary questionnaires. |

#### Backend questionnaire integration

- **Pi** (`mcp.go`, `mcp.mjs`): `--extension` injects temporary `mogu.js` and `0600` `connection.json`. Filter tools such as `mcp__mogu__ask_question`. Skip if all disabled or `--no-mcp`. Hidden server `"mogu"` exposes granted tools only. No extra questionnaire approval.
- **Native Codex** (`questions.go`, `dialogs.go`): Unless `request_user_input` is disabled, `thread/start` and `thread/resume` set `features.default_mode_request_user_input = true` in writer `config`. `item/tool/requestUserInput` accepts 1–16 questions, rejects `isSecret: true`, and returns `answers` by original ID.
- **Codex MCP** (`mcp.go`, `mcp_approval.go`): `config.mcp_servers` injects `"mogu_<rand>"` (`tool_timeout_sec: 86400`). Match `mcpCall` by `_meta` fields `threadId`, `turn_id`, `callId` and full arguments. `mcpServer/elicitation/request` opens a one-time 5-minute confirmation (`CanApproveOnce: false`). Reply without `_meta` or lasting approval.
- **Antigravity CLI** (`elicitation.go`): `mcpServers: []`, never call `OpenRequest.IssueMCP`. ACP `initialize` advertises only `clientCapabilities.elicitation.form: {}`. `elicitation/create` with `mode: "form"` supports single/multiple choices, text, booleans, optional fields, and defaults. Return typed `accept`, `decline`, or `cancel`. Reject `url`, passwords, and complex nesting with `-32602`.

### Plugins, tool views, and Worker

- `internal/daemon/plugin/` manages [Lua plugins](plugins.md#english) enabled explicitly in `mogud.json`. Lua 5.1 sandbox, 100ms per operation, `0600` config and state. New VMs can queue work after `onLoad` but consume only after the previous VM's `onUnload`. `Manager.Close` waits for VMs and callbacks.
- [Tool views](tool-views.md#english) compile at `onLoad`. `internal/daemon/toolview/` projects in Go without Lua calls on history or render. Select providers before conditions. Keep raw input/output accessible. Native Codex collaboration uses `@host` [`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json); Pi Worker needs the [optional plugin](../examples/plugins/worker.lua).
