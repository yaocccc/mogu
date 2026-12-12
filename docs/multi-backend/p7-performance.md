# P7 · §7.3 最终性能验收

**通过。** 本机重建 P0 和当前工作树，串行运行。原有三组（五个测点）五次中位数均未超过耗时 +20%、B/op 或 allocs/op +15% 的门槛。额外用相同的大历史实际冷开校验：耗时接近上限，首轮 +19.05%，交换测量顺序再单独跑五次为 +15.30%。这里报告两轮，不用较快一轮覆盖原数据。没有修改生产索引、授权检查、投影语义或原有基准。

## 方法与可复现命令

Linux/amd64，Intel Core Ultra X7 358H，Go 1.26.1。本批未并行运行其他测试、编译或模型；Go 包串行（`-p=1`），Go 基准固定 `GOMAXPROCS=4`，未锁 CPU 频率。P0 为 `275d66936d6c9061dadbad20cabef32764d1cc14`，当前为 `3c1007f6909d1282aabcb80583b850d4bcc48abf` 加共享工作树。P0 从 Git archive 读取，不 checkout。原三个基准文件未变；冷 Pi 用同一份 `scale_cold_bench_test.go`，两份内容逐文件 SHA-256 相同。两端的缓存均为沙箱允许的 Go 编译/模块缓存，关闭代理；原生配置、锁、SQLite、临时文件、socket 和所有进程夹具隔离。没有连接既有 daemon，没有真实模型调用。

下面合并列出各独立 shell 的运行步骤（实际每个 shell 重新 source 并检查隔离目录；`BASE` 指向第一次生成的同一份归档）。保留默认 Go bench 自动选择 N，唯任务书指定的原三组用 `3x`。

```bash
set -eo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]]
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOFLAGS=-buildvcs=false GOMAXPROCS=4 TMPDIR="$MOGU_E2E/tmp"
mkdir -m700 "$TMPDIR" "$MOGU_E2E/base"
BASE="$MOGU_E2E/base"; ROOT=$PWD
git archive 275d66936d6c9061dadbad20cabef32764d1cc14 | tar -x -C "$BASE"
cp internal/daemon/scale_cold_bench_test.go "$BASE/internal/daemon/"
for tree in "$BASE" "$ROOT"; do (
  cd "$tree"
  side=now; [[ $tree != "$BASE" ]] || side=base
  for prog in mogu mogud; do
    go build -o "$MOGU_E2E/$side-$prog" ./cmd/$prog
    go list -deps ./cmd/$prog > "$MOGU_E2E/$side-$prog.deps"
  done
  go list -m all > "$MOGU_E2E/$side.modules"
  go test -p=1 ./internal/daemon/session -run '^$' -bench 'Benchmark(PrepareFileLargeHistory|SnapshotPreparationCache|PreparedSnapshotCommit)$' -benchmem -benchtime=3x -count=5
); done
(cd "$BASE" && go test -p=1 -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -count=5 ./internal/daemon)
go test -p=1 -run '^$' -bench '^BenchmarkMultiBackend' -benchmem -count=5 ./internal/daemon/...
for tree in "$ROOT" "$BASE"; do (cd "$tree" && go test -p=1 -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -count=5 ./internal/daemon); done
for i in {1..5}; do bash tests/multi-backend/bench/native.sh; done
go test -race -v -count=1 -run '^TestMultiBackend(TwentySubscribers|PendingRPCReclamation|NoReplayFanout|ScannerScheduling)$|^TestBackpressureDisconnectsOnlySlowReader$' ./internal/daemon/... -p=1
```

## P0 → 当前（分别取五次的中位数）

三个维度的顺序都是 **ns/op / B/op / allocs/op**。冷 Pi 从实际 WS 的 open 到首份完整 subscribe snapshot，包含不同版本实际采用的路径（P0 按 file；当前按 logicalId 验证归属），每次新建 daemon、无投影缓存；800 条同一内容，约 14.82 MB 原生 JSONL，不计协商和首轮发现。冷指应用缓存，不指 OS 页缓存；不启动 Pi writer。

