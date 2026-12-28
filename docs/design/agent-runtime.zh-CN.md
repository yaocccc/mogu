# Agent 运行时：故障后如何判断一轮执行属于谁？

[English](agent-runtime.md) · [架构设计](../architecture.zh-CN.md) · [后端契约](../backends.zh-CN.md) · [协议指南](../protocol.zh-CN.md)

**决策：保留每个活跃会话一个原生写者的架构，补强操作结算的证据。** 客户端断线不会停止 Agent，`mogud` 退出则可能停止它。恢复时读取原生历史和投递账本，不承诺执行不中断，也不重发输入。进程存活、历史完整和请求完成是三件不同的事。

## 各生命周期阶段需要什么证据

| 要回答的问题 | Mogu 核验什么 | 哪些现象不足以证明 |
| --- | --- | --- |
| 可以发到哪里？ | 所属实例、原生身份、写者代次、实时路由和能力。冷发现、模型预览和历史读取都不取得写者。 | 缓存的路由、相同的工作目录或最新文件。 |
| 是否写入？ | 登记原 `operationId` 和请求摘要，取得派发许可，在原生写入前进入 `send_attempting`。只有确切的未投递证据才允许标记 `notDelivered:true`。 | 超时、中止、EOF、回复丢失或查不到记录。 |
| 是否受理？ | 将回复与原生请求关联。区分 `started`、`handled`、明确拒绝和 `unknown`。回执键只有符合账本格式才能持久化。 | 管道写入成功或客户端提前显示了消息。 |
| 是否消费、是否开始执行？ | 在有记录时，核对目标运行中独立的用户位置。窗口内的输出、工具调用或反向请求能否决“执行前已拒绝”的判断。 | 已排队的追加、单独的用户落盘记录、相同文本或时间戳。 |
| 如何结束？ | 匹配终态事件或核验原生读回。已受理的操作仍可能是 `terminal_unknown`。 | 中断 ACK、工具结果、没有新输出或线程级状态。 |
| 可否写入或回收？ | 再查写者代次、本地投递、对话框和原生前台状态。回收还要按能力核查后台工作，清理完成后才允许替换写者。 | 客户端退订、计时器到期、终态回执或组长退出。 |

[派发](../../internal/daemon/route_send.go)、[回执](../../internal/daemon/route_receipt.go)和[对账](../../internal/daemon/turn_reconcile.go)相互独立。受理后存储失败可以重试**写账**，不能重发输入。用户明确确认后，不确定回执可以不再显示，但尾部围栏未必解除。另一个 ID 的新操作是独立决定，仍受写者安全检查约束。过期的读回结果不能覆盖新写者或已变化的回执。

[会话 actor](session-state-machine.zh-CN.md) 串行决定归属，阻塞式原生调用在其外执行。不同[适配器](../backends.zh-CN.md)提供的证据不同：

| 写者 | 创建与恢复 | 中断与空闲 | 退出后读取历史 |
| --- | --- | --- | --- |
| [Pi](../../internal/daemon/backend/pi/driver.go) | 以 `--mode rpc` 启动，可用 `--session` 指定会话。核验文件和原生身份前暂存早到事件。 | `abort` 请求中断。在 `get_state` 前后核对事件流，检查排队工作及未决对话框。 | 读所选 JSONL 分支，不开新 RPC 进程。 |
| [Codex](../../internal/daemon/backend/codex/binding.go) | 在专用 stdio 服务上调用 `thread/start` 或 `thread/resume`。核对线程、会话和工作目录。 | `turn/interrupt` 指向活动轮次。排空事件并核验原生空闲，回收前另查 `thread/loaded/list`。 | 使用只读元数据连接，分页历史须两次完整读取一致。 |
| [Antigravity CLI](../../internal/daemon/backend/agy/driver.go) | 协商 ACP 能力后，在原目录调用 `session/new` 或 `session/resume`。 | `session/cancel` 可覆盖重叠的提示。检查活跃请求和对话框，释放前再核验 SQLite 后台状态。 | 只读原生 SQLite，不恢复写者。无带键对账，未解除的尾部围栏继续生效。 |

仅 Pi 和 Codex 取得写者专属的本机 MCP 授权，退出时撤销；不回放审批，也不根据信任设置代答问卷。Antigravity 使用原生 ACP 问卷。新写者不继承旧写者的控制请求。

## 用隔离假后端复现的故障

### 发现与投递

