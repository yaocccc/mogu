# 后端接入指南

[English](backends.md) · [文档导航](../README.zh-CN.md#文档) · [架构设计](architecture.zh-CN.md) · [贡献指南](../CONTRIBUTING.zh-CN.md) · [测试指南](testing.zh-CN.md)

本文面向维护 Pi、Codex 与 Antigravity CLI 适配器或在 `mogud` 中接入新原生后端（如 Claude Code 或自定义 agent）的开发者，说明核心契约、工厂注册点、常见陷阱与边界约束。修改派发、结算或空闲回收逻辑前，请同时查阅[会话模型与投递账本](architecture.zh-CN.md#会话模型与投递账本)。

## 同级后端模型

- **同一目录树下的同级实现。** 所有生产后端（`pi`、`codex`、`agy` 及未来适配器）都在 `internal/daemon/backend/` 下实现同一套中性契约。假驱动（[fake.go](../internal/daemon/driver/drivertest/fake.go)、[fake_rpc.py](../tests/fake_rpc.py)、[fake_codex_app_server.py](../tests/fake_codex_app_server.py)、[fake_agy_acp.py](../tests/fake_agy_acp.py)、[fake_daemon_blank.py](../tests/fake_daemon_blank.py)）仅用于测试，绝不在生产环境注册。
- **核心与客户端不按后端名分支。** 核心 daemon（`backend/` 之外的 `internal/daemon`）、TUI 和 Web 仅按声明的 `driver.Capabilities`、`Factory.Projection`、`Factory.Storage` 及可选接口判断能力，绝不依赖后端 kind 字符串或模型提供方名称。
- **自动边界门禁。** [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go) 禁止非适配 Go 代码导入 `internal/daemon/backend/<kind>`（`tooldefs` 及三处显式测试装配文件除外），并禁止在生产 Go 代码字面量中出现后端或模型提供方名称；[backend_test.go](../internal/archtest/backend_test.go) 禁止在 `driver`、`execution`、`catalog` 中构造原生协议帧；[backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) 在 Web 源码中执行同样的名称禁令。

## 核心接口

所有适配器必须实现 [driver.go](../internal/daemon/driver/driver.go) 中的两个核心接口：

- **`driver.Driver`**：内嵌 `driver.HistoryReader`（`ReadHistory`），并实现 `Namespace`（返回稳定非空的原生存储作用域）、`Models`（直接返回冷态 `[]driver.RouteModel`）、`Discover`、`Open`。
- **`driver.Binding`**：代表单个活跃原生写者句柄，提供 `Source()`（返回包含 `driver.NativeKey` 与单调递增绑定代次的 `{Key, Epoch}`）、`Send(ctx, Input) (Receipt, error)`、`Stop(ctx)`、`Events() <-chan Event` 与 `Close()`。

任何实现都必须满足以下六条不变量：

1. **冷读绝不获取写者。** `ReadHistory`、`Discover`、`Models` 都是只读冷读，绝不能启动或恢复写者进程、改写原生存储或依赖活跃绑定。
2. **准确区分投递证据（`Receipt.State`、`Disposition` 与 `TurnID`）。** `Send` 必须在 `Receipt.State` 中准确区分 `Accepted`、`Rejected`、`NotWritten` 和 `Unknown`，并在 `Disposition` 中区分 `Started` 和 `Handled`。当 `Receipt.State` 为 `Accepted` 且 `Disposition` 为 `Started` 时，有键后端（默认 `ExecutionPolicy{UnkeyedTurns: false}`，含最小后端）必须返回非空 `Receipt.TurnID` 并在 `TurnEnded.TurnID` 中一致关联；仅声明 `UnkeyedTurns: true` 且实现 `driver.IdleChecker` 的无键后端可省略 `TurnID`（配对起止边并依赖独立空闲证明结算）。提供的 `TurnID` 必须通过 `driver.ValidReceiptToken` 校验（最多 1024 个 ASCII 字节：字母、数字或 `_:-./+@=`）。缺少有效关联证据或带有无法入账的标识的 `Accepted` 回执会被控制器安全降级为 `Unknown`（`driver.ErrDeliveryUnknown`），避免会话卡死。原生 prompt 意外返回排队确认时按 `Unknown` 处理，不重发、不按文本匹配，保留旧账本记录的投递围栏。超时、取消或传输错误都不能证明请求未写入：只要结果不确定，就必须返回 `Unknown`（保留 `driver.ErrDeliveryUnknown`），绝不能返回 `NotWritten`，也绝不能自动重发。同理，`Open` 只有在明确证明尚未尝试创建原生会话时才能返回 `driver.ErrCreateNotWritten`。daemon 会将不确定结果记入投递账本，后续按回执对账。
3. **设置校验且禁止静默降级。** 写入提示词前必须核验请求的模型、提供方、思考档位、速度档位与图片能力（核验通过后调用 `Input.ConfirmSettings`），绝不静默回退到其他模型或丢弃不支持的思考/压缩参数；不满足时应在写入前拒绝并返回 `NotWritten`。Pi 在调用原生设置器前先持久化 `-1` 围栏，核对回读后才按确切的 `driver.NativeKey` 确认设置。恢复时须核对同一原生身份并检查设置漂移；客户端偏好不能作为证明。
4. **幂等 `Close()` 与清理围栏。** `Close()` 必须可重复调用，能够中断阻塞中的调用并关闭 `Events()`。若清理失败或无法确认写者退出，daemon 会保持写者槽位处于围栏状态（[binding_close.go](../internal/daemon/binding_close.go) 中的 `cleanupFenced`），在清理成功前阻止新发送和写者替换。
5. **仅发布带归属的类型化事件与结构化终态。** 每条 `driver.Event` 都携带固定的 `Source`（`{Key, Epoch}`）和单调 `Seq`。轮次结束事件 `driver.TurnEnded` 必须通过结构化 `Event.Outcome`（`driver.TurnCompleted`、`driver.TurnFailed`、`driver.TurnInterrupted` 或证据不足时的 `driver.NoTurnEvidence`）报告终态；`Event.Text` 仅用于展示或诊断说明，绝不承担成功与否的业务判断，缺少终态证据时账本保持 `accepted` / `terminal_unknown` 且不虚构成功。`DisplayUpdate` 只能包含投影后的原生归属字段，绝不透传原始原生协议帧、无归属回显、累加型 Token 增量（Token 必须是原生快照）或图片本地路径（仅允许校验后的内联数据）。`Live` 与 `State` 帧只是展示快照，绝非投递回执。
6. **活跃能力取交集。** [controller.go](../internal/daemon/execution/controller.go) 中的 `execution.Session.Actions(driver.Capabilities)` 会将工厂声明的 `driver.Capabilities` 上限（[registry.go](../internal/daemon/driver/registry.go)）与活跃 `driver.Binding` 实际实现的接口取交集；只声明标志而未实现接口不会启用操作，反之亦然。Codex 通过 `turn/steer` 携带 `expectedTurnId`；Pi 使用 `streamingBehavior: 'steer'`，原生 `queued` 应答表示后端接收，不是 Mogu 队列；agy 在同一会话再发 `session/prompt`，两次 RPC 分别返回结果。不能普遍保证输入命中特定轮次。

## 可选能力接口

适配器通过按职责拆分的小接口声明额外能力，由 daemon 或执行控制器按需检查。

### 路由、模型与速度

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.LiveCatalog` | `LiveModels` | [driver.go](../internal/daemon/driver/driver.go) | 可选的活跃绑定实时模型目录，不启动新进程。实现后活跃核验仅使用 `LiveModels`，失败绝不静默回退到冷态 `Driver.Models`；未实现时使用冷态 `Driver.Models`。 |

### 执行与生命周期

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.ExecutionPolicyProvider` | `ExecutionPolicy` | [execution.go](../internal/daemon/driver/execution.go) | 声明稳定的原生写者语义（`UnkeyedTurns`、`WaitForAbort`、`LateTurnReceipt`、`EOF`、`FenceCleanupFailure`、`RetireUnwatched`）。 |
| `driver.WriteBarrier` | `SendWritten` | [driver.go](../internal/daemon/driver/driver.go) | 原生写入尝试完成或被排除后关闭 `written`，在收到 ACK 前为后续写入定序。 |
| `driver.RequestRunner` | `StartRequest` | [request.go](../internal/daemon/driver/request.go) | 面向请求级终态协议（如 ACP `session/prompt`），将提示词提交等待与长任务终态观察解耦，且绝不把写入 stdin 等同于原生接受。若 `Done` 可能先于事件流到达，用 `RequestOutcome.AfterEventSeq` 标记最后成功发出的 `driver.Event.Seq`，不能填原生帧号。 |
| `driver.IdleChecker` / `driver.BackgroundIdleChecker` | `ConfirmIdle`, `BackgroundIdle` | [execution.go](../internal/daemon/driver/execution.go) | 活跃绑定空闲检查；空闲回收前 `ConfirmRelease` 会同时核验两者，无法确认空闲时保留写者。 |
| `driver.NextChecker` | `CheckNext` | [execution.go](../internal/daemon/driver/execution.go) | 启动新轮次前只读预检；忙时拒绝，不自动重试。 |
| `driver.TargetedStopper` | `StopOperation` | [execution.go](../internal/daemon/driver/execution.go) | 将 `StopChecked` 限定到已准入操作或原生轮次 ID；返回 `driver.ErrBusy` 会被控制器映射为 `execution.ErrStaleOperation`。 |
| `driver.InitialLeafProvider` / `driver.InitialStateProvider` | `InitialLeaf`, `InitialState` | [execution.go](../internal/daemon/driver/execution.go) | 暴露 `Open` 期间已确认的初始原生叶节点和不可变展示快照，不等待额外后端 I/O。 |
| `driver.DraftStore` | `InspectDraft`, `InspectDraftLeaf`, `DiscardEmptyDraft` | [driver.go](../internal/daemon/driver/driver.go) | 校验草稿磁盘身份与叶节点及清理空草稿（Pi）。 |

接入新后端时 `driver.ExecutionPolicy` 的关键选择：

- **轮次关联：** 若原生事件没有稳定回执键，设 `UnkeyedTurns: true`。若同一写者还可自发启动其他轮次，须像 Pi 一样声明 `SpontaneousRuns: true` 并实现 `driver.TurnWatermarker`。即使事件有展示 ID，`Receipt.TurnID` 也要留空。收到原生起始帧时，记录最近一条可能触发该轮的主提示写入，将对应操作 ID 放入 `TurnStarted` 的 `Event.AfterPrompt`。它只排除写入前已观察到的运行，不证明受理。提供空闲采样前先发布每条轮次起止事件的 `Seq`，结算须等会话 actor 处理到该序号。出现竞争轮次时撤销结果判断，不撤销受理回执；展示 ID 不证明归属。若被中断的 `Send` 仍可能返回原生轮次 ID（如 Codex），设 `LateTurnReceipt: true`。
- **流结束与清理围栏：** 按需在 `driver.RetainOnEOF`（默认：标记失败并保留槽位）、`driver.ReleaseOnEOF`（Codex：标记失败并在未关闭时释放）和 `driver.FencedReleaseOnEOF`（Pi 与 Antigravity CLI：将 `driver.BindingExited` 并入 EOF 并在清理期间维持围栏）之间选择 `EOF`；若清理失败必须继续围栏槽位，同时设 `FenceCleanupFailure: true`。
- **预检与回收：** `RetireUnwatched` 仅在原生写者确有对应语义时启用（零值 `driver.ExecutionPolicy` 不启用任何特殊处理）。重复 `HistoryStable` 过滤与重开健康写者清除旧错均由 daemon 统一内置处理。

### 历史、标题与对账

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.LiveHistoryReader` | `ReadLiveHistory` | [driver.go](../internal/daemon/driver/driver.go) | 直接从已持有的活跃绑定读取历史。 |
| `driver.TitleReader` / `driver.CachedTitleReader` | `ReadTitles`, `CachedTitle` | [titles.go](../internal/daemon/driver/titles.go) | 为列表页提供只读展示标题（不持久化进逻辑会话索引）。 |
| `driver.TurnEvidenceReader` | `ReadTurnEvidence` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | 冷读已持久化轮次回执，不启动写者（`driver.ReceiptEvidence`，Codex）。 |
| `driver.IdleProver` / `driver.IdleProof` | `AcquireIdle` / `Check`, `Close` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | 跨越观测与提交的原生存储空闲证明（`driver.BranchEvidence` / `driver.ReceiptEvidence`）。 |
| `projectedReader` | `ReadProjectedSpan` | [route_history.go](../internal/daemon/route_history.go) | 提供包含工具输出、推理与图片的展示投影（高于仅含可公开文本的 `Record.Text`）。 |
| `incrementalDriver`, `metadataProbe`, `identifiedRoot` | `NewMetadataWalk`, `ProbeMetadata`, `DiscoveryFingerprint` | [scanner.go](../internal/daemon/catalog/scanner.go) | 单次遍历目录扫描、缺失项探测与存储根指纹复核（命名空间统一由 `Driver.Namespace` 提供）。 |

> **缺少原生对账能力时的恢复限制：** 未配置 `Factory.Index.IdleEvidence`（`driver.ReceiptEvidence` / `driver.BranchEvidence`）并实现对应 `driver.IdleProver` / `driver.TurnEvidenceReader` 的最小后端，在投递进入 `unknown` 或 `accepted` / `terminal_unknown` 后，冷开与写者退出无法自动解除投递围栏；调用 `operations.acknowledge` 仅结束客户端等待并保留尾部栅栏（`operations.tail_fenced`），因此 `session.handoff` 等操作仍可能返回 `reconciliation_required`。旧回执本身不阻止新提交，切勿自动重发。

### 会话操作与交互对话

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.Responder` | `Answer` | [dialog.go](../internal/daemon/driver/dialog.go) | 向活跃绑定提交待处理审批、输入提示和问卷回复；必须校验适配器自有的 `Dialog.ID`、作用域与过期时间，在源头拒绝不支持的请求，并仅在明确未写入且原请求仍待答复时返回 `driver.ErrAnswerNotWritten`。 |
| `driver.Forker` | `Fork` | [fork.go](../internal/daemon/driver/fork.go) | 按用户轮次游标分叉，可在驱动和/或活跃绑定实现；活跃绑定未实现 `Forker` 时绝不回退到冷 `Fork`。 |
| `driver.Compactor` | `CompactWritten` | [actions.go](../internal/daemon/driver/actions.go) | 原生上下文压缩，并在写入边界关闭 `written`。 |
| `driver.CommandSource` | `Commands` | [actions.go](../internal/daemon/driver/actions.go) | 列出当前活跃会话的斜杠命令（含目录扩展）。 |

### 交接、额度与信任

| 接口 | 方法 | 位置 | 职责 |
| --- | --- | --- | --- |
| `driver.PublicHistory` | `PublicRecord` | [driver.go](../internal/daemon/driver/driver.go)、[native_handoff.go](../internal/daemon/native_handoff.go) | 过滤可公开的分支文本，供只读显式交接草稿（`session.handoff`）使用。 |
| `driver.AccountProvider` 与 `driver.UsageProvider` | `Accounts`, `UsageProviders`, `UsageFor` | [usage.go](../internal/daemon/driver/usage.go) | 只读账号与套餐额度快照；绝不打开会话、占用写者或刷新凭据。 |
| `scopedDirectoryTrustDriver` | `DirectoryTrustScope` | [directory_trust.go](../internal/daemon/directory_trust.go) | 带指针相等校验的审批信任开关（Codex 与 Antigravity CLI）：顶层全局 `trustAll`/`trustedDirectories` 最高级，其次按后端类型的 `backendTrust.<kind>`，另支持内存级会话信任（`trustSession`）。 |

### 存储角色

存储写权限必须通过 `Factory.Storage`（[factory.go](../internal/daemon/backend/factory.go)）在装配层显式授予，不凭普通类型断言放行：

- **`Storage.Files` -> `nativeFileStore`**（[logical_alias.go](../internal/daemon/logical_alias.go)）：仅由 [backends.go](../internal/daemon/backends.go) 的 `fileStore` 授予，向 Pi 开放单文件历史与文件变更权限。
- **`Storage.Deletion` -> `nativeDeleter`**（[logical_delete.go](../internal/daemon/logical_delete.go)）：仅由 [backends.go](../internal/daemon/backends.go) 的 `deletionStore` 授予，允许 Codex 删除线程及其子线程，或由 Antigravity CLI 按完整会话 ID 清理会话及原生命令一并删除的子代理会话。

每个工厂的 `storage` 回调都只匹配具体的驱动指针类型（如 `*pi.Driver`、`*codex.Driver`），避免任何外层包装结构体通过方法提升获得原生存储权限。

## 工厂注册与发现

- **工厂契约（[factory.go](../internal/daemon/backend/factory.go)）：** 每个适配器注册一个 `backend.Factory`，声明 `Kind`、`Name`、`Implicit`、`Detect`、`Capabilities`、`Projection`、`Index`、`Tools`、`CustomNames`、`ToolHook`、`Check` 及包内 `args`/`configure`/`storage` 钩子。`configure` 接收 `backend.Options` 并返回 `backend.Result`，只做本地路径检查和内存对象构造，不得探测远端服务或启动写者。
- **投影标志：** `Factory.Projection` 在实例离线时也能描述历史与事件形态，但绝不能用来授权打开、写入或结算轮次：
  - `RecordedContext`：对照完整原生分支核验上下文用量（Pi）。
  - `EventualHistory`：冷读元数据可能滞后于写者的稳定游标（Codex 与 Antigravity CLI）。
  - `LiveContext`：上下文用量仅能从活跃 Token 观测获取（Codex 与 Antigravity CLI）。
  - `TurnProgress`：按带键事件而非原生帧推导运行进度（Codex 与 Antigravity CLI）。
  - `FirstCallKnown`：仅在受理一轮即能确认首次模型调用时设置（Codex）。不把工具或用量更新记为调用。
- **索引策略（[index.go](../internal/daemon/backend/index.go)）：** `backend.IndexFormat()` 汇总所有已注册 `Factory.Index`（即 [index.go](../internal/daemon/driver/index.go) 中的 `driver.IndexPolicy`，包含 `LocatorPolicy`、`NativeMutation`、`MissingDeletion` 和 `IdleEvidence`），生成 `driver.IndexFormat`。
- **关键文件名约定：** 每个链接进来的后端**必须**在 `internal/daemon/backend/<kind>.go` 的 `init()` 中调用 `register(Factory{...})`。[factory_test.go](../internal/daemon/backend/factory_test.go)、[backend_boundary_test.go](../internal/archtest/backend_boundary_test.go) 与 [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) 都会直接扫描 `internal/daemon/backend/*.go`（排除 `factory.go`、`index.go` 和 `*_test.go`）来自动发现全部后端 kind，而无需导入适配包。
- **自动发现与命令行覆盖（[backends.go](../internal/daemon/backends.go)）：** 当 [mogud.json](configuration.zh-CN.md#mogudjson) 省略 `backends` 时，唯一声明 `Implicit: true` 的工厂（`pi`）会被启用；若 `--auto-backends` 为真（默认），还会加入所有 `Detect()` 返回 `true` 的可选工厂。若候选项配置失败、`Health != driver.Ready`，或规范化后的 `Root` 与已分配的原生存储冲突，则自动跳过。一旦 `mogud.json` 显式配置了 `backends`（哪怕是 `[]`），自动发现即完全关闭。启动参数 `--backend-bin ID=BIN`、`--backend-root ID=ABS_DIR` 和 `--backend-arg ID=VALUE` 只能覆盖已启用实例，不能启用或参与发现。`Factory.Check` 为 `mogud doctor` 提供只读本地检查，不启动后端进程也不打开索引目录。 隐式启用和自动发现均不指定草稿模型。客户端按目录顺序选择可用的回退模型，不依据原生默认模型标记。

```json
{
  "backends": [
    {"id": "pi", "driver": "pi", "enabled": true},
    {"id": "codex", "driver": "codex", "enabled": true, "bin": "/usr/local/bin/codex", "root": "/home/user/.codex"}
  ]
}
```
- **按实例禁用工具（[backend_tools.go](../internal/daemon/backend_tools.go)）：** `Factory.Tools` 将可禁用工具列表暴露给 `backend.tools` 和 `backend.setToolDisabled`，按 `(instanceId, kind)` 持久化到状态目录下的 `backend-tools.json`。可选的 `Factory.ToolHook` 提供原生驱动的管理接口，每次读取设置时，同一份 Hook 文件只检查一次。Hook 尚未就绪时，可编辑的禁用设置放在 `pending` 中，顶层字段保持只读。适配器在启动原生写者进程前检查 Hook，仅在就绪时向进程传递禁用列表。只有单独确认的 `backend.setToolHook` 能修改原生文件。目标路径、模板、备份和冲突检查均由适配器负责。开启 `Factory.CustomNames` 后，`Tools` 仅作建议列表，允许输入任意合法工具名。打开写者时，daemon 会将当前禁用列表拍成快照写入 `OpenRequest.DisabledTools`，避免并发修改影响进行中的打开操作。

## 参考实现（Pi、Codex 与 Antigravity CLI）

三个内置适配器代表了不同的原生架构与可复用设计模式：

| 维度 | Pi（[pi.go](../internal/daemon/backend/pi.go)、`backend/pi/`） | Codex（[codex.go](../internal/daemon/backend/codex.go)、`backend/codex/`） | Antigravity CLI（[agy.go](../internal/daemon/backend/agy.go)、`backend/agy/`） |
| --- | --- | --- | --- |
| 存储与索引 | 单文件 JSONL 会话；`Storage.Files: true`；`driver.BranchEvidence`；`Projection{RecordedContext: true}` | App Server stdio JSON-RPC；`Storage.Deletion: true`；`driver.ReceiptEvidence`；`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}` | `Storage.Deletion: true` 仅通过 `agy conversations clean`；严格只读 SQLite + Protobuf 历史及 `brain/<id>/.user_uploaded/` 光栅图片侧车（`backend/agy/store/`，仅限 CLI `antigravity-cli`）；`Detect` 要求 `agy` 可用且 CLI 目录已存在；`Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}` |
| 进程模型 | 每个活跃写者一个受监管 RPC 进程；冷读直接解析本地 JSONL | 每个活跃会话一个专用写者子进程；冷读使用 30 秒短生命周期元数据子进程（[driver.go](../internal/daemon/backend/codex/driver.go)） | 每个活跃会话一个专用 `agy acp` 子进程，使用 `driver.RequestRunner`；冷态 `Models` 调用 `agy models`，冷读历史直接只读 SQLite |
| 进程清理 | Linux 子收割进程：重执行 `/proc/self/exe`（`argv[0] = "mogud-pi-reaper"`、`PR_SET_CHILD_SUBREAPER`），stdio 直连 `mogud`，在写者交接/关闭前收割脱离的工具子进程（[supervisor_linux.go](../internal/daemon/backend/pi/runtime/supervisor_linux.go)） | 独立进程组（`Setpgid: true`），经共享的 `procutil` 配合 Linux `waitid(WNOWAIT)` 检测主进程退出并以进程组 `SIGKILL` 清理（[procutil.go](../internal/daemon/backend/procutil/procutil.go)、[proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go)、[observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)）；空闲回收前 `BackgroundIdle` 检查 `thread/loaded/list`（[binding.go](../internal/daemon/backend/codex/binding.go)） | 独立进程组（`Setpgid: true`）+ 共享 `procutil` 的 `waitid(WNOWAIT)` / `SIGKILL` 清理（[client.go](../internal/daemon/backend/agy/client.go)、[binding.go](../internal/daemon/backend/agy/binding.go)）、`EOF: driver.FencedReleaseOnEOF`、`FenceCleanupFailure: true`，关闭前尽力执行 `session/close` 刷盘，空闲回收前以 SQLite `not_fully_idle` 核验 `BackgroundIdle` |
| 工具开关 | `CustomNames: true`；白名单 `StartupArgs`，合并重复 `--exclude-tools` / `-xt` 与 `OpenRequest.DisabledTools`（[args.go](../internal/daemon/backend/pi/args.go)） | 5 个固定原生开关（`shell_tool`、`request_user_input`、`update_plan`、`view_image`、`web_search`，见 [capabilities.go](../internal/daemon/backend/codex/capabilities.go)） | `CustomNames: true`；[可选工具 Hook](configuration.zh-CN.md#antigravity-cli-工具开关) 通过写者环境变量 `MOGU_AGY_DISABLED_TOOLS` 接收精确名称；白名单 `StartupArgs`（`--disable-telemetry`、`--sandbox`，见 [args.go](../internal/daemon/backend/agy/args.go)）；仅放行一次性审批（`allow_once` / `reject_once`，严格校验 `sessionId` 与过滤前原始 `optionId` 唯一性，仅在活跃提示轮次内单一无歧义 `allow_once` 且带 `toolCallId` 时设置 `CanApproveOnce: true`，并通过 `DirectoryTrustScope` 接入全局/`backendTrust.agy` 分级策略与内存级会话信任） |
| 问卷（`ask_question`） | 临时 `--extension` 脚本 + `0600` 权限 `connection.json`（不经 argv/环境变量传凭据）访问回环 MCP，退出时回收并删除临时目录（[mcp.go](../internal/daemon/backend/pi/mcp.go)） | 原生 `item/tool/requestUserInput`（1–16 题，复用 `questionnaire.Form`，未禁用 `request_user_input` 时按写者启用 `features.default_mode_request_user_input`，见 [questions.go](../internal/daemon/backend/codex/questions.go)）+ 保留通过 stdio 注入临时 `"mogu_<rand>"` MCP 配置（`tool_timeout_sec: 86400`）与 `mcpServer/elicitation/request` 审批围栏（[mcp.go](../internal/daemon/backend/codex/mcp.go)）；内置 `@host` 协作卡片（[card-collab.json](../internal/daemon/backend/tooldefs/codex/card-collab.json)） | 原生 ACP `elicitation/create`（`mode: "form"`，复用 `questionnaire.Form`，固定发送 `mcpServers: []` 且绝不调用 `OpenRequest.IssueMCP`，见 [elicitation.go](../internal/daemon/backend/agy/elicitation.go)） |

**Antigravity CLI 用量。** 1.6.4 的 `usage_update._meta.antigravity.turnUsage` 与 `session/prompt` 响应的 `result.usage` 上报同一请求的累计用量。仅采纳 `cachedWriteTokens` 为零或缺失且满足 `totalTokens = inputTokens + cachedReadTokens + outputTokens` 的快照。不要将 `thoughtTokens` 重复计入输出。`used` 和 `size` 仅用于上下文。再次发送提示时无法原子核对目标轮次。

**Antigravity CLI 冷标题。** 启动列表只查内存缓存。未命中时，后台只读核对本机 CLI 会话身份和工作目录。与打开会话时一样，列表优先显示有效的原生标题，其次是首条用户输入。冷读只检查前 32 个步骤中的首条用户输入（载荷不超过 64 KiB）。取不到可用文本时才回退到原生预览，因为预览可能随对话变化。身份无法核实或元数据字段超过 1 MiB 时不返回标题。客户端收到 `sessions.changed` 后刷新列表，不打开会话、不启动写者，也不把标题写进索引。

编写新适配器时值得复用的关键细节：

- **按写者隔离后代收割。** 在 Linux 上，Pi 为每个写者分配独立 subreaper，而不是把 `mogud` 自身设为 subreaper。Codex 与 Antigravity CLI 经 `procutil` 使用 `waitid(WNOWAIT)` 观测组长退出，不被继承 stdout 的后台进程阻塞。在回收组长前向进程组发送 `SIGKILL`，这不能覆盖已离开该组的后代。短命命令使用 `procutil.RunGroup`。`WaitDelay` 限制管道排空时间，不限制后代进程的寿命。
- **凭据不进 argv、环境变量或持久配置。** Pi 使用临时 `0600` 权限的 `connection.json`；Codex 仅通过私有 stdio 的 `thread/start` / `thread/resume` 配置下发 Bearer token，并在 MCP 审批对话框保持 `CanApproveOnce: false`（防止审批信任自动放行 `ask_question`），同时回复中省略 `_meta` 避免持久化永久批准；Antigravity CLI 直接走原生 ACP 问卷协议，不注入 Mogu MCP 凭据，且会话信任、目录信任与 `trustAll` 绝不代答任何后端的普通问卷。
- **处理滞后回读而不重试 `Send`。** 若原生元数据可能滞后于 ACK（`Projection{EventualHistory: true}`），请用 `driver.AwaitReadback`（[readback.go](../internal/daemon/driver/readback.go)）做只读重试，绝不重放写请求。

### 共享适配辅助包

- **`internal/daemon/backend/activity`**（[reader.go](../internal/daemon/backend/activity/reader.go)）：支持取消的读取器（`Cancellable`）、由调用方指定上限的 JSONL 行读取器（`ReadLine`）及校验 inode 的常规文件访问器（`VisitRegular`）。
- **`internal/daemon/backend/fsutil`**（[root.go](../internal/daemon/backend/fsutil/root.go)、[json.go](../internal/daemon/backend/fsutil/json.go)、[trust_unix.go](../internal/daemon/backend/fsutil/trust_unix.go)）：基于 `os.OpenRoot` 的防符号链接有界读文件工具（`ReadRootFile`）、规范 JSON/字符串摘要（`CanonicalJSONDigest`、`DigestStrings`）以及 Unix 可信根目录与属主核验（`ResolveTrustedPath`、`CheckTrustedRoot`、`CheckDirOwned`、`CheckRegularOwned`）。
- **`internal/daemon/backend/procutil`**（[procutil.go](../internal/daemon/backend/procutil/procutil.go)、[proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go)、[observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)）：共享的子进程进程组设置、取消与清理工具（`SetGroup`、`KillGroup`、[`RunGroup`](../internal/daemon/backend/procutil/run.go)）以及分平台主进程退出观测（`ObserveExit`）。
- **`internal/daemon/backend/questionnaire`**（[form.go](../internal/daemon/backend/questionnaire/form.go)、[questions.go](../internal/daemon/backend/questionnaire/questions.go)）：后端无关的多步问卷状态机（`Form`）以及与写者生命周期事件串行化的 MCP 问卷泵（`Inbox`）。
- **`internal/daemon/backend/tooldefs`**（[files.go](../internal/daemon/backend/tooldefs/files.go)）：纯数据内嵌 `*/tools.json` 与 `*/card-*.json`，供 `internal/daemon/toolview` 加载（[defaults.go](../internal/daemon/toolview/defaults.go)）。

## 新增后端检查单

1. **实现适配包。** 新建 `internal/daemon/backend/<kind>/`，实现 `driver.Driver`、`driver.Binding`、`driver.Capabilities`、`driver.ExecutionPolicy` 及原生协议能够可靠支持的可选接口；建议在 `capabilities.go` 中为驱动和绑定添加编译期接口断言（`var _ driver.<Interface> = ...`），确保冷读无副作用并遵守 `Receipt.State`、`Input.ConfirmSettings` 与 `Close()` 不变量。
2. **添加工厂注册文件。** 新建 `internal/daemon/backend/<kind>.go`，在 `init()` 中调用 `register(Factory{...})`；配置 `Kind`、`Name`、可选 `Detect`（不要设置 `Implicit: true`，只能有一个隐式启用的工厂）、`Check`、`Index`、`Projection`、`Storage`（仅匹配具体驱动指针）以及 `Tools` / `CustomNames`。
3. **提供内嵌工具声明。** 新建 `internal/daemon/backend/tooldefs/<kind>/tools.json`（[声明式工具视图](tool-views.zh-CN.md)识别 `<kind>` 目标所必需；若工具使用 `server/tool` 寻址，设置 `{"qualifiedNames":true}`），按需附带 `card-*.json` `@host` 模板。
4. **按需接入交互式问卷。** 若后端支持原生提问协议，在适配包内将其转换为 `internal/daemon/backend/questionnaire` 中的 `Form`；若无原生问卷协议，可按需通过 `OpenRequest.IssueMCP` 接入 daemon 的 `writerMCP`（[mcp.go](../internal/daemon/mcp.go)）与 `questionnaire.Inbox`，在启动失败、退出和 `Close()` 时撤销授权，并遵守 `OpenRequest.DisabledTools`（以及任何命令行排除开关）。
5. **核对配置与自检。** 复用现有能力与 `driver.ExecutionPolicy` 语义时，接入新后端无需修改任何中性核心 daemon（`backend/` 之外的 `internal/daemon`）、TUI 或 Web 生产文件；确认 `mogud.json` 的 `backends`（`"driver": "<kind>"`）、命令行覆盖项（`--backend-bin`、`--backend-root`、`--backend-arg`）以及 `mogud doctor` 直接生效。
6. **补充假进程夹具与门禁测试。** 在 `tests/` 下添加隔离的假进程夹具，在 `internal/daemon/backend/<kind>/` 中补齐单元与契约测试，确认后端测试、架构门禁与 Web 边界测试全部通过。

## 一致性测试

- **适配器契约套件：** [contract.go](../internal/daemon/driver/drivertest/contract.go) 中的 `drivertest.RunContract(t, fixture)` 对每个适配器夹具运行五组中性用例（参考 [contract_test.go](../internal/daemon/backend/codex/contract_test.go)、[contract_test.go](../internal/daemon/backend/agy/contract_test.go) 与 [driver_test.go](../internal/daemon/backend/pi/driver_test.go)）：
  - `cold-open-send-stop`：校验 `Driver.Namespace` 非空且与 `Key` / `Missing` 一致；冷读 `ReadHistory` 返回种子叶节点、`Through` 与 `Fingerprint`；带 `Resume` 的 `Open` 保持 `{Key, Epoch}` 并先发出 `IdentityReady`；可选 `driver.IdleChecker` / `driver.LiveHistoryReader` / `driver.LiveCatalog` 在发送前状态有效；`Send`、`driver.WriteBarrier.SendWritten` 或 `driver.RequestRunner.StartRequest`（关闭 `written`）返回 `Accepted` 及合法的 `Disposition` 或终态 `Outcome`（`Started` 下有键后端须返回非空 `TurnID`，无键后端须实现 `driver.IdleChecker`）；`Stop` 成功，且 `Close()` 返回前已关闭 `Events()`（事件归属、`Seq` 严格单调且 `TurnEnded.Outcome` 合法）并支持幂等二次关闭。
  - `create-close`：新建 `Open` 在驱动 `Namespace` 下分配独立非空的 `Key.ID` 并先发出 `IdentityReady`；`Close()` 幂等且返回前关闭 `Events()`；关闭后 `Send` / `SendWritten` / `StartRequest` 返回错误且状态为 `NotWritten` / `RequestNotWritten`（同时关闭 `written`），`Stop` 与可选 `ConfirmIdle` / `ReadLiveHistory` / `LiveModels` 均拒绝执行。
  - `missing-cold-session`：对格式合法但不存在的键执行冷读 `ReadHistory` 返回 `driver.ErrNotFound`。
  - `cold-reads`：校验 `Discover` 分页可发现种子会话、`CWD` 及一致的 `Namespace`、`Models` 返回模型 ID 非空且无重复的 `[]driver.RouteModel`、`ReadHistory` 校验固定 `Through`/`Fingerprint` 边界（指纹过期或缺少 `Through` 时返回 `driver.ErrHistory`），以及 `ReadHistory`、`Discover`、`Models` 在已取消上下文下返回 `context.Canceled`。
  - `write-barrier`：当夹具提供可选的 `Fixture.HoldAck` 门禁时，通过 `drivertest.VerifyWriteBarrier` 在阻塞原生 ACK 或请求终态的条件下验证 `driver.WriteBarrier.SendWritten` 或 `driver.RequestRunner.StartRequest` 先关闭 `written`、`Stop` 可在阻塞期间执行，且放行后返回 `Accepted`。
- **daemon 装配测试：** 使用 [fake.go](../internal/daemon/driver/drivertest/fake.go) 中的可编程内存假驱动验证执行策略、投递回执、空闲回收与交接逻辑，无需拉起真实进程。
- **边界与分层验证：** 每次新增或重命名后端 kind 时同步运行 `internal/archtest` 与 Web 边界测试；隔离测试环境与分层验证命令见[测试指南](testing.zh-CN.md)。

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```
