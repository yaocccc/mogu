# P7 · 规模、冷打开与资源回收

本批交付可重复的工作负载和定位断言，**不是第 7.3 节最终的五次中位数判定**。Linux/amd64，Go 1.26.1；同一共享工作树，基点 `3c1007f`。只运行 `-benchtime=1x` 冒烟、定向回归与进程夹具。未修改生产代码，未访问真实账号或模型。

## 测了什么

| 入口 | 测量边界与断言 |
|---|---|
| `BenchmarkMultiBackendColdOpenPi` | 每个样本一个新 daemon、未曾打开的 actor、同一个已发现的文件。计时从私有 Unix socket 的 WS `session.open` 到客户端解码**完整**的 `session.subscribe` 应答，检查 cold、800 项及最后一项完整文本。现版按 `logicalId`，P0 版按 file；两者都以相同 14.8 MB 原生 JSONL 和旧协议也支持的全量订阅测量。建夹具、daemon 启动、发现、协商、清理不计时。这里的 cold 指 Mogu 读视图冷，不宣称清空 OS 页缓存。Pi 可执行文件设为 `/bin/false`。 |
| `BenchmarkMultiBackendCatalog3000/{stable-list,shared-refresh}` | 真实 scanner 和磁盘 SQLite，两个计数型测试驱动各 1500 行，原生 ID 字符串可重名，30 个重复 CWD。分页遍历 3000 个唯一逻辑 ID。新添第 3001 行后一次共享刷新，原生端分别只读取 16 和 15 页（每页上限 100）；查询确认对应目录从 100 变为 101 行，零历史读取、零 writer。 |
| `BenchmarkMultiBackendSubscribedList3000` | 经过 daemon 的真实 WS、20 个独立已协商订阅者。打开同一 cold 视图共享一个 actor、一次正文读取，零 writer。计时区内 20 个连接分别取一页，一轮 3000 个不同逻辑 ID，无目录重扫或正文读取。一次显式 refresh 后所有连接见到新增行，只增加每实例一轮发现。这个基准含公开列表的成员查询、wire 编解码和结果检查，不等价于直接查 SQLite。 |
| `BenchmarkMultiBackendSwitch30` | 100 次连续选择零执行；之后 31 次实际 WS 提交，经真实 actor、单写者控制器、SQLite 及交接 HMAC 核验，编程型 Fake 仅取代原生存储/传输。30 次 A↔B 交接，峰值一个 writer，最后流完 62 项；两次原生创建，31 次 native send/accept，停服后 ledger 有 30 个 `verified`。每轮投递 4 个流事件（第一个无封段的轮次除外）及独立助手落盘、终态和历史稳定通知。从目标输入可投影到答案可读期间，另一来源 `HistoryReads` 增量为零；复用同一文件时也检查没有请求旧段的 lower cursor。该断言是**不重新投影封段**，不代表原生无需读取祖先来校验活动区间指纹。测试包含 WS 查进度及独立计数开销，不是模型吞吐。 |
| `bash tests/multi-backend/bench/native.sh` | 另起真实 `mogud`，生产 Pi 和 Codex 驱动通过独立 stdio 子进程夹具走 100 次选择 + 30 次交接。31 条提交及各自助手答复按原顺序从原句柄重现。停服后只读检查 SQLite 的 31 个段、30 个已核验交接，并独立计数 Pi 16 次 prompt、16 次启动，Codex 15 次 turn/start、1 次创建、14 次 resume。实测 `/tmp/mogu-e2e.nYxUoz/`。不是把选择次数当成交接次数；没有发送真实模型请求。 |

## 有界行为与竞争

`go test -count=20 -run '^TestMultiBackend(DiscoveryRace|SelectionCAS|LateEvents|NoReplay)' ./internal/daemon/... -timeout=600s` 在三个包中实际匹配四项；本次还对以下六项各做了 race ×20。最终定向日志在 `/tmp/mogu-e2e.CSOEJm/{matrix,race}.log`。

