# 测试与验证

[English](testing.md) · [文档导航](../README.zh-CN.md#文档) · [贡献指南](../CONTRIBUTING.zh-CN.md) · [架构设计](architecture.zh-CN.md) · [Web 开发](../web/README.md#开发与验证)

本文是 Mogu 沙箱测试、按改动精准验证、Make 入口、CPU 预算、CI 复现、Web/E2E、PTY/多后端集成检查与基准测试的实用参考。除另有说明外，均在仓库根目录执行。

## 沙箱隔离

严禁调用真实模型、读取个人凭据或会话、访问真实额度接口，或干扰本机正在运行的 daemon。务必隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME`。

- **沙箱脚本（[`tests/e2e-env.sh`](../tests/e2e-env.sh)）：** 必须在独立的 Bash 中 `source`（同一 shell 中重复加载会失败）。它会清空调用方导出的环境变量，同时保留 Go 构建缓存（`GOCACHE`、`GOMODCACHE`）和浏览器/沙箱变量（`MOGU_KEEP_E2E`、`MOGU_CHROMIUM`、`PLAYWRIGHT_BROWSERS_PATH`、`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`）。脚本创建私有 `/tmp/mogu-e2e.*` 根目录（`MOGU_E2E`），隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME`、`CLAUDE_CONFIG_DIR` 和 XDG 目录，并将 `PI_BIN` 指向 `tests/fake_rpc.py`。除非夹具主动创建，否则不创建 `CODEX_HOME`，防止纯 Pi 测试误发现本机 Codex。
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
| 日常开发与 PR | `make test`（多笔提交用 `make test BASE=main`） | 由 [`tests/test-changed.sh`](../tests/test-changed.sh) 调用 [`tests/test-plan.py`](../tests/test-plan.py)（使用 `--format shell`，同时支持 `--format text`、`json`、`github-output`）分析 Git Diff（含新增、删除、重命名与未跟踪文件）自动决定：文档改动跑 `tests/check-docs.py`；测试设施改动跑 `tests/test-infra.sh`；Go 按文件/符号映射聚焦至用例级或包级并扩展传递反向依赖与 `internal/archtest`；并发与会话生命周期相关改动自动开启 `-race`；Web 跑 `vitest related` + 静态守卫 + `npm run typecheck`；仅运行受影响的 `e2e/*.spec.mjs`。无法确定影响范围时保守扩大至整包或全量。 |
| 预览测试计划 | `make test PLAN=1`（可配 `BASE=main`） | 仅打印测试计划、所选检查与原因，不执行任何测试。 |
| 定向调试 | `make test PKG=... [RUN=...] [RACE=1]` | 直接调用 [`tests/go-test.sh`](../tests/go-test.sh) 在隔离沙箱中运行指定 Go 包或用例；Web 可直接在 `web/` 跑单文件 Vitest 或 `e2e/*.spec.mjs`。 |
| 全量验证兜底 | `make verify` | 执行 [`tests/verify.py`](../tests/verify.py) 全套门禁：`gofmt -l .`、在具备 >2 核且有 `taskset` 时并行重叠前置门禁（`go vet ./...`、`tests/check-docs.py`、`tests/test-infra.sh`、Web `npm test` → `npm run build`、`tests/first-run.sh`），以及拆分 CPU 并行执行的全量 `MOGU_E2E_SHOTS=0 npm run e2e` + 全量 Go `-race`。用于测试基础设施改动、发布前、主分支 `push` 与每日定时 CI。提交普通 PR 不强制本地执行。 |
| 压力与复跑 | `make test-stress` | 执行 [`tests/test-stress.sh`](../tests/test-stress.sh)（开启 `MOGU_STRESS=1` 运行 Go 大突发/超大扫描/高密度布局 `-race` 用例及重型 Web E2E，并开启 `MOGU_BENCH=1` 运行 Web `transcript-bench`），或 `make test-stress PKG=... RUN=... REPEAT=10` 定向高频 `-race` 复跑。 |

- **智能选择与保守兜底：**
  - **Go 用例级与依赖选择：** 仅修改 `*_test.go` 且不涉及共享辅助/初始化时，只运行对应顶层用例且不扩展反向依赖；修改大型包（`internal/daemon`、`internal/tui`、`internal/daemon/backend/codex`、`internal/daemon/backend/pi`）中的局部生产文件时，结合文件名族、符号引用与协议常量引用聚焦至受影响用例；核心共享文件、删除文件或包被整体删除时保守扩大至整包或全量 `./...`。任何 Go 改动均附带 `./internal/archtest`。
  - **自动 `-race` 判定：** 修改并发/生命周期核心包（如 `execution`、`session`、`catalog`、`handoff`、`mcp`、`driver`、`plugin`、`quota`、`pi/runtime`、`pi/pirpc`、`codex/rpc`、`agy`、`agy/store`、`client`、`secure`）、`internal/daemon` 会话生命周期文件，或改动 Go 文件包含 `sync.*`、`sync/atomic`、`go` 协程、`make(chan`、`.wg.Go(`、`.ops.Go(`、`.Lock(` 时自动开启 `-race`；其余纯渲染/解析/配置改动跑标准测试。可用 `RACE=1` 或 `RACE=0` 显式覆盖。
  - **Web 与跨模块映射：** Web 源码走 `vitest related`（无匹配时保守回退全量 `npm test`）并附带静态守卫（`security.test.ts`、`backend-boundary.test.ts`、`themes.test.ts`）与 `npm run typecheck`；纯 CSS/单测跳过无关类型检查或 E2E；改 `internal/proto`、`internal/view`、`internal/daemon/backend/*.go`、`examples/plugins/*.lua` 或共享夹具时自动联动文档、契约/边界测试及受影响 E2E。删除或重命名文件时同时按旧路径与新路径评估影响并保守扩大。

## Make 入口与 CPU 预算

| 入口 | 说明 |
| --- | --- |
| `make dev` | 在临时沙箱中构建 `mogu` 与 `mogud`，用假后端 Pi 启动回环 daemon（终端下打开 TUI；非交互时执行 `mogud doctor` 和 `mogu --check`） |
| `make test` | 默认执行 [`tests/test-changed.sh`](../tests/test-changed.sh) 按改动智能验证（支持 `PLAN=1`、`BASE`、`RACE`、`E2E`、`JOBS`）；指定 `PKG` 或 `RUN` 时直接通过 [`tests/go-test.sh`](../tests/go-test.sh) 跑定向 Go 测试 |
| `make verify` | 执行 [`tests/verify.py`](../tests/verify.py) 全量门禁（含 `gofmt`、`go vet`、文档、测试设施自测、Web 单测与构建、`first-run`、全量 Go `-race` 与全量 E2E），忽略 `PKG`、`RUN`、`JOBS`、`RACE`、`BASE`、`E2E`、`PLAN`、`MOGU_E2E_JOBS` |
| `make test-stress` | 执行 [`tests/test-stress.sh`](../tests/test-stress.sh)（`MOGU_STRESS=1`、`MOGU_BENCH=1`），或设 `REPEAT` 对指定范围做 `-race -count=REPEAT` 复跑 |

| 变量 | 作用 |
| --- | --- |
| `PLAN` | 设为 `PLAN=1` 时预览 `make test` 的测试计划与选择原因，不执行测试 |
| `BASE` | `make test` 的 `git merge-base` 基线（默认 `HEAD`，多笔提交分支用 `BASE=main`） |
| `PKG` | 定向 Go 包模式（如 `./internal/daemon`、`./internal/tui/...`、`./...`） |
| `RUN` | 定向 Go `-run` 测试名正则筛选 |
| `RACE` | `1` 强制开启 `-race`，`0` 强制关闭；留空时由 `make test` 自动判定并发/生命周期改动 |
| `E2E` | `0` 跳过受影响的浏览器 E2E，`1` 或留空（默认）按计划自动执行受影响的 `e2e/*.spec.mjs` |
| `REPEAT` | `test-stress` 定向 `-race` 复跑的正整数 `-count=N` 次数 |
| `JOBS` | `go-test.sh` 的 `1..32` 分片并发度；`JOBS=1` 关闭分片 |
| `MOGU_CPUS` | `local-cpu.sh` 的逻辑 CPU 上限（正整数或 `all`） |
| `MOGU_E2E_JOBS` | `e2e.sh` 并发浏览器沙箱数（`1..8`，默认随 `MOGU_CPUS` 缩放，上限 `6`） |
| `MOGU_E2E_SHOTS` | `0` 关闭可选 E2E 截图；`1`（默认）输出至 `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | 设为 `MOGU_KEEP_E2E=1` 时成功也保留完整沙箱 |
| `MOGU_CHROMIUM` | Chromium/Chrome 可执行文件路径（覆盖 Playwright 本地缓存） |

- **测试设施自测（[`tests/test-infra.sh`](../tests/test-infra.sh)）：** 构建 `bin/mogud` 并运行全部 **5** 项 runner 与选择器回归测试（无需浏览器）：`tests/test-plan-test.py`、`tests/test-changed-test.sh`、`tests/verify-test.py`、`tests/e2e-schedule-test.sh` 与 `tests/e2e-env-test.sh`。改动测试脚本时由 `make test` 自动触发，全量 `make verify` 也会执行。
- **Go 测试分片（[`tests/go-test.sh`](../tests/go-test.sh)、[`tests/test-shards.py`](../tests/test-shards.py)）：** 对热点包（`./internal/daemon`、`./internal/tui`，以及单独指定时的 `./internal/daemon/backend/pi/runtime` 或 `./internal/daemon/backend/codex`）仅编译一次，再依据 `GOCACHE/mogu-shards` 中的历史耗时均衡拆分顶层测试（缓存只做负载均衡，不决定跑哪些用例）；对 25 个以内的精确聚焦列表跳过分片开销以缩短日常反馈。排查测试顺序依赖时，传入 `JOBS=1`（如 `make test PKG=./internal/daemon JOBS=1`）关闭分片。
- **CPU 预算（[`tests/local-cpu.sh`](../tests/local-cpu.sh)）：** Linux 上有 `taskset` 时，Make 构建、测试和 Web E2E 默认使用当前允许的前 `ceil(available/2)` 个逻辑 CPU，并以 `nice -n 10` 降优先级运行，且不扩大已有亲和掩码。可用 `MOGU_CPUS=4` 或 `MOGU_CPUS=all` 覆盖。直接调用 `go` 会绕过该包装，需要限核时用 `bash tests/local-cpu.sh go ...`。

## CI 与本地复现

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) 在向 `main` 分支和 `v*` 标签 `push`、向 `main` 提交 `pull_request`、每日定时 `schedule` 以及手动 `workflow_dispatch`（可选 `stress` 布尔开关）时触发。PR 会自动取消被新提交取代的旧运行，并通过 [`tests/test-plan.py`](../tests/test-plan.py) 与本地共用同一套选择逻辑；`main`、`v*` 标签、每日定时任务、手动触发及修改 `ci.yml` 时执行全量验证兜底：

- `plan` — PR 时调用 `tests/test-plan.py --range <base>...HEAD` 输出作业开关并将测试计划写入运行摘要；非 PR 触发直接切为 `mode=full`。
- `docs` — 安装 `lua5.4` 并执行 `python3 tests/check-docs.py`。
- `test` — 全量模式执行 `gofmt -l .`、`go vet ./...`、`make build`、`bash tests/test-infra.sh`、`make test PKG=./... RACE=1` 与 `bash tests/first-run.sh`；PR 增量模式通过 `tests/test-changed.sh --range <base>...HEAD --only infra,go,first-run --ci-go-checks` 仅跑受影响的格式/vet、设施自测、Go 用例/包（含自动 `-race`）与首跑检查。
- `web` — 使用 Node 22 执行 `npm ci`；全量模式运行 `npm test`、`npm run build` 及全套 `MOGU_E2E_SHOTS=0 npm run e2e`；PR 增量模式通过 `tests/test-changed.sh --range <base>...HEAD --only web,e2e --ci-web-build` 仅跑受影响的 `vitest related`、构建与受影响的 `e2e/*.spec.mjs`。
- `stress` — 仅在 `workflow_dispatch` 勾选 `stress` 时执行 `make test-stress MOGU_CPUS=all`。

在本地复现 PR CI 或全量 CI（需要本地套接字与支持属主核验的 Linux 文件系统）：

```bash
# 复现当前分支的 PR 增量验证（可先加 PLAN=1 预览）
make test BASE=main

# 复现 main / 定时任务 / 发布前全量验证（日志写入私有 /tmp/mogu-verify-*）
make verify
```

如需单独验证离线首跑（`GOPROXY=off`），在未加载沙箱的独立 shell 中执行 `bash tests/first-run.sh`；脚本只构建一次二进制，然后在各自隔离的沙箱中并行校验 `pi`、`codex`、`agy` 与 `pi,codex --default codex` 四种配置下的 `mogud init --backend`、`mogud doctor` 与首条模拟回复。

## Web 测试与 E2E

`web/` 是独立的 npm 工程。[`web/package.json`](../web/package.json) 要求 Node 版本满足 `^22.22.2 || ^24.15.0 || >=26.0.0`（CI 使用 Node 22）。构建 `mogu` 和 `mogud` 不需要 Node。在 `web/` 下执行：

```sh
cd web
npm ci
npm test                 # Vitest 单元测试，含 contract.test.ts 与 backend-boundary.test.ts
npm run typecheck        # vue-tsc --noEmit（仅类型检查）
npm run build            # vue-tsc --noEmit && vite build
```

`web/tests/contract.test.ts` 校验 `web/src/protocol/types.ts` 与 `internal/proto`、`internal/view` 的同步性（缺失方法/事件/错误码或字段类型与可选性不一致即失败）。`web/tests/backend-boundary.test.ts` 防止后端或模型提供方名称渗入客户端代码和文案。

浏览器 E2E（[`web/scripts/e2e.sh`](../web/scripts/e2e.sh) 与 [`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh)）只构建一次 `mogud` 和 Vite 产物，每个套件各自使用独立沙箱 daemon 和假后端。它优先复用本地 Playwright Chromium 缓存或 `MOGU_CHROMIUM`，不会下载浏览器。在 `web/` 下执行：

```bash
# 全量套件（与 CI 全量范围一致，关闭截图）
MOGU_E2E_SHOTS=0 npm run e2e

# 关键回归子集（混选隔离套件时按文件自动隔离并发）
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs

# 单文件或双后端路由套件
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

- **调度与隔离规则：** `e2e.sh` 仅构建一次 `mogud` 和 Vite 产物（多沙箱并发时预先构建共享 RPC 夹具）。全量运行时，`e2e-schedule.sh` 先独占运行 `codex-live.spec.mjs`，再将耗时较长的套件提前排入最多 `MOGU_E2E_JOBS` 个并发沙箱。命令行指定文件时，需要安装插件、重启 daemon 或自定义后端配置的套件——`worker.spec.mjs`、`tools.spec.mjs`、`journey.spec.mjs`、`summary.spec.mjs`、`plugin-actions.spec.mjs`、`context.spec.mjs`、`codex-live.spec.mjs` 与 `multi-backend.spec.mjs`（`--routes`）——均可与其他文件自由组合传入：`e2e.sh` 会自动将每个选中文件隔离到独立沙箱中，先独占跑完 `codex-live.spec.mjs`，其余按最多 `MOGU_E2E_JOBS` 并发执行。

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
| `bash tests/multi-backend/bench/native.sh` | 31 会话合成多后端负载与冷重开校验 | Go、Python |
| `bash tests/multi-backend/trace/retention.sh` | 远端写者交接期间 Chromium 与 PTY 状态保持 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY 路由、重启草稿保留、`--session` 打开原生文件、Pi 思考等级、长历史自动加载 | Go、Python |
| `bash tests/context-preview.sh /tmp/context-preview` | 针对 `examples/plugins/context.lua` 的 TUI `/context` PTY 截图与隐私断言 | Go、Python |

## 基准测试与偶发故障排查

在上述隔离 Bash 中固定迭代次数并通过 `bash tests/local-cpu.sh` 运行 Pi 流式微基准，在同一台机器上比较 `ns/op` 与 `B/op`：

```bash
bash tests/local-cpu.sh go test ./internal/daemon/backend/pi/session -run '^$' -bench '^BenchmarkStreamAppend$' -benchmem -benchtime=500x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkPublishTailDelta$' -benchmem -benchtime=200x -count=5
```

`BenchmarkStreamAppend` 在 256 KiB 的正文、思考或工具参数上分批追加；`BenchmarkPublishTailDelta` 在 100 条和 10,000 条历史上逐字符发布增量，不计网络与渲染开销。比较性能时需同步运行针对保留快照与补丁还原的 `-race` 测试。

- **偶发故障排查：** 固定 `MOGU_CPUS`（如 `make verify MOGU_CPUS=8`）保持一致负载；用 `make test PKG=./internal/daemon JOBS=1` 排查分片与测试顺序敏感性；用 `make test-stress PKG=... RUN=... REPEAT=10` 做定向高频 `-race` 复跑。保留首次失败的日志与诊断目录（`MOGU_KEEP_E2E=1`），证据不足时如实标记未确认，切勿将复跑通过当作原失败已消失。

## 遗留问题与验收条件

下列项目不由常规 CI 覆盖或尚未稳定复现。实机验收只接受另行授权、使用隔离测试数据取得的脱敏证据。

- **Antigravity CLI 的 Mogu MCP 接入（阻塞）。** 1.6.4 离线测试在取消请求后的 SQLite WAL 中发现了合成请求头标记。保持 `mcpServers` 为空。只有满足[验收门槛 M](design/agy-implementation.zh-CN.md#发布边界)，并验证写者退出后授权失效，才能启用；原生 `ask_question` 不能证明 Mogu MCP 可用。
- **模型列表与侧栏标题（待实机验收）。** 核对已登录测试环境中 `agy models` 的结果和耗时，确认新草稿在 6 秒预算内显示可选模型。用无名称、预览已变化的多轮短文本会话，核对重启后未打开、打开和重连时均显示首条输入；列表查询不得启动写者。
- **[工具开关](configuration.zh-CN.md#antigravity-cli-工具开关)（待端到端验收）。** 1.6.4 已离线验证五个精确工具名。还需在 TUI 和 Web 核对未启用时只读、启用后设置按实例隔离、仅新建或恢复的写者应用变更。`PreToolUse` 不保证拦截失败时拒绝执行。
- **Pi 的 `/context` 偶发失败（已修复）。** `TestPluginSessionSecondaryPiWire` 的竞态（异步 `readPresentation` 的 `Actions`/`Intents` 修订号递增与失败证明后 `pendingHistorySeq` 非零）已修复，并在 `GOMAXPROCS=2`、`-race -count=40` 下 40/40 全数通过，同时保留 `Partial` 断言。
- **本地架构检查（环境影响）。** `TestBackendBoundaries` 会扫描 `bin/` 下被 Git 忽略的临时 Go 源文件。已在干净副本验证通过；若仅原工作区失败，应核对报错路径并将生成步骤移到仓库外，不要放宽守卫。