- [TestFindRouteAfterScannerRestart](../../internal/daemon/route_lookup_test.go) 用虚拟时钟复现：冷查在第 1 秒已精确命中，却要等到无关探针的第 2 秒。现在核实命中后立即返回并取消无关探针。完整列表、预览、未命中和不响应取消的探针保留各自预算。这不是模型推理提速数据。
- 原生有效的轮次 ID 含空格，账本无法保存。原来客户端收到回执不可用，账本停在 `send_attempting`。[控制器](../../internal/daemon/execution/controller.go)现在把这种受理降为 `unknown`，保留请求关联，不保留非法回执键。[TestUnrecordableTurnReceipt](../../internal/daemon/turn_reconcile_wire_test.go) 核对只写入一次、重复查询结果不变、仍可显示原生终态，以及用户另行显式发起的新操作。

### Pi：没有稳定回合键

- Linux subreaper 监管单个 RPC 写者，不代理协议流量。追加返回 `queued` 只确认投递，不意味着又启动了一轮无键运行。ACK 前或核验空闲时若先后发生两轮，曾把第二轮结果归给第一条输入。现在区分展示 ID 和回执键，等到会话 actor 处理至写者报告的起止事件序号，不只等管道排空。竞争轮次使结果判断失效，不撤销受理。参见[活写者竞态](../../internal/daemon/controller_pi_wire_test.go)与[缓冲事件](../../internal/daemon/route_watermark_test.go)。
- [确认设置期间的独立运行](../../internal/daemon/route_refresh_wire_test.go)曾在提示尚未写入时被归给下一次提交。`send_attempting` 不是实际写入边界。现在写者先写不完整的 JSON 前缀，发布本地操作标记，再写右花括号和换行。[读泵](../../internal/daemon/backend/pi/runtime/frames.go)以首次读到该帧字节时的标记为准。补读换行符不改变旧帧的标记；若同一次读取还包含下一帧的开头，新帧使用新标记。在 `agent_settled` 之前，重试沿用首次 `agent_start` 的标记。中途写入的提示不能认领旧运行的进度，也不能中止它。若已观察到运行开始，即使没有单独的 `compaction_end`，结算仍须复位压缩状态。若[独立压缩](../../internal/daemon/route_state_wire_test.go)期间收到未配对的结束事件，则按 `ConfirmIdle` 的规则另行核验。超时或证据失效时退避后复查，不重复刷新统计；原生明确报告忙碌时等待下一个生命周期事件。只有空闲证据明确且仍然有效时才清除压缩标记、解除输入限制，不能据此结算提交。
- **在写入返回后**才发布标记也有问题：对端可在 `Write` 返回前读完整行并启动，导致真实启动事件被过滤。[受控管道](../../internal/daemon/backend/pi/runtime/frames_test.go)在早、晚两种 ACK 时序均复现。限制 `MOGU_CPUS=1` 时，两项投递测试修复前 10 次中有 9 次超时，修复后 10/10 通过。最终方案每个独立提示多一次管道写调用，不增加原生请求，标记不发送给后端。最后一次写调用期间的独立运行或内核中此前未读的输出仍可能不可区分，两条管道间的先后顺序不能证明因果。
- 冷恢复曾借用后来一次正常或错误的结尾，甚至跨越兄弟分支或相同文本。[BranchWindow](../../internal/daemon/catalog/turn_evidence.go) 以最近一次可能已投递的独立 `next` 为起点。已结算和不确定的追加仍占位，部分提交后剩余位置不会平移。缺少起点或超过 128 个位置时，不给出肯定结论。
- [RunEvidence](../../internal/daemon/backend/pi/session/branch_evidence.go) 核对所选叶子是否结束了首轮候选运行，以及祖先链的用户记录是否为文件中候选记录的前缀。中间允许有工具调用。[匹配逻辑](../../internal/daemon/branch_evidence.go)核对派发顺序与结束时间边界，若未分配的竞争位置同样可能拥有该输入则拒绝认领。原请求摘要只能否决文本不符，不能用来挑选位置。追加的摘要可能含有原生历史不记录的速度和交接标志。旧记录可缺少文本；混合内容或超过 1 MiB 的候选记录不能得到肯定匹配。提交时再核验文件版本、绑定和账本条件。
- [恢复用例](../../internal/daemon/pi_reconcile_wire_test.go)区分已核验空闲但归属证据不足（`failed/interrupted`）与文件不可读或不稳定（保留围栏）。若另一轮无键运行留下了完全不可区分的记录，就无法可靠识别。已落盘的重试错误不构成持久化的重试边界；中止后也可能留有排队工作。不能清空扩展的队列或据此推断用户输入没有送达。

