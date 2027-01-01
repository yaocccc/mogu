# 后端接入指南 / Backend integration guide

## 简体中文

[English](#english) · [文档](../README.md#文档) · [架构](architecture.md) · [测试](testing.md)

只需启用现有后端请看[选择后端](configuration.md#选择后端)。本页说明如何开发和维护 `mogud` 的后端适配器；改动派发、结算或回收前，先读[会话模型与投递账本](architecture.md#会话模型与投递账本)。

### 同级后端模型

- **同级目录。** 所有生产后端（`pi`、`codex`、`agy` 及未来适配器）都在 `internal/daemon/backend/` 下实现同一中性契约；假驱动（[fake.go](../internal/daemon/driver/drivertest/fake.go)、[fake_rpc.py](../tests/fake_rpc.py)、[fake_codex_app_server.py](../tests/fake_codex_app_server.py)、[fake_agy_acp.py](../tests/fake_agy_acp.py)、[fake_daemon_blank.py](../tests/fake_daemon_blank.py)）仅用于测试，绝不注册到生产。
- **能力驱动与自动边界门禁。** daemon 核心（`backend/` 外）、终端（TUI）和 Web 只按 `driver.Capabilities`、`Factory.Projection`、`Factory.Storage` 及可选接口判断能力，绝不硬编码后端 kind 或模型提供方名称。该隔离由 [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go)、[backend_test.go](../internal/archtest/backend_test.go) 与 [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) 强制校验（完整规则见[模块与依赖边界](architecture.md#模块与依赖边界)）。

### 核心接口

每个适配器必须实现 [driver.go](../internal/daemon/driver/driver.go) 中的两个接口：

- **`driver.Driver`**：内嵌 `driver.HistoryReader`（`ReadHistory`），并实现 `Namespace`（稳定非空的原生存储作用域）、`Models`（冷态 `[]driver.RouteModel`）、`Discover`、`Open`。
- **`driver.Binding`**：代表单个活跃写者代次，提供 `Source()`（`{Key, Epoch}`，含 `driver.NativeKey` 与单调绑定代次）、`Send(ctx, Input) (Receipt, error)`、`Stop(ctx)`、`Events() <-chan Event` 与 `Close()`。

任何实现都必须满足六条不变量：

1. **冷读不获取写者。** `ReadHistory`、`Discover`、`Models` 严格只读，不得启动/恢复写者、修改原生存储或依赖活跃绑定。
2. **准确报告投递证据（`Receipt.State`、`Disposition`、`TurnID`）。**
   - `Send` 须区分 `Accepted` / `Rejected` / `NotWritten` / `Unknown` 以及 `Disposition` 的 `Started` / `Handled`。
   - `Accepted` + `Started` 时，有键后端（默认 `ExecutionPolicy{UnkeyedTurns: false}`）须返回非空 `Receipt.TurnID`（通过 `driver.ValidReceiptToken` 校验：≤ 1024 ASCII 字节，字母/数字/`_:-./+@=`）并在 `TurnEnded.TurnID` 一致关联；仅声明 `UnkeyedTurns: true` 且实现 `driver.IdleChecker` 的无键后端可省略 `TurnID`。证据缺失或不可入账时，控制器失败封闭降级为 `Unknown`（`driver.ErrDeliveryUnknown`）。
   - 意外的排队确认按 `Unknown` 处理，不重发、不按文本匹配，保留旧账本围栏。超时、取消或传输错误均不证明未写入，结果不明必返 `Unknown`（包装 `driver.ErrDeliveryUnknown`），绝不返 `NotWritten` 或自动重发。`Open` 只有在明确证明尚未尝试原生创建时才返回 `driver.ErrCreateNotWritten`。
3. **校验设置、禁止静默降级。** 写入提示词前核验模型、提供方、思考档位、速度档位与图片能力（通过后调用 `Input.ConfirmSettings`），不满足则在写入前拒绝并返回 `NotWritten`。Pi 调用原生设置器前先落盘 `-1` 围栏，回读核对后再按确切 `driver.NativeKey` 确认；恢复时复核原生身份与设置漂移，不以客户端偏好为证。
4. **幂等 `Close()` 与清理围栏。** 关闭须中断阻塞调用并结束 `Events()`。仅 `nil` 或精确的 `driver.ErrUnconfirmedExit` 证明已回收；后者不证明存储可信。其他错误（包括包装或合并的错误）须保留写者槽，允许重试清理，不能重复执行逻辑关闭或释放替代写者。见 [controller.go](../internal/daemon/execution/controller.go) 和 [binding_close.go](../internal/daemon/binding_close.go)。
   - `Open` 失败时由适配器先尝试清理。仅清理未完成时同时返回绑定与错误，交由调用方重试 `Close`，不得再发送。只在身份经核验后提供 `Source.Key`；身份不明时按实例隔离。
5. **归属类型化事件与结构化终态。** 每条 `driver.Event` 须带固定 `Source`（`{Key, Epoch}`）和单调 `Seq`。`driver.TurnEnded` 通过 `Event.Outcome`（`driver.TurnCompleted`、`driver.TurnFailed`、`driver.TurnInterrupted` 或证据不足时的 `driver.NoTurnEvidence`）报告终态；`Event.Text` 仅作展示诊断，缺少证据时账本保持 `accepted` / `terminal_unknown` 不虚构成功。`DisplayUpdate` 仅含投影后的原生归属字段，不透传原始帧、无归属回显、累加 Token 增量或图片本地路径（仅限校验后内联数据）；`Live`/`State` 是展示快照，不是回执。
6. **活跃能力取交集。** [controller.go](../internal/daemon/execution/controller.go) 的 `execution.Session.Actions(driver.Capabilities)` 将工厂上限（[registry.go](../internal/daemon/driver/registry.go)）与活跃 `driver.Binding` 实际实现的接口取交集；缺任一侧即不启用。各后端运行中原生注入方式见[路由提交](protocol.md#路由提交)。

### 可选能力接口

按职责拆分的小接口由 daemon 或执行控制器按需检查。

#### 执行与生命周期

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.ExecutionPolicyProvider` | `ExecutionPolicy` | [execution.go](../internal/daemon/driver/execution.go) | 声明稳定写者语义（`UnkeyedTurns`、`WaitForAbort`、`LateTurnReceipt`、`EOF`、`FenceCleanupFailure`、`RetireUnwatched`）。 |
| `driver.WriteBarrier` | `SendWritten` | [driver.go](../internal/daemon/driver/driver.go) | 原生写入尝试完成或被排除后关闭 `written`，在 ACK 前定序后续写入。 |
| `driver.RequestRunner` | `StartRequest` | [request.go](../internal/daemon/driver/request.go) | 面向请求级终态协议（如 ACP `session/prompt`），解耦提交等待与长任务终态观察，不把写入 stdin 等同于原生接受；若 `Done` 可能先于事件流到达，`RequestOutcome.AfterEventSeq` 须填最后已发 `driver.Event.Seq`（非原生帧号）。 |
| `driver.IdleChecker` / `driver.BackgroundIdleChecker` | `ConfirmIdle`, `BackgroundIdle` | [execution.go](../internal/daemon/driver/execution.go) | 活跃空闲核查；回收前 `ConfirmRelease` 同时核验两者，无法确认则保留写者。 |
| `driver.NextChecker` | `CheckNext` | [execution.go](../internal/daemon/driver/execution.go) | 启动新轮次前的只读预检；忙时拒绝，不重试。 |
| `driver.TargetedStopper` | `StopOperation` | [execution.go](../internal/daemon/driver/execution.go) | 将 `StopChecked` 限定到已准入操作或原生轮次 ID；返回 `driver.ErrBusy` 映射为 `execution.ErrStaleOperation`。 |
| `driver.InitialLeafProvider` / `driver.InitialStateProvider` | `InitialLeaf`, `InitialState` | [execution.go](../internal/daemon/driver/execution.go) | 暴露 `Open` 期间已确认的初始叶节点与不可变展示快照，不做额外 I/O。 |
| `driver.DraftStore` | `InspectDraft`, `InspectDraftLeaf`, `DiscardEmptyDraft` | [driver.go](../internal/daemon/driver/driver.go) | 校验草稿磁盘身份/叶节点并清理空草稿（Pi）。 |
| `driver.MutationFencer` | `MutationFenced` | [driver.go](../internal/daemon/driver/driver.go) | 按原生身份否决存储变更，不随运行时槽释放而撤销。 |
| `driver.DelegationToolProvider` | `DelegationTools` | [execution.go](../internal/daemon/driver/execution.go) | 只报告当前写者实际获准使用的原生派发工具名。 |

何时设置 `driver.ExecutionPolicy`（零值不启用特殊处理；重复 `HistoryStable` 过滤与重开清旧错由 daemon 内置）：

- **无键轮次 / 自发运行：** 原生事件无稳定回执键时设 `UnkeyedTurns: true`。若同写者还可自发启动轮次，同时设 `SpontaneousRuns: true` 并实现 `driver.TurnWatermarker`（参考 Pi）：`Receipt.TurnID` 留空，收到原生起始帧时在 `TurnStarted.Event.AfterPrompt` 记下最近一条可能触发该轮的主提示操作 ID（仅排除写入前已见运行，不证明受理），空闲采样前发布各起止边 `Seq` 供 actor 结算；竞争轮次只撤销结果判断，不撤销受理回执，展示 ID 不证明归属。
- **迟到回执：** 被中断的 `Send` 仍可能返回原生轮次 ID（如 Codex）时，设 `LateTurnReceipt: true`。
- **流结束与清理：** `EOF` 选 `driver.RetainOnEOF`（默认：标失败并留槽）、`driver.ReleaseOnEOF`（Codex：标失败且未关闭时释放）或 `driver.FencedReleaseOnEOF`（Pi、Antigravity CLI：将 `driver.BindingExited` 并入 EOF 并在清理期加围栏）；清理失败需保围栏时配 `FenceCleanupFailure: true`。
- **无人观察回收：** 仅在原生写者确有对应语义时启用 `RetireUnwatched`。

#### 历史、目录与对账

实时投影按窗口滚动时，`driver.LiveFrame.WindowStart` 表示窗口起始消息序号（从 1 开始，0 表示不滚动）。`MessageIndex` 不从头编号。daemon 为已显示但尚未核实的前缀单独保留最多 8192 行、8 MiB 载荷，优先缩短旧工具输出，再按需移除旧行，优先保留用户输入。这个显示偏移不是原生游标，不能用作回执或分叉依据。

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.LiveCatalog` | `LiveModels` | [driver.go](../internal/daemon/driver/driver.go) | 复用已有活跃绑定读取实时模型目录，不启新进程；实现后活跃校验仅用 `LiveModels` 且失败不回退到冷态 `Driver.Models`，未实现时用冷态 `Driver.Models`。 |
| `driver.LiveCatalogContext` | `CatalogContext` | [driver.go](../internal/daemon/driver/driver.go) | 在同一探测预算内附加当前模型提示，保留取消与截止时间。提示不能授权写入。 |
| `driver.LiveHistoryReader` | `ReadLiveHistory` | [driver.go](../internal/daemon/driver/driver.go) | 从已有活跃绑定直接读历史。 |
| `driver.TurnUserProvider` | `UserCursors` | [live.go](../internal/daemon/driver/live.go) | 按原生提示顺序提供用户消息游标，只定位展示，不证明送达。 |
| `driver.TitleReader` / `driver.CachedTitleReader` | `ReadTitles`, `CachedTitle` | [titles.go](../internal/daemon/driver/titles.go) | 列表页只读展示标题（不落入逻辑会话索引）。 |
| `driver.TurnEvidenceReader` | `ReadTurnEvidence` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | 冷读持久化轮次回执，不启写者（`driver.ReceiptEvidence`，Codex）。 |
| `driver.IdleProver` / `driver.IdleProof` | `AcquireIdle` / `Check`, `Close` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | 跨观测与提交的原生存储空闲证明（`driver.BranchEvidence` / `driver.ReceiptEvidence`）。 |
| `projectedReader` | `ReadProjectedSpan` | [route_history.go](../internal/daemon/route_history.go) | 含工具输出、推理与图片的展示投影（高于仅含公开文本的 `Record.Text`）。 |
| `incrementalDriver`, `metadataProbe`, `identifiedRoot` | `NewMetadataWalk`, `ProbeMetadata`, `DiscoveryFingerprint` | [scanner.go](../internal/daemon/catalog/scanner.go) | 单遍目录扫描、缺失探测与存储根指纹复核（命名空间由 `Driver.Namespace` 提供）。 |

> **无原生对账时的恢复限制：** 未配 `Factory.Index.IdleEvidence`（`driver.ReceiptEvidence` / `driver.BranchEvidence`）并实现 `driver.IdleProver` / `driver.TurnEvidenceReader` 的最小后端，在投递进入 `unknown` 或 `accepted` / `terminal_unknown` 后，冷开与退出无法自动解除围栏；`operations.acknowledge` 只结束客户端等待并保留 `operations.tail_fenced`，因此 `session.handoff` 等仍可能返回 `reconciliation_required`。旧回执本身不阻塞新提交，切勿自动重发。

#### 会话操作与交互对话

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.Responder` | `Answer` | [dialog.go](../internal/daemon/driver/dialog.go) | 提交审批、输入与问卷答复；须校验适配器自有 `Dialog.ID`、作用域与过期时间，源头拒绝不支持请求，仅在明确未写入且仍待答复时返回 `driver.ErrAnswerNotWritten`。 |
| `driver.Forker` | `Fork` | [fork.go](../internal/daemon/driver/fork.go) | 按用户轮次游标分叉（驱动与/或活跃绑定）；活跃绑定未实现时绝不回退冷 `Fork`。 |
| `driver.Compactor` | `CompactWritten` | [actions.go](../internal/daemon/driver/actions.go) | 原生上下文压缩，在写入边界关闭 `written`。 |
| `driver.CommandSource` | `Commands` | [actions.go](../internal/daemon/driver/actions.go) | 列出当前活跃会话的斜杠命令（含目录扩展）。 |
| `driver.CommandPreviewer` | `PreviewCommands` | [actions.go](../internal/daemon/driver/actions.go) | 可选。按实例和工作目录列出命令，不创建或唤醒会话。 |

#### 交接、额度与信任

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.PublicHistory` | `PublicRecord` | [driver.go](../internal/daemon/driver/driver.go)、[native_handoff.go](../internal/daemon/native_handoff.go) | 过滤可公开分支文本，供只读 `session.handoff` 生成草稿。 |
| `driver.AccountProvider` / `driver.UsageProvider` | `Accounts`, `UsageProviders`, `UsageFor` | [usage.go](../internal/daemon/driver/usage.go) | 只读账号与套餐额度快照；绝不开会话、不占写者、不刷新凭据。 |
| `driver.DirectoryTrustProvider` | `DirectoryTrustScope` | [dialog.go](../internal/daemon/driver/dialog.go) | 带指针相等校验的审批信任开关（Codex、Antigravity CLI）：顶层 `trustAll`/`trustedDirectories` 优先，其次 `backendTrust.<kind>`，另支持内存级 `trustSession`。 |

#### 存储角色

存储写权限必须在装配层经 `Factory.Storage`（[factory.go](../internal/daemon/backend/factory.go)）显式授予，且回调只匹配具体驱动指针（如 `*pi.Driver`、`*codex.Driver`），防止外层包装通过方法提升拿到写权限：

- **`Storage.Files` -> `nativeFileStore`**（[logical_alias.go](../internal/daemon/logical_alias.go)）：仅由 [backends.go](../internal/daemon/backends.go) 的 `fileStore` 授予，向 Pi 开放单文件历史与变更权限。
- **`Storage.Deletion` -> `nativeDeleter`**（[logical_delete.go](../internal/daemon/logical_delete.go)）：仅由 [backends.go](../internal/daemon/backends.go) 的 `deletionStore` 授予，向 Codex 开放线程及子线程删除，向 Antigravity CLI 开放按完整会话 ID 清理。

### 工厂注册与发现

- **关键文件名约定：** 每个链接后端**必须**在 `internal/daemon/backend/<kind>.go` 的 `init()` 中调用 `register(Factory{...})`。[factory_test.go](../internal/daemon/backend/factory_test.go)、[backend_boundary_test.go](../internal/archtest/backend_boundary_test.go) 与 [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) 直接扫描 `internal/daemon/backend/*.go`（排除 `factory.go`、`index.go`、`*_test.go`）自动发现全部 kind。文件名与工厂一一对应；共享代码放在子包，不增加无对应工厂的根级文件。
- **工厂契约（[factory.go](../internal/daemon/backend/factory.go)）：** 声明 `Kind`、`Name`、`Implicit`、`Detect`、`Capabilities`、`Projection`、`Index`、`Tools`、`CustomNames`、`ToolHook`、`Check` 及包内 `args`/`configure`/`storage`。`configure` 接收 `backend.Options` 返回 `backend.Result`，只做本地路径校验与内存构造，不探测远端、不启写者。`backend.IndexFormat()`（[index.go](../internal/daemon/backend/index.go)）汇总所有 `Factory.Index`（[index.go](../internal/daemon/driver/index.go) 的 `driver.IndexPolicy`：`LocatorPolicy`、`NativeMutation`、`MissingDeletion`、`IdleEvidence`）生成 `driver.IndexFormat`。
- **投影标志（`Factory.Projection`）：** 离线时描述历史与事件形态，绝不授权打开、写入或结算：`RecordedContext` 对照完整原生分支核验上下文用量；`EventualHistory` 表示冷读元数据可滞后于写者稳定游标；`LiveContext` 表示上下文用量仅来自活跃 Token 观测；`TurnProgress` 按带键事件而非原生帧推导运行进度；`FirstCallKnown` 仅在受理一轮即能确认首次模型调用时设置（不把工具或用量更新计为调用）。
- **自动发现与覆盖（[backends.go](../internal/daemon/backends.go)）：** [mogud.json](configuration.md#服务端配置mogudjson) 省略 `backends` 时启用唯一 `Implicit: true` 的工厂（`pi`），并在 `--auto-backends` 为真（默认）时加入 `Detect()` 返回 `true` 且配置正常、`Health == driver.Ready`、规范化 `Root` 不冲突的可选工厂；显式配置 `backends`（含 `[]`）即关闭自动发现。`--backend-bin ID=BIN`、`--backend-root ID=ABS_DIR`、`--backend-arg ID=VALUE` 只覆盖已启用实例，不参与发现。`Factory.Check` 供 `mogud doctor` 只读自检。隐式启用与自动发现都不指定草稿模型，客户端按目录顺序选可用回退模型。
- **按实例工具开关（[backend_tools.go](../internal/daemon/backend_tools.go)）：** `Factory.Tools` 驱动 `backend.tools` 与 `backend.setToolDisabled`，按 `(instanceId, kind)` 持久化到 `backend-tools.json`；开启 `Factory.CustomNames` 后 `Tools` 仅作建议，接受任意合法名。可选 `Factory.ToolHook` 管理原生 Hook（每次读设置仅检查共享文件一次；未就绪时可编辑项放 `pending`、顶层保持只读；启动写者前再核验，仅就绪时传禁用列表；仅显式确认的 `backend.setToolHook` 可改写原生文件，路径/模板/备份/冲突校验归适配器）。打开写者前快照写入 `OpenRequest.DisabledTools`。

### 参考实现（Pi、Codex 与 Antigravity CLI）

| 维度 | Pi（[pi.go](../internal/daemon/backend/pi.go)、`backend/pi/`） | Codex（[codex.go](../internal/daemon/backend/codex.go)、`backend/codex/`） | Antigravity CLI（[agy.go](../internal/daemon/backend/agy.go)、`backend/agy/`） |
| --- | --- | --- | --- |
| 存储与索引 | 单文件 JSONL；`Storage.Files: true`；`driver.BranchEvidence`；`Projection{RecordedContext: true}` | App Server stdio JSON-RPC；`Storage.Deletion: true`；`driver.ReceiptEvidence`；`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}` | `Storage.Deletion: true` 仅经 `agy conversations clean`；只读 SQLite + Protobuf 及 `brain/<id>/.user_uploaded/` 光栅图（`backend/agy/store/`，仅限 `antigravity-cli`）；`Detect` 要求 `agy` 与 CLI 目录存在；`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}` |
| 进程模型 | 每写者一个受监管 RPC 进程；冷读直接解析 JSONL | 每会话专用写者子进程；冷读用 30s 短命元数据子进程（[driver.go](../internal/daemon/backend/codex/driver.go)） | 每会话专用 `agy acp` 子进程 + `driver.RequestRunner`；冷 `Models` 调 `agy models`，冷历史直读 SQLite |
| 进程清理 | Linux 独立 child subreaper（`/proc/self/exe`、`argv[0] = "mogud-pi-reaper"`、`PR_SET_CHILD_SUBREAPER`），stdio 直连 `mogud`（[supervisor_linux.go](../internal/daemon/backend/pi/runtime/supervisor_linux.go)） | `Setpgid: true` + `procutil` 的 `waitid(WNOWAIT)` / 进程组 `SIGKILL`（[procutil.go](../internal/daemon/backend/procutil/procutil.go)、[proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go)、[observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)）；`BackgroundIdle` 查 `thread/loaded/list`（[binding.go](../internal/daemon/backend/codex/binding.go)） | `Setpgid: true` + `procutil`（[client.go](../internal/daemon/backend/agy/client.go)、[binding.go](../internal/daemon/backend/agy/binding.go)）、`EOF: driver.FencedReleaseOnEOF`、`FenceCleanupFailure: true`，关闭前尽力 `session/close` 刷盘，`BackgroundIdle` 查 SQLite `not_fully_idle` |
| 工具开关与审批 | `CustomNames: true`；白名单 `StartupArgs` 合并 `--exclude-tools` / `-xt` 与 `OpenRequest.DisabledTools`（[args.go](../internal/daemon/backend/pi/args.go)） | 5 个原生开关（`shell_tool`、`request_user_input`、`update_plan`、`view_image`、`web_search`，[capabilities.go](../internal/daemon/backend/codex/capabilities.go)）；内置 `@host` 协作卡片（[card-collab.json](../internal/daemon/backend/tooldefs/codex/card-collab.json)） | `CustomNames: true`；[可选工具 Hook](configuration.md#antigravity-cli-工具开关) 通过 `MOGU_AGY_DISABLED_TOOLS` 传精确名；白名单 `StartupArgs`（`--disable-telemetry`、`--sandbox`，[args.go](../internal/daemon/backend/agy/args.go)）；仅放行一次性审批（`allow_once`/`reject_once`，验 `sessionId` 与过滤前 `optionId` 唯一性，仅活跃轮次单一 `allow_once` + `toolCallId` 置 `CanApproveOnce: true`，经 `DirectoryTrustScope` 接入分级与会话信任） |
| 问卷（`ask_question`） | 临时 `--extension` + `0600` `connection.json` 接回环 MCP，退出删临时目录（[mcp.go](../internal/daemon/backend/pi/mcp.go)） | 原生 `item/tool/requestUserInput`（[questions.go](../internal/daemon/backend/codex/questions.go)）+ 临时 `"mogu_<rand>"` stdio MCP 配置与审批围栏（[mcp.go](../internal/daemon/backend/codex/mcp.go)）；细节见[各后端问卷接入方式](architecture.md#各后端问卷接入方式) | 原生 ACP `elicitation/create`（`mode: "form"`，固定 `mcpServers: []`，绝不调 `OpenRequest.IssueMCP`，[elicitation.go](../internal/daemon/backend/agy/elicitation.go)） |

实现要点与边界经验：

- **后代进程收割边界。** 不要把 `mogud` 本身设为 subreaper（Pi 在 Linux 上按写者隔离）。经 `procutil` 用 `waitid(WNOWAIT)` 可避免被继承 stdout 的后台进程阻塞，但在回收组长前发送进程组 `SIGKILL` 无法覆盖已脱离该组的后代。短命命令用 `procutil.RunGroup`；`WaitDelay` 只限管道排空时间，不限后代寿命。
- **凭据与审批隔离。** MCP 凭据绝不放进 argv、环境变量或持久配置（Pi 用临时 `0600` `connection.json`，Codex 仅经私有 stdio `thread/start`/`thread/resume` 下发）；Codex MCP 审批框须保持 `CanApproveOnce: false` 且回复省略 `_meta`；信任设置绝不代答任何后端普通问卷（详见[各后端问卷接入方式](architecture.md#各后端问卷接入方式)）。
- **滞后回读不重试 `Send`。** `Projection{EventualHistory: true}` 下用 `driver.AwaitReadback`（[readback.go](../internal/daemon/driver/readback.go)）做只读重试，绝不重放写请求。
- **Antigravity CLI 用量与冷标题边界。** 1.6.4 的 `usage_update._meta.antigravity.turnUsage` 与 `session/prompt` 的 `result.usage` 上报同一请求累计用量：仅采纳 `cachedWriteTokens` 为零或缺失且满足 `totalTokens = inputTokens + cachedReadTokens + outputTokens` 的快照，不把 `thoughtTokens` 重复计入输出，`used`/`size` 仅用于上下文；二次发送无法原子核对目标轮次。冷标题在启动列表仅查内存缓存，未命中时后台只读核对身份与工作目录，按原生标题 -> 前 32 步首条用户输入（载荷 ≤ 64 KiB）-> 原生预览的顺序回退；身份未核实或元数据字段超 1 MiB 返回空，完成后发 `sessions.changed` 刷新，不启写者、不落索引。

#### 共享适配辅助包

- **`internal/daemon/backend/activity`**（[reader.go](../internal/daemon/backend/activity/reader.go)）：可取消读取器（`Cancellable`）、有界 JSONL 行读取器（`ReadLine`）、校验 inode 的常规文件访问器（`VisitRegular`）。
- **`internal/daemon/backend/fsutil`**（[root.go](../internal/daemon/backend/fsutil/root.go)、[json.go](../internal/daemon/backend/fsutil/json.go)、[trust_unix.go](../internal/daemon/backend/fsutil/trust_unix.go)）：基于 `os.OpenRoot` 的无符号链接有界读取（`ReadRootFile`）、规范摘要（`CanonicalJSONDigest`、`DigestStrings`）与 Unix 可信根/属主核验（`ResolveTrustedPath`、`CheckTrustedRoot`、`CheckDirOwned`、`CheckRegularOwned`）。
- **`internal/daemon/backend/procutil`**（[procutil.go](../internal/daemon/backend/procutil/procutil.go)、[proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go)、[observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)）：进程组设置与清理（`SetGroup`、`KillGroup`、[`RunGroup`](../internal/daemon/backend/procutil/run.go)）与主进程退出观测（`ObserveExit`）。
- **`internal/daemon/backend/questionnaire`**（[form.go](../internal/daemon/backend/questionnaire/form.go)、[questions.go](../internal/daemon/backend/questionnaire/questions.go)）：后端无关多步问卷状态机（`Form`）与写者串行 MCP 问卷泵（`Inbox`）。
- **`internal/daemon/backend/tooldefs`**（[files.go](../internal/daemon/backend/tooldefs/files.go)）：纯数据内嵌 `*/tools.json` 与 `*/card-*.json`，由 `internal/daemon/toolview` 加载（[defaults.go](../internal/daemon/toolview/defaults.go)）。

### 新增后端检查单

1. **实现适配包。** 新建 `internal/daemon/backend/<kind>/`，实现 `driver.Driver`、`driver.Binding`、`driver.Capabilities`、`driver.ExecutionPolicy` 及可靠支持的可选接口；在 `capabilities.go` 加编译期断言（`var _ driver.<Interface> = ...`），守住冷读无副作用及 `Receipt.State`、`Input.ConfirmSettings`、`Close()` 不变量。
2. **注册工厂文件。** 新建 `internal/daemon/backend/<kind>.go`，在 `init()` 中调用 `register(Factory{...})`，配置 `Kind`、`Name`、可选 `Detect`（勿设 `Implicit: true`）、`Check`、`Index`、`Projection`、`Storage`（仅匹配具体驱动指针）与 `Tools`/`CustomNames`。
3. **补充工具声明。** 新建 `internal/daemon/backend/tooldefs/<kind>/tools.json`（[工具视图](tool-views.md)识别 `<kind>` 必需；`server/tool` 寻址时置 `{"qualifiedNames":true}`）及可选 `card-*.json` `@host` 模板。
4. **按需接入问卷。** 有原生提问协议则映射到 `questionnaire.Form`；否则按需经 `OpenRequest.IssueMCP`（[mcp.go](../internal/daemon/mcp.go)）与 `questionnaire.Inbox` 接入 `writerMCP`，在启动失败/退出/`Close()` 撤销授权并遵守 `OpenRequest.DisabledTools`。
5. **核对配置与自检。** 复用现有能力与 `ExecutionPolicy` 时无需改动中立 daemon 核心、终端（TUI）或 Web 生产代码；验证 `mogud.json` 的 `"driver": "<kind>"`、`--backend-bin`/`--backend-root`/`--backend-arg` 与 `mogud doctor`。
6. **补齐假进程夹具与门禁测试。** 在 `tests/` 加隔离假进程，在 `internal/daemon/backend/<kind>/` 接入 `drivertest.RunContract`，跑通下方验证命令。

### 一致性测试

- **适配器契约套件：** [contract.go](../internal/daemon/driver/drivertest/contract.go) 中的 `drivertest.RunContract(t, fixture)` 运行五组中性场景（参考 [codex/contract_test.go](../internal/daemon/backend/codex/contract_test.go)、[agy/contract_test.go](../internal/daemon/backend/agy/contract_test.go)、[pi/driver_test.go](../internal/daemon/backend/pi/driver_test.go)）：
  - `cold-open-send-stop`：校验 `Driver.Namespace` 与键一致；冷读 `ReadHistory` 返回种子叶节点、`Through`、`Fingerprint`；`Resume` 打开保持 `{Key, Epoch}` 并先发 `IdentityReady`；可选 `driver.IdleChecker` / `driver.LiveHistoryReader` / `driver.LiveCatalog` 发送前有效；`Send` / `driver.WriteBarrier.SendWritten` / `driver.RequestRunner.StartRequest`（关 `written`）返 `Accepted` 及合法 `Disposition` 或终态 `Outcome`（`Started` 下有键后端须返非空 `TurnID`，无键后端须实现 `driver.IdleChecker`）；`Stop` 成功，`Close()` 返回前关闭 `Events()`（归属正确、`Seq` 严格单调、`TurnEnded.Outcome` 合法）且幂等。
  - `create-close`：新建 `Open` 在 `Namespace` 分配非空 `Key.ID` 并先发 `IdentityReady`；`Close()` 幂等且关闭 `Events()`；关闭后发送返错且为 `NotWritten` / `RequestNotWritten`（同时关 `written`），`Stop` 及可选 `ConfirmIdle` / `ReadLiveHistory` / `LiveModels` 均拒绝。
  - `missing-cold-session`：合法但不存在的键冷读 `ReadHistory` 返回 `driver.ErrNotFound`。
  - `cold-reads`：`Discover` 分页发现种子会话、`CWD` 与一致 `Namespace`；`Models` 返回非空唯一模型 ID；`ReadHistory` 校验 `Through`/`Fingerprint`（过期或无 `Through` 返 `driver.ErrHistory`）；取消上下文均返 `context.Canceled`。
  - `write-barrier`：提供可选 `Fixture.HoldAck` 时，`drivertest.VerifyWriteBarrier` 证明阻塞 ACK/终态前已关闭 `written`、期间可执行 `Stop`、放行后返 `Accepted`。
- **daemon 装配测试：** 用 [fake.go](../internal/daemon/driver/drivertest/fake.go) 内存假驱动测试执行策略、回执、回收与交接，无需真实二进制。
- **验证命令：** 新增或重命名 kind 后运行以下检查（隔离环境与分层验证见[测试指南](testing.md)）：

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```

## English

<a id="backend-integration-guide"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Architecture](architecture.md#english) · [Testing](testing.md#english)

Just want to enable an existing backend? See [Choosing backends](configuration.md#choosing-backends). This reference covers developing and maintaining `mogud` backend adapters; before changing dispatch, settlement, or idle release, read [Session model and delivery ledger](architecture.md#session-model-and-delivery-ledger).

### Peer backend model

- **Equal peers under one tree.** Every production adapter (`pi`, `codex`, `agy`, and future backends) implements the same neutral contracts under `internal/daemon/backend/`. Fake drivers ([fake.go](../internal/daemon/driver/drivertest/fake.go), [fake_rpc.py](../tests/fake_rpc.py), [fake_codex_app_server.py](../tests/fake_codex_app_server.py), [fake_agy_acp.py](../tests/fake_agy_acp.py), [fake_daemon_blank.py](../tests/fake_daemon_blank.py)) are test-only and never registered in production.
- **Capability-driven with automated guards.** Daemon core (`internal/daemon` outside `backend/`), the TUI, and Web branch only on `driver.Capabilities`, `Factory.Projection`, `Factory.Storage`, and optional interfaces — never on backend kind strings or model provider names. Isolation is enforced by [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go), [backend_test.go](../internal/archtest/backend_test.go), and [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) (full rules in [Module boundaries](architecture.md#module-boundaries)).

### Core interfaces

Every adapter must implement two interfaces from [driver.go](../internal/daemon/driver/driver.go):

- **`driver.Driver`**: embeds `driver.HistoryReader` (`ReadHistory`) and adds `Namespace` (stable non-empty native storage scope), `Models` (cold `[]driver.RouteModel`), `Discover`, and `Open`.
- **`driver.Binding`**: owns one live writer generation and exposes `Source()` (`{Key, Epoch}` with `driver.NativeKey` and monotonic epoch), `Send(ctx, Input) (Receipt, error)`, `Stop(ctx)`, `Events() <-chan Event`, and `Close()`.

Every implementation must uphold six invariants:

1. **Cold reads never acquire writers.** `ReadHistory`, `Discover`, and `Models` are strictly read-only and must never start/resume writers, mutate native storage, or depend on a live binding.
2. **Accurate delivery evidence (`Receipt.State`, `Disposition`, `TurnID`).**
   - `Send` must distinguish `Accepted` / `Rejected` / `NotWritten` / `Unknown` plus `Disposition` `Started` / `Handled`.
   - On `Accepted` + `Started`, keyed backends (default `ExecutionPolicy{UnkeyedTurns: false}`) must return a non-empty `Receipt.TurnID` (passing `driver.ValidReceiptToken`: ≤ 1024 ASCII bytes of letters, digits, or `_:-./+@=`) matching `TurnEnded.TurnID`; only unkeyed backends declaring `UnkeyedTurns: true` and implementing `driver.IdleChecker` may omit `TurnID`. Missing or unrecordable correlation evidence is downgraded fail-closed to `Unknown` (`driver.ErrDeliveryUnknown`).
   - An unexpected queued prompt ACK means `Unknown` — never resend or match by text, and preserve existing ledger fences. Timeouts, cancellations, and transport errors never prove non-delivery: return `Unknown` (wrapping `driver.ErrDeliveryUnknown`), never `NotWritten` and never auto-replay. `Open` may return `driver.ErrCreateNotWritten` only with positive proof that no native creation was attempted.
3. **Verify settings without silent downgrade.** Verify model, provider, thinking, speed, and image capability before writing a prompt (calling `Input.ConfirmSettings` once verified); reject mismatches before writing with `NotWritten`. Pi persists a `-1` fence before native setters and certifies settings only after checked readback for the exact `driver.NativeKey`; on resume, re-verify native identity and settings drift rather than trusting client preferences.
4. **Idempotent `Close()` and cleanup fencing.** Unblock pending calls and end `Events()`. Only `nil` or the exact `driver.ErrUnconfirmedExit` proves release; the latter does not certify storage. Any other error, including a wrapped or joined error, retains the slot. Allow cleanup retries without repeating logical shutdown or releasing a replacement writer. See [controller.go](../internal/daemon/execution/controller.go) and [binding_close.go](../internal/daemon/binding_close.go).
   - On failed `Open`, the adapter first attempts cleanup. Return a binding alongside the error only when the caller still owes a `Close` retry. Never send on that binding. Supply `Source.Key` only for a verified identity; an unknown identity fences the instance.
5. **Attributed typed events and structured terminal outcomes.** Every `driver.Event` carries fixed `Source` (`{Key, Epoch}`) and monotonic `Seq`. `driver.TurnEnded` reports its verdict via `Event.Outcome` (`driver.TurnCompleted`, `driver.TurnFailed`, `driver.TurnInterrupted`, or `driver.NoTurnEvidence` when evidence is insufficient); `Event.Text` is display/diagnostic only, and missing evidence leaves the ledger at `accepted` / `terminal_unknown` instead of fabricating completion. `DisplayUpdate` contains only projected native-attributed fields — never raw frames, unattributed echoes, additive token deltas, or filesystem image paths (validated inline data only). `Live` and `State` frames are display snapshots, never receipts.
6. **Live capability intersection.** `execution.Session.Actions(driver.Capabilities)` ([controller.go](../internal/daemon/execution/controller.go)) intersects the factory `driver.Capabilities` ceiling ([registry.go](../internal/daemon/driver/registry.go)) with the interfaces actually implemented by the live `driver.Binding`; omitting either side disables the action. See [Routed submissions](protocol.md#routed-submissions) for per-backend mid-run steering behavior.

### Optional capabilities

Small orthogonal interfaces are checked on demand by the daemon or execution controller.

#### Execution and lifecycle

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.ExecutionPolicyProvider` | `ExecutionPolicy` | [execution.go](../internal/daemon/driver/execution.go) | Declares stable writer semantics (`UnkeyedTurns`, `WaitForAbort`, `LateTurnReceipt`, `EOF`, `FenceCleanupFailure`, `RetireUnwatched`). |
| `driver.WriteBarrier` | `SendWritten` | [driver.go](../internal/daemon/driver/driver.go) | Closes `written` once the native write finishes or is ruled out, ordering subsequent writes before ACK. |
| `driver.RequestRunner` | `StartRequest` | [request.go](../internal/daemon/driver/request.go) | For request-terminal protocols (such as ACP `session/prompt`), separates prompt submission from long-turn observation without equating stdin writes to acceptance; if `Done` can overtake events, set `RequestOutcome.AfterEventSeq` to the last emitted `driver.Event.Seq` (not native frame numbers). |
| `driver.IdleChecker` / `driver.BackgroundIdleChecker` | `ConfirmIdle`, `BackgroundIdle` | [execution.go](../internal/daemon/driver/execution.go) | Live-binding idle checks; `ConfirmRelease` requires both before releasing an idle writer and keeps the writer on uncertainty. |
| `driver.NextChecker` | `CheckNext` | [execution.go](../internal/daemon/driver/execution.go) | Read-only preflight before starting a new turn; rejects busy state without retrying. |
| `driver.TargetedStopper` | `StopOperation` | [execution.go](../internal/daemon/driver/execution.go) | Scopes `StopChecked` to the admitted operation or native turn ID; `driver.ErrBusy` maps to `execution.ErrStaleOperation`. |
| `driver.InitialLeafProvider` / `driver.InitialStateProvider` | `InitialLeaf`, `InitialState` | [execution.go](../internal/daemon/driver/execution.go) | Exposes initial native leaf and immutable display snapshot captured during `Open` without extra I/O. |
| `driver.DraftStore` | `InspectDraft`, `InspectDraftLeaf`, `DiscardEmptyDraft` | [driver.go](../internal/daemon/driver/driver.go) | Authenticates draft file identity/leaf and discards empty drafts (Pi). |
| `driver.MutationFencer` | `MutationFenced` | [driver.go](../internal/daemon/driver/driver.go) | Vetoes storage mutations by native identity even after the runtime slot is released. |
| `driver.DelegationToolProvider` | `DelegationTools` | [execution.go](../internal/daemon/driver/execution.go) | Reports only native delegation tools actually granted to this writer. |

When to set `driver.ExecutionPolicy` (the zero value enables no special handling; duplicate `HistoryStable` filtering and failure reset on healthy open are built-in):

- **Unkeyed turns / spontaneous runs:** Set `UnkeyedTurns: true` if native events lack stable receipt keys. If independent runs can also start on the same writer, set `SpontaneousRuns: true` and implement `driver.TurnWatermarker` (like Pi): leave `Receipt.TurnID` empty, record the latest primary write that could have triggered a run in `TurnStarted.Event.AfterPrompt` at frame ingress (excludes pre-write runs only; never proves acceptance), and publish each lifecycle edge's `Seq` before offering an idle sample so the actor settles in order. A competing run invalidates the outcome, not the receipt; display IDs do not establish ownership.
- **Late turn receipts:** Set `LateTurnReceipt: true` if an interrupted `Send` can still return a native turn ID (like Codex).
- **Stream EOF & cleanup:** Pick `EOF` among `driver.RetainOnEOF` (default: fail and keep slot), `driver.ReleaseOnEOF` (Codex: fail and release unless already closing), or `driver.FencedReleaseOnEOF` (Pi, Antigravity CLI: fold `driver.BindingExited` into EOF and fence through cleanup); pair with `FenceCleanupFailure: true` when failed cleanup must keep the slot fenced.
- **Unwatched retirement:** Enable `RetireUnwatched` only when native writer semantics specifically require it.

<a id="routing-models-and-speed"></a>
<a id="history-titles-and-reconciliation"></a>

#### History, catalogs, and reconciliation

Set `driver.LiveFrame.WindowStart` to the first possible message ordinal in a rolling window (initially 1, or 0 for nonrolling sources). Do not restart `MessageIndex`. The previously displayed, unverified prefix has a separate budget of 8192 rows and 8 MiB of payload. The daemon shortens older tool output before evicting rows, preferring to keep user input. This display offset is not a native cursor or evidence for receipts or forks.

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.LiveCatalog` | `LiveModels` | [driver.go](../internal/daemon/driver/driver.go) | Live model catalog on an owned binding without spawning a process; when implemented, live checks use `LiveModels` exclusively without falling back to cold `Driver.Models` on failure, and otherwise use cold `Driver.Models`. |
| `driver.LiveCatalogContext` | `CatalogContext` | [driver.go](../internal/daemon/driver/driver.go) | Adds a current-model hint within the same probe budget, preserving cancellation and deadline. A hint cannot authorize a write. |
| `driver.LiveHistoryReader` | `ReadLiveHistory` | [driver.go](../internal/daemon/driver/driver.go) | Reads current history directly from an owned live binding. |
| `driver.TurnUserProvider` | `UserCursors` | [live.go](../internal/daemon/driver/live.go) | Provides user cursors in native prompt order for display only, never as delivery evidence. |
| `driver.TitleReader` / `driver.CachedTitleReader` | `ReadTitles`, `CachedTitle` | [titles.go](../internal/daemon/driver/titles.go) | Read-only display titles for catalog pages (never persisted in the logical index). |
| `driver.TurnEvidenceReader` | `ReadTurnEvidence` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | Cold observation of a persisted turn receipt without starting a writer (`driver.ReceiptEvidence`, Codex). |
| `driver.IdleProver` / `driver.IdleProof` | `AcquireIdle` / `Check`, `Close` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | Storage-backed idle proof spanning observation and commit (`driver.BranchEvidence` / `driver.ReceiptEvidence`). |
| `projectedReader` | `ReadProjectedSpan` | [route_history.go](../internal/daemon/route_history.go) | Rich display projection (tool output, reasoning, images) beyond disclosure-safe `Record.Text`. |
| `incrementalDriver`, `metadataProbe`, `identifiedRoot` | `NewMetadataWalk`, `ProbeMetadata`, `DiscoveryFingerprint` | [scanner.go](../internal/daemon/catalog/scanner.go) | Single-pass catalog scan, absent-entry probe, and storage-root fingerprint revalidation (namespace comes from `Driver.Namespace`). |

> **Recovery limitation without native reconciliation:** Minimal backends that omit `Factory.Index.IdleEvidence` (`driver.ReceiptEvidence` / `driver.BranchEvidence`) and the matching `driver.IdleProver` / `driver.TurnEvidenceReader` cannot automatically lift a delivery fence on cold open or exit once an operation enters `unknown` or `accepted` / `terminal_unknown`. `operations.acknowledge` ends client waiting while retaining `operations.tail_fenced`, so operations like `session.handoff` may still return `reconciliation_required`. The old receipt alone does not block new submissions; never resend automatically.

#### Session actions and dialogs

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.Responder` | `Answer` | [dialog.go](../internal/daemon/driver/dialog.go) | Delivers replies to approvals, prompts, and questionnaires; must validate adapter-owned `Dialog.ID`, scope, and expiry, deny unsupported requests at source, and return `driver.ErrAnswerNotWritten` only when definitely unwritten and still pending. |
| `driver.Forker` | `Fork` | [fork.go](../internal/daemon/driver/fork.go) | Forks from a user turn cursor on the driver and/or live binding; a live binding without `Forker` never falls back to cold `Fork`. |
| `driver.Compactor` | `CompactWritten` | [actions.go](../internal/daemon/driver/actions.go) | Native context compaction closing `written` at the write boundary. |
| `driver.CommandSource` | `Commands` | [actions.go](../internal/daemon/driver/actions.go) | Lists live session slash commands, including directory extensions. |
| `driver.CommandPreviewer` | `PreviewCommands` | [actions.go](../internal/daemon/driver/actions.go) | Optional. Lists commands by instance and working directory without creating or waking a session. |

#### Handoff, quota, and trust

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.PublicHistory` | `PublicRecord` | [driver.go](../internal/daemon/driver/driver.go), [native_handoff.go](../internal/daemon/native_handoff.go) | Filters branch-authenticated text for read-only `session.handoff` drafts. |
| `driver.AccountProvider` / `driver.UsageProvider` | `Accounts`, `UsageProviders`, `UsageFor` | [usage.go](../internal/daemon/driver/usage.go) | Read-only account and plan-quota snapshots; never open sessions, take writers, or refresh tokens. |
| `driver.DirectoryTrustProvider` | `DirectoryTrustScope` | [dialog.go](../internal/daemon/driver/dialog.go) | Pointer-equality guarded approval trust opt-in (Codex, Antigravity CLI): top-level `trustAll`/`trustedDirectories` highest, then `backendTrust.<kind>`, plus in-memory `trustSession`. |

#### Storage roles

Storage write authority is **assembly-gated** through `Factory.Storage` ([factory.go](../internal/daemon/backend/factory.go)), matching only the concrete driver pointer (e.g. `*pi.Driver`, `*codex.Driver`) so wrapper structs cannot inherit write authority via promoted methods:

- **`Storage.Files` -> `nativeFileStore`** ([logical_alias.go](../internal/daemon/logical_alias.go)): granted only via `fileStore` in [backends.go](../internal/daemon/backends.go), giving Pi single-file history and file mutation authority.
- **`Storage.Deletion` -> `nativeDeleter`** ([logical_delete.go](../internal/daemon/logical_delete.go)): granted only via `deletionStore` in [backends.go](../internal/daemon/backends.go), allowing Codex thread/descendant deletion and Antigravity CLI full-ID cleanup.

### Factory and discovery

- **Filename convention (critical):** Every linked backend **must** live in `internal/daemon/backend/<kind>.go` and call `register(Factory{...})` in `init()`. [factory_test.go](../internal/daemon/backend/factory_test.go), [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go), and [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) scan `internal/daemon/backend/*.go` (excluding `factory.go`, `index.go`, `*_test.go`) to discover kinds automatically. Filenames and factories must match one to one. Put shared code in subpackages, not extra root files.
- **Factory contract ([factory.go](../internal/daemon/backend/factory.go)):** Declares `Kind`, `Name`, `Implicit`, `Detect`, `Capabilities`, `Projection`, `Index`, `Tools`, `CustomNames`, `ToolHook`, `Check`, and unexported `args`/`configure`/`storage`. `configure` takes `backend.Options` and returns `backend.Result`, doing only local path checks and in-memory construction without probing remotes or starting writers. `backend.IndexFormat()` ([index.go](../internal/daemon/backend/index.go)) aggregates every `Factory.Index` (`driver.IndexPolicy` with `LocatorPolicy`, `NativeMutation`, `MissingDeletion`, `IdleEvidence` in [index.go](../internal/daemon/driver/index.go)) into `driver.IndexFormat`.
- **Projection flags (`Factory.Projection`):** Describe offline read and event shape and never authorize opening, writing, or settling: `RecordedContext` verifies context usage against a complete native branch; `EventualHistory` signals cold metadata can lag the writer's stable cursor; `LiveContext` limits context usage to live token observations; `TurnProgress` derives working progress from keyed events rather than native frames; `FirstCallKnown` is set only when accepting a turn establishes its first model call (never counting tools or usage updates).
- **Auto-discovery and overrides ([backends.go](../internal/daemon/backends.go)):** When [mogud.json](configuration.md#mogudjson) omits `backends`, the single `Implicit: true` factory (`pi`) is enabled plus any optional factory whose `Detect()` returns `true` while `--auto-backends` is on (default), skipping candidates that fail configuration, have `Health != driver.Ready`, or collide on canonical `Root`. Any explicit `backends` array (even `[]`) disables auto-discovery. `--backend-bin ID=BIN`, `--backend-root ID=ABS_DIR`, and `--backend-arg ID=VALUE` override only already-enabled instances and never discover one. `Factory.Check` powers `mogud doctor` read-only. Neither implicit enablement nor discovery selects a draft model; clients fall back in catalog order.
- **Per-instance tool disabling ([backend_tools.go](../internal/daemon/backend_tools.go)):** `Factory.Tools` backs `backend.tools` and `backend.setToolDisabled`, persisted per `(instanceId, kind)` in `backend-tools.json`; with `Factory.CustomNames`, `Tools` are suggestions and any valid name is accepted. Optional `Factory.ToolHook` manages native hooks (each shared file is read once per settings response; unready hooks move editable values into `pending` while top-level fields stay read-only; readiness is rechecked before launching the writer and exclusions are passed only when ready; only explicitly confirmed `backend.setToolHook` writes native files, with destination/template/backup/conflict checks owned by the adapter). Saved exclusions are snapshotted into `OpenRequest.DisabledTools` before opening a writer.

### Reference adapters (Pi, Codex, and Antigravity CLI)

| Aspect | Pi ([pi.go](../internal/daemon/backend/pi.go), `backend/pi/`) | Codex ([codex.go](../internal/daemon/backend/codex.go), `backend/codex/`) | Antigravity CLI ([agy.go](../internal/daemon/backend/agy.go), `backend/agy/`) |
| --- | --- | --- | --- |
| Storage & index | Single-file JSONL; `Storage.Files: true`; `driver.BranchEvidence`; `Projection{RecordedContext: true}` | App Server stdio JSON-RPC; `Storage.Deletion: true`; `driver.ReceiptEvidence`; `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}` | `Storage.Deletion: true` via `agy conversations clean` only; read-only SQLite + protobuf and `brain/<id>/.user_uploaded/` raster sidecars (`backend/agy/store/`, `antigravity-cli` only); `Detect` requires `agy` and existing CLI dir; `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}` |
| Process model | One supervised RPC process per writer; cold reads parse JSONL directly | Dedicated writer subprocess per session; short-lived 30s metadata subprocesses ([driver.go](../internal/daemon/backend/codex/driver.go)) for cold reads | Dedicated `agy acp` subprocess + `driver.RequestRunner`; cold `Models` runs `agy models`, cold history reads SQLite |
| Process cleanup | Linux child subreaper (`/proc/self/exe`, `argv[0] = "mogud-pi-reaper"`, `PR_SET_CHILD_SUBREAPER`) with stdio direct to `mogud` ([supervisor_linux.go](../internal/daemon/backend/pi/runtime/supervisor_linux.go)) | `Setpgid: true` + `procutil` `waitid(WNOWAIT)` / group `SIGKILL` ([procutil.go](../internal/daemon/backend/procutil/procutil.go), [proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go), [observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)); `BackgroundIdle` checks `thread/loaded/list` ([binding.go](../internal/daemon/backend/codex/binding.go)) | `Setpgid: true` + `procutil` ([client.go](../internal/daemon/backend/agy/client.go), [binding.go](../internal/daemon/backend/agy/binding.go)), `EOF: driver.FencedReleaseOnEOF`, `FenceCleanupFailure: true`, best-effort `session/close` checkpoint, SQLite `not_fully_idle` `BackgroundIdle` check |
| Tool switches & approvals | `CustomNames: true`; allowlisted `StartupArgs` merging `--exclude-tools` / `-xt` with `OpenRequest.DisabledTools` ([args.go](../internal/daemon/backend/pi/args.go)) | 5 native switches (`shell_tool`, `request_user_input`, `update_plan`, `view_image`, `web_search` in [capabilities.go](../internal/daemon/backend/codex/capabilities.go)); built-in `@host` collab card ([card-collab.json](../internal/daemon/backend/tooldefs/codex/card-collab.json)) | `CustomNames: true`; [optional tool hook](configuration.md#antigravity-cli-tool-switches) reads exact names from `MOGU_AGY_DISABLED_TOOLS`; allowlisted `StartupArgs` (`--disable-telemetry`, `--sandbox`, [args.go](../internal/daemon/backend/agy/args.go)); one-time dialogs only (`allow_once`/`reject_once`, strict `sessionId` and pre-filter `optionId` uniqueness, `CanApproveOnce: true` only for one unambiguous `allow_once` + `toolCallId` in an active turn, `DirectoryTrustScope` opt-in for tiered and session trust) |
| Questionnaires (`ask_question`) | Ephemeral `--extension` + `0600` `connection.json` to loopback MCP; temp dir deleted on exit ([mcp.go](../internal/daemon/backend/pi/mcp.go)) | Native `item/tool/requestUserInput` ([questions.go](../internal/daemon/backend/codex/questions.go)) + ephemeral `"mogu_<rand>"` stdio MCP config and approval fence ([mcp.go](../internal/daemon/backend/codex/mcp.go)); see [Backend questionnaire integration](architecture.md#backend-questionnaire-integration) | Native ACP `elicitation/create` (`mode: "form"`, keeps `mcpServers: []`, never calls `OpenRequest.IssueMCP`, [elicitation.go](../internal/daemon/backend/agy/elicitation.go)) |

Implementation caveats and edge cases:

- **Descendant reaping limits.** Never make `mogud` itself a subreaper (Pi isolates one per writer on Linux). `waitid(WNOWAIT)` via `procutil` avoids blocking on stdout-inheriting children, but signaling the process group with `SIGKILL` before reaping the leader cannot reach descendants that left the group. Use `procutil.RunGroup` for short commands; `WaitDelay` bounds pipe draining, not descendant lifetime.
- **Credential and approval isolation.** Never pass MCP credentials via argv, env, or persistent config (Pi uses temporary `0600` `connection.json`; Codex sends them only over private stdio `thread/start`/`thread/resume`). Keep `CanApproveOnce: false` and omit `_meta` on Codex MCP elicitation replies; trust rules never auto-answer ordinary questionnaires on any backend (see [Backend questionnaire integration](architecture.md#backend-questionnaire-integration)).
- **Handle eventual readback without retrying `Send`.** With `Projection{EventualHistory: true}`, use `driver.AwaitReadback` ([readback.go](../internal/daemon/driver/readback.go)) for read-only retries and never replay writes.
- **Antigravity CLI usage and cold titles.** In 1.6.4, `usage_update._meta.antigravity.turnUsage` and `session/prompt` `result.usage` report the same request totals: accept only snapshots with zero/absent `cachedWriteTokens` and `totalTokens = inputTokens + cachedReadTokens + outputTokens`, never double-count `thoughtTokens`, and keep `used`/`size` for context only (a second prompt has no atomic target-turn check). Startup lists read only the in-memory title cache; on a miss, a read-only background lookup verifies CLI identity and working directory, preferring native title -> first user input within the first 32 steps (≤ 64 KiB payload) -> native preview, yielding empty if identity is unverified or metadata exceeds 1 MiB, then emitting `sessions.changed` without opening writers or persisting titles.

#### Shared adapter helpers

- **`internal/daemon/backend/activity`** ([reader.go](../internal/daemon/backend/activity/reader.go)): cancellable reader (`Cancellable`), bounded JSONL reader (`ReadLine`), inode-checked regular-file visitor (`VisitRegular`).
- **`internal/daemon/backend/fsutil`** ([root.go](../internal/daemon/backend/fsutil/root.go), [json.go](../internal/daemon/backend/fsutil/json.go), [trust_unix.go](../internal/daemon/backend/fsutil/trust_unix.go)): `os.OpenRoot` symlink-free bounded reads (`ReadRootFile`), canonical digests (`CanonicalJSONDigest`, `DigestStrings`), Unix trusted-root/ownership checks (`ResolveTrustedPath`, `CheckTrustedRoot`, `CheckDirOwned`, `CheckRegularOwned`).
- **`internal/daemon/backend/procutil`** ([procutil.go](../internal/daemon/backend/procutil/procutil.go), [proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go), [observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)): process-group setup/cleanup (`SetGroup`, `KillGroup`, [`RunGroup`](../internal/daemon/backend/procutil/run.go)) and leader-exit observation (`ObserveExit`).
- **`internal/daemon/backend/questionnaire`** ([form.go](../internal/daemon/backend/questionnaire/form.go), [questions.go](../internal/daemon/backend/questionnaire/questions.go)): backend-agnostic multi-step questionnaire state machine (`Form`) and writer-serialized MCP pump (`Inbox`).
- **`internal/daemon/backend/tooldefs`** ([files.go](../internal/daemon/backend/tooldefs/files.go)): embedded data-only `*/tools.json` and `*/card-*.json` assets loaded by `internal/daemon/toolview` ([defaults.go](../internal/daemon/toolview/defaults.go)).

### Adding a new backend

1. **Implement the adapter package.** Create `internal/daemon/backend/<kind>/` implementing `driver.Driver`, `driver.Binding`, `driver.Capabilities`, `driver.ExecutionPolicy`, and only the optional interfaces cleanly supported natively; add compile-time assertions (`var _ driver.<Interface> = ...`) in `capabilities.go` and preserve cold-read, `Receipt.State`, `Input.ConfirmSettings`, and `Close()` invariants.
2. **Register the factory file.** Add `internal/daemon/backend/<kind>.go` calling `register(Factory{...})` in `init()`, setting `Kind`, `Name`, optional `Detect` (never `Implicit: true`), `Check`, `Index`, `Projection`, `Storage` (matching only the concrete driver pointer), and `Tools`/`CustomNames`.
3. **Add embedded tool definitions.** Create `internal/daemon/backend/tooldefs/<kind>/tools.json` (required for [tool views](tool-views.md#english) to accept `<kind>`; set `{"qualifiedNames":true}` for `server/tool` addressing) and optional `card-*.json` `@host` templates.
4. **Wire questionnaires (optional).** Map native prompt protocols onto `questionnaire.Form`; otherwise hook `OpenRequest.IssueMCP` ([mcp.go](../internal/daemon/mcp.go)) and `questionnaire.Inbox` onto `writerMCP`, revoking grants on launch failure/exit/`Close()` and honoring `OpenRequest.DisabledTools`.
5. **Verify configuration and diagnostics.** Reusing existing capabilities and `ExecutionPolicy` requires zero changes to neutral daemon core, TUI, or Web production code; verify `"driver": "<kind>"` in `mogud.json`, `--backend-bin`/`--backend-root`/`--backend-arg`, and `mogud doctor`.
6. **Add fake fixtures and run guards.** Add an isolated fake process under `tests/`, wire `drivertest.RunContract` under `internal/daemon/backend/<kind>/`, and run the verification commands below.

### Conformance testing

- **Adapter contract suite:** `drivertest.RunContract(t, fixture)` ([contract.go](../internal/daemon/driver/drivertest/contract.go)) runs five neutral scenarios against every adapter fixture (see [codex/contract_test.go](../internal/daemon/backend/codex/contract_test.go), [agy/contract_test.go](../internal/daemon/backend/agy/contract_test.go), [pi/driver_test.go](../internal/daemon/backend/pi/driver_test.go)):
  - `cold-open-send-stop`: verifies `Driver.Namespace` matches keys; cold `ReadHistory` returns seeded leaf, `Through`, `Fingerprint`; `Resume` `Open` preserves `{Key, Epoch}` and emits `IdentityReady` first; optional `driver.IdleChecker` / `driver.LiveHistoryReader` / `driver.LiveCatalog` work before send; `Send` / `driver.WriteBarrier.SendWritten` / `driver.RequestRunner.StartRequest` (closing `written`) resolves to `Accepted` with valid `Disposition` or terminal `Outcome` (for `Started`, keyed backends return non-empty `TurnID`, unkeyed backends implement `driver.IdleChecker`); `Stop` succeeds and `Close()` closes `Events()` before returning (valid attribution, strictly increasing `Seq`, valid `TurnEnded.Outcome`) and is idempotent.
  - `create-close`: fresh `Open` allocates a non-empty `Key.ID` in `Namespace` and emits `IdentityReady` first; `Close()` is idempotent and closes `Events()`; post-close sends fail with `NotWritten` / `RequestNotWritten` (closing `written`), and `Stop` plus optional `ConfirmIdle` / `ReadLiveHistory` / `LiveModels` reject calls.
  - `missing-cold-session`: cold `ReadHistory` on a well-formed absent key returns `driver.ErrNotFound`.
  - `cold-reads`: `Discover` pages the seeded session, `CWD`, and matching `Namespace`; `Models` returns unique non-empty model IDs; `ReadHistory` validates `Through`/`Fingerprint` (`driver.ErrHistory` on stale fingerprint or missing `Through`); canceled contexts return `context.Canceled`.
  - `write-barrier`: with optional `Fixture.HoldAck`, `drivertest.VerifyWriteBarrier` proves `written` closes before blocking on ACK/completion, `Stop` runs while blocked, and release resolves to `Accepted`.
- **Daemon wiring tests:** Use the in-memory fake driver ([fake.go](../internal/daemon/driver/drivertest/fake.go)) to test execution policies, receipts, idle release, and handoffs without spawning binaries.
- **Verification commands:** Run after adding or renaming a kind (see [Testing guide](testing.md#english) for isolated environments and tiered checks):

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```
