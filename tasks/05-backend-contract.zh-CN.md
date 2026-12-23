# 05 · 收敛后端执行契约

[English](05-backend-contract.md) · **待实施** · 在 [04 投递与结算](04-delivery-settlement.zh-CN.md) 明确证据需求后执行。

## 目标与范围

让适配器解释原生行为，daemon 据此决定准入、派发、结算和回收。以减少核心代码中特例和重复事实为目标，不以减少接口数量为硬指标。

- [ ] 逐项追踪 [ExecutionPolicy](../internal/daemon/driver/execution.go) 的声明、[控制器](../internal/daemon/execution/controller.go)快照、消费点、反例和测试。为 `DeferNextSelection`、`UnkeyedTurns`、`PrimaryStopQueue`、`LateTurnReceipt`、`EOF`、`FenceCleanupFailure`、`RetireUnwatched` 分别说明应保留、内聚到后端还是改为通用规则。
- [ ] 对比 Pi 和 Codex 的真实语义。将可独立解释的原生差异收进适配器；跨异步边界的业务顺序仍由 daemon 保证。先以反例证明可等价替换，再删除分支。
- [ ] 核实 `Source`、`Epoch`、`Seq` 过滤、迟到回执、空闲证明和释放失败。缺少证据时保留围栏。不给未来后端预设通用框架，不在核心或客户端按后端名称分支。

**已知反例：** 写者打开前就需要决定何时发布选模，不能仅根据已打开的绑定是否实现 `CheckNext` 推导。非延迟路径先发布选择再打开或查目录；延迟路径预检繁忙时不得提前发布。

## 验收

- [ ] 两种后端均通过契约测试及架构守卫。旧选择版本被拒绝，较新的显式选择不被覆盖；写者打开失败、模型查询失败及重启后选择与基线一致。
- [ ] 用隔离的 `make test` 覆盖 `TestExecutionPolicySnapshot`、[选模时序测试](../internal/daemon/route_selection_timing_test.go)、`TestPiDuplicateHistoryIdle`、`TestIdleProbeObservesActivityGeneration`。核对派发次数、顺序与副作用。
- [ ] 更新[后端接入指南](../docs/backends.zh-CN.md)及英文镜像，列出改造前后接入新后端所需修改的核心位置。如果无法减少复杂度，保留现有契约并记录反例。

参考：[架构](../docs/architecture.zh-CN.md) · [测试](../docs/testing.zh-CN.md)