### Codex：按键关联轮次

- 专用 App Server 可在 `turn/start` 回复前发出 `turn/completed`，也可能只返回终态回复而不发通知。按线程和轮次[关联](../../internal/daemon/backend/codex/binding.go)，拒绝标识冲突，排除经过身份核验的恢复回复中列出的旧轮次。恢复数据缺失、重复或超限不等于空历史。最多暂存 16 个尚未认领的提前终态。若同键的 `turn/started` 和 `inProgress` 回复表明轮次仍在运行，无论二者顺序如何，都不能用此前的终态结束该轮。追加请求指定了轮次，但不能证明已收到启动事件。清除活动键或丢弃唯一的完成通知前，须检查排队中的启动事件并读回该轮状态。若回复前又收到同键终态，即便两次终态之间有启动事件，也要核对结果。回复确定本轮身份后，把未匹配的 ID 记入该绑定的防重放记录。后续 ACK 再次出现这些 ID 时不能认领新请求；已经写出的提交记为 `unknown`。
- 每个绑定的[防重放容量](../../internal/daemon/backend/codex/replay_test.go)为 65,536 个 ID，须为当前轮次预留位置。恢复时已满或运行中用完最后一个位置，都在**写入前**拒绝新轮次与压缩，不淘汰旧 ID，也不丢弃已受理轮次的终态。[回执测试](../../internal/daemon/turn_reconcile_wire_test.go)区分这种本地拒绝（`failed/not_accepted`、`notDelivered:true`）和派发后才发现重放的情况。容量已满本身不妨碍正常空闲回收。发送或压缩返回前，临时记录防重放表放不下的旧 ID，用于排除重放的启动事件，终态读回期间也不例外。若压缩取得轮次键之前就耗尽这部分字节预算，则该控制结果不确定，不能认领未经核验的启动事件。读回期间出现无法识别的第二个启动会让启动或压缩回执变得不确定，但不能抹掉已独立核实的首轮终态。即使尚未返回的 `turn/steer` 回复确认了原目标，也要将竞争 ID 记入防重放表。
- 已提交的轮次若仅有终态回复，或收到 `systemError`，等到取得回合键再进行[有界读回](../../internal/daemon/backend/codex/events.go)。核对同一线程、会话和最新轮次，处理到读回期间已收到的通知。若带键通知在状态读回期间到达，而本次读回失败，则须为通知单独读回。若启动事件使早期通知失效，无论尚未核实的 `systemError` 在启动事件之前还是之后到达，都要重新读回。若未收到匹配的启动事件，读回失败本身不能否定带键通知。读回前后的矛盾证据都须保留。成功状态自身带错误时不能判成功。冷恢复按持久化的 ID 查询，不看最后一轮。[测试](../../internal/daemon/backend/codex/settlement_test.go)覆盖两种证据顺序及压缩结果冲突。
- 重复收到相同终态不重复结算。读回边界内已经收到的矛盾证据既阻止判成功，也阻止发布稳定历史前缀。并发追加回执丢失时须阻止继续写入，但不能丢掉主轮次的独立证据。
- [手动压缩](../../internal/daemon/backend/codex/compact_test.go)返回空 ACK。若观察到启动后只收到 `systemError`，缺少终态通知，沿用同键有界读回。无法核实时返回 `delivery_unknown`，不释放写者。判压缩成功仍须有对应压缩条目的完成事件。没有起始键时，单凭状态不能识别压缩轮次。
- 损坏的输出曾让已排队事件在对外断开后继续投递。现在 [RPC 事件泵](../../internal/daemon/backend/codex/rpc/client.go)先丢弃损坏流的队列再宣布断开；正常 EOF 则允许排空尾部。传输等待者独立唤醒。`turn/steer` 仅对消息精确为 `no active turn to steer` 且无附加数据的 `-32600` 新增明确拒绝判定，其他变体不授予重试许可。
- 带键失败可以结算，而写者仍为 `systemError`。[TestStickyThreadErrorRecovery](../../internal/daemon/turn_reconcile_wire_test.go) 核对拒绝新写入和普通关闭，再由用户显式调用 `session.close`，指定 `force:true` 和观察到的 `bindingEpoch`。这会**对所有客户端**停止该写者；清理完成后，新请求可以打开替代写者。不自动执行强制回收或重发。

