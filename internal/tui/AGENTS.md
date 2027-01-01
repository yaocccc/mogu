# internal/tui 开发速查

全仓库硬约束见根 [AGENTS.md](../../AGENTS.md)，交互与 PTY 集成检查见[使用指南](../../docs/guide.md)、[测试指南](../../docs/testing.md#pty-与多后端集成检查)。

## 状态归属与关键流

- **状态归属**：`Model`（[model.go](model.go)）持前景连接 `conn`、`generation`、布局 `lay` 与浮层；单主机状态打包在 `daemonScope`（[daemon_switch.go](daemon_switch.go)），切主机时停入 `parked`，`sidebarScope` 区分侧栏主机（`workspace`）与当前对话主机；`tab`（[tab.go](tab.go)）持权威 `snapshot`、本地草稿/回显、滚动折叠与回执记录。
- **有序 RPC 与代次**：调用经 `Model.call` → `client.Client.Ordered`（[conn.go](conn.go)）与事件按线序回到 `Model.Update` → `receive`（[receive.go](receive.go)）/`succeeded`（[response.go](response.go)）；`wireMsg` 核对 `generation`，`dropConnection` 递增代次并保留原 `operationId` 供只读查账（`queryOperations`）。
- **投影与渲染净化**：`historyDisplayItems`（[transcript_projection.go](transcript_projection.go)）在不改 `tab.snapshot.Items` 原位占位符的前提下叠加 `echoes` 与加载提示，交由 `render.TranscriptCache`（[render/transcript_cache.go](render/transcript_cache.go)）复用布局；不可信文本先经 `render.Clean`（[render/render.go](render/render.go)）净化。

## 侧栏投影与操作目标

- **先确定主机和身份**：[parent_visibility.go](parent_visibility.go) 的 `setLive` 与 [active.go](active.go) 的 `mergeLive` 维护发现状态；[sessions.go](sessions.go) 的 `sessionRef.match` 仅在同一主机内比较。双方都有逻辑 ID 时结果即定，否则只传可信句柄或路径。`historyKey` 用于索引，不代替匹配。
- **再组装一份行与目标**：[sidebar_projection.go](sidebar_projection.go) 的 `sideChoices` 为每个主机构造临时 `sideSource`，`sideMatch` 优先逻辑 ID，`history` 标记已绑定的实时行，`extras` 补未列出的活动或本地输入。仅工作区提供历史和项目操作。每个 `sideItem` 始终携带绘制行与目标；`sidebarSessions` 只滤掉控制行，不能用屏幕行号做数字快捷键索引。
- **修改规则而非控制器**：[sidebar/merge.go](sidebar/merge.go) 合并已匹配的摘要，[sidebar/activity.go](sidebar/activity.go) 汇总子任务状态，[sidebar/order.go](sidebar/order.go) 按发送时间排序并保持未确认任务的发现顺序；无发送记录的历史先走 [threads.Order](threads/threads.go)。首发回执能否参与排序仍由 [sidebar.go](sidebar.go) 的 `pendingFirstSendAt` 判断。
- **分组不改游标**：[sidebar/groups.go](sidebar/groups.go) 的 `GroupRoot` 优先已记录的归属，再按目录精确匹配，不做祖先匹配。[sidebar_groups.go](sidebar_groups.go) 的 `groupRecent` 过滤展示行；[recent_pages.go](recent_pages.go) 的 `mergeSessionPage` 按原始页推进游标。
- **父会话可见性**：[parent_visibility.go](parent_visibility.go) 按主机内的逻辑 ID 和请求代次区分待核实、可见、已归档。写者优先；普通页只证明列出的会话，只有完整的按 ID 查询才能凭缺席判断归档。补卡片标题和核实父会话可共用请求，不能把监听器忙闲或卡片 ID 当作可见性证据。
- **恢复列表**：[resume.go](resume.go) 的 `finishResumeCheck` 把同一游标的一次即时重查与当前防抖首页配对；重复变脏不阻塞翻页，也不向侧栏授权。
- **命中与保密**：[sidebar.go](sidebar.go) 的 `sideHit` 复用 [render.SidebarRowActionAt](render/sidebar_history.go)，鼠标和键盘共用 `runSide`。已归档父会话只可显示中性的待答子任务入口；[sidebar_tooltip.go](sidebar_tooltip.go) 的 `tooltipTarget` 必须按当前投影复核，不能凭旧行身份恢复标题或管理按钮。

## 高频任务与测试入口示例（非穷举）

在**仓库根目录**替换 `RUN` 运行下表过滤词（表中另标 `PKG` 的行须同步更换包路径）：

```sh
make test PKG=./internal/tui RUN=TestUnknownFirstObservedByReceiptLookup
```

| 高频任务 | 入口文件与符号 | `RUN` 过滤词示例 |
| --- | --- | --- |
| 连接、快照补丁与重连恢复 | [conn.go](conn.go)（`call`、`dropConnection`）、[receive.go](receive.go)（`event`、`snapshotChanged`） | `TestReconnectAndRestartReopenByLogicalID` |
| 回执排序、发送门禁与只读查账 | [operations.go](operations.go)（`submitStep`、`queryOperations`）、[drafts.go](drafts.go)（`create`） | `TestUnknownFirstObservedByReceiptLookup`、`TestRoutedReceiptOrderingAndSendGate` |
| 侧栏规则（`PKG=./internal/tui/sidebar`） | [sidebar/](sidebar/)（`SortWorking`、`MergeHistory`、`GroupRoot`、`Activity`） | `TestSortWorking`、`TestMergeHistory`、`TestGroupRoot`、`TestChildActivity` |
| 侧栏身份、首发与分页 | [sidebar_projection.go](sidebar_projection.go)（`sideLive`、`sideChoices`）、[sidebar_groups.go](sidebar_groups.go)（`groupRecent`） | `TestSidebarSourceHistory`、`TestUnifiedSidebar`、`TestSidebarGroupPages` |
| 刷新后的焦点、点击与隐藏操作 | [sidebar.go](sidebar.go)（`restoreSideFocus`、`runSide`）、[sidebar_tooltip.go](sidebar_tooltip.go)（`tooltipClick`） | `TestSidebarRefreshTargets`、`TestSidebarArchivedTooltipRefresh` |
| 离页父会话与归档 | [tab.go](tab.go)（`requestTabTitles`）、[daemon_watch.go](daemon_watch.go)（`watchTitles`）、[pickers.go](pickers.go)（`resumeReady`） | `TestWatchParentListOrder`、`TestWatchWorkingParentFocus`、`TestWatchUnreadParentTitle`、`TestWatchUnverifiedParent`、`TestSidebarChildParentVisibilityRefresh`、`TestResumeTrailingChange` |
| 多主机切换与后台监听 | [daemon_switch.go](daemon_switch.go)（`parkScope`、`sidebarScope`）、[daemon_watch.go](daemon_watch.go)（`startWatch`） | `TestDaemonSwitch` |
| 斜杠命令与快捷键注册/分发 | [commands.go](commands.go)（`builtins`、`slash`）、[keys.go](keys.go)（`key`）、[config/defaults.json](config/defaults.json) | `TestSlashCompletionAndDispatch`、`TestHelpUsesEffectiveKeys` |
| 窗口历史与按需分块读 | [history_window.go](history_window.go)（`deferredIntent`、`previousHistory`） | `TestHistoryWindow` |
| 终端渲染净化与缓存（`PKG=./internal/tui/render`） | [render/render.go](render/render.go)（`Clean`）、[render/transcript_cache.go](render/transcript_cache.go)（`TranscriptCache`） | `TestTerminalControlsCannotEscape`、`TestTranscriptCache` |

## 局部陷阱

- **解码失败直接重连**：`receiveJSON` / `updateJSON` 先解码再改状态，解码失败返回错误触发 `disconnected()`，不留半更新 `Model`。
- **勿原地改 `tab.snapshot.Items`**：`session.patch` 按下标与 `ID` 增量修补；本地 `echoes` 与延迟占位只在 `historyDisplayItems` 叠加；收到新 revision 须 `t.deferred.cancelRead()` 作废在途分块。
- **代次隔离与回执查账**：异步消息须核对 `generation` 防旧连接串态；消费回执走 `orderedStatus` / `pendingStatus`（`Seq` 按同一 `operationId` 的状态优先级过滤迟到回执，非状态迁移校验）；未知送达警告与草稿恢复受 `awaitingOutcome` 约束，避免重复覆盖后续编辑。
- **命令与快捷键入口分离**：新增快捷键须改默认键表 [config/defaults.json](config/defaults.json) 与分发入口 `Model.key`（[keys.go](keys.go)），用户可见项补到 `keymap`；斜杠命令注册在 `builtins`，由 `Model.slash`（[commands.go](commands.go)）分派。
