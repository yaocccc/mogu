# 02 · 简化会话身份与运行时索引

[English](02-session-identity.md) · **待实施** · 接续 [#33](https://github.com/yaocccc/mogu/pull/33)，只处理身份和查找路径。

## 目标与范围

让调用方明确区分持久会话、当前 daemon 的会话句柄和按需打开的写者。索引中一个 `logicalId` 至多对应一个原生会话，创建尚未完成时可以没有原生引用。多个实例别名不代表多个原生会话。

- [ ] 沿冷打开、创建草稿、首次绑定、发现、退休、重开梳理索引的增删时机。核实 `handles`、`byLogical`、`files` 的用途，区分查找索引与 `live`、`listed` 等展示数据。
- [ ] 在 [Catalog](../internal/daemon/catalog/store.go) 核对 `CurrentMember` 与 `PageMembers` 的调用方。按“可选原生引用”收敛重复判断，保留批量查询。区分身份待定、原生文件缺失、后端不可用。
- [ ] 在 [打开路径](../internal/daemon/logical.go) 和 [恢复路径](../internal/daemon/route_recovery.go) 统一相同的身份核验。保留 `recoveryHandle` 查找未发布草稿的能力，不把私有草稿加入公开索引。

不合表、不改变存储格式或公开协议。文件路径只用于定位，写入与删除仍须核验所有者和完整 `NativeKey`。跨实例交接创建独立会话，不迁移写者。

## 验收

- [ ] 按文件和逻辑标识并发打开同一会话，两名订阅者均保留；冷读不启动写者，首次写入最多创建一个写者。回收写者不撤销订阅。
- [ ] 草稿绑定前仅创建者可见；绑定后查找无重复。别名不产生第二写者，同路径替换文件不可误删，退休的旧句柄不可移除新句柄。
- [ ] 用隔离假后端运行 `make test`，覆盖 `TestLogicalDiscoveryKeepsBothSubscribers`、`TestColdViewGraceAndReopen`、`TestPageMembersMatchesOrderedLookups` 及新增反例。列明删除了哪些重复查找及保留哪些例外。

参考：[架构](../docs/architecture.zh-CN.md) · [会话状态机](../docs/design/session-state-machine.zh-CN.md) · [测试](../docs/testing.zh-CN.md)
