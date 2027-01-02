# 测试与验证 / Testing and verification

## 简体中文

[English](#english) · [文档](../README.md#文档) · [构建](../CONTRIBUTING.md#本地开发) · [沙箱](#沙箱隔离) · [Web](#web-测试与-e2e) · [CI](#ci-与本地复现) · [偶发故障](#基准测试与偶发故障排查)

### 验证策略

在仓库根目录按改动选检查，不重复跑已通过且未受影响的套件。验证可观察结果；投递另核对顺序、次数、回执和写入。保留首次失败证据，不削弱断言或盲目重试。

| 场景 | 命令 | 范围 |
| --- | --- | --- |
| 日常 / PR | `make test`（多笔提交加 `BASE=main`） | [按 Git 差异选择](../tests/test-changed.sh)文档、设施、Go、首跑、Web 和 E2E。含未跟踪、删除和改名两侧 |
| 只看计划 | `make test PLAN=1` | 列出检查和原因，不执行 |
| 定位 Go 用例 | `make test PKG=./internal/proto RUN=TestApply RACE=1` | [沙箱执行](../tests/go-test.sh)指定包和正则 |
| 测试设施 / 发布 | `make verify` | [全量](../tests/verify.py)：`gofmt`、`go vet`、文档、设施自测、Web 单测与构建、`first-run`、Go `-race`、E2E |
| 压测 | `make test-stress` | [`MOGU_STRESS=1`](../tests/test-stress.sh)：9 个 Go `-race` 用例、双 5 MiB 图片和重型 E2E（需 Web 依赖）。加 `PKG=... RUN=... REPEAT=10` 只重复 Go，空匹配失败 |

`make verify` 只复用本次私有构建产物，构建失败则阻断下游。忽略 `PKG`、`RUN`、`JOBS`、`RACE`、`BASE`、`E2E`、`PLAN` 和 `MOGU_E2E_JOBS`。

#### 参数、分片与 CPU 预算

| 变量 | 作用 |
| --- | --- |
| `BASE` | `git merge-base` 比较点，默认 `HEAD` |
| `PKG` / `RUN` / `RACE` | Go 包模式、`-run` 正则、竞态检测（`1` 开、`0` 关、未设自动） |
| `E2E` | `0` 跳过浏览器测试，`1` 或未设置按计划运行 |
| `REPEAT` / `JOBS` | 压测 `-race -count=N`；Go 分片并发 `1..32`，`JOBS=1` 禁用分片 |
| `MOGU_CPUS` | 正整数或 `all`，不扩大现有 CPU 亲和性 |
| `MOGU_E2E_JOBS` / `MOGU_E2E_SHOTS` | 浏览器并发 `1..8`（自动随 CPU 调整，最多 `6`）；截图 `0` 关、`1` 存 `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` / `MOGU_CHROMIUM` | `1` 也保留成功现场；覆盖 Chromium/Chrome 路径 |

- [Go 分片](../tests/test-shards.py)：`./internal/daemon`、`./internal/tui` 和单独指定的 `./internal/daemon/backend/pi/runtime` 或 `./internal/daemon/backend/codex` 只编译一次。`GOCACHE/mogu-shards` 的耗时只用于均衡，不选用例。
- [CPU](../tests/local-cpu.sh)：Linux 有 `taskset` 时，交互检查用 `ceil(可用/2)` 核（`nice -n 10`）。超过两核时全量检查留出 `ceil(可用/8)` 核（`nice -n 5`）。预算 ≤4 核时 Web 单测后才构建。

#### 自动选择与回退规则

本地与 PR 共用 [`tests/test-plan.py`](../tests/test-plan.py)：

- **Go：** 生产改动用 `go list` 查当前包及传递反向依赖，失败退至 `./...`。纯测试只跑本包；仅 `*_test.go` 函数体修改可按 AST 精选，名字缺失扩大到整包，失败不重试。并非全部可精选时另跑 `./internal/archtest`。
- **自动 `-race`：** `internal/daemon`、`internal/daemon/backend/pi`、`internal/daemon/backend/codex` 的生产改动，daemon 的 `route_`、`binding_`、`logical_` 生命周期测试，以及并发同步改动；不扩散到所有反向依赖。
- **Web：** [单源码改动](../web/scripts/vitest-changed.mjs)跑相关单测及 `security.test.ts`、`backend-boundary.test.ts`、`themes.test.ts`（缺失即失败）。多源码或无匹配跑全部单测。`web/src/` 无映射或映射用例缺失跑全部 E2E。
- **设施：** 改运行脚本或跑全量时，[自测](../tests/test-infra.sh)检查 Shell 语法、Go 执行、计划、编排、浏览器调度和清理，不启动浏览器。

### 沙箱隔离

**只用假后端。** 禁止调用真实模型或额度接口、读取个人凭据或会话、操作外部 `mogud`。

1. 在新 Bash 中只加载一次 [`tests/e2e-env.sh`](../tests/e2e-env.sh)。它清除导出变量，保留 Go 缓存和测试开关，将 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME` 和 XDG 目录隔离到 `MOGU_E2E`（`/tmp/mogu-e2e.*`）。`PI_BIN` 指向 `tests/fake_rpc.py`，仅测试夹具可创建 `CODEX_HOME`。
2. `mogu_daemon_start` 只用 `127.0.0.1:0` 和 `--no-plan-usage`，不转发任意参数。`mogu_daemon_stop` 经 [`tests/e2e-stop.py`](../tests/e2e-stop.py) 核对 Linux `pidfd`、`/proc/<pid>/exe`、`/proc/<pid>/cwd` 和 `PPid`，避免误杀复用 PID 的进程。
3. 成功自动清理，失败只留顶层 `*.log`、`*.err`、`*.out`、`*.txt`、`wire.jsonl`、`shots/`。额外子进程用 `mogu_e2e_stop` 收尾，勿覆盖 `EXIT` 陷阱。

| 假后端 | 用途 |
| --- | --- |
| [Pi](../tests/fake_rpc.py) | 确定性 JSONL RPC，不调用模型或工具 |
| [Codex](../tests/fake_codex_app_server.py) | App Server，拒绝在沙箱外启动 |
| [Antigravity CLI](../tests/fake_agy_acp.py) | `agy models`、`agy acp`，写隔离 SQLite 和 protobuf |
| [空白 Pi](../tests/fake_daemon_blank.py) | 首条输入前只写文件头和设置，拒绝未知模型 |
| [进程内驱动](../internal/daemon/driver/drivertest/fake.go) | 单元与执行测试，可控 ID、能力和空闲证明错误 |

### Web 测试与 E2E

`make build` 需要 npm 和 [Node.js](../web/package.json) `^22.22.2 || ^24.15.0 || >=26.0.0`（CI 用 22）。`go install` 用预构建资源。按 [Web 开发步骤](../web/README.md#开发与验证)安装依赖，在 `web/` 运行：

```bash
MOGU_E2E_SHOTS=0 npm run e2e         # 全量套件（与 CI 一致，关闭截图）
npm run e2e -- e2e/smoke.spec.mjs    # 单个或多个指定套件
bash scripts/e2e.sh --routes         # 双后端路由套件
```

- [浏览器脚本](../web/scripts/e2e.sh)只用缓存的 Playwright Chromium 或 `MOGU_CHROMIUM`，不下载。`mogud` 与 Vite 各构建一次，[按文件隔离](../web/scripts/e2e-schedule.sh)，先单跑 `codex-live.spec.mjs`，其余按 `MOGU_E2E_JOBS` 并行。
- `internal/proto/gen_ts_test.go` 的 `TestWebProtocolTypesUpToDate` 校验 `web/src/protocol/types.generated.ts`。过期在根目录运行 `go generate ./internal/proto`。`web/tests/contract.test.ts` 和 `web/tests/backend-boundary.test.ts` 检查协议映射与后端名称边界。

### CI 与本地复现

[CI](../.github/workflows/ci.yml) 对 `main` 的 PR 取消旧任务并增量运行。改 `ci.yml`、推送 `main` 或 `v*` 标签、每日或手动触发均跑全量。

- `plan` / `docs`：PR 用 `tests/test-plan.py --no-go-list` 选作业，否则 `mode=full`。文档作业装 `lua5.4` 后运行 `python3 tests/check-docs.py`。
- `test` / `web`：全量用 `tests/verify.py --only go|web`；PR 用 `tests/test-changed.sh --only infra,go,first-run --ci-go-checks` 及 `--only web,e2e --ci-web-build`（Node 22 + `npm ci`）。标签另跑 `make check-release-web`。
- `stress`：仅手动勾选时运行 `make test-stress MOGU_CPUS=all`。

本地需支持套接字和属主核验的 Linux 文件系统。`make test BASE=main` 复现分支计划；`make verify` 的日志在私有 `/tmp/mogu-verify-*`。

单独检查首跑：在未加载沙箱的新 Bash 执行 `bash tests/first-run.sh`。`GOPROXY=off`，只构建一次，并行验证 `pi`、`codex`、`agy`、`codex,pi` 的 `mogud init --backend`、`mogud doctor` 和首次模拟回复。

### PTY 与多后端集成检查

用新 Bash 跑 [PTY 截图](../tests/ptyshot/main.go)，截图前不要停止服务：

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

以下脚本不在 `make verify` 内。各自新建沙箱，使用假进程和缓存的 Go 依赖：

| 命令 | 验证范围 | 附加要求 |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | 自动发现、跨实例发送与冷重开 | Go、Python |
| `bash tests/multi-backend-e2e.sh` | 封装 `cross-client.sh --section-one`：TUI 与 Chromium 跨实例交接、隐私探针、重启冷重开 | Web 依赖、`MOGU_CHROMIUM`（默认 `/usr/bin/google-chrome-stable`） |
| `bash tests/multi-backend/cross-client.sh` | 双后端 TUI 与 Chromium 跨客户端完整套件 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | 离线备份、损坏与高版本索引拒启、回退至 `3c1007f` 演练 | 含 `3c1007f` 的 Git 历史及构建依赖 |
| `bash tests/multi-backend/trace/retention.sh` | 远端写者交接期间 Chromium 与 PTY 状态保持 | Web 依赖、`MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY 路由、重启草稿保留、`--session` 打开原生文件、Pi 思考等级、长历史加载 | Go、Python |

### 基准测试与偶发故障排查

在隔离 Bash 同机对比 `ns/op`、`B/op`，另跑保留快照与补丁还原的 `-race` 测试。两项分别测 50/100 轮终端渲染的缓存效果和 800 条消息的 Pi 冷开：

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

偶发失败先留现场（`MOGU_KEEP_E2E=1`）。用 `make verify MOGU_CPUS=8` 固定负载、`make test PKG=./internal/daemon JOBS=1` 查顺序、`make test-stress PKG=... RUN=... REPEAT=10` 查竞态。复跑通过不等于修复。

### 遗留问题与验收条件

常规 CI 未覆盖以下实机项目。须另行授权、隔离数据、证据脱敏。

- **Antigravity CLI 的 Mogu MCP 暂禁。** 1.6.4 离线取消后 SQLite WAL 残留合成请求头，保持 `mcpServers` 为空。启用前在等价隔离环境确认原生存储、WAL、分叉、备份、日志无标记，且写者退出即撤权。原生 `ask_question` 不能证明可用。
- **模型与侧栏：** 在已登录测试环境核对 `agy models`，新草稿须在 6 秒内列出模型。无标题、预览已变化的多轮短文本会话，在重启后打开前后和重连时均显示首条输入；列表不启动写者。
- **[工具开关](configuration.md#antigravity-cli-工具开关)：** 1.6.4 离线验证 5 个名称，`manage_task` 和 `search_web` 依据内置迁移指南。仍须核对真实 `toolCall.name` 和 Hook 触发（含卸载后）。`PreToolUse` 失败不保证拒绝执行。
- **本地环境：** `TestBackendBoundaries` 会扫描 `bin/` 中被忽略的临时 Go 文件。仅本机失败时核对路径，移出临时文件，不放宽检查。

## English

<a id="testing-and-verification"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Build](../CONTRIBUTING.md#local-development) · [Isolation](#sandbox-isolation) · [Web](#web-tests-and-e2e) · [CI](#ci-and-local-reproduction) · [Flakes](#benchmarks-and-flake-triage)

### Verification strategy

Run from the repo root. Don't repeat passing, unaffected checks. Assert observable outcomes; for delivery check order, counts, receipts, and writes. Keep first-failure evidence. Never weaken assertions or retry blindly.

| Scenario | Command | Scope |
| --- | --- | --- |
| Daily / PR | `make test` (add `BASE=main` across commits) | [Git diff](../tests/test-changed.sh) selects docs, infrastructure, Go, first-run, Web, and E2E. Includes untracked files, deletions, and both sides of renames |
| Preview only | `make test PLAN=1` | Lists selected checks and reasons |
| Target Go tests | `make test PKG=./internal/proto RUN=TestApply RACE=1` | [Sandboxed](../tests/go-test.sh) package and regex selection |
| Infrastructure / releases | `make verify` | [Full suite](../tests/verify.py): `gofmt`, `go vet`, docs, infra self-tests, Web units and build, `first-run`, Go `-race`, E2E |
| Stress | `make test-stress` | [`MOGU_STRESS=1`](../tests/test-stress.sh): 9 Go `-race` cases, dual 5 MiB images and heavy E2E (Web deps required). Add `PKG=... RUN=... REPEAT=10` for Go-only repeats. Empty matches fail |

`make verify` shares only this run's private artifacts. Build failures block downstream checks. It ignores `PKG`, `RUN`, `JOBS`, `RACE`, `BASE`, `E2E`, `PLAN`, and `MOGU_E2E_JOBS`.

<a id="make-targets-and-cpu-budget"></a>

#### Options, sharding, and CPU budget

| Variable | Effect |
| --- | --- |
| `BASE` | `git merge-base` reference, default `HEAD` |
| `PKG` / `RUN` / `RACE` | Go package pattern, `-run` regex, race detection (`1` on, `0` off, unset auto) |
| `E2E` | `0` skips browser tests. `1` or unset follows the plan |
| `REPEAT` / `JOBS` | Stress `-race -count=N`; Go shard concurrency `1..32`, `JOBS=1` disables sharding |
| `MOGU_CPUS` | Positive integer or `all`. Never widens affinity |
| `MOGU_E2E_JOBS` / `MOGU_E2E_SHOTS` | Browser concurrency `1..8` (auto scales to `6`); screenshots `0` off, `1` to `$MOGU_E2E/shots` |
| `MOGU_KEEP_E2E` / `MOGU_CHROMIUM` | `1` keeps successful sandboxes too; override Chromium/Chrome path |

- [Go sharding](../tests/test-shards.py): `./internal/daemon`, `./internal/tui`, and individually targeted `./internal/daemon/backend/pi/runtime` or `./internal/daemon/backend/codex` compile once. `GOCACHE/mogu-shards` timings balance work, never select tests.
- [CPU](../tests/local-cpu.sh): on Linux with `taskset`, interactive runs use `ceil(available/2)` CPUs (`nice -n 10`). Above two CPUs, full runs reserve `ceil(available/8)` (`nice -n 5`). At most four budgeted CPUs means Web units finish before building.

#### Selection and fallback rules

Local and PR runs share [`tests/test-plan.py`](../tests/test-plan.py):

- **Go:** Production changes use `go list` for packages and transitive reverse dependencies, falling back to `./...`. Test-only changes stay in-package. Only `*_test.go` function-body edits qualify for AST narrowing. Missing names widen to the package; failures don't retry. Run `./internal/archtest` unless all edits qualify.
- **Automatic `-race`:** Production changes in `internal/daemon`, `internal/daemon/backend/pi`, or `internal/daemon/backend/codex`; daemon lifecycle tests prefixed `route_`, `binding_`, or `logical_`; concurrency and synchronization changes. Doesn't spread to all reverse dependencies.
- **Web:** [One source](../web/scripts/vitest-changed.mjs) runs related units plus `security.test.ts`, `backend-boundary.test.ts`, and `themes.test.ts` (missing guards fail). Multiple sources or no match run all units. Unmapped `web/src/` files or missing mapped specs run all E2E.
- **Infrastructure:** Runner changes and full runs [self-test](../tests/test-infra.sh) shell syntax, Go execution, planning, orchestration, browser scheduling, and cleanup without launching a browser.

### Sandbox isolation

**Use fake backends only.** No real models or quota endpoints, personal credentials or sessions, or external `mogud` processes.

1. Source [`tests/e2e-env.sh`](../tests/e2e-env.sh) once in a fresh Bash. It clears exports except caches and test controls, isolating `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`, and XDG directories under `MOGU_E2E` (`/tmp/mogu-e2e.*`). `PI_BIN` points to `tests/fake_rpc.py`. Only fixtures create `CODEX_HOME`.
2. `mogu_daemon_start` uses `127.0.0.1:0` and `--no-plan-usage`, never arbitrary flags. `mogu_daemon_stop` uses [`tests/e2e-stop.py`](../tests/e2e-stop.py) to check Linux `pidfd`, `/proc/<pid>/exe`, `/proc/<pid>/cwd`, and `PPid` against PID reuse.
3. Success cleans up. Failure keeps only top-level `*.log`, `*.err`, `*.out`, `*.txt`, `wire.jsonl`, and `shots/`. Clean up extra children via `mogu_e2e_stop`, not a replacement `EXIT` trap.

| Fake backend | Use |
| --- | --- |
| [Pi](../tests/fake_rpc.py) | Deterministic JSONL RPC without models or tools |
| [Codex](../tests/fake_codex_app_server.py) | App Server refusing to run outside the sandbox |
| [Antigravity CLI](../tests/fake_agy_acp.py) | `agy models`, `agy acp`, isolated SQLite and protobuf |
| [Blank Pi](../tests/fake_daemon_blank.py) | Only header and settings before first prompt; rejects unknown models |
| [In-process driver](../internal/daemon/driver/drivertest/fake.go) | Unit and execution tests with controlled IDs, capabilities, and idle-proof errors |

### Web tests and E2E

`make build` needs npm and [Node.js](../web/package.json) `^22.22.2 || ^24.15.0 || >=26.0.0` (CI uses 22). `go install` uses prebuilt assets. Follow [Web development](../web/README.md#develop) for dependencies. From `web/`:

```bash
MOGU_E2E_SHOTS=0 npm run e2e         # Full suite (matches CI, screenshots disabled)
npm run e2e -- e2e/smoke.spec.mjs    # One or more selected specs
bash scripts/e2e.sh --routes         # Dual-backend routes suite
```

- The [browser runner](../web/scripts/e2e.sh) uses cached Playwright Chromium or `MOGU_CHROMIUM`, never downloads. It builds `mogud` and Vite once, [isolates files](../web/scripts/e2e-schedule.sh), and runs `codex-live.spec.mjs` solo first, then others up to `MOGU_E2E_JOBS`.
- `TestWebProtocolTypesUpToDate` in `internal/proto/gen_ts_test.go` checks `web/src/protocol/types.generated.ts`. Regenerate with `go generate ./internal/proto` at the root. `web/tests/contract.test.ts` and `web/tests/backend-boundary.test.ts` check protocol mappings and backend names.

### CI and local reproduction

[CI](../.github/workflows/ci.yml) cancels superseded PR runs targeting `main` and tests incrementally. Changes to `ci.yml`, pushes to `main` or `v*` tags, daily and manual runs use the full suite.

- `plan` / `docs`: PRs select jobs with `tests/test-plan.py --no-go-list`; otherwise `mode=full`. Docs install `lua5.4` and run `python3 tests/check-docs.py`.
- `test` / `web`: full runs use `tests/verify.py --only go|web`; PRs use `tests/test-changed.sh --only infra,go,first-run --ci-go-checks` and `--only web,e2e --ci-web-build` (Node 22 + `npm ci`). Tags also run `make check-release-web`.
- `stress`: manual opt-in only, `make test-stress MOGU_CPUS=all`.

Local reproduction needs sockets and a Linux filesystem with ownership checks. `make test BASE=main` reproduces branch selection. `make verify` logs to private `/tmp/mogu-verify-*`.

For first-run alone, run `bash tests/first-run.sh` in a fresh, unsourced Bash. It builds once with `GOPROXY=off` and checks `mogud init --backend`, `mogud doctor`, and a simulated reply in parallel for `pi`, `codex`, `agy`, and `codex,pi`.

### PTY and multi-backend checks

Take [PTY screenshots](../tests/ptyshot/main.go) in a fresh Bash. Keep the service running until capture finishes:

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

These scripts run outside `make verify`. Each uses its own sandbox, fake processes, and cached Go dependencies:

| Command | Scope | Extra requirements |
| --- | --- | --- |
| `bash cmd/mogud/testdata/native-wire.sh` | Discovery, cross-instance sends, and cold reopen | Go, Python |
| `bash tests/multi-backend-e2e.sh` | Wraps `cross-client.sh --section-one`: TUI + Chromium handoff, privacy probes, cold reopen after restart | Web deps, `MOGU_CHROMIUM` (default `/usr/bin/google-chrome-stable`) |
| `bash tests/multi-backend/cross-client.sh` | Full dual-backend TUI + Chromium cross-client suite | Web deps, `MOGU_CHROMIUM` |
| `bash tests/multi-backend/rollback.sh` | Offline backup, corrupt/future-schema refusal, and rollback to `3c1007f` | Git history containing `3c1007f` and build deps |
| `bash tests/multi-backend/trace/retention.sh` | Chromium + PTY retention during remote writer handoff | Web deps, `MOGU_CHROMIUM` |
| `bash tests/ptyshot/routes.sh` | TUI PTY routing, restart draft retention, `--session` file open, Pi thinking levels, history load | Go, Python |

### Benchmarks and flake triage

Compare `ns/op` and `B/op` on one machine in isolated Bash. Also run `-race` tests for retained snapshots and patch reconstruction. Measure rendering with and without caching at 50/100 turns, then cold-opening 800 Pi messages:

```bash
bash tests/local-cpu.sh go test ./internal/tui/render -run '^$' -bench '^BenchmarkTranscriptStreaming$' -benchmem -benchtime=20x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkMultiBackendColdOpenPi$' -benchmem -benchtime=5x -count=5
```

Keep first-failure evidence (`MOGU_KEEP_E2E=1`). Fix CPU load with `make verify MOGU_CPUS=8`, check order sensitivity with `make test PKG=./internal/daemon JOBS=1`, and test races with `make test-stress PKG=... RUN=... REPEAT=10`. A passing rerun isn't a fix.

### Open issues and acceptance criteria

These native checks aren't routine CI. Require separate authorization, isolated test data, and redacted evidence.

- **Mogu MCP for Antigravity CLI is blocked.** After cancellation, offline 1.6.4 left a synthetic header in SQLite WAL. Keep `mcpServers` empty until an equivalent isolated test shows no marker in native storage, WAL, forks, backups, or logs, and confirms revocation on writer exit. Native `ask_question` doesn't prove support.
- **Models and sidebar:** Check `agy models` in an authenticated test environment. New drafts must list models within 6 seconds. For unnamed multi-turn text sessions with changed previews, verify the first input before and after opening following restart, and on reconnect. Listing must not start a writer.
- **[Tool switches](configuration.md#antigravity-cli-tool-switches):** Five names verified offline on 1.6.4. `manage_task` and `search_web` come from the built-in migration guide. Verify actual `toolCall.name` and hook execution, including after uninstall. Failed `PreToolUse` may still allow execution.
- **Local environment:** `TestBackendBoundaries` scans ignored temporary Go files under `bin/`. For local-only failures, check the path and move temporary files out of the repo. Don't relax the guard.