| 测点 | P0 | 当前 | 变化 |
|---|---:|---:|---:|
| PreparedSnapshotCommit | 3295 / 3866 / 13 | 3282 / 4170 / 13 | -0.39% / 7.86% / 0.00% |
| PrepareFileLargeHistory/envelope | 279368089 / 217028696 / 37856 | 282320157 / 203428360 / 37854 | 1.06% / -6.27% / -0.01% |
| PrepareFileLargeHistory/native | 206839750 / 114992373 / 37834 | 232849062 / 115260456 / 37824 | 12.57% / 0.23% / -0.03% |
| SnapshotPreparationCache/cached=false | 93477052 / 48948053 / 10332 | 94652274 / 49054538 / 10335 | 1.26% / 0.22% / 0.03% |
| SnapshotPreparationCache/cached=true | 2483368 / 1059576 / 373 | 2471816 / 1138824 / 373 | -0.47% / 7.48% / 0.00% |
| 端到端 ColdOpenPi | 370033064 / 262453658 / 41845 | 440507130 / 262958261 / 42493 | 19.05% / 0.19% / 1.55% |
| ColdOpenPi 单项反序复测 | 371541897 / 262420405 / 41843 | 428373417 / 262911565 / 42487 | 15.30% / 0.19% / 1.54% |

## 新工作负载（无对应的 P0 混合路由）

| Benchmark | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| MultiBackendColdOpenPi | 440507130 | 262958261 | 42493 |
| MultiBackendSwitch30 | 397604915 | 91507965 | 659720 |
| MultiBackendColdOpenMixed | 3763276 | 1484332 | 11116 |
| MultiBackendSubscribedList3000 | 103194857 | 19446509 | 198399 |
| MultiBackendCatalog3000/stable-list | 12671464 | 3005856 | 45621 |
| MultiBackendCatalog3000/shared-refresh | 238353174 | 18105964 | 449934 |

ColdOpenMixed 使用两个可计数的 Fake 原生存储、真实 daemon、SQLite、WS 和订阅；先生成 **31 个段、30 条已核验映射**，计时只覆盖新服务实例的 open+subscribe。每次核对 31 对输入/答复，不能拿缺段占位冒充更快的冷读。它与纯 Pi 大历史的字节规模不同，不作跨行倍数比较。Switch30 计入实送、ACK、检查历史稳定的轮询。3000 条列表、共享刷新及 20 订阅者测量的细节、零封段重读与不读正文断言见 [p7-scale.md](p7-scale.md)。

**真实可执行文件对照。** `native.sh` 每次单独新建并核对沙箱（因此不继承外层 GOMAXPROCS），通过生产 Pi / Codex 适配器连接两个 stdio 夹具，非真实推理。五轮独立沙箱；每轮 100 次连续选路、31 次送达终态（30 次切换），随后停止并五次重开 mogud，读同一 62 项完整订阅。每轮最终原生独立日志：Pi 16 次启动/发送、Codex 1 次创建/14 次恢复/15 次发送；SQLite 31 段、30 verified。上述计数包含五次冷开之后的值，未额外派发或启动 writer。计时使用客户端 monotonic clock；包括 IPC，终态部分含轮询，不用单进程 benchmem 冒充整进程树的分配量。

| 沙箱轮次 | 100 次选路 ns | 31 次派发至终态 ns | 五次重启冷开 ns，按运行顺序 |
|---|---:|---:|---|
| 1 | 36037334 | 4826077348 | 21669572, 21623196, 23267571, 20876881, 21908224 |
| 2 | 35522752 | 4722640862 | 21606498, 20507489, 22543863, 22375807, 22037179 |
| 3 | 35842261 | 4783160395 | 22411223, 22119379, 21580735, 22323886, 22147143 |
| 4 | 35785986 | 4719355953 | 21939012, 22295877, 21019353, 21162322, 22095269 |
| 5 | 35982151 | 4945937647 | 22567798, 21891228, 21423944, 22546607, 21375247 |
| 中位数 | 35842261 | 4783160395 | 21939012（各轮冷开中位数的中位数） |

## 资源与二进制

