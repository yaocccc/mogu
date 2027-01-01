# internal/daemon 开发速查

全仓库硬约束见根 [AGENTS.md](../../AGENTS.md)，模块边界与后端契约见[架构](../../docs/architecture.md#模块与依赖边界)、[后端接入](../../docs/backends.md)。

## 状态归属与关键流

- **状态归属**：`Server`（[server.go](server.go)、[handle_registry.go](handle_registry.go)）持查找表（`handles` / `byLogical` / `files`）、关闭围栏 `routeCleanup` 与活跃投影 `live`；单会话运行态、快照与订阅窗口由单 goroutine `handle` actor（[handle.go](handle.go)）独占；`epoch` 在 [binding.go](binding.go)（`sessionBinding`）递增，[execution/controller.go](execution/controller.go)（`Controller.Open`）校验其单调性并管单一写者槽；逻辑会话与投递账本持久在 `catalog.Store`（[catalog/store.go](catalog/store.go)）。
- **入站到投影**：`Server.dispatch` / `dispatchSession` 经 `handle.deliver` 入队；业务变化走 `handle.publish`，纯展示刷新直接调 `refreshPresentation` → `advanceSnapshot` / `diffItems`（[projection.go](projection.go)）推 `session.patch`。
- **派发**：[route_send.go](route_send.go) 的 `submitInput` 先查重（`LookupSubmission`），`registerInput` 调 [RegisterOperation](catalog/operations.go) 登记 `registered`。只有 `writeBound` 的 CAS 成功转入 `send_attempting` 才能派发，回读不授予写许可。
- **回执**：`handle` 持有 `routeDelivery`；[logical.go](logical.go) 冷开时按账本顺序构建待处理列表，[route_receipt.go](route_receipt.go) 的 `notifyOperation` 先用 `cacheOperation` 更新投影，再发事件。客户端按原 `operationId` 查账：[TUI `queryOperations`](../tui/operations.go)、[Web `queryReceipt`](../../web/src/stores/sessions.ts)。

## 高频任务与测试入口示例（非穷举）

在**仓库根目录**运行。下表的 `RUN` 过滤词用于 `PKG=./internal/daemon`；改子包或架构守卫时另跑对应包的测试，每次指定一个 `PKG`。

```sh
make test PKG=./internal/daemon RUN=TestCodexReceiptAfterWriterExit RACE=1
make test PKG=./internal/daemon/transcript RACE=1  # 摘要、预览、占位与 JSON 字节预算
make test PKG=./internal/daemon/preview RUN=TestFilePreview RACE=1  # Linux
make test PKG=./internal/daemon/worktree RUN=TestWorktreesLimit RACE=1
```

| 高频任务 | 入口文件与符号 | `RUN` 过滤词示例 |
| --- | --- | --- |
| RPC 分发与动作门禁 | [server.go](server.go)（`dispatchSession`）、[actions.go](actions.go)（`sessionActions`） | `TestAuthAndDispatch`、`TestPiDraftOwnerActionsWire` |
| 文件预览（Linux 测试） | [fs_preview.go](fs_preview.go)（`previewFile`、`startPreview`、`canPreview`）→ [preview/data.go](preview/data.go)（`Read`）、[preview/unix.go](preview/unix.go)（`openRegular`） | `TestFilePreviewDeferred`、`TestFSPreviewPiMembership` |
| 工作树选择与创建 | [worktrees.go](worktrees.go)（`requestWorktrees`、`worktreeError`）→ [list.go](worktree/list.go)（`VerifyMember`）、[create.go](worktree/create.go)（`Create`） | `TestWorktreesSelectionWire`、`TestWorktreeResetRejectsConcurrentCommit`、`TestWorktreeAddOutcomeUnknown`、`TestDelegateWorktreeGitAddFailureHint`（Linux） |
| 工作树删除 | [subagent_worktree.go](subagent_worktree.go)（`subagentWorktreeIdentity`）、[worktrees.go](worktrees.go)（`removeSessionWorktree`）→ [removal.go](worktree/removal.go)（`InspectRemoval`） | `TestSubagentWorktreeIdentity`、`TestSubagentWorktreeRemoval` |
| 设备配对与撤销 | [pairing_http.go](pairing_http.go)（`servePair`、`revokeDevice`）、[pairing.go](pairing.go)（`reserve`、`approve`）、[pairing_store.go](pairing_store.go)（`save`） | `TestPairingFlowAndRevoke`、`TestPairingRevokeDuringHandshake`、`TestDevicesFileFailsClosed` |
| 发送准入与写者边界 | [route_send.go](route_send.go)（`submitInput`、`writeBound`）、[binding.go](binding.go)（`sessionBinding`） | `TestDirectAdmissionFences`、`TestBinding` |
| 回执投影与待处理集合 | [receipt_projection.go](receipt_projection.go)（`statusOf`、`updatePendingOperations`、`unresolved`、`hasUnknown`） | `TestStatusOf`、`TestPendingOperations`、`TestDeliveryPendingQueries` |
| 写者退出与迟到 ACK | [route_receipt.go](route_receipt.go)（`interruptRouteOperations`、`finishBound`）→ [route_settle.go](route_settle.go)（`retryAccepted`） | `TestCodexReceiptAfterWriterExit`、`TestDelegateEndBeforeExitAndLateACK` |
| 账本重试 | [route_settle.go](route_settle.go)（`terminalDebt`、`writeTerminal`、`retryTerminal`） | `TestPermitCommitReadbackUnavailable`、`TestControllerPiNextReceiptDebtR5` |
| 崩溃恢复与人工确认 | [route_recovery.go](route_recovery.go)（`recoverCreates`、`acknowledge`） | `TestMultiBackendRouteRecoveryWire`、`TestMultiBackendAcknowledgementKeepsWriterWire` |
| 窗口历史与快照投影 | [projection.go](projection.go)（`advanceSnapshot`）、[history.go](history.go)（`transcriptWindow`、`windowItem`、`prepareWindowPatch`） | `TestWireTranscriptWindow`、`TestWindowPatchFanoutMatchesSinglePeerBytes`、`TestDeferredHydrationCancellationRevisionAndCleanup` |
| 工具摘要、占位与预览 | [tool_projection.go](tool_projection.go) 选择视图；`transcript/` 处理[摘要](transcript/summary.go)、[占位](transcript/deferred.go)、[预览](transcript/preview.go)与[字节计量](transcript/budget.go) | `TestLazyToolLiveMixedSubscribers`、`TestToolDisplayDeferredIdentity`、`TestWindowDeferredPreviewRoom` |
| 空闲写者回收 | [idle.go](idle.go)（`idleQueue`、`bindingIdle`） | `TestIdlePressure` |

## 局部陷阱

- **预览授权**：`cwd` 是路径基准，不是沙箱。actor 在准入和回包入队前都用 `canPreview` 复检目录、句柄和订阅权限（与插件、工具视图共用 [readableEpoch](plugin_panel.go)）。`preview.Read` 不做授权。
- **工作树副作用**：已受理的创建不随连接取消；结果未知不自动重试或清理。保留 [ErrUnknown 与 ErrAddFailed](worktree/worktree.go) 的区别，[agentToolError](delegate_tools.go) 据此提示。删除须持 `treeWrite`，在 `ReserveWorktree` 后用 `worktreeForDeletion` 复核原确认标识。
- **配对与撤销**：窗口、尝试计数、批准与设备持久化共用 `pairing.mu`，留在根包。`approve` 先落盘再向等待连接交付凭据；`revokeDevice` 先撤销设备再断开连接。
- **窗口预算**：只计 `items` 数组的 JSON 字节。`ToolSummary` 按需展开，`DeferredBytes` 标记可分块加载的原始大小，二者不能互换。分页顺序、增量选择、补水与缓存留在 actor。
- **共享快照 COW**：`h.routes.pending`、`h.snapshot.Items`、`h.git` 与已发布快照共享引用，变更须替换新切片或新值（如 `updatePendingOperations` / `slices.Clone`），不得原地写。
- **写者回调与锁顺序**：勿持 `s.mu` 调 `h.post`。普通写者回调回到 actor 后，须用 `matchesWriter` 校验当前写者与 `epoch`；事件走 `acceptsEvent`。
- **写者退出后的迟到 ACK**：仅当 `acceptedDebt.mode == awaitLateReceipt` 且 `operationId`、原写者与来源 `epoch` 均匹配时，`finishBound` 才能用带 `TurnID` 的 `Accepted` 补证据。不得恢复旧轮次、改动新写者或重复回复。
- **回执投影不裁决迁移**：`Seq` 只按同一 `operationId` 的状态优先级过滤迟到回执；`submit` 迁移由 `catalog.Store.AdvanceOperation` 校验。待处理不等于送达不明：`create_unknown` 计入 `hasUnknown`，单独出现不触发 `unresolved`。
- **回执重试与未发布草稿**：回执持久化失败只重试账本，不重发输入；`h.creation != nil` 私有草稿不入 `byLogical`（仍在 `handles` 中，并借 `recoveryHandle` / `files` 参与恢复与冲突保护）。
