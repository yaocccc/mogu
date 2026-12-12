# P7 · A07、A14、A17 队列与旧句柄边界

在 `3c1007f6909d1282aabcb80583b850d4bcc48abf` 加共享工作树上，`internal/daemon/queue_edges_wire_test.go` 通过真实 WebSocket 调用 daemon 的生产 Pi/Codex 适配器。原生端是独立 stdio 测试进程；没有连接个人 daemon、读取个人会话或运行真实模型。这里补的是 [验收表](acceptance.md) 三行原先分开测的组合场景。

| 条件 | 实际输入与可观察结果 |
|---|---|
| A07 · 忙时 A→B→A | `TestMultiBackendQueueRoundTripOldFork`：旧端在 Pi 开始受控运行，确实经原生 `prompt(streamingBehavior=followUp)` 排入一条消息，并收到未答审批。协商端选 Codex 排 `m1`，再选 Pi 排 `m2`。在审批前及已答但原生队列未释放时，两个操作仍是 `queued`；Codex 创建及发送计数都为 0。Pi 消化 followUp、写入 `late native followup answer` 并发出 `agent_settled` 后，Codex 才收到一次 `turn/start`；其原生线程包含晚答和 `message one`、不含 `message two`。Codex 等待自身命令审批时 Pi 源进程已退出且 `m2` 仍排队。Codex 完成后，恢复的 Pi 只多收到一个 prompt，包含 Codex 的 `fixture answer`，结尾是 `message two`。两个操作均为 `completed`。 |
| A07 · 原生计数与单 writer | Pi 子进程 `wire.jsonl` 实际收到的用户 prompt 依次是首问、受控运行、原生 followUp、交接后的 `m2`；Codex `fixture-counts.jsonl` 记录一次 `turn/start`。`testdata/queue_edge_peer.py` 在真实 writer 生命周期内持有测试专用 `flock`，从启动 Pi 或读取 Codex 首个创建/恢复帧开始，一直持有至子进程退出。竞争时立即记录 `overlap` 并失败，**不会等待或代替 daemon 串行化**。观察记录精确为 `pi, codex, pi`；元数据进程不算 writer。 |
| A14 · 失败、中止、强关 | `TestMultiBackendQueueStopEdges/{failed,native_aborted,abort,force_close}`：先落盘一轮完整问答，再让活动 Pi 有一条已登记的 Codex `next`。原生 `stopReason:error`（无 `errorMessage`）、原生 `aborted`、显式 `session.abort` 三种情况均将活动操作置为 `failed`，后继保持 `queued`、队列暂停且可显式取消。强关则直接取消未发后继，并保留活动操作 `accepted/terminal_unknown`，不伪造失败。按逻辑 ID 冷开后已确认问答仍在，原生文件前缀逐字节不变，Pi 共收到两个输入、Codex 零创建零发送。另在上述 A→B→A 旅程的最后，已恢复的中立 Pi writer 发生同类原生失败，后继亦未送出。 |
| A17 · 原有效句柄不能 fork 混合历史 | 同一 `TestMultiBackendQueueRoundTripOldFork` 中，未协商连接确实创建、发送、订阅并读到原始 Pi 用户条目；协商端加入的是同一 handle。两个交接都完成且活动端**已经回到 Pi**后，旧连接以原句柄和原条目请求 `session.fork`，得到 `unavailable/logical_session_required`。Pi 会话目录与 Codex 线程目录的文件集合均未变，未额外启动 Pi。`TestForkLiveAndCold` 保留纯 Pi 正向断言。 |

## 复现的产品缺陷与修复

- 原 Pi actor 仅在 `errorMessage` 非空时暂停；独立测试实际发送 `message_end`（`stopReason:error`，没有描述）再发送 `agent_settled`，活动操作被记成了 `completed`。现在 `backend/pirpc/events.go` 单独分类助手的 `error`/`aborted`，`projection.go` 将失败应用于依赖该轮的路由工作。可选错误描述仍按原语义发通知，不是判定依据。
- 切回后使用的 `backend/pi` 中立绑定也曾把同一输入报告为 `completed`。其事件解码器现在在同一原生运行内记住失败，在原生终态发出固定的失败标记；不把 `message_end` 本身当作整轮结束，也不把原生错误正文带入收据。没有改变协议、重发策略或写锁。
- 一次竞争复跑捕获到首次原生文件尚未绑定时只读 `session.open` 返回 `identity_pending`。测试现在只在这一明确状态下等待重新读取，不重放任何写请求。中间一次全量 race 也指出既有事件分类测试的预期缺少新增的失败位；保留原错误文本断言，并增加缺描述、原生中止、非助手和正常完成的分类断言。

## 复现命令与结果

```bash
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home ]] || exit 1
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
go build ./...
go vet ./internal/daemon/...
go test -count=1 ./internal/archtest ./internal/daemon/...
go test -race -count=1 ./internal/daemon/... -timeout=600s
go test -race -v -count=10 -run '^Test(MultiBackend(Queue(RoundTripOldFork|StopEdges)|DispatchFailClosed|HandoffDialogBeforeAck|RoutedLegacyBinding|LegacyEventClassification)|ForkLiveAndCold)$' ./internal/daemon ./internal/daemon/backend/pirpc -timeout=300s
```

构建、vet、普通测试（22 个有测试的包）及 daemon 全量 race（21 个有测试的包）退出码均为 0，见 `/tmp/mogu-e2e.nY12e8/{test,race,focus}.log`。随后将夹具的答复/队列释放改为显式有界同步，最终定向 race 七项各实际通过十轮，退出码 0，含 A14 四个子用例；见 `/tmp/mogu-e2e.fOC3ma/focus.log`。对两份 Python 夹具的编译检查未在仓库产生缓存。此批未重新运行客户端、真实 CLI 或全仓性能矩阵。
