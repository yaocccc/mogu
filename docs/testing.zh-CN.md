# 测试与验证

[English](testing.md) · [文档导航](../README.zh-CN.md#文档) · [贡献指南](../CONTRIBUTING.zh-CN.md) · [架构设计](architecture.zh-CN.md) · [Web 开发](../web/README.md#开发与验证)

本文是 Mogu 沙箱测试、按改动精准验证、Make 入口、CPU 预算、CI 复现、Web/E2E、PTY/多后端集成检查与基准测试的实用参考。除另有说明外，均在仓库根目录执行。

## 沙箱隔离

严禁调用真实模型、读取个人凭据或会话、访问真实额度接口，或干扰本机正在运行的 daemon。务必隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME`。

- **沙箱脚本（[`tests/e2e-env.sh`](../tests/e2e-env.sh)）：** 必须在独立的 Bash 中 `source`（同一 shell 中重复加载会失败）。它会清空调用方导出的环境变量，同时保留 Go 构建缓存（`GOCACHE`、`GOMODCACHE`）和浏览器/沙箱变量（`MOGU_KEEP_E2E`、`MOGU_CHROMIUM`、`MOGU_BROWSER_WS`、`PLAYWRIGHT_BROWSERS_PATH`、`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`）。脚本创建私有 `/tmp/mogu-e2e.*` 根目录（`MOGU_E2E`），隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME`、`CLAUDE_CONFIG_DIR` 和 XDG 目录，并将 `PI_BIN` 指向 `tests/fake_rpc.py`。除非夹具主动创建，否则不创建 `CODEX_HOME`，防止纯 Pi 测试误发现本机 Codex。
- **沙箱 daemon 启停：** `mogu_daemon_start` 启动沙箱副本 `mogud` 监听 `127.0.0.1:0` 且固定附带 `--no-plan-usage`（不透传任意参数）。`mogu_daemon_stop` 调用 [`tests/e2e-stop.py`](../tests/e2e-stop.py)，通过 Linux `pidfd` 以及 `/proc/<pid>/exe`、`/proc/<pid>/cwd` 和 `PPid` 核验进程身份，避免 PID 复用误杀其他 daemon。
- **失败留证与退出钩子：** 成功时沙箱自动清理；失败时退出钩子会删去二进制、缓存和状态目录，仅保留顶层日志（`*.log`、`*.err`、`*.out`）、PTY 文本（`*.txt`）、`wire.jsonl` 和 `shots/`。在加载脚本或运行命令前设置 `MOGU_KEEP_E2E=1` 可在成功时也保留完整沙箱。不要覆盖 `EXIT` 钩子（启动额外子进程时改写 `mogu_e2e_stop`），也不要停止或重启非本次测试启动的 daemon。

| 假后端 | 用途 |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | 确定性 Pi JSONL RPC 夹具（不调用 Pi、模型或工具） |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | 离线 Codex App Server JSONL 对端（拒绝在 `/tmp/mogu-e2e.*` 之外运行） |
| [`tests/fake_agy_acp.py`](../tests/fake_agy_acp.py) | 离线 Antigravity CLI（`agy models` 与 `agy acp` JSON-RPC 2.0）夹具，在隔离存储根下写入真实 SQLite + Protobuf 会话文件 |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | 最小空白 Pi RPC 夹具（收到提示前只写会话头与设置；拒绝未知模型） |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | 进程内假后端驱动，用于单测与执行层测试（可控 ID、能力声明、空闲核验错误注入） |

## 验证策略

Mogu 采用「改动了什么，就验证什么」的统一策略，取消人工逐级扩大范围与重复验证。已通过且没有相关变化的检查不重复执行；保留首次失败证据，断言可观察结果与投递副作用（请求顺序、次数、回执与写入），禁止通过削弱断言或盲目重试掩盖问题。

| 场景 | 执行命令 | 覆盖范围与触发规则 |
| --- | --- | --- |
| 日常开发与 PR | `make test`（多笔提交用 `make test BASE=main`） | 由 [`tests/test-changed.sh`](../tests/test-changed.sh) 调用 [`tests/test-plan.py`](../tests/test-plan.py)（使用 `--format shell`，同时支持 `--format text`、`json`、`github-output`）分析 Git Diff（含新增、删除、重命名与未跟踪文件）自动决定：文档改动跑 `tests/check-docs.py`；测试设施改动跑 `tests/test-infra.sh`；Go 改动先跑本地 `gofmt -l`，再由零外部依赖的 AST 分析器 [`tests/internal/goimpact`](../tests/internal/goimpact/main.go) 做声明级/包级聚焦、导出符号反向依赖裁剪、精确 `internal/archtest` 触发与按包 `-race`（安全纯包复用原生 Go 缓存，`NOCACHE=1` 可绕过）；Web 通过 [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) 单次启动合并 `--related` 与 `--extra` 静态守卫并执行增量 `npm run typecheck`；仅并发运行受影响的 `e2e/*.spec.mjs`。无法确定影响范围时保守扩大至全量。 |
| 预览测试计划 | `make test PLAN=1`（可配 `BASE=main`） | 仅打印测试计划、所选检查与原因，不执行任何测试。 |
| 定向调试 | `make test PKG=... [RUN=...] [RACE=1]` | 直接调用 [`tests/go-test.sh`](../tests/go-test.sh) 在隔离沙箱中运行指定 Go 包或用例（通配符自动展开，不绕过分片）；Web 可直接在 `web/` 跑单文件 Vitest 或 `e2e/*.spec.mjs`。 |
| 全量验证兜底 | `make verify` | 在 `MOGU_CPU_PROFILE=verify` 预算下执行 [`tests/verify.py`](../tests/verify.py) 三阶段零超订流水线：Stage 1 并行快门禁与单次共享构建（`gofmt -l .`、`tests/check-docs.py`、`go vet ./...`、并行构建 `mogud`/`mogu`/`probe` → `tests/test-infra.sh` 与 `tests/first-run.sh`、Web 单测/类型检查及并行生产包与 `rpcDist`）；Stage 2 独占预算运行全量 Go `-race`（`MOGU_GO_VET=off`）；Stage 3 独占预算复用预构建产物与共享 Chromium 池运行全量 `MOGU_E2E_SHOTS=0 npm run e2e`。用于测试基础设施改动、发布前、主分支 `push` 与每日定时 CI，提交普通 PR 不强制本地执行。 |
| 压力与复跑 | `make test-stress` | 执行 [`tests/test-stress.sh`](../tests/test-stress.sh)（开启 `MOGU_STRESS=1` 运行 Go 大突发/超大扫描/高密度布局 `-race` 用例及重型 Web E2E），或 `make test-stress PKG=... RUN=... REPEAT=10` 定向高频 `-race` 复跑。 |

- **智能选择与保守兜底：**
  - **Go AST 影响分析与依赖裁剪（[`tests/internal/goimpact`](../tests/internal/goimpact/main.go)）：** 仅使用 Go 标准库实现，按源码与工具链哈希原子缓存至 `GOCACHE/mogu-tools/`（工具链不可用时回退至保守的 `go list` 包级扩展）。对比 Git 变更前后的声明 AST：纯注释/格式修改判定为语义空操作（仍做本地 `gofmt -l`）；修改 `*_test.go` 或生产 `.go` 时，通过包内调用与引用图将测试聚焦到可达顶层用例（涵盖 `handle.go` 的 RPC 方法 `switch` 分发拆分，仅对大包且聚焦比例足够低时启用，否则跑整包）。跨包传播时按导出符号与方法级反向依赖裁剪未受影响下游，遵循「传递生产 `.Imports` + 严格 1 跳 `TestImports`/`XTestImports`」语义；同时从 `internal/daemon/backend/<kind>.go` 自动发现后端标识，修改某后端子目录时仅把下游中立包（`internal/daemon`、`cmd/mogud`）聚焦到对应后端及注册/多后端用例。包删除或共享测试设施变动时保守扩大至 `./...`。
  - **精确 `internal/archtest` 触发：** 仅在改动 `go.mod`、`internal/archtest/`、`internal/daemon/backend/*.go` 工厂文件、增删/重命名生产 `.go` 或改动生产 `import`/构建标签时运行全套 `internal/archtest`；改动 `backend/` 之外且 `import` 未变的生产代码或测试 `import` 时聚焦至 `TestBackendBoundaries`（改动 `driver`/`execution`/`catalog` 时附加 `TestMultiBackendNeutralWire`）；`backend/<kind>/` 内不改 `import` 的修改与纯语义空操作直接跳过。
  - **按包 `-race` 判定与纯包缓存：** 按并发/生命周期核心包（`execution`、`session`、`catalog`、`handoff`、`mcp`、`driver`、`plugin`、`quota`、`pi/runtime`、`codex/rpc`、`stdiorpc`、`agy`、`agy/store`、`client`、`secure`）、`internal/daemon`/`backend/pi`/`backend/codex` 会话生命周期文件或 AST 并发原语（`sync.*`、`sync/atomic`、`go` 协程、`make(chan`、`.wg.Go(`、`.ops.Go(`、`.Lock(`）**按包**决定 `-race`，不再牵连纯渲染/解析/配置包；可用 `RACE=1` 或 `RACE=0` 显式覆盖。经核验无外部状态依赖的纯 Go 包（`PURE_CACHEABLE_GO_PKGS`）在非 `-race` 的整包增量 `make test` 中允许开启 `MOGU_TEST_CACHE=1` 复用原生 Go 测试缓存（`-race`、`make verify`、通配符与显式 `PKG`/`RUN` 始终强制 `-count=1`），传入 `NOCACHE=1` 可随时禁用缓存。
  - **Web 增量与跨模块映射：** Web 源码走 [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) 单次启动合并 `--related` 相关单测与 `--extra` 静态守卫（`--related` 无匹配时保守回退全量 `npm test`）；`web/tests/backend-boundary.test.ts` 通过 `MOGU_BOUNDARY_FILES` 仅扫描改动的 Web 生产文件（改 `backend/*.go`、Web 配置、删除文件或改守卫测试本身时自动全量扫描）；`themes.test.ts` 仅在改动 `web/src/styles/` 或改动文件包含 `var(--mg-` 时触发；[`web/tsconfig.json`](../web/tsconfig.json) 开启 `incremental` 与 `tsBuildInfoFile` 加速 `npm run typecheck`。E2E 映射按子功能精细匹配（例如 `FilePreview.vue` / `filePreview.ts` → `e2e/file-preview.spec.mjs`，原思考过程用例已并入 `e2e/transcript.spec.mjs`）；改 `internal/proto`、`internal/view`、`internal/daemon/backend/*.go`、`examples/plugins/*.lua` 或共享夹具时自动联动文档、契约/边界守卫与受影响 E2E。删除或重命名文件同时按旧路径与新路径保守评估。

### AI Agent 日常测试执行规范

AI Agent（含多 agent 协作）日常开发与验收遵循以下 8 条约束，保持高信噪比与可复现负载：

1. **默认最小充分范围：** 优先使用 `make test`（先用 `make test PLAN=1` 确认选择范围）或定向 `make test PKG=... RUN=...` / 单文件 Web 测试，不盲目扩大验证面。
2. **不重复已通过检查：** 已通过且后续改动未影响的检查直接沿用结果，不反复重跑。
3. **不逐次强制全量回归：** 每次小改、每个子任务或每笔提交不要求运行 `make verify`。
4. **按风险分级选测：** 结合改动风险选择单测、集成测试、`-race` 与浏览器 E2E（默认信任 `make test` 的按包 `-race` 与受影响 E2E 选择，必要时以 `RACE=1` 或 `E2E=0` 调整）。
5. **多 agent 避免并发重型验证：** 多个并行 agent 不同时触发重复的全量 `make verify`、全量 Go `-race` 或大范围 E2E，避免争抢本机 CPU 预算并引发虚假超时/帧率抖动。
6. **主 agent 统一里程碑全量回归：** 必要的全量 `make verify` 由负责汇总与协调的主 agent 在合适里程碑（多分支合入后、测试设施修改后、发布前）统一执行一次。
7. **优先扩展既有测试：** 新增测试前先检查是否已有等价覆盖，优先在现有测试文件或表驱动用例中补充断言，避免重复建文件与夹具。
8. **拒绝低价值测试堆积：** 不为显而易见的样板、常量转发或琐碎实现编写无回归价值的测试，专注可观察契约、边界条件与真实故障回归。

## Make 入口与 CPU 预算

| 入口 | 说明 |
| --- | --- |
| `make dev` | 在临时沙箱中构建 `mogu` 与 `mogud`，用假后端 Pi 启动回环 daemon（终端下打开 TUI；非交互时执行 `mogud doctor` 和 `mogu --check`） |
| `make test` | 默认执行 [`tests/test-changed.sh`](../tests/test-changed.sh) 按改动智能验证（支持 `PLAN=1`、`BASE`、`RACE`、`E2E`、`JOBS`、`NOCACHE=1`）；指定 `PKG` 或 `RUN` 时直接通过 [`tests/go-test.sh`](../tests/go-test.sh) 跑定向 Go 测试 |
| `make verify` | 在 `MOGU_CPU_PROFILE=verify` 下执行 [`tests/verify.py`](../tests/verify.py) 三阶段全量门禁，清除并忽略 `PKG`、`RUN`、`JOBS`、`RACE`、`BASE`、`E2E`、`PLAN`、`NOCACHE`、`MOGU_E2E_JOBS`、`MOGU_TEST_CACHE`、`MOGU_GO_VET`、`MOGU_PREBUILT_*` 与 `MOGU_VITE_CACHE_DIR` |
| `make test-stress` | 执行 [`tests/test-stress.sh`](../tests/test-stress.sh)（`MOGU_STRESS=1`），或设 `REPEAT` 对指定范围做 `-race -count=REPEAT` 复跑 |

| 变量 | 作用 |
| --- | --- |
| `PLAN` | 设为 `PLAN=1` 时预览 `make test` 的测试计划与选择原因，不执行测试 |
| `BASE` | `make test` 的 `git merge-base` 基线（默认 `HEAD`，多笔提交分支用 `BASE=main`） |
| `PKG` | 定向 Go 包模式（如 `./internal/daemon`、`./internal/tui/...`、`./...`） |
| `RUN` | 定向 Go `-run` 测试名正则筛选 |
| `RACE` | `1` 强制开启 `-race`，`0` 强制关闭；留空时由 `make test` 按包自动判定并发/生命周期改动 |
| `E2E` | `0` 跳过受影响的浏览器 E2E，`1` 或留空（默认）按计划自动执行受影响的 `e2e/*.spec.mjs` |
| `NOCACHE` | 设为 `NOCACHE=1` 时禁用 `make test` 的安全纯包 Go 测试缓存，强制 `-count=1` |
| `REPEAT` | `test-stress` 定向 `-race` 复跑的正整数 `-count=N` 次数 |
| `JOBS` | `go-test.sh` 的 `1..32` 分片并发度；`JOBS=1` 关闭分片 |
| `MOGU_CPU_PROFILE` | `local-cpu.sh` 预算档位：`default`/留空取 `ceil(available/2)`（日常开发），`verify` 取 `floor(3 * available / 4)`（`>2` 核时，由 `make verify` 自动设置）；显式 `MOGU_CPUS` 始终优先 |
| `MOGU_CPUS` | `local-cpu.sh` 的逻辑 CPU 上限（正整数或 `all`，覆盖 `MOGU_CPU_PROFILE`） |
| `MOGU_GO_VET` | 设为 `MOGU_GO_VET=off` 时向 `go test` 传 `-vet=off`（`verify.py` 与 CI 在前置 `go vet ./...` 通过后启用，避免重复 vet） |
| `MOGU_E2E_JOBS` | `e2e.sh` 并发浏览器沙箱数（`1..8`，默认随 `MOGU_CPUS` 缩放，自动上限 `6`） |
| `MOGU_E2E_SHOTS` | `0` 关闭可选 E2E 截图；`1`（默认）输出至 `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | 设为 `MOGU_KEEP_E2E=1` 时成功也保留完整沙箱 |
| `MOGU_CHROMIUM` | Chromium/Chrome 可执行文件路径（覆盖 Playwright 本地缓存） |
| `MOGU_BROWSER_WS` | 外部共享 Chromium `wsEndpoint`（由 `e2e.sh` 浏览器池自动注入并在 `e2e-env.sh` 沙箱中保留） |
| `MOGU_PREBUILT_*` | 复用预构建产物跳过重复编译：`MOGU_PREBUILT_MOGUD`、`MOGU_PREBUILT_MOGU`、`MOGU_PREBUILT_PROBE`、`MOGU_PREBUILT_WEB_DIST`、`MOGU_PREBUILT_RPC_DIST`（辅以 `MOGU_VITE_CACHE_DIR` 隔离 Vite 缓存） |
| `MOGU_BOUNDARY_FILES` | 增量运行时传给 `web/tests/backend-boundary.test.ts` 的待扫描 Web 生产文件列表（换行分隔） |

- **测试设施自测（[`tests/test-infra.sh`](../tests/test-infra.sh)）：** 复用 `MOGU_PREBUILT_MOGUD`（缺省时构建 `bin/mogud`），对 7 个脚本执行 `bash -n` 及 `tests/test-shards.py`（含 `--with-loads`）冒烟校验，再并行运行全部 **6** 项自测套件（无需浏览器）：`tests/test-plan-test.py`、`tests/test-changed-test.sh`、`tests/verify-test.py`、`tests/e2e-schedule-test.sh`、`tests/e2e-env-test.sh` 与 `go test -count=1 ./tests/internal/goimpact`。改动测试脚本或 `tests/internal/goimpact/` 时由 `make test` 自动触发，全量 `make verify` 也会执行。
- **Go 测试分片（[`tests/go-test.sh`](../tests/go-test.sh)、[`tests/test-shards.py`](../tests/test-shards.py)）：** 先用 `go list` 展开全量或任何通配符模式（如 `PKG=./...`、`./internal/...`），再分类热点包与普通包，确保分片不会被通配符绕过。目前仅 `./internal/daemon` 需要进程级分片（`internal/tui` 与各后端包经 `t.Parallel()` 并行化后无须分片）。热点包仅编译一次，结合已刷新的冷启动种子耗时与 `GOCACHE/mogu-shards` 历史耗时，由 `tests/test-shards.py --with-loads` 生成按估计耗时降序（LPT）的均衡分片，并在统一 `wait -n` 工作窃取池中按有界 `GOMAXPROCS`（`-race` 分片 `2..3`，其余包受限于 `GOMAXPROCS` 与 `-p`）并发调度，避免混合核超订；缓存仅做负载均衡，不决定跑哪些用例。对少于 25 个用例的精确聚焦列表跳过分片开销；排查测试顺序依赖时传入 `JOBS=1`（如 `make test PKG=./internal/daemon JOBS=1`）关闭分片。
- **CPU 预算与核心排序（[`tests/local-cpu.sh`](../tests/local-cpu.sh)）：** Linux 上有 `taskset` 时，读取 `/proc/self/status` 的 `Cpus_allowed_list`（绝不扩大调用方既有亲和掩码），在混合架构 CPU 上按 `cpu_capacity`（回退 `cpufreq/cpuinfo_max_freq`）降序排序后再截取核心，确保默认子集优先选中性能核/能效核而非低功耗核，并以 `nice -n 10` 降优先级运行。日常 `make test`/`build`/`dev` 默认使用 `ceil(available/2)`；`make verify` 自动设置 `MOGU_CPU_PROFILE=verify`（`>2` 核时取 `floor(3 * available / 4)`）；显式 `MOGU_CPUS=4` 或 `MOGU_CPUS=all` 始终优先。直接调用 `go` 会绕过该包装，需要限核时用 `bash tests/local-cpu.sh go ...`。
- **三阶段全量验证（[`tests/verify.py`](../tests/verify.py)）：** 在预算超过 2 核时按三阶段顺序执行以彻底消除超订：Stage 1 并行执行快门禁与单次构建（`gofmt -l .`、`tests/check-docs.py`、`go vet ./...`、`build-bins` 并行编译 `mogud`/`mogu`/`probe` 并随即触发 `tests/test-infra.sh` 与 `tests/first-run.sh`、`web-unit`、`web-tsc` 以及并行构建生产包和 `rpcDist` 的 `web-dist`，通过 `MOGU_VITE_CACHE_DIR` 隔离缓存）；Stage 2 独占全部预算运行 `tests/go-test.sh test-race`（带 `MOGU_GO_VET=off`），保证并行 `-race` 与 100ms Lua 预算互不争抢；Stage 3 独占全部预算运行浏览器 E2E，复用 `MOGU_PREBUILT_*` 产物与共享 Chromium 池，确保帧率与突发断言稳定。可用核数 `<= 2` 时自动退回全串行执行。

## CI 与本地复现

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) 在向 `main` 分支和 `v*` 标签 `push`、向 `main` 提交 `pull_request`、每日定时 `schedule` 以及手动 `workflow_dispatch`（可选 `stress` 布尔开关）时触发。PR 会自动取消被新提交取代的旧运行，并通过 [`tests/test-plan.py`](../tests/test-plan.py) 与本地共用同一套选择逻辑；`main`、`v*` 标签、每日定时任务、手动触发及修改 `ci.yml` 时执行全量验证兜底：

- `plan` — PR 时调用 `tests/test-plan.py --range <base>...HEAD --no-go-list` 输出作业开关并将测试计划写入运行摘要；非 PR 触发直接切为 `mode=full`。
- `docs` — 安装 `lua5.4` 并执行 `python3 tests/check-docs.py`。
- `test` — 使用滚动缓存 `mogu-shards-<os>-<sha>` 恢复/保存 `GOCACHE/mogu-shards` 分片耗时。全量模式执行 `gofmt -l .`、`go vet ./...`、并行预编译 `mogud`/`mogu`/`probe` 并导出 `MOGU_PREBUILT_*`，再依次执行 `tests/test-infra.sh`、`tests/first-run.sh` 与 `MOGU_GO_VET=off bash tests/go-test.sh test-race`（全程 `MOGU_CPUS=all`）；PR 增量模式通过 `tests/test-changed.sh --range <base>...HEAD --only infra,go,first-run --ci-go-checks` 仅跑受影响的格式/vet、设施自测、Go 用例/包（含按包 `-race`）与首跑检查。
- `web` — 使用 Node 22 执行 `npm ci`；全量模式并行编译 `mogud` 与运行 `npm test && npm run build`，随后复用 `MOGU_PREBUILT_MOGUD` 与 `MOGU_PREBUILT_WEB_DIST` 运行全套 `MOGU_E2E_SHOTS=0 npm run e2e`；PR 增量模式通过 `tests/test-changed.sh --range <base>...HEAD --only web,e2e --ci-web-build` 仅跑受影响的单次启动 Vitest、构建（产物复用于 E2E）与受影响的 `e2e/*.spec.mjs`。
- `stress` — 仅在 `workflow_dispatch` 勾选 `stress` 时执行 `make test-stress MOGU_CPUS=all`。

在本地复现 PR CI 或全量 CI（需要本地套接字与支持属主核验的 Linux 文件系统）：

```bash
# 复现当前分支的 PR 增量验证（可先加 PLAN=1 预览）
make test BASE=main

# 复现 main / 定时任务 / 发布前全量验证（日志写入私有 /tmp/mogu-verify-*）
make verify
```

如需单独验证离线首跑（`GOPROXY=off`），在未加载沙箱的独立 shell 中执行 `bash tests/first-run.sh`；脚本只构建一次二进制（或复用 `MOGU_PREBUILT_MOGUD`/`MOGU_PREBUILT_MOGU`/`MOGU_PREBUILT_PROBE`），然后在各自隔离的沙箱中并行校验 `pi`、`codex`、`agy` 与 `codex,pi` 四种配置下的 `mogud init --backend`、`mogud doctor` 与首条模拟回复。

## Web 测试与 E2E

`web/` 是独立的 npm 工程。[`web/package.json`](../web/package.json) 要求 Node 版本满足 `^22.22.2 || ^24.15.0 || >=26.0.0`（CI 使用 Node 22）。构建 `mogu` 和 `mogud` 不需要 Node。在 `web/` 下执行：

```sh
cd web
npm ci
npm test                 # Vitest 单元测试，含 contract.test.ts 与 backend-boundary.test.ts
npm run typecheck        # 增量 vue-tsc --noEmit（复用 node_modules/.cache/vue-tsc.tsbuildinfo）
npm run build            # vue-tsc --noEmit && vite build
```

`web/tests/contract.test.ts` 校验 `web/src/protocol/types.ts` 与 `internal/proto`、`internal/view` 的同步性（缺失方法/事件/错误码或字段类型与可选性不一致即失败）。`web/tests/backend-boundary.test.ts` 防止后端或模型提供方名称渗入客户端代码和文案（增量模式下支持 `MOGU_BOUNDARY_FILES` 仅扫描改动文件）。增量验证由 [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) 单次启动合并相关单测与静态守卫。

浏览器 E2E（[`web/scripts/e2e.sh`](../web/scripts/e2e.sh)、[`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh) 与 [`web/e2e/browser-server.mjs`](../web/e2e/browser-server.mjs)）只构建一次 `mogud` 和 Vite 产物（或复用 `MOGU_PREBUILT_*` 预构建产物），通过共享无头 Chromium 池为每个套件提供独立沙箱 daemon 和假后端。它优先复用本地 Playwright Chromium 缓存或 `MOGU_CHROMIUM`，不会下载浏览器。在 `web/` 下执行：

```bash
# 全量套件（与 CI 全量范围一致，关闭截图）
MOGU_E2E_SHOTS=0 npm run e2e

# 关键回归子集（自动隔离并发，最多 MOGU_E2E_JOBS 个沙箱）
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,file-preview,mobile-composer,mobile-nav,worker,themes,tools,shell}.spec.mjs

# 单文件或双后端路由套件
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

- **浏览器池、构建复用与调度隔离：** `e2e.sh` 仅构建一次 `mogud`、Vite 产物与（多沙箱按需）共享 RPC 夹具，或直接复用调用方传入的 `MOGU_PREBUILT_MOGUD`、`MOGU_PREBUILT_WEB_DIST`、`MOGU_PREBUILT_RPC_DIST`（及 `MOGU_VITE_CACHE_DIR`）。全量或多文件运行时与构建并行启动共享无头 Chromium 池（[`web/e2e/browser-server.mjs`](../web/e2e/browser-server.mjs)，`MOGU_E2E_JOBS >= 4` 时启 2 个服务，否则 1 个；亦可直接复用 `MOGU_BROWSER_WS`），以轮询方式通过 `MOGU_BROWSER_WS` 分配给各独立沙箱，大幅消除冷启动开销。全量运行时，[`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh) **不再设置独占路障**（`codex-live.spec.mjs` 与其他套件并发隔离运行），按 LPT `wait -n` 顺序调度：先发重型套件（`sidebar.spec.mjs` 居首，继以 `plugin-actions.spec.mjs`、`transcript.spec.mjs`），再发合批的 `worker_batch`（`tools.spec.mjs` + `worker.spec.mjs`）、`medium`（含 `codex-live.spec.mjs`、`multi-backend.spec.mjs`、`daemons.spec.mjs`、`mobile-composer.spec.mjs`、`mobile-nav.spec.mjs`、`summary.spec.mjs`、`themes.spec.mjs`）、合批的 `fast_batch`（`dashboard.spec.mjs` + `secure.spec.mjs` + `smoke.spec.mjs` + `viewport.spec.mjs`）及剩余套件。命令行指定文件时，所有需要独立项目状态、插件、重启 daemon 或定制后端配置的套件——`worker.spec.mjs`、`tools.spec.mjs`、`journey.spec.mjs`、`summary.spec.mjs`、`plugin-actions.spec.mjs`、`context.spec.mjs`、`codex-live.spec.mjs`、`multi-backend.spec.mjs`（`--routes`）与 `sidebar.spec.mjs`——均可自由组合：`e2e.sh` 自动将每个选中文件隔离至独立沙箱并按最多 `MOGU_E2E_JOBS` 并发执行。单文件自建环境套件（`archive.spec.mjs`、`file-preview.spec.mjs`）自动设置 `MOGU_NO_PRIMARY_DAEMON=1` 跳过未使用的主 `mogud` 启动。

## PTY 与多后端集成检查

在仓库根目录另开 Bash，用 [`tests/ptyshot/main.go`](../tests/ptyshot/main.go) 对沙箱 daemon 做手动 TUI 截图检查（最后一张截图完成前保持 daemon 运行）：

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
make build
go build -o bin/ptyshot ./tests/ptyshot
mogu_daemon_start
bin/mogu --check
cd "$MOGU_E2E/proj"
for size in 80x24 120x36; do
  "$MOGU_SRC/bin/ptyshot" -w "${size%x*}" -h "${size#*x}" -- "$MOGU_SRC/bin/mogu" -- \
    wait:1000 key:ctrl+n wait:1200 shot
done
mogu_daemon_stop
```

以下专项集成脚本不在 `make verify` 内，均从仓库根目录执行；每个脚本都会新建沙箱，仅使用模拟原生进程和已缓存的 Go 依赖：

| 命令 | 验证范围 | 附加要求 |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | 自动发现、跨实例发送与冷重开 | Go、Python |
| `bash tests/multi-backend-e2e.sh` | 封装 `tests/multi-backend/cross-client.sh --section-one`：TUI 与 Chromium 跨实例交接、隐私探针、daemon 重启后冷重开 | Web 依赖、`MOGU_CHROMIUM`（默认 `/usr/bin/google-chrome-stable`） |
| `bash tests/multi-backend/cross-client.sh` | 双后端 TUI 与 Chromium 跨客户端套件 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | 离线备份、损坏与高版本索引拒绝启动，以及回退至 `3c1007f` 演练 | 含 `3c1007f` 的 Git 历史及其构建依赖 |
| `bash tests/multi-backend/trace/retention.sh` | 远端写者交接期间 Chromium 与 PTY 状态保持 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY 路由、重启草稿保留、`--session` 打开原生文件、Pi 思考等级、长历史自动加载 | Go、Python |
| `bash tests/context-preview.sh /tmp/context-preview` | 针对 `examples/plugins/context.lua` 的 TUI `/context` PTY 截图与隐私断言 | Go、Python |

## 基准测试与偶发故障排查

在上述隔离 Bash 中固定迭代次数并通过 `bash tests/local-cpu.sh` 运行渲染与冷开基准测试，在同一台机器上比较 `ns/op` 与 `B/op`：

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

`BenchmarkTranscriptStreaming` 对比 50 轮与 100 轮对话下无缓存与缓存模式的 TUI 对话渲染；`BenchmarkMultiBackendColdOpenPi` 测量通过 `mogud` 冷开 800 条消息的 Pi 会话耗时。比较性能时需同步运行针对保留快照与补丁还原的 `-race` 测试。

- **偶发故障排查：** 固定 `MOGU_CPUS`（如 `make verify MOGU_CPUS=8`）保持一致负载；用 `make test PKG=./internal/daemon JOBS=1` 排查分片与测试顺序敏感性；用 `make test-stress PKG=... RUN=... REPEAT=10` 做定向高频 `-race` 复跑。保留首次失败的日志与诊断目录（`MOGU_KEEP_E2E=1`），证据不足时如实标记未确认，切勿将复跑通过当作原失败已消失。

## 遗留问题与验收条件

下列项目不由常规 CI 覆盖或尚未稳定复现。实机验收只接受另行授权、使用隔离测试数据取得的脱敏证据。

- **Antigravity CLI 的 Mogu MCP 接入（阻塞）。** 1.6.4 离线测试在取消请求后的 SQLite WAL 中发现了合成请求头标记。保持 `mcpServers` 为空。只有满足[验收门槛 M](design/agy-implementation.zh-CN.md#发布边界)，并验证写者退出后授权失效，才能启用；原生 `ask_question` 不能证明 Mogu MCP 可用。
- **模型列表与侧栏标题（待实机验收）。** 核对已登录测试环境中 `agy models` 的结果和耗时，确认新草稿在 6 秒预算内显示可选模型。用无名称、预览已变化的多轮短文本会话，核对重启后未打开、打开和重连时均显示首条输入；列表查询不得启动写者。
- **[工具开关](configuration.zh-CN.md#antigravity-cli-工具开关)（待端到端验收）。** 1.6.4 已离线验证五个精确工具名。还需在 TUI 和 Web 核对未启用时只读、启用后设置按实例隔离、仅新建或恢复的写者应用变更。`PreToolUse` 不保证拦截失败时拒绝执行。
- **Pi 的 `/context` 偶发失败（已修复）。** `TestPluginSessionSecondaryPiWire` 的竞态（异步 `readPresentation` 的 `Actions`/`Intents` 修订号递增与失败证明后 `pendingHistorySeq` 非零）已修复，并在 `GOMAXPROCS=2`、`-race -count=40` 下 40/40 全数通过，同时保留 `Partial` 断言。
- **本地架构检查（环境影响）。** `TestBackendBoundaries` 会扫描 `bin/` 下被 Git 忽略的临时 Go 源文件。已在干净副本验证通过；若仅原工作区失败，应核对报错路径并将生成步骤移到仓库外，不要放宽守卫。
