# 03 · 统一普通消息队列

[English](03-message-queue.md) · **待实施** · 建议在 [02 会话身份](02-session-identity.zh-CN.md) 之后单独实施。

## 目标与范围

普通下一轮消息由 daemon 的 [InputQueue](../internal/daemon/input_queue.go) 调度：`next` 在可派发且无积压时直接发送，否则按会话先进先出。用户等待中的输入和原生端已经受理的输入不能混为一类。

- [ ] 对照 [TUI](../internal/tui/operations.go)、[Web](../web/src/features/composer/actions.ts) 和 [派发入口](../internal/daemon/route_send.go)，列出空闲、忙碌、切换模型时普通发送与显式追加的行为。先用测试固定差异，再合并等价的普通发送路径。
- [ ] 保留入队时的路由、思考档位、速度、附件和操作标识。追踪入队、撤销、预检退回、跨实例交接与释放的顺序和内存占用。正文只放内存，不增加第二份历史。
- [ ] 核对 [原生撤回](../internal/daemon/route_dequeue.go) 与本地撤销的边界。`steer` 必须真正影响当前轮，不用中止重发模拟。原生队列也可能包含已受理的插话。

**决策点：** 统一快捷键、改变 Stop 后的暂停与恢复、移除 `followUp` 或 `session.dequeue` 均须先确认产品及协议方案。未获确认时保留 RPC v6 现有语义，不把原生追加静默映射为 `next`。

## 验收

- [ ] 两个客户端交错提交、暂停、恢复、撤销时顺序一致。撤销成功的本地输入原生发送次数为零；已派发输入不退回本地队列。断线重连只查回执。
- [ ] 验证单会话 8 条或 16 MiB、全局 64 MiB 上限及失败回滚；队头预检繁忙不被后续输入越过。交接只在目标会话派发一次。
- [ ] 在隔离假后端上运行 `make test`，覆盖 `TestInputQueueLimits`、`TestMultiBackendQueueStopEdges`、`TestPiControllerNativeQueueWire`、`TestNativeHandoffQueue`。客户端有改动时附对应快捷键和浏览器验证结果。

参考：[协议](../docs/protocol.zh-CN.md) · [会话状态机](../docs/design/session-state-machine.zh-CN.md) · [测试](../docs/testing.zh-CN.md)
