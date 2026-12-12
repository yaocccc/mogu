# §6 验收证据：A01–A20

> 本文保留旧版混合会话的历史验收结果。当前架构和验证入口见[原生会话与跨实例发送](README.md)。

审计基点：`3c1007f6909d1282aabcb80583b850d4bcc48abf` **加共享工作树**，不是该提交本身的测试结果。下表区分三件事：测试实际执行了什么、计数器或读回证明了什么、还有什么没有覆盖。**双向派发、重启冷读和双端操作已有实测；有缺项的行不能据此整行签收。**

## 读法与复现

- 表中 **F0/E0** 表示本次分别在两个新沙箱执行的一组定向 Go 测试，**进程退出码均为 0**。原始 verbose 日志：`/tmp/mogu-e2e.Du6eTy/acceptance-focus.log`（8 包、29 个顶层 PASS）和 `/tmp/mogu-e2e.OYvdGz/acceptance-edges.log`（9 包、20 个顶层 PASS）。行内名称均可单独复现；0 不表示同行未测的子要求通过。
- **阶段通过**指链接报告记录的成功运行，不是本次复跑，不把子断言的预期错误算作 shell 失败。`×N` 指该报告中指定套件的次数，不外推至整行。`not_run` 指没有找到针对所述组合的可定位运行证据，不表示已复现产品缺陷。[最终 Go 检查](p7-go-final.md) 已落盘；核对 `/tmp/mogu-e2e.432BKD/log/results.tsv`，build/vet/普通/race/原基准/定向/新基准退出码均为 0，普通与 race 各 38 个有测试的包。全量成功不能代替缺失的负例。下表 Web 数量均标注对应阶段，不将未核对的最终 Web 作业作为证据。
- 在仓库根目录，从**每个独立测试 shell**先执行以下前导。`g` 的第一个参数为包路径，第二个参数为一个完整 Go 测试名或名字的正则并集。`g internal/daemon TestMultiBackendLogicalWire` 即为 A04 单行复现命令。不要对现有 daemon 或真实 Agent 目录运行；临时证据只保留在执行机，不分发认证文件或原生消息日志。

```bash
set -e
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.* && $CODEX_HOME == "$MOGU_E2E/codex" ]]
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local TMPDIR="$MOGU_E2E/tmp"
mkdir -p -m 700 "$TMPDIR"
g() { go test -v -count=1 -run "^($2)$" "./$1"; }
```

以下为两次实际 Go 命令的选择器和包集；如需诊断某行，使用上面的 `g` 而非运行所有包。

```bash
pat='^(TestMultiBackend(LogicalWire|LogicalPiSourceAndProject|RouteCatalogInstances|CreateBeforeNativeReceipt|DiscoveryRace|RouteOperationsWire|DispatchFailClosed|DispatchHandoffWire|SegmentTimelineWire|PiSessionDriftIsLatched|PiCannotSealUnprovenLiveLeaf|NativeDialogsWire|OperationCancelCAS|NoReplayFanout|TwentySubscribers|CodexStreamWire|StoreBackupAndRollback|StoreRefusesUnknownIndex|IsolatedModelListWire)|TestModelsPreviewWithoutPi|TestForkLiveAndCold|TestProjectsInStateDir|TestUnlocatedNativePage|TestCrossDaemonWriterLease|TestProtocolLimitsAndPrivacy|TestStartRetainsClientAfterLeasePublicationFailure|TestTUILogicalIDsAndNegotiation|TestTUIRouteEpochAndFrozenQueue|TestBackpressureDisconnectsOnlySlowReader)$'
go test -p=2 -v -count=1 -run "$pat" ./internal/daemon ./internal/daemon/backend/pi ./internal/daemon/backend/codex ./internal/daemon/backend/codex/native ./internal/daemon/backend/codex/rpc ./internal/daemon/catalog ./internal/daemon/runtime ./internal/tui
```

