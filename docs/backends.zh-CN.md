# 后端接入指南

[文档](../README.md#文档) · [架构](architecture.zh-CN.md) · [测试](testing.zh-CN.md) · [English](backends.md)

只想启用 Pi、Codex 或 Antigravity CLI？看[选择后端](configuration.zh-CN.md#选择后端)。本页说明如何开发和维护 `mogud` 的后端适配器。改动派发、结算或回收前，请先读[会话模型与投递账本](architecture.zh-CN.md#会话模型与投递账本)。

| 你要做什么 | 章节 |
| --- | --- |
| 确认后端隔离与中立边界 | [同级后端模型](#同级后端模型) |
| 实现必填接口并守住投递/清理不变量 | [核心接口](#核心接口) |
| 按原生协议选配可选接口、存储角色与 `ExecutionPolicy` | [可选能力接口](#可选能力接口) |
| 注册 `Factory`、配置自动发现与工具开关 | [工厂注册与发现](#工厂注册与发现) |
| 对照 Pi / Codex / Antigravity CLI 与共享辅助包 | [参考实现（Pi、Codex 与 Antigravity CLI）](#参考实现picodex-与-antigravity-cli) |
| 按步骤接入新后端并运行契约与边界测试 | [新增后端检查单](#新增后端检查单) · [一致性测试](#一致性测试) |

## 同级后端模型

- **同级目录。** 所有生产后端（`pi`、`codex`、`agy` 及未来适配器）都在 `internal/daemon/backend/` 下实现同一中性契约；假驱动（[fake.go](../internal/daemon/driver/drivertest/fake.go)、[fake_rpc.py](../tests/fake_rpc.py)、[fake_codex_app_server.py](../tests/fake_codex_app_server.py)、[fake_agy_acp.py](../tests/fake_agy_acp.py)、[fake_daemon_blank.py](../tests/fake_daemon_blank.py)）仅用于测试，绝不注册到生产。
- **不按后端名分支。** daemon 核心（`backend/` 外）、终端（TUI）和 Web 只按 `driver.Capabilities`、`Factory.Projection`、`Factory.Storage` 及可选接口判断能力，绝不硬编码后端 kind 或模型提供方名称。
- **自动边界门禁。** 由 [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go)、[backend_test.go](../internal/archtest/backend_test.go) 与 [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) 强制校验（完整规则见[模块与依赖边界](architecture.zh-CN.md#模块与依赖边界)）。

## 核心接口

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
4. **幂等 `Close()` 与清理围栏。** `Close()` 须可重复调用，中断阻塞调用并关闭 `Events()`。清理失败或无法确认退出时，daemon 保持 `cleanupFenced`（[binding_close.go](../internal/daemon/binding_close.go)），阻止新发送与写者替换。
5. **归属类型化事件与结构化终态。** 每条 `driver.Event` 须带固定 `Source`（`{Key, Epoch}`）和单调 `Seq`。`driver.TurnEnded` 通过 `Event.Outcome`（`driver.TurnCompleted`、`driver.TurnFailed`、`driver.TurnInterrupted` 或证据不足时的 `driver.NoTurnEvidence`）报告终态；`Event.Text` 仅作展示诊断，缺少证据时账本保持 `accepted` / `terminal_unknown` 不虚构成功。`DisplayUpdate` 仅含投影后的原生归属字段，不透传原始帧、无归属回显、累加 Token 增量或图片本地路径（仅限校验后内联数据）；`Live`/`State` 是展示快照，不是回执。
6. **活跃能力取交集。** [controller.go](../internal/daemon/execution/controller.go) 的 `execution.Session.Actions(driver.Capabilities)` 将工厂上限（[registry.go](../internal/daemon/driver/registry.go)）与活跃 `driver.Binding` 实际实现的接口取交集；缺任一侧即不启用。各后端运行中原生注入方式与不保证命中特定轮次的说明见[路由提交](protocol.zh-CN.md#路由提交)。

## 可选能力接口

按职责拆分的小接口由 daemon 或执行控制器按需检查。

### 路由、模型与速度

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.LiveCatalog` | `LiveModels` | [driver.go](../internal/daemon/driver/driver.go) | 复用已有活跃绑定读取实时模型目录，不启新进程。实现后活跃校验仅用 `LiveModels`，失败不静默回退到冷态 `Driver.Models`；未实现时用冷态 `Driver.Models`。 |

### 执行与生命周期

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

何时设置 `driver.ExecutionPolicy`（零值不启用任何特殊处理；重复 `HistoryStable` 过滤与重开清旧错由 daemon 内置）：

- **无键轮次 / 自发运行：** 原生事件无稳定回执键时设 `UnkeyedTurns: true`。若同写者还可自发启动轮次，同时设 `SpontaneousRuns: true` 并实现 `driver.TurnWatermarker`（参考 Pi）：`Receipt.TurnID` 留空，收到原生起始帧时在 `TurnStarted.Event.AfterPrompt` 记下最近一条可能触发该轮的主提示操作 ID（仅排除写入前已见运行，不证明受理），空闲采样前发布各起止边 `Seq` 供 actor 结算；竞争轮次只撤销结果判断，不撤销受理回执，展示 ID 不证明归属。
- **迟到回执：** 被中断的 `Send` 仍可能返回原生轮次 ID（如 Codex）时，设 `LateTurnReceipt: true`。
- **流结束与清理：** `EOF` 选 `driver.RetainOnEOF`（默认：标失败并留槽）、`driver.ReleaseOnEOF`（Codex：标失败且未关闭时释放）或 `driver.FencedReleaseOnEOF`（Pi、Antigravity CLI：将 `driver.BindingExited` 并入 EOF 并在清理期加围栏）；清理失败需保围栏时配 `FenceCleanupFailure: true`。
- **无人观察回收：** 仅在原生写者确有对应语义时启用 `RetireUnwatched`。

### 历史、标题与对账

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.LiveHistoryReader` | `ReadLiveHistory` | [driver.go](../internal/daemon/driver/driver.go) | 从已有活跃绑定直接读历史。 |
| `driver.TitleReader` / `driver.CachedTitleReader` | `ReadTitles`, `CachedTitle` | [titles.go](../internal/daemon/driver/titles.go) | 列表页只读展示标题（不落入逻辑会话索引）。 |
| `driver.TurnEvidenceReader` | `ReadTurnEvidence` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | 冷读持久化轮次回执，不启写者（`driver.ReceiptEvidence`，Codex）。 |
| `driver.IdleProver` / `driver.IdleProof` | `AcquireIdle` / `Check`, `Close` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | 跨观测与提交的原生存储空闲证明（`driver.BranchEvidence` / `driver.ReceiptEvidence`）。 |
| `projectedReader` | `ReadProjectedSpan` | [route_history.go](../internal/daemon/route_history.go) | 含工具输出、推理与图片的展示投影（高于仅含公开文本的 `Record.Text`）。 |
| `incrementalDriver`, `metadataProbe`, `identifiedRoot` | `NewMetadataWalk`, `ProbeMetadata`, `DiscoveryFingerprint` | [scanner.go](../internal/daemon/catalog/scanner.go) | 单遍目录扫描、缺失探测与存储根指纹复核（命名空间由 `Driver.Namespace` 提供）。 |

> **无原生对账时的恢复限制：** 未配 `Factory.Index.IdleEvidence`（`driver.ReceiptEvidence` / `driver.BranchEvidence`）并实现 `driver.IdleProver` / `driver.TurnEvidenceReader` 的最小后端，在投递进入 `unknown` 或 `accepted` / `terminal_unknown` 后，冷开与退出无法自动解除围栏；`operations.acknowledge` 只结束客户端等待并保留 `operations.tail_fenced`，因此 `session.handoff` 等仍可能返回 `reconciliation_required`。旧回执本身不阻塞新提交，切勿自动重发。

### 会话操作与交互对话

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.Responder` | `Answer` | [dialog.go](../internal/daemon/driver/dialog.go) | 提交审批、输入与问卷答复；须校验适配器自有 `Dialog.ID`、作用域与过期时间，源头拒绝不支持请求，仅在明确未写入且仍待答复时返回 `driver.ErrAnswerNotWritten`。 |
| `driver.Forker` | `Fork` | [fork.go](../internal/daemon/driver/fork.go) | 按用户轮次游标分叉（驱动与/或活跃绑定）；活跃绑定未实现时绝不回退冷 `Fork`。 |
| `driver.Compactor` | `CompactWritten` | [actions.go](../internal/daemon/driver/actions.go) | 原生上下文压缩，在写入边界关闭 `written`。 |
| `driver.CommandSource` | `Commands` | [actions.go](../internal/daemon/driver/actions.go) | 列出当前活跃会话的斜杠命令（含目录扩展）。 |

### 交接、额度与信任

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.PublicHistory` | `PublicRecord` | [driver.go](../internal/daemon/driver/driver.go)、[native_handoff.go](../internal/daemon/native_handoff.go) | 过滤可公开分支文本，供只读 `session.handoff` 生成草稿。 |
| `driver.AccountProvider` / `driver.UsageProvider` | `Accounts`, `UsageProviders`, `UsageFor` | [usage.go](../internal/daemon/driver/usage.go) | 只读账号与套餐额度快照；绝不开会话、不占写者、不刷新凭据。 |
| `scopedDirectoryTrustDriver` | `DirectoryTrustScope` | [directory_trust.go](../internal/daemon/directory_trust.go) | 带指针相等校验的审批信任开关（Codex、Antigravity CLI）：顶层 `trustAll`/`trustedDirectories` 优先，其次 `backendTrust.<kind>`，另支持内存级 `trustSession`。 |

### 存储角色

存储写权限必须在装配层经 `Factory.Storage`（[factory.go](../internal/daemon/backend/factory.go)）显式授予，且回调只匹配具体驱动指针（如 `*pi.Driver`、`*codex.Driver`），防止外层包装通过方法提升拿到写权限：

- **`Storage.Files` -> `nativeFileStore`**（[logical_alias.go](../internal/daemon/logical_alias.go)）：仅由 [backends.go](../internal/daemon/backends.go) 的 `fileStore` 授予，向 Pi 开放单文件历史与变更权限。
- **`Storage.Deletion` -> `nativeDeleter`**（[logical_delete.go](../internal/daemon/logical_delete.go)）：仅由 [backends.go](../internal/daemon/backends.go) 的 `deletionStore` 授予，向 Codex 开放线程及子线程删除，向 Antigravity CLI 开放按完整会话 ID 清理。

## 工厂注册与发现

- **关键文件名约定：** 每个链接后端**必须**在 `internal/daemon/backend/<kind>.go` 的 `init()` 中调用 `register(Factory{...})`。[factory_test.go](../internal/daemon/backend/factory_test.go)、[backend_boundary_test.go](../internal/archtest/backend_boundary_test.go) 与 [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) 直接扫描 `internal/daemon/backend/*.go`（排除 `factory.go`、`index.go`、`*_test.go`）自动发现全部 kind。
- **工厂契约（[factory.go](../internal/daemon/backend/factory.go)）：** 声明 `Kind`、`Name`、`Implicit`、`Detect`、`Capabilities`、`Projection`、`Index`、`Tools`、`CustomNames`、`ToolHook`、`Check` 及包内 `args`/`configure`/`storage`。`configure` 接收 `backend.Options` 返回 `backend.Result`，只做本地路径校验与内存构造，不探测远端、不启写者。`backend.IndexFormat()`（[index.go](../internal/daemon/backend/index.go)）汇总所有 `Factory.Index`（[index.go](../internal/daemon/driver/index.go) 的 `driver.IndexPolicy`：`LocatorPolicy`、`NativeMutation`、`MissingDeletion`、`IdleEvidence`）生成 `driver.IndexFormat`。
- **投影标志（`Factory.Projection`）：** 离线时描述历史与事件形态，绝不授权打开、写入或结算：
  - `RecordedContext`：对照完整原生分支核验上下文用量（Pi）。
  - `EventualHistory`：冷读元数据可滞后于写者稳定游标（Codex、Antigravity CLI）。
  - `LiveContext`：上下文用量仅来自活跃 Token 观测（Codex、Antigravity CLI）。
  - `TurnProgress`：按带键事件而非原生帧推导运行进度（Codex、Antigravity CLI）。
  - `FirstCallKnown`：仅在受理一轮即能确认首次模型调用时设置（Codex），不把工具或用量更新计为调用。
- **自动发现与覆盖（[backends.go](../internal/daemon/backends.go)）：** [mogud.json](configuration.zh-CN.md#mogudjson) 省略 `backends` 时启用唯一 `Implicit: true` 的工厂（`pi`），并在 `--auto-backends` 为真（默认）时加入 `Detect()` 返回 `true` 且配置正常、`Health == driver.Ready`、规范化 `Root` 不冲突的可选工厂；显式配置 `backends`（含 `[]`）即完全关闭自动发现。`--backend-bin ID=BIN`、`--backend-root ID=ABS_DIR`、`--backend-arg ID=VALUE` 只覆盖已启用实例，不参与发现。`Factory.Check` 供 `mogud doctor` 只读自检。隐式启用与自动发现都不指定草稿模型，客户端按目录顺序选可用回退模型。
- **按实例工具开关（[backend_tools.go](../internal/daemon/backend_tools.go)）：** `Factory.Tools` 驱动 `backend.tools` 与 `backend.setToolDisabled`，按 `(instanceId, kind)` 持久化到 `backend-tools.json`。开启 `Factory.CustomNames` 后 `Tools` 仅作建议，接受任意合法名。可选 `Factory.ToolHook` 管理原生 Hook（每次读设置仅检查共享文件一次；未就绪时可编辑项放 `pending`、顶层保持只读；启动写者前再核验，仅就绪时传禁用列表；仅显式确认的 `backend.setToolHook` 可改写原生文件，路径/模板/备份/冲突校验归适配器）。打开写者前快照写入 `OpenRequest.DisabledTools`。

## 参考实现（Pi、Codex 与 Antigravity CLI）

| 维度 | Pi（[pi.go](../internal/daemon/backend/pi.go)、`backend/pi/`） | Codex（[codex.go](../internal/daemon/backend/codex.go)、`backend/codex/`） | Antigravity CLI（[agy.go](../internal/daemon/backend/agy.go)、`backend/agy/`） |
| --- | --- | --- | --- |
| 存储与索引 | 单文件 JSONL；`Storage.Files: true`；`driver.BranchEvidence`；`Projection{RecordedContext: true}` | App Server stdio JSON-RPC；`Storage.Deletion: true`；`driver.ReceiptEvidence`；`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}` | `Storage.Deletion: true` 仅经 `agy conversations clean`；只读 SQLite + Protobuf 及 `brain/<id>/.user_uploaded/` 光栅图（`backend/agy/store/`，仅限 `antigravity-cli`）；`Detect` 要求 `agy` 与 CLI 目录存在；`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}` |
| 进程模型 | 每写者一个受监管 RPC 进程；冷读直接解析 JSONL | 每会话专用写者子进程；冷读用 30s 短命元数据子进程（[driver.go](../internal/daemon/backend/codex/driver.go)） | 每会话专用 `agy acp` 子进程 + `driver.RequestRunner`；冷 `Models` 调 `agy models`，冷历史直读 SQLite |
| 进程清理 | Linux 独立 child subreaper（`/proc/self/exe`、`argv[0] = "mogud-pi-reaper"`、`PR_SET_CHILD_SUBREAPER`），stdio 直连 `mogud`（[supervisor_linux.go](../internal/daemon/backend/pi/runtime/supervisor_linux.go)） | `Setpgid: true` + `procutil` 的 `waitid(WNOWAIT)` / 进程组 `SIGKILL`（[procutil.go](../internal/daemon/backend/procutil/procutil.go)、[proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go)、[observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)）；`BackgroundIdle` 查 `thread/loaded/list`（[binding.go](../internal/daemon/backend/codex/binding.go)） | `Setpgid: true` + `procutil`（[client.go](../internal/daemon/backend/agy/client.go)、[binding.go](../internal/daemon/backend/agy/binding.go)）、`EOF: driver.FencedReleaseOnEOF`、`FenceCleanupFailure: true`，关闭前尽力 `session/close` 刷盘，`BackgroundIdle` 查 SQLite `not_fully_idle` |
| 工具开关与审批 | `CustomNames: true`；白名单 `StartupArgs` 合并 `--exclude-tools` / `-xt` 与 `OpenRequest.DisabledTools`（[args.go](../internal/daemon/backend/pi/args.go)） | 5 个原生开关（`shell_tool`、`request_user_input`、`update_plan`、`view_image`、`web_search`，[capabilities.go](../internal/daemon/backend/codex/capabilities.go)）；内置 `@host` 协作卡片（[card-collab.json](../internal/daemon/backend/tooldefs/codex/card-collab.json)） | `CustomNames: true`；[可选工具 Hook](configuration.zh-CN.md#antigravity-cli-工具开关) 通过 `MOGU_AGY_DISABLED_TOOLS` 传精确名；白名单 `StartupArgs`（`--disable-telemetry`、`--sandbox`，[args.go](../internal/daemon/backend/agy/args.go)）；仅放行一次性审批（`allow_once`/`reject_once`，验 `sessionId` 与过滤前 `optionId` 唯一性，仅活跃轮次单一 `allow_once` + `toolCallId` 置 `CanApproveOnce: true`，经 `DirectoryTrustScope` 接入分级与会话信任） |
| 问卷（`ask_question`） | 临时 `--extension` + `0600` `connection.json` 接回环 MCP，退出删临时目录（[mcp.go](../internal/daemon/backend/pi/mcp.go)） | 原生 `item/tool/requestUserInput`（[questions.go](../internal/daemon/backend/codex/questions.go)）+ 临时 `"mogu_<rand>"` stdio MCP 配置与审批围栏（[mcp.go](../internal/daemon/backend/codex/mcp.go)）；细节见[各后端问卷接入方式](architecture.zh-CN.md#各后端问卷接入方式) | 原生 ACP `elicitation/create`（`mode: "form"`，固定 `mcpServers: []`，绝不调 `OpenRequest.IssueMCP`，[elicitation.go](../internal/daemon/backend/agy/elicitation.go)） |

实现要点与可复用经验：

- **按写者隔离后代收割。** Linux 上 Pi 为每写者分配独立 subreaper（不把 `mogud` 设为 subreaper）；Codex 与 Antigravity CLI 用 `procutil` 的 `waitid(WNOWAIT)` 观测组长退出（不被继承 stdout 的后台进程阻塞），回收组长前向进程组发 `SIGKILL`（无法覆盖已脱离该组的后代）。短命命令用 `procutil.RunGroup`；`WaitDelay` 只限管道排空时间，不限后代寿命。
- **凭据不进 argv、环境变量或持久配置。** Pi 用临时 `0600` `connection.json`；Codex 仅经私有 stdio `thread/start`/`thread/resume` 下发 Bearer token，在 MCP 审批框保持 `CanApproveOnce: false` 且回复省略 `_meta`；Antigravity CLI 走原生 ACP 问卷不注入 MCP 凭据；信任设置绝不代答任何后端普通问卷。
- **滞后回读不重试 `Send`。** `Projection{EventualHistory: true}` 下用 `driver.AwaitReadback`（[readback.go](../internal/daemon/driver/readback.go)）只读重试，绝不重放写请求。
- **Antigravity CLI 用量与冷标题边界。** 1.6.4 的 `usage_update._meta.antigravity.turnUsage` 与 `session/prompt` 的 `result.usage` 上报同一请求累计用量：仅采纳 `cachedWriteTokens` 为零或缺失且满足 `totalTokens = inputTokens + cachedReadTokens + outputTokens` 的快照，不把 `thoughtTokens` 重复计入输出，`used`/`size` 仅用于上下文；二次发送无法原子核对目标轮次。冷标题在启动列表仅查内存缓存，未命中时后台只读核对身份与工作目录，按原生标题 -> 前 32 步首条用户输入（载荷 ≤ 64 KiB）-> 原生预览的顺序回退；身份未核实或元数据字段超 1 MiB 返回空，完成后发 `sessions.changed` 刷新，不启写者、不落索引。

### 共享适配辅助包

- **`internal/daemon/backend/activity`**（[reader.go](../internal/daemon/backend/activity/reader.go)）：可取消读取器（`Cancellable`）、有界 JSONL 行读取器（`ReadLine`）、校验 inode 的常规文件访问器（`VisitRegular`）。
- **`internal/daemon/backend/fsutil`**（[root.go](../internal/daemon/backend/fsutil/root.go)、[json.go](../internal/daemon/backend/fsutil/json.go)、[trust_unix.go](../internal/daemon/backend/fsutil/trust_unix.go)）：基于 `os.OpenRoot` 的无符号链接有界读取（`ReadRootFile`）、规范摘要（`CanonicalJSONDigest`、`DigestStrings`）与 Unix 可信根/属主核验（`ResolveTrustedPath`、`CheckTrustedRoot`、`CheckDirOwned`、`CheckRegularOwned`）。
- **`internal/daemon/backend/procutil`**（[procutil.go](../internal/daemon/backend/procutil/procutil.go)、[proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go)、[observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)）：进程组设置与清理（`SetGroup`、`KillGroup`、[`RunGroup`](../internal/daemon/backend/procutil/run.go)）与主进程退出观测（`ObserveExit`）。
- **`internal/daemon/backend/questionnaire`**（[form.go](../internal/daemon/backend/questionnaire/form.go)、[questions.go](../internal/daemon/backend/questionnaire/questions.go)）：后端无关多步问卷状态机（`Form`）与写者串行 MCP 问卷泵（`Inbox`）。
- **`internal/daemon/backend/tooldefs`**（[files.go](../internal/daemon/backend/tooldefs/files.go)）：纯数据内嵌 `*/tools.json` 与 `*/card-*.json`，由 `internal/daemon/toolview` 加载（[defaults.go](../internal/daemon/toolview/defaults.go)）。

## 新增后端检查单

1. **实现适配包。** 新建 `internal/daemon/backend/<kind>/`，实现 `driver.Driver`、`driver.Binding`、`driver.Capabilities`、`driver.ExecutionPolicy` 及可靠支持的可选接口；在 `capabilities.go` 加编译期断言（`var _ driver.<Interface> = ...`），守住冷读无副作用及 `Receipt.State`、`Input.ConfirmSettings`、`Close()` 不变量。
2. **注册工厂文件。** 新建 `internal/daemon/backend/<kind>.go`，在 `init()` 中调用 `register(Factory{...})`，配置 `Kind`、`Name`、可选 `Detect`（勿设 `Implicit: true`）、`Check`、`Index`、`Projection`、`Storage`（仅匹配具体驱动指针）与 `Tools`/`CustomNames`。
3. **补充工具声明。** 新建 `internal/daemon/backend/tooldefs/<kind>/tools.json`（[工具视图](tool-views.zh-CN.md)识别 `<kind>` 必需；`server/tool` 寻址时置 `{"qualifiedNames":true}`）及可选 `card-*.json` `@host` 模板。
4. **按需接入问卷。** 有原生提问协议则映射到 `questionnaire.Form`；否则按需经 `OpenRequest.IssueMCP`（[mcp.go](../internal/daemon/mcp.go)）与 `questionnaire.Inbox` 接入 `writerMCP`，在启动失败/退出/`Close()` 撤销授权并遵守 `OpenRequest.DisabledTools`。
5. **核对配置与自检。** 复用现有能力与 `ExecutionPolicy` 时无需改动中立 daemon 核心、终端（TUI）或 Web 生产代码；验证 `mogud.json` 的 `"driver": "<kind>"`、`--backend-bin`/`--backend-root`/`--backend-arg` 与 `mogud doctor`。
6. **补齐假进程夹具与门禁测试。** 在 `tests/` 加隔离假进程，在 `internal/daemon/backend/<kind>/` 接入 `drivertest.RunContract`，跑通下方验证命令。

## 一致性测试

- **适配器契约套件：** [contract.go](../internal/daemon/driver/drivertest/contract.go) 中的 `drivertest.RunContract(t, fixture)` 对适配器运行五组中性场景（参考 [codex/contract_test.go](../internal/daemon/backend/codex/contract_test.go)、[agy/contract_test.go](../internal/daemon/backend/agy/contract_test.go)、[pi/driver_test.go](../internal/daemon/backend/pi/driver_test.go)）：
  - `cold-open-send-stop`：校验 `Driver.Namespace` 与键一致；冷读 `ReadHistory` 返回种子叶节点、`Through`、`Fingerprint`；`Resume` 打开保持 `{Key, Epoch}` 并先发 `IdentityReady`；可选 `driver.IdleChecker` / `driver.LiveHistoryReader` / `driver.LiveCatalog` 发送前有效；`Send` / `driver.WriteBarrier.SendWritten` / `driver.RequestRunner.StartRequest`（关 `written`）返 `Accepted` 及合法 `Disposition` 或终态 `Outcome`（`Started` 下有键后端须返非空 `TurnID`，无键后端须实现 `driver.IdleChecker`）；`Stop` 成功，`Close()` 返回前关闭 `Events()`（归属正确、`Seq` 严格单调、`TurnEnded.Outcome` 合法）且幂等。
  - `create-close`：新建 `Open` 在 `Namespace` 分配非空 `Key.ID` 并先发 `IdentityReady`；`Close()` 幂等且关闭 `Events()`；关闭后发送返错且为 `NotWritten` / `RequestNotWritten`（同时关 `written`），`Stop` 及可选 `ConfirmIdle` / `ReadLiveHistory` / `LiveModels` 均拒绝。
  - `missing-cold-session`：合法但不存在的键冷读 `ReadHistory` 返回 `driver.ErrNotFound`。
  - `cold-reads`：`Discover` 分页发现种子会话、`CWD` 与一致 `Namespace`；`Models` 返回非空唯一模型 ID；`ReadHistory` 校验 `Through`/`Fingerprint`（过期或无 `Through` 返 `driver.ErrHistory`）；取消上下文均返 `context.Canceled`。
  - `write-barrier`：提供可选 `Fixture.HoldAck` 时，`drivertest.VerifyWriteBarrier` 证明阻塞 ACK/终态前已关闭 `written`、期间可执行 `Stop`、放行后返 `Accepted`。
- **daemon 装配测试：** 用 [fake.go](../internal/daemon/driver/drivertest/fake.go) 内存假驱动测试执行策略、回执、回收与交接，无需真实二进制。
- **验证命令：** 新增或重命名 kind 后运行以下检查（隔离环境与分层验证见[测试指南](testing.zh-CN.md)）：

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```