### Antigravity CLI：重叠请求与后代进程

- 每个 `agy acp` 写者按 `session/prompt` 请求 ID 关联。事件泵停顿后曾混合旧文本、本次文本和迟到文本。现在逐帧核对[写入与回复序号边界](../../internal/daemon/backend/agy/events.go)，合并块也不例外。首个回复决定流的交接，每个请求保留自己的结果。会话级统计和配置仍归会话所有。
- 权限请求或问卷在窗口内到达，处理时可能已经不能回答，但仍能否决明确拒绝。即使所有合法选项都要求持久授权、适配器只能取消，也同样如此。[排空后再做判断](../../internal/daemon/backend/agy/binding.go)，关闭时保留已原子匹配的回复。自动答复失败且同一请求仍挂起时，关闭受影响的活连接，不截断正在退出的对端输出。显式答复只有在未写入任何字节时才可重试。参见[对话框竞态](../../internal/daemon/backend/agy/dialog_fence_test.go)与[关闭](../../internal/daemon/backend/agy/drain_test.go)。
- ACP 帧投影完成不等于会话已应用事件。[暂缓处理一条 actor 消息](../../internal/daemon/route_watermark_test.go)即可复现：首个空闲快照只有两条用户输入和一个已结束的工具，缺最后的助手回复。`RequestOutcome.AfterEventSeq` 标记写者已经成功发出的事件序号，不是 ACP 帧数。常规终态留在原请求槽位等会话处理到该序号；EOF 或强制中断可以直接使用已就绪的结果，不等待已放弃的事件，也不补造历史。
- 关闭时先停止向会话 actor 投递，再排空已匹配回复之前的事件。只有按顺序处理交接标记，才能把输出切换给另一条提示。若在标记前中止排空，即使后来处理序号追平，也不能把后续提示判为执行前拒绝。保留各自已匹配的结果，不转移首条提示的文本和用量。
- 短命模型探针即使成功退出，未继承 stdout 的子进程仍可持有[文件独占锁](../../internal/daemon/backend/agy/models_unix_test.go)。Linux 上 [RunGroup](../../internal/daemon/backend/procutil/run.go) 在不回收组长的条件下观察退出，与取消操作同步，向进程组发信号，最后只等待回收一次。`WaitDelay` 限制管道排空时间，不限制后代寿命。模型、用量和删除命令都使用这一机制；清理不确定时保留删除围栏。已离开进程组的后代不在覆盖范围内。[其他平台](../../internal/daemon/backend/procutil/run_other.go)的短命命令仍仅在取消时清组。

## 上游证据能证明什么

以下是固定版本的源码、测试阅读结果和上游故障记录，不是本地运行真实上游程序复现的故障。

