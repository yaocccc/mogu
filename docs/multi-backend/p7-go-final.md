# P7 · §7.1 Go 最终检查

**通过。** 在 Linux/amd64、Go 1.26.1 上，同一隔离 shell 完成 §7.1 全部命令。全量普通测试和 race 均通过 38 个有测试的包，另有 8 个包没有测试文件。没有为通过检查而改代码、测试、超时或构建配置。

**被测代码：** `3c1007f6909d1282aabcb80583b850d4bcc48abf` 加当时的工作树，并非仅测 HEAD。为避免 `make build` 覆盖共享 `bin/`，取 `git ls-files -co --exclude-standard` 中实际存在的普通文件（含未跟踪实现，排除已删除文件），保留执行位，复制 1,040 个文件到 `/tmp/mogu-e2e.432BKD/src`；未复制 `.git` 或任何忽略的构建产物。`git diff --check` 在原工作树执行，其余命令在该快照根目录执行。运行后的逐文件 SHA-256 复核未发现被测源文件与工作树有差异。

**隔离：** 先 `. tests/e2e-env.sh`，断言 `HOME` 匹配 `/tmp/mogu-e2e.*/home`，检查 `CODEX_HOME`、`MOGU_STATE_DIR` 和 `PI_BIN`。沿用脚本创建的 Agent 和 XDG 目录及 Go 缓存，使用快照中的 `tests/fake_rpc.py`；设置 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOMAXPROCS=4 TMPDIR="$MOGU_E2E/tmp"`。未使用真实账号或模型。

## 同一 shell 的逐项结果

原始日志目录：`/tmp/mogu-e2e.432BKD/log/`。`results.tsv` 为逐条退出码和耗时；`source.sha256` 为源文件清单。命令各自执行并记录退出码，不因空输出判成功。

| 命令 | 退出码 | 实际结果 / 日志 |
|---|---:|---|
| `git diff --check` | 0 | `diff.log`，无空白错误 |
| `test -z "$(gofmt -l .)"` | 0 | `gofmt.paths` 为空；先检查 gofmt 本身也成功退出 |
| `make build` | 0 | `make.log`，在快照 `bin/` 构建两个程序 |
| `go build ./...` | 0 | `build.log` |
| `go vet ./...` | 0 | `vet.log` |
| `go test -count=1 ./...` | 0 | `test.log`，38 包通过；35 s |
| `GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s` | 0 | `race.log`，38 包通过，未报告数据竞争；57 s |
| `go test ./internal/daemon/session -run '^$' -bench 'Benchmark(PrepareFileLargeHistory\|SnapshotPreparationCache\|PreparedSnapshotCommit)$' -benchmem -benchtime=3x -count=5` | 0 | `oldbench.log`，三组、五测点，各五条样本（表格中的 `\|` 表示正则交替） |
| `go test -count=20 -run '^TestMultiBackend(DiscoveryRace\|SelectionCAS\|LateEvents\|NoReplay)' ./internal/daemon/... -timeout=600s` | 0 | `focus.log`，daemon、catalog、execution 三个包确有匹配测试 |
| `go test -run '^$' -bench '^BenchmarkMultiBackend' -benchmem -count=5 ./internal/daemon/...` | 0 | `newbench.log`，六测点、各五条样本，均有 ns/op、B/op、allocs/op |

## 非空匹配与复跑证据

- 用 `go test -list` 核对发现，再用新隔离 shell 对**同一快照**按原参数加 `-json` 复跑全量普通测试和 `-count=20` 定向检查（均退出 0）。`/tmp/mogu-e2e.1P9prn/test.jsonl` 记录 1,096 个顶层测试和 609 个子测试通过，零 skip、零 fail。
- `/tmp/mogu-e2e.1P9prn/focus.jsonl` 中 `TestMultiBackendDiscoveryRace`、`TestMultiBackendSelectionCAS`、`TestMultiBackendLateEventsReusedWriter`、`TestMultiBackendNoReplayFanout` 各有 **20 次 pass**。没有用其他包的 `no tests to run` 作验收证据。
- 原 benchmark 测点是 `PreparedSnapshotCommit`、`PrepareFileLargeHistory/{envelope,native}` 和 `SnapshotPreparationCache/{cached=false,cached=true}`。新增测点是 `MultiBackendColdOpenPi`、`MultiBackendColdOpenMixed`、`MultiBackendSwitch30`、`MultiBackendSubscribedList3000` 以及 `MultiBackendCatalog3000/{stable-list,shared-refresh}`。

本批跑 benchmark 只证明 §7.1 的正式命令可执行且采样完整。Web 检查另行并行执行，本批计时不用于回退判定；P0 对照、交换次序复测、体积变化和阈值结论见独立串行的 [p7-performance.md](p7-performance.md)。本记录不代替浏览器、PTY 或真实 CLI 的验收。