- 真实 WS ×20 同订阅，race 实测 fd **11→56→11**、goroutine **10→76→10**，一个 Pi 夹具。最后订阅离开后，子进程退出，独占租约可重取；停服前后 fd **7→7**、goroutine **2→2**。快照先于 patch，普通文本有 delta，重订阅与逐 revision 回放相等。另实测 64 个挂起的 stdio RPC、第 65 个拒绝；关闭后全部结束、pending 清零；慢读者及重复发送、刷新合并定向 race 通过。不是以进程退出代替空闲回收验证。
- 相同未 strip、`-buildvcs=false` 的构建：**mogud 12,615,811 → 19,920,649 B**（+7,304,838 B，+57.90%），**mogu 25,374,818 → 25,588,543 B**（+213,725 B，+0.84%）。以 `go version -m` 比较实际 mogud 新增链接模块：`modernc.org/sqlite v1.34.5`、`libc v1.55.3`、`mathutil v1.6.0`、`memory v1.8.0`（后三者同属 modernc.org），以及 `github.com/{dustin/go-humanize v1.0.1,google/uuid v1.6.0,remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec}`。`go list -deps ./cmd/mogu` 无 SQLite 或 internal/daemon；未因共享协议把数据库带进 TUI。
- 未承诺真实后端服务的延迟或外部工具的副作用；这里只验收 §7.3，不代替 §7 其他测试、Web/PTY 或发布矩阵。

## 原始记录

以下是 Go 日志中**每一条**基准输出，按各文件实际采样顺序，未挑选最小/最好值。完整 stdout 和进程侧证据留在本次沙箱。CLI 各轮 stdout 路径为 `/tmp/mogu-e2e.TlB0Wp/native-{1,2,3,4,5}.log`；资源定向运行 `/tmp/mogu-e2e.QgEHbr/resources.log`。性能报告不持久化样本会话正文。

<details><summary>Go benchmark 原始输出（六个文件）</summary>