- **Herdr Core**（[持有进程](https://github.com/herdrdev/herdr-core/blob/d8bfa75a6a2544c1f15f5fa3525c69c117a8f600/crates/herdr-core/src/holder.rs)、[输出](https://github.com/herdrdev/herdr-core/blob/d8bfa75a6a2544c1f15f5fa3525c69c117a8f600/crates/herdr-core/src/holder/output.rs)、[重连测试](https://github.com/herdrdev/herdr-core/blob/d8bfa75a6a2544c1f15f5fa3525c69c117a8f600/crates/herdr-core/tests/reconnect.rs)、[交接测试](https://github.com/herdrdev/herdr-core/blob/d8bfa75a6a2544c1f15f5fa3525c69c117a8f600/crates/herdr-core/tests/holder_output.rs)）。共享 Holder 持有 PTY，新连接接管后旧连接失效。有计划的排空使用 `BYE` 和偏移量；失联后每个终端的 `TAIL` 保留约 1 MiB。退出排空 200 ms 与告别等待 5 s 限制的是不同阶段。[#47](https://github.com/herdrdev/herdr-core/issues/47) 记录慢读者拖住同组终端；[锁修复](https://github.com/herdrdev/herdr-core/commit/a5ed04458376557ebd64d8e41863a8dd850db12e)及[公平调度](https://github.com/herdrdev/herdr-core/commit/8519dde1a5ae0e341abaa4d01c3dd9928ff4240d)把流控（64/32 KiB 水位、每轮 8 KiB）与归属分开。[#411](https://github.com/herdrdev/herdr-core/issues/411) 展示 Holder 自身丢失的后果。回放偏移量不是 RPC 回执。
- **Herdr**（[交接](https://github.com/herdrdev/herdr/blob/fc0f99a5c54e40e60270c4f91c20ebaef03bb924/src/server/handoff.rs)、[测试](https://github.com/herdrdev/herdr/blob/fc0f99a5c54e40e60270c4f91c20ebaef03bb924/tests/live_handoff.rs)、[端点监督](https://github.com/herdrdev/herdr/blob/fc0f99a5c54e40e60270c4f91c20ebaef03bb924/src/client/endpoint/supervisor.rs)）。有计划的 Unix 升级用 `SCM_RIGHTS` 传递描述符，区分恢复、提交和取得所有权。提交前能回退不等于能从任意崩溃中恢复。[#4972](https://github.com/herdrdev/herdr/issues/4972) 涉及服务管理器的进程归属；[回收修复](https://github.com/herdrdev/herdr/commit/e8d7d9705a7a2c89cef4dd42079379f05685af87)处理数百面板耗尽阻塞线程池的问题。可借鉴代次校验和就绪后再重置退避，不借用面板身份。
- **Alma**（[ACP 客户端](https://github.com/yetone/alma/blob/b9652eee4ab404011bbb1557e2b5110de83b657e/server-go/ai/acp/client.go)、[断开测试](https://github.com/yetone/alma/blob/b9652eee4ab404011bbb1557e2b5110de83b657e/server-go/ai/acp/request_close_test.go)、[修复](https://github.com/yetone/alma/commit/9cc03a3dfd14ec22e182e7ca83ec1fcf65f1c8de)）。复盘涉及[误认审批线程](https://github.com/yetone/alma/blob/b9652eee4ab404011bbb1557e2b5110de83b657e/postmortem/339-herdr-codex-pane-thread-reviewer-sync.md)、[输入丢失](https://github.com/yetone/alma/blob/b9652eee4ab404011bbb1557e2b5110de83b657e/postmortem/560-a-message-the-agent-never-got-was-lost.md)、[已准备的轮次绑定旧连接](https://github.com/yetone/alma/blob/b9652eee4ab404011bbb1557e2b5110de83b657e/postmortem/654-acp-stop-resume-lost-the-prepared-turn.md)、[辅助进程超时关闭活跃聊天](https://github.com/yetone/alma/blob/b9652eee4ab404011bbb1557e2b5110de83b657e/postmortem/656-file-tree-timeout-closed-live-acp-chats.md)和[截断输出被当成完成](https://github.com/yetone/alma/blob/b9652eee4ab404011bbb1557e2b5110de83b657e/postmortem/706-the-reply-broke-off-and-the-sub-agent-went-home.md)。限制旧回调的作用范围，只回收受影响的资源。不移植其他产品的重发策略。
- **Codex**（[处理器](https://github.com/openai/codex/blob/b78f3a1653d39a37b975a8a8c1a0b9e7a6ff1b4e/codex-rs/app-server/src/request_processors/turn_processor.rs)、[追加测试](https://github.com/openai/codex/blob/b78f3a1653d39a37b975a8a8c1a0b9e7a6ff1b4e/codex-rs/app-server/tests/suite/v2/turn_steer.rs)、[线程状态](https://github.com/openai/codex/blob/b78f3a1653d39a37b975a8a8c1a0b9e7a6ff1b4e/codex-rs/app-server/src/thread_status.rs)）。错误标志可保留至下一次启动。[中断顺序](https://github.com/openai/codex/commit/58627e6feac9f69cbbb405d85f4f7343eca75a35)与[回放错误](https://github.com/openai/codex/commit/9ca6df68dafec86880952949b95354ce19e0599b)说明为什么中断、结果和就绪要分别核验。
- **Pi**（[RPC](https://github.com/earendil-works/pi/blob/295ba95efc37a1096fe9aea1f6ee518447968008/packages/coding-agent/src/modes/rpc/rpc-mode.ts)、[回复测试](https://github.com/earendil-works/pi/blob/295ba95efc37a1096fe9aea1f6ee518447968008/packages/coding-agent/test/rpc-prompt-response-semantics.test.ts)、[会话实现](https://github.com/earendil-works/pi/blob/295ba95efc37a1096fe9aea1f6ee518447968008/packages/coding-agent/src/core/agent-session.ts)、[重试测试](https://github.com/earendil-works/pi/blob/295ba95efc37a1096fe9aea1f6ee518447968008/packages/coding-agent/test/agent-session-retry.test.ts)）。预检回复早于实际执行。[结算事件](https://github.com/earendil-works/pi/commit/e9fa5a68a1967f42a90a1c07f512bc8af63517a9)有别于中间助手消息，排队和重试都使退出后的归属判断更困难。

## 方案比较与实验

| 方案 | 能保留什么 | 成本与决策 |
| --- | --- | --- |
| 增强现有适配器 | 原生归属、有界传输队列、账本和冷恢复 | **采用。** 不增加常驻进程或监听端口，不能保证 daemon 退出时运行中的轮次继续执行。 |
| 每写者一个 Holder | 隔离的子进程和结构化管道可活过管理者 | 每个写者多一个进程和通道。须解决认证发现、独占接管、孤儿清理和权限撤销。只做原型。 |
| 共享 Runtime Supervisor | 分摊进程开销，集中控制准入 | 多个写者共用故障域。须验证写者配额、公平队列、崩溃恢复和会话权限隔离。当前故障不足以支持引入。 |
| 常驻原生 Server | 后端支持时可维持原生状态和事件回放 | 生命周期、凭据和升级契约因后端而异。三种协议没有统一的持久回执或回放保证。 |

**Linux 可行性实验，未随产品交付。** 临时 Python Holder 持有[假 RPC 后端](../../tests/fake_rpc.py)的管道，两任管理者分别继承私有 `SOCK_SEQPACKET` 通道。暂停工具结果，扣住第一任管理者的 ACK，在原生受理后杀掉管理者，再确认执行已开始。分别测试无人接管时完成，以及放行结果前由第二任管理者接手。单条操作记录独立于只保留两个事件并标记缺口的尾部。显式重复相同请求必须返回原记录，不再写入原生请求。

首次实验的夹具假设有误：`/mogu-plan` 还会生成工具调用与结果。改为核对二者的 ID、顺序和最终停止原因后，两种时序各通过 12/12：每次一条原生输入、原生 PID 不变、子进程全部回收、实验进程 FD 净变化为零。总计 1.891 s，Python Holder 采样 RSS 为 17,452–17,780 KiB。这既不是 Go 实现的成本估算，也不证明任意重启、Holder 丢失恢复、无缝审批或 MCP 重连。只有明确要求执行不中断，并能验证任一方丢失、旧控制命令、溢出、版本差异与逐写者凭据撤销时，才重新考虑 Holder。

## 本地验证与限制

在 Linux、Go 1.26.1 下，[TestMultiBackendTwentySubscribers](../../internal/daemon/scale_wire_test.go) 分别在 `7beeba27` 与 `f03cd111` 启用 `-race` 运行三次。保留一条控制连接时，FD 数均为 14–16 → 62 → 16，goroutine 数均为 16 → 107 → 16（初始、20 个读者、空闲）。每次只启动一个写者，观察到它退出；关闭后回到 6 个 FD 和 2 个 goroutine。这是进程内小规模夹具，不是生产负载基准。

使用[隔离测试入口](../testing.zh-CN.md)和假后端，禁止使用个人历史或凭据。例如在仓库根目录运行：

```sh
make test PKG=./internal/daemon RUN='^Test(RequestOutcomeEventFence|ColdBranch.*|PiRunBeforePromptWrite|PiBufferedRunBeforeIdle|StickyThreadErrorRecovery|UnrecordableTurnReceipt|MultiBackendTwentySubscribers)$' RACE=1
make test PKG=./internal/daemon/backend/pi/runtime RUN='^Test(PromptWriteBoundary|PromptStartBeforeWriteReturns|IncompletePromptBody)$' RACE=1
make test PKG=./internal/daemon/backend/codex RUN='^Test(StartSettlement.*|TerminalReadbackBoundary|QueuedTerminalPair|CompactThreadError|UnknownSteerKeepsPrimaryEvidence)$' RACE=1
make test PKG=./internal/daemon/backend/agy RUN='^Test(ProjectionFence.*|DialogFence.*|OverlapCloseDrain|AbandonedHandoffCannotProveRejection|ModelsLeaderExit.*)$' RACE=1
```

改动不增加协议字段、索引格式、历史存储或权限。以上用例不能验证真实提供方行为、服务管理器重启或其他操作系统上的等价清理能力。
