# Pi 与原生 Codex App Server：交付与复验

> 本文保留旧版混合会话的历史验收结果。当前架构和验证入口见[原生会话与跨实例发送](README.md)。

评审对象是 `main` 的 HEAD `3c1007f6909d1282aabcb80583b850d4bcc48abf` **加未提交的共享工作树**，不是可从该提交单独复现的发布版本。P0 对照另取 `275d66936d6c9061dadbad20cabef32764d1cc14`。已走通双向实际派发、重启冷读及两个客户端交叉选模和发送。**P0–P7 通过本任务的隔离验收。** [最终门禁](p7-final-rerun.md)覆盖下文的立即续写修复；原生轮次终态仍不是历史已可读的证明。本报告不包含 P8/P9，也不宣称做过真实推理。

| 阶段 | 判定 | 可核查的结果 |
|---|---|---|
| P0 隔离与基线 | 通过（基线已建立） | [Go](go-baseline.md)、[Web](web-baseline.md)：记录原版结果，含当时唯一的主题裁切失败，而不是把基线记成全绿。 |
| P1 Pi 契约 | 通过 | [驱动与架构回归](p1-checks.md)：`internal/daemon/{driver,execution,backend/pi}` 分离适配器和执行控制，不取消原生文件写锁。 |
| P2 逻辑归属 | 通过 | [索引与重启](p2-checks.md)：`internal/daemon/catalog` 持久化身份和创建意图；扫描不冒领正在创建的线程。 |
| P3 路由与派发 | 通过 | [WS](p3-wire.md)、[重放](p3-recovery.md)、[旧端](p3-legacy.md)：选模不创建 writer；版本冲突不改投，队列冻结提交时的目标。 |
| P4 连续历史与交接 | 通过 | [实际派发](p4-dispatch.md)、[硬退出](p4-crash.md)：同一逻辑句柄只持一个 writer；已接受、可回读、已完成分别记账。 |
| P5 原生 Codex | 通过（验证边界见下） | [生产装配](p5-integration.md)：`internal/daemon/backend/codex` 接入可信配置，单实例故障不使另一个实例改投。 |
| P6 两端 | 通过 | [交叉操作](p6-cross-client.md)、[状态保留](p7-client-edges.md)：`internal/tui` 与 `web/src` 对同一会话互相选模和发送，审批只答一次，冷重开不增加发送。 |
| P7 矩阵与发布准备 | 通过（[最终复跑](p7-final-rerun.md)、[立即续写](p7-settlement.md)） | [A01–A20](acceptance.md) 列各项用例、命令、退出码、重跑、两次旅程的逻辑/原生 ID、六段及逐轮目标；末表是三组后补证据。 |

两条旅程各有一轮导入历史和 17 次提交，分别按 Pi→Codex→Pi、Codex→Pi→Codex 排成 10+5+3；不能把两条导入记录算成新发送。另有一次独立 Codex 首发，合计原生进程记录 Pi 17 次写入/接受、Codex 18 次写入/确认。重启重开不增加这些计数。[旅程及隐私探针](p7-e2e.md) 将原生副作用与 UI、索引、日志分开核对。

## 配置和能力

选择 [Pi-only](../../examples/backends/pi-only.json)、[Codex-only](../../examples/backends/codex-only.json) 或[双实例](../../examples/backends/pi-and-codex.json) 作为可信的 `mogud.json`。组合样例以 Pi 为默认后端，交接预算为 32768 字节。客户端不传二进制路径或原生凭据。连接后协商能力，在模型菜单选择实例、模型和档位；只有按发送才按提交时的选择创建或复用目标 writer。过期版本重新选择，不静默改投。见[用户指南](../guide.zh-CN.md)及[线协议](../protocol.zh-CN.md)。

