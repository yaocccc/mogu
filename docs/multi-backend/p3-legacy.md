# P3：旧 Pi setter 与新端选择版本

原回归 `TestMultiBackendLegacySetterInvalidatesStaleSelection` 曾稳定复现：两个 WebSocket 共享同一个 Pi handle，旧端成功改模型或档位后，新端仍能用先前读取的版本 0 覆盖选择。单纯在 `get_state` 回投时覆盖当前选择，会把迟到的结果错误归给期间的新选择。

**修复。** 旧 setter 仍立即调用同一 Pi writer（不是 `selectRoute`）。发起前记录逻辑版本并持久化设置待确认标记，不在 SQLite 事务内调用 RPC。只用同一进程、匹配身份、在原生应答之后发起的 `get_state` 中**明确返回**的模型和档位认证结果。回投的事务核对原成员和原版本，成功才更新共享选择、递增版本、登记证据。期间发生新 `selectRoute` 则保留新选择，旧回投返回 `selection_conflict`，不重发。连续旧 setter 在 actor 内有界排序；失去身份时，原生 setter 的成功应答不被当成可继续写入的证据。

索引 v4 的 `pi_applied` 用同一个原生 key 关联已核验的路由、档位和版本。旧索引按既有备份机制升级，不从历史选择猜测已经应用。没有选择的原始纯 Pi 保留旧入口；曾选择过的 Pi 只有成员唯一、证据匹配、没有未完成输入或未对账尾部时才恢复旧入口。未确认时按 file、已知 handle、live 列表均不能绕过；已存在的审批仍需匹配旧订阅。冷打开不启动 Pi；首次重新启动取得的实际设置与证据不符时，在放行 prompt 前撤销证据。

| 验证 | 观察 |
|---|---|
| `TestMultiBackendLegacySetterInvalidatesStaleSelection` | 两个实际 WS 分别发旧 `setModel`/`setThinking` 与过期 `selectRoute`。快照显示原生修改，旧版本收到 `unavailable/selection_conflict`。 |
| `TestMultiBackendLegacyLateReceipt` | 沙箱代理扣住**已经执行**的原生 setter 应答，新 WS 成功 CAS 后放行。迟到应答不改选、不增版本。实际档位和未应用选择仍可区分，旧 file/handle/live 不可用。 |
| `TestMultiBackendConfirmedRoutedPiRestoresLegacy` | 等待匹配的 routed next 终态后，旧 live/file 都返回原句柄。旧 setter 再次生效并推进版本，原生进程启动次数仍为一。 |
| `TestMultiBackendPiAppliedRestart` | 对已应用和只选择两组历史分别关闭 daemon、用同一私有 state 重启。相同逻辑 ID、选择和版本保留；仅已应用组可用旧 file 冷开。模拟子进程重启时故意恢复不同模型，旧 prompt 在原生写入前被拒，之后也不能再按旧 file 打开。 |
| `TestMultiBackendPiCertificateMigration`、`TestMultiBackendLogicalWire` | v3 备份升级既不伪造证据也不丢歧义围栏；即使原 key 上有有效证据，增加第二成员仍拒绝。实际 WS 不暴露混合 file，不允许强删、改名或旧 handle 订阅。 |

**执行记录。** `go vet ./cmd/mogud ./internal/daemon/... ./internal/proto`、`go test -count=1 ./cmd/mogud ./internal/daemon/... ./internal/proto ./internal/archtest` 及同范围 `go test -race -count=1` 通过，普通及 race 各 20 个有测试的包。日志：`/tmp/mogu-e2e.RvKYsM/{vet,plain,race}.log`。随后重复定向检查曾发现新用例把独立读取的操作账本提交误当成 actor 已发布 `sessions.live` 的屏障；改为先收到旧 file 打开同一 actor 的应答，再断言 live（未放松断言）。修订后的 13 个定向用例各经 `-race -count=10`，包含表中用例、路由收据/恢复、旧端 16 次流水线 setter、事件洪峰和身份漂移，日志 `/tmp/mogu-e2e.Ujq6Gr/focus.log`。`git diff --check`、本次 Go 文件 `gofmt -l` 无输出。

**环境与限制。** 每个测试 shell 先 `. tests/e2e-env.sh`，断言 `[[ $HOME == /tmp/mogu-e2e.* ]]`，使用 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`。验证使用实际 WebSocket 和沙箱 `tests/fake_rpc.py` 子进程；没有真实 Pi、Codex 或模型调用。缺少身份或设置证据时保留限制，不通过重试写入恢复。不据此广告 `modelRoutesV1` 或宣称 P3–P7 整体验收。
