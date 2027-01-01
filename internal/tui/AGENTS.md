# internal/tui 开发速查

全仓库硬约束见根 [AGENTS.md](../../AGENTS.md)，交互与 PTY 集成检查见[使用指南](../../docs/guide.md)、[测试指南](../../docs/testing.md#pty-与多后端集成检查)。

## 状态归属与关键流

- **状态归属**：`Model`（[model.go](model.go)）持前景连接 `conn`、`generation`、布局 `lay` 与浮层；单主机状态打包在 `daemonScope`（[daemon_switch.go](daemon_switch.go)），切主机时停入 `parked`，`sidebarScope` 区分侧栏主机（`workspace`）与当前对话主机；`tab`（[tab.go](tab.go)）持权威 `snapshot`、本地草稿/回显、滚动折叠与回执记录。
- **有序 RPC 与代次**：调用经 `Model.call` → `client.Client.Ordered`（[conn.go](conn.go)）与事件按线序回到 `Model.Update` → `receive`（[receive.go](receive.go)）/`succeeded`（[response.go](response.go)）；`wireMsg` 核对 `generation`，`dropConnection` 递增代次并保留原 `operationId` 供只读查账（`queryOperations`）。
- **投影与渲染净化**：`historyDisplayItems`（[transcript_projection.go](transcript_projection.go)）在不改 `tab.snapshot.Items` 原位占位符的前提下叠加 `echoes` 与加载提示，交由 `render.TranscriptCache`（[render/transcript_cache.go](render/transcript_cache.go)）复用布局；不可信文本先经 `render.Clean`（[render/render.go](render/render.go)）净化。

## 高频任务与测试入口示例（非穷举）

在**仓库根目录**替换 `RUN` 运行下表过滤词（标注 `PKG` 的行须同步改包路径）：

```sh
make test PKG=./internal/tui RUN=TestUnknownFirstObservedByReceiptLookup
```

| 高频任务 | 入口文件与符号 | `RUN` 过滤词示例 |
| --- | --- | --- |
| 连接、快照补丁与重连恢复 | [conn.go](conn.go)（`call`、`dropConnection`）、[receive.go](receive.go)（`event`、`snapshotChanged`） | `TestReconnectAndRestartReopenByLogicalID` |
| 回执排序、发送门禁与只读查账 | [operations.go](operations.go)（`submitStep`、`queryOperations`）、[drafts.go](drafts.go)（`create`） | `TestUnknownFirstObservedByReceiptLookup`、`TestRoutedReceiptOrderingAndSendGate` |
| 侧栏纯规则（`PKG=./internal/tui/sidebar`） | [发送与发现顺序](sidebar/order.go)、[项目归属](sidebar/groups.go)、[活动与待答目标](sidebar/activity.go)、[摘要合并](sidebar/merge.go) | `TestAppendWorking`、`TestGroupRoot`、`TestChildActivity`、`TestMerge` |
| 侧栏投影、分页与操作 | [sidebar_projection.go](sidebar_projection.go)（`sideLive`、`sideMatch`、`sessionItem`）、[sidebar_groups.go](sidebar_groups.go)（`groupRecent`）、[sidebar.go](sidebar.go)（`runSide`） | `TestUnifiedSidebar`、`TestSidebar` |
| 多主机切换与后台监听 | [daemon_switch.go](daemon_switch.go)（`parkScope`、`sidebarScope`）、[daemon_watch.go](daemon_watch.go)（`startWatch`） | `TestDaemonSwitch` |
| 斜杠命令与快捷键注册/分发 | [commands.go](commands.go)（`builtins`、`slash`）、[keys.go](keys.go)（`key`）、[config/defaults.json](config/defaults.json) | `TestSlashCompletionAndDispatch`、`TestHelpUsesEffectiveKeys` |
| 窗口历史与按需分块读 | [history_window.go](history_window.go)（`deferredIntent`、`previousHistory`） | `TestHistoryWindow` |
| 终端渲染净化与缓存（`PKG=./internal/tui/render`） | [render/render.go](render/render.go)（`Clean`）、[render/transcript_cache.go](render/transcript_cache.go)（`TranscriptCache`） | `TestTerminalControlsCannotEscape`、`TestTranscriptCache` |

## 局部陷阱

- **侧栏先匹配再合并**：`sideMatch` 只在同一主机内匹配。先合并父会话自身信息，再投影子会话活动；子会话不能提供父行的标题、句柄或管理权限。整行排序，操作目标随行移动。主机选择、父行可见性、回执与分页仍由控制器处理，`sidebar` 不读 `Model`、`tab` 或连接。
- **解码失败直接重连**：`receiveJSON` / `updateJSON` 先解码再改状态，解码失败返回错误触发 `disconnected()`，不留半更新 `Model`。
- **勿原地改 `tab.snapshot.Items`**：`session.patch` 按下标与 `ID` 增量修补；本地 `echoes` 与延迟占位只在 `historyDisplayItems` 叠加；收到新 revision 须 `t.deferred.cancelRead()` 作废在途分块。
- **代次隔离与回执查账**：异步消息须核对 `generation` 防旧连接串态；消费回执走 `orderedStatus` / `pendingStatus`（`Seq` 按同一 `operationId` 的状态优先级过滤迟到回执，非状态迁移校验）；未知送达警告与草稿恢复受 `awaitingOutcome` 约束，避免重复覆盖后续编辑。
- **命令与快捷键入口分离**：新增快捷键须改默认键表 [config/defaults.json](config/defaults.json) 与分发入口 `Model.key`（[keys.go](keys.go)），用户可见项补到 `keymap`；斜杠命令注册在 `builtins`，由 `Model.slash`（[commands.go](commands.go)）分派。