```bash
pat='^(TestMultiBackend(HandoffCrashMatrix|CreationCrashReplay|SelectionCAS|StorePageBeforeDirectorySummary|PiProjectionSpans|PiBoundedCompactionMetrics|CodexLateReadback|LegacySetterInvalidatesStaleSelection|RouteRecoveryWire|HandoffDialogBeforeAck)|TestNativePrefixEvidence|TestInjectionEvidence|TestNativeResponderBeforeACK|TestNativeResponderExpiry|TestNativeResponderWithdrawalAndEpoch|TestSessionRegistryIgnoresStateDir|TestTerminalControlsCannotEscape|TestMarkdownEntitiesCannotReintroduceControls|TestFastmodeOnDraftStartsNoPi|TestWorkerPageBindingFence)$'
go test -p=2 -v -count=1 -run "$pat" ./internal/daemon ./internal/daemon/session ./internal/daemon/backend/pi ./internal/daemon/backend/codex ./internal/daemon/backend/codex/rpc ./internal/daemon/catalog ./internal/daemon/runtime ./internal/tui ./internal/tui/render
```

## 逐项索引

默认 Go 包为 `internal/daemon`；其他包在名字前标出，相对路径以仓库根为准。**“分项”及行内 `not_run` 是首轮审计的记录。** A03/A19、A07/A14/A17、A08/A15/A16 已分别追加组合测试；当前判读须合并本页末尾的三组补证，不能将历史缺口当作现状。