```text
/tmp/mogu-e2e.Zx14Un/base-session.log
BenchmarkPreparedSnapshotCommit-4     	       3	     32898 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      2329 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      7027 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      3295 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      1959 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 281537517 ns/op	  52.62 MB/s	217098397 B/op	   37863 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 278561181 ns/op	  53.19 MB/s	203124578 B/op	   37857 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 278460716 ns/op	  53.21 MB/s	203124706 B/op	   37856 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 281947055 ns/op	  52.55 MB/s	217028696 B/op	   37843 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 279368089 ns/op	  53.03 MB/s	217029013 B/op	   37844 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 205574194 ns/op	  72.07 MB/s	115061872 B/op	   37850 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 207620920 ns/op	  71.36 MB/s	114992330 B/op	   37834 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 206839750 ns/op	  71.63 MB/s	115027168 B/op	   37843 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 207881211 ns/op	  71.27 MB/s	114992373 B/op	   37834 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 206766878 ns/op	  71.65 MB/s	114956973 B/op	   37823 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  94008037 ns/op	 105.00 MB/s	48947813 B/op	   10331 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  93071783 ns/op	 106.06 MB/s	48975168 B/op	   10332 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  93013547 ns/op	 106.12 MB/s	48948053 B/op	   10334 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  93747379 ns/op	 105.29 MB/s	48947712 B/op	   10330 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  93477052 ns/op	 105.60 MB/s	48975482 B/op	   10336 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2637153 ns/op	3743.05 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2510503 ns/op	3931.88 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2444909 ns/op	4037.37 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2413801 ns/op	4089.40 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2483368 ns/op	3974.84 MB/s	 1059576 B/op	     373 allocs/op

/tmp/mogu-e2e.Zx14Un/now-session.log
BenchmarkPreparedSnapshotCommit-4     	       3	      3230 ns/op	    4170 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      3282 ns/op	    4170 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      2759 ns/op	    4170 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      3876 ns/op	    4170 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-4     	       3	      4054 ns/op	    4170 B/op	      13 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 282320157 ns/op	  52.48 MB/s	203427810 B/op	   37854 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 286206373 ns/op	  51.77 MB/s	217360562 B/op	   37852 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 278005225 ns/op	  53.29 MB/s	203358706 B/op	   37843 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 284945999 ns/op	  52.00 MB/s	217389392 B/op	   37863 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-4         	       3	 280884016 ns/op	  52.75 MB/s	203428360 B/op	   37861 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 244749172 ns/op	  60.53 MB/s	115191674 B/op	   37813 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 232849062 ns/op	  63.63 MB/s	115260456 B/op	   37824 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 215272967 ns/op	  68.82 MB/s	115261285 B/op	   37830 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 222651727 ns/op	  66.54 MB/s	115295834 B/op	   37835 allocs/op
BenchmarkPrepareFileLargeHistory/native-4           	       3	 244290056 ns/op	  60.65 MB/s	115191690 B/op	   37813 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  93592743 ns/op	 105.47 MB/s	49054389 B/op	   10333 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	 107306055 ns/op	  91.99 MB/s	49054565 B/op	   10335 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	 106711046 ns/op	  92.50 MB/s	49054437 B/op	   10334 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  94615970 ns/op	 104.33 MB/s	49054538 B/op	   10335 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-4    	       3	  94652274 ns/op	 104.29 MB/s	49054549 B/op	   10335 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2471816 ns/op	3993.42 MB/s	 1138824 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2516662 ns/op	3922.26 MB/s	 1138824 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2467906 ns/op	3999.74 MB/s	 1138824 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2481088 ns/op	3978.49 MB/s	 1138824 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-4     	       3	   2436011 ns/op	4052.11 MB/s	 1138824 B/op	     373 allocs/op

/tmp/mogu-e2e.gFpBk1/base-cold.log
BenchmarkMultiBackendColdOpenPi-4   	       3	 365803011 ns/op	  40.50 MB/s	262527288 B/op	   41874 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 366657695 ns/op	  40.41 MB/s	262431514 B/op	   41830 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 370413348 ns/op	  40.00 MB/s	262467328 B/op	   41845 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 388257343 ns/op	  38.16 MB/s	262384197 B/op	   41832 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 370033064 ns/op	  40.04 MB/s	262453658 B/op	   41846 allocs/op

/tmp/mogu-e2e.gFpBk1/now-scale.log
BenchmarkMultiBackendColdOpenPi-4           	       3	 511109703 ns/op	  28.99 MB/s	263053066 B/op	   42525 allocs/op
BenchmarkMultiBackendColdOpenPi-4           	       3	 440507130 ns/op	  33.63 MB/s	262945813 B/op	   42489 allocs/op
BenchmarkMultiBackendColdOpenPi-4           	       3	 447119977 ns/op	  33.14 MB/s	262947482 B/op	   42498 allocs/op
BenchmarkMultiBackendColdOpenPi-4           	       3	 424312543 ns/op	  34.92 MB/s	262958261 B/op	   42486 allocs/op
BenchmarkMultiBackendColdOpenPi-4           	       3	 437422932 ns/op	  33.87 MB/s	263013194 B/op	   42493 allocs/op
BenchmarkMultiBackendSwitch30-4             	       3	 388468203 ns/op	        30.00 handoffs/op	       100.0 preselections/op	90688914 B/op	  659514 allocs/op
BenchmarkMultiBackendSwitch30-4             	       3	 397604915 ns/op	        30.00 handoffs/op	       100.0 preselections/op	91507965 B/op	  659720 allocs/op
BenchmarkMultiBackendSwitch30-4             	       3	 408055352 ns/op	        30.00 handoffs/op	       100.0 preselections/op	92171013 B/op	  662021 allocs/op
BenchmarkMultiBackendSwitch30-4             	       3	 396959395 ns/op	        30.00 handoffs/op	       100.0 preselections/op	91495333 B/op	  660331 allocs/op
BenchmarkMultiBackendSwitch30-4             	       3	 402268390 ns/op	        30.00 handoffs/op	       100.0 preselections/op	91650192 B/op	  658674 allocs/op
BenchmarkMultiBackendColdOpenMixed-4        	     290	   4058996 ns/op	 1473230 B/op	   11060 allocs/op
BenchmarkMultiBackendColdOpenMixed-4        	     298	   3744816 ns/op	 1482695 B/op	   11098 allocs/op
BenchmarkMultiBackendColdOpenMixed-4        	     316	   3704935 ns/op	 1485992 B/op	   11116 allocs/op
BenchmarkMultiBackendColdOpenMixed-4        	     327	   3763276 ns/op	 1484598 B/op	   11118 allocs/op
BenchmarkMultiBackendColdOpenMixed-4        	     303	   3777497 ns/op	 1484332 B/op	   11120 allocs/op
BenchmarkMultiBackendSubscribedList3000-4   	      15	  75750111 ns/op	      3000 rows/op	        20.00 subscribers/op	19698772 B/op	  198399 allocs/op
BenchmarkMultiBackendSubscribedList3000-4   	      14	  74732769 ns/op	      3000 rows/op	        20.00 subscribers/op	19523497 B/op	  198404 allocs/op
BenchmarkMultiBackendSubscribedList3000-4   	      15	 103194857 ns/op	      3000 rows/op	        20.00 subscribers/op	19446509 B/op	  198399 allocs/op
BenchmarkMultiBackendSubscribedList3000-4   	      13	 106132291 ns/op	      3000 rows/op	        20.00 subscribers/op	19421386 B/op	  198395 allocs/op
BenchmarkMultiBackendSubscribedList3000-4   	      10	 114680421 ns/op	      3000 rows/op	        20.00 subscribers/op	19368465 B/op	  198421 allocs/op
BenchmarkMultiBackendCatalog3000/stable-list-4         	      82	  13064294 ns/op	 3005856 B/op	   45621 allocs/op
BenchmarkMultiBackendCatalog3000/stable-list-4         	     100	  12699682 ns/op	 3005828 B/op	   45620 allocs/op
BenchmarkMultiBackendCatalog3000/stable-list-4         	     100	  12474313 ns/op	 3005860 B/op	   45621 allocs/op
BenchmarkMultiBackendCatalog3000/stable-list-4         	      87	  12671464 ns/op	 3005817 B/op	   45620 allocs/op
BenchmarkMultiBackendCatalog3000/stable-list-4         	      98	  12297627 ns/op	 3005859 B/op	   45621 allocs/op
BenchmarkMultiBackendCatalog3000/shared-refresh-4      	       5	 238353174 ns/op	18103216 B/op	  449913 allocs/op
BenchmarkMultiBackendCatalog3000/shared-refresh-4      	       5	 234518807 ns/op	18106654 B/op	  449991 allocs/op
BenchmarkMultiBackendCatalog3000/shared-refresh-4      	       5	 235030867 ns/op	18105964 B/op	  449965 allocs/op
BenchmarkMultiBackendCatalog3000/shared-refresh-4      	       5	 243555467 ns/op	18105558 B/op	  449933 allocs/op
BenchmarkMultiBackendCatalog3000/shared-refresh-4      	       5	 241147903 ns/op	18106673 B/op	  449934 allocs/op

/tmp/mogu-e2e.MZxIbo/base-recheck.log
BenchmarkMultiBackendColdOpenPi-4   	       3	 371541897 ns/op	  39.88 MB/s	262420405 B/op	   41843 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 370171525 ns/op	  40.02 MB/s	248355336 B/op	   41843 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 368718125 ns/op	  40.18 MB/s	262432984 B/op	   41844 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 372425486 ns/op	  39.78 MB/s	262487338 B/op	   41851 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 372785932 ns/op	  39.74 MB/s	262377869 B/op	   41829 allocs/op

/tmp/mogu-e2e.MZxIbo/now-recheck.log
BenchmarkMultiBackendColdOpenPi-4   	       3	 428373417 ns/op	  34.59 MB/s	262891477 B/op	   42480 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 434233216 ns/op	  34.12 MB/s	262911565 B/op	   42487 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 391550040 ns/op	  37.84 MB/s	248762741 B/op	   42454 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 395422905 ns/op	  37.47 MB/s	262979528 B/op	   42488 allocs/op
BenchmarkMultiBackendColdOpenPi-4   	       3	 437206824 ns/op	  33.89 MB/s	263048186 B/op	   42497 allocs/op
```

</details>
