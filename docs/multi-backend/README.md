# 原生会话与跨实例发送

[文档导航](../README.zh-CN.md) · [历史档案](#历史档案) · [路线图](../../README.zh-CN.md#路线图)

日常操作见[使用手册](../guide.zh-CN.md)，客户端实现见[协议](../protocol.zh-CN.md#交接摘要)。本目录的 P1–P7 工作记录、验收表和性能数字来自旧版混合会话实现。它们可用于核对兼容性，不能作为当前版本的运行结果。

## 会话边界

Pi 的原生文件或 Codex 的原生线程各自拥有历史。daemon 扫描启用的实例，按规范化工作目录列出会话。一个实例发现其他实例已登记的同一原生身份时，可以成为读取别名，不能接管写入。协议沿用 `logicalId` 作为稳定索引键。打开、订阅、翻页、改名、继续、隐藏和删除新会话都不需要交接记录或源会话。

| 用户操作 | 原生会话 | 写入 |
| --- | --- | --- |
| 选择模型或思考档位 | 继续查看 A | 当前标签暂存下一次路由 |
| 在同一实例发送 | A | 以选定模型正常发送 |
| 从 Pi A 向 Codex 发送 | 新建 B | 节选和最新输入组成一条用户消息 |
| 在 B 中继续 | B | 仅发送新输入 |
| 从 B 切回 Pi 并发送 | 新建 C | 只读 B 的当前分支，展开首条中的上一份交接文本 |

## 派发和恢复

1. 客户端按连接协商模型路由，看到 `nativeHandoff` 时在标签内选模。daemon 登记输入指纹和操作 ID，正文与附件留在内存中。队首尚未派发时可以撤销。
2. 当前执行结束后，daemon 核验可读分支。适配器决定哪些文本可导出。`handoff.Markdown` 做脱敏、展平和字节裁剪。目标通过普通创建流程取得独立句柄及写锁。
3. 在发送许可前，索引在事务内把未发送操作移到目标，收据保留原提交会话 ID。首次发送只执行一次。接受后，同一连接连续排向该实例的输入跟随目标队列。源会话的其他客户端保留原订阅。
4. 发送前后均可能断线。接收端按原操作 ID 查收据，在目标上处理审批和停止，明确未写入时归还草稿。重启时未获发送许可的操作标记为 `interrupted_unsent`，尝试发送而无确认的操作标记为 `unknown`。不能把超时当作重发许可。

## 兼容性与测试

[索引升级说明](../../internal/daemon/catalog/README.md)覆盖 schema 8 的备份和恢复。旧版混合会话仍使用原有分段证据读取、恢复和检查活动成员。旧版写入流程只在 `legacy_transfer_*_test.go` 中用于构造历史测试数据，生产服务不再执行跨实例 writer 切换。

遵循仓库根目录 [AGENTS.md](../../AGENTS.md) 的隔离要求。Go 的 `TestNativeDispatch` 系列检查索引迁移和崩溃恢复，`TestNativeHandoff` 系列检查跨实例发送、排队、断线和审批隔离。[native-wire.sh](../../cmd/mogud/testdata/native-wire.sh) 验证两个方向的 10＋5＋3 轮及冷重开，[multi-backend-e2e.sh](../../tests/multi-backend-e2e.sh) 验证浏览器与终端联动。

## 历史档案

下表按原阶段整理旧版混合会话的记录。查验当时的范围和结论可先读[交付报告](delivery.zh-CN.md)、[验收矩阵 A01–A20](acceptance.md)和[实施日志](worklog.md)。其中的分段、复用目标和旧 schema 仅用于理解存量数据。当前版本的测试入口见[贡献指南](../../CONTRIBUTING.zh-CN.md#隔离测试)。

| 阶段 | 记录 |
| --- | --- |
| P0 隔离与基线 | [沙箱启停](sandbox.md) · [Go 基线](go-baseline.md) · [Web 基线](web-baseline.md) |
| P1–P2 驱动与归属 | [Pi 驱动回归](p1-checks.md) · [索引与重开](p2-checks.md) |
| P3 路由与协议 | [实例配置](p3-routes.md) · [操作账本](p3-store.md) · [WebSocket](p3-wire.md) · [创建恢复](p3-recovery.md) · [旧 Pi 客户端](p3-legacy.md) |
| P4 历史与交接 | [原生历史](p4-history.md) · [分段存储](p4-store.md) · [时间线](p4-timeline.md) · [交接文本](p4-handoff.md) · [派发](p4-dispatch.md) · [硬退出](p4-crash.md) · [大工具结果](p4-fixture.md) |
| P5 原生 Codex | [stdio RPC](p5-rpc.md) · [线程与写锁](p5-native.md) · [驱动](p5-driver.md) · [对话框](p5-dialog.md) · [集成](p5-integration.md) |
| P6 客户端 | [Pi 扩展与分叉](p6-pi.md) · [TUI](p6-tui.md) · [Web](p6-web.md) · [双端联动](p6-cross-client.md) |
| P7 端到端 | [双向流程](p7-e2e.md) · [历史与流式更新](p7-stream.md) · [交接披露](p7-disclosure.md) · [客户端状态](p7-client-edges.md) |
| P7 异常与恢复 | [模型目录隔离](p7-isolation.md) · [发现异常](p7-discovery-edges.md) · [队列边界](p7-queue-edges.md) · [回读核对](p7-reconcile.md) · [连续提交](p7-settlement.md) · [夹具帧错误](p7-fixture-frame.md) |
| P7 性能与复验 | [规模与回收](p7-scale.md) · [性能对照](p7-performance.md) · [停机回滚](p7-release.md) · [Go 检查](p7-go-final.md) · [Web 检查](p7-web-final.md) · [最终复跑](p7-final-rerun.md) |
