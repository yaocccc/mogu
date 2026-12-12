# P7 · 收到终态后立即提交下一轮

**结论：修复了第 18 轮未发送却报 `failed/binding_changed` 的时序缺陷。** `completed` 仍只证明上一轮的原生终态，不证明历史已落盘、投影已发布，或下一轮已送达。调用方不需要用轮询快照来规避这个缺陷。

## 定位

`route_send.go` 原先将两个条件合并为同一个不可重试的提交结果：原生归属已变，**或** 最近发布的分段视图含缺口。后者不是所有权证据。例如 Pi 在读取期间检测到文件被追加时，会正确拒绝认证那次读取。投影暂时保留缺口，另一次读取异步更新；终态可以在这两次投影之间对外可见。此时提交一个新的操作 ID，原逻辑即使持有同一 writer，也会把尚未尝试的输入直接记为失败。

- 改生产代码前，`TestMultiBackendSettlementProjectionBarrier` 通过真实 WS 和可控 `ReadProjectedSpans` 注入第一次读取失败，阻塞替代读取；原生回执、终态和实时分支读取均不阻塞。两个分支都重现 `failed/binding_changed`，目标发送数停在 1。
- 对照真实适配器：仅在沙箱 Go `-overlay` 中恢复「有 gap 就立即失败」的旧分支，赋予该分支独有的诊断码，其余身份检查保留原原因。`TestMultiBackendSubmittedAfterCompleted -race -count=35` 在 35 轮中 11 次于 `immediate-18` 触发该分支、退出 1（`/tmp/mogu-e2e.GZoBoO/pre.log`）。这将富历史场景定位到投影缺口，而不是 writer 更换。没有把诊断码或注入开关加入生产代码。

## 修复与边界

`next` 看到缺口时保留原登记和被冻结的输入，在现有串行化的后台历史读取路径上请求一次新的核验。期间可以查账，**不取得 `send_attempting`、不发出原生输入、不返回接受回执**。已认证的封段展示缓存可复用；缓存自身有缺口时不能用它证明该区间。回投核对同一待派发操作、writer、投影版本、成员及活动段，随后仍走正常的归属、模型与持久派发许可检查。没有改变 ACK、终态、检查点或未知送达的定义。无缺口的提交不增加读取。

仍读不到可信历史，操作以 `failed/history_unavailable`（无原生回执）结束；等待时被 abort 暂停则以 `failed/dispatch_paused` 结束。不会自发恢复队列或重新提交。真正的绑定变化仍作独立检查。没有解除已有的未知尾部围栏，也不从盘尾推测活分支。该修复限于发送前的一次只读核验，不是通用磁盘失败重试。

## 验证

在仓库根，每个测试 shell 先执行下列隔离检查；没有使用个人会话、账号、模型或外部 daemon：

```bash
. tests/e2e-env.sh && [[ $HOME == /tmp/mogu-e2e.* ]] || exit 1
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
go test -race -count=10 -run '^TestMultiBackend(SettlementProjectionBarrier|SubmittedAfterCompleted|DispatchFailClosed|DispatchHandoffWire|QueueStopEdges|RichJourneyTrace)$' ./internal/daemon -timeout=600s
go vet ./internal/daemon/...
go test -count=1 ./internal/archtest ./internal/daemon/...
GORACE=atexit_sleep_ms=0 go test -race -count=1 ./internal/daemon/... -timeout=600s
```

- 确定性屏障：收到第二轮回执与 `completed` 就提交第三轮；读阻塞时第三轮为 `registered`、无回执、零新增投递。释放屏障：历史通过只新增一次投递；持续不可读和等待中 abort 均无新增投递。三种结果重放原 ID 均不增发送数。
- 原生路径：实际 WebSocket、生产 Pi/Codex 适配器、独立 stdio 夹具；导入富历史首轮，随后 17 次提交仅依赖前次回执与终态，不等待前轮历史快照。第 12 轮处理真实协议的模拟命令审批。最终 18 轮按序可读，Pi 独立日志记录 12 次 prompt，Codex 记录 5 次 `turn/start`。此用例另经 `-race -count=25`（`/tmp/mogu-e2e.AkhJ7O/immediate.log`）。
- 六项定向 race 各十轮退出 0（`/tmp/mogu-e2e.byeZSa/focus.log`）；vet、22 包普通测试和 21 包 race 均退出 0（`/tmp/mogu-e2e.qBUH9A/{test,race}.log`）。原有富历史逐轮可读断言未改动。

历史报告中另有一次第 12 轮等候终态超时：本次未复现，不能将它归因为相同缺陷，也未延长其等待时限。未运行 UI、全仓发布矩阵、真实模型或掉电测试；这些不属于本次修复验证。
