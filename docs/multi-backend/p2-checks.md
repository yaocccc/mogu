# P2 定向检查：取消索引观察后重开

工作树基点 `3c1007f6909d1282aabcb80583b850d4bcc48abf`。本记录只覆盖 catalog 和 daemon 的这次修复，不代表 P2 整阶段验收。

**复现。** 修改前运行 `go test -run '^TestMultiBackendIndexShutdownDuringObservation$' -count=4 ./internal/daemon`，在 `logical_shutdown_test.go:62` 得到 `database is locked (5) (SQLITE_BUSY)`。测试等观察 goroutine 结束、关闭原 Store、重新 Open 同一个索引后，新的 `Hide` 仍无法写入；不涉及原生进程。

**根因与修复。** `modernc.org/sqlite` v1.34.5 的 `stmt.query` 把 prepared statement 的所有权移给 rows 后，取消分支仍可将返回值替换为 `(nil, ctx.Err())`，没有关闭刚创建的 rows。即使 `sqlite3_close_v2` 返回成功，未 finalize 的 statement 也可能持有文件锁。`catalog/sqlite.go` 的本地 connector 只在驱动返回查询结果集这一段不传递取消信号；池等待、结果集生命周期和事务仍使用调用者 context。没有添加重试、放宽权限、延长 busy timeout、删除 journal 或重建索引。若查询在返回结果集之前耗时，取消也要等这次驱动调用返回；未来更换驱动时应重验并考虑移除此兼容层。

