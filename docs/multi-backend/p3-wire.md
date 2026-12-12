# P3 · WebSocket 接线与验收记录

基点 `3c1007f6909d1282aabcb80583b850d4bcc48abf` 加共享工作树。此次修改的是 daemon/proto、公开 TS 类型、协议与 guide，不是客户端 UI。Fake 通过测试注入；未将它登记为生产后端。`proto.Version` 仍为 1。

## 已接通的路径

- 每连接单独协商。显式协商的 WS 客户端取得路由目录并创建目标绑定；未协商的新参数不能被悄悄当成普通 Pi 创建。直接创建非 Pi 使用持久化意图、目标实例及其 `execution.Controller`。恢复以 `creationId` 查账，不按文件名猜测结果。
- 主 Pi 实例的路由输入复用原 `handle`、进程、文件身份校验、写锁、Fast 准备、扩展桥及 `lastWrite`。选模不启动 writer。发送前核对 live 模型目录与刷新后的真实模型/档位。没有把同一 Pi 再交给第二个进程。
- `selectRoute` 用持久化 CAS。`submit` 在派发前登记，重放先查请求指纹而不是当前选择。每条 next 在内存冻结输入、路由和档位（每会话最多 8 条/16 MiB，全 daemon 队列 64 MiB）。独立身份的绑定尚不能交接时明确拒绝。不把队列转为原生 steer。重连可以查询操作；动态通知只发给该会话协商后的订阅者。
- abort 可以在 prompt 回执前到达，但不能越过其原生写入。退出、取消和确认原生接收使用不同状态；不能由无响应推导未送达。普通关闭拒绝未派发的队列；force 取消未派发项，失去终态的已接受操作保留 `terminal_unknown`。未确定写出的操作保留 `unknown`。
- 确认原生接受不等于历史落盘。单原生逻辑 actor 仅在读回给定游标的历史区间时拼入持久历史项。跨段历史、权限请求翻译及真实 Codex 不是本记录的验收范围。

## 实测

所有测试或启动 shell 先 `. tests/e2e-env.sh` 并断言 `[[ $HOME == /tmp/mogu-e2e.* ]]`；Go 使用本地缓存（`GOPROXY=off`）。没有读取用户 Agent 配置、启动真实 Pi/Codex、调用模型或连接现有 daemon。

| 命令/用例 | 观察 |
|---|---|
| `go build ./...`; `go vet ./internal/daemon/... ./internal/proto` | 均退出 0。 |
| `go test -count=1 ./internal/daemon/... ./internal/proto ./internal/archtest`; `GORACE=atexit_sleep_ms=0 go test -race -count=1 ./internal/daemon/... ./internal/proto` | 均退出 0，无 race 报告。 |
| `TestMultiBackendRouteOperationsWire` | 真实 WS + 内存原生测试驱动：直接创建无 Pi file。连续 100 次选择不增加 open 或 send。两连接同版本 CAS 只有一方成功。旧版本 submit 零投递，原 ID 重放不投递，同键异参拒绝；另一 ID 的相同文本可以 steer。撤回的 next 不派发；原生两轮结束并再次重选后，冻结的 next 仍去提交时的模型。 |
| `TestMultiBackendRoutePiWire` | 真实 WS + `tests/fake_rpc.py` 子进程。另一个模型和同路由更新的 thinking 均在下一条原生 prompt 生效。子进程 `settings_at_prompt` 日志只有一条，重放没有第二次执行。 |
| `TestMultiBackendRoutedLegacyBinding` | 旧连接先创建 Pi；协商连接按 file 打开后得到同一 handle 和 native ID，live `session.models` 保留实际模型列表及 Current。改变选择后，旧 handle 的 prompt 和旧 file 的强删被拒；新 submit 成功，沙箱 Pi 启动次数为一。 |
| `TestMultiBackendRouteRecoveryWire` | 在测试原生侧确认接受、尚未回复 WS 时排队下一条；此时另一个连接可 abort。关闭 daemon，再用相同 state-dir 重开。操作查询分别为 `unknown`、`interrupted_unsent` 和创建 `bound`，总 native send/accept 仍各一。是受控关闭重开，不是 SIGKILL 崩溃矩阵。 |
| `go test -race -count=10 -run '^TestMultiBackend(Route(Pi\|Operations\|Recovery)Wire\|RoutedLegacyBinding\|CreateBeforeNativeReceipt\|LogicalWire)$' ./internal/daemon`（实际正则为六项测试名的并集） | 上述四项及 A04 五引用/三逻辑 ID、A05 延迟实际创建回执两个既有 WS 用例各通过十轮。A05 全部 crash 注入尚未验收。 |
| `cd web && npm run typecheck && npm test -- tests/contract.test.ts tests/protocol-routes.test.ts` | typecheck 通过；2 个文件共 6 个检查通过。 |

## 初次检查发现的缺口（以下三项为修复前记录）

1. 现有 `catalog.Intent` 的持久请求指纹覆盖实例、CWD 和 reservation，但不含创建时的 route/档位；Pi 在重放时还会得到不同的预留路径。现在不再次派发，返回查询提示或冲突，`operations.get` 可找到已登记的创建；不能声称已实现“同创建 ID 同原始请求返回原结果、异请求必定冲突”。需在 catalog 区分客户端原始请求指纹与原生预留证据。
2. 主 Pi 的旧 `setModel` 仍按旧语义立即执行，不改成 `selectRoute`；但尚不能证明对所有旧端发起的纯 Pi 变更，都以事务同步新端选择版本，同时在重启后区分“已确认且兼容的旧模型”和“尚未应用的选择”。当前在出现显式路由选择后保守拒绝旧端写入。有安全套利风险时不允许按 handle 或 file 回退绕过。应补持久的实际路由/归属证据和 old-setModel/new-selectRoute 竞态测试。
3. `operations.acknowledge` 不会用一次人工作答消除唯一的防重/历史不可信围栏。`catalog.noUnresolved` 的阻塞取决于 operation stage；在没有独立持久化尾部围栏前，直接把 `unknown` 改为 `acknowledged` 会让下一个不同 ID 获得派发权。WS 目前返回 `unavailable/reconciliation_required`，不伪造完成、也不重发。P4 持久边界和复用检查就绪后再开放。

**复查：** 第 1、3 项的创建指纹、重放和独立尾部围栏见 [p3-recovery.md](p3-recovery.md)；第 2 项的双端版本竞态、原生实际设置证据和重启验收见 [p3-legacy.md](p3-legacy.md)。这三项不再作为已知未修复缺陷。此次不改变能力广告：`daemon.info.features` 仍只列 `logicalSessionsV1`。已验证的是显式协商及受测后端路径；跨原生安全交接、生产 Codex 及客户端端到端未由这次定向验收证明，勿以此记录替代整个阶段或产品发布验收。
