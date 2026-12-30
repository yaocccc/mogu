# 测试与验证

[文档](../README.md#文档) · [贡献指南](../CONTRIBUTING.zh-CN.md) · [English](testing.md)

日常改动先运行 `make test`。除非另有说明，命令都在仓库根目录执行。[安全使用沙箱](#沙箱隔离) · [Web 测试](#web-测试与-e2e) · [复现 CI](#ci-与本地复现) · [排查偶发故障](#基准测试与偶发故障排查)

## 验证策略

本地 `make test` 与 PR CI 共用 [`tests/test-plan.py`](../tests/test-plan.py)。只跑受影响的检查；没有相关变化，不重复运行已通过的检查。断言可观察结果，涉及投递还要核对顺序、次数、回执和写入。保留首次失败证据，不要削弱断言或盲目重试。

| 场景 | 命令 | 执行内容与触发时机 |
| --- | --- | --- |
| 日常开发与 PR | `make test`（多笔提交用 `make test BASE=main`） | [`tests/test-changed.sh`](../tests/test-changed.sh) 按 Git 差异（含未跟踪文件、删除及重命名两侧）自动选择文档、测试设施、Go、首次启动、Web 与 E2E |
| 预览测试计划 | `make test PLAN=1`（可配 `BASE=main`） | 仅输出所选检查与原因，不执行测试 |
| 定向调试 | `make test PKG=./internal/proto RUN=TestApply RACE=1` | 直接经 [`tests/go-test.sh`](../tests/go-test.sh) 在隔离沙箱中跑指定 Go 包或用例；Web 可在 `web/` 跑单文件 Vitest 或 `e2e/*.spec.mjs` |
| 全量验证兜底 | `make verify` | 测试设施改动、发布前、`main` 与定时 CI 使用；[`tests/verify.py`](../tests/verify.py) 运行 `gofmt`、`go vet`、文档、设施自测、Web 单测与构建、`first-run`、全量 Go `-race` 与全量 E2E，并共享本轮私有构建产物（构建失败直接阻塞下游，不回退旧产物）；忽略 `PKG`、`RUN`、`JOBS`、`RACE`、`BASE`、`E2E`、`PLAN`、`MOGU_E2E_JOBS` |
| 压测与高频复跑 | `make test-stress` | [`tests/test-stress.sh`](../tests/test-stress.sh) 开启 `MOGU_STRESS=1` 运行 9 个指定 Go `-race` 用例、并发图片测试（两张各 5 MiB，需 Web 依赖）与重型 E2E；设 `PKG=... RUN=... REPEAT=10` 仅复跑 Go（零命中报错） |
| 免账号沙箱试跑 | `make dev` | 在临时沙箱构建 `mogu` 与 `mogud`，以模拟 Pi 启动回环 daemon（终端下打开 TUI，非交互时跑 `mogud doctor` 与 `mogu --check`） |

### 常用参数、分片与 CPU 预算

| 变量 | 作用 |
| --- | --- |
| `PLAN` | `PLAN=1` 仅预览 `make test` 计划与原因，不执行 |
| `BASE` | `make test` 的 `git merge-base` 基线（默认 `HEAD`，多笔提交分支用 `BASE=main`） |
| `PKG` / `RUN` | 定向 Go 包模式（如 `./internal/daemon`、`./internal/tui/...`）与 `-run` 正则筛选 |
| `RACE` | `1` 强制开启 `-race`，`0` 关闭；留空由 `make test` 按并发与生命周期改动自动决定 |
| `E2E` | `0` 跳过受影响的浏览器 E2E；`1` 或留空（默认）按计划执行受影响的 `e2e/*.spec.mjs` |
| `REPEAT` | `make test-stress` 定向 `-race -count=N` 复跑的正整数次数 |
| `JOBS` | `go-test.sh` 分片并发度（`1..32`）；排查顺序敏感时传 `JOBS=1` 关闭分片 |
| `MOGU_CPUS` | `local-cpu.sh` 逻辑 CPU 上限（正整数或 `all`） |
| `MOGU_E2E_JOBS` | `e2e.sh` 并发浏览器沙箱数（`1..8`，默认随 `MOGU_CPUS` 缩放，上限 `6`） |
| `MOGU_E2E_SHOTS` | `0` 关闭可选 E2E 截图；`1`（默认）输出至 `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` | `MOGU_KEEP_E2E=1` 在成功时也保留完整沙箱 |
| `MOGU_CHROMIUM` | Chromium/Chrome 可执行文件路径（覆盖 Playwright 本地缓存） |

- **测试设施自测（[`tests/test-infra.sh`](../tests/test-infra.sh)）：** 校验 Shell 语法、Go 执行、选择规划、编排、浏览器调度与沙箱清理，不启动浏览器；设施脚本改动和 `make verify` 自动包含。
- **Go 分片（[`tests/go-test.sh`](../tests/go-test.sh)、[`tests/test-shards.py`](../tests/test-shards.py)）：** 热点包（`./internal/daemon`、`./internal/tui`，以及单独指定的 `./internal/daemon/backend/pi/runtime` 或 `./internal/daemon/backend/codex`）仅编译一次，再按 `GOCACHE/mogu-shards` 历史耗时均衡拆片（缓存仅做负载均衡，不决定用例集合）。
- **CPU 预算（[`tests/local-cpu.sh`](../tests/local-cpu.sh)）：** Linux 有 `taskset` 时，交互式检查默认用 `ceil(available/2)` 核、`nice -n 10`；超过两核时 `make verify` 预留 `ceil(available/8)` 核，其余以 `nice -n 5` 运行；预算不超过四核时先跑完 Web 单测再启动构建。`MOGU_CPUS` 不扩大原有亲和掩码。

### 自动选择与回退规则

- **Go 包范围：** 生产改动跑所属整包及 `go list` 查出的传递反向依赖整包（依赖分析失败回退 `./...`）；仅改测试不扩反向依赖。除非所有 Go 改动都满足精确用例条件，否则保留 `./internal/archtest`。
- **精确用例：** 仅 `*_test.go` 函数体改动有资格缩小范围，需由 Go AST 确定普通测试或从测试专用辅助函数追溯到调用方。单用例用锚定 `go test -run` 并核验同名测试启动，多用例逐一核对测试二进制列表；缺名回退整包，测试失败直接上报不重试。
- **自动 `-race`：** `internal/daemon`、`internal/daemon/backend/pi`、`internal/daemon/backend/codex` 的生产改动，以及 `internal/daemon` 下以 `route_`、`binding_`、`logical_` 开头的生命周期测试默认启用 `-race`；其余按并发/生命周期包与改动前后的同步操作判定，不自动扩散到所有反向依赖。
- **Web 单测、类型与 E2E：** 单源文件改动由 [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) 在同一次 Vitest 运行中合并关联测试与显式守卫（`security.test.ts`、`backend-boundary.test.ts`、`themes.test.ts`，缺守卫即失败）；多源文件或无匹配时跑全部单测。本地 `npm run typecheck` 仅在拿到非阻塞 `flock` 锁时复用 `node_modules` 增量分析，否则无缓存运行。E2E 按映射选套件，未映射的 `web/src/` 改动或映射套件缺失时跑全部 E2E。

## 沙箱隔离

严禁调用真实模型、读取个人凭据或会话、访问真实额度接口，或干扰本机正在运行的后台服务（`mogud`）。所有验证必须隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME`。

- **沙箱脚本（[`tests/e2e-env.sh`](../tests/e2e-env.sh)）：** 必须在独立 Bash 中 `source`（同一 shell 重复加载会报错）。脚本清空调用方导出的环境变量，仅保留 Go 缓存（`GOCACHE`、`GOMODCACHE`）和浏览器/沙箱开关（`MOGU_KEEP_E2E`、`MOGU_CHROMIUM`、`PLAYWRIGHT_BROWSERS_PATH`、`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD`）；创建私有 `/tmp/mogu-e2e.*`（`MOGU_E2E`），隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME`、`CLAUDE_CONFIG_DIR` 与 XDG 目录，并将 `PI_BIN` 指向 `tests/fake_rpc.py`。除非夹具主动创建，否则不建 `CODEX_HOME`，防止纯 Pi 测试误发现本机 Codex。
- **沙箱 daemon 启停：** `mogu_daemon_start` 启动沙箱副本 `mogud` 监听 `127.0.0.1:0`，固定附带 `--no-plan-usage`（不透传任意参数）。`mogu_daemon_stop` 经 [`tests/e2e-stop.py`](../tests/e2e-stop.py) 核验 Linux `pidfd` 及 `/proc/<pid>/exe`、`/proc/<pid>/cwd`、`PPid`，避免 PID 复用误杀外部 daemon。
- **留证与清理：** 成功时自动清理；失败时删去二进制、缓存和状态目录，仅保留顶层 `*.log`、`*.err`、`*.out`、`*.txt`、`wire.jsonl` 和 `shots/`。需要额外清理子进程时覆盖 `mogu_e2e_stop`，不要覆盖 `EXIT` 钩子，也不要停启非本次测试启动的 daemon。

| 假后端 | 用途 |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | 确定性 Pi JSONL RPC 夹具（不调用真实 Pi、模型或工具） |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | 离线 Codex App Server JSONL 对端（拒绝在 `/tmp/mogu-e2e.*` 外运行） |
| [`tests/fake_agy_acp.py`](../tests/fake_agy_acp.py) | 离线 Antigravity CLI（`agy models` 与 `agy acp` JSON-RPC 2.0）夹具，在隔离目录下写入 SQLite + Protobuf 会话 |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | 最小空白 Pi RPC 夹具（首条提示前仅写会话头与设置，拒绝未知模型） |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | 进程内假后端驱动，用于单测与执行层测试（可控 ID、能力声明、空闲核验错误注入） |

## Web 测试与 E2E

`web/` 是独立 npm 工程，[`web/package.json`](../web/package.json) 要求 Node.js `^22.22.2 || ^24.15.0 || >=26.0.0`（CI 使用 Node 22）。纯 Go 构建 `mogu` 与不内嵌 Web 的 `mogud` 不需要 Node；`make build` 内嵌 Web 产物需 Node.js 和 npm。从仓库根目录开始：

```sh
cd web
npm ci
npm test                 # Vitest 单元测试（含 contract.test.ts 与 backend-boundary.test.ts）
npm run typecheck        # vue-tsc --noEmit（仅类型检查）
npm run build            # vue-tsc --noEmit && vite build
```

- **协议与边界守卫：** `internal/proto/gen_ts_test.go` 的 `TestWebProtocolTypesUpToDate` 校验 `web/src/protocol/types.generated.ts` 是否与 Go 定义同步（过期时在仓库根目录跑 `go generate ./internal/proto`）。`web/tests/contract.test.ts` 校验协议常量、RPC/事件映射与字段约束；`web/tests/backend-boundary.test.ts` 禁止后端或提供方名称进入客户端代码和文案。
- **浏览器 E2E（[`web/scripts/e2e.sh`](../web/scripts/e2e.sh)、[`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh)）：** 优先复用本地 Playwright Chromium 缓存或 `MOGU_CHROMIUM`，不会下载浏览器。未传入本轮产物时仅构建一次 `mogud` 与 Vite 产物（多沙箱并发前预建共享 RPC 夹具），然后为每个选中文件分配独立沙箱 daemon 与浏览器：先独占跑完 `codex-live.spec.mjs`，其余耗时较长的套件优先排入最多 `MOGU_E2E_JOBS` 个并发沙箱。因此需要装插件、重启 daemon 或自定义配置的套件（`worker.spec.mjs`、`tools.spec.mjs`、`journey.spec.mjs`、`summary.spec.mjs`、`plugin-actions.spec.mjs`、`codex-live.spec.mjs`、`multi-backend.spec.mjs`）可与其他文件自由组合传入。在 `web/` 下执行：

```bash
# 全量套件（与 CI 全量一致，关闭截图）
MOGU_E2E_SHOTS=0 npm run e2e

# 关键回归子集
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs

# 单文件或双后端路由套件
npm run e2e -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes
```

## CI 与本地复现

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) 在 `push`（`main` 与 `v*` 标签）、向 `main` 提交 `pull_request`、每日 `schedule` 及手动 `workflow_dispatch`（可选 `stress`）时运行。PR 自动取消过时运行并按改动增量执行；`main`、`v*`、定时任务、手动触发及 `ci.yml` 改动切为全量门禁：

- `plan`：PR 运行 `tests/test-plan.py --range <base>...HEAD --no-go-list` 计算作业开关并写入摘要；非 PR 设为 `mode=full`。
- `docs`：安装 `lua5.4` 并执行 `python3 tests/check-docs.py`。
- `test`：全量跑 `tests/verify.py --only go`；PR 跑 `tests/test-changed.sh --range <base>...HEAD --only infra,go,first-run --ci-go-checks`（含受影响的 `gofmt` 与 `go vet`）。
- `web`：Node 22 安装 `npm ci`；全量跑 `tests/verify.py --only web`；PR 跑 `tests/test-changed.sh --range <base>...HEAD --only web,e2e --ci-web-build`。
- `stress`：仅手动勾选 `stress` 时跑 `make test-stress MOGU_CPUS=all`。

本地复现（需本地套接字与支持属主核验的 Linux 文件系统）：

```bash
# 复现当前分支 PR 增量验证（加 PLAN=1 先预览）
make test BASE=main

# 复现 main / 定时 / 发布前全量验证（日志在私有 /tmp/mogu-verify-*）
make verify

# 单独验证离线首跑（GOPROXY=off，在未加载沙箱的新 shell 中执行）
bash tests/first-run.sh
```

`tests/first-run.sh` 只构建一次二进制，然后在独立沙箱中并行验证 `pi`、`codex`、`agy` 与 `codex,pi` 的 `mogud init --backend`、`mogud doctor` 与首条模拟回复。

## PTY 与多后端集成检查

如需手动对终端（TUI）做 PTY 截图检查，在仓库根目录另开 Bash 运行 [`tests/ptyshot/main.go`](../tests/ptyshot/main.go)（最后一张截图完成前保持 daemon 运行）：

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

以下专项脚本不在 `make verify` 内，均从仓库根目录执行，各自创建隔离沙箱并使用假进程与已缓存 Go 依赖：

| 命令 | 验证范围 | 附加要求 |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | 自动发现、跨实例发送与冷重开 | Go、Python |
| `bash tests/multi-backend-e2e.sh` | 封装 `tests/multi-backend/cross-client.sh --section-one`：TUI 与 Chromium 跨实例交接、隐私探针、重启后冷重开 | Web 依赖、`MOGU_CHROMIUM`（默认 `/usr/bin/google-chrome-stable`） |
| `bash tests/multi-backend/cross-client.sh` | 双后端 TUI 与 Chromium 跨客户端完整套件 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | 离线备份、损坏与高版本索引拒启、回退至 `3c1007f` 演练 | 含 `3c1007f` 的 Git 历史及其构建依赖 |
| `bash tests/multi-backend/trace/retention.sh` | 远端写者交接期间 Chromium 与 PTY 状态保持 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY 路由、重启草稿保留、`--session` 打开原生文件、Pi 思考等级、长历史自动加载 | Go、Python |

## 基准测试与偶发故障排查

在隔离 Bash 中固定迭代次数并通过 `bash tests/local-cpu.sh` 运行基准，在同一机器上比较 `ns/op` 与 `B/op`（性能对比时同步跑保留快照与补丁还原的 `-race` 测试）：

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

`BenchmarkTranscriptStreaming` 对比 50/100 轮对话下无缓存与缓存模式的 TUI 渲染；`BenchmarkMultiBackendColdOpenPi` 测量冷开 800 条消息 Pi 会话的耗时。

排查偶发故障时：固定 `MOGU_CPUS`（如 `make verify MOGU_CPUS=8`）保持负载一致；用 `make test PKG=./internal/daemon JOBS=1` 检查顺序敏感；用 `make test-stress PKG=... RUN=... REPEAT=10` 高频 `-race` 复跑；用 `MOGU_KEEP_E2E=1` 保留首次失败日志与沙箱。证据不足时如实标为未确认，不把复跑通过当成根因已修复。

## 遗留问题与验收条件

下列项目不由常规 CI 覆盖。实机验收只接受另行授权、使用隔离测试数据取得的脱敏证据：

- **Antigravity CLI 的 Mogu MCP 接入（阻塞）。** 1.6.4 离线测试在取消请求后的 SQLite WAL 中发现了合成请求头标记，保持 `mcpServers` 为空。启用前须在与真实服务边界等价的隔离测试中确认：原生存储、WAL、分叉、备份和日志均无合成请求头值，且写者退出后授权失效；原生 `ask_question` 不能证明 Mogu MCP 可用。
- **模型列表与侧栏标题（待实机验收）。** 在已登录测试环境中核对 `agy models` 输出与耗时，确认新草稿在 6 秒预算内展示可选模型；用无名称、预览已变化的多轮短文本会话，核对重启后未打开、打开与重连时均显示首条输入，且列表查询不启动写者。
- **[工具开关](configuration.zh-CN.md#antigravity-cli-工具开关)（待端到端验收）。** 1.6.4 已离线验证五个精确工具名，`manage_task` 与 `search_web` 来自 CLI 内置迁移指南；隔离测试已覆盖待生效偏好、自定义名称、TUI/Web 确认、备份冲突及新建/恢复写者快照。仍须在获授权环境中逐项核对实际 `toolCall.name` 与 Hook 触发（含卸载后复查）；`PreToolUse` 失败不保证拒绝执行。
- **本地架构检查（环境注意事项）。** `TestBackendBoundaries` 会扫描 `bin/` 下被 Git 忽略的临时 Go 源文件；若仅本地工作区失败而干净副本通过，应核对报错路径并将临时生成移出仓库，不要放宽守卫。
