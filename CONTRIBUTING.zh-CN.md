# 参与 Mogu 开发

[English](CONTRIBUTING.md) · [README](README.zh-CN.md) · [文档导航](README.zh-CN.md#文档)

本文介绍开发、测试和源码发布。`mogud` 运行 Pi 和原生 Codex App Server；终端（`mogu`）、[浏览器](web/README.md#简体中文)及第三方客户端均通过[公开协议](docs/protocol.zh-CN.md)连接。

Mogu 是开源项目，会持续迭代，欢迎在 <https://github.com/yaocccc/mogu> 提交 issue 和 PR。较大的改动，尤其是[路线图](README.zh-CN.md#路线图)上的方向，请先开 issue 讨论方向，再动手写代码。

不要在公开 Issue、PR 或讨论中报告漏洞。请遵循[安全政策](SECURITY.md)。

## 环境要求

- Linux（目前唯一测试过的平台）
- Go 1.26（见 `go.mod`）
- Bash、`make`、`git` 和 `python3`，用于沙箱、临时 Git 仓库和后端测试夹具

常规测试使用模拟的 Pi 和 Codex 进程，无需真实模型账号或凭据。Node 和浏览器要求见 [Web 客户端](#web-客户端)。

## 目录与依赖规则

```
cmd/mogud           daemon 入口（手动启动，客户端不会自动拉起）
cmd/mogu            终端客户端（纯客户端）
internal/proto      WebSocket 协议：方法、事件、数据类型
internal/view       daemon 产出、客户端渲染的展示模型
internal/endpoint   状态目录与发现记录（daemon.json）
internal/daemon/**  原生适配、执行控制、索引、状态投影、Git、通知和 WS 服务
internal/filematch  共用的 @文件补全排序
internal/statefile  状态文件操作
internal/require    测试断言
internal/client     WebSocket 客户端库，不含界面
internal/tui/**     Bubble Tea 界面、渲染、输入、主题、tui.json
internal/archtest   依赖方向测试
examples/           独立的协议客户端、后端配置和 Lua 插件
web/                浏览器客户端（Vue 3、Tailwind CSS；独立的 npm 工程，见 web/README.md）
tests/              模拟 Pi 和 Codex、e2e-env.sh 沙箱、ptyshot（PTY 截图工具）
```

`internal/archtest` 守护以下规则，新增包时同步更新：

- `view` 不导入本模块其他包；`proto` 只导入 `view`；`endpoint` 只导入 `proto` 和 `view`。
- `cmd/mogud` 与 `internal/daemon/**` 不依赖 `client`、`tui` 和 Bubble Tea。
- `internal/client` 不依赖 `tui`、`daemon` 和 Bubble Tea；`cmd/mogu` 与 `internal/tui/**` 不依赖 `internal/daemon`。
- `examples/**` 不导入本模块任何包：[最小客户端](examples/minimal-client/main.go)只依赖公开协议。
- `driver`、`execution` 和 `catalog` 不依赖原生适配器。只有 `internal/daemon/catalog` 使用 SQLite，协议、展示模型、driver 和客户端不引入 SQLite。

所有后端同级，共用必选核心接口，各自声明可选能力。mogud 核心（`internal/daemon` 中 `backend/` 以外的部分）、TUI 和 Web 只按能力声明判断支持的功能。后端或模型提供方特有的代码只放在 `internal/daemon/backend`。

会话正文由原生后端保存，索引记录身份、别名和操作收据。跨实例发送会新建独立会话。改动派发逻辑前，先读[交接摘要](docs/protocol.zh-CN.md#交接摘要)。

Linux 上，每个 Pi 会话写者都有一个独立的托管进程（child subreaper），通过 `/proc/self/exe` 启动同一可执行文件。Pi 仍与 daemon 直接通信。托管进程等待整条进程树退出，包括关闭期间脱离进程组的工具。无法确认清理完成时必须阻止写者交接。无会话探测仍直接启动。

1.0 前不保证向后兼容：不保留旧数据格式、旧协议行为或旧客户端回退，不写迁移代码。必须保留防止提示词重复发送的投递账本（回执与结算）、对 Pi 和 Codex 原生历史文件的读取，以及破坏性变更前的备份。

协议不兼容时提升 `proto.Version`，握手时拒绝版本不符的连接。同版本内接收方忽略未知字段和事件。修改协议时同步更新[中文协议](docs/protocol.zh-CN.md)、[英文协议](docs/protocol.md)和使用手册中的索引（[中文](docs/guide.zh-CN.md#协议概览)、[English](docs/guide.md#protocol-overview)）。本次分阶段任务例外：不写设计文档（`TASK.md` 是工作文档）。用户文档只删除描述已删行为的段落，并做通过 `tests/check-docs.py` 所需的同步。

## 构建

```sh
make build          # 生成 bin/mogu 和 bin/mogud
```

## 免账号体验

在仓库根目录运行 `make dev`。它使用现有 Go 缓存构建两个程序（首次构建可能需要下载 Go 依赖），用临时主目录、状态目录和项目启动仅监听回环地址的 daemon。它只使用模拟 Pi，不调用模型，也不访问你的后端账号或会话。沙箱需要 Bash、支持 pidfd 的 Linux 和具备 pidfd 支持的 Python 3.9 或更新版本。

在终端里按 Enter 确认临时项目，再发送 `hello` 查看模拟回复。用 `/quit` 退出后，daemon 会停止，临时项目会删除。不在终端运行时，只执行 `mogud doctor` 和 `mogu --check`，不开启终端界面。

## 隔离测试

日常开发直接在仓库根目录运行，`make` 会自动创建和清理测试沙箱：

```bash
make test-fast                              # 编辑后先跑相关用例
make test-fast RACE=1                       # 同样的范围，Go 改用竞态检查
make test-changed                           # 检查直接修改的整包，也支持 RACE=1
make test PKG=./internal/daemon RUN=Compact  # 按包和测试名正则筛选
make test PKG=./internal/tui/...            # 运行一个目录下的所有包
make test                                   # 全量 Go 测试
make test-race                              # 全量竞态检查，也支持 PKG 和 RUN
make verify                                 # 五项全量检查，不按 PKG 或 RUN 筛选
```

`make verify` 先检查文档和 Web 单测，再依次跑 Go 普通和竞态测试，同时为浏览器 E2E 留出两个 CPU；预算不足或无法分核时串行。失败不中止其他检查，任一失败则命令失败。每次打印独立的私有临时目录，内有各项的完整日志（`.log`）和退出码（`.exit`）。

**增量检查。** `test-changed` 比较工作区与 `HEAD`，包括暂存、未暂存和未忽略的新文件。两个增量入口都跳过 `*.md`、`docs/` 和根目录的 `LICENSE*`，文档请另跑 `python3 tests/check-docs.py`。默认只测直接改动的 Go 包，不追踪反向依赖。修改 `go.mod`、`go.sum`、`tests/` 下未被跳过的文件，或删除整个 Go 包时，扩大到全部 Go 包。`RACE=1` 将 Go 测试切换到竞态模式。Web 单测需要事先在 `web/` 运行 `npm ci`。

`test-fast` 从修改过的 `*_test.go` 和与 `x.go` 对应的 `x_test.go` 中选择顶层用例。缺少同名测试文件、文件中没有可识别的 Test 或 Fuzz、改动资源或删除文件时，回退到整包。仅改动 `web/src/` 下仍存在的 `.ts`、`.vue`、`.js` 文件时，Web 部分优先用 Vitest 选择关联用例，找不到时运行全部单测。显式传入非空 `RUN` 会关闭自动筛选，Go 使用该正则，涉及 Web 时运行全部单测。两个入口都不跑浏览器。共享辅助函数可能影响筛选范围外的用例，合并前仍需全量回归。

**测试分片。** 全量运行或精确指定 `./internal/daemon`、`./internal/tui` 时，这两个包各编译一次，分片在独立沙箱运行。仅精确指定 `./internal/daemon/backend/pi/runtime` 或 `./internal/daemon/backend/codex` 时最多分三片；其他情况这两个包由 Go 原生调度。精确指定包时，`RUN=Compact` 等简单的顶层筛选和 `test-fast` 生成的筛选也可分片；子测试筛选、复杂正则和包通配符交给原生 `go test`。未筛选且运行成功时，将顶层用例名和耗时存入 `GOCACHE/mogu-shards`，只用于均衡分片，不跳过测试。排查测试顺序时设 `JOBS=1` 关闭分片。

**CPU 预算。** Linux 上有 `taskset` 时，Make 构建、测试和 Web E2E 默认使用当前允许的前一半逻辑 CPU（向上取整），并降低调度优先级。用 `make test MOGU_CPUS=4` 进一步限核，或设 `MOGU_CPUS=all` 使用全部允许的 CPU。`JOBS` 只控制分片。其他平台不保证硬限制。直接运行 `go` 会绕过这层限制；需要时可用 `bash tests/local-cpu.sh go vet ./...`。

### 复现 CI 检查

在仓库根目录打开**独立的 Bash**，在同一 shell 内执行下面的命令。[tests/e2e-env.sh](tests/e2e-env.sh) 会重设导出的环境变量，保留 Go 缓存，清除客户端地址和凭据，将 `PI_BIN` 指向假 Pi，并隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME`。Codex 目录只由需要它的夹具创建，防止纯 Pi 测试意外发现本机 Codex。

[CI](.github/workflows/ci.yml) 在 push 和 pull request 时检查格式、构建二进制并运行 vet、普通测试与竞态测试。测试需要本地套接字，并需要能核验沙箱和上级目录属主的 Linux 文件系统。

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
make build
go build ./...
go vet ./...
go test -count=1 ./...
GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s
```

使用[假 Pi](tests/fake_rpc.py)、[假 Codex](tests/fake_codex_app_server.py)、临时数据和假 HTTP transport。禁止调用真实模型、读取个人凭据或会话、访问真实额度接口。除 `MOGU_STATE_DIR` 外必须同时隔离 `HOME`。

Go 依赖已缓存后，在未加载沙箱的独立 shell 中进入仓库根目录，运行 `bash tests/first-run.sh`。该脚本离线验证仅 Pi、仅 Codex 和双后端三种配置的首条模拟回复。CI 在单独的步骤中运行它。

### Pi 流式输出基准测试

在上面的隔离 shell 中固定迭代次数，保证每次运行追加相同数量的内容。在同一台机器上比较多次运行的 `ns/op` 和 `B/op`。

```bash
bash tests/local-cpu.sh go test ./internal/daemon/session -run '^$' -bench '^BenchmarkStreamAppend$' -benchmem -benchtime=500x -count=5
bash tests/local-cpu.sh go test ./internal/daemon -run '^$' -bench '^BenchmarkPublishTailDelta$' -benchmem -benchtime=200x -count=5
```

第一组在 256 KiB 的正文、思考或工具参数上分批追加。第二组在 100 条和 1 万条历史上逐字符发布，不计网络和渲染开销。比较性能时也要运行竞态测试，确认旧快照保持不变，客户端应用补丁后能还原每一版内容。

### 用沙箱 daemon 手动检查

在仓库根目录另开 Bash。截图完成前保持 daemon 运行。退出时只停止本 shell 启动的沙箱 daemon。成功时自动删除沙箱，失败时只保留顶层日志、PTY 文本、wire 记录和截图。要保留完整沙箱，在加载脚本前设置 `export MOGU_KEEP_E2E=1`，或在测试命令前加 `MOGU_KEEP_E2E=1`。不要覆盖退出钩子。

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

键盘和鼠标步骤见 [ptyshot](tests/ptyshot/main.go)。如实说明实际检查范围。不要停止或重启自己未为本次测试启动的 daemon。

### 后端集成检查

在仓库根目录按需执行。各脚本自行创建新沙箱，用模拟原生进程和已缓存的 Go 依赖。

| 检查 | 命令 | 附加要求 |
| --- | --- | --- |
| 自动发现、跨实例发送与冷重开 | `bash cmd/mogud/testdata/native-wire.sh` | Go 和 Python |
| TUI 与浏览器连接同一 daemon | `bash tests/multi-backend-e2e.sh` | Web 依赖和浏览器可执行文件，`MOGU_CHROMIUM` 默认为 `/usr/bin/google-chrome-stable` |
| 离线备份与回退 | `bash tests/multi-backend/rollback.sh` | 包含 `3c1007f` 的 Git 历史和对应构建依赖 |

### Web 客户端

`web/` 是独立的 npm 工程。CI 使用 Node 22，22.x 系列至少需要 22.22.2。锁文件也允许 24.x 系列的 24.15.0 及以上版本，以及 Node 26 或更新版本。构建 `mogu` 和 `mogud` 不需要 Node。请在仓库根目录另开 shell 运行下列命令；[CI](.github/workflows/ci.yml) 在 push 和 pull request 时也执行这些 npm 检查。详见 [Web 开发与验证](web/README.md#开发与验证)。

```sh
cd web
npm ci
npm test                 # 单元测试，包括 src/protocol/types.ts 与 Go 源码的一致性检查
npm run build            # 类型检查，然后构建静态站点
```

每次 push 和 pull request，CI 都用运行器的 Chrome 运行全部 `e2e/*.spec.mjs`，关闭截图，CPU 预算为 2。全量运行只构建一次，每个套件用独立的沙箱 daemon 和模拟的 Pi、Codex 后端。

在 `web/` 下运行以下命令。默认使用缓存的 Playwright Chromium，也可用 `MOGU_CHROMIUM` 指定可执行文件，不会下载浏览器。用 `MOGU_KEEP_E2E=1` 保留成功套件的沙箱。

```bash
# 全量（与 CI 相同的范围和预算）
MOGU_E2E_SHOTS=0 MOGU_CPUS=2 npm run e2e

# 仅运行关键集（Bash，串行）
npm run e2e -- e2e/{secure,archive,sidebar,daemons,plugin-actions,transcript,mobile-composer,mobile-nav,worker,themes,tools,thoughts,shell}.spec.mjs
```

修改协议时，必须在同一次改动中更新 `web/src/protocol/types.ts`；Go 侧的方法、事件、错误码或 JSON 字段在其中缺失，其中的接口带有对应 Go 结构体没有的字段，或字段的类型、可选性与 Go 定义不一致时，`npm test` 会失败。有意保留的差异连同原因列在 `web/tests/contract.test.ts` 中。

## 文档

项目 README、贡献指南、使用手册、协议和通知文档须同步更新中英文；Web README 的两种语言也须保持一致。两份 README 的路线图都按首次提交日期（北京时间）记录已落地功能，未排期的方向不填日期。新增文档时，从[项目首页](README.zh-CN.md#文档)添加入口，并核对相对路径、标题锚点与示例。

CI 运行 `python3 tests/check-docs.py`，检查仓内链接、锚点、示例、双语文档和协议索引。请在保留 Git 元数据的仓库副本中运行，需要 Python 3.9+、Lua 5.4 的 `luac`、`sh` 和 Bash。它只检查示例语法，不执行示例。

协议名称以 [proto.go](internal/proto/proto.go)、[routes.go](internal/proto/routes.go) 和 [pairing.go](internal/proto/pairing.go) 为准。

## 源码发布检查单

每项用户可见的改动都应记录在[变更记录](CHANGELOG.md)的 **Unreleased** 下。手动发布，使用语义化版本标签（`vMAJOR.MINOR.PATCH`）。在 `0.x` 阶段，破坏性变更需提升次版本号并说明影响及备份要求。从 `v2` 起，遵循 Go 模块的主版本路径规则（例如 `/v2` 后缀）。

打标签或发布源码包之前：

1. 在发布提交中，将 [Go 共用版本](internal/version/version.go) 和 [Web 包版本](web/package.json) 改为去掉 `v` 的标签版本，同步更新 [npm 锁文件](web/package-lock.json) 中根包的版本。将 **Unreleased** 下的改动移入带日期的版本条目。源码中的版本号不代表已经发布。
2. 在该提交的干净仓库副本中，运行上面的完整隔离测试、沙箱 `--check`、首次运行测试和文档检查。
3. 用 `bin/mogud --version` 和 `bin/mogu --version` 核对项目版本。`mogu` 另会显示独立的协议版本（`proto.Version`），仅在协议不兼容时提升，并在变更记录中说明。
4. 写明支持的后端（Pi 和原生 Codex App Server）、测试平台（Linux）和[已知限制](docs/guide.zh-CN.md#已知限制)。分别说明模拟进程、离线握手与真实推理的验证范围。
5. 如发布二进制，只包含 `bin/mogu` 和 `bin/mogud`；`bin/ptyshot` 是开发工具，不属于发布内容。
6. 源码包排除构建产物（`bin/`）、沙箱目录、daemon 与客户端状态、凭据、缓存、会话文件及所有个人后端目录。
7. 保持 `LICENSE` 不变（包括现有版权声明），保留源码中“移植自 pi-goui”的注释。
8. 安装说明包含 `git clone https://github.com/yaocccc/mogu.git` 后 `make build`，以及 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`；确认两种方式在打标签的源码上仍可用。发布流程真正提供二进制之前，不写下载地址。
9. 核对中英文文档内容一致。
