# 测试与验证

[English](testing.md) · [文档导航](../README.zh-CN.md#文档) · [贡献指南](../CONTRIBUTING.zh-CN.md) · [架构设计](architecture.zh-CN.md) · [Web 开发](../web/README.md#开发与验证)

本文是 Mogu 沙箱测试、分层验证、Make 入口、CPU 预算、CI 复现、Web/E2E、PTY/多后端集成检查与基准测试的实用参考。除另有说明外，均在仓库根目录执行。

## 沙箱隔离

严禁调用真实模型、读取个人凭据或会话、访问真实额度接口，或干扰本机正在运行的 daemon。务必隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME`。

- **沙箱脚本（[`tests/e2e-env.sh`](../tests/e2e-env.sh)）：** 必须在独立的 Bash 中 `source`（同一 shell 中重复加载会失败）。它会清空调用方导出的环境变量，同时保留 Go 构建缓存（`GOCACHE`、`GOMODCACHE`）和浏览器/沙箱变量（`MOGU_KEEP_E2E`、`MOGU_CHROMIUM`、`PLAYWRIGHT_BROWSERS_PATH`、`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`）。脚本创建私有 `/tmp/mogu-e2e.*` 根目录（`MOGU_E2E`），隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME`、`CLAUDE_CONFIG_DIR` 和 XDG 目录，并将 `PI_BIN` 指向 `tests/fake_rpc.py`。除非夹具主动创建，否则不创建 `CODEX_HOME`，防止纯 Pi 测试误发现本机 Codex。
- **沙箱 daemon 启停：** `mogu_daemon_start` 启动沙箱副本 `mogud` 监听 `127.0.0.1:0` 且固定附带 `--no-plan-usage`（不透传任意参数）。`mogu_daemon_stop` 调用 [`tests/e2e-stop.py`](../tests/e2e-stop.py)，通过 Linux `pidfd` 以及 `/proc/<pid>/exe`、`/proc/<pid>/cwd` 和 `PPid` 核验进程身份，避免 PID 复用误杀其他 daemon。
- **失败留证与退出钩子：** 成功时沙箱自动清理；失败时退出钩子会删去二进制、缓存和状态目录，仅保留顶层日志（`*.log`、`*.err`、`*.out`）、PTY 文本（`*.txt`）、`wire.jsonl` 和 `shots/`。在加载脚本或运行命令前设置 `MOGU_KEEP_E2E=1` 可在成功时也保留完整沙箱。不要覆盖 `EXIT` 钩子（启动额外子进程时改写 `mogu_e2e_stop`），也不要停止或重启非本次测试启动的 daemon。

| 假后端 | 用途 |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | 确定性 Pi JSONL RPC 夹具（不调用 Pi、模型或工具） |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | 离线 Codex App Server JSONL 对端（拒绝在 `/tmp/mogu-e2e.*` 之外运行） |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | 最小空白 Pi RPC 夹具（收到提示前只写会话头与设置；拒绝未知模型） |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | 进程内假后端驱动，用于单测与执行层测试（可控 ID、能力声明、空闲核验错误注入） |

## 分层验证

按改动风险选择验证层级。小范围通过绝不能替代更高层级的验证。保留首次失败证据，断言可观察结果与投递副作用（请求顺序、次数、回执与写入），禁止通过削弱断言或盲目重试掩盖问题。

| 层级 | 适用时机 | 执行命令与覆盖范围 |
| --- | --- | --- |
| `L0` | 纯文档改动 | `python3 tests/check-docs.py` — 检查仓内链接、锚点、代码块语法（`json`/`jsonl`/`sh`/`bash`/`lua`，通过 `luac` 检查且不执行）、GFM 表格列宽、中英文目录结构与行内术语镜像，以及 `docs/protocol.md` / `docs/protocol.zh-CN.md` 中的 `internal/proto` 协议索引。需要 Git 仓库、Python 3.9+、Lua 5.4 `luac`、`sh` 和 Bash。 |
| `L1` | 日常编辑 | 定向 Go 测试（`make test PKG=... RUN=...`）、单文件 Vitest、单文件 `e2e/*.spec.mjs`，或 `make test-fast`（直接改动包的聚焦 Go 用例 + `vitest related`，不扩展反向依赖，不跑设施与 E2E）。并发改动加 `-race` 或 `RACE=1`。 |
| `L2` | 阶段完成 | `make test-changed`（多提交分支用 `BASE=main` 按 `git merge-base` 比较）：通过 `go list` 追踪传递 Go 反向依赖；改 `tests/` 收缩为 `make test-infra` 或受影响的假后端消费者（仅改 `go.mod`、`go.sum` 或核心沙箱触发全量 Go）；改文档/协议/示例插件时跑 `check-docs.py`；跨读 Go/夹具变更时触发 Web 契约/边界单测；输出受影响的 `e2e/*.spec.mjs`（设 `E2E=1` 自动执行）。 |
| `L3` | 合并候选 | `make verify`（[`tests/verify.py`](../tests/verify.py)）：依次执行 `docs` → Web `npm test` → Web `npm run build`（含 `vue-tsc`）→ 拆分 CPU 并行执行 `MOGU_E2E_SHOTS=0 npm run e2e` + `make test-race`（覆盖全部 Go 用例，不重复跑非竞态；≤2 核或无 `taskset` 时退回串行）。忽略 `PKG`、`RUN`、`JOBS` 和 `MOGU_E2E_JOBS`，各阶段日志和退出码写入私有 `/tmp/mogu-verify-*` 目录。 |
| `L4` | CI 与发布对齐 | 补充核对 `gofmt -l .`、`make build test-infra`、`go vet ./...`、`bash tests/first-run.sh`；发布前另查[源码发布检查单](../CONTRIBUTING.zh-CN.md#源码发布检查单)。 |
| 按需 | 压力与复跑 | `make test-stress`（开启 `MOGU_STRESS=1` 运行 Go 大突发/超大扫描/高密度布局 `-race` 用例及重型 Web E2E，并开启 `MOGU_BENCH=1` 运行 Web `transcript-bench`），或 `make test-stress PKG=... RUN=... REPEAT=10` 定向高频 `-race` 复跑。 |

## Make 入口与 CPU 预算

| 入口 | 说明 |
| --- | --- |
| `make dev` | 在临时沙箱中构建 `mogu` 与 `mogud`，用假后端 Pi 启动回环 daemon（终端下打开 TUI；非交互时执行 `mogud doctor` 和 `mogu --check`） |
| `make test` | 通过 [`tests/go-test.sh`](../tests/go-test.sh) 在隔离沙箱中运行 Go 测试（`-count=1`），支持 `PKG`、`RUN`、`JOBS` |
| `make test-race` | 同 `make test`，附加 `-race -timeout=600s` |
| `make test-fast` | 执行 `tests/test-changed.sh --fast`（直接改动包的聚焦 Go 用例 + `vitest related`；设置 `RUN` 时改按正则筛选） |
| `make test-changed` | 执行 [`tests/test-changed.sh`](../tests/test-changed.sh)（Go 反向依赖、文档、`test-infra`、Web 单测/契约/边界测试，及 E2E 建议或 `E2E=1`） |
| `make test-infra` | 构建 `mogud` 并运行全部 **4** 个测试设施自测（无需浏览器）：`tests/test-changed-test.sh`、`tests/verify-test.py`、`tests/e2e-schedule-test.sh` 和 `tests/e2e-env-test.sh` |
| `make verify` | 执行 [`tests/verify.py`](../tests/verify.py) 合并候选全套门禁，忽略 `PKG`、`RUN`、`JOBS`、`MOGU_E2E_JOBS` |
| `make test-stress` | 执行 [`tests/test-stress.sh`](../tests/test-stress.sh)（`MOGU_STRESS=1`、`MOGU_BENCH=1`），或设 `REPEAT` 对指定范围做 `-race -count=REPEAT` 复跑 |

| 变量 | 作用 |
| --- | --- |
| `PKG` | Go 包模式（如 `./internal/daemon`、`./internal/tui/...`） |
| `RUN` | Go `-run` 测试名正则筛选（在 `test-fast` 中替代聚焦发现） |
| `BASE` | `test-changed` / `test-fast` 的 `git merge-base` 基线（默认 `HEAD`） |
| `RACE` | 设为 `RACE=1` 时在 `test-changed` / `test-fast` 中切为 `test-race` |
| `E2E` | 设为 `E2E=1` 时在 `test-changed` 中自动执行推荐的 `e2e/*.spec.mjs` |
| `REPEAT` | `test-stress` 定向 `-race` 复跑的正整数 `-count=N` 次数 |
| `JOBS` | `go-test.sh` 的 `1..32` 分片并发度；`JOBS=1` 关闭分片 |
| `MOGU_CPUS` | `local-cpu.sh` 的逻辑 CPU 上限（正整数或 `all`） |
| `MOGU_E2E_JOBS` | `e2e.sh` 并发浏览器沙箱数（`1..8`，默认随 `MOGU_CPUS` 缩放，上限 `6`） |
| `MOGU_E2E_SHOTS` | `0` 关闭可选 E2E 截图；`1`（默认）输出至 `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | 设为 `MOGU_KEEP_E2E=1` 时成功也保留完整沙箱 |
| `MOGU_CHROMIUM` | Chromium/Chrome 可执行文件路径（覆盖 Playwright 本地缓存） |

- **Go 测试分片（[`tests/go-test.sh`](../tests/go-test.sh)、[`tests/test-shards.py`](../tests/test-shards.py)）：** 对热点包（`./internal/daemon`、`./internal/tui`，以及单独指定时的 `./internal/daemon/backend/pi/runtime` 或 `./internal/daemon/backend/codex`）仅编译一次，再依据 `GOCACHE/mogu-shards` 中的历史耗时均衡拆分顶层测试（缓存只做负载均衡，不决定跑哪些用例）。排查测试顺序依赖时，传入 `JOBS=1`（如 `make test JOBS=1`）关闭分片。
- **CPU 预算（[`tests/local-cpu.sh`](../tests/local-cpu.sh)）：** Linux 上有 `taskset` 时，Make 构建、测试和 Web E2E 默认使用当前允许的前 `ceil(available/2)` 个逻辑 CPU，并以 `nice -n 10` 降优先级运行，且不扩大已有亲和掩码。可用 `MOGU_CPUS=4` 或 `MOGU_CPUS=all` 覆盖。直接调用 `go` 会绕过该包装，需要限核时用 `bash tests/local-cpu.sh go ...`。

## CI 与本地复现

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) 在向 `main` 分支和 `v*` 标签 `push`、向 `main` 提交 `pull_request` 以及手动 `workflow_dispatch`（可选 `stress` 布尔开关）时触发。PR 会自动取消被新提交取代的旧运行，并按改动路径过滤任务（`docs`、`test`、`web` 及其中的 `e2e`），跳过无关检查；`main`、`v*` 标签和手动触发执行完整标准流程：

- `docs` — 安装 `lua5.4` 并执行 `python3 tests/check-docs.py`。
- `test` — 执行 `gofmt -l .`、`make build test-infra MOGU_CPUS=all`、`go vet ./...`、`make test-race MOGU_CPUS=all` 与 `bash tests/first-run.sh`。
- `web` — 使用 Node 22 执行 `npm ci`、`npm test`、`npm run build`，触发 `e2e` 时用运行器自带 Chrome 执行 `MOGU_E2E_SHOTS=0 MOGU_CPUS=all npm run e2e`。
- `stress` — 仅在 `workflow_dispatch` 勾选 `stress` 时执行 `make test-stress MOGU_CPUS=all`。

在仓库根目录打开**独立的 Bash**，在同一 shell 中复现 Go 侧 CI 检查（需要本地套接字与支持属主核验的 Linux 文件系统）：

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
make build test-infra
go vet ./...
make test-race
```

Go 依赖缓存就绪后，在**未加载沙箱的独立 shell** 中执行 `bash tests/first-run.sh`。它离线运行（`GOPROXY=off`），分别验证 `pi`、`codex` 和 `pi,codex --default codex` 三种配置下的 `mogud init --backend`、`mogud doctor` 与首条模拟回复。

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
# 全量套件（与 CI 范围一致，关闭截图）
MOGU_E2E_SHOTS=0 npm run e2e

# 关键回归子集（串行）
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs

# 单文件或双后端路由套件
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

- **调度与隔离规则：** 全量运行时，`e2e-schedule.sh` 先独占运行 `codex-live.spec.mjs`，再将耗时较长的套件提前排入最多 `MOGU_E2E_JOBS` 个并发沙箱。命令行指定文件时，`context.spec.mjs`、`codex-live.spec.mjs` 和 `multi-backend.spec.mjs`（`--routes`）必须单独运行，不可与其他文件合并传入；若同时选中多个文件且包含 `worker.spec.mjs`、`tools.spec.mjs`、`journey.spec.mjs` 或 `summary.spec.mjs`，`e2e.sh` 会自动将每个文件隔离到独立的串行沙箱中运行。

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

- **偶发故障排查：** 固定 `MOGU_CPUS`（如 `make verify MOGU_CPUS=8`）保持一致负载；用 `make test JOBS=1` 排查分片与测试顺序敏感性；用 `make test-stress PKG=... RUN=... REPEAT=10` 做定向高频 `-race` 复跑。保留首次失败的日志与诊断目录（`MOGU_KEEP_E2E=1`），证据不足时如实标记未确认，切勿将复跑通过当作原失败已消失。