| 驱动 | 已实现且用独立原生协议夹具验证 | 真实 CLI 与未支持范围 |
|---|---|---|
| Pi | 冷读原生 JSONL、首发/恢复、流式、图片、工具、审批、锁及原有 Pi 扩展桥；未认证的旧 Worker 不能从新绑定读取。 | 不是个人 Pi 历史或真实 Pi 模型实测。 |
| Codex | 生产 stdio 驱动分页发现、读线程、start/resume、turn/start、精确 steer/interrupt、审批和用户输入；前缀须按原生位置与摘要读回才能剥离。 | 真实 CLI 0.153.2 仅离线生成 schema 并完成 initialize/initialized；未登录、未调用模型。不能证明逐项映射时不启用独立注入。Mogu 的线程租约不能阻止独立 Codex 客户端写入。 |

Fake 不在生产配置中。模型空间或历史不可核实则拒绝交接，不裸发输入。真实模型输出、账号可用性、掉电后的外部工具 exactly-once 都未验证。

## 复验与开销

从仓库根目录按 [Go 全矩阵](p7-go-final.md) 和 [Web 五项检查](p7-web-final.md) 的环境、命令及版本复跑；每个新 shell 先加载沙箱。以下是独立的端到端、无模型握手和回滚入口：

```bash
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
bash tests/multi-backend-e2e.sh
bash cmd/mogud/testdata/offline-codex-handshake.sh
bash tests/multi-backend/rollback.sh
```

[补证及生产修复后的整轮复验](p7-final-rerun.md)：Go 普通与 race 各 38 包通过，Web 单测 376 项、Chromium 50 项通过；根双端旅程及回滚脚本均退出 0。其后仅加固了测试夹具配置发布，并[定向重跑](p7-fixture-frame.md)，没有改变生产代码。串行五样本的 [P0/当前实测表及日志](p7-performance.md) 给出 ns/op、B/op、allocs/op：原三组最大时间增长 12.57%，纯 Pi 冷 WS 同测首轮 +19.05%，交换顺序复测 +15.30%。31 段冷开中位数 3.763 ms（无 daemon 投影缓存，不代表冷 OS 页缓存）。mogud 增加 7,304,838 字节，mogu 增加 213,725 字节，TUI 未链接 SQLite。20 订阅者共用一个 writer，空闲后 fd/goroutine 回到起点。

## 停用、恢复与未决状态

1. 停止客户端写入，确认本实例和 writer 已停止；保留配置和完整 state 的离线私有副本（含一致的 `sessions/index.sqlite` 及配套文件）。原生线程和 Pi 文件另外保护，索引不是正文备份。
2. 新版停用 Codex 时只更改可信配置，保留索引。受影响的历史可能缺段或不可写，不能把其 Pi 成员拆出当独立可写历史。回退旧二进制前恢复旧配置；只允许它访问隔离的纯 Pi 数据副本，不让它写混合原生库。
3. 恢复时停写并保留故障现场，将一致状态、匹配配置及对应原生存储恢复到新版本可识别的位置，先只读核对逻辑 ID、段序、原生身份、未知操作再允许写入。[回滚演练](p7-release.md) 验证损坏/未来 schema 被拒、恢复后归属不变；不要删除索引让发现过程猜测修复。
4. 消息、工具、附件正文以原生历史为准。丢索引会丢归属、段边界、选择、操作回执和交接核验信息；重扫不能重建原逻辑时间线。已登记未派发的队列正文只在内存，重启标为 `interrupted_unsent`；可能已写出而无回执的标为 `unknown`，只查原 ID，不重发。人工确认不是清除尾部围栏的授权。

**时序复核结果：** 原实现把一过性的投影缺口误报为绑定变化，35 轮对照有 11 次命中。修复后只重新核验历史，不重试输入；持续不可读时明确返回 `history_unavailable`，不产生原生发送。仅等 `completed` 即连续提交的真实 WS 回归另过 race 25 轮；[证据](p7-settlement.md)。此前另一次等待终态超时没有复现，不能断为同因。首轮全量 race 还出现过一次测试夹具帧错误；已修复配置非原子发布及无 ID 通知误回包的窗口，RPC race 50 轮通过，但当时未捕获原帧，不能确认唯一归因。
