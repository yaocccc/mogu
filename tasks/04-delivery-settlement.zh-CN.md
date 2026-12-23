# 04 · 简化投递与结算状态机

[English](04-delivery-settlement.md) · **待实施** · 以 [03 普通消息队列](03-message-queue.zh-CN.md) 确认的派发边界为输入。

## 目标与范围

让每次投递只有一条可追踪的状态推进路径。明确会话 actor 负责调度，持久账本负责防重与恢复，原生事件提供证据，客户端展示不驱动派发。

- [ ] 从 [发送](../internal/daemon/route_send.go)、[回执](../internal/daemon/route_receipt.go)、[结算](../internal/daemon/route_settle.go) 到 [恢复](../internal/daemon/catalog/operations.go)，为每个转换列出前置条件、落账时点、允许的副作用和失败后的下一步。
- [ ] 对照正常回执、迟到事件、写账失败、Stop 与进程退出路径，合并等价判断。区分可撤销的等待、可能已写、已受理、已终结、原生空闲、历史稳定及清理完成，不能压成一个忙碌标志。
- [ ] 保留 `operationId`、`creationId` 和写入前的 `send_attempting`。超时或提交结果不明确时按原标识查回执；允许重读证据，不自动重发输入。禁止由展示刷新触发下一轮。

本项不改队列产品语义，不替换存储或重做后端接口。更新[会话状态机](../docs/design/session-state-machine.zh-CN.md)中受影响的转换说明。

## 验收

- [ ] 用可控假后端交错回执、终态、停止、掉线与写者替换。旧代次事件不能结算新轮；结算或清理未确认时不得放行下一条写入。
- [ ] 在登记后、写入尝试后、受理后分别模拟重启。核实 `interrupted_unsent`、`unknown`、`accepted` 搭配 `terminal_unknown` 等结果与实际证据一致；逐项对比账本、界面和原生调用次数。
- [ ] 运行隔离的 `make test`，覆盖 `TestQueueDispatchWriteFailure`、`TestCodexReceiptAfterWriterExit`、`TestPiExitRecoveryUnknown`、`TestNativeHandoffCrashReplay`。列出移除的重复状态和必须保留的围栏。

参考：[协议](../docs/protocol.zh-CN.md) · [测试](../docs/testing.zh-CN.md)
