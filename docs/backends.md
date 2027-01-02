# 后端接入指南 / Backend integration guide

## 简体中文

[English](#english) · [文档](../README.md#文档) · [接入检查单](#新增后端检查单) · [接口](#核心接口) · [工厂](#工厂注册与发现) · [参考实现](#参考实现picodex-与-antigravity-cli) · [测试](#一致性测试)

只需使用现有工具？看[选择后端](configuration.md#选择后端)。改派发、结算或回收前先读[会话模型与投递账本](architecture.md#会话模型与投递账本)。

### 同级后端模型

`pi`、`codex`、`agy` 与新增适配器都在 `internal/daemon/backend/`。服务核心、终端和 Web 只看 `driver.Capabilities`、`Factory.Projection`、`Factory.Storage` 和可选接口，不特判后端或提供方。[架构守卫](architecture.md#模块与依赖边界)强制检查。[假驱动](testing.md#沙箱隔离)不注册到生产。

### 新增后端检查单

1. 在 `internal/daemon/backend/<kind>/` 实现 `driver.Driver`、`driver.Binding`，声明 `driver.Capabilities` 和 `driver.ExecutionPolicy`。只实现有可靠证据的可选能力，在 `capabilities.go` 加 `var _ driver.<Interface> = ...` 编译期断言。
2. 在同级 `<kind>.go` [注册工厂](#工厂注册与发现)。不要设 `Implicit: true`。存储写权限只授予具体驱动指针。
3. 加 `internal/daemon/backend/tooldefs/<kind>/tools.json` 让[工具视图](tool-views.md)识别后端。`server/tool` 寻址设 `{"qualifiedNames":true}`。内置 `@host` 模板用 `card-*.json`。
4. 原生问卷映射到 `questionnaire.Form`。如需本机 MCP，通过 [`OpenRequest.IssueMCP`](../internal/daemon/mcp.go) 和 `questionnaire.Inbox` 接入 `writerMCP`。遵守 `OpenRequest.DisabledTools`，启动失败、退出或 `Close()` 时撤权。
5. 验证 `mogud.json` 的 `"driver": "<kind>"`、实例参数及 `mogud doctor`。复用已有能力时不用改核心或客户端。
6. 在 `tests/` 加隔离假进程，适配包运行 [`drivertest.RunContract`](#一致性测试)。

### 核心接口

[`driver.go`](../internal/daemon/driver/driver.go) 定义两个必需接口：

| 接口 | 方法 |
| --- | --- |
| `driver.Driver` | 内嵌 `driver.HistoryReader`（`ReadHistory`）。`Namespace` 返回稳定非空存储作用域，`Models` 返回冷态 `[]driver.RouteModel`，另实现 `Discover` 和 `Open` |
| `driver.Binding` | 一个活跃写者代次。`Source()` 返回 `{Key, Epoch}`（`driver.NativeKey` 与递增代次）；另有 `Send(ctx, Input) (Receipt, error)`、`Stop(ctx)`、`Events() <-chan Event`、`Close()` |

**读写边界**

- `ReadHistory`、`Discover`、`Models` 不启动、恢复或依赖写者，不改原生存储。`Open` 仅在确定从未尝试创建时返回 `driver.ErrCreateNotWritten`。
- 写前核验提供方、模型、思考、速度与图片能力。通过才调用 `Input.ConfirmSettings`，不满足返回 `NotWritten`，不降级。Pi 调设置器前先落 `-1` 围栏，回读后按确切 `driver.NativeKey` 确认。恢复须核对身份和设置漂移，不采信客户端偏好。

**投递证据**

- `Receipt.State` 区分 `Accepted`、`Rejected`、`NotWritten`、`Unknown`；`Disposition` 区分 `Started` 和 `Handled`。超时、取消、传输错误或意外排队不能证明没写。证据不足返 `Unknown`，包装 `driver.ErrDeliveryUnknown`。保留围栏，不按文本猜测或重发。
- `Accepted` + `Started` 时默认 `ExecutionPolicy{UnkeyedTurns: false}`。`Receipt.TurnID` 非空，须通过 `driver.ValidReceiptToken`（≤1024 ASCII 字节，字母、数字或 `_:-./+@=`），匹配 `TurnEnded.TurnID`。仅 `UnkeyedTurns: true` 且实现 `driver.IdleChecker` 可省略。证据无法入账时控制器按 `Unknown` 处理。

**事件和关闭**

- `driver.Event` 带固定 `Source` 和严格递增 `Seq`。`driver.TurnEnded` 的 `Event.Outcome` 取 `driver.TurnCompleted`、`driver.TurnFailed`、`driver.TurnInterrupted` 或 `driver.NoTurnEvidence`。`Event.Text` 只作诊断；缺证据保持 `accepted` / `terminal_unknown`。
- `DisplayUpdate` 只用归属明确的原生投影，不传原始帧、不明回显、累加 Token 增量或本机路径。图片只用经验证的内联数据。`Live` / `State` 不是回执。
- `Open` 失败先清理。清理未完成才同时返回绑定和错误，只能重试 `Close`，不得发送。核验后才提供 `Source.Key`，身份不明按实例隔离。
- [`Close()`](../internal/daemon/binding_close.go) 幂等，中断阻塞调用并关闭 `Events()`。只有 `nil` 或精确的 `driver.ErrUnconfirmedExit` 证明已回收，后者不证明存储可信。其他错误（含包装或合并）保留写者槽，允许重试清理，不重复逻辑关闭或释放替代写者。

[`execution.Session.Actions(driver.Capabilities)`](../internal/daemon/execution/controller.go) 取[工厂声明](../internal/daemon/driver/registry.go)与活跃绑定接口的交集。运行中注入见[路由提交](protocol.md#路由提交)。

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

[`Factory.Storage`](../internal/daemon/backend/factory.go) 仅匹配具体指针（如 `*pi.Driver`、`*codex.Driver`），包装类型不能靠方法提升获得写权限。[装配层](../internal/daemon/backends.go)分两种授权：

- `fileStore`：[`Storage.Files` → `nativeFileStore`](../internal/daemon/logical_alias.go)，Pi 单文件读取与变更。
- `deletionStore`：[`Storage.Deletion` → `nativeDeleter`](../internal/daemon/logical_delete.go)，Codex 删除线程和子线程，Antigravity CLI 按完整会话 ID 清理。

### 工厂注册与发现

**一个文件一个工厂。** 在 `internal/daemon/backend/<kind>.go` 的 `init()` 调用 `register(Factory{...})`。测试扫描 `internal/daemon/backend/*.go`，排除 `factory.go`、`index.go`、`*_test.go`。共享代码放子包。见[工厂测试](../internal/daemon/backend/factory_test.go)。

| [工厂字段](../internal/daemon/backend/factory.go) | 职责 |
| --- | --- |
| `Kind`、`Name`、`Implicit`、`Detect`、`Check` | 注册、发现和 `mogud doctor` 只读检查 |
| `Capabilities`、`Projection`、`Index` | 能力、展示和索引策略。`backend.IndexFormat()` [汇总](../internal/daemon/backend/index.go)每个 `Factory.Index` 的 [`driver.IndexPolicy`](../internal/daemon/driver/index.go)（`LocatorPolicy`、`NativeMutation`、`MissingDeletion`、`IdleEvidence`）生成 `driver.IndexFormat` |
| `Tools`、`CustomNames`、`ToolHook` | 内置工具、自定义名称、可选原生 Hook |
| `args`、`configure`、`storage` | `configure` 从 `backend.Options` 得到 `backend.Result`。只查本地路径和构造内存对象，不探测远端、不开写者 |

**`Factory.Projection` 只描述展示，不授权打开、写入或结算：**

- `RecordedContext` 按完整原生分支核验用量；`EventualHistory` 允许冷读元数据落后稳定游标；`LiveContext` 仅用活跃 Token 观测。
- `TurnProgress` 按带键事件推导进度；只有受理即能确认首次模型调用时才设 `FirstCallKnown`，工具或用量更新不算调用。

**[发现](../internal/daemon/backends.go)：** [配置](configuration.md#服务端配置mogudjson)省略 `backends` 时启用唯一隐式工厂 `pi`。默认 `--auto-backends` 还加入 `Detect()` 为真、配置成功、`Health == driver.Ready` 且规范 `Root` 不冲突的实例。显式列表（含 `[]`）关闭发现。`--backend-bin ID=BIN`、`--backend-root ID=ABS_DIR`、`--backend-arg ID=VALUE` 只覆盖已启用项。发现不选模型，客户端按目录顺序回退。

**[工具开关](../internal/daemon/backend_tools.go)：** `Factory.Tools` 驱动 `backend.tools`、`backend.setToolDisabled`，按 `(instanceId, kind)` 写 `backend-tools.json`。启用 `Factory.CustomNames` 后列表只作建议。`Factory.ToolHook` 每次读设置只检查一次共享文件；未就绪时可编辑项放 `pending`，顶层只读。开写者前复核，就绪才传 `OpenRequest.DisabledTools`。只有明确确认的 `backend.setToolHook` 可改原生文件，适配器负责路径、模板、备份和冲突检查。

### 参考实现（Pi、Codex 与 Antigravity CLI）

#### Pi 适配器

[`pi.go`](../internal/daemon/backend/pi.go) · [`backend/pi/`](../internal/daemon/backend/pi/)

- 单文件 JSONL 冷读。`Storage.Files: true`、`driver.BranchEvidence`、`Projection{RecordedContext: true}`。
- 每写者一个 RPC 进程。Linux [专属 subreaper](../internal/daemon/backend/pi/runtime/supervisor_linux.go) 用 `/proc/self/exe`、`argv[0] = "mogud-pi-reaper"`、`PR_SET_CHILD_SUBREAPER`，stdio 直连 `mogud`。不要让服务本身当 subreaper。
- `CustomNames: true`。[`StartupArgs` 允许列表](../internal/daemon/backend/pi/args.go)合并 `--exclude-tools` / `-xt` 和 `OpenRequest.DisabledTools`。[`ask_question`](../internal/daemon/backend/pi/mcp.go) 用临时 `--extension` 和 `0600` `connection.json`，退出删除。

#### Codex 适配器

[`codex.go`](../internal/daemon/backend/codex.go) · [`backend/codex/`](../internal/daemon/backend/codex/)

- 每会话专用 App Server stdio JSON-RPC 写者，[冷读元数据进程](../internal/daemon/backend/codex/driver.go)限 30 秒。`Storage.Deletion: true`、`driver.ReceiptEvidence`、`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}`。
- `Setpgid: true` + `procutil`。[`BackgroundIdle`](../internal/daemon/backend/codex/binding.go) 查 `thread/loaded/list`。
- [工具开关](../internal/daemon/backend/codex/capabilities.go)：`shell_tool`、`request_user_input`、`update_plan`、`view_image`、`web_search`。内置 `@host` [协作卡片](../internal/daemon/backend/tooldefs/codex/card-collab.json)。
- [原生问卷](../internal/daemon/backend/codex/questions.go)用 `item/tool/requestUserInput`。[MCP](../internal/daemon/backend/codex/mcp.go) 仅经私有 stdio 的 `thread/start` / `thread/resume` 下发临时 `"mogu_<rand>"`。`CanApproveOnce: false`，回复省略 `_meta`，禁止持久授权。

#### Antigravity CLI 适配器

[`agy.go`](../internal/daemon/backend/agy.go) · [`backend/agy/`](../internal/daemon/backend/agy/)

- `Detect` 要求 `agy` 和 `antigravity-cli` 目录存在。[`backend/agy/store/`](../internal/daemon/backend/agy/store/) 只读 SQLite、Protobuf 及 `brain/<id>/.user_uploaded/` 光栅图。`Storage.Deletion: true` 仅用 `agy conversations clean`。`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}`。
- 每会话一个 [`agy acp` 进程](../internal/daemon/backend/agy/client.go)和 `driver.RequestRunner`。冷 `Models` 调 `agy models`，不能原子核验二次发送的目标轮次。`Setpgid: true` + `procutil`，`EOF: driver.FencedReleaseOnEOF`、`FenceCleanupFailure: true`。[关闭前](../internal/daemon/backend/agy/binding.go)尽力 `session/close` 刷盘，`BackgroundIdle` 看 SQLite `not_fully_idle`。
- `CustomNames: true`。[可选 Hook](configuration.md#antigravity-cli-工具开关) 用 `MOGU_AGY_DISABLED_TOOLS` 传精确名。[`StartupArgs`](../internal/daemon/backend/agy/args.go) 允许 `--disable-telemetry`、`--sandbox`。
- 仅 `allow_once` / `reject_once`，核对 `sessionId` 和过滤前 `optionId` 唯一性。仅活跃轮次单一 `allow_once` + `toolCallId` 置 `CanApproveOnce: true`，按 `DirectoryTrustScope` 接入信任。[原生 ACP](../internal/daemon/backend/agy/elicitation.go) 只用 `elicitation/create` 的 `mode: "form"`。**固定 `mcpServers: []`，不调用 `OpenRequest.IssueMCP`。**
- 1.6.4 的 `usage_update._meta.antigravity.turnUsage` 和 `session/prompt` 的 `result.usage` 是同请求累计快照。只采纳 `cachedWriteTokens` 为零或缺失且 `totalTokens = inputTokens + cachedReadTokens + outputTokens` 的值。`thoughtTokens` 不重复计入输出，`used` / `size` 只用于上下文。
- 启动列表标题只看缓存。未命中时后台核实身份和工作目录，依次取原生标题、前 32 步首条用户输入（载荷 ≤64 KiB）、原生预览。身份不明或元数据字段 >1 MiB 返回空。完成发 `sessions.changed`，不启写者、不落索引。

#### 共享适配辅助包

| `internal/daemon/backend/` 下的包 | 用途 |
| --- | --- |
| [`activity`](../internal/daemon/backend/activity/reader.go) | `Cancellable` 可取消读取、`ReadLine` 有界 JSONL、`VisitRegular` 验 inode |
| [`fsutil`](../internal/daemon/backend/fsutil/) | `os.OpenRoot` 下 `ReadRootFile` 有界无符号链接读取；`CanonicalJSONDigest`、`DigestStrings`；`ResolveTrustedPath`、`CheckTrustedRoot`、`CheckDirOwned`、`CheckRegularOwned` 验路径与属主 |
| [`procutil`](../internal/daemon/backend/procutil/) | `SetGroup`、`KillGroup`、短命命令 [`RunGroup`](../internal/daemon/backend/procutil/run.go)，`ObserveExit` 观察主进程退出 |
| [`questionnaire`](../internal/daemon/backend/questionnaire/) | `Form` 多步问卷和 `Inbox` 写者串行 MCP 问卷泵 |
| [`tooldefs`](../internal/daemon/backend/tooldefs/files.go) | 嵌入 `*/tools.json` 与 `*/card-*.json`，由 [`internal/daemon/toolview`](../internal/daemon/toolview/defaults.go) 加载 |

- `waitid(WNOWAIT)` 避免继承 stdout 导致阻塞。组长回收前的进程组 `SIGKILL` 不覆盖离组后代。`WaitDelay` 只限排空管道时间。
- MCP 凭据不进 argv、环境或持久配置。[信任不代答问卷](architecture.md#各后端问卷接入方式)。
- `Projection{EventualHistory: true}` 允许用 [`driver.AwaitReadback`](../internal/daemon/driver/readback.go) 重试读取，**不重放 `Send`**。

### 一致性测试

[`drivertest.RunContract(t, fixture)`](../internal/daemon/driver/drivertest/contract.go) 覆盖五组场景。参考 [Codex](../internal/daemon/backend/codex/contract_test.go)、[Antigravity CLI](../internal/daemon/backend/agy/contract_test.go)、[Pi](../internal/daemon/backend/pi/driver_test.go)。

| 场景 | 验证 |
| --- | --- |
| `cold-open-send-stop` | `Driver.Namespace` 与键一致；核验种子叶、`Through`、`Fingerprint`。`Resume` 保持 `{Key, Epoch}`，先发 `IdentityReady`。发送前查可选 `driver.IdleChecker`、`driver.LiveHistoryReader`、`driver.LiveCatalog`。验证 `Send` / `driver.WriteBarrier.SendWritten` / `driver.RequestRunner.StartRequest` 的 `written`、`Accepted`、`Disposition`、`TurnID` 或 `Outcome`，以及 `Stop`、事件归属、顺序与幂等关闭 |
| `create-close` | `Open` 分配非空 `Key.ID`，先发 `IdentityReady`。`Close()` 返回前关闭 `Events()`。再发须报错并返 `NotWritten` / `RequestNotWritten`、关闭 `written`。`Stop`、`ConfirmIdle`、`ReadLiveHistory`、`LiveModels` 也应拒绝 |
| `missing-cold-session` | 合法但不存在的键返回 `driver.ErrNotFound` |
| `cold-reads` | `Discover` 分页、`CWD`、`Namespace`、模型 ID 非空且唯一。`ReadHistory` 校验 `Through` / `Fingerprint`，过期或缺 `Through` 返回 `driver.ErrHistory`。取消返回 `context.Canceled` |
| `write-barrier` | 可选 `Fixture.HoldAck` 下，`drivertest.VerifyWriteBarrier` 验证 ACK / 终态阻塞前已关闭 `written`，期间能 `Stop`，放行返回 `Accepted` |

装配测试用[内存假驱动](../internal/daemon/driver/drivertest/fake.go)覆盖执行、回执、回收与交接。新增或重命名 kind 后按[测试指南](testing.md)验证：

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```

## English

<a id="backend-integration-guide"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Checklist](#adding-a-new-backend) · [Interfaces](#core-interfaces) · [Factory](#factory-and-discovery) · [Examples](#reference-adapters-pi-codex-and-antigravity-cli) · [Tests](#conformance-testing)

Using an existing tool? See [choosing backends](configuration.md#choosing-backends). Before changing dispatch, settlement, or release, read the [session model and delivery ledger](architecture.md#session-model-and-delivery-ledger).

### Peer backend model

`pi`, `codex`, `agy`, and new adapters belong in `internal/daemon/backend/`. The core, terminal, and Web check `driver.Capabilities`, `Factory.Projection`, `Factory.Storage`, and optional interfaces, never backend or provider names. [Architecture tests](architecture.md#module-boundaries) enforce this. Never register [fake drivers](testing.md#sandbox-isolation) in production.

### Adding a new backend

1. In `internal/daemon/backend/<kind>/` implement `driver.Driver` and `driver.Binding`. Declare `driver.Capabilities` and `driver.ExecutionPolicy`. Implement only capabilities with reliable evidence. Add `var _ driver.<Interface> = ...` assertions in `capabilities.go`.
2. [Register a factory](#factory-and-discovery) in sibling `<kind>.go`. Don't set `Implicit: true`. Grant storage writes only to concrete driver pointers.
3. Add `internal/daemon/backend/tooldefs/<kind>/tools.json` for [tool views](tool-views.md#english). For `server/tool` addressing use `{"qualifiedNames":true}`. Built-in `@host` templates use `card-*.json`.
4. Map native questionnaires to `questionnaire.Form`. For local MCP use [`OpenRequest.IssueMCP`](../internal/daemon/mcp.go) and `questionnaire.Inbox` with `writerMCP`. Respect `OpenRequest.DisabledTools`; revoke on failed startup, exit, and `Close()`.
5. Verify `"driver": "<kind>"` in `mogud.json`, instance flags, and `mogud doctor`. Reusing existing capabilities needs no core or client changes.
6. Add isolated fake processes in `tests/`. Run [`drivertest.RunContract`](#conformance-testing) in the adapter package.

### Core interfaces

[`driver.go`](../internal/daemon/driver/driver.go) defines two required interfaces:

| Interface | Methods |
| --- | --- |
| `driver.Driver` | Embeds `driver.HistoryReader` (`ReadHistory`). `Namespace` returns a stable, nonempty storage scope. `Models` returns cold `[]driver.RouteModel`. Also implement `Discover` and `Open` |
| `driver.Binding` | One active writer generation. `Source()` returns `{Key, Epoch}` (`driver.NativeKey` and increasing epoch). Also `Send(ctx, Input) (Receipt, error)`, `Stop(ctx)`, `Events() <-chan Event`, and `Close()` |

**Reads and writes**

- `ReadHistory`, `Discover`, and `Models` never start, resume, or require a writer or change native storage. `Open` returns `driver.ErrCreateNotWritten` only with proof creation wasn't attempted.
- Check provider, model, thinking, speed, and image capabilities before writing. Call `Input.ConfirmSettings` only on success. Reject mismatches as `NotWritten` without fallback. Pi persists a `-1` fence before native setters and confirms the exact `driver.NativeKey` after readback. Recovery checks native identity and settings drift, not client preferences.

**Delivery evidence**

- `Receipt.State`: `Accepted`, `Rejected`, `NotWritten`, or `Unknown`. `Disposition`: `Started` or `Handled`. Timeouts, cancellation, transport errors, or unexpected queueing can't prove non-delivery. Return `Unknown` wrapping `driver.ErrDeliveryUnknown` when uncertain. Keep fences. Don't match by text or resend.
- For `Accepted` + `Started` the default is `ExecutionPolicy{UnkeyedTurns: false}`. Nonempty `Receipt.TurnID` must pass `driver.ValidReceiptToken` (≤1024 ASCII bytes, letters, digits, or `_:-./+@=`) and match `TurnEnded.TurnID`. Omission requires both `UnkeyedTurns: true` and `driver.IdleChecker`. Unrecordable evidence becomes `Unknown`.

**Events and shutdown**

- Each `driver.Event` has fixed `Source` and strictly increasing `Seq`. `driver.TurnEnded` uses `Event.Outcome`: `driver.TurnCompleted`, `driver.TurnFailed`, `driver.TurnInterrupted`, or `driver.NoTurnEvidence`. `Event.Text` is diagnostic only. Missing evidence leaves `accepted` / `terminal_unknown`.
- `DisplayUpdate` includes attributed native projections only. No raw frames, unattributed echoes, cumulative token deltas, or local image paths. Use validated inline images. `Live` / `State` aren't receipts.
- Clean up failed `Open` first. Return both binding and error only for incomplete cleanup: retry `Close`, never send. Expose `Source.Key` only after verification. Isolate unknown identity by instance.
- Idempotent [`Close()`](../internal/daemon/binding_close.go) interrupts blocking calls and closes `Events()`. Only `nil` or exact `driver.ErrUnconfirmedExit` proves release; the latter doesn't prove storage integrity. Other errors (including wrapped or joined) keep the slot. Allow cleanup retries without repeating logical close or releasing a replacement writer.

[`execution.Session.Actions(driver.Capabilities)`](../internal/daemon/execution/controller.go) intersects [factory declarations](../internal/daemon/driver/registry.go) with active binding interfaces. See [routed submissions](protocol.md#routed-submissions) for live injection.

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

[`Factory.Storage`](../internal/daemon/backend/factory.go) matches concrete pointers only (e.g. `*pi.Driver`, `*codex.Driver`). Wrappers can't gain write access through method promotion. [Assembly](../internal/daemon/backends.go) grants two roles:

- `fileStore`: [`Storage.Files` → `nativeFileStore`](../internal/daemon/logical_alias.go) for Pi single-file reads and changes.
- `deletionStore`: [`Storage.Deletion` → `nativeDeleter`](../internal/daemon/logical_delete.go) for Codex thread and child deletion or Antigravity CLI cleanup by full session ID.

### Factory and discovery

**One file per factory.** Call `register(Factory{...})` from `init()` in `internal/daemon/backend/<kind>.go`. Tests scan `internal/daemon/backend/*.go` except `factory.go`, `index.go`, and `*_test.go`. Keep shared code in subpackages. See [factory tests](../internal/daemon/backend/factory_test.go).

| [Factory fields](../internal/daemon/backend/factory.go) | Responsibility |
| --- | --- |
| `Kind`, `Name`, `Implicit`, `Detect`, `Check` | Registration, discovery, and read-only `mogud doctor` |
| `Capabilities`, `Projection`, `Index` | Capabilities, display, and index policy. `backend.IndexFormat()` [combines](../internal/daemon/backend/index.go) each `Factory.Index` [`driver.IndexPolicy`](../internal/daemon/driver/index.go) (`LocatorPolicy`, `NativeMutation`, `MissingDeletion`, `IdleEvidence`) into `driver.IndexFormat` |
| `Tools`, `CustomNames`, `ToolHook` | Built-in tools, custom names, optional native hook |
| `args`, `configure`, `storage` | `configure` maps `backend.Options` to `backend.Result`. Validate local paths and build in-memory objects only. No remote probes or writers |

**`Factory.Projection` describes display, never authorization to open, write, or settle:**

- `RecordedContext` checks usage against a complete native branch. `EventualHistory` permits cold metadata to lag stable cursors. `LiveContext` uses only live token observations.
- `TurnProgress` derives progress from keyed events. Set `FirstCallKnown` only if acceptance proves a first model call. Tools and usage updates don't count.

**[Discovery](../internal/daemon/backends.go):** Omitting `backends` from [configuration](configuration.md#mogudjson) enables the sole implicit factory `pi`. By default `--auto-backends` also includes successfully configured instances with true `Detect()`, `Health == driver.Ready`, and nonconflicting canonical `Root`. Explicit lists (including `[]`) disable discovery. `--backend-bin ID=BIN`, `--backend-root ID=ABS_DIR`, and `--backend-arg ID=VALUE` override enabled instances only. Discovery doesn't select a model; clients fall back in catalog order.

**[Tool switches](../internal/daemon/backend_tools.go):** `Factory.Tools` drives `backend.tools` and `backend.setToolDisabled`. Persist by `(instanceId, kind)` in `backend-tools.json`. With `Factory.CustomNames` the list is advisory. `Factory.ToolHook` checks each shared file once per settings read. Until ready, editable items go in `pending` and the top level stays read-only. Recheck before opening; pass `OpenRequest.DisabledTools` only when ready. Only confirmed `backend.setToolHook` can edit native files. The adapter checks paths, templates, backups, and conflicts.

### Reference adapters (Pi, Codex, and Antigravity CLI)

#### Pi adapter

[`pi.go`](../internal/daemon/backend/pi.go) · [`backend/pi/`](../internal/daemon/backend/pi/)

- Cold reads from single-file JSONL. `Storage.Files: true`, `driver.BranchEvidence`, `Projection{RecordedContext: true}`.
- One RPC process per writer. Linux [dedicated subreaper](../internal/daemon/backend/pi/runtime/supervisor_linux.go) via `/proc/self/exe`, `argv[0] = "mogud-pi-reaper"`, and `PR_SET_CHILD_SUBREAPER`. Stdio connects directly to `mogud`. Never make the daemon a subreaper.
- `CustomNames: true`. The [`StartupArgs` allowlist](../internal/daemon/backend/pi/args.go) combines `--exclude-tools` / `-xt` and `OpenRequest.DisabledTools`. [`ask_question`](../internal/daemon/backend/pi/mcp.go) uses temporary `--extension` and `0600` `connection.json`, removed on exit.

#### Codex adapter

[`codex.go`](../internal/daemon/backend/codex.go) · [`backend/codex/`](../internal/daemon/backend/codex/)

- One App Server stdio JSON-RPC writer per session. [Cold metadata processes](../internal/daemon/backend/codex/driver.go) last up to 30 seconds. `Storage.Deletion: true`, `driver.ReceiptEvidence`, `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}`.
- `Setpgid: true` + `procutil`. [`BackgroundIdle`](../internal/daemon/backend/codex/binding.go) checks `thread/loaded/list`.
- [Tool switches](../internal/daemon/backend/codex/capabilities.go): `shell_tool`, `request_user_input`, `update_plan`, `view_image`, `web_search`. Built-in `@host` [collaboration card](../internal/daemon/backend/tooldefs/codex/card-collab.json).
- [Native questions](../internal/daemon/backend/codex/questions.go) use `item/tool/requestUserInput`. [MCP](../internal/daemon/backend/codex/mcp.go) injects temporary `"mogu_<rand>"` over private stdio `thread/start` / `thread/resume` only. Keep `CanApproveOnce: false`, omit `_meta` in replies, never persist approval.

#### Antigravity CLI adapter

[`agy.go`](../internal/daemon/backend/agy.go) · [`backend/agy/`](../internal/daemon/backend/agy/)

- `Detect` requires `agy` and the `antigravity-cli` directory. [`backend/agy/store/`](../internal/daemon/backend/agy/store/) reads SQLite, Protobuf, and `brain/<id>/.user_uploaded/` raster images without writes. `Storage.Deletion: true` only via `agy conversations clean`. `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}`.
- One [`agy acp` process](../internal/daemon/backend/agy/client.go) and `driver.RequestRunner` per session. Cold `Models` uses `agy models`. A second send can't atomically verify its target turn. `Setpgid: true` + `procutil`, `EOF: driver.FencedReleaseOnEOF`, `FenceCleanupFailure: true`. [Before close](../internal/daemon/backend/agy/binding.go), try `session/close` to flush. `BackgroundIdle` checks SQLite `not_fully_idle`.
- `CustomNames: true`. [Optional hook](configuration.md#antigravity-cli-tool-switches) takes exact names via `MOGU_AGY_DISABLED_TOOLS`. [`StartupArgs`](../internal/daemon/backend/agy/args.go) allows `--disable-telemetry` and `--sandbox`.
- Only `allow_once` / `reject_once`. Check `sessionId` and pre-filter `optionId` uniqueness. Require an active turn, one `allow_once`, and `toolCallId` for `CanApproveOnce: true`. Opt into trust via `DirectoryTrustScope`. [Native ACP](../internal/daemon/backend/agy/elicitation.go) uses `elicitation/create` with `mode: "form"` only. **Always `mcpServers: []`. Never call `OpenRequest.IssueMCP`.**
- In 1.6.4, `usage_update._meta.antigravity.turnUsage` and `session/prompt`'s `result.usage` are cumulative snapshots for the same request. Require zero or absent `cachedWriteTokens` and `totalTokens = inputTokens + cachedReadTokens + outputTokens`. Don't double count `thoughtTokens`. `used` / `size` are context only.
- Startup titles use cache only. On misses, verify identity and working directory in the background. Prefer native title, first user input in the first 32 steps (payload ≤64 KiB), then native preview. Return empty for unverified identities or metadata fields >1 MiB. Emit `sessions.changed` without a writer or index write.

#### Shared adapter helpers

| Package in `internal/daemon/backend/` | Purpose |
| --- | --- |
| [`activity`](../internal/daemon/backend/activity/reader.go) | `Cancellable` reads, bounded JSONL `ReadLine`, inode-checked `VisitRegular` |
| [`fsutil`](../internal/daemon/backend/fsutil/) | Bounded symlink-free `ReadRootFile` under `os.OpenRoot`; `CanonicalJSONDigest`, `DigestStrings`; path and ownership checks via `ResolveTrustedPath`, `CheckTrustedRoot`, `CheckDirOwned`, `CheckRegularOwned` |
| [`procutil`](../internal/daemon/backend/procutil/) | `SetGroup`, `KillGroup`, short commands via [`RunGroup`](../internal/daemon/backend/procutil/run.go), main process exit via `ObserveExit` |
| [`questionnaire`](../internal/daemon/backend/questionnaire/) | Multi-step `Form` and serial per-writer MCP `Inbox` |
| [`tooldefs`](../internal/daemon/backend/tooldefs/files.go) | Embed `*/tools.json` and `*/card-*.json` for [`internal/daemon/toolview`](../internal/daemon/toolview/defaults.go) |

- `waitid(WNOWAIT)` avoids blocking on inherited stdout. Group `SIGKILL` before reaping the leader doesn't cover detached descendants. `WaitDelay` only limits pipe draining.
- No MCP credentials in argv, environment, or persistent config. [Trust never answers questionnaires](architecture.md#backend-questionnaire-integration).
- `Projection{EventualHistory: true}` permits read retries via [`driver.AwaitReadback`](../internal/daemon/driver/readback.go). **Never replay `Send`.**

### Conformance testing

[`drivertest.RunContract(t, fixture)`](../internal/daemon/driver/drivertest/contract.go) covers five scenarios. See [Codex](../internal/daemon/backend/codex/contract_test.go), [Antigravity CLI](../internal/daemon/backend/agy/contract_test.go), and [Pi](../internal/daemon/backend/pi/driver_test.go).

| Scenario | Checks |
| --- | --- |
| `cold-open-send-stop` | `Driver.Namespace` matches key. Check seed leaf, `Through`, `Fingerprint`. `Resume` preserves `{Key, Epoch}` and emits `IdentityReady` first. Check optional `driver.IdleChecker`, `driver.LiveHistoryReader`, `driver.LiveCatalog` before sending. Verify `Send` / `driver.WriteBarrier.SendWritten` / `driver.RequestRunner.StartRequest` for `written`, `Accepted`, `Disposition`, `TurnID` or `Outcome`. Check `Stop`, event ownership and order, and idempotent close |
| `create-close` | `Open` assigns nonempty `Key.ID` and emits `IdentityReady` first. `Close()` closes `Events()` before returning. Further sends fail with `NotWritten` / `RequestNotWritten` and close `written`. `Stop`, `ConfirmIdle`, `ReadLiveHistory`, and `LiveModels` also reject |
| `missing-cold-session` | Valid but missing keys return `driver.ErrNotFound` |
| `cold-reads` | `Discover` paging, `CWD`, `Namespace`, unique nonempty model IDs. `ReadHistory` checks `Through` / `Fingerprint`. Stale or missing `Through` returns `driver.ErrHistory`. Cancellation returns `context.Canceled` |
| `write-barrier` | With optional `Fixture.HoldAck`, `drivertest.VerifyWriteBarrier` checks `written` closes before blocking on ACK/completion, `Stop` works while blocked, and release returns `Accepted` |

Use the [in-memory fake](../internal/daemon/driver/drivertest/fake.go) for execution, receipts, release, and handoff. After adding or renaming a kind follow the [testing guide](testing.md#english):

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```