- `catalog.TestMultiBackendDiscoveryRace`：扫描的两页之间开始创建意图，晚到的发现结果不能拿走尚未回执的 ID；提交真实归属后既不重复也不漏项。`catalog.TestMultiBackendSelectionCAS` 保留既有两连接同版本竞争断言。
- `execution.TestMultiBackendLateEventsReusedWriter`：重开同一 native key，旧 epoch 以更大的序号注入审批和终态，均不能挤掉当前 epoch 的第一个有效事件。
- `TestMultiBackendNoReplayFanout`：在原生接受、ACK 被扣住期间，另外 20 个已订阅连接重放同一请求。8 个不同 next 可以入队，第 9 个获 `unavailable/queue_limit`；取消 8 个均不派发。ACK 丢失后重开 daemon，再提交原 ID 得 `unknown`；原生总计只写、接受各一次，没有第二个 writer。
- `TestMultiBackendTwentySubscribers`：20 个真实 WS 订阅同一个模拟 Pi 进程，订阅应答之前无 Patch；所有读者各自用 `Snapshot.Apply` 按 revision 连续投影，观察普通文本 delta，最终等于各自重新订阅。子进程存活期间尝试取独占锁必须返回 busy；最后一个订阅退出后 PID 消失，相同文件的独占租约可以重新取得并释放。保留一个控制连接测 daemon **仍在运行**时的 `/proc/self/fd` 和 goroutine，然后再测关闭后；各阶段在有界等待内回到初值 +2 以内，不以 GC/长 sleep 清理。例：描述符 11→56→11，goroutine 11→76→10；停止后描述符 7→7、goroutine 2→2。数值可能因后台线程调度小幅波动。
- `rpc.TestMultiBackendPendingRPCReclamation`：64 个真实 stdio 请求已经写到测试子进程、故意不回；第 65 个为未写 `ErrLimit`。关闭后所有等待方得到 unknown、pending 表 64→0，进程已回收。慢读者隔离及刷新合并另以 `TestBackpressureDisconnectsOnlySlowReader`、`TestStreamSharedSnapshotAndDialog`、`TestMultiBackendScannerScheduling` 定向 race ×10 检查。

## 复现与最终复测

每个测试 shell 从仓库根目录开始：

```bash
set -e
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.* && $CODEX_HOME == "$MOGU_E2E/codex" ]]
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local TMPDIR="$MOGU_E2E/tmp"
mkdir -m 700 "$TMPDIR"
go test -p=1 -run '^$' -bench '^BenchmarkMultiBackend' -benchmem -benchtime=1x -count=1 ./internal/daemon/...
go test -race -count=20 -run '^TestMultiBackend(DiscoveryRace|SelectionCAS|LateEvents|NoReplay|TwentySubscribers|PendingRPC)' ./internal/daemon ./internal/daemon/catalog ./internal/daemon/execution ./internal/daemon/backend/codex/rpc
bash tests/multi-backend/bench/native.sh  # 自建、核对并停止另一个全新沙箱
```

最终工作树冒烟（`/tmp/mogu-e2e.rYW0tV/smoke.log`）：

| 基准 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| ColdOpenPi | 366666669 | 263243208 | 44294 |
| Switch30 | 353687907 | 91066112 | 657860 |
| SubscribedList3000 | 81593485 | 20600608 | 199147 |
| Catalog3000/stable-list | 12242666 | 3006160 | 45623 |
| Catalog3000/shared-refresh | 241906246 | 18141488 | 450014 |

相同 cold 基准文件已在 `git archive 275d66936d6c9061dadbad20cabef32764d1cc14` 的隔离副本编译并运行过。首份草稿用了 P0 不支持的窗口字段，不能对比；上表是改为相同**完整快照**后的结果。一组相邻的 1x 测量（`/tmp/mogu-e2e.Fd3nJ8`）：P0 为 362018303 ns/op、262829672 B/op、43534 allocs/op；现版为 363159958 ns/op、263350656 B/op、44285 allocs/op。**这些不是中位数，也不证明通过回退阈值。**

无并发业务/测试负载时，仍按第 7 节复跑原三组基准及新增基准各五次。P0 不需 checkout/reset 共享树：在上述已隔离 shell 中执行以下命令。只复制这个仅使用 P0 类型的测试文件；不要把新版索引实现带进基线。

```bash
base=275d66936d6c9061dadbad20cabef32764d1cc14
mkdir "$MOGU_E2E/baseline"
git archive "$base" | tar -x -C "$MOGU_E2E/baseline"
cp internal/daemon/scale_cold_bench_test.go "$MOGU_E2E/baseline/internal/daemon/"
(cd "$MOGU_E2E/baseline" && go test -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -count=5 ./internal/daemon)
go test -p=1 -run '^$' -bench '^BenchmarkMultiBackend' -benchmem -count=5 ./internal/daemon/...
```

整项目全量 build/vet/test/race、二进制体积、五次无干扰中位数、Web/PTY 发布矩阵不在本批验证范围；这里不对 P7 整体签收。
