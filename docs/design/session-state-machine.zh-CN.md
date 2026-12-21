# 调查：会话状态机梳理（handle 与 routeState）

状态：**历史调查，描述下列基线，不代表当前实现。** 本文中的直连 Pi 路径和空闲回收条件已过时。当前写者的回收与订阅人数无关，见[协议：离开](../protocol.zh-CN.md#6-离开)。

- 日期：2026-12-18。
- 基线：调查和变异测试基于提交 `e1538df`。触发本文的只读审查基于 `c34336e`；两个提交之间 `internal/daemon` 没有改动。写作期间 `main` 前进到 `2a60b59`：根包只有 `server.go`、`plugins.go`、`file_config.go` 因插件 HTTP 代理增加了约 20 行，另加了一个测试文件；`handle`、`routeState` 和本文引用的文件都没有改动，文中的行号在 `2a60b59` 上仍然准确。变异测试没有在 `2a60b59` 上重跑。
- 后续变更：本文写成之后，提交 `0d8d8fd`、`509e1aa`、`980f903` 改了本文描述的关闭路径，本文没有随之重新调查。主要差异：`stop` 和 `failed` 不再在 actor 上同步关闭 Pi，而是和 `forceClosePi` 一样经 `closePi` 在 actor 外等待进程退出；期间 `phase == Stopping`、`piClosing != nil`，`client` 保留到回投。退出期间发生的失败只记入 `piExit.failure`，回投时才进入 Failed，因此 I11 的后半句不再成立，I8 的例外扩大到所有尚未回投的退出。等待进程退出或等待索引读取的请求在 `handle.parked` 中排队（`offActor`）。此后分发层也改为不等 actor：发给会话的请求一律由 `deliver` 放进 `handle.parked`，actor 在不等待退出或索引读取时按到达顺序取出（`takeDelivered`、`runParked`），因此 actor 同步阻塞时同一连接上其他会话的请求不受影响。`handle` 新增 `turn`、`parkMu`、`parked`、`parkedBytes`、`parkClosed`、`arrived`、`piExiting`、`indexReading`、`indexResult`，`routeState` 新增 `piExit`。`handle.go`、`route_wire.go`、`route_close.go`、`legacy_route.go`、`native_handoff.go` 的行号已经偏移。
- 方法：静态阅读、类型检查过的字段交叉引用、在临时副本上做的变异测试。详见[第 1 节](#1-范围与方法)，没有核实的部分列在[第 9 节](#9-不确定项)。

配套文档：[兼容负担盘点](compat-inventory.zh-CN.md)。本文的分组编号是 G1–G12，不变量编号是 I1–I24；P1–P10 是兼容盘点里的路径编号。

## 0. 结论速览

1. **规模与审查一致。** `handle`（`handle.go:29-89`）有 65 个字段，其中 12 个布尔；`routeState`（`route_send.go:23-85`）有 72 个字段，其中 16 个布尔（含 2 个原子布尔）、25 个指针、通道或 map。`idleCandidate()` 有 10 个顶层合取项，展开后涉及 20 多个字段。
2. **状态不是一台机器，而是至少十二条并行的轴。** 把它们压成一个大枚举不可行。可行的是把其中几条各自封装。
3. **有两套写入方实现共用这两个结构体。** 首个 Pi 实例走直连 RPC（`handle.client`），其余走 controller（`routeState.writer`）。一个 handle 的种类在构造时就定了，终生只用其中一套，但两套的字段、谓词和关闭流程交织在一起。这是字段数膨胀的第一来源。
4. **有两个状态在生产中是死的，还有一个谓词在正常入口上恒假**：`transferCleaning` 没有写入点，`unverifiedTurn` 只会被清空；`logicalTransition()` 只在一个没有排除的竞态窗口里可能为真（I15）。它们都来自旧的转移实现，现在只被测试夹具置位，却出现在 `pumpRoute`、`routePresentation` 等核心谓词里。
5. **“绑定正在关闭”有六种不同的写法。** `bindingClosing()` 是一种，`pumpRoute`、`ensureLive`、`withLogicalMutation`、`stopFrameTarget`、`tailIdle` 各自手写了不同的子集。
6. **变异测试显示空闲回收和关闭路径的条件大多没有测试守护。** 136 个变异体里，根包测试稳定检出 44 个，84 个没有检出。`idleCandidate`、`neutralIdleCandidate`、`coldCandidate`、`tailIdle` 四个谓词共 37 个条件项，稳定检出的只有 7 个。小谓词（`inFlight`、`hasDebt` 等）则逐项都有守护。见 [4.3](#43-测试守护变异结果)。
7. **建议的起点是“绑定关闭阶段”**：4 个字段，14 个写入点集中在 4 个函数里，谓词最不一致，改动面最小。在它之前有两步不引入新结构的清理（删除死状态、定时器归位）。理由见[第 6 节](#6-拆分方案)。

## 1. 范围与方法

**范围。** `internal/daemon` 根包的非测试代码。子包（`execution`、`catalog`、`session`、`backend`）只在追踪调用时涉及。

**方法。**

- 字段读写交叉引用：用 `go/packages` 做类型检查后遍历语法树，记录 `handle`、`routeState` 及其内嵌结构每个字段的写入点（赋值、自增、取址、原子类型的 `Store` 等）和读取点，按函数归并。下文“W=n”“R=n”指非测试代码里的写入点和读取点个数。这个工具是临时脚本，不在仓库里。
- 通读写入点所在的函数，归纳状态和转移。
- 变异测试：在仓库的临时副本（`git archive` 导出到 `/tmp`）里一次改一处（去掉谓词的一个条件项，或去掉一处赋值），运行根包全部测试，记录是否有测试失败。仓库和工作区本身没有被修改。具体做法和判定规则见 4.3。

**局限。**

- 状态与转移是从源码静态归纳的，没有运行时跟踪。“不可达”都是由写入点推断的。
- 变异测试只跑了 `internal/daemon` 根包的测试。其他包的测试、浏览器测试和多后端脚本没有跑。
- G10、G11、G12 三组看得不如前面几组细，文中标明了哪些结论来自子任务调查而没有逐行核实。

## 2. 字段分组

十二组覆盖两个结构体的全部字段。`handle.routes` 就是 `routeState` 本身，不单独计。

| 组 | 职责 | `handle` 字段 | `routeState` 字段 |
|---|---|---|---|
| G1 | 身份与归属 | `s`、`id`、`file`、`logicalID`、`parentID`、`source`、`availability`、`logicalOnly`、`timelineMembers`、`coldMember`、`hidden`、`selected`、`creation`、`created` | `aliased` |
| G2 | actor 运行时 | `jobs`、`done`、`ops`、`retired`、`last` | |
| G3 | 直连 Pi 写入方的生命周期 | `client`、`batches`、`phase`、`failure`、`startWaiters`、`barrierErr`、`inflight`、`lastWrite`、`pendingRun`、`checking`、`settled`、`reconciling` | `piClosing` |
| G4 | Pi 快照刷新与历史证据 | `rev`、`refreshSeq`、`refreshing`、`refreshAgain`、`refreshAfter`、`skipEntries`、`piHistoryGap`、`piRoutePending`、`routeContext` | |
| G5 | controller 写入方与绑定关闭 | | `controller`、`writer`、`writerInstance`、`epoch`、`closing`、`releasing`、`cleanupFenced`、`activity`、`transition` |
| G6 | 投递槽与队列 | | `sending`、`queue`、`queueBytes`、`paused`、`first`、`stopping`、`compact`、`transferCleaning` |
| G7 | 回执债务 | | `pending`、`acceptedDebt`、`acceptedRetry`、`terminalDebt`、`terminalRetry`、`checkpoint` |
| G8 | 回合与结算 | | `turns`、`earlyEnd`、`unkeyedStarted`、`unverifiedTurn`、`settle`、`settleRetry`、`piSettlement`、`piRetry`、`piRunFailed`、`wasBusy`、`piQueued`、`notice` |
| G9 | 路由选择与 Pi 设置证明 | | `selected`、`thinking`、`active`、`activeThinking`、`version`、`lastVerified`、`piObservation`、`legacySetting`、`legacyWait`、`failedSetter`、`catalog`、`catalogClient`、`catalogWriter` |
| G10 | 对话框与审批 | `dialogs` | `dialogs`、`questions`、`trustDir`、`trustPending`、`declining` |
| G11 | 时间线读取 | | `tail`、`readNext`、`stableN`、`reading`、`membership`、`timelineLoading`、`timelineAgain`、`checkHistoryFor`、`prefix`、`displayKey`、`displaySegment`、`historyGap`、`timelineVersion` |
| G12 | 订阅、发布与展示缓存 | `subs`、`snapshot`、`snapshotShared`、`encodedItems`、`sizeRevision`、`sizeTracked`、`itemSizes`、`listed`、`modified`、`state`、`working`、`statuses`、`widgets`、`ctxStats`、`git`、`gitAsked`、`gitSeen`、`notificationGeneration`、`extensions`、`extensionWake`、`fast`、`transcripts`、`childReports` | `stream`、`presentation`、`deliveryChecked`、`deliveryBlocked` |

几个分组上的说明：

- `phase`、`failure`、`checking` 放在 G3，但 controller 写入方（G5）和原生改名删除事务也写它们。`phase` 有 15 个写入点，分布在 10 个函数里。
- `transition` 放在 G5，因为它现在的唯一用途是原生改名删除事务的栅栏。名字来自旧的转移实现。
- `legacySetting` 按名字放在 G9，但它同时是上述事务的提交准入栅栏。
- `piClosing` 在 `routeState` 里，但它描述的是 `handle.client` 的关闭。

**读写最分散的字段。** 这些是改动时最容易漏的：

| 字段 | 写入点 | 读取点 |
|---|---|---|
| `routeState.paused` | 24 处，17 个函数，12 个文件 | 12 处 |
| `handle.phase` | 15 处，10 个函数 | 56 处，44 个函数 |
| `routeState.writer` | 3 处 | 94 处，60 个函数，27 个文件 |
| `handle.client` | 4 处 | 118 处，71 个函数 |
| `routeState.epoch` | 4 处 | 61 处，37 个函数 |
| `routeState.sending` | 7 处 | 46 处，37 个函数 |
| `routeState.transition` | 4 处（置真只有 1 处） | 30 处，24 个函数，20 个文件 |
| `routeState.checkpoint` | 3 处 | 14 处，13 个函数，12 个文件 |

## 3. 各组的状态与转移

行号都相对 `internal/daemon/`。

### G1 身份与归属

**handle 有三种，构造时确定，之后不变。** `file` 没有任何构造后的写入点；`logicalOnly` 只在两个构造路径里写；`timelineMembers` 只在 `logical.go:686` 写；`coldMember` 只在构造时写。

| 种类 | 判别 | 构造位置 | 写入方 |
|---|---|---|---|
| 文件型 | `file != ""`，`logicalOnly == false` | `reservePiDraft`（`logical_create.go:144`）；`openLogical` 在单成员且成员位于首个 Pi 实例时（`logical.go:535-537`、`:657`） | 直连 Pi（G3） |
| 单成员 logical-only | `logicalOnly`，`coldMember` 非零值 | `createRoute`（`route_wire.go:135-141`、`:180`）；`openLogical`（`logical.go:660-662`） | controller（G5） |
| 分段（旧版混合历史） | `logicalOnly`，`timelineMembers != nil`，`coldMember` 为零值 | `openLogical`（`logical.go:681-687`） | controller（G5），选路后才能续写 |

这个三值的“种类”分散在四个字段里，没有一个字段直接表达它。`usesController()` 和 `segmented()`（`transfer_dispatch.go:13-16`）是它的两个投影。

**创建子状态（只对文件型）。**

| 起点 | 触发 | 终点 |
|---|---|---|
| 无 | `reserveCreation`（`logical_create.go:177-225`）：登记创建意图，`creation = c`；带路由创建时同时写 `logicalID` 和选择 | 已预留：`creation != nil` |
| 已预留 | `confirmCreation`（`logical_create.go:244-290`）：Pi 报告的身份、路径、工作目录都核对通过，且历史里已有用户或助手消息 | 已确认：`creation == nil`，`logicalID` 已登记到 `Server.byLogical` |
| 已预留 | `confirmCreation` 条件不足 | 仍为已预留，`nextProbe` 后由 `pollCreation` 再查 |
| 已预留 | 启动任务未送达 actor：`creationNotDispatched`（`logical_create.go:229`） | 意图撤销 |
| 已预留 | `adoptDraft`（`route_recovery.go:96-108`）。没有细读 | 不确定 |

`created` 与 `creation` 是两件事：`created` 表示“这个文件是 `session.new` 建的，空的可以丢弃”，在 handle 整个生命周期内有效；`creation` 表示“身份还没提交到索引”。

`logicalID` 的写入点有 6 处，除了构造和 `confirmCreation`，还有 `openLogical` 把一个已存在的文件型 handle 挂到索引行上（`logical.go:637`）和 `reconcileLive`（`logical_live.go:71`）。

### G2 actor 运行时

| 起点 | 触发 | 终点 |
|---|---|---|
| 已构造 | `startHandle`（`handle.go:114-135`）：在 `Server.mu` 下登记查找键并启动 `loop` | 运行中 |
| 运行中 | `retire`（`handle.go:531-546`）：发 `session.closed`，从 `Server` 摘除，最后置 `retired` | 已退役 |
| 运行中 | `Server.ctx` 取消（`handle.go:249-253`） | 退出，`retired` 可能仍为假 |
| 已退役或取消 | `loop` 的延迟函数（`handle.go:213-235`）：关闭 `client`、丢弃空文件、释放启动等待者、关闭 `done`、释放 controller 写入方、等待后台任务 | 已退出 |

`retire` 会拒绝执行的三种情况（`handle.go:532-542`）：已退役；有终态回执债务；有检查点屏障且写入方还在。有已接受债务时先把它标成丢失并重试一次，仍有债务就不退役。

`last` 是空闲时钟，`touch()` 更新。`nextAlarm`（`handle.go:286-320`）每轮重算下一次唤醒：创建探测、对话框超时、空闲回收、冷读宽限、子会话转录过期。

### G3 直连 Pi 写入方

状态由 `phase` 与 `client` 共同决定。

| 起点 | 触发 | 终点 |
|---|---|---|
| Cold（`client == nil`） | `ensureLive`（`live.go:30-90`）：核对文件身份，`phase = Starting`，`pirpc.Start`，`epoch++`，接上事件批次，`startQuery` | Starting |
| Starting | `startQuery` 回投（`live.go:130-202`）：快照已应用，创建已确认，`phase = Live`，释放等待者 | Live |
| Starting | 快照被事件抢先且未到尝试上限 | Starting（重查） |
| Starting 或 Live | `failed`（`handle.go:619-630`）：关闭 `client`，`resetLive`，`phase = Failed`，释放等待者 | Failed |
| Live | 事件批次通道关闭（`handle.go:260-268`）；`finishRefresh` 发现身份不符（`live.go:259-263`） | Failed（经 `failed`） |
| Live | `stop`（`handle.go:585-606`）：`phase = Stopping`，同步关闭，`resetLive` | Cold，关闭出错则 Failed |
| Starting 或 Live | `forceClosePi`（`route_close.go:145-185`）：`piClosing = c`，`batches = nil`，`phase = Stopping`，异步关闭。从 Starting 进入时，启动等待者要到回投才释放 | 成功到 Cold；失败到 Failed，同时 `cleanupFenced = true`、`failure = "cleanup_pending"` |
| Failed | `ensureLive` | Starting |

`stop` 的调用方：最后一个订阅者离开且确认空闲（`lastLeft`，`handle.go:359-381`）；空闲超时（`expire`，`handle.go:462-504`）；`session.close`（`requests.go:131-136`）；文件删除（`files.go:487`）；草稿设置失败（`logical_create.go:61`）。

本组的其他字段：

- `pendingRun`：prompt 已被 Pi 确认开始、但 `RunStarted` 事件还没到的窗口（`requests.go:316` 置真，`projection.go:65`、`:69` 清除）。它是 `runActive()` 的三个析取项之一。
- `inflight`：未应答的 Pi 写入类请求计数，上限 32（`requests.go:290`）。4 个函数里成对增减。
- `checking`：空闲探测在途。直连和 controller 两种写入方共用（`handle.go:484`、`route_writer.go:213`）。
- `barrierErr`：调查时用于阻止自动回收的扩展就绪检查，现已移除。
- `settled`：Pi `Settled` 事件计数，只增。用来判断一次请求期间有没有发生过结算。
- `reconciling`：尾部对账在途（`turn_reconcile.go:204-208`）。

`resetLive`（`handle.go:548-584`）在写入方消失时一次清掉本组和 G4、G6、G8、G10、G12 里的 20 多个字段或子字段。它是这些组之间最主要的耦合点。

### G4 Pi 快照刷新与历史证据

只对直连 Pi 有意义。

| 起点 | 触发 | 终点 |
|---|---|---|
| 空闲（`refreshing == 0`） | `requestRefresh`（`live.go:208-223`）→ `startRefresh`：`refreshSeq++`，`refreshing = refreshSeq` | 刷新中 |
| 刷新中 | `requestRefresh` | 刷新中，`refreshAgain = true` |
| 刷新中 | `finishRefresh`（`live.go:236-294`）：序号和 `client` 都匹配才接受；`rev` 未变则应用快照，否则置 `refreshAgain` | 空闲；若 `refreshAgain` 且有等待者或没有运行，则立即再刷新 |
| 任意 | `resetLive`：`refreshing = 0`，释放全部等待者 | 空闲 |

`rev` 在每个非界面事件时自增（`projection.go:46`），用来判断快照查询是否被事件抢先。`refreshAfter` 是按序号排队的回调。`skipEntries` 表示这个 Pi 进程的历史超过了帧上限，之后只查元数据。`piHistoryGap` 表示展示的历史可能不完整，有 7 个写入点。

`piRoutePending` 和 `routeContext` 虽在 `handle` 上，实际服务 controller 驱动的 Pi 单成员会话的尾读（`route_history.go:66-77`），与 G11 配合。

### G5 controller 写入方与绑定关闭

| 起点 | 触发 | 终点 |
|---|---|---|
| 无写入方 | `createRoute`（`route_wire.go:108-198`）：新建会话，`epoch = 1`，`writer = w`，`phase = Live`，`watchRoute` | 持有 |
| 无写入方 | `openRouteWriter`（`route_writer.go:16-49`）：`epoch++`，异步 `controller.Open` | 打开中 |
| 打开中 | 回投：`writer = w`、`writerInstance`、`source`、`phase = Live`、`watchRoute` | 持有 |
| 打开中 | 打开失败 | 无写入方；若关闭也失败则 `writer` 留下一个非空值 |
| 持有 | `confirmRouteClose`（`route_close.go:228-248`）：`closing = w`，异步探测空闲 | 关闭探测中 |
| 关闭探测中 | 探测结果为忙或已变化 | 持有（`closing = nil`） |
| 关闭探测中，或持有 | `releaseClosingRoute`（`route_close.go:250-293`）：`closing = releasing = w`，异步释放 | 释放中 |
| 释放中 | 回投成功：`writer = nil`，`phase = Cold` | 无写入方 |
| 释放中 | 强制关闭且释放失败：`cleanupFenced = true` | 持有，但被栅栏封住 |
| 持有 | 事件通道关闭（`route_writer.go:153-165`）：`phase = Failed`，`failure = "writer exited"`，`paused = true` | 失败；Codex 会继续走释放 |
| 持有 | `confirmNeutralIdle`（`route_writer.go:208-221`）：`checking = true`，探测，通过则释放 | 释放中 |

**“打开中”没有自己的字段。** 调用方靠占住别的槽位来表达它：发送时是 `sending != nil`，压缩时是 `compact != nil`。`routeRequestReady` 用 `compact != nil && writer == nil` 来识别“压缩正在等写入方打开”（`route_wire.go:318`）。

**关闭相关的四个字段。**

- `closing`：关闭令牌，探测和释放期间都非空。
- `releasing`：只在释放期间非空，用来在 `watchRoute` 里屏蔽正在释放的写入方的事件（`route_writer.go:76`）。`releasing` 非空时 `closing` 必然等于它。
- `piClosing`：直连 Pi 的强制关闭在途。
- `cleanupFenced`：关闭失败后留下的栅栏。它跨越关闭尝试而存在，不是“正在关闭”，而是“上次没关干净”。

**`transition`。** 置真只有一处：`withLogicalMutation`（`logical_native.go:177`），同时置 `legacySetting`，事务结束时一起清除（`:179-180`）。另外两处写入只是清除。它有 30 个读取点，其中多数来自旧的转移实现，在生产中等价于“原生改名或删除事务进行中”。

`epoch` 每换一个写入方加一（直连 Pi 在 `live.go:87`，controller 在 `route_writer.go:17`），所有异步回投都用它判断结果是否过期。`activity` 是 controller 事件计数，用来判断探测期间有没有新事件（`route_close.go:219-226`）。

### G6 投递槽与队列

一次输入的路径：

| 步骤 | 函数 | 内存状态 | 持久状态（`operations.stage`） |
|---|---|---|---|
| 受理 | `submitInput`（`route_send.go:153-243`） | 无变化 | 命中已有收据则直接返回 |
| 登记 | `registerInput`（`route_send.go:245-293`） | `next` 在忙或已有队列时入 `queue`；其余情况（包括 steer 和 followUp）直接发送 | `queued` 或 `registered` |
| 出队 | `pumpRoute`（`route_send.go:339-346`） | `queue` 弹出，`sending = j` | 不变 |
| 发送准备 | `sendRoute`（`route_send.go:347-416`） | `sending = j`；跨实例转 `startTransfer`，直连 Pi 转 `sendPiRoute`，controller 转 `dispatchBound` | 不变 |
| 许可 | `attemptRoute`（`route_send.go:470-481`） | 不变 | `send_attempting` |
| 回执 | `finishRoute`（`route_receipt.go:105-164`） | `sending = nil`；接受则记入 `turns` | `accepted`、`failed` 或 `unknown` |
| 终态 | `settleRouteOps`（`route_receipt.go:183-207`） | 从 `turns` 移除，再 `pumpRoute` | `completed` 或 `failed` |

持久一侧的转移是显式的：`catalog/operations.go:211-229` 的 `validTransition` 列出了每个状态允许的后继。内存一侧没有对应的显式表，靠各函数里的条件维持。

`pumpRoute` 的十个阻断条件（任一成立就不出队）：`transferCleaning`、`cleanupFenced`、`checkpoint != nil`、`hasDebt()`、`settle != nil`、`closing != nil`、`paused`、`inFlight()`、队列为空、`busy()`。

**`paused`。** 24 个写入点里，19 处无条件置真，2 处是条件赋值，3 处无条件清除。两处条件赋值是：人工确认后按队列是否非空赋值（`route_recovery.go:196`，队列为空时等于清除）；检查点失败时取“队列非空或原值”（`route_settle.go:340`）。置真的原因至少有七类：运行失败（`projection.go:85`、`route_receipt.go:176`）、用户中止（`route_close.go:136`、`route_wire.go:414`）、回执未知或写入失败（`route_receipt.go:134`、`:140`、`:199`，`route_send.go:271`、`:499`、`:514`）、写入方丢失（`route_writer.go:146`、`:157`，`route_receipt.go:295`）、冷开时发现未决操作（`logical.go:714`、`:720`）、交接的批量转移中途失败或被中止（`native_handoff.go:235`、`:248`、`:253`）、Pi 重置时有延迟的队首（`handle.go:559`）。无条件清除只有三处：新的 next 被直接发送（`route_send.go:289`）、用户显式恢复（`route_wire.go:513`）、空闲尾部对账后队列为空且尾部已核实（`turn_reconcile.go:230`）。一个布尔承载了七种原因，恢复条件却只按“是否还有未决”判断。

`stopping` 是瞬态：`abortRouteWriter` 置真（`route_close.go:117`），停止调用回投后清除（`:133`）。`compact` 在压缩请求期间非空。`first` 是交接目标会话为第一条输入预留的操作 ID。队列上限是 8 条、每会话 16 MiB、全 daemon 64 MiB（`route_send.go:87-91`）。

### G7 回执债务

“债务”指原生一侧已经发生、但收据没能写进索引的情况。

| 字段 | 含义 | 置位 | 清除 |
|---|---|---|---|
| `acceptedDebt` | 原生已确认接收，`accepted` 没写成；或 Codex 发送被中断、还在等它的原生应答（`waiting`） | `finishRoute`（`route_receipt.go:129`）；`interruptRouteOperations`（`:311`） | `retryAccepted`（`route_settle.go:154`、`:168`）；`finishBound`（`route_receipt.go:96`） |
| `acceptedRetry` | 上者的重试定时器 | `finishRoute`（`route_receipt.go:130`）；`retryAccepted` 内的退避 | `retryAccepted` 开头 |
| `terminalDebt` | 终态没写成，按操作 ID 存；`readback` 非空时表示发送前的转移写失败，需要读回确认 | `deferReceipt`（`route_settle.go:48-52`） | `retryTerminal`（`route_settle.go:54-69`） |
| `terminalRetry` | 上者的重试定时器 | `deferReceipt` | `retryTerminal` 开头 |
| `pending` | 给订阅者看的未终结操作镜像。`pumpRoute` 不读它，但 `unresolved()` 遍历它找结果未知的操作，恢复队列、压缩、分叉和非强制关闭都据此拒绝（`route_state.go:22-26`、`route_wire.go:510-512`） | `cacheOperation`（`route_receipt.go:17-30`） | 同上；`forgetPending` |
| `checkpoint` | 旧版混合历史的检查点屏障 | `route_settle.go:339`、`route_compact.go:119` | `verifyCheckpoint`（`route_settle.go:100`） |

四个重试定时器（本组两个，G8 两个）都在 `loop` 的 `select` 里消费（`handle.go:270-277`）。

`acceptedDebt` 有一个没有定时器的合法状态：`waiting == true` 时它在等 `finishBound` 送来原生应答，而不是等重试。

`checkpoint` 只可能在分段会话上非空（两个置位点都以 `segmented` 为条件），但它被 13 个函数读取。

### G8 回合与结算

`turns` 按原生回合 ID 记录已接受但未终结的操作。Pi 没有回合 ID，用空串作键。

**controller 写入方的结算（`settle`）。** 有回合 ID 且不是分段会话时，`TurnEnded` 直接终结（`route_settle.go:216-224`）。否则（Pi 的无键事件，或分段会话需要推进检查点）进入 `beginRouteSettlement`（`:242-271`），排成链表，`probeRouteSettlement`（`:272-347`）在没有新活动、没有待回执之后才终结。两类情况的证明不同：Pi 的无键事件要先向写入方确认空闲；有键的分段回合不查空闲，只读取分段进度用来写检查点。`settleRetry` 是它的退避定时器。

**直连 Pi 的结算（`piSettlement`）。** `Settled` 事件到达且有在途工作或通知时创建（`projection.go:68-74`），`checkPiSettlement`（`route_receipt.go:231-279`）在本地不忙且 Pi 确认空闲之后才终结空键回合。`piRetry` 是它的退避定时器。`RunStarted` 或 `RetryStarted` 会撤销它（`projection.go:61-63`）。

两套结算做的是同一件事：把“收到终态事件”和“确认可以终结”分开。它们各有一个对象、一个定时器、一个 `probing` 标志和一套退避。

本组其他字段：

- `earlyEnd`：终态事件先于发送确认到达时暂存，`trackAccepted` 里消费（`route_settle.go:189-193`）。上限 16 条。
- `unkeyedStarted`：Pi 的无键 `TurnStarted` 已见到，用来匹配随后的无键 `TurnEnded`（`route_writer.go:101-112`）。
- `unverifiedTurn`：生产中只被清空，见[第 5 节](#5-冗余与可推导的标志)。
- `piRunFailed`、`wasBusy`：边沿检测。前者记住本次运行是否失败，后者记住上次发布时是否忙。
- `piQueued`：已交给 Pi 自己排队的后续输入的摘要。
- `notice`：一次运行的完成通知，从发送许可到结算期间存在。

### G9 路由选择与 Pi 设置证明

- `selected`、`thinking`、`version` 是索引里路由选择的镜像，唯一写入点是 `setSelection`（`route_wire.go:199-204`）。
- `active`、`activeThinking` 是最近一次被原生接受的路由（`route_receipt.go:119`），旧 setter 确认后也会写（`legacy_route.go:183`）。`activeIntentAvailable` 用它判断 steer 和 followUp 是否可用。
- `piObservation` 与 `lastVerified` 记录最近一次身份核对过的 `get_state` 结果和它的刷新序号（`live.go:255`、`:268`）。路由 Pi 发送在写 setter 和 prompt 之前用它确认模型已切换（`route_send_pi.go:104-132`）。两者都是现行路径需要的。
- `legacySetting`、`legacyWait`、`failedSetter` 服务旧 setter（见兼容盘点 [P4](compat-inventory.zh-CN.md#p4-未协商-routes-的旧-pi-方法)）。其中 `legacySetting` 另有现行用途。
- `catalog`、`catalogClient`、`catalogWriter` 是模型目录缓存和它对应的写入方身份（`route_wire.go:307-315`）。

### G10 对话框与审批

没有逐行核实，以下部分来自子任务调查。

- `routeState.dialogs` 按公开令牌记录 controller 写入方的每个原生审批请求，包括已被认领、正在等应答的。`handle.dialogs` 是当前展示给客户端的对话框列表，来源有两个：直连 Pi 的界面请求（`projection.go:135`）和上面的审批请求（`route_dialog.go:180`）。两者不是包含关系：正在等信任应答的审批在前者里、不在后者里（`handle.go:301-306` 的注释）。
- `questions` 是 Codex 没有原生待答请求时的异步问卷。
- `trustDir` 是当前写入方绑定的目录及其文件身份。`trustPending` 统计在途的显式授权，`declining` 统计在途的兜底取消，上限 16（`route_dialog.go:232-241`）。
- `trustPending` 的增减不完全成对：应答回投时如果写入方已换，直接返回而不减（`route_dialog.go:305-308`），靠 `watchRoute` 和 `dropRouteDialogs` 在换写入方时归零（`route_writer.go:62`、`route_dialog.go:202`）。这是否会在写入方未换的情况下留下偏高的计数，没有验证。

### G11 时间线读取

**单成员尾读**（现行）：`tail` 是已核实的游标，`stableN` 是已核实的条目数，`reading` 表示读取在途，`readNext` 是读取期间到达的下一个目标（`route_history.go:83-182`）。

| 起点 | 触发 | 终点 |
|---|---|---|
| 空闲 | `readRouteThrough(x)`：`reading = true` | 读取中 |
| 读取中 | `readRouteThrough(y)` | 读取中，`readNext = y` |
| 读取中 | 回投：结果仍然适用则 `applyRouteHistory` 推进 `tail` 和 `stableN`；有 `readNext` 则继续 | 空闲或读取中 |

**分段读取**（旧版混合历史）：`timelineLoading` 与 `timelineAgain` 是同样的“在途加合并”模式（`transfer_dispatch.go:99-153`）；`timelineVersion`、`prefix`、`displayKey`、`displaySegment`、`historyGap` 由 `installTimeline` 一次写入（`timeline.go:333-349`）；`checkHistoryFor` 记住一笔因历史缺口而等待重读的输入；`membership` 见 G1。这九个字段只对分段会话有意义。

### G12 订阅、发布与展示缓存

没有逐行核实，只做了归类。

- 订阅有三种（`requests.go:47-95`）：带字节预算的窗口；全量加工具展示；原始全量（`subs` 里值为 `nil`）。`encodedItems`、`sizeRevision`、`sizeTracked`、`itemSizes` 是条目编码大小的账本。
- `snapshot` 是最后一次发布的投影，`snapshotShared` 表示它的条目切片已被后台读者引用、下次修改前要复制。`rev`（G4）和 `snapshot.Revision` 是两个独立的计数。
- `git` 与 `gitAsked`、`gitSeen`，`ctxStats`，`fast`，`extensions`，`presentation` 与 `deliveryChecked`，都是“在 actor 之外查询、回投时丢弃过期结果”的缓存，各自实现了一遍序号或身份比较。
- `stream` 是 controller 写入方的流式展示缓冲。

## 4. 谓词与不变量

### 4.1 谓词字典

| 谓词 | 位置 | 条件 |
|---|---|---|
| `inFlight` | `route_state.go:13` | `stopping` 或 `compact != nil` 或 `sending != nil` 或 `turns` 非空 |
| `hasWork` | `route_state.go:16` | `inFlight` 或 `queue` 非空 |
| `hasDebt` | `route_state.go:17` | `acceptedDebt != nil` 或 `terminalDebt` 非空 |
| `awaitingReceipt` | `route_state.go:18` | `sending != nil` 或 `acceptedDebt != nil` |
| `bindingClosing` | `route_state.go:19` | `closing != nil` 或 `piClosing != nil` 或 `cleanupFenced` |
| `runActive` | `live.go:204` | `state.Busy` 或 `pendingRun` 或 `state.Compacting` |
| `dialogOrRunActive` | `handle.go:452` | `runActive` 或 两处 `dialogs`、`Steering`、`FollowUp` 任一非空 |
| `busy` | `handle.go:456` | `dialogOrRunActive` 或 `fast.waiters` 非空 或 `inflight > 0` |
| `routeAdmissionBusy` | `route_state.go:32` | `inFlight` 或 `dialogOrRunActive` |
| `idleCandidate` | `handle.go:459` | 10 项合取：无债务、`writer == nil`、无工作、（`notice == nil` 或 `piSettlement == nil`）、配置了空闲超时、`barrierErr == nil`、`phase == Live`、无订阅者、不忙、不在探测 |
| `neutralIdleCandidate` | `route_writer.go:202` | 11 项合取：`writer != nil`、写入方能确认空闲、`closing == nil`、`phase == Live`、不在探测、无订阅者、不忙、无工作、无债务、`checkpoint == nil`、无问卷和审批 |
| `coldCandidate` | `handle.go:325` | 7 项合取：无债务、`writer == nil`、无工作、`client == nil`、`phase` 不在运行、无订阅者、无启动等待者 |
| `tailIdle` | `turn_reconcile.go:191` | 10 项合取：`client == nil`、`creation == nil`、`turns` 为空、`writer == nil`、`sending == nil`、`acceptedDebt == nil`、非 `cleanupFenced`、非 `transition`、未退役、`logicalID` 非空 |
| `piSteerTarget` | `route_state.go:38` | 空键回合非空，且 `settle == nil`、非 `stopping`、非 `bindingClosing` |
| `logicalTransition` | `route_state.go:28` | `transition` 且 `sending` 非空且属于本逻辑会话且 `creation == nil`。正常入口上为假，见 I15 |

`idleCandidate` 是直连 Pi 的空闲回收条件，`neutralIdleCandidate` 是 controller 写入方的。两者共有 6 项（`phase == Live`、不在探测、无订阅者、不忙、无工作、无债务），各自另有 4 到 5 项。

**“绑定正在关闭”的六种写法。**

| 位置 | 检查的字段 |
|---|---|
| `bindingClosing()` | `closing`、`piClosing`、`cleanupFenced` |
| `pumpRoute`（`route_send.go:341`） | `closing`、`cleanupFenced` |
| `ensureLive`（`live.go:32`） | `piClosing`、`cleanupFenced` |
| `withLogicalMutation`（`logical_native.go:171`） | `closing`、`cleanupFenced`，另查 `client != nil` |
| `stopFrameTarget`（`route_close.go:35`） | `closing`、`releasing`、`piClosing`，另查 `legacySetting` 且 `transition` |
| `tailIdle` | `cleanupFenced`、`transition` |

这些差异有的是有意的（`ensureLive` 只管直连 Pi，不需要看 `closing`），有的看不出理由（`pumpRoute` 不看 `piClosing`）。没有注释说明哪一种是哪一种。

### 4.2 不变量

来源：**注**=源码注释明示；**谓**=由谓词或分支直接得出；**推**=由全部写入点推断。“稳定时”指 actor 处理完一个任务之后。

| 编号 | 不变量 | 来源 | 依据 |
|---|---|---|---|
| I1 | 除 `controller` 外，`routeState` 的字段只在 actor 上访问；`membership`、`transition`、`aliased` 是原子类型，允许并发读 | 注 | `route_send.go:21-22`、`:27-29` |
| I2 | handle 的种类（文件型、单成员、分段）构造后不变 | 推 | G1 的写入点 |
| I3 | 一个 handle 只用一套写入方：`client != nil` 蕴含非 `usesController()`；`writer != nil` 蕴含 `logicalOnly` | 谓、推 | `live.go:35`；`route_send.go:397-400`；`route_wire.go:139` |
| I4 | `membership != nil` 蕴含 `timelineMembers != nil` 蕴含 `logicalOnly`。因此生产中 `usesController()` 等于 `logicalOnly` | 推 | `route_wire.go:483-486`；`logical.go:660`、`:686` |
| I5 | `creation != nil` 只出现在文件型 handle 上 | 推 | `logical_create.go:214` 的唯一调用链 |
| I6 | `retired` 一旦为真不再变化；置真之前已从 `Server` 摘除 | 推 | `handle.go:545-546` |
| I7 | 有终态债务时不退役；有检查点屏障且写入方还在时不退役 | 谓 | `handle.go:532` |
| I8 | `startWaiters` 非空蕴含 `phase == Starting`，或者 Starting 期间发起的强制关闭尚未回投（此时 `phase == Stopping` 且 `piClosing != nil`）。其余离开 Starting 的路径都立即释放等待者 | 推 | `live.go:45`、`:63`；`requests.go:126-131`；`route_close.go:145-167` |
| I9 | 更新当前绑定状态的异步结果只在 `client`（或 `writer` 与 `epoch`）未变时生效。有意的例外：旧写入方迟到的发送回执可以按原操作、原写入方、原代次匹配到 `waiting` 的已接受债务并入账 | 注 | `handle.go:25-28`；`route_receipt.go:80-101`、`:306-315` |
| I10 | `refreshing` 只取 0 或 `refreshSeq` | 推 | `live.go:226-227`、`:240` |
| I11 | 强制关闭发起时 `piClosing`、`phase = Stopping`、`batches = nil` 一起写入。之后不保证一直成立：在途的刷新若回投身份错误，`failed` 会把 `phase` 改为 Failed 而 `piClosing` 尚未清除 | 推 | `route_close.go:147-149`；`live.go:236-263`；`handle.go:619-628` |
| I12 | `releasing != nil` 蕴含 `closing == releasing` | 推 | `route_close.go:253-254`、`:263-268` |
| I13 | 正在释放的写入方的事件不被处理 | 谓 | `route_writer.go:76` |
| I14 | `transition` 为真蕴含 `legacySetting` 为真（生产中）。反向不成立：`transition` 另有两个清除点，可能先于事务结束被清掉 | 推 | `logical_native.go:176-180`；`route_receipt.go:342`；`transfer_dispatch.go:35` |
| I15 | `transition` 为真时 `sending == nil`，因此 `logicalTransition()` 为假。**这条不完全成立**：事务开始时要求 `sending == nil`，客户端提交被 `legacySetting` 拦住；但交接目标会话的首条输入不经过 `submitInput`，事务的前置条件也不检查 `first`，详见下文 | 推 | `logical_native.go:171`；`route_send.go:190`；`native_handoff.go:148-155` |
| I16 | `sending` 是唯一的发送槽；非空时 `pumpRoute` 不出队（排队项仍可被取消） | 谓 | `route_send.go:341`、`route_state.go:13` |
| I17 | `queueBytes` 等于队列中各输入字节数之和（读回等待期间可包含一笔未入队的预留） | 推 | `route_send.go:282`、`:314`、`:323`、`:506`；`route_send_pi.go:61` |
| I18 | 稳定时 `terminalRetry != nil` 当且仅当 `terminalDebt` 非空 | 推 | `route_settle.go:48-69` |
| I19 | `acceptedRetry != nil` 蕴含 `acceptedDebt != nil` 且非 `waiting`；反向不成立 | 推 | `route_receipt.go:129-130`、`:311`；`route_settle.go:134-143` |
| I20 | `settleRetry != nil` 蕴含 `settle != nil`；`piRetry != nil` 蕴含 `piSettlement != nil` | 推 | `route_settle.go:238-241`；`route_receipt.go:221-229` |
| I21 | `checkpoint != nil` 只出现在分段会话上 | 推 | `route_settle.go:330-343`；`route_compact.go:117-120` |
| I22 | 结果未知的操作不自动重发：读回只能确认取消或终态，不能授予发送许可 | 注 | `route_receipt.go:41-42`；`route_send.go:483-484`、`:256-258` |
| I23 | 有债务、绑定关闭、压缩中、变更栅栏任一成立时不受理新提交 | 谓 | `route_send.go:180-193` |
| I24 | 空闲回收只在探测前后状态都满足候选条件、且期间没有活动时进行 | 谓 | `handle.go:487-493`；`route_writer.go:213-219`；`route_close.go:219-226` |

**I15 的未排除窗口。** `createDestination` 在源 actor 上回投后，给目标 actor 投递一个任务，直接调用 `sendRoute`（`native_handoff.go:148-155`）。从目标会话创建完成到这个任务执行之间，`first` 非空但 `inFlight()` 为假，`withLogicalMutation` 可以进入并置 `transition`。如果随后首条输入的任务在事务的空闲探测期间执行（此时 `phase` 仍是 Live），`sending` 就会在 `transition` 为真时变为非空。探测回投时发现 `inFlight()`，事务放弃并清除 `transition`，所以窗口很短。窗口内 `logicalTransition()` 为真。如果这条输入在窗口内已经拿到派发许可（`send_attempting`），而写入方恰好此时退出，`interruptRouteOperations` 会走旧转移的 `FailTransfer` 分支（`route_receipt.go:326`），而这笔操作没有转移记录；还没拿到许可时走普通的失败分支，并且会在 `:342` 单独清掉 `transition`，此时 `legacySetting` 还为真。这是阅读代码得到的可能时序，没有用测试验证它是否可达，也没有验证后果。它是“一个标志两种含义”的具体代价。

### 4.3 测试守护：变异结果

**做法。** 共 136 个变异体，每个只改一处：把谓词的一个合取项换成 `true`，把一个析取项换成 `false`，或者删掉一处赋值。每个变异体在仓库的临时副本上运行一次根包全部测试（`make test PKG=./internal/daemon MOGU_CPUS=6`，沙箱环境；未变异时约 25 秒，连续三次全部通过）。

- 有测试失败且失败的测试很多，直接记为检出。
- 只有少数测试失败的，把那几个测试单独再跑两次，并与未变异的代码对照。两次都失败记为**稳定检出**。
- 单独运行不失败的，再全量运行两次。三次全量都失败的仍记为稳定检出；只有第一次失败的记为**不稳定**。
- 测试挂起超过 240 秒的记为检出并标注“超时”，各只观察到一次。
- 4 个变异体第一次因为留下未使用的变量而编译失败，换成等价写法后重跑。

**总数。** 136 个变异体中，稳定检出 44 个（含 2 个超时），不稳定 8 个，未检出 84 个。

| 位置 | 变异数 | 稳定检出 | 不稳定 | 未检出 |
|---|---|---|---|---|
| `idleCandidate` | 10 | `IdleTimeout > 0`；`phase == PhaseLive`；`len(subs) == 0` | 无 | `!hasDebt()`；`writer == nil`；`!hasWork()`；`(notice == nil \|\| piSettlement == nil)`；`barrierErr == nil`；`!busy()`；`!checking` |
| `neutralIdleCandidate` | 10 | 无 | `phase == PhaseLive`；`!busy()`；`!hasDebt()` | `writer.CanConfirmIdle()`；`closing == nil`；`!checking`；`len(subs) == 0`；`!hasWork()`；`checkpoint == nil`；`len(questions)+len(dialogs) == 0` |
| `coldCandidate` | 7 | `len(subs) == 0` | 无 | `!hasDebt()`；`writer == nil`；`!hasWork()`；`client == nil`；`!running(phase)`；`len(startWaiters) == 0` |
| `tailIdle` | 10 | `acceptedDebt == nil`；`!transition.Load()`（超时）；`!retired`（超时） | 无 | `client == nil`；`creation == nil`；`len(turns) == 0`；`writer == nil`；`sending == nil`；`!cleanupFenced`；`logicalID != ""` |
| `lastLeft` 的提前返回与分支条件 | 5 | 无 | 无 | 有债务时不处理；有工作时不处理；有通知且在结算时不处理；`barrierErr == nil`；`!checking` |
| `released` 的提前返回 | 3 | 无 | 无 | `client != nil` 时不处理；`phase` 仍在运行时不处理；已退役时不处理 |
| `retire` 的拒绝条件 | 3 | 有终态债务时拒绝 | 无 | 有检查点屏障且写入方还在时拒绝；已退役时直接返回 |
| `expire` 回投时的复查 | 3 | 无 | 探测后复查 `idleCandidate()` | 回投时 `client` 未变；活动时间戳未变 |
| `pumpRoute` 的阻断项 | 9 | `paused`；`inFlight()` | `hasDebt()` | `transferCleaning`；`cleanupFenced`；`checkpoint != nil`；`settle != nil`；`closing != nil`；`busy()` |
| `submitInput` 的准入检查 | 4 | 有债务；`bindingClosing()`；`compact != nil` | 无 | `legacySetting` |
| `inFlight` | 4 | `stopping`；`compact != nil`；`sending != nil`；`len(turns) > 0` | 无 | 无 |
| `hasWork` | 1 | `len(queue) > 0` | 无 | 无 |
| `hasDebt` | 2 | `acceptedDebt != nil`；`len(terminalDebt) > 0` | 无 | 无 |
| `awaitingReceipt` | 2 | `sending != nil`；`acceptedDebt != nil` | 无 | 无 |
| `bindingClosing` | 3 | `closing != nil`；`cleanupFenced` | 无 | `piClosing != nil` |
| `busy` | 1 | `fast.waiters`、`inflight` 项 | 无 | 无 |
| `dialogOrRunActive` | 1 | 无 | 无 | 审批、对话框、steer、followUp 项 |
| `runActive` | 3 | `pendingRun`；`Compacting`；`Busy` | 无 | 无 |
| `piSteerTarget` | 3 | `settle != nil` | 无 | `stopping`；`bindingClosing()` |
| `activeIntentAvailable` | 7 | `!piSettlement.stopped()`；`active == route` | `!stopping` | `len(queue) == 0`；`sending == nil`；`routeAdmissionBusy()`；`activeThinking == thinking` |
| `routePresentation` 返回 blocked 的条件 | 7 | `historyGap`；`transition` 时显示 transferring | 无 | `compact != nil`；`bindingClosing()`；`checkpoint != nil`；`terminalDebt` 非空；`legacySetting` |
| `ensureLive` 的入口检查 | 2 | 无 | 无 | `piClosing` 或 `cleanupFenced` 时拒绝启动；controller 管理的 handle 不启动直连 Pi |
| `startQuery` 回投时的检查 | 2 | 无 | 无 | `client` 未变；仍在 Starting |
| `finishRefresh` 的检查 | 3 | `client` 未变；刷新序号匹配；快照未被事件抢先（`rev`） | 无 | 无 |
| `watchRoute` 的事件过滤 | 3 | 无 | 无 | 释放中屏蔽事件（`releasing == w`）；事件来源与写入方一致；写入方未变（`writer != w`） |
| `probeRouteIdle` 回投时的检查 | 3 | 探测期间没有新活动 | 无 | `epoch` 未变；`writer` 未变 |
| 关闭路径上的复查与赋值 | 7 | 强制释放失败时置 `cleanupFenced`；`forceClosePi` 置 `piClosing` | 无 | 关闭探测后复查不忙；关闭探测后复查无工作；关闭令牌未变；释放时置 `releasing`；`forceClosePi` 关闭失败时置 `cleanupFenced` |
| `withLogicalMutation` 的前置条件与栅栏 | 12 | 检查点屏障；事务开始时置 `transition` | 非 `transition` | 非 `inFlight()`；非 `busy()`；无债务；队列为空；`closing == nil`；非 `cleanupFenced`；非 `legacySetting`；`client == nil`；事务开始时置 `legacySetting` |
| 定时器与债务的配对 | 6 | `deferReceipt` 启动 `terminalRetry`；`finishRoute` 启动 `acceptedRetry`；`retryTerminal` 开头清自己的定时器 | `clearPiSettlement` 同时清 `piRetry` | `clearRouteSettlement` 同时清 `settleRetry`；`retryAccepted` 开头清自己的定时器 |

**怎么读这张表。**

- “未检出”的意思是：去掉这个条件项或这处赋值，根包没有任何测试失败。它不说明这一项多余，也不说明代码有缺陷；只说明它的作用没有被测试单独证明，改动时删掉它不会有测试报警。
- 小谓词守护得很好：`inFlight`、`hasWork`、`hasDebt`、`awaitingReceipt`、`runActive` 的每一项都被稳定检出，`finishRefresh` 的三项检查也是。
- 空闲回收相关的四个谓词共 37 项，稳定检出 7 项（其中 2 项是测试挂起），不稳定 3 项，未检出 27 项。controller 写入方的 `neutralIdleCandidate` 没有一项被稳定检出。
- 有些未检出是因为条件项被别的东西覆盖：
  - `pumpRoute` 的 `transferCleaning` 恒假，去掉它等价于不改。
  - `neutralIdleCandidate` 最后一项里的“无审批”已经包含在 `busy()` 里。
  - `idleCandidate` 通过之后，`expire` 还会向 Pi 确认空闲并复查一次（`handle.go:485-493`）。`!busy()` 一类 Pi 自己知道的状态会被这次确认兜住；但债务、队列、`barrierErr`、`checking` 是 daemon 一侧的状态，Pi 不知道。
  - 回投时的身份检查（`client` 未变、`epoch` 未变、`writer` 未变、仍在 Starting）只在“异步操作期间写入方被替换”的时序下起作用，测试没有构造这种时序。
- `routePresentation` 的 transferring 被检出，是因为测试用旧转移夹具进入了生产中不可达的状态。`pumpRoute` 的 `inFlight()` 和 `withLogicalMutation` 的检查点屏障也有一部分失败来自旧混合历史的测试。删掉兼容路径时，这些测试的守护作用要由别的测试接过去。
- **不稳定的 8 个。** 它们在第一次全量运行时各有一两个测试失败，单独复跑和再次全量运行都没有重现。涉及五个测试：`TestCodexBurstBeforeReceipt`（3 次）、`TestNativeHandoffIndependentHistory`（2 次）、`TestCodexSteerCompletionBeforeAck`（2 次）、`TestRoutedPiFork`、`TestR5NativeMetadataHandoff`（各 1 次）。不能区分这是测试在 CPU 受限下的偶发失败，还是变异只在特定时序下才暴露。三次未变异的全量运行和 84 次未检出的运行里它们都通过。这五个测试值得按 AGENTS.md 的要求单独排查。
- 只跑了根包测试。`cmd/mogud`、多后端脚本和浏览器测试可能检出这里的一部分幸存者。

### 4.4 没有测试守护的不变量

按 4.2 的编号和 AGENTS.md 的规则归并变异结果。“无守护”指对应的变异体未检出或不稳定。

| 不变量或规则 | 有守护的部分 | 无守护的部分 |
|---|---|---|
| I24 与 AGENTS.md“空闲回收只在确认无运行、无队列、无待答对话框、无订阅者且超过空闲时限后进行”，直连 Pi | 无订阅者；配置了时限；`phase == Live` | 无队列和无工作（`!hasWork()`）；无债务；无待答对话框（`dialogOrRunActive` 的对话框项、`idleCandidate` 的 `!busy()`）；不在探测中；探测期间没有新活动（时间戳复查） |
| 同上，controller 写入方 | 探测期间没有新活动（`probeRouteIdle` 的 `activity` 比较） | `neutralIdleCandidate` 的全部 10 项，包括无订阅者 |
| AGENTS.md“活动状态未知时保留” | 无 | `idleCandidate` 和 `lastLeft` 里的 `barrierErr == nil` |
| 冷读视图与有写入方的会话的区分（`coldCandidate`） | 无订阅者 | `client == nil`、`!running(phase)`、`writer == nil`、无工作、无债务、无启动等待者 |
| I3 一个 handle 只用一套写入方 | 无 | `ensureLive` 拒绝 controller 管理的 handle |
| I7 退役的拒绝条件 | 有终态债务时拒绝 | 有检查点屏障且写入方还在时拒绝 |
| I9 过期的异步结果被丢弃 | `finishRefresh` 的三项 | `startQuery` 的两项；`expire` 回投的 `client` 比较；`probeRouteIdle` 的 `epoch` 和 `writer` 比较；`watchRoute` 的写入方比较；关闭探测的令牌比较 |
| I12、I13 释放中的写入方事件被屏蔽 | 无 | 释放时置 `releasing`；`watchRoute` 按 `releasing` 过滤 |
| I14 变更事务同时置两个栅栏 | 置 `transition` | 置 `legacySetting`；`submitInput` 按 `legacySetting` 拒绝 |
| 变更事务的前置条件（`withLogicalMutation`） | 检查点屏障 | 其余 9 项：非 `transition`（不稳定）、非 `inFlight()`、非 `busy()`、无债务、队列为空、`closing == nil`、非 `cleanupFenced`、非 `legacySetting`、`client == nil` |
| 绑定关闭期间不写入 | `bindingClosing()` 的 `closing` 和 `cleanupFenced`；`submitInput` 按 `bindingClosing()` 拒绝；强制释放失败时置栅栏；`forceClosePi` 置 `piClosing` | `bindingClosing()` 的 `piClosing` 项；`pumpRoute` 的 `closing` 和 `cleanupFenced`；`ensureLive` 的入口检查；`forceClosePi` 关闭失败时置栅栏；关闭探测后的两项复查 |
| I18–I20 定时器与债务配对 | `terminalRetry` 的启动与消费；`acceptedRetry` 的启动 | `retryAccepted` 清自己的定时器；`clearRouteSettlement` 清 `settleRetry`；`clearPiSettlement` 清 `piRetry`（不稳定） |
| I23 不受理提交的条件 | 有债务、绑定关闭、压缩中 | 变更栅栏（`legacySetting`） |
| 出队条件（`pumpRoute`） | `paused`、`inFlight()` | `hasDebt()`（不稳定）、`settle != nil`、`closing != nil`、`cleanupFenced`、`checkpoint != nil`、`busy()` |
| steer 与 followUp 的可用条件 | Pi 结算未失败；活动路由一致；`piSteerTarget` 的 `settle == nil` | 非 `stopping`（不稳定）；队列为空；`sending == nil`；正在运行；活动思考等级一致；`piSteerTarget` 的 `stopping` 和 `bindingClosing()` |
| 展示为 blocked 的条件（`routePresentation`） | `historyGap` | 压缩中、绑定关闭、检查点、终态债务、变更栅栏 |

没有做变异验证的不变量：I1、I2、I4、I5、I6、I8、I10、I11、I15、I16、I17、I21、I22。其中 I22（结果未知的操作不自动重发）有成组的测试针对它（文件名含 `receipt`、`recovery`、`reconcil`、`crash` 的那些），这里没有逐条核对它们覆盖了哪些分支。

## 5. 冗余与可推导的标志

| 字段或谓词 | 现状 | 可以怎样 | 把握 |
|---|---|---|---|
| `transferCleaning` | 非测试代码没有写入点，恒为假；4 处读取 | 随 [P1](compat-inventory.zh-CN.md#p1-旧式转移写入方仅测试可达) 删除 | 高（交叉引用直接证明） |
| `unverifiedTurn` | 非测试代码只清空；1 处读取 | 同上 | 高 |
| `logicalTransition()` | 正常入口上恒假；有一个未排除的窗口（I15） | 同上，连同它保护的四处分支。删除后那个窗口里的行为反而更简单：只剩普通发送的中断处理 | 中（由写入点推断） |
| `routePresentation` 的 `"transferring"` | 生产中不可达：`transition` 为真时先因 `legacySetting` 返回 `"blocked"` | 同上 | 中 |
| `usesController()` | 等于 `logicalOnly`（I4） | 去掉 P2 后直接用字段 | 中 |
| `segmented()` | 等于 `timelineMembers != nil`（I4） | 同上 | 中 |
| handle 种类 | 由 `file`、`logicalOnly`、`timelineMembers`、`coldMember` 四个字段共同表达 | 一个三值字段 | 高 |
| `refreshing` | 只取 0 或 `refreshSeq`（I10） | 一个布尔 | 高 |
| 四个重试定时器 | 只在对应的债务或结算对象存在时才可能非空（I18–I20）。反过来不能由对象推出定时器：探测在途时对象在、定时器为空 | 定时器移进各自的对象里，仍是可空的通道；这是归位，不是消除状态 | 高，但 `acceptedDebt.waiting` 和各自的 `probing` 要保留 |
| `releasing` | 是 `closing` 的子阶段（I12） | 合成一个阶段枚举 | 高 |
| `transition` 与 `legacySetting` | 在变更事务里一起置位，事务结束时一起清除；但 `transition` 另有两个清除点（I14），`legacySetting` 另被旧 setter 使用 | 去掉 P1（那两个清除点）和 P4 后两者等价，可合成一个“变更栅栏”。合并前要先确认 I15 的窗口 | 中 |
| `neutralIdleCandidate` 的“无审批”项 | `busy()` 已经包含 `routeState.dialogs` 非空 | 去掉重复项。“无问卷”不重复 | 高 |
| `wholePiRoute` 的 `logicalOnly && usesController()` | 后者包含前者 | 去掉一项 | 高 |
| `writerInstance` | 只有重新打开的路径写它（`route_writer.go:35`）；新建会话时它是空串而 `source` 已设。有效实例是 `cmp.Or(writerInstance, source)`（`route_writer.go:169`、`route_close.go:252`） | 不是冗余，但可以改成在两条路径上都写，去掉回退 | 中 |
| `failure` | 不等于“`phase == Failed` 的原因”：`barrierErr` 和检查点屏障也借它展示消息 | 不可推导；建议拆成“失败原因”和“提示” | 中 |

**不能推导、但看起来像可以的。**

- `paused` 不是“有债务或有未知操作”的派生值。用户中止后它为真而没有任何债务。
- `cleanupFenced` 不是 `closing`、`releasing`、`piClosing` 的并集。它在关闭令牌清除之后仍然为真。
- `batches` 不等于 `client.EventBatches()`：强制关闭时先断开批次、后清 `client`。
- `phase` 不能由 `client` 和 `writer` 推出：它还表达启动中、停止中、失败，以及变更事务期间的 Stopping。

**重复出现的模式。** 下面七处各自实现了“单飞加合并重查”，字段形状不同、语义相同：

| 位置 | 在途标志 | 合并标志 |
|---|---|---|
| 快照刷新 | `refreshing` | `refreshAgain` |
| 单成员尾读 | `reading` | `readNext` |
| 分段重读 | `timelineLoading` | `timelineAgain` |
| 空闲探测 | `checking` | 无，靠时间戳比较 |
| 尾部对账 | `reconciling` | 无，回投时按 `pending` 数量决定是否再跑 |
| 展示证据 | `presentation.loading` | `deliveryChecked` 取反 |
| 上下文统计 | `ctxStats.client` | `ctxStats.pending` |

## 6. 拆分方案

**原则。** 不合成一个大枚举；按轴封装。每一步都先补测试、再改结构，一次只动一条轴。

### 候选

| 候选 | 涉及 | 做法 | 改动面 | 风险 |
|---|---|---|---|---|
| A 删除死状态 | `transferCleaning`、`unverifiedTurn`、`logicalTransition()` 及其分支 | 直接删除，随兼容盘点 P1 | 约 10 个函数各少一个条件 | 低。测试夹具要同步处理 |
| B 债务与定时器配对 | G7、G8 的四个定时器 | 定时器移入 `acceptedDebt`、`terminalDebt`、`routeSettlement`、`piSettlement`；`loop` 的 `select` 改读对象里的通道 | `route_settle.go`、`route_receipt.go`、`handle.go` 的 `loop`，约 10 个函数 | 低。`routeState` 少 4 个字段；“定时器非空则对象存在”（I18–I20 的单向蕴含）变成结构保证。对象内仍是可空定时器加探测标志 |
| C 绑定关闭阶段 | `closing`、`releasing`、`piClosing`、`cleanupFenced` | 一个枚举（无、探测中、释放中、直连关闭中）加一个独立的“清理未完成”栅栏；六处手写判断统一成两个谓词：“正在关闭”和“不可写” | `route_close.go` 的三个函数和 `withLogicalMutation`，共 14 个写入点；读取点约 30 处 | 中低 |
| D 单飞助手 | 上节七处 | 一个小类型（空闲、在途、在途且需重查），带身份或序号比较 | 7 处，各 2–3 个函数 | 低，但收益主要是可读性 |
| E 写入方绑定接口 | G3、G5 | 一个接口两个实现（直连 Pi、controller），各自持有自己的字段；`phase` 由实现报告 | `client` 的 118 个读取点、`writer` 的 94 个读取点 | 高 |
| F 投递槽枚举 | G6 的 `sending` 与 `paused` | `sending` 的子阶段显式化（准备、已许可、等回执、已转交）；`paused` 带原因 | `sending` 46 个读取点，`paused` 24 个写入点 | 中高 |

### 建议的顺序

1. **A 和 B。** B 不改变任何可达状态。A 在正常入口上也不改变，但会改变 I15 那个窗口里的行为（少一个分支），所以要先补一条覆盖该窗口的测试。A 依赖兼容盘点 P1 的决定。
2. **C，作为第一个带显式枚举的子状态机。**
3. **D。**
4. **E 和 F。** 等前面几步把谓词理清之后再评估。E 如果做，应与“首个 Pi 实例是否迁到 controller 路径”一起决定（兼容盘点 [P10](compat-inventory.zh-CN.md#p10-名为-legacy-但不是兼容负担的代码)）：如果迁，直连实现整个消失，E 就不需要了。

### 为什么从 C 开始

- **最小。** 4 个字段，14 个写入点全部在 `forceClosePi`、`confirmRouteClose`、`releaseClosingRoute` 和 `withLogicalMutation` 四个函数里。对比之下 `paused` 有 24 个写入点，`writer` 有 94 个读取点。
- **最不一致。** 同一个概念有六种写法（4.1），每新增一个关闭相关的标志，就要逐个判断这六处要不要加。这正是审查指出的风险的具体形态。
- **状态确实是枚举。** `closing` 与 `releasing` 是同一过程的先后两个阶段（I12）；`piClosing` 与它们不会同时出现在一个 handle 上（I3）。只有 `cleanupFenced` 是独立的，要单独保留。
- **是 E 的前置。** 写入方接口里最难统一的就是关闭。先把关闭阶段理成枚举，两套实现的差异才看得清。
- **缺口已经清楚，能先补测试。** 变异结果显示关闭路径是守护最薄的地方之一：关闭路径上的 7 处复查与赋值只有 2 处被检出；`pumpRoute` 的 `closing` 和 `cleanupFenced`、`ensureLive` 的入口检查、`bindingClosing()` 的 `piClosing` 项、`watchRoute` 对释放中写入方的屏蔽都没有守护。先按 4.4 的“绑定关闭期间不写入”和 I12、I13 两行逐条补上，再改结构。

不建议从 `paused` 或 `phase` 开始。它们是最分散的两个字段，但含义依赖债务、结算和关闭的状态；先理清后者，前者的原因集合才稳定。

### 每一步之前要补的测试

见 [4.4](#44-没有测试守护的不变量)。原则是：先让现有行为的每个条件项都有一条会因它失败的测试，再动结构。

## 7. 与兼容盘点的交叉

下表列出只为兼容路径存在的字段、状态和谓词条件项。路径编号见[兼容盘点](compat-inventory.zh-CN.md#2-兼容路径清单)。

| 路径 | 随之消失的字段 | 随之消失的状态或条件项 |
|---|---|---|
| P1 旧式转移写入方 | `routeState.transferCleaning`、`routeState.unverifiedTurn`；`Config.legacyDispatch` | `logicalTransition()` 整个谓词；`pumpRoute`、`compactRoute`、`forkRoute`、`routeRequestReady` 里的 `transferCleaning` 项；`routePresentation` 的 `"transferring"`；`submitInput`、`selectRoute` 里的转移分支；`interruptRouteOperations` 里的 `FailTransfer` 分支；`probeRouteSettlement` 里的 `unverifiedHandoff` 判断 |
| P2 旧版混合历史 | `handle.timelineMembers`；`routeState` 的 `membership`、`timelineLoading`、`timelineAgain`、`checkHistoryFor`、`prefix`、`displayKey`、`displaySegment`、`historyGap`、`timelineVersion`、`checkpoint` | handle 的第三个种类（分段）；G11 的分段读取状态机；`checkpoint` 在 `pumpRoute`、`neutralIdleCandidate`、`retire`、`submitInput`、`routePresentation`、`prepareRouteClose`、`withLogicalMutation`、`compactRoute`、`forkRoute` 里的条件项；`routeSettlement.segmented`；`usesController()` 与 `segmented()` 退化为字段 |
| P3 未协商客户端 | `Server.legacyBlocked` | `legacyRestricted()`、`updateLegacyView()`、`detachLegacyRouteReaders()` 及其 15 处调用 |
| P4 旧 Pi 方法 | `routeState.legacyWait`、`routeState.failedSetter` | 旧 setter 的“围栏、原生调用、读回确认”流程；`routePresentation`、`compactRoute`、`scopedMutationBusy`、`submitInput` 里 `legacySetting` 作为“setter 进行中”的含义。`legacySetting` 字段本身保留，改名为变更栅栏，并可与 `transition` 合并 |
| P5 全量订阅 | 无 | `subs` 的 `nil` 值分支。建议不动 |

合计：P1 与 P2 一起放弃，`routeState` 少 12 个字段（72 减到 60），`handle` 少 1 个；再加 P4，`routeState` 再少 2 个，`transition` 与 `legacySetting` 可合并为 1 个。

**不随任何兼容路径消失的。** 直连 Pi 写入方的全部字段（G3、G4，G8 里的 `piSettlement`、`piRetry`、`piRunFailed`、`piQueued`，G9 里的 `piObservation`、`lastVerified`）。它们被叫做 legacy，但属于默认 Pi 后端的现行路径。它们只会随“首个 Pi 实例迁到 controller”这一重构消失。

## 8. 与审查结论不一致之处

| 审查说法 | 实际情况 |
|---|---|
| `handle` 在 `handle.go` 29–89 行，`routeState` 从 `route_send.go:23` 起，各 60 多行字段声明 | 一致。字段数分别是 65 和 72 |
| “很多是布尔标志、可空指针和重试定时器通道” | 一致：28 个布尔，4 个定时器通道 |
| 例举的标志 `stopping`、`paused`、`reading`、`cleanupFenced`、`historyGap`、`legacySetting`、`checking`、`retired`、`pendingRun` | 都存在。其中 `historyGap` 只对旧版混合历史有意义；`legacySetting` 名不副实，有现行用途 |
| “`idleCandidate()` 一个判断合取了约 10 个条件” | 顶层正好 10 项。另有 `neutralIdleCandidate`（11 项）和 `tailIdle`（10 项）同样规模 |
| “合法状态靠注释和组合谓词维持” | 一致。补充：持久一侧（`catalog` 的 `validTransition`）是显式的，内存一侧不是 |
| 两个结构体是“会话 actor 的状态” | 更准确地说，是两套写入方实现加十二条并行轴的状态。审查没有提到双写入方 |

## 9. 不确定项

- **状态与转移是静态归纳。** 没有运行时跟踪，可能漏掉只在特定事件顺序下出现的组合。
- **“生产中不可达”依赖写入点完备。** 交叉引用工具覆盖了直接字段访问和原子类型的方法调用；通过指针别名（例如 `r := &h.routes` 之后的 `r.x`）的访问已覆盖，通过反射或 `unsafe` 的没有，代码里也没有看到这类用法。
- **I8、I11、I17 没有逐一核对全部路径**，是从主要写入点归纳的。
- **G10、G11、G12 的细节**部分来自子任务调查，返回的报告被截断，没有逐条核对。`trustPending` 是否可能残留偏高值没有验证。
- **`adoptDraft` 没有细读。**
- **变异测试的范围**只有根包测试。未检出的变异体可能被其他包的测试或浏览器测试检出。变异体是主笔按 4.1 和 4.2 挑的 136 处，不是对两个结构体全部读写点的穷举。
- **8 个不稳定的变异体**没有分清是测试偶发失败还是时序相关的真实检出。两个超时各只观察到一次。
- **4.4 的“有守护”**只说明删掉那一项会有测试失败，不说明测试覆盖了该项的所有情形。
- **第 6 节的改动面**是按读写点个数估的，没有做原型。
