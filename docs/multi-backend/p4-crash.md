# P4 · A12 硬退出与重开

`TestMultiBackendHandoffCrashMatrix` 在真实 WS 上选择目标并提交。每个切点使用独立的私有目录、两个不同的 daemon 进程（`daemon.New` + `LocalHandler`）和同一个 SQLite 索引。源是有确定历史的 Fake；目标是生产 Pi 适配器连接的模拟 stdio 子进程。没有调用真实 Agent、模型或工具。测试没有以 `Server.Close()`、取消 context 或关闭 WS 代替崩溃。

原生进程的 `native.jsonl` 独立追加并 fsync 创建、收到请求、模拟非幂等工具副作用、退出。这个 journal **不去重**，daemon 也不读取它；它是测试判据，不是恢复机制。包装前缀与本轮输入按一次原生 prompt 派发，没有独立的上下文注入 RPC。下面的「收到/执行」是硬退出前该 journal 记录的次数。

| SIGKILL 时被屏障截住的位置 | 原生收到/执行 | daemon 重开后的原操作 | 时间线与归属 |
|---|---:|---|---|
| `before_registration`：尚未登记 submit | 0/0 | `not_found`；仅客户端显式再交同一份输入才执行一次，再重放无副作用 | 原源段可冷读 |
| `registered`：登记后 | 0/0 | `interrupted_unsent` | 仅源成员 |
| `creation_reserved`：目标创建预留后、启动前 | 0/0 | `interrupted_unsent` | 保留预留；未绑定目标 |
| `created_before_identity`：目标已写原生 header，尚未回 ID | 0/0 | `interrupted_unsent` | header 不等于创建回执；不认领、不再建 |
| `identity_before_bind`：返回 ID、尚未提交归属 | 0/0 | `interrupted_unsent` | 仍保留预留，不靠候选文件猜测 |
| `bound`：目标刚绑定 | 0/0 | `interrupted_unsent` | 两成员、一段；没有目标段 |
| `before_permit`：前缀已构造，但无发送许可 | 0/0 | `interrupted_unsent` | 同上，不补发构造的输入 |
| `permitted`：许可事务已提交，发送前 | 0/0 | `unknown` | 无目标段；即使测试知道未写出，daemon 也不能猜测 |
| `received_before_effect`：原生读到请求，还没执行 | 1/0 | `unknown` | 同上 |
| `native_accept_before_ack`：原生已执行，未回 ACK | 1/1 | `unknown` | 同上 |
| `ack_before_commit`：daemon 收到 ACK，尚未 CommitHandoff | 1/1 | `unknown` | 同上；进程内 ACK 不能当作持久回执 |
| `committed`：新段及回执已提交，尚未核验 | 1/1 | `accepted/terminal_unknown` | 两段；转交仍 `accepted`，不透露包装、不计入未验证进度 |
| `terminal_before_checkpoint`：原生已终结，归属及输入已核验，最终 Checkpoint 前 | 1/1 | `accepted/terminal_unknown` | 转交为 `verified`；原生 RPC 回执与索引对应，但不能伪造终态提交或推进 seq |

每行都再次用真实 WS 打开同一 logicalId，得到新冷 handle、无 writer 的 epoch，查询并重放原始 operationId。已登记的重放返回原状态；断言恢复、订阅、重放不增加创建、原生接收或副作用次数。未知/缺终态时再换 ID 也不能越过围栏。另一个 `TestMultiBackendCreationCrashReplay` 在 **客户端** `session.new(creationId)` 的原生 header 已写、身份回执尚未返回时硬退出。重开后同一 creationId 为 `create_unknown`，原预留仍在、归属成员数为零；重放没有再创建或执行。

### 矩阵实际发现的缺陷

初次执行在 `bound`、`before_permit` 两行得到 `session.subscribe: unavailable/segments_unavailable`。创建事务已登记第二成员，但还没有 transfer 可指明源末尾；原来无法区分「已认证但暂未派发的目标」和「段次未明的普通混合归属」。现在在释放源 writer 前用已核验的可读边界 checkpoint（不封源段、不创建目标段）；冷读仅在其他成员都以原生创建回执绑定时允许展示这个固定源前缀。重启夹具向源追加一条外部记录；原任务仍可见，外部追加不进入恢复的时间线。未放开任意混合成员、未确认创建、未知发送及旧 file 入口的校验。

### 安全与复验

- 每个 Go shell 先 `. tests/e2e-env.sh`，核对 `[[ $HOME == /tmp/mogu-e2e.* ]]`，Go 模块离线。每个子进程使用白名单环境和新建的 `/tmp/mogu-e2e.crash-*`（0700），仅回环 WS。父端预检 pidfd；子进程验证父子关系、可执行文件 inode、CWD、目录属主与隔离路径，收到本次屏障和控制管道命令后才对**自己的 pidfd** 发 SIGKILL。父端 Wait 验证确实死于 SIGKILL。原生模拟子进程经自有管道 EOF/HUP 退出。没有向发现记录中的 PID 或进程组发信号。
- 屏障装饰器与自杀命令仅编入 `daemon.test`。生产 daemon 的 ledger 始终是原 Store，无环境开关、WS 注入方法或生产 kill 路径。`go tool nm` 检查了构建的 `mogud` 不含 `InstallCrashBarrier` / `TestCrashMatrixDaemon`。
- `go test -race -count=10 -run '^TestMultiBackend(HandoffCrashMatrix|CreationCrashReplay)$' ./internal/daemon` 通过，14 个硬退出场景各十轮。日志 `/tmp/mogu-e2e.3v6ERu/home/focus`。
- `go build ./cmd/mogud`、`go vet ./internal/daemon/...`、`go test -count=1 ./internal/daemon/... ./internal/archtest`、同范围 `go test -race -count=1` 均通过（普通和 race 各 19 个有测试的包）。日志 `/tmp/mogu-e2e.jli8p4/home/{build,vet,plain,race}`。构建产物已移入沙箱，仓库根目录未保留二进制。
- `go test -race -count=5 -run '^TestMultiBackend(DispatchHandoffWire|DispatchFreshPiWire|PiDispatchHandoffWire|DispatchFailClosed|SegmentTimelineWire|LogicalWire)$' ./internal/daemon` 通过，日志 `/tmp/mogu-e2e.gE5CQu/home/transfer`。

这证明的是 Linux 进程硬退出（不是主机掉电）、模拟原生边界与受测单前缀方式的保守恢复；不是外部系统 exactly-once 保证。未验证真实 Codex、模型、TUI/Web、P7 全矩阵或历史不可信时的自动修复。
