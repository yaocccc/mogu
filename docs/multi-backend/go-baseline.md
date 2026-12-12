# P0 · Go 基线（未修改的 HEAD）

提交 `275d66936d6c9061dadbad20cabef32764d1cc14`；起始 main 与 origin/main 对齐，仅任务书未跟踪。CI 入口 `.github/workflows/ci.yml`。linux/amd64，Go 1.26.1，Node v22.19.0，npm 10.9.3。本次从 git archive HEAD 解包到临时目录；不含并行开发的文件。临时 git init / add 用于 diff 检查，并非在原树构建。用 env -i，只传工具 PATH、临时 HOME、导出目录路径、Go 编译及模块缓存，GOPATH 为临时目录，GOPROXY=off；在同一 bash 内 source 导出树原版 tests/e2e-env.sh 后设置临时 CODEX_HOME、CLAUDE_CONFIG_DIR、XDG_CONFIG_HOME、XDG_DATA_HOME 和指向导出树 tests/fake_rpc.py 的 PI_BIN；未连接真实 daemon 或模型。

| 命令 | 退出码 | 结果 |
|---|---:|---|
| git diff --check | 0 | 导出树无未暂存修改 |
| git diff --cached --check | 2 | 额外全源码空白检查：已有 5 个 Web 文件末尾空行，不是本次变更 |
| test -z "$(gofmt -l .)" | 0 | 无待格式化文件 |
| make build | 0 | bin/mogud 12,615,787 B；bin/mogu 25,374,746 B |
| go build ./... | 0 | 全包 |
| go vet ./... | 0 | 无诊断 |
| go test -count=1 ./... | 0 | 含 socket 相关包 |
| GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s | 0 | 未报告 race |
| go test ./internal/daemon/session -run '^$' -bench 'Benchmark(PrepareFileLargeHistory\|SnapshotPreparationCache\|PreparedSnapshotCommit)$' -benchmem -benchtime=3x -count=5 | 0 | 5 组子基准，各 5 次 |

另在同一导出树运行 `go test -count=20 -run '^TestMultiBackend(DiscoveryRace|SelectionCAS|LateEvents|NoReplay)' ./internal/daemon/... -timeout=600s` 与 `go test -run '^$' -bench '^BenchmarkMultiBackend' -benchmem -count=5 ./internal/daemon/...`，均退出 0 但 **没有匹配项**；不是多后端验收通过。

## 样例与指标

LargeHistory：800 条线性用户消息，每条将 24 字节字符串重复 512 次，JSONL 约 14.8 MB。SnapshotPreparationCache：300 条 assistant 历史消息，每条含 2048 份 history content 文本。PreparedSnapshotCommit：将 preparedHistory 样例的 answer 扩到 1 MiB，仅测已准备快照提交。以下数据用于记录原始环境；同时段有其他工作进行，最终回归阈值须在机器空闲时同机复核。

| 基准（各列中位数） | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| BenchmarkPreparedSnapshotCommit-16 | 5728 | 3866 | 13 |
| BenchmarkPrepareFileLargeHistory/envelope-16 | 338781070 | 217078338 | 37851 |
| BenchmarkPrepareFileLargeHistory/native-16 | 239685323 | 114971528 | 37827 |
| BenchmarkSnapshotPreparationCache/cached=false-16 | 97339016 | 49009525 | 10339 |
| BenchmarkSnapshotPreparationCache/cached=true-16 | 2556899 | 1059576 | 373 |

原始测量：

```text
goos: linux
goarch: amd64
pkg: github.com/yaocccc/mogu/internal/daemon/session
cpu: Intel(R) Core(TM) Ultra X7 358H
BenchmarkPreparedSnapshotCommit-16      	       3	      3850 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-16      	       3	      6808 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-16      	       3	      5728 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-16      	       3	     10736 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPreparedSnapshotCommit-16      	       3	      4009 ns/op	    3866 B/op	      13 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-16         	       3	 338781070 ns/op	  43.73 MB/s	217177637 B/op	   37875 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-16         	       3	 354988698 ns/op	  41.74 MB/s	203103669 B/op	   37844 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-16         	       3	 354659375 ns/op	  41.77 MB/s	217010234 B/op	   37835 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-16         	       3	 335248020 ns/op	  44.19 MB/s	217078338 B/op	   37851 allocs/op
BenchmarkPrepareFileLargeHistory/envelope-16         	       3	 330405651 ns/op	  44.84 MB/s	217078392 B/op	   37853 allocs/op
BenchmarkPrepareFileLargeHistory/native-16           	       3	 239685323 ns/op	  61.81 MB/s	115040701 B/op	   37838 allocs/op
BenchmarkPrepareFileLargeHistory/native-16           	       3	 251758404 ns/op	  58.85 MB/s	114971229 B/op	   37823 allocs/op
BenchmarkPrepareFileLargeHistory/native-16           	       3	 238995728 ns/op	  61.99 MB/s	114968901 B/op	   37821 allocs/op
BenchmarkPrepareFileLargeHistory/native-16           	       3	 223620163 ns/op	  66.25 MB/s	114971528 B/op	   37827 allocs/op
BenchmarkPrepareFileLargeHistory/native-16           	       3	 242961742 ns/op	  60.98 MB/s	115006253 B/op	   37834 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-16    	       3	  97404032 ns/op	 101.34 MB/s	49064149 B/op	   10342 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-16    	       3	  96954916 ns/op	 101.81 MB/s	48981845 B/op	   10334 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-16    	       3	  96605225 ns/op	 102.18 MB/s	49009525 B/op	   10339 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-16    	       3	  97658280 ns/op	 101.08 MB/s	49037072 B/op	   10343 allocs/op
BenchmarkSnapshotPreparationCache/cached=false-16    	       3	  97339016 ns/op	 101.41 MB/s	48981984 B/op	   10336 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-16     	       3	   2586452 ns/op	3816.42 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-16     	       3	   2489777 ns/op	3964.61 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-16     	       3	   2559855 ns/op	3856.07 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-16     	       3	   2553525 ns/op	3865.63 MB/s	 1059576 B/op	     373 allocs/op
BenchmarkSnapshotPreparationCache/cached=true-16     	       3	   2556899 ns/op	3860.53 MB/s	 1059576 B/op	     373 allocs/op
PASS
ok  	github.com/yaocccc/mogu/internal/daemon/session	16.442s
```

