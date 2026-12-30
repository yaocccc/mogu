# 测试与验证 / Testing and verification

## 简体中文

[English](#english) · [文档](../README.md#文档) · [贡献指南](../CONTRIBUTING.md)

日常改动先运行 `make test`。除另有说明外，命令均在仓库根目录执行。[沙箱隔离](#沙箱隔离) · [Web 测试与 E2E](#web-测试与-e2e) · [CI 与本地复现](#ci-与本地复现) · [基准与故障排查](#基准测试与偶发故障排查)

### 验证策略

本地 `make test` 与 PR CI 共用 [`tests/test-plan.py`](../tests/test-plan.py)，只跑受影响的检查，不重复已通过且无相关变化的测试。行为验证断言可观察结果，投递路径还要核对顺序、次数、回执与写入；保留首次失败证据，不要削弱断言或盲目重试。

| 场景 | 命令 | 覆盖范围 |
| --- | --- | --- |
| 日常开发与 PR | `make test`（多笔提交加 `BASE=main`） | [`tests/test-changed.sh`](../tests/test-changed.sh) 按 Git 差异（含未跟踪、删除及重命名两侧）选择文档、测试设施、Go、首次启动、Web 与 E2E |
| 预览测试计划 | `make test PLAN=1`（可配 `BASE=main`） | 仅打印将运行的检查与原因，不执行 |
| 定向调试 | `make test PKG=./internal/proto RUN=TestApply RACE=1` | 经 [`tests/go-test.sh`](../tests/go-test.sh) 在沙箱中跑指定 Go 范围；Web 可在 `web/` 跑单文件 Vitest 或 `e2e/*.spec.mjs` |
| 全量门禁兜底 | `make verify` | 设施改动、发布前、`main` 与定时 CI 使用；[`tests/verify.py`](../tests/verify.py) 运行 `gofmt`、`go vet`、文档、设施自测、Web 单测与构建、`first-run`、全量 Go `-race` 与全量 E2E |
| 压测与高频复跑 | `make test-stress` | [`tests/test-stress.sh`](../tests/test-stress.sh) 开启 `MOGU_STRESS=1` 跑 9 个 Go `-race` 压测用例、双 5 MiB 图片测试（需 Web 依赖）与重型 E2E；加 `PKG=... RUN=... REPEAT=10` 仅复跑 Go（零命中报错） |

`make verify` 共享本轮私有构建产物，构建失败会直接阻塞下游而不回退旧产物，并忽略 `PKG`、`RUN`、`JOBS`、`RACE`、`BASE`、`E2E`、`PLAN` 与 `MOGU_E2E_JOBS`。免账号沙箱试跑（`make dev`）见[构建与免账号体验](../CONTRIBUTING.md#构建与免账号体验)。

#### 参数、分片与 CPU 预算

| 变量 | 作用 |
| --- | --- |
| `PLAN` / `BASE` | `PLAN=1` 仅预览计划；`BASE` 指定 `git merge-base` 基线（默认 `HEAD`，分支用 `BASE=main`） |
| `PKG` / `RUN` / `RACE` | 定向 Go 包模式、`-run` 正则与竞态开关（`1` 开、`0` 关，留空自动判定） |
| `E2E` | `0` 跳过受影响的浏览器 E2E；`1` 或留空按计划运行 |
| `REPEAT` / `JOBS` | `test-stress` 的 `-race -count=N` 次数；`go-test.sh` 分片并发度（`1..32`，`JOBS=1` 关闭分片） |
| `MOGU_CPUS` | `local-cpu.sh` 逻辑 CPU 上限（正整数或 `all`，不扩大现有亲和掩码） |
| `MOGU_E2E_JOBS` / `MOGU_E2E_SHOTS` | `e2e.sh` 并发沙箱数（`1..8`，随 `MOGU_CPUS` 缩放，上限 `6`）；`0` 关截图，`1` 写入 `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` / `MOGU_CHROMIUM` | `1` 成功也保留沙箱；指定 Chromium/Chrome 路径以覆盖 Playwright 本地缓存 |

- **设施自测（[`tests/test-infra.sh`](../tests/test-infra.sh)）：** 校验 Shell 语法、Go 执行、选择规划、编排、浏览器调度与沙箱清理（不启浏览器）；设施脚本改动和 `make verify` 自动包含。
- **Go 分片（[`tests/go-test.sh`](../tests/go-test.sh)、[`tests/test-shards.py`](../tests/test-shards.py)）：** 热点包（`./internal/daemon`、`./internal/tui`，以及单独指定的 `./internal/daemon/backend/pi/runtime`、`./internal/daemon/backend/codex`）编译一次后按 `GOCACHE/mogu-shards` 历史耗时拆片（缓存不决定用例集合）。
- **CPU 预算（[`tests/local-cpu.sh`](../tests/local-cpu.sh)）：** Linux 有 `taskset` 时，交互式检查默认用 `ceil(available/2)` 核（`nice -n 10`）；超两核时 `make verify` 预留 `ceil(available/8)` 核（`nice -n 5`），预算不超四核时先跑完 Web 单测再构建。

#### 自动选择与回退规则

- **Go 包与用例：** 生产改动跑所属整包及 `go list` 传递反向依赖（分析失败回退 `./...`），仅改测试不扩反向依赖；未全部命中精确用例时保留 `./internal/archtest`。仅 `*_test.go` 函数体改动可经 AST 缩到具体用例，缺名回退整包，失败不重试。
- **自动 `-race`：** `internal/daemon`、`internal/daemon/backend/pi`、`internal/daemon/backend/codex` 的生产改动，`internal/daemon` 下 `route_*`/`binding_*`/`logical_*` 生命周期测试，以及并发或同步改动自动开启 `-race`，不扩散到全部反向依赖。
- **Web 与 E2E：** 单源文件改动经 [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) 合并关联单测与显式守卫（`security.test.ts`、`backend-boundary.test.ts`、`themes.test.ts`，缺守卫即报错），多源文件或无匹配跑全量单测；未映射的 `web/src/` 改动或映射套件缺失时跑全量 E2E。

### 沙箱隔离

严禁调用真实模型、读取个人凭据或会话、访问真实额度接口，或干扰本机正在运行的后台服务（`mogud`）。所有测试必须隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME`。

- **沙箱脚本（[`tests/e2e-env.sh`](../tests/e2e-env.sh)）：** 必须在独立 Bash 中 `source`（同一 shell 重复加载报错）。脚本清空导出环境变量，仅保留 Go 缓存与浏览器/沙箱开关，在私有 `/tmp/mogu-e2e.*`（`MOGU_E2E`）下隔离 `HOME`、状态与 XDG 目录，并将 `PI_BIN` 指向 `tests/fake_rpc.py`。未主动创建时不建 `CODEX_HOME`，防止纯 Pi 测试误发现本机 Codex。
- **安全启停：** `mogu_daemon_start` 启动沙箱 `mogud` 监听 `127.0.0.1:0` 且固定附带 `--no-plan-usage`（不透传任意参数）；`mogu_daemon_stop` 经 [`tests/e2e-stop.py`](../tests/e2e-stop.py) 核验 Linux `pidfd` 及 `/proc/<pid>/exe`、`/proc/<pid>/cwd`、`PPid`，避免 PID 复用误杀外部 daemon。
- **留证与清理：** 成功自动清理；失败仅保留顶层 `*.log`、`*.err`、`*.out`、`*.txt`、`wire.jsonl` 与 `shots/`。清理额外子进程请覆盖 `mogu_e2e_stop`，不要覆盖 `EXIT` 钩子。

| 假后端 | 用途 |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | 确定性 Pi JSONL RPC 夹具（无真实模型或工具调用） |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | 离线 Codex App Server 对端（拒绝在 `/tmp/mogu-e2e.*` 外运行） |
| [`tests/fake_agy_acp.py`](../tests/fake_agy_acp.py) | 离线 Antigravity CLI（`agy models`/`agy acp`）夹具，写入隔离 SQLite + Protobuf 会话 |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | 最小空白 Pi RPC 夹具（首条提示前仅写会话头与设置，拒绝未知模型） |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | 进程内假驱动，用于单测与执行层测试（可控 ID、能力声明、空闲核验错误注入） |

### Web 测试与 E2E

`web/` 是独立 npm 工程，[`web/package.json`](../web/package.json) 要求 Node.js `^22.22.2 || ^24.15.0 || >=26.0.0`（CI 用 Node 22）。`go install` 使用预构建的 Web，无需 Node；`make build` 从源码构建 Web，需要 Node.js 和 npm。从仓库根目录开始：

```sh
cd web
npm ci
npm test                 # Vitest 单测（含 contract.test.ts 与 backend-boundary.test.ts）
npm run typecheck        # vue-tsc --noEmit（仅类型检查）
npm run build            # vue-tsc --noEmit && vite build
```

- **协议与边界守卫：** `internal/proto/gen_ts_test.go` 的 `TestWebProtocolTypesUpToDate` 核对 `web/src/protocol/types.generated.ts`（过期时在仓库根目录跑 `go generate ./internal/proto`）；`web/tests/contract.test.ts` 与 `web/tests/backend-boundary.test.ts` 分别守护协议映射与后端名称边界。
- **浏览器调度（[`web/scripts/e2e.sh`](../web/scripts/e2e.sh)、[`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh)）：** 复用本地 Playwright Chromium 缓存或 `MOGU_CHROMIUM`，绝不下载浏览器。仅构建一次 `mogud` 和 Vite 产物，再为每个选中文件分配独立沙箱（`codex-live.spec.mjs` 先独占执行，其余按 `MOGU_E2E_JOBS` 并发），因此任意套件都可自由组合传入。在 `web/` 下执行：

```bash
MOGU_E2E_SHOTS=0 npm run e2e         # 全量套件（与 CI 一致，关闭截图）
npm run e2e -- e2e/smoke.spec.mjs    # 单个或多个指定套件
bash scripts/e2e.sh --routes         # 双后端路由套件
```

### CI 与本地复现

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) 在 `push`（`main` 与 `v*` 标签）、向 `main` 提交 `pull_request`、每日 `schedule` 及手动 `workflow_dispatch`（可选 `stress`）触发。PR 取消过时运行并按改动增量执行，其余触发及 `ci.yml` 改动切为全量门禁：

- `plan` / `docs`：PR 调 `tests/test-plan.py --no-go-list` 计算作业开关（非 PR 为 `mode=full`）；`docs` 装 `lua5.4` 并跑 `python3 tests/check-docs.py`。
- `test` / `web`：全量分别跑 `tests/verify.py --only go|web`；PR 分别跑 `tests/test-changed.sh --only infra,go,first-run --ci-go-checks`（含 `gofmt`/`go vet`）与 `--only web,e2e --ci-web-build`（Node 22 + `npm ci`）。`v*` 标签还会跑 `make check-release-web`，核对内嵌资源与源码。
- `stress`：仅手动勾选 `stress` 时跑 `make test-stress MOGU_CPUS=all`。

本地复现（需本地套接字与支持属主核验的 Linux 文件系统）：

```bash
make test BASE=main      # 复现分支 PR 增量验证（加 PLAN=1 预览）
make verify              # 复现全量门禁（日志在私有 /tmp/mogu-verify-*）
bash tests/first-run.sh  # 单独离线首跑（GOPROXY=off，未加载沙箱的新 shell）
```

`tests/first-run.sh` 构建一次二进制后，在独立沙箱中并行验证 `pi`、`codex`、`agy` 与 `codex,pi` 的 `mogud init --backend`、`mogud doctor` 与首条模拟回复。

### PTY 与多后端集成检查

手动做终端（TUI）PTY 截图时，在仓库根目录另开 Bash 运行 [`tests/ptyshot/main.go`](../tests/ptyshot/main.go)（截图完成前保持 daemon 运行）：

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

以下专项脚本不在 `make verify` 内，均在仓库根目录执行，各自新建隔离沙箱并使用假进程与已缓存 Go 依赖：

| 命令 | 验证范围 | 附加要求 |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | 自动发现、跨实例发送与冷重开 | Go、Python |
| `bash tests/multi-backend-e2e.sh` | 封装 `cross-client.sh --section-one`：TUI 与 Chromium 跨实例交接、隐私探针、重启冷重开 | Web 依赖、`MOGU_CHROMIUM`（默认 `/usr/bin/google-chrome-stable`） |
| `bash tests/multi-backend/cross-client.sh` | 双后端 TUI 与 Chromium 跨客户端完整套件 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | 离线备份、损坏与高版本索引拒启、回退至 `3c1007f` 演练 | 含 `3c1007f` 的 Git 历史及构建依赖 |
| `bash tests/multi-backend/trace/retention.sh` | 远端写者交接期间 Chromium 与 PTY 状态保持 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY 路由、重启草稿保留、`--session` 打开原生文件、Pi 思考等级、长历史加载 | Go、Python |

### 基准测试与偶发故障排查

在隔离 Bash 中通过 `bash tests/local-cpu.sh` 固定迭代次数运行基准，同机对比 `ns/op` 与 `B/op`（同步跑保留快照与补丁还原的 `-race` 测试）：

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

前者对比 50/100 轮对话下无缓存与缓存模式的 TUI 渲染，后者测量冷开 800 条消息 Pi 会话的耗时。

排查偶发故障：固定 `MOGU_CPUS`（如 `make verify MOGU_CPUS=8`）稳定负载；用 `make test PKG=./internal/daemon JOBS=1` 检查顺序敏感；用 `make test-stress PKG=... RUN=... REPEAT=10` 高频 `-race` 复跑；用 `MOGU_KEEP_E2E=1` 保留首次失败现场。证据不足时标为未确认，不把复跑通过当成根因已修复。

### 遗留问题与验收条件

下列项目不由常规 CI 覆盖，实机验收只接受另行授权、用隔离测试数据取得的脱敏证据：

- **Antigravity CLI 的 Mogu MCP 接入（阻塞）。** 1.6.4 离线测试在取消请求后的 SQLite WAL 中检出合成请求头标记，保持 `mcpServers` 为空。启用前须在与真实边界等价的隔离测试中确认原生存储、WAL、分叉、备份与日志均无合成请求头值，且写者退出后授权失效；原生 `ask_question` 不能证明 Mogu MCP 可用。
- **模型列表与侧栏标题（待实机验收）。** 在已登录测试环境核对 `agy models` 输出与耗时，确认新草稿在 6 秒内展示可选模型；用无名称、预览已变化的多轮短文本会话，核对重启后未打开、打开与重连时均显示首条输入，且列表查询不启动写者。
- **[工具开关](configuration.md#antigravity-cli-工具开关)（待端到端验收）。** 1.6.4 已离线验证五个精确工具名，`manage_task` 与 `search_web` 来自内置迁移指南；仍须在授权环境核对实际 `toolCall.name` 与 Hook 触发（含卸载后复查），`PreToolUse` 失败不保证拒绝执行。
- **本地架构检查（环境注意事项）。** `TestBackendBoundaries` 会扫描 `bin/` 下被 Git 忽略的临时 Go 源文件；若仅本地工作区失败而干净副本通过，应核对路径并将临时生成移出仓库，不要放宽守卫。

## English

<a id="testing-and-verification"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Contributing](../CONTRIBUTING.md#english)

Start with `make test` for daily changes. Run commands from the repository root unless noted. [Sandbox isolation](#sandbox-isolation) · [Web tests and E2E](#web-tests-and-e2e) · [CI and local reproduction](#ci-and-local-reproduction) · [Benchmarks and flake triage](#benchmarks-and-flake-triage)

### Verification strategy

Local `make test` and PR CI share [`tests/test-plan.py`](../tests/test-plan.py) to run only affected checks without repeating unchanged passing suites. Assert observable outcomes and, for delivery paths, verify order, counts, receipts, and writes. Keep first-failure evidence; never weaken assertions or retry blindly.

| Scenario | Command | Coverage |
| --- | --- | --- |
| Daily editing and PRs | `make test` (add `BASE=main` across commits) | [`tests/test-changed.sh`](../tests/test-changed.sh) selects docs, infra, Go, first-run, Web, and E2E from the Git diff (including untracked files, deletions, and both sides of renames) |
| Preview test plan | `make test PLAN=1` (optional `BASE=main`) | Prints selected checks and reasons without executing |
| Targeted debugging | `make test PKG=./internal/proto RUN=TestApply RACE=1` | Runs the requested Go scope via [`tests/go-test.sh`](../tests/go-test.sh) in a sandbox; for Web, run a single Vitest file or `e2e/*.spec.mjs` under `web/` |
| Full safety net | `make verify` | Use for test-infra edits, releases, `main`, and scheduled CI; [`tests/verify.py`](../tests/verify.py) runs `gofmt`, `go vet`, docs, infra self-tests, Web unit + build, `first-run`, full Go `-race`, and full E2E |
| Stress and repeat | `make test-stress` | [`tests/test-stress.sh`](../tests/test-stress.sh) runs with `MOGU_STRESS=1` across 9 Go `-race` cases, the dual 5 MiB image test (needs Web deps), and heavy E2E; add `PKG=... RUN=... REPEAT=10` for Go-only repeats (empty matches fail) |

`make verify` shares this run’s private build artifacts, blocking downstream checks on build failure rather than reusing stale output, and ignores `PKG`, `RUN`, `JOBS`, `RACE`, `BASE`, `E2E`, `PLAN`, and `MOGU_E2E_JOBS`. For the account-free sandbox demo (`make dev`), see [Build and try without an account](../CONTRIBUTING.md#build-and-try-without-an-account).

<a id="make-targets-and-cpu-budget"></a>

#### Options, sharding, and CPU budget

| Variable | Effect |
| --- | --- |
| `PLAN` / `BASE` | `PLAN=1` previews the plan only; `BASE` sets the `git merge-base` ref (default `HEAD`; `BASE=main` for branch commits) |
| `PKG` / `RUN` / `RACE` | Targeted Go package pattern, `-run` regex, and race flag (`1` on, `0` off, unset = auto) |
| `E2E` | `0` skips affected browser E2E; `1` or unset runs planned specs |
| `REPEAT` / `JOBS` | `-race -count=N` repeats in `test-stress`; `go-test.sh` shard concurrency (`1..32`; `JOBS=1` disables sharding) |
| `MOGU_CPUS` | Logical CPU limit for `local-cpu.sh` (positive integer or `all`; never widens existing affinity) |
| `MOGU_E2E_JOBS` / `MOGU_E2E_SHOTS` | Concurrent `e2e.sh` sandboxes (`1..8`; scales with `MOGU_CPUS`, max `6`); `0` disables screenshots, `1` writes to `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` / `MOGU_CHROMIUM` | `1` keeps passing sandboxes too; overrides cached Playwright Chromium/Chrome path |

- **Infrastructure self-tests ([`tests/test-infra.sh`](../tests/test-infra.sh)):** Checks shell syntax, Go execution, planning, orchestration, browser scheduling, and sandbox cleanup without launching a browser; included on runner changes and in `make verify`.
- **Go sharding ([`tests/go-test.sh`](../tests/go-test.sh), [`tests/test-shards.py`](../tests/test-shards.py)):** Hot packages (`./internal/daemon`, `./internal/tui`, plus `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` when targeted alone) compile once and balance shards via cached timings in `GOCACHE/mogu-shards` (the cache never chooses which tests run).
- **CPU budget ([`tests/local-cpu.sh`](../tests/local-cpu.sh)):** On Linux with `taskset`, interactive checks default to `ceil(available/2)` CPUs (`nice -n 10`). With more than two CPUs, `make verify` reserves `ceil(available/8)` CPUs (`nice -n 5`); with four or fewer budgeted CPUs, Web units finish before builds start.

#### Selection and fallback rules

- **Go packages and cases:** Production edits run the package and its transitive reverse dependencies via `go list` (falling back to `./...` on discovery failure); test-only edits skip reverse dependencies. `./internal/archtest` runs unless every Go edit qualifies for exact selection. Only function-body edits in `*_test.go` qualify for AST narrowing; missing names widen to the package, and failures propagate without retry.
- **Automatic `-race`:** Enabled for production edits in `internal/daemon`, `internal/daemon/backend/pi`, and `internal/daemon/backend/codex`, `internal/daemon` lifecycle tests prefixed `route_`, `binding_`, or `logical_`, and concurrency or synchronization edits, without spreading to all reverse dependencies.
- **Web and E2E:** Single-source edits run [`web/scripts/vitest-changed.mjs`](../web/scripts/vitest-changed.mjs) to combine related unit tests with explicit guards (`security.test.ts`, `backend-boundary.test.ts`, `themes.test.ts`; missing guards fail), while multiple sources or no match run all Web units; unmapped `web/src/` files or missing mapped specs run all E2E.

### Sandbox isolation

Never call real models, read personal credentials or sessions, hit real quota endpoints, or touch a running external service (`mogud`). Always isolate `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, and `CODEX_HOME`.

- **Sandbox helper ([`tests/e2e-env.sh`](../tests/e2e-env.sh)):** Source in a fresh Bash shell (sourcing twice in one shell fails). It clears exported variables while keeping Go caches and browser/sandbox knobs, isolates `HOME`, state, and XDG directories under a private `/tmp/mogu-e2e.*` root (`MOGU_E2E`), and points `PI_BIN` to `tests/fake_rpc.py`. `CODEX_HOME` stays uncreated unless a fixture creates it so Pi-only tests cannot discover a host Codex install.
- **Safe start/stop:** `mogu_daemon_start` runs the sandbox `mogud` on `127.0.0.1:0` with `--no-plan-usage` (never forwarding arbitrary flags). `mogu_daemon_stop` delegates to [`tests/e2e-stop.py`](../tests/e2e-stop.py), verifying Linux `pidfd` plus `/proc/<pid>/exe`, `/proc/<pid>/cwd`, and `PPid` so PID reuse cannot signal an external daemon.
- **Diagnostics and cleanup:** Passing runs auto-clean; failures keep only top-level `*.log`, `*.err`, `*.out`, `*.txt`, `wire.jsonl`, and `shots/`. Override `mogu_e2e_stop` for extra children instead of replacing the `EXIT` trap.

| Fake backend | Role |
| --- | --- |
| [`tests/fake_rpc.py`](../tests/fake_rpc.py) | Deterministic Pi JSONL RPC fixture (no real model or tool calls) |
| [`tests/fake_codex_app_server.py`](../tests/fake_codex_app_server.py) | Offline Codex App Server peer (refuses to run outside `/tmp/mogu-e2e.*`) |
| [`tests/fake_agy_acp.py`](../tests/fake_agy_acp.py) | Offline Antigravity CLI (`agy models`/`agy acp`) fixture writing isolated SQLite + protobuf sessions |
| [`tests/fake_daemon_blank.py`](../tests/fake_daemon_blank.py) | Minimal blank Pi RPC fixture (writes header/settings only before the first prompt; rejects unknown models) |
| [`internal/daemon/driver/drivertest/fake.go`](../internal/daemon/driver/drivertest/fake.go) | In-process fake driver for unit and execution tests (deterministic IDs, capabilities, idle-proof errors) |

### Web tests and E2E

`web/` is a standalone npm project; [`web/package.json`](../web/package.json) requires Node.js `^22.22.2 || ^24.15.0 || >=26.0.0` (CI uses Node 22). `go install` uses prebuilt Web assets and needs no Node; `make build` compiles Web from source and requires Node.js and npm. Start from the repository root:

```sh
cd web
npm ci
npm test                 # Vitest unit tests (including contract.test.ts and backend-boundary.test.ts)
npm run typecheck        # vue-tsc --noEmit (types only)
npm run build            # vue-tsc --noEmit && vite build
```

- **Protocol and boundary guards:** `TestWebProtocolTypesUpToDate` in `internal/proto/gen_ts_test.go` checks `web/src/protocol/types.generated.ts` (run `go generate ./internal/proto` at the repository root if stale); `web/tests/contract.test.ts` and `web/tests/backend-boundary.test.ts` guard protocol mappings and backend name boundaries.
- **Browser scheduling ([`web/scripts/e2e.sh`](../web/scripts/e2e.sh), [`web/scripts/e2e-schedule.sh`](../web/scripts/e2e-schedule.sh)):** Uses cached Playwright Chromium or `MOGU_CHROMIUM` and never downloads a browser. It builds `mogud` and Vite once, then runs each selected file in its own sandbox (`codex-live.spec.mjs` solo first, others in parallel up to `MOGU_E2E_JOBS`), so any specs can be freely mixed. Run from `web/`:

```bash
MOGU_E2E_SHOTS=0 npm run e2e         # Full suite (matches CI, screenshots disabled)
npm run e2e -- e2e/smoke.spec.mjs    # One or more selected specs
bash scripts/e2e.sh --routes         # Dual-backend routes suite
```

### CI and local reproduction

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) runs on `push` (`main` and `v*` tags), `pull_request` to `main`, daily `schedule`, and manual `workflow_dispatch` (optional `stress`). PRs cancel superseded runs and run incremental checks; all other triggers and `ci.yml` edits run the full gate:

- `plan` / `docs`: PRs run `tests/test-plan.py --no-go-list` to compute job flags (non-PR sets `mode=full`); `docs` installs `lua5.4` and runs `python3 tests/check-docs.py`.
- `test` / `web`: full mode runs `tests/verify.py --only go|web`; PR mode runs `tests/test-changed.sh --only infra,go,first-run --ci-go-checks` (with `gofmt`/`go vet`) and `--only web,e2e --ci-web-build` (Node 22 + `npm ci`). On `v*` tags, `make check-release-web` also checks the embedded snapshot against source.
- `stress`: runs `make test-stress MOGU_CPUS=all` only when `stress` is enabled on manual dispatch.

Reproduce locally (requires local sockets and a Linux filesystem supporting sandbox ownership checks):

```bash
make test BASE=main      # Reproduce branch PR incremental checks (add PLAN=1 to preview)
make verify              # Reproduce full gate (logs in private /tmp/mogu-verify-*)
bash tests/first-run.sh  # Standalone offline first-run (GOPROXY=off, fresh unsourced shell)
```

`tests/first-run.sh` builds binaries once, then verifies `mogud init --backend`, `mogud doctor`, and a first simulated reply in parallel sandboxes for `pi`, `codex`, `agy`, and `codex,pi`.

### PTY and multi-backend checks

For manual TUI visual inspection, run [`tests/ptyshot/main.go`](../tests/ptyshot/main.go) in a fresh Bash shell at the repository root (keep the daemon running until the last screenshot):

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

The specialized scripts below sit outside `make verify`; run each from the repository root (each creates a fresh sandbox with fake processes and cached Go dependencies):

| Command | Scope | Extra requirements |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | Discovery, cross-instance sends, and cold reopen | Go, Python |
| `bash tests/multi-backend-e2e.sh` | Wraps `cross-client.sh --section-one`: TUI + Chromium handoff, privacy probes, cold reopen after restart | Web deps, `MOGU_CHROMIUM` (default `/usr/bin/google-chrome-stable`) |
| `bash tests/multi-backend/cross-client.sh` | Full dual-backend TUI + Chromium cross-client suite | Web deps, `MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | Offline backup, corrupt/future-schema refusal, and rollback to `3c1007f` | Git history containing `3c1007f` and build deps |
| `bash tests/multi-backend/trace/retention.sh` | Chromium + PTY retention during remote writer handoff | Web deps, `MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY routing, restart draft retention, `--session` file open, Pi thinking levels, history load | Go, Python |

### Benchmarks and flake triage

Run benchmarks in an isolated Bash shell via `bash tests/local-cpu.sh` with fixed iterations, comparing `ns/op` and `B/op` on the same machine (pair with `-race` tests covering retained snapshots and patch reconstruction):

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

The first compares uncached vs. cached TUI rendering across 50 and 100 turns; the second measures cold-opening an 800-message Pi session through `mogud`.

To triage flakes: pin `MOGU_CPUS` (e.g., `make verify MOGU_CPUS=8`) for steady load; run `make test PKG=./internal/daemon JOBS=1` for order sensitivity; run `make test-stress PKG=... RUN=... REPEAT=10` for `-race` repeats; and keep first-failure diagnostics with `MOGU_KEEP_E2E=1`. Mark unresolved cases as unconfirmed rather than treating a green rerun as a fix.

### Open issues and acceptance criteria

These checks fall outside routine CI; accept only redacted evidence from separately authorized native checks using isolated test data:

- **Mogu MCP for Antigravity CLI (blocked).** An offline 1.6.4 check found a synthetic header marker in the SQLite WAL after cancellation; keep `mcpServers` empty. Before enabling, confirm in an isolated test matching the real boundary that synthetic header values are absent from native storage, WAL, forks, backups, and logs, and that authorization expires on writer exit; native `ask_question` does not prove Mogu MCP support.
- **Model picker and sidebar titles (native verification pending).** Verify `agy models` output and latency in an authenticated test environment so a new draft shows models within its 6-second budget. With an unnamed multi-turn conversation whose preview changed, verify the short first input appears before opening after restart, after opening, and after reconnect, without listing starting a writer.
- **[Tool switches](configuration.md#antigravity-cli-tool-switches) (end-to-end verification pending).** Five exact names were checked offline on 1.6.4, with `manage_task` and `search_web` from the built-in migration guide; native verification in an authorized environment still needs to check actual `toolCall.name` values and hook triggering (including after uninstall). A failed `PreToolUse` hook may still allow execution.
- **Local architecture check (environment note).** `TestBackendBoundaries` scans even Git-ignored temporary Go files under `bin/`. If only a local checkout fails while a clean copy passes, inspect the reported path and move temporary generation outside the repository rather than weakening the guard.