| 项 | 结果、实测入口 | 可观察结果、重跑和边界 |
|---|---|---|
| A01 旧 Pi | 分层通过。F0 `TestModelsPreviewWithoutPi`、`TestForkLiveAndCold`；E0 `internal/tui:TestFastmodeOnDraftStartsNoPi`、`TestMultiBackendLegacySetterInvalidatesStaleSelection`。`bash cmd/mogud/testdata/native-wire.sh`、`bash tests/ptyshot/routes.sh`。 | 省略 `backends` 时未协商的客户端仍可 new/prompt/file reopen；模型预览和草稿 Fast 不启动 writer。旧 setter 使新端旧版本失效。真实 PTY 覆盖 `-c`/`--session FILE`、审批、重连；[Web 回归](p6-web.md) 修正图片声明、Worker 读取与冷改名后，原 45/45、新多后端 3/3。键位、原生 steer/followUp 与冻结 next 的区别见 [TUI 记录](p6-tui.md)。[工具大结果](p4-fixture.md) 的旧时序失败修正后 race ×20，不将 prompt ACK 当成工具终态。不是每种功能×每个旧版本的笛卡尔积。 |
| A02 路由键与独立实例 | 通过。F0 `TestMultiBackendRouteCatalogInstances`；`bash cmd/mogud/testdata/native-wire.sh`、`bash tests/multi-backend-e2e.sh`。 | 两个配置实例的同名模型有不同 routeId，重新组装 ID 不变；跨进程重开保留所选路由。Codex-only 不接受旧 Pi 创建。双实例中浏览器直接向 Codex 首发时 Pi starts/prompts 增量均为 0。配置、失效实例与重启证据见 [P5](p5-integration.md)、[P7](p7-e2e.md)。 |
| A03 项目分组、未定位 | 分项。F0 `TestMultiBackendLogicalPiSourceAndProject`、`TestProjectsInStateDir`、`TestMultiBackendIsolatedModelListWire`、`internal/daemon/backend/codex:TestUnlocatedNativePage`；E0 `internal/daemon/catalog:TestMultiBackendStorePageBeforeDirectorySummary`。 | 无可信 CWD 的 ID 与下一页健康线程同时保留；冷开只读，传空或其他 CWD 均不能 resume，不发生 thread/start、turn/start。原生 CWD 漂移不能启动 writer。目录摘要保留独立路径（包括软链接别名和缺失路径）；3000 行/30 个 CWD 另见 [规模测试](p7-scale.md)。**缺口：**没有定位到用实际 `git worktree add` 后移除目录、跨端同时核对同名项目和置顶文件不变的组合用例。不能把缺失路径字符串的单测写成该操作已经演练。 |
| A04 五个引用、三个逻辑会话 | 通过。F0 `TestMultiBackendLogicalWire`；[P2 race ×10](p2-checks.md)。 | 两个真实 WS 连接、发现末页屏障；旧端看不到混合 Pi 文件。按 CWD 分页为 2+1 个不同 ID；按 logicalId 与已认证 file 得同一 handle。并发开冷视图共享读取，关闭无 writer 视图不驱逐其他订阅。重启比较**整组 ID**而不只是条数。20 个客户端共用刷新另见 A19。 |
| A05 创建与发现竞争 | 通过。F0 `TestMultiBackendCreateBeforeNativeReceipt`、`internal/daemon/catalog:TestMultiBackendDiscoveryRace`；E0 `TestMultiBackendCreationCrashReplay`、`TestMultiBackendHandoffCrashMatrix`。 | 预留、原生已有 header 但身份未回、已回 ID 未提交、已绑定分别观察。未证实的候选不可打开或强删，同目录独立文件仍可见。扫描两页之间插入创建意图不会再导入一个逻辑会话；重启缺回执保留预留，不拿相似文件补账。[创建隔离](p2-checks.md)、[SIGKILL 矩阵](p4-crash.md)。 |
| A06 选择 CAS 与重放 | 通过。F0 `TestMultiBackendRouteOperationsWire`、`TestMultiBackendNoReplayFanout`；E0 `internal/daemon/catalog:TestMultiBackendSelectionCAS`。 | 100 次选择不增加 open/send，同一版本两客户仅一胜。旧版本零投递；同 ID 同请求返回原操作，异参数拒绝；不同 ID 的相同文本可正常派发。扣住原生 ACK，20 连接重放，重启仍只有 1 次实际 send、1 次 accept。[WS](p3-wire.md)、[race ×20](p7-scale.md)。 |
| A07 忙时冻结、审批和单 writer | 分项。F0 `TestMultiBackendDispatchFailClosed/queued`、`TestMultiBackendDispatchHandoffWire`；E0 `TestMultiBackendHandoffDialogBeforeAck`；`bash tests/multi-backend-e2e.sh`。 | 重选 A 后 m1 仍投 B，交接含**入队以后**落盘的最终答复；共享观察器的 writer 活动峰值为 1。真实旅程中流式 Pi 上选择 Codex 不增发送数，B 的输入含 `SLOW_DONE`。审批未答不能认证 idle，ACK 前目标审批可以正常回答。**缺口：**现有计数/用例分开覆盖这些竞争，未找到同一次执行中同时挂住 A 的原生队列和审批，再将 m1/m2 依次实际派往 B/A 并独立计数的断言。[派发](p4-dispatch.md)、[空闲证据](p4-history.md)。 |
| A08 双向 10+5+3 | 双向温/冷/重启通过；富项为分层验证。`bash tests/multi-backend-e2e.sh`、`bash cmd/mogud/testdata/native-wire.sh`；F0 `TestMultiBackendSegmentTimelineWire`、`TestMultiBackendCodexStreamWire`；E0 `internal/daemon/session:TestMultiBackendPiProjectionSpans`、`internal/daemon/backend/pi:TestMultiBackendPiBoundedCompactionMetrics`。 | 两个方向的逐轮目标、外部计数见下表。三段、两个原生；热/冷 items 比较含来源与内容；窗口不额外打开 writer。图片在原历史保留但不送入交接；跨段同名工具不串参、固定上界不借用后续压缩指标。[时间线](p4-timeline.md)、[流式终态前的补丁](p7-stream.md)。**边界：**压缩和重名工具的断言来自专门夹具，不能声称每次实际 18 轮旅程都触发了原生压缩。 |
| A09 披露、预算与降级 | 通过（限定夹具）。F0 `TestMultiBackendDispatchHandoffWire`、`TestMultiBackendDispatchFailClosed`；E0 `internal/daemon/backend/codex:TestNativePrefixEvidence`、`internal/daemon/backend/codex/rpc:TestInjectionEvidence`；`bash tests/multi-backend-e2e.sh`。 | 外部追加且不可安全复用时创建替代目标；缺源/硬预算不足不启动目标，不截短新输入裸发。注入可用但空 ACK、不可用、可读副作用、丢 ACK 分别测试；**生产适配器在这些模式下一律不试注入**，只发一个前缀 prompt。无绑定的相同标记保留；`go test ./internal/daemon/handoff -fuzz=FuzzStrip -fuzztime=50000x -parallel=2` 在限时 fuzz 一次退出超时后通过。双端实际显示复用及 included/omitted，未核验显示待核；随机哨兵检查见下文。[交接](p4-handoff.md)、[摘要](p7-disclosure.md)。 |
| A10 边界漂移与缺段 | 通过。F0 `internal/daemon/backend/pi:TestMultiBackendPiCannotSealUnprovenLiveLeaf`、`TestMultiBackendPiSessionDriftIsLatched`；`TestMultiBackendSegmentTimelineWire`、`TestMultiBackendDispatchHandoffWire`；E0 `TestMultiBackendCodexLateReadback`。 | 盘尾不能代替 live leaf；缺父/祖先改写不能形成新封段。替换 inode 即使 path/ID 相同也不认领。旧段外部追加不扩大区间，中段丢失时其余段仍可浏览。错 turn、改前缀/原文或前置指纹不符均保留缺口，不重发；恢复可信证据后只读重开可对账。[Pi 固定区间与 race ×10](p4-history.md)、[延迟回读负例和复测](p7-reconcile.md)。 |
| A11 竞争写锁与清理失败 | 分层通过。F0 `internal/daemon/backend/codex/native:TestCrossDaemonWriterLease`、`internal/daemon/runtime:TestStartRetainsClientAfterLeasePublicationFailure`、`internal/daemon/backend/pi:TestMultiBackendPiSessionDriftIsLatched`；E0 `internal/daemon/runtime:TestSessionRegistryIgnoresStateDir`。 | 同 HOME 不同 state-dir 的实际第二进程不能获取 Codex 同线程；标签不产生新锁域。Pi 子进程已继承租约但 PID 发布失败时保留仅供关闭的 client；阻塞租约释放前不能抢占，重试关闭后才可重取。无确认退出的 binding 保留槽位。旧入口与路由 Pi 复用现有 claim/同一 writer，见 `TestMultiBackendRoutedLegacyBinding` 和 [P3](p3-wire.md)。不把这个结果扩大为不同版本二进制所有组合或锁得住独立 Codex 客户端。 |
| A12 崩溃边界 | 通过（Linux 进程故障模型）。E0 `TestMultiBackendHandoffCrashMatrix`、`TestMultiBackendCreationCrashReplay`；[race ×10，14×10 次硬退出](p4-crash.md)。 | 13 个 transfer 切点另加客户端 creationId：登记前 `not_found`、有登记无许可 `interrupted_unsent`、许可后无持久回执 `unknown`、ACK 已提交但终态未持久化 `accepted/terminal_unknown`。收到请求尚未副作用为 1/0；执行后丢 ACK 为 1/1，重放不增加次数。未提交无目标段；终态本身不推进 seq，重开核验活动段后可在对账时提交 checkpoint。生产不做独立 inject，因此相应边界测的是前缀构造/派发，而非虚构 inject 调用。已知未发可以**用户显式重新提供**；账本没有草稿正文，不承诺进程崩溃可找回内存。不是掉电或外部工具 exactly-once 证明。 |
| A13 审批代次与竞答 | 通过。F0 `TestMultiBackendNativeDialogsWire`；E0 `TestMultiBackendHandoffDialogBeforeAck`、`internal/daemon/backend/codex:TestNativeResponderBeforeACK`、`TestNativeResponderExpiry`、`TestNativeResponderWithdrawalAndEpoch`；`bash cmd/mogud/testdata/native-wire.sh`。 | 真实 WS + Codex stdio 夹具扣住 turn ACK，两个客户端只有一个原生答复；命令/文件/权限/输入分别按原类型应答。断线后可见仍待答的对话框；撤销、超时、同 RPC ID 旧 epoch 不能批准；历史只读者不见审批。未知答复不重发。[审批桥 race ×20](p5-dialog.md)、[原生帧 race ×10](p5-driver.md)。 |
| A14 失败后的队列 | 分项。F0 `TestMultiBackendNoReplayFanout`、`TestMultiBackendDispatchFailClosed`、`internal/daemon/catalog:TestMultiBackendOperationCancelCAS`；E0 `TestMultiBackendRouteRecoveryWire`。 | 8 条 next 可排，第 9 条返回 `queue_limit`；取消与取得发送许可的 CAS 只能一方成功。源缺失、预算不足、负回执、丢 ACK、未核验都有账本/段数和不重发断言；abort 不必等待 prompt ACK。`TestMultiBackendNativeDialogsWire` 有强关后旧对话框失效断言。[队列](p3-wire.md)、[规模复跑](p7-scale.md)。**缺口：**未找到对“活动 turn 原生失败/abort/force-close，各有后继 next”逐例同时断言暂停或取消、剩余队列、原生发送数不增、已确认历史不变的 WS 矩阵；不能由 Store 状态机单测推出。 |
| A15 迟到消息和补丁 | 分项。F0 `TestMultiBackendCodexStreamWire`、`TestMultiBackendTwentySubscribers`、`TestMultiBackendIsolatedModelListWire`、`TestBackpressureDisconnectsOnlySlowReader`；E0 `internal/tui:TestWorkerPageBindingFence`。`(cd web && npm test -- tests/apply.test.ts tests/sessions.test.ts)`。 | Go `Snapshot.Apply` 逐 revision 回放等于重订阅；20 连接快照在 patch 前、慢读者单独断开；旧目录回复不覆新选择、旧 Worker 不能回投。Web 有越界 patch 不改原值、丢 patch 重订阅；TUI `TestTUIRouteEpochAndFrozenQueue` 丢弃不可信 Editor。**缺口：**未定位把同一条真实混合会话 wire trace（含丢一帧）交给 Go 和 Web 两种 apply 并对同一个重订阅快照作逐字段比较的测试；两个 apply 分别通过不等于这项交叉比较。[流](p7-stream.md)、[并发](p7-scale.md)。 |
| A16 逻辑 ID、重连与草稿 | 分层通过。F0 `internal/tui:TestTUILogicalIDsAndNegotiation`、`TestTUIRouteEpochAndFrozenQueue`；`bash tests/multi-backend/cross-client.sh`、`(cd web && bash scripts/e2e.sh e2e/multi-backend.spec.mjs e2e/daemons.spec.mjs)`。 | 两个同名空 file 分开，跨 daemon 相同 ID 不借草稿；旧 file 草稿仍按原 Pi 身份重开。浏览器重载和 TUI 失联恢复先协商/查询，不增加原生 sends；返回的未知操作保留未确认输入，订阅和分页可重建。[双端](p6-cross-client.md)、[Web](p6-web.md)、[TUI](p6-tui.md)。Web 跨整页重载恢复图片须显式同意保存；TUI 不承诺进程退出后从磁盘恢复附件。滚动锚点回归在浏览器 transcript 套件，尚未定位两端均在交接前后逐一比对标签、滚动位置、附件和未发输入四者的组合断言。 |
| A17 旧端与混合会话 | 分项。F0 `TestMultiBackendLogicalWire`、`TestForkLiveAndCold`；E0 `TestMultiBackendLegacySetterInvalidatesStaleSelection`；`bash tests/multi-backend/rollback.sh`。 | 旧客户端按混合 Pi file open/rename/force delete 被拒，硬链接别名也不能绕过；按句柄 prompt/subscribe 失败。纯 Pi fork 仍可用，非协商订阅者不能获取新审批。**缺口：**`fork.go` 有混合限制并在准备后复查，但未找到负向 WS 用例让旧连接持**原有效句柄**跨一次实际转交再调用 `session.fork`，并检查磁盘零新增文件。不能仅凭代码守卫称该负例已执行。[旧端互操作](p3-legacy.md)。 |
| A18 显示、路径与泄密 | 分层通过（非通用安全证明）。F0 `internal/daemon/backend/codex/rpc:TestProtocolLimitsAndPrivacy`；E0 `internal/tui/render:TestTerminalControlsCannotEscape`、`TestMarkdownEntitiesCannotReintroduceControls`；`(cd web && npm test -- tests/security.test.ts tests/markdown.test.ts tests/routes-ui.test.ts)`、`bash tests/multi-backend-e2e.sh`。 | 超大帧、错 ID、异常响应按协议拒绝，原生错误/stderr 不透传；终端控制符和 Markdown 实体不能恢复控制序列；Web HTML sinks 受限，同名模型标签当文本。路径防护见 `internal/daemon/catalog:TestMultiBackendStoreUnsafePaths`（拒绝软链接且外部文件不变）。未核验包装不出 WS，模拟密钥/图片/工具等哨兵见下文；不声称任意自然语言或秘密均可分类。 |
| A19 缓慢/断开实例、规模与共享发现 | 模拟故障和规模通过。F0 `TestMultiBackendIsolatedModelListWire`，E0 `internal/daemon/catalog:TestMultiBackendStorePageBeforeDirectorySummary`；`g internal/daemon/catalog TestMultiBackendScannerEvidence`、`go test -run '^$' -bench '^BenchmarkMultiBackend' -benchmem -count=5 ./internal/daemon/...`。 | cursor 循环不是“会话消失”的证据；挂起 Codex model/list 时健康 Pi 的选择、派发和审批能抢先完成，恢复后迟到结果拒绝。3000→3001 条、两个实例、20 订阅者不重复扫描或启动 writer；新刷新只增加 16/15 页读取。Dashboard 另有 `TestDashboardSharedScan`。[性能五样本](p7-performance.md)、[隔离](p7-isolation.md)。不可用以受控故障验证；非零返回或错误 home 不是账号状态。未定位模拟“扫描中认证失效”并断言旧记录标记的专门用例；**真实登录和服务商故障 not_run**。 |
| A20 停写、升级、回滚 | 通过（离线恢复）。F0 `internal/daemon/catalog:TestMultiBackendStoreBackupAndRollback`、`TestMultiBackendStoreRefusesUnknownIndex`；`bash tests/multi-backend/rollback.sh`。 | SQLite 升级注入 `SQLITE_FULL` 无半迁移。损坏和未来版本拒启动、无 discovery、索引摘要不变；备份包含六段/四次转交。禁用 Codex 只出缺段，旧端不能拆成独立 Pi 打开。旧二进制拒 `backends`，仅在隔离的**混合前纯 Pi 副本**恢复旧配置；新版恢复后 36 条操作结果、原生文件清单及摘要一致，无新增发送。首次演练出现 `ETXTBSY`，改为停服并原子替换沙箱可执行文件后整套通过。[操作顺序与限制](p7-release.md)。 |