## 测试输出

普通：

```text
ok  	github.com/yaocccc/mogu/cmd/mogu	0.025s
ok  	github.com/yaocccc/mogu/cmd/mogud	0.473s
?   	github.com/yaocccc/mogu/examples/minimal-client	[no test files]
ok  	github.com/yaocccc/mogu/internal/archtest	0.190s
ok  	github.com/yaocccc/mogu/internal/client	0.134s
ok  	github.com/yaocccc/mogu/internal/daemon	21.158s
?   	github.com/yaocccc/mogu/internal/daemon/extensionapi	[no test files]
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/codexfast	0.005s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/protocol	0.007s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/sessionview	0.005s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/solpi	0.004s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/web	0.005s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/worker	0.007s
ok  	github.com/yaocccc/mogu/internal/daemon/quota/claude	0.009s
ok  	github.com/yaocccc/mogu/internal/daemon/quota/codex	0.038s
ok  	github.com/yaocccc/mogu/internal/daemon/runtime	11.262s
ok  	github.com/yaocccc/mogu/internal/daemon/session	0.523s
ok  	github.com/yaocccc/mogu/internal/endpoint	0.002s
ok  	github.com/yaocccc/mogu/internal/proto	0.001s
ok  	github.com/yaocccc/mogu/internal/tui	12.145s
ok  	github.com/yaocccc/mogu/internal/tui/config	0.013s
?   	github.com/yaocccc/mogu/internal/tui/extensionapi	[no test files]
?   	github.com/yaocccc/mogu/internal/tui/i18n	[no test files]
ok  	github.com/yaocccc/mogu/internal/tui/input	0.938s
ok  	github.com/yaocccc/mogu/internal/tui/render	2.498s
ok  	github.com/yaocccc/mogu/internal/tui/render/frame	0.014s
?   	github.com/yaocccc/mogu/internal/tui/render/tooldata	[no test files]
ok  	github.com/yaocccc/mogu/internal/tui/render/tooldetail	0.004s
ok  	github.com/yaocccc/mogu/internal/tui/toolviews	0.023s
ok  	github.com/yaocccc/mogu/internal/tui/toolviews/cards	0.021s
ok  	github.com/yaocccc/mogu/internal/tui/toolviews/detail	0.033s
ok  	github.com/yaocccc/mogu/internal/view	0.001s
?   	github.com/yaocccc/mogu/tests/ptyshot	[no test files]
```

race：

```text
ok  	github.com/yaocccc/mogu/cmd/mogu	0.124s
ok  	github.com/yaocccc/mogu/cmd/mogud	0.489s
?   	github.com/yaocccc/mogu/examples/minimal-client	[no test files]
ok  	github.com/yaocccc/mogu/internal/archtest	0.134s
ok  	github.com/yaocccc/mogu/internal/client	0.194s
ok  	github.com/yaocccc/mogu/internal/daemon	22.839s
?   	github.com/yaocccc/mogu/internal/daemon/extensionapi	[no test files]
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/codexfast	0.015s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/protocol	0.020s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/sessionview	0.023s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/solpi	0.030s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/web	0.009s
ok  	github.com/yaocccc/mogu/internal/daemon/extensions/worker	0.037s
ok  	github.com/yaocccc/mogu/internal/daemon/quota/claude	0.020s
ok  	github.com/yaocccc/mogu/internal/daemon/quota/codex	0.069s
ok  	github.com/yaocccc/mogu/internal/daemon/runtime	21.229s
ok  	github.com/yaocccc/mogu/internal/daemon/session	3.084s
ok  	github.com/yaocccc/mogu/internal/endpoint	0.022s
ok  	github.com/yaocccc/mogu/internal/proto	0.013s
ok  	github.com/yaocccc/mogu/internal/tui	38.962s
ok  	github.com/yaocccc/mogu/internal/tui/config	0.058s
?   	github.com/yaocccc/mogu/internal/tui/extensionapi	[no test files]
?   	github.com/yaocccc/mogu/internal/tui/i18n	[no test files]
ok  	github.com/yaocccc/mogu/internal/tui/input	4.390s
ok  	github.com/yaocccc/mogu/internal/tui/render	14.231s
ok  	github.com/yaocccc/mogu/internal/tui/render/frame	0.117s
?   	github.com/yaocccc/mogu/internal/tui/render/tooldata	[no test files]
ok  	github.com/yaocccc/mogu/internal/tui/render/tooldetail	0.025s
ok  	github.com/yaocccc/mogu/internal/tui/toolviews	0.138s
ok  	github.com/yaocccc/mogu/internal/tui/toolviews/cards	0.172s
ok  	github.com/yaocccc/mogu/internal/tui/toolviews/detail	0.250s
ok  	github.com/yaocccc/mogu/internal/view	0.007s
?   	github.com/yaocccc/mogu/tests/ptyshot	[no test files]
```
