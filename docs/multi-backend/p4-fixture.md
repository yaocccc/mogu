# P4：大工具结果的订阅同步

`TestFixtureBigToolResult` 原先在 `session.prompt` 收到应答后立即取快照。该应答不是工具完成通知；此时订阅者可能仍看到运行中的 bash。修复只涉及测试，不改变生产 ACK 语义。

测试先订阅并记下已有调用 ID，再发送 `/mogu-big`。它按接收顺序应用 `session.patch`（包括等待 ACK 时已缓存的事件），由 `Snapshot.Apply` 检查 revision 衔接，直到本轮新 bash 调用已结束并带有结果。结果必须成功，且恰好包含按顺序排列的 `BIG_LINE_1` 至 `BIG_LINE_300`。重新订阅后，同一调用的成功终态和全文必须一致。

验证：`. tests/e2e-env.sh && [[ $HOME == /tmp/mogu-e2e.* ]] && GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0 go test -race -count=20 -run '^TestFixtureBigToolResult$' ./internal/daemon` 通过。使用沙箱内的 WebSocket 和模拟 Pi，不调用模型；此结果仅覆盖该回归。
