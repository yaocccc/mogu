# 调查：兼容负担盘点（internal/daemon 根包）

状态：**调查文档，只供决策，未改动任何代码。** 文中“可删”指“放弃对应能力后可以删”，是否放弃由维护者决定。本文不受 [AGENTS.md](../../AGENTS.md) 中“保留兼容行为”规则的约束，只如实列出代价与收益；真正实施时需要先改写那些规则。

- 日期：2026-12-18。
- 基线：调查基于提交 `e1538df`。触发本文的只读审查基于 `c34336e`；两个提交之间 `internal/daemon` 没有改动，审查引用的根包行号在那个基线上是准确的，差异只在结论。写作期间 `main` 前进到 `2a60b59`：根包只有 `server.go`、`plugins.go`、`file_config.go` 因插件 HTTP 代理增加了约 20 行，不涉及本文分析的代码；`internal/tui/daemon_watch.go` 有改写。文中 `server.go` 和 `daemon_watch.go` 的行号已按 `2a60b59` 更新，其余文件的行号在两个提交上相同；关键词计数在 `2a60b59` 上复核过，没有变化。
- 方法：静态阅读代码和 Git 历史，没有构造删除补丁，没有读取任何真实状态目录。详见[第 1 节](#1-口径与基线)，没有核实的部分列在[第 6 节](#6-不确定项)。
- 配套文档：[会话状态机梳理](session-state-machine.zh-CN.md)。两份文档互相引用的编号（P1–P10、G1–G12）在各自文档内定义。

## 0. 结论速览

1. **“legacy”一词在根包里有七种含义，其中最多的两类不是可以直接删的旧负担。** 根包 163 个命中行里，41 行指“首个 Pi 实例”（默认 Pi 后端的现行执行路径，只是名字叫 legacy），60 行是对未协商客户端的访问保护。真正最重的负担是旧版混合历史，它只有 5 个关键词命中，却分散在 16 个文件、32 处 `segmented()` 判断里。**按关键词次数估算负担会同时高估和低估。**
2. **`compatRequest` 与 `routeRequest` 不是“旧客户端一条、新客户端一条”。** 分流按方法进行。官方 TUI 和 Web 在正常情况下同时走两条：`session.subscribe`、`session.history`、`session.dialog`、`session.commands`、`session.dequeue` 等都经 `compatRequest`。`compatRequest` 不能整条删除，能删的是它里面的旧 setter 排队、失败恢复和未协商客户端检查。
3. **旧式“一个会话横跨 Pi 和 Codex”的写入方只在测试里可达。** 生产代码不会再创建多成员会话、不会再写 `segments` 或 `transfers` 新行。审查看到的两处 `INSERT INTO segments`（`catalog/store.go:489`、`catalog/transfers.go:210`）行号准确，但它们所在的 `Claim` 和 `CommitHandoff` 没有任何非测试调用方。
4. **旧版混合历史不只是“只读支持”。** 已存在的多成员会话在满足条件时仍可续写当前成员、压缩（当前成员是 Codex 时）、推进检查点，这些是生产可达路径。但能产生这种数据的写入方只在 `3b66f9e`（12-12 14:29）到 `a52bee6`（12-12 16:33）之间作为生产代码存在，早于首个标签 `v0.1.1`（12-15）。**没有任何已打标签的版本能创建混合会话。**
5. **catalog 的 9 个 schema 版本不是 9 次发布。** 可见历史里只有三个提交改变版本号（7、8、9），四个标签全部是 v9。v1–v8 的升级链只服务未打标签的构建。
6. **最大的结构性重复不是兼容代码。** Pi 有两条执行路径：首个 Pi 实例走根包里的直连 RPC（`h.client`，代码里称 legacy actor），其余后端走 `execution.Controller`。前者是默认 Pi 后端的现行路径，不能当兼容删除；但它是 `handle` 与 `routeState` 字段膨胀的主要来源，见[状态机文档](session-state-machine.zh-CN.md#6-拆分方案)。

按“收益 / 风险”排序的可删项：

| 编号 | 内容 | 受影响方 | 生产代码收益（估算） | 风险 |
|---|---|---|---|---|
| P1 | 旧式转移写入方及其夹具 | 无（仅测试可达） | 根包约 60 行、catalog 约 150–200 行、handoff 与驱动约 85 行；测试 1078 行以上 | 低，但依赖它造数的测试要一起处理 |
| P2 | 旧版混合历史的读取与续写 | 只有在 12-12 两个提交之间的未发布构建上创建过跨后端会话的人 | 根包约 650–800 行、catalog 约 300 行，`routeState` 少 10 个字段 | 中：需要数据处置决定 |
| P8 | schema v1–v8 升级链 | 同上，外加 12-12 至 12-15 之间的未发布构建 | catalog 约 40–60 行，外加旧 DDL | 低到中：要先把新库的建表改成完整的基线 DDL |
| P3 | 未协商客户端的文件协议保护 | 不调用 `client.enableFeatures`、或只协商了 `logicalSessionsV1` 的连接 | 根包约 200–260 行，`Server.legacyBlocked` | 中：协议承诺 |
| P4 | 未协商 routes 的旧 Pi 方法 | 同上，以及 daemon 启动时没有就绪后端的情况 | 根包约 200–280 行、TUI 与 Web 的回退分支；`pi_applied` 表能否一起删不确定 | 中高：要先决定回退行为和直连命令的准入规则 |
| P7 | 旧磁盘格式 | 从更早的构建升级的状态目录；其中 `planUsage` 的设置迁移服务 `v0.1.1` 的用户 | 根包约 130 行 | 低 |
| P5 | 无窗口全量订阅 | 省略 `maxBytes` 的第三方客户端 | 很小 | 不建议删：它是协议文档写明的默认行为 |

行数都是静态估算，见[第 1 节的口径](#1-口径与基线)。

## 1. 口径与基线

**方法。** 通读 `internal/daemon` 根包的非测试代码；用类型检查过的 AST 工具生成 `handle`、`routeState`、`Server` 每个字段的读写交叉引用；用 `git log` 核对各路径的引入时间；用文本搜索确认 catalog 导出方法是否有非测试调用方。没有构造删除补丁，没有读取任何真实状态目录。

**行数口径。** “约 N 行”是按函数起止行和分支块估算的非测试物理行数，含注释和空行，不含替代实现。各路径之间有共享代码，不能相加。标注“测试”的数字来自 `wc -l`。

**时间线。** 以下日期来自 `git log`，是提交日期，不代表真实使用时间。首个提交可能是压缩导入，更早的开发历史不可见。

| 日期 | 提交或标签 | 事件 |
|---|---|---|
| 12-09 | `060b681` | 首个提交。`proto.Version` 为 1，此后从未改变 |
| 12-11 | `11a7da4` | 引入窗口订阅（`maxBytes`）和按需翻页 |
| 12-10 | `6738646` | 配对设备文件迁入状态目录，出现 `legacyDevicesPath` |
| 12-12 14:29 | `3b66f9e` | 引入 catalog（schema v7）、逻辑会话、能力协商、`compatRequest`、`legacyBlocked`、`timelineMembers`。生产代码能创建跨后端的混合会话 |
| 12-12 16:33 | `a52bee6` | 后端会话改为各自独立，跨实例交接改为新建会话。schema v8。旧写入方移入测试，出现 `Config.legacyDispatch` |
| 12-15 | `86aafa3` | schema v9（去掉 `discovery_state`） |
| 12-15 | `v0.1.1` | 首个标签，已包含以上全部提交 |
| 12-16 至 12-18 | `v0.1.2`–`v0.1.4` | schema 仍为 v9 |

**“legacy”计数。** 审查说“非测试 Go 代码中出现约 293 次”。当前全仓非测试 Go 代码中，含 `legacy`（不区分大小写）的行是 293 行，共 313 次匹配，与审查一致（审查数的是行）。按位置分布：

| 位置 | 匹配次数 |
|---|---|
| `internal/daemon` 根包 | 161 |
| `internal/tui` | 57 |
| `internal/daemon/session` | 37 |
| `cmd/mogud`（全部在 `testdata/native-wire.go`） | 14 |
| `internal/daemon/backend` | 10 |
| `internal/daemon/catalog` | 9 |
| `tests/multi-backend` | 8 |
| `internal/proto` | 7 |
| `internal/daemon/handoff` | 5 |
| 其他（`driver`、`view`、`toolview`、`plugin`） | 5 |

**根包命中的含义。** 对根包非测试代码搜索 `legacy|compat|兼容|旧版|deprecated|backward`，共 163 行。逐行归类如下，每行只归一类：

| 类别 | 行数 | 含义 | 是否兼容负担 |
|---|---|---|---|
| L1 | 41 | “legacy Pi”指首个 Pi 实例：`legacyInstance`、`legacyPath`、`LegacyConfig`、`not_legacy_pi` | 否，是默认 Pi 后端的现行路径，见 [P10](#p10-名为-legacy-但不是兼容负担的代码) |
| L2 | 60 | 未协商客户端的可见性与访问保护：`legacyBlocked`、`legacyRestricted`、`legacyVisible`、`detachLegacyRouteReaders` | 是，见 [P3](#p3-未协商客户端的文件协议保护) |
| L3 | 34 | 旧 Pi 方法：`legacySetter`、`legacySetting`、`legacyWait`、`createLegacyPi` | 大部分是，见 [P4](#p4-未协商-routes-的旧-pi-方法)；其中 `legacySetting` 另有现行用途 |
| L4 | 5 | 旧版混合历史与旧转移夹具 | 是，见 [P1](#p1-旧式转移写入方仅测试可达)、[P2](#p2-旧版混合历史的读取与续写) |
| L5 | 2 | 无窗口全量订阅 | 见 [P5](#p5-无窗口全量订阅) |
| L6 | 17 | 旧磁盘格式：配对设备、项目、fast、活动统计 | 是，见 [P7](#p7-旧磁盘格式与位置) |
| L7 | 4 | 与兼容无关：`slices.Backward`、“compatible client”提示语 | 否 |

## 2. 兼容路径清单

### 请求入口：compatRequest 与 routeRequest

这不是一条可删的路径，但它是审查提出的第一个问题，先说清楚。

分流发生在 `server.go:835-899` 的 `dispatchSession`，依据是**方法**，其次才是连接是否协商了 `modelRoutesV1`（`peer.routes`）：

| 方法 | 去向 |
|---|---|
| `session.submit`、`session.selectRoute`、`session.cancelPending`、`session.resumePending` | 只走 `routeRequest`；未协商 routes 的连接得到 `negotiation_required` |
| `session.models`、`session.abort`、`session.close` | 协商了 routes 走 `routeRequest`，否则走 `compatRequest` |
| `session.compact` | 协商了 routes 且会话由 controller 管理时走 `routeRequest`，否则走 `compatRequest` |
| `session.prompt`、`session.dequeue`、`session.setModel`、`session.setThinking`、`session.thinkingLevels`、`session.commands` | 走 `compatRequest` |
| `session.subscribe`、`session.history`、`session.itemChunk`、`session.unsubscribe`、`session.dialog`、`fs.files` | 走 `compatRequest` |
| `session.fork` | 单独处理：`forkSession`（`server.go:876-879`），不经过上述两条 |
| `session.workerTranscript`、`fs.preview`、不带会话的 `fs.files` | 单独处理 |

`routeRequestReady`（`route_wire.go:316`）处理 8 个方法，`request`（`requests.go:18`）处理 16 个，重叠的只有 `models`、`abort`、`close`、`compact` 四个。

连接有三档，不是两档：未协商（没有调用 `client.enableFeatures`）；只协商了 `logicalSessionsV1`；两项都协商。下文 P3 的保护有的按第一档判断（`p.logical`），有的按前两档判断（`p.routes`）。反过来，P4 的旧方法对三档连接都开放，只要会话通过兼容性检查（`requests.go:255`）。

`compatRequest`（`legacy_route.go:18-58`，41 行）本身只是 `request` 之前的一层检查：旧 setter 的排队、创建期间的身份保护、`handleAccess` 访问检查及其失败恢复、未协商连接的对话框限制。前三项里只有 setter 排队和失败恢复随 P4 消失；`handleAccess` 对所有客户端都需要。

**官方客户端走哪条？** 两条都走。TUI 在 `internal/tui/routes.go:31-47` 协商 `logicalSessionsV1` 和 `modelRoutesV1`；`internal/tui/keys.go:501-516` 在 `m.routes` 为真时发 `session.submit`，否则发 `session.prompt`。Web 在 `web/src/protocol/client.ts:301` 协商同样两项。两者的订阅、历史、对话框、命令列表始终经 `compatRequest`。

有两种情况官方客户端会落到未协商 routes 的分支：

- daemon 启动时没有任何就绪的后端。`server.go:184-194` 只在至少一个实例 `Health == driver.Ready` 时才声明 `modelRoutesV1`。
- TUI 的 `daemon_watch` 连接只协商 `logicalSessionsV1`（`internal/tui/daemon_watch.go:105-107`），它不发送输入。

### P1 旧式转移写入方（仅测试可达）

**是什么。** “一个逻辑会话横跨多个原生会话”的写入实现：在目标后端注入历史前缀、写 `transfers` 行、提交时新开一段。`a52bee6` 之后生产代码改为“跨实例 next 新建独立会话”，旧实现被搬进 `_test.go`，生产包里留下钩子和它依赖的状态。

**位置。**

| 位置 | 内容 | 行数 |
|---|---|---|
| `server.go:38` | `Config.legacyDispatch`，注释写明“populated only by pre-v8 test fixtures” | 1 |
| `native_handoff.go:85-88` | `startTransfer` 开头调用钩子 | 4 |
| `route_send.go:26` 及 4 处读取 | `routeState.transferCleaning`。**非测试代码里没有任何写入点**，读取在 `route_compact.go:23`、`route_fork.go:24`、`route_send.go:341`、`route_wire.go:325` | 约 6 |
| `route_send.go:83`、`route_close.go:135`、`route_wire.go:413`、`route_settle.go:336` | `routeState.unverifiedTurn`。非测试代码里只有清空，没有非空赋值 | 约 5 |
| `route_state.go:28-31` 及调用点 | `logicalTransition()`。在核对过的入口上为假（见下），它保护的分支在 `route_send.go:204-210`、`route_wire.go:464-469`、`route_state.go:112`、`route_receipt.go:326-333` | 约 35 |
| `catalog/store.go:472-494` | `Claim`，注释写明只用于构造旧夹具 | 23 |
| `catalog/transfers.go` | `BeginTransfer`、`HandleTransfer`、`EndEmptyPiTransfer`、`CommitHandoff` 及只被它们使用的辅助函数 | 约 100–140 |
| `catalog/segments.go` | `CandidateState`、`RetireUnpermittedPi`、`CheckpointMetadata` | 约 35 |
| `handoff/disclosure.go:139`、`:221` | `LegacyExportText`、`maskLegacyFlags` | 约 53 |
| `driver/handoff.go:42-50`、`backend/pi/handoff.go:88-100`、`backend/codex/handoff.go:21-33` | `driver.HandoffExport` 接口及两个驱动的 `ExportRecord`、`ExportRecordReason`。接口注释写明“for legacy fixtures” | 约 30 |

**`logicalTransition()` 在生产中何时为真。** 它要求 `transition` 为真且 `sending` 非空。非测试代码里把 `transition` 置真的只有 `logical_native.go:177`（原生改名或删除事务），而该处的前置条件要求 `!inFlight()`（即 `sending == nil`），并同时把 `legacySetting` 置真，`submitInput` 在 `route_send.go:190` 先因 `legacySetting` 拒绝。所以经客户端提交的输入走不到它为真的分支。`routePresentation` 返回的 `"transferring"` 在生产中不可达：`transition` 为真时 `legacySetting` 必为真，`route_state.go:89` 先返回 `"blocked"`。

有一个没有排除的窗口：跨实例交接的目标会话，其首条输入由 `native_handoff.go:148-155` 直接调用 `sendRoute`，不经过 `submitInput`；而 `withLogicalMutation` 的前置条件不检查 `routeState.first`。如果目标会话在首条输入派发之前被改名或删除，`transition` 为真期间 `sending` 可以变为非空，直到事务的空闲探测回投、发现 `inFlight()` 而放弃。如果这条输入在窗口内已经拿到派发许可（`send_attempting`），而写入方恰好此时退出，会走到 `route_receipt.go:326` 的 `FailTransfer` 分支，而这笔操作并没有转移记录；还没拿到许可时走的是普通的失败分支。这个时序是否真的可达没有验证；它说明的是，复用 `transition` 让旧转移的分支留在了现行标志的覆盖范围内。以上都是由写入点推断的，没有运行时证据。

**测试。** `legacy_transfer_cleanup_test.go`（105 行）、`legacy_transfer_dispatch_test.go`（495 行）、`legacy_transfer_plan_test.go`（478 行）在测试包内重建旧写入方，共 1078 行。另有 7 个测试文件直接调用 `LegacyTransfers`，18 个测试文件触及旧夹具的 API 或字段；套用旧写入方的测试夹具 `legacyQueueEdgeFixture` 有 12 处调用，分布在 8 个文件。这些测试里有一部分实际在保护现行行为（结算、对话框、队列），只是用旧夹具造数，不能整体删除。

**服务对象。** 无。生产二进制不会执行这些代码。

**删除后谁受影响。** 没有用户受影响。受影响的是依赖旧写入方造数的测试：如果保留 P2，需要先把它们改成读预制的旧索引样本；如果 P2 一并放弃，直接删除即可。

### P2 旧版混合历史的读取与续写

**是什么。** 对索引里**已经存在**的多成员逻辑会话的支持。这类会话的时间线由多个原生会话的分段拼成。

**审查说“只读支持”，实际不止。** 生产可达的行为有：

- 冷读：`logical.go:519-534`、`:681-687` 在成员数大于 1 且有分段证据时，按分段加载时间线并设置 `handle.timelineMembers`（唯一写入点 `logical.go:686`）。
- 续写当前成员：`route_wire.go:483-486` 在选路成功、没有历史缺口且未暂停时保存 `membership`，之后可以通过 controller 打开当前成员继续对话。
- 推进检查点：`route_settle.go:330-343` 在一轮结束、且没有其他未完成操作时核对并写回分段进度，失败时设置 `routeState.checkpoint` 阻塞后续发送；`route_compact.go:101-122` 在压缩后做同样的事（压缩只支持当前成员是 Codex 的情况）；空闲回合对账也会写检查点（`turn_reconcile.go:178-184` 经 `catalog/turn_evidence.go:92-95`）。
- 打开时核验：`logical.go:519-527` 在打开多成员会话时核验遗留前缀（`transfer_verify.go:89-130`）。
- 启动恢复：`catalog/operations.go:298` 把遗留的 `attempting` 转移标为 `unknown`。

**位置。**

| 位置 | 内容 | 行数 |
|---|---|---|
| `timeline.go` | `timelineEvidence`、`loadTimelineUsing`、`stripTimelineInput`、`installTimeline` 等。`projectNative`（37 行）被单成员读取共用，不在其内 | 约 257 / 362 |
| `transfer_verify.go` | `currentProgress`、`verifyPrefix`、`reconcilePrefixes` | 130 |
| `timeline_disclosure.go` | 分段披露范围 | 46 |
| `transfer_dispatch.go:99-153` | `reloadTransferTimeline` | 55 |
| `route_settle.go:76-106` | `checkpointBarrier`、`verifyCheckpoint` | 约 37 |
| 分散的分支 | `segmented()` 32 处（16 个文件）、`checkpoint` 17 处（12 个文件）、`historyGap` 13 处（10 个文件）、`displaySegment` 9 处、`logical.go` 与 `timeline.go` 中的 `plan.segments` 29 处 | 约 150–250 |
| `catalog/segments.go`、`catalog/transfers.go` | 去掉 P1 之后剩余的读取、核验和检查点代码。`CurrentMember` 的单成员分支、`saveOp` 需要迁出保留 | 约 250–300 |
| `catalog/turn_evidence.go`、`turn_reconcile.go:51-189` | 带分段的回合证据变体：`OpenSegment`、`SegmentTurnCandidates`、`SegmentArrival`、`ResolveSegmentTurn` | 约 40–80 |

**随之消失的状态。** `handle.timelineMembers`；`routeState` 的 `membership`、`timelineLoading`、`timelineAgain`、`checkHistoryFor`、`prefix`、`displayKey`、`displaySegment`、`historyGap`、`timelineVersion`、`checkpoint`。`pumpRoute`、`neutralIdleCandidate`、`retire`、`routePresentation`、`submitInput`、`compactRoute`、`prepareRouteClose`、`withLogicalMutation` 里各少一到两个条件项。详见[状态机文档第 7 节](session-state-machine.zh-CN.md#7-与兼容盘点的交叉)。

另外，生产中 `membership` 非空蕴含 `timelineMembers` 非空，后者只在 `file == ""` 的分支里设置，所以 `usesController()` 恒等于 `logicalOnly`，`segmented()` 恒等于 `timelineMembers != nil`。去掉 P2 后 `usesController()` 可以直接换成字段。

**服务对象。** 索引里已有多成员会话的状态目录。能写出这种数据的生产代码只存在于 `3b66f9e` 与 `a52bee6` 两个提交之间，没有进入任何标签。

**删除后谁受影响。** 只有在那段未发布构建上创建过跨后端会话、并且至今保留该状态目录的人。维护者可以用[第 4 节第 0 步](#4-建议的删除顺序)的只读查询确认自己的索引里有没有这种会话。原生历史（Pi 的 JSONL、Codex 线程）不受影响，受影响的是“把它们拼成一条时间线”的展示和续写。

**前置依赖。** 需要先决定已有混合会话的处置方式，见 [3.6](#36-旧混合历史数据的处置选项)。P1 应先于或与 P2 同时删除。

### P3 未协商客户端的文件协议保护

**是什么。** `3b66f9e` 之前的客户端按文件路径操作 Pi 会话，不知道逻辑会话。此后的 daemon 允许这类连接继续工作，但要防止它们看到或写入自己无法正确处理的会话（已被路由选择过的、非 Pi 的、混合的）。

**位置。**

| 位置 | 内容 | 行数 |
|---|---|---|
| `server.go:90`、`:197`、`:583`；`handle.go:114-131`；`legacy_route.go:62-79`；`route_wire.go:487-490`、`:519-528` | `Server.legacyBlocked` 及其维护：`legacyRestricted`、`updateLegacyView`、`detachLegacyRouteReaders` | 约 60 |
| `logical_live.go` | `liveForLocked` 里给未协商连接过滤和抹去字段的分支、`broadcastLiveLocked` 的双版本广播、`reconcileLive`（给未协商的 `session.new` 创建的 handle 补挂身份）。`reconcileLive` 是否还服务协商连接的文件型 handle 没有核实 | 约 60–80 / 95 |
| `logical_alias.go:135-167`、`:198-285` 中的 `!p.logical` 分支 | `legacyVisible`、`pureMember`、`checkFileAccess`、`handleAccessContext` 的相关分支 | 约 50 |
| `files.go:58-85` | 未协商连接的 `sessions.dirs` 与 `sessions.list` 范围限制 | 约 28 |
| `logical.go:539`、`:627`、`:730`、`:746-747`；`fork.go:76`、`:174`；`files.go:429`、`:483`；`requests.go:255` | 各处的 `legacyRestricted()` 或 `!p.logical.Load()` 检查 | 约 20 |

根包里 `p.logical.Load()` 有 19 处，`legacyRestricted()` 的调用有 8 处。

**服务对象。** 主要是不调用 `client.enableFeatures` 的连接：`3b66f9e` 之前的 TUI 和 Web（未打标签），以及按那时的协议写的第三方客户端。其中 `detachLegacyRouteReaders` 和分叉处的检查按 `p.routes` 判断，所以也覆盖只协商了 `logicalSessionsV1` 的连接。仓库内的 [最小客户端示例](../../examples/minimal-client/main.go) 要求两项能力都协商成功，不属于此类。`cmd/mogud/testdata/native-wire.go` 和若干测试里有不协商的连接，用来验证这层保护。

**删除后谁受影响。** 不协商的第三方客户端会失去全部会话访问。官方客户端不受影响。是否存在这样的第三方客户端，仓库里没有证据。

**前置依赖。** 这是协议行为变更：要么让 daemon 对未协商连接明确拒绝会话方法，要么提升 `proto.Version`。[协议文档](../protocol.zh-CN.md)第 150、285、426 行附近对“旧 Pi 客户端”和“回退到 `file`”有明文描述，需要同步改写。应与 P4 一起决定，单独删 P3 会放开原本被封锁的写入路径。

### P4 未协商 routes 的旧 Pi 方法

**是什么。** 在路由协议之前，客户端用 `session.prompt` 发送、用 `session.setModel` 和 `session.setThinking` 直接改 Pi 进程的设置、用带 `provider` 与 `modelId` 的 `session.new` 建会话。路由协议用 `session.submit` 和 `session.selectRoute` 取代了它们，但旧方法仍可用，并且要与路由选择保持一致。

**位置。**

| 位置 | 内容 | 行数 |
|---|---|---|
| `legacy_route.go:133-189` | `legacySetter`：旧 setter 的围栏、原生 RPC、读回确认 | 57 |
| `legacy_route.go:103-128`、`:89-99` | `checkAppliedPi`、`actualPiRoute`：Pi 重启后撤销“设置已应用”的证明 | 37 |
| `legacy_route.go:19-26`、`:31-48` | `compatRequest` 里的 setter 排队（`legacyWait`）和失败 setter 的查看恢复（`failedSetter`） | 约 26 |
| `requests.go:164-173`、`:207-238`、`:255-262` | `prompt`、`setModel`、`thinkingLevels`、`setThinking` 的处理和 `legacySetter` 分派 | 约 60 |
| `logical_create.go:79-104`；`route_wire.go:76-85` | `createLegacyPi` 和 `startNew` 的未协商分支 | 约 35 |
| `catalog/pi_applied.go` | `AppliedPi`，以及 `FencePiSettings`、`ConfirmPi` 的 `legacy` 分支。`CompatiblePi` 和 `pi_applied` 表不能直接删，见下 | 约 20–30 / 72 |
| `internal/tui` | `m.routes` 相关判断 68 处 | 未估算 |
| `web/src` | `routed()` 相关判断 26 处 | 未估算 |

**三点容易误删。**

- `routeState.legacySetting` 名字属于这条路径，但它还有第二个写入方：`logical_native.go:176-179` 把它当作原生改名与删除事务期间的提交准入栅栏。删除旧 setter 时这个字段要改名保留，不能一起删。
- `FencePiSettings` 和 `ConfirmPi` 也被现行的路由 Pi 发送调用（`route_send_pi.go:140`、`:180`，参数 `legacy=false`）。它们写入的 `pi_applied` 行被 `CompatiblePi` 和 `checkAppliedPi` 读取。
- **`CompatiblePi` 不只服务旧客户端。** 它是“直连 Pi 命令”的准入检查：两项能力都协商的连接在文件型 Pi 会话上调用 `session.commands`、`session.compact` 等不在豁免名单里的方法时，`handleAccessContext` 仍要求 `CompatiblePi` 为真（`logical_alias.go:258-268`）。这个检查除了“路由选择已应用到 Pi 进程”，还要求没有尾部栅栏、没有未决的路由提交（`catalog/pi_applied.go:13-15`）。所以放弃 P3、P4 之后，`pi_applied` 表和 `CompatiblePi` 还有现行读者。能否删表，取决于这些直连命令的准入规则怎么重写，本文没有设计。

**服务对象。** 这些方法对任何连接都开放，只要会话通过兼容性检查。实际使用它们的是：旧客户端；以及 daemon 启动时没有就绪后端、因而没有声明 `modelRoutesV1` 时的官方 TUI 和 Web。

**删除后谁受影响。** 旧客户端和第三方客户端失去发送与改设置的能力。官方客户端在“daemon 启动时没有就绪后端”这一情形下的回退路径消失，需要先决定替代行为，例如始终声明 `modelRoutesV1`，没有可用后端时让 `session.submit` 返回明确错误。**这一点本文没有验证**：没有确认 `Health` 在启动后是否会更新，也没有确认回退路径今天在该情形下是否真的可用。

**测试。** `legacy_route_wire_test.go`（223 行）。

### P5 无窗口全量订阅

**是什么。** `session.subscribe` 不带 `maxBytes` 时返回完整快照，之后收到未裁剪的补丁。`handle.subs` 里这种订阅的值是 `nil`，源码注释称为“legacy full subscription”（`handle.go:50`）。

**更正。** 订阅实际有三种，不是两种（`requests.go:47-95`）：带 `maxBytes` 的窗口订阅；不带 `maxBytes` 但带 `toolDisplay` 的全量订阅（值非 `nil`）；两者都不带的原始全量订阅（值为 `nil`）。`encodedItems`、`sizeRevision`、`sizeTracked`、`itemSizes` 四个字段也不只服务窗口订阅，全量时间线的大小预算同样用它们。后一点来自子任务调查，主笔没有逐行核实。

**服务对象与建议。** 官方 TUI 和 Web 都用窗口订阅。但[协议文档](../protocol.zh-CN.md)第 326 行和 AGENTS.md 第 45 行把“不传 `maxBytes` 返回完整快照”写成默认行为，它是最简单的第三方客户端的入口。专属代码很少（`nil` 分支约 5–12 行）。**建议不动**，只把注释里的“legacy”改掉。

### P6 协议残留字段

| 字段 | 位置 | 现状 |
|---|---|---|
| `SessionMeta.Owner` | `internal/proto/proto.go:533` | 注释写明只有更早的 daemon 设置。非测试代码没有赋值。可以在提升协议版本时删除 |
| `SessionMeta.ReadOnly`、错误码 `read_only` | `internal/proto/proto.go:83`、`:532`；`projection.go:220` | **不是残留。** AGENTS.md 第 54 行把它和 `Owner` 并列为“为兼容保留”，但它们有现行语义：没有可用写入方时为真。建议更正 AGENTS.md |
| `SessionMeta.Plan`、`PlanPlacement` | `internal/proto/proto.go:468-470`、`:583` | 官方客户端在 `v0.1.4` 后不再显示，字段保留给第三方 |
| `DialogResponse.TrustSession` | `internal/proto/proto.go:1115-1116` | 只为拒绝旧请求而解码 |
| `WSAuthSubprotocolPrefix` | `internal/proto/pairing.go:71` | 标了 Deprecated，只用于识别并拒绝旧的带凭据子协议 |

这些字段在根包里几乎没有专属代码，删除收益小，且都触及“协议只增不改”。建议留到决定提升 `proto.Version` 时一次处理。

### P7 旧磁盘格式与位置

| 位置 | 内容 | 行数 | 引入 |
|---|---|---|---|
| `pairing_store.go:48-121`、`:152-188` | 从 `~/.config/<配对目录>` 迁移配对设备文件到状态目录 | 约 80 | 12-10，早于首个标签 |
| `projects.go:238-240` | 容忍旧的重复项目条目 | 约 5 | 未查 |
| `fast.go:63-70` | `codex-fast.json` 里旧的布尔值映射为等级。这是 Pi 侧文件的格式，不属于 Mogu | 少量 | 外部格式 |
| `dashboard.go:218-228`；`session/activity.go`、`session/activity_ledger.go` | 旧热力图快照作为活动统计的下限（`Legacy` 字段） | 根包约 10，`session` 包未估算 | 12-13，早于首个标签 |
| `plugin_usage_state.go:34-75` | `planUsage` 的过滤设置迁到 `quota` | 约 40 | `v0.1.1` 发布、`v0.1.2` 被取代。**这是唯一能证明已发布后才变旧的数据** |

配对迁移涉及认证数据，删除前应确认没有状态目录还停在旧位置。AGENTS.md 第 52 行提到的旧版 `~/.config/mogu/locks` 没有任何生产代码，“兼容”只体现为不去读它。

### P8 catalog schema 升级链

**位置。** `catalog/schema.go:22-74` 是 v1–v9 的 DDL（其中 `oldNativeSessions`、`oldDiscoveryState` 是 v9 已改掉的旧表定义，但新库仍然从它们建起）；`:76-110` 按版本校验结构；`:168-241` 是加锁、备份、逐版本升级；`:254-322` 是备份文件的校验与写入。

**审查说“9 天内 9 个版本”。** 仓库从首个提交到今天正好 9 天，schema 版本也确实是 9。但可见历史里版本号只变过三次：catalog 在 `3b66f9e` 首次出现时就是 v7，同日 `a52bee6` 变为 v8，12-15 的 `86aafa3` 变为 v9。v1–v6 没有单独出现过。四个标签的 schema 都是 v9。

**服务对象。** v1–v8 的索引只可能来自未打标签的构建。

**能删什么。** 如果声明“只支持从 v9 升级”，可以删掉 v2–v9 的升级步骤（`catalog/schema.go:219-236`，约 18 行）、`oldNativeSessions` 与 `oldDiscoveryState`、`checkSchema` 和 `indexIdentity` 里的版本分支。**前提是先写一份完整的基线 DDL：** 现在新建索引也是先执行 v1 的 DDL、再跑完整条升级链（`catalog/schema.go:208-222`），v9 的结构校验也是从旧定义推出来的（`:83-86`）。直接删旧 DDL 和升级步骤会让全新安装建不出库。备份、加锁和“拒绝未知版本”的框架要保留给将来的升级。若同时做[第 3 节](#3-逻辑会话分段转移模型)的折叠，会新增一个 v10，此时“v9 → v10”是唯一需要支持的升级。

### P9 根包之外

以下来自子任务调查，主笔只抽查了关键结论，行数没有估算。

| 位置 | 内容 | 归属 |
|---|---|---|
| `internal/daemon/session/activity*.go`（37 次命中） | Pi 旧记录没有 ID 时的去重键、旧热力图下限 | P7，部分是 Pi 自身旧格式 |
| `internal/daemon/backend/pi`、`backend/codex`、`handoff`、`driver` | `LegacyConfig`（属 L1）；`HandoffExport` 相关（属 P1） | P1、P10 |
| `internal/tui`（57 次命中，另有 `m.routes` 68 处、`m.logical` 34 处） | 连接旧 daemon 时的降级：按文件重开、旧的恢复列表分页、旧设置键迁移 | P3、P4 的客户端一侧，以及“新客户端连旧 daemon” |
| `web/src`（75 次命中，18 个文件） | 同上，另有本地偏好迁移 | 同上 |
| `cmd/mogud/testdata/native-wire.go` | 用不协商的连接验证 P3、P4 | 测试 |

“新客户端连旧 daemon”的降级是另一个方向的兼容，本文没有展开。如果决定提升 `proto.Version`，客户端可以拒绝旧 daemon，这部分也能删。

### P10 名为 legacy 但不是兼容负担的代码

`legacyInstance()`（`logical_alias.go:23-31`）返回会话目录等于配置的 `AgentDir/sessions` 的那个 Pi 实例，也就是默认配置下唯一的 Pi 后端。这个实例上的会话有文件路径，可以被未协商客户端按文件打开，所以叫 legacy。但**协商了全部能力的官方客户端在这个实例上新建会话，走的也是这条路径**：`newNative`（`route_recovery.go:58-64`）判断目标是首个 Pi 实例时调用 `createRoutedPi`，创建带文件的 handle，由 `h.client` 直连 Pi RPC，而不是经 `execution.Controller`。

所以根包里有两套写入方实现：

| | 直连 Pi（“legacy actor”） | controller 写入方 |
|---|---|---|
| 适用 | 首个 Pi 实例上的会话 | Codex、其他 Pi 实例、旧版混合会话 |
| 句柄 | `handle.client`（`*rpc.Client`） | `routeState.writer`（`*execution.Session`） |
| 启动 | `ensureLive`（`live.go:30`） | `openRouteWriter`（`route_writer.go:16`）、`createRoute`（`route_wire.go:108`） |
| 发送 | `sendPiRoute`（`route_send_pi.go:22`）、`command`（`requests.go:289`） | `dispatchBound`、`writeBound`（`route_send.go:418-468`） |
| 关闭 | `stop`、`forceClosePi` | `confirmRouteClose`、`releaseClosingRoute` |
| 空闲判定 | `idleCandidate` | `neutralIdleCandidate` |

这不是兼容代码，删不掉。但它是结构上最大的重复：`internal/daemon/backend/pi` 里已经有一套经 controller 驱动 Pi 的实现（`backend/pi/binding.go` 等），用于非首个 Pi 实例。如果把首个 Pi 实例也迁到 controller 路径，直连路径连同它在两个结构体里的字段都可以消失。**本文没有评估两条路径的功能是否对等**（扩展 UI、fast 模式、分叉、命令列表、子会话转录等），这是一项重构而不是兼容删除，列在这里只为避免把它误算进“legacy”负担，或者反过来漏掉它。

L1 的 41 行命中建议改名（例如 `primaryPi`），不建议删。

## 3. 逻辑会话、分段、转移模型

### 3.1 当前模型

索引是 `<state-dir>/sessions/index.sqlite`，schema v9，共 16 张表。按引入版本：

| 版本 | 新增 |
|---|---|
| 1 | `logical_sessions`、`native_sessions`、`segments`（及唯一索引 `one_open`）、`member_instances`、`operations`、`transfers`、`create_intents`（及索引）、`uncertain_candidates`、`installation`；`discovery_state`（v9 删除） |
| 2 | 列表分页索引 `logical_page`、`cwd_page` |
| 3 | `client_creates`、`tail_fences` |
| 4 | `pi_applied` |
| 5 | 索引 `logical_transfers` |
| 6 | `list_clock` 及三个触发器 |
| 7 | `turn_targets` |
| 8 | `native_dispatch` |
| 9 | `discovery_roots`；删除 `discovery_state` 和 `native_sessions.discovery_batch` |

模型的核心关系是：一个 `logical_sessions` 行对应一到多个 `native_sessions` 行（成员）；`segments` 按顺序记录“哪一段历史属于哪个成员”；`transfers` 记录每次跨成员注入的前缀范围和回执。

### 3.2 新会话实际写什么

一个新会话落盘后是：1 行 `logical_sessions`、1 行 `native_sessions`、1 行以上 `member_instances`、若干 `operations` 及其附属行；**0 行 `segments`、0 行 `transfers`、0 行 `turn_targets`**。`native_handoff_wire_test.go:62-74` 对跨实例交接后的三个会话断言了“成员数为 1、分段数为 0、转移数为 0”。

跨实例 next 现在的做法（`native_handoff.go:84-160`）：读源会话的公开文本，调用 `newNative` 新建目标会话，用 `catalog.Redirect` 把这一次操作改挂到目标逻辑 ID 上（`operations` 与 `native_dispatch.origin_id`），源会话不变。不写分段，不写转移。

### 3.3 仍在写 segments 的代码路径

审查指出的两处插入都在，但都只有测试调用方：

| 位置 | 函数 | 非测试调用方 |
|---|---|---|
| `catalog/store.go:489` | `Claim` | 无。函数注释：只用于构造旧混合会话夹具 |
| `catalog/transfers.go:210` | `CommitHandoff` | 无 |
| `catalog/transfers.go:113` | `BeginTransfer`（插入 `transfers`） | 无 |

生产代码对这三张表**仍有更新**，全部只在已有旧数据时触发：

| 位置 | 操作 | 触发条件 |
|---|---|---|
| `catalog/segments.go:158-160` | `Checkpoint` 更新 `segments`、`logical_sessions.history_seq`、`native_sessions.confirmed_tail` | 会话是分段的（`route_settle.go:333`、`route_compact.go:118`、`route_settle.go:96`） |
| `catalog/turn_evidence.go:92-95` | `ResolveSegmentTurn` 经 `writeCheckpoint` 更新同样三处，不经过 `Checkpoint` | 空闲回合对账时，分段 `ordinal > 0` 且进度有变化 |
| `catalog/operations.go:270` | 插入 `turn_targets` | 该逻辑会话存在 `ordinal > 0` 的打开分段 |
| `catalog/operations.go:298` | 启动时把 `attempting` 的转移标为 `unknown` | 存在这样的行 |
| `catalog/transfers.go:243`、`:269` | `VerifyTransfer`、`FailTransfer` 更新 `transfers` | 存在未决转移。其中 `FailTransfer` 的唯一调用点在正常入口上不可达（见 P1） |

所以结论是：**新会话不写这三张表，与 AGENTS.md“禁止为新会话写分段”一致；但写入能力仍编译在生产包里，只靠“没有调用方”隔离。** `native_sessions.logical_id` 上也没有唯一约束，一对一是由调用方保证的，不是由 schema 保证的。

### 3.4 表与列的必要性

分类：**必要** = 一对一会话仍需要；**仅旧混合** = 只为多成员、分段、转移存在；**仅旧客户端** = 随 P3、P4 消失。

| 表或列 | 分类 | 依据 |
|---|---|---|
| `logical_sessions`（主体） | 必要 | 逻辑 ID、工作目录、别名（`name`）、隐藏、父子、路由选择及其版本、列表排序 |
| `logical_sessions.last_bound_native` | 仅旧混合 | 唯一写入点在 `CommitHandoff` |
| `logical_sessions.history_seq` | 仅旧混合 | 只由检查点写入（`Checkpoint`、`ResolveSegmentTurn`）推进 |
| `native_sessions`（主体） | 必要 | 原生键、所属实例、定位符、可用性 |
| `native_sessions.confirmed_tail` | 仅旧混合 | 只由检查点写入 |
| `native_sessions.fingerprint` | 不确定 | 看到的写入点在检查点写入；没有逐一追踪全部读者 |
| `native_sessions.source` | 不确定，倾向仅旧混合 | 写入是通用的（`catalog/store.go:378-384`）；看到的读取都在旧混合的候选判定里（`catalog/segments.go:78-125`、`:192-202`） |
| `member_instances` | 必要 | 同一原生会话在不同实例下的定位别名 |
| `segments`、索引 `one_open` | 仅旧混合 | 见 3.3 |
| `transfers`、索引 `logical_transfers` | 仅旧混合 | 见 3.3 |
| `turn_targets` | 仅旧混合 | 见 3.3 |
| `operations`（主体） | 必要 | 操作收据：幂等、派发、结果未知、终态 |
| `operations.source_native` | 仅旧混合 | 唯一写入点在 `BeginTransfer` |
| `native_dispatch` | 必要 | 派发时间；`origin_id` 记录跨实例交接的来源 |
| `create_intents`、`uncertain_candidates`、`client_creates` | 必要 | 创建意图与创建结果未知时的隔离 |
| `tail_fences` | 必要 | 人工确认后的尾部栅栏 |
| `pi_applied` | 不确定 | 最初为旧客户端可见性而设，但 `CompatiblePi` 现在也是直连 Pi 命令的准入检查，见 P4 |
| `installation`、`list_clock`、`discovery_roots`、分页索引 | 必要 | 安装身份、列表版本、发现根 |

### 3.5 一对一之后能折叠到什么程度

**第一档：删掉多成员机制，保留逻辑 ID。** 去掉 `segments`、`transfers`、`turn_targets` 三张表和上表中“仅旧混合”的列；给 `native_sessions.logical_id` 加唯一约束（创建阶段允许 0 个绑定）；保留 `logical_sessions` 与 `native_sessions` 两张表和各自的生命周期。catalog 非测试代码 3540 行中，`catalog/segments.go`（211 行）与 `catalog/transfers.go`（272 行）的绝大部分可删，需要迁出的是 `CurrentMember` 的单成员分支和 `saveOp`。根包一侧的收益就是 P1 加 P2。这一档不改变协议里的 `logicalId`，不改变操作收据。

**第二档：合并两张身份表。** 一对一之后 `logical_sessions` 与 `native_sessions` 可以合成一张。不建议现在做：逻辑 ID 在原生会话创建成功之前就存在（创建意图、结果未知的创建），合并后要用可空列表达这个阶段；协议、客户端和插件都以 `logicalId` 为会话身份。收益主要是少一次连接查询，风险是触及所有读写路径。

**不能折叠的部分。** 操作收据、创建意图、尾部栅栏、发现根、列表分页、别名与隐藏状态，都独立于混合历史。把 SQLite 索引整体看作“为混合会话设计的负担”是不对的。

### 3.6 旧混合历史数据的处置选项

以下规模来自子任务估算，是设计推断，没有写过代码。

| 选项 | 做法 | 迁移代码 | 丢失什么 |
|---|---|---|---|
| A 声明不再支持 | 升级时发现多成员会话就把它们从索引里摘除成员关系，各原生会话在下次发现时成为独立会话；或者干脆拒绝升级并提示先用旧版处理 | 最少，约 50–150 行 | 拼接的时间线、混合会话的别名与隐藏状态、未决转移的记录 |
| B 拆成多个一对一会话 | 迁移时为每个成员生成自己的逻辑会话，旧逻辑 ID 留给持有打开分段的成员，其余成员记录父子关系 | 约 320–700 行 | 拼接视图；前缀披露范围（哪些历史曾被注入到另一个后端）不再可查 |
| C 保留只读 | 保留冷读和时间线拼接，去掉续写、压缩和检查点 | 不需要迁移，但 P2 里只有约三分之一能删 | 无，但 `segments` 等表和大部分读取代码要留下 |

需要注意的风险：

- **选项 A、B 会改变能看到的内容。** 混合视图在拼接时会剥掉已核实的注入前缀、隐藏未核实的段和未决的目标（`timeline.go:33-59`、`:246-253`、`:300-328`）。拆散成独立会话后，每个原生会话按自己的完整历史显示，当初注入的交接前缀和被隐藏的段都会出现。这些是用户自己的历史，但属于当初有意屏蔽的内容；有未核实目标的混合会话是否允许这样重新发现，需要单独判断。
- 披露范围记录（哪些历史曾被注入到另一个后端）会随 `transfers` 表消失。
- 有未决操作（`unknown`、`accepted` 但终态未知）的混合会话在迁移时要保持“不自动重发”。

如果第 0 步的查询显示没有任何多成员会话，选项 A 没有实际损失。

## 4. 建议的删除顺序

每一步都可以单独停下。前三步不触及协议。

**第 0 步：量存量，定契约。** 不改代码。在 mogud 停止时，或对索引的副本，执行只读查询：

```sh
sqlite3 -readonly "${MOGU_STATE_DIR:-$HOME/.config/mogu}/sessions/index.sqlite" \
  "SELECT (SELECT count(*) FROM segments) AS segments,
          (SELECT count(*) FROM transfers) AS transfers,
          (SELECT count(*) FROM turn_targets) AS turn_targets,
          (SELECT count(*) FROM (SELECT 1 FROM native_sessions GROUP BY logical_id HAVING count(*) > 1)) AS mixed_sessions;"
```

四个数都是 0，说明这个状态目录里没有旧混合历史，P1、P2 的数据问题不存在。同时决定：是否接受“未打标签的构建产生的数据不再支持”作为总原则。

**第 1 步：P1 与 P2 一起删。** 如果第 0 步为零，直接删除旧写入方、混合历史的读取与续写、依赖旧夹具的测试，不需要迁移。声明：“不再支持 `v0.1.1` 之前的开发构建创建的跨后端混合会话；其原生历史文件不受影响。”如果不为零，先选 3.6 的处置方式，并注意那里列出的内容可见性变化，不要默认承诺“仍可作为独立会话打开”。不建议只删 P1 保留 P2：那样要先为 P2 的测试准备预制的旧索引样本，工作量不小，而 P2 的用户价值存疑。

仍在保护现行行为、只是借旧夹具造数的测试（结算、对话框、队列边界）要改写而不是删除。改写前按 AGENTS.md 的做法确认它们原本防住的故障由哪条测试继续覆盖。

**第 2 步：折叠 catalog（3.5 第一档），同时处理 P8。** 新增 schema v10：删除三张表和相关列，加唯一约束。先把新库的建表改成一份完整的基线 DDL（见 P8），再把升级路径收缩到只有“v9 → v10”，删除 v1–v8 的升级步骤与旧 DDL。声明：“只支持从 `v0.1.1` 及以后版本的索引升级。”迁移前照常备份；v10 的升级是有损的（删表），备份是唯一的回退手段，这一点要写进变更记录。

**第 3 步：不触及行为的改名。** `legacySetting` 改为表达“变更栅栏”的名字；`legacyInstance`、`legacyPath` 等 L1 的名字改为“首个 Pi 实例”。`usesController()` 换成 `logicalOnly`。这一步让后面的删除不容易误伤。

**第 4 步：P3 与 P4，需要协议决定。** 先做三个决定：未协商连接是被拒绝还是提升 `proto.Version`；daemon 没有就绪后端时是否仍声明 `modelRoutesV1`；`daemon_watch` 是否也协商 routes。然后按“旧 `session.new` 与 `session.prompt` → 旧 setter → 可见性保护与 `legacyBlocked`”的顺序删。`pi_applied` 表和 `CompatiblePi` 先不动：它们还是直连 Pi 命令的准入检查（见 P4），要等那部分规则重新设计之后再评估。顺序不能反：先删可见性保护而保留旧写入方法，会放开原本封锁的路径。声明：“`session.prompt`、`session.setModel`、`session.setThinking` 和带模型字段的 `session.new` 不再支持，请改用 `session.submit` 与 `session.selectRoute`；所有客户端必须协商 `logicalSessionsV1` 和 `modelRoutesV1`。”按[贡献指南](../../CONTRIBUTING.zh-CN.md#源码发布检查单)，`0.x` 阶段的破坏性变更要提升次版本号并说明迁移方法。同步删除 TUI 和 Web 的回退分支。

**第 5 步：P7 的小项。** 配对设备旧位置、`planUsage` 过滤迁移、活动统计旧下限。每项单独声明，配对迁移删除前确认没有状态目录停在旧位置。

**第 6 步（可选，不属于兼容）：统一 Pi 的两条执行路径。** 见 P10 和[状态机文档](session-state-machine.zh-CN.md#6-拆分方案)。需要单独的对等性评估。

P5 和 P6 建议不动，或留到提升协议版本时一并处理。

## 5. 与审查结论不一致之处

| 审查说法 | 实际情况 |
|---|---|
| “legacy 出现约 293 次” | 数字准确，是 293 行（313 次匹配）。但其中根包 41 行指首个 Pi 实例，不是旧负担；而最重的旧混合历史只有 5 行命中 |
| “catalog schema 9 天内有 9 个版本” | 版本号是 9，仓库年龄是 9 天。可见历史里版本号只变化三次（7、8、9），都在 12-12 至 12-15；所有标签都是 v9 |
| “存在 compatRequest 与 routeRequest 两条请求路径” | 存在，但按方法分流，不是按客户端新旧。官方客户端两条都用，重叠方法只有 4 个 |
| “‘旧版混合历史’的只读支持” | 不只是只读：已有混合会话可以续写当前成员、压缩、推进检查点 |
| “catalog/store.go:489 和 catalog/transfers.go:210 仍在插入 segments” | 行号准确。两处所在函数没有非测试调用方，新会话不写分段。生产代码只会更新已有的旧分段 |
| “逻辑会话、分段、转移这套模型是为跨 Pi 和 Codex 设计的” | 分段与转移是。逻辑会话身份、操作收据、创建意图不是，一对一之后仍然必要 |
| AGENTS.md：“`read_only` 与 `Owner` 等协议字段为兼容保留” | `read_only` 有现行语义；只有 `Owner` 是残留。这是文档的问题，不是审查的 |

审查没有提到、但对决策重要的两点：旧转移写入方只在测试里可达，它依赖的 `transferCleaning` 和 `unverifiedTurn` 在生产中是死状态，`logicalTransition()` 为真的分支在正常入口上走不到；Pi 的双执行路径是比兼容代码更大的重复来源。

## 6. 不确定项

- **真实存量未知。** 没有读取任何真实状态目录。P2 的影响范围取决于第 0 步的查询结果。
- **可见历史不完整。** 首个提交和 `3b66f9e`（597 个文件、6 万多行）像是压缩后的导入。“混合会话写入方只在生产中存在两小时”说的是可见提交之间的间隔，真实的开发和使用时间可能更长。
- **第三方客户端未知。** 仓库里没有证据表明存在不协商能力的第三方客户端，也没有证据表明不存在。
- **行数是估算。** 没有构造删除补丁，没有编译验证。共享辅助函数和测试夹具会让净减少量偏离估算。
- **“仅测试可达”依据文本搜索。** 对 catalog 导出方法按 `.方法名(` 搜索全仓非测试 Go 文件，零命中判为无生产调用方。通过方法值或反射的调用搜不到；删除前以编译结果为准。
- **`logicalTransition()` 的可达性**是由写入点和调用关系推断的，没有运行时证据。P1 里描述的“交接目标在首条输入派发前被改名或删除”的窗口没有用测试验证。
- **`pi_applied` 在放弃 P3、P4 之后还剩多少必要性**没有结论。它取决于直连 Pi 命令（`session.commands`、Pi 的 `session.compact` 等）的准入规则怎么重写。
- **P4 的回退路径**在“daemon 启动时没有就绪后端”时是否真的能用，没有验证。
- **`native_sessions.fingerprint`** 的全部读者没有追踪完。
- **P9（根包之外）和 P5 的字段归属**来自子任务调查，主笔只抽查了结论。子任务的详细报告在返回时被截断，没有逐条核对。
- **3.6 的迁移规模**是设计估算。
- **Pi 两条执行路径的功能对等性**没有评估。