## §8：双向行程与外部证据

以下固定引用同一次 `bash tests/multi-backend-e2e.sh` 的脱敏 `p7-evidence.json`（`/tmp/mogu-e2e.M4rrRj/`），不是每次复现都应生成的 ID。每一行的闭区间涵盖其中**每一轮**，第一轮是启动前存在的原生输入；括号给出该段**本次运行新提交**的次数。segment 与 native 列都不是临时 WS handle。

| logicalId 摘要 | 轮次 | 实际输入目标 | segment 摘要 | native 摘要 | 新提交 |
|---|---:|---|---|---|---:|
| `a83c629abb81` | 1–10 | Pi（1 为导入） | `bc15f408d8c7` | `b6640b210f65` | 9 |
| `a83c629abb81` | 11–15 | Codex | `1a48a6cce21a` | `b226aa38bb43` | 5 |
| `a83c629abb81` | 16–18 | Pi（复用） | `51c23839d856` | `b6640b210f65` | 3 |
| `8e890d276230` | 1–10 | Codex（1 为导入） | `cd84d108e69e` | `5a95968d0c32` | 9 |
| `8e890d276230` | 11–15 | Pi | `f10ad5bc1439` | `09c6834d1171` | 5 |
| `8e890d276230` | 16–18 | Codex（复用） | `d20366d11216` | `5a95968d0c32` | 3 |