**环境。** Linux，Go 1.26.1。以下每个测试或启动 shell 都先 `. tests/e2e-env.sh` 并执行 `[[ $HOME == /tmp/mogu-e2e.* ]]`，设置 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`。只使用生成的测试数据及沙箱 state、HOME、Agent 目录，不访问个人配置、凭据或运行中的 daemon。

| 检查 | 实测结果 |
|---|---|
| 原回归 `-count=50` | 通过；每次运行原测试的 30 轮取消、关闭、重开和写入，未修改断言。 |
| `go test -count=1 ./internal/daemon/catalog ./internal/daemon`；`go vet ./internal/daemon/catalog ./internal/daemon` | 全部通过。 |
| `GORACE=atexit_sleep_ms=0 go test -race -count=1 ./internal/daemon/catalog ./internal/daemon` | 两包全量通过，无 race 报告。 |
| `go test -race -count=20 -run '^TestMultiBackend(CancelledIndexRead\|IndexShutdownDuringObservation\|StoreConcurrent\|StoreCreateFence\|StoreScanEvidence)$' ./internal/daemon/catalog ./internal/daemon`（正则为五个测试名的并集） | 五项均通过。包括取消未消费的 rows 后归还唯一连接、另一 Store 可写；双 Store 并发观察；创建 intent 与发现竞态只产生一个归属；陈旧代次/超时不标记 missing。 |
| `go build -o "$MOGU_E2E/mogud" ./cmd/mogud`；同一沙箱 `mogu_daemon_start` / `mogu_daemon_stop` 两次 | 两轮均发布并清理 `daemon.json`；`stat` 确认 state、sessions、index.sqlite 分别为 0700、0700、0600。仅对这个沙箱 sessions 改为 0755 后再启动，得到 `unsafe logical index path`，未发布 `daemon.json`。未连接模型。 |

原权限和恢复测试保留在 `internal/daemon/catalog/recovery_test.go`，检验软/硬链接、非私有权限、损坏或未来版本索引、迁移失败回滚。未做数据库版本迁移、真实用户权限变更或跨平台 daemon 验证。

## 未决创建与 daemon 重启（P2 未退出）

- `Server.New` 在启动扫描器前读取 `PendingCreates`。目前保存的是预留意图，不是可独立认证的原生创建回执；重启时不认领、不重发，不用路径或目录相似性猜归属。未认领的原生文件也不能经旧端 rename/delete 绕过发现隔离。
- `TestMultiBackendCreateRecoveryBeforeDiscovery` 预置未决意图和同一 Pi 根目录下两个原生夹具。实际 WebSocket 返回无关 CWD 的一条记录，隔离待核对的另一条，拒绝按 file 打开、改名及强删；无 live。`TestMultiBackendLogicalWire` 现在验证重启前后五个原生引用对应的**三个完整 logicalId 集合**相同。
- 已在上述隔离环境运行 `go test -count=1 ./internal/daemon/...` 和 `GORACE=atexit_sleep_ms=0 go test -race -count=1 ./internal/daemon/...`。两个 WebSocket 用例另经 race 各 10 次。列于任务书 P2 的四个命名回归及 `TestProjectsInStateDir` 等项目文件用例通过。日志位于 `/tmp/mogu-e2e.pEIZ2f/daemon-{tests,race}.log`、`/tmp/mogu-e2e.vAOjVO/focus.log`、`/tmp/mogu-e2e.LBtT5g/focus-race.log`。均非真实模型执行。
- **前次检查的阻塞（下次定向修复见下节）：当时仍缺真实 fresh → BeginCreate/CommitCreate 接线。** `runtime.NewSessionPath` 分配的是路径，不创建文件；此时没有 Pi 返回的原生 ID 和 inode。`catalog/store.go` 的 `blocked` 及 `observe` 中隔离候选的 SQL 仅支持完整 nativeKey 或未分配 ID 时的命名空间屏障，不能表示独立路径屏障。空草稿可以始终没有文件；简单接入未预留的 intent 会使同目录第二个草稿被拒，或者提前释放屏障后让发现抢占归属。`store.go` 不在本次写权限内，未以伪造 key/预写 Pi header 替代。应授权该文件，在观察事务中匹配受信路径，再接入 fresh 和延迟落盘；首次创建与扫描竞态的 daemon 级用例当时尚待验证。

## Pi fresh：路径预留、租约与迟到的磁盘 header

本次修复接在实际 `session.new → Server.open → ensureLive` 路径上。索引先登记 `namespace + pi-path:<相对路径>`，才发布句柄、启动子进程。此预留既不是 nativeKey，也不能用于认领。取得 writer lease 后记录其 inode，用于隔离重命名；首个 `:` 之后整个字符串才是相对路径。发现与直接文件访问共享同一事务屏障。`get_state` 的 ID/文件、持锁时选中的单链接 inode、当前盘头及 CWD 必须相符；有原生会话内容后才事务绑定并发布。空文件和只有设置的草稿不占可见列表。仅未发布的 live 草稿观察文件增长；没有事件的迟到写入也会触发新的原生快照。强制关闭、崩溃或证据冲突不补发、不据文件名认领。

| 定向测试 | 可观察结果 |
|---|---|
| `TestMultiBackendCreateBeforeNativeReceipt` | 实际 WebSocket 创建，子进程写了盘头和消息但尚未回 `get_state`。同目录独立记录已出现在完整扫描中，待认领文件却不可见、不可按 file 打开或强删。放行应答后仅新增一行，file 别名返回原运行句柄。 |
| `TestMultiBackendDelayedPiDoubleDraft` | 同目录两个独立旧端都取得 live handle，两个文件均为零字节且逻辑列表为空。另一连接按 file 打开、按 handle 发送均被拒。创建端各自 prompt 后，子进程只写盘不发事件；得到两个不同 logicalId，各自重开仍是原句柄。 |
| `TestMultiBackendPartialPiHeader` | 真实子进程分两次追加盘头。只有半个 JSON 时拒绝输入、不能按文件打开；余下内容到达后仍使用原句柄和原 native ID，拒绝的输入没有重发。 |
| `TestMultiBackendRenamedPiDraftCannotBind` | 将真实租约的 inode 改名，并在原路径写入同 ID、同 CWD 的替换文件。两份文件均不能被打开、强删或导入；原句柄也不能发送（原生 prompt 计数标记不存在）。 |
| `TestMultiBackendPiPathFence`、`TestMultiBackendPiPathFenceRecovery` | 精确 key 与路径预留冲突；带冒号的相对路径按原样比对；路径穿越、换 inode、改名和有矛盾的候选拒绝绑定。关闭重开索引后，重放原意图不会再次分派；其他路径或命名空间仍可发布。 |
| `TestCloseOutcomes`、`TestMultiBackendCreateRecoveryBeforeDiscovery` | 保留对已核对空 header 的只读订阅、干净空会话清理和正常关闭后的已保存只读历史。启动恢复没有真实创建回执时不认领。 |

隔离 shell 中 `. tests/e2e-env.sh` 并验证 `HOME` 前缀，离线 Go 依赖。`go vet ./internal/daemon/...`、`go test -count=1 ./internal/archtest ./internal/daemon/...`、`GORACE=atexit_sleep_ms=0 go test -race -count=1 ./internal/daemon/...` 全部退出 0（daemon 子树普通及 race 各 17 个有测试的包）。表中八项另经定向 race 各 10 次。日志：`/tmp/mogu-e2e.pKq6ek/home/{vet,plain,race,repeat}.log`。未改协议版本、未升级 schema、未运行真实 Pi 或模型。这里只验收这项创建竞态修复，不代替 P2 总验收。
