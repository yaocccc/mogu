# P1：组合根与 Go 回归

`daemon.New` 将 `Config.Backends` 原样用作 `Server.backends`；nil 时按 `Config.Pi` → `PI_BIN` → `pi` 装配唯一 Pi 实例，并沿用 `AgentDir`、`PiArgs`。装配不启动进程或扫描历史。找不到可执行文件时仍能启动 daemon 和预览本地模型，但注册表不提供该实例的 writer。这里的 Ready 仅表示找到了可执行文件，不代表已验证登录或模型服务。现有 `models.preview` 仍返回完整的 Pi 模型、范围、当前值和思考档位；没有用精简的 `driver.Model` 替换它。

## 检查与证据

linux/amd64，Go 1.26.1，基线 `275d66936d6c9061dadbad20cabef32764d1cc14` 加当前工作树（含并行修改）。将 `git ls-files -co --exclude-standard` 的文件快照复制到 `/tmp/mogu-p1-checks.bPRNnX/src`，未在原树写构建产物。从 `env -i` 启动同一 bash，仅传入 PATH、临时 HOME 与 Go 两个缓存；在快照中 `. tests/e2e-env.sh` 后设置 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`。测试使用临时 HOME、Agent/XDG/state 目录、fake RPC，不依赖真实 Pi、登录或模型服务。

| 命令 | 结果 |
|---|---|
| `git diff --check`（原工作树）、`test -z "$(gofmt -l .)"`（快照） | 退出 0 |
| `make build`、`go build ./...` | 均退出 0，仅在副本生成 bin |
| `go vet ./...` | 退出 0 |
| `go test -count=1 ./...` | 退出 0，32 个有测试的包通过 |
| `GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s` | 退出 0，同 32 个包，无 race 报告 |

以下另以 `go test -count=1 -v -run '<精确名称的联合表达式>' ./internal/archtest ./internal/daemon` 实际匹配，均为 PASS（不是 no tests 或 SKIP）：

- `TestMultiBackendServerRegistry`：默认 Pi 从本地模型目录预览，没有创建 sessions 目录；配置不可执行时拒绝 writer；注入 Fake 注册表没有附加默认 Pi，所有原生计数保持零。
- `TestDependencyDirection`、`TestMultiBackendNeutralWire`、`TestMultiBackendBoundaryGuard`：检查模块实际生产依赖闭包，以及中立包内原生 `"type"` map 信封的构造/写入；负例验证间接导入、字面量与赋值。`catalog` 出现后自动纳入，无需预建空包。协议与客户端不能拉入 daemon 或所选 SQLite 驱动。
- `TestModelsPreviewWithoutPi`、`TestStreamSharedSnapshotAndDialog`、`TestColdOpenLockMutationAndMethods`、`TestReleaseRequiresValidIdleCertificate`、`TestPipelinedCommandsReachPiInOrder`、`TestInterruptedPromptNotRetried`、`TestMalformedCatalogKeepsWriter`、`TestEventFloodDoesNotStallStartOrRefresh`。

本机复核日志在 `/tmp/mogu-p1-checks.bPRNnX/{make,build,vet,test,race,focus}.log`，不作为运行依赖。

## 尚存的耦合

- `handle.go` 的旧 actor 仍拥有 `session.State`、`*runtime.Client` 和 Pi event batch；`live.go:ensureLive` 经 `pirpc.Start` 走旧启动、身份和刷新流程，而不是从注册表取得中立 Binding。`files.go` 按 file 归并旧句柄，lease 清理也仍依赖 `runtime.SessionLease`。
- Fast、Worker、空闲证书、Pi 扩展 UI 和文件快照仍作用于旧路径。注入 registry 不是关闭旧 Pi 协议的安全开关，也不使非 Pi 实例可通过现有客户端发送。本次不向客户端宣告新能力。
- 本次只验证 Go 组合根、边界和既有行为；Web/PTY、真实 CLI/模型调用、跨后端切换与 P7 性能验收不在本次验证范围。