**对账而非数 UI 气泡：**两个会话各 18 轮，减去两条导入历史是 34 次新提交；另一次独立 Codex 直接首发使总计为 35。Pi `9+3+5=17` 个 prompt，17 个关联成功响应；Codex `5+9+3+1=18` 个 turn/start、18 个 ACK、18 个独立持久化副作用、18 个匹配的 turn receipt；35 个操作 completed。各两条交接均 verified，各两份原生历史而非三份。Pi 没有凭空生成跨进程 turn ID。另一条从**空会话**开始的 [native-wire](p5-integration.md) 两边各 18 次新提交，故其 18/18 与这里的 17/18 不是同一次运行的两个口径。

实际 PTY 与 Chromium 均连接同一沙箱 daemon；交互方向和审批、冻结队列、重连见 [跨端记录](p6-cross-client.md)。重复轮次及第二个方向由已协商的 WS 辅助客户端驱动，不冒充 36 次手动 GUI 操作。[隐私探针](../../tests/multi-backend/privacy-probe.py) 首先验证随机哨兵确实存在于两端原生夹具，才检查四个真实交接输入中的允许/禁止集合。允许的首任务和正文中段能在对端找到；排除工具、图片、隐藏模拟密钥及别的会话，不因返回原后端又带上已覆盖首段。停服后扫描 13 个 SQLite 表的 848 个单元、`state/sessions/` 下所有常规文件（该次 1 个）及两轮 daemon 输出，没有这些标记；**不把原生 fixture 的输入帧当作应无正文的产品日志**。不证明已消失的临时文件、备份介质或任意未知秘密都未留痕。

