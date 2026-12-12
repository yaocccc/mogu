# P3：创建重放与人工核对

本页更新 `p3-wire.md` 的遗留项 1 和 3，不是 P3 整阶段验收。基点 `3c1007f6909d1282aabcb80583b850d4bcc48abf`。

**创建重放。** Schema 3 在同一事务内分别保存原生创建意图和客户端请求的安装级 HMAC。客户端请求包含协议域、规范化 CWD、原始 routeId 和 thinking，不使用服务器分配的 Pi 路径、后来的选择或派生模型名。相同 creationId 在本 daemon 内按 ID 串行，不持数据库事务等待子进程。已经确认的请求先于目录/模型可用性检查重放：活会话共享句柄，重启后按原 logicalId 冷开，禁止再次创建 writer。不同参数返回 `conflict`。确认原生身份不等于初始模型设置成功；保存设置结果前丢失进程时不返回新可写句柄，可按 ID 查账。关闭后已丢弃的空草稿也不重新创建。

**核对不是授权。** `operations.acknowledge` 仅接受不确定提交、已接受但终态未知、创建待核对，或已确认过的同一操作。更新业务状态并保留独立的 `tail_fences(logical_id, operation_id)`；创建隔离、原生收据和原始指纹不变。订阅者收到操作变化，不会因为待核对项消失而派发队列。旧 ID 重试只读账本，新提交、队列恢复和不安全的 writer 复用仍失败。当前围栏保守地覆盖该逻辑会话；没有清除围栏的用户入口。将来若能用原生证据认证尾部，应另设对账事务，不能把人工确认当作证据。

**升级。** 原有私有备份、schema 校验和短事务回滚继续生效。v2 创建操作缺少原始客户端参数，保留原始身份、意图、预留和 `operations.get`，不拿当前选中的 route 倒推指纹；通过新 `session.new` 重放会被拒。旧 `acknowledged` 全部补上持久围栏。仅在合成的隔离索引上演练升级，没有改动用户数据。

| 测试 | 可观察证据 |
| --- | --- |
| `TestMultiBackendClientCreateReservation`、`TestMultiBackendMigrateClientRecovery` | 分配另一 Pi 路径不改变原预留或产生第二次派发；两个摘要独立。重开 v2 数据产生私有备份；旧创建可查、不可猜认。确认未知创建后原路径仍被隔离。 |
| `TestMultiBackendClientCreateLostSetupResult`、`TestMultiBackendFailedCreateReplayWire` | 原生身份已确认但设置结果丢失，经重开仍为未知。实际 WS 和模拟 Pi 子进程在原生文件已落盘后拒绝设置；并发以及后续重试均返回同一 `creation_unconfirmed`，无可写幽灵句柄。 |
| `TestMultiBackendPiCreationReplayWire` | 两个 WS 并发使用语义等价 CWD 和同一键，只启动一个模拟 Pi 并取得同一 handle/native ID；改 CWD、route 或 thinking 均冲突。重启 daemon 后返回新冷句柄，logicalId、nativeId 不变，启动计数仍为一。 |
| `TestMultiBackendAcknowledgementFenceWire` | 非 Pi Fake 首建并发重放只 Open 一次。首个输入已被原生接受但未回执时关闭 daemon；重开、重复确认、再重开后无业务待决，原输入重放仅返回 `acknowledged`。新操作被拒且未登记；累计 open/send/accept 各一，writer 为零。 |
| `TestMultiBackendAcknowledgementKeepsWriterWire` | 活 writer 回执丢失时另一个 next 在队列中。人工确认后队列仍可取消、不可恢复派发；非强制关闭不绕过未认证尾部。native send/accept 仍各一，writer 仍为一，stop 为零。 |

每个测试 shell 首先 `. tests/e2e-env.sh` 并检查 `[[ $HOME == /tmp/mogu-e2e.* ]]`，离线依赖；无真实模型、凭据或个人 daemon。最终沙箱 `/tmp/mogu-e2e.EXRE1Y`：`go vet ./internal/daemon/...` 通过，`go test -count=1 ./internal/daemon/... ./internal/archtest` 通过 18 个有测试包，`go test -race -count=1 ./internal/daemon/...` 通过 17 个有测试包。以上七项新增测试连同 `TestMultiBackendRouteRecoveryWire`、`TestMultiBackendRoutePiWire`、`TestMultiBackendQueuedDispatchFence` 定向 race 各十次通过。重开指真实 daemon 服务对象关闭、用相同私有 state-dir 重建并重新连接 WebSocket；不是 SIGKILL 或真实模型验证。UI、历史对账及能力广告不在本次范围。
