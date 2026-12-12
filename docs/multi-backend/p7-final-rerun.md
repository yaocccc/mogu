# P7 · settlement / edges 后的最终门禁复跑

**结果：最终一轮要求的命令均退出 0。首轮 Go 有失败，不是每轮全绿。** 其中一项是运行环境改变了测试文件的权限，一项 Codex stdio 测试偶发失败仍未归因。未改生产代码、夹具或断言。

验证对象：`main@3c1007f6909d1282aabcb80583b850d4bcc48abf` **加当前共享工作树**。为避免 `make build`、`npm ci`、`npm run build` 覆盖共享文件，在私有临时目录建立带相同 Git 历史的独立副本，用实际工作树覆盖所有已跟踪及未忽略的新文件，保留权限与删除状态。共 1,059 个文件，结束时复核源文件路径、权限与内容的汇总指纹未变。每个测试 shell 先加载 `tests/e2e-env.sh` 并核对沙箱 HOME/CODEX_HOME。Go 1.26.1、Node 22.19.0、npm 10.9.3；依赖缓存离线使用。实际程序只与沙箱 daemon、测试原生进程交互，无真实模型或个人会话。

**本次日志目录：** `/tmp/mogu-e2e.L3QdaF/log/`（私有，临时文件不是仓库依赖）。`go.tsv`、`recheck.tsv`、`final-go.tsv`、`web.tsv` 分别保留首轮、诊断、最终整轮 Go 和 Web/旅程/回滚各命令退出码。未因前一个命令失败停止收集后续结果。

## §7.1 Go

最终在同一隔离 shell 依次执行下表，测试进程使用 `umask 022`，沙箱及日志父目录仍是 0700。

| 命令 | 最终退出码 | 实际观察 |
|---|---:|---|
| `git diff --check`；`test -z "$(gofmt -l .)"` | 0、0 | 共享树和副本的 diff 检查无报错；副本 `gofmt -l .` 无输出。 |
| `make build`；`go build ./...`；`go vet ./...` | 0、0、0 | 构建和静态检查通过。 |
| `go test -count=1 ./...` | 0 | 38 个测试包通过。独立同源码 `-json -count=1` 复跑：1,106 个顶层、620 个子测试通过，0 个测试跳过；另有 8 个包无测试文件。 |
| `GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s` | 0 | 38 个测试包通过；最终一轮未报告数据竞争。 |
| `go test ./internal/daemon/session -run '^$' -bench 'Benchmark(PrepareFileLargeHistory\|SnapshotPreparationCache\|PreparedSnapshotCommit)$' -benchmem -benchtime=3x -count=5` | 0 | `PrepareFileLargeHistory` 两项、`SnapshotPreparationCache` 两项、`PreparedSnapshotCommit` 一项，每项五个样本。 |
| `go test -count=20 -run '^TestMultiBackend(DiscoveryRace\|SelectionCAS\|LateEvents\|NoReplay)' ./internal/daemon/... -timeout=600s` | 0 | `TestMultiBackendDiscoveryRace`、`TestMultiBackendSelectionCAS`、`TestMultiBackendLateEventsReusedWriter`、`TestMultiBackendNoReplayFanout` 各通过 20 次，独立 JSON 复跑计数为 80。 |
| `go test -run '^$' -bench '^BenchmarkMultiBackend' -benchmem -count=5 ./internal/daemon/...` | 0 | 6 个测点各 5 个样本，共 30 个。这里验证能运行并实际取样，不据此重新判定性能阈值；串行阈值见 [性能报告](p7-performance.md)。 |

**新用例确实执行，而不只是包通过。** 在 `go-json-022.log` 中以下各有一个顶层 `pass`（下列名称统一加 `TestMultiBackend` 前缀）：

- settlement：`SettlementProjectionBarrier`、`SubmittedAfterCompleted`。
- queue / discovery edges：`QueueRoundTripOldFork`、`QueueStopEdges`、`DiscoveryWorktreesWire`、`DiscoveryAuthLossWire`。
- 客户端 / 富历史轨迹：`ClientTrace`、`RecordedClientTrace`、`RichJourneyTrace`、`TUIClientTrace`。

**保留的失败与重跑：**

1. 首轮普通、race 及 JSON 复跑分别退出 1。`TestDevicesFileFailsClosed` 在 `pairing_test.go:513` 报 `state public: daemon started`。首轮给测试进程继承了 `umask 077`，把测试特意用 `os.WriteFile(..., 0644)` 创建的公开文件实际创建成 0600，破坏了负例前提。保持父目录私有、只恢复正常测试 umask 后，此用例单测 `-count=3` 和全量普通/race 均通过。没有更改权限校验或断言。
2. 首轮 race 还在 `TestThreadPagesAndFilters` 的 `fixture_test.go:72` 观察到一次 `thread/start: written=true`、`invalid codex app-server frame`，没有数据竞争检测器报告。定向 `go test -race -v -count=20 -run '^TestThreadPagesAndFilters$' ./internal/daemon/backend/codex/rpc` 通过 20 次；此后两轮全量 race 均通过。根因未证实，不能归于 umask，也不能把重跑通过当作已修复。原记录在 `go-race.log`，定向重跑在 `rpc-20.log`。

## §7.2 Web、双端和回滚

Web 五项在同一隔离的副本 `web/` 下执行。`npm ci` 使用私有离线缓存、启用生命周期脚本，不使用 `--ignore-scripts`。真实浏览器使用 `/usr/bin/google-chrome-stable`。

| 命令 | 退出码 | 实际观察 |
|---|---:|---|
| `npm ci` | 0 | 安装 165 包；`abbrev`、`nopt` 报 Node 引擎范围警告，未阻断安装。 |
| `npm test` | 0 | 48 文件、376 项通过，包括 Web 同轨迹回放。 |
| `npm run typecheck`；`npm run build` | 0、0 | 类型检查及生产构建通过。 |
| `npm run e2e` | 0 | Chromium：原套件 45 个顶层 + 1 个嵌套，另有 4 个多后端测试；共 50 项，失败/跳过均为 0。截图：`/tmp/mogu-e2e.KncaWA/shots`、`/tmp/mogu-e2e.1M04ys/shots`。 |
| `bash tests/multi-backend-e2e.sh` | 0 | PTY + Chromium 双向各 10+5+3（每方向 1 轮导入、17 次提交）；另有一次 Codex 草稿首发。Pi 原生写入/接受各 17 次，Codex 写入/ACK/原生副作用各 18 次。重启恢复两个 18 轮历史，未增加 writer 或发送数。隐私探针检查 13 张逻辑表、848 个值及 1 个索引文件。脱敏证据：`/tmp/mogu-e2e.hDMvha/p7-evidence.json`。 |
| `bash tests/multi-backend/rollback.sh` | 0 | 沙箱 `/tmp/mogu-e2e.cpTSoC`：禁用 Codex 后两逻辑 ID 保留，缺段可见，两条 Pi 文件别名均不能绕过；旧版只读纯 Pi 副本；恢复后两段旅程均可冷读，原生 writer/发送计数未变。 |

本次只复验当前工作树的发布命令和模拟原生端的可观察效果。不以这些数据宣称生产账号可用、真实模型推理成功、任意外部工具 exactly-once，或 stdio 偶发错误已排除。