## 真实程度与应补证据

| 对象 | 实际验证 | 未验证/不支持 |
|---|---|---|
| Pi | 生产适配器、真实进程/stdio、文件身份与写锁、WS/PTY/浏览器；原生侧为测试进程与合成 JSONL。 | 没有真实 Pi 模型或个人历史的验证。 |
| Codex App Server | 生产适配器走双向 JSONL 子进程夹具，包含模型/历史分页、执行、审批、切回及重启；另行 `bash cmd/mogud/testdata/offline-codex-handshake.sh` 用**真实 CLI 0.153.2** 在仅 loopback 网络命名空间生成 schema，完成 `initialize`/`initialized`、EOF 后退出 **0**。 | 离线握手没有调用 model/list、thread/start、turn/start 或审批；不证明账号已登录、模型可用或真实服务 exactly-once。能力未证不启用独立注入，不自动解 unknown 围栏。 |
| Fake 与互斥范围 | 内存 Fake 用于可控竞态、计数；与实际 WS/生产适配器+模拟原生程序的证据已分列。 | Fake 不是生产配置；租约只协调参与该锁协议的 Mogu 进程，不阻止独立原生客户端。 |

## 补证后的判读

| 原分项 | 后续实测（定向 race 各十轮，退出 0；完整命令见链接） |
|---|---|
| A03、A19 | [发现组合](p7-discovery-edges.md)：两条 WS 连接验证实际 Git worktree 增删不改置顶；认证故障注入在第二页，健康实例继续发布，故障实例旧 ID 保留，恢复后不变。 |
| A07、A14、A17 | [队列与旧句柄](p7-queue-edges.md)：原生队列与审批结束后冻结输入顺序各送一次；失败、中止和强关不放行后继。旧有效句柄在交接后 fork 被拒，两个原生目录零新增文件。 |
| A08、A15、A16 | [双端轨迹](p7-client-edges.md)：双向长旅程保留图片、同名工具及压缩项；Go/Web 回放同一 WS 轨迹等于重订阅，丢帧仅重订阅一次；切换时阅读锚点、附件及未发输入均保留。 |

上述历史缺项已有组合证据。另对仅等 `completed` 即再次提交的场景[复现并修复了投影缺口误报 `binding_changed`](p7-settlement.md)，可读时连续提交无重复，不可读时以 `history_unavailable` 拒绝。独立的一次等待超时未复现，未将其归因为该缺陷。[最终全量复验](p7-final-rerun.md)覆盖这些修改。性能和恢复边界见[性能对照](p7-performance.md)及[停写恢复演练](p7-release.md)。
