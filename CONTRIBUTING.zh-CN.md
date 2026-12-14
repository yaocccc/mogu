# 参与 Mogu 开发

[English](CONTRIBUTING.md) · [README](README.zh-CN.md) · [文档导航](docs/README.zh-CN.md)

daemon（`mogud`）支持 Pi 和原生 Codex App Server。终端（`mogu`）、[浏览器](web/README.md#简体中文)和第三方客户端都使用[公开协议](docs/protocol.zh-CN.md)。本文介绍本地开发、测试与源码发布。

Mogu 是开源项目，会持续迭代，欢迎在 <https://github.com/yaocccc/mogu> 提交 issue 和 PR。较大的改动，尤其是[路线图](README.zh-CN.md#路线图)上的方向，请先开 issue 讨论方向，再动手写代码。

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
internal/threads    会话排序
internal/statefile  状态文件操作
internal/require    测试断言
internal/client     WebSocket 客户端库，不含界面
internal/tui/**     Bubble Tea 界面、渲染、输入、主题、tui.json
internal/archtest   依赖方向测试
examples/           独立客户端、后端配置和 Webhook 接收端
web/                浏览器客户端（Vue 3、Tailwind CSS；独立的 npm 工程，见 web/README.md）
tests/              模拟 Pi 和 Codex、e2e-env.sh 沙箱、ptyshot（PTY 截图工具）
```

`internal/archtest` 守护以下规则，新增包时同步更新：

- `view` 不导入本模块其他包；`proto` 只导入 `view`；`endpoint` 只导入 `proto` 和 `view`。
- `cmd/mogud` 与 `internal/daemon/**` 不依赖 `client`、`tui` 和 Bubble Tea。
- `internal/client` 不依赖 `tui`、`daemon` 和 Bubble Tea；`cmd/mogu` 与 `internal/tui/**` 不依赖 `internal/daemon`。
- `examples/**` 不导入本模块任何包：示例客户端只依赖协议。
- `driver`、`execution` 和 `catalog` 不依赖原生适配器。只有 `internal/daemon/catalog` 使用 SQLite，协议、展示模型、driver 和客户端不引入 SQLite。
- 会话正文由原生后端保存，索引记录身份、别名和操作收据。跨实例发送会新建独立会话。改动派发逻辑前请读[交接摘要](docs/protocol.zh-CN.md#交接摘要)。

公开协议只增不改。新增方法、事件和字段须向后兼容，客户端忽略未知字段与事件。只有不兼容变更才提升 `proto.Version`。修改协议时，在同一次改动中更新[中文协议](docs/protocol.zh-CN.md)、[英文协议](docs/protocol.md)和[使用手册中的索引](docs/guide.zh-CN.md#协议概览)。[最小客户端](examples/minimal-client/main.go)须保持独立，不引用本模块的任何包。

## 构建

```sh
make build          # 生成 bin/mogu 和 bin/mogud
```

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
```

`make test-changed` 比较工作区与 `HEAD`，包含已暂存和未忽略的新文件。它只测直接修改的 Go 包，不追踪依赖它们的包；修改 `go.mod`、`go.sum`、`tests/` 下的共享测试代码或删除整个包时会跑全量 Go 测试。修改 Web 代码时还会跑 `npm test`（需先在 `web/` 运行 `npm ci`）。加 `RACE=1` 会把 Go 测试切换为竞态模式，不重复跑普通测试。

`make test-fast` 在上述范围内进一步筛选：只跑有改动的 `*_test.go` 及与改动的 `x.go` 同目录的 `x_test.go` 中的顶层用例。找不到对应文件、改动资源或删除文件等情况回退到整包。只改 Web 源文件时先跑 Vitest 关联测试，没有命中则跑全部单测。显式 `RUN` 优先于自动筛选。共享辅助函数可能影响其他测试；两个增量入口都不跑浏览器，不代替合并前的全量回归。

全量运行或精确指定 `PKG=./internal/daemon`、`PKG=./internal/tui` 时，这两个包各编译一次，按 CPU 数分片到独立沙箱；其他包由 Go 调度。`RUN` 和包通配符使用原生 `go test`。成功后仅将顶层用例名和耗时保存在 `GOCACHE/mogu-shards`，用于均衡后续分片，不跳过测试。排查测试顺序问题时用 `make test JOBS=1` 关闭分片。

**给桌面留出 CPU**：在有 `taskset` 的 Linux 上，Make 构建、测试及 Web E2E 默认共享当前允许的前一半逻辑 CPU（向上取整），并降低调度优先级。用 `make test MOGU_CPUS=4` 进一步限制，或用 `MOGU_CPUS=all` 使用当前允许的全部 CPU。`JOBS` 只调整分片，不改变 CPU 预算。其他系统不保证硬限制。直接运行 `go` 不经过此入口；需要限核时可用 `bash tests/local-cpu.sh go vet ./...`。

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

### 用沙箱 daemon 手动检查

在仓库根目录另开 Bash。截图完成前保持 daemon 运行。退出时的清理函数只停止本 shell 启动的沙箱进程。

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
make build
go build -o bin/ptyshot ./tests/ptyshot
trap mogu_daemon_stop EXIT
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

`web/` 是独立的 npm 工程，需要 Node 20.19 或更新版本。构建 `mogu` 和 `mogud` 不需要 Node。CI 会在每次 push 和 pull request 时运行第一组命令。请在仓库根目录另开 shell，详见 [Web 开发与验证](web/README.md#开发与验证)。

```sh
cd web
npm ci
npm test                 # 单元测试，包括 src/protocol/types.ts 与 Go 源码的一致性检查
npm run build            # 类型检查，然后构建静态站点
```

在 `web/` 下运行浏览器测试。脚本用模拟 Pi 和 Codex 进程自行启动沙箱 daemon，使用本机 Playwright Chromium 缓存或 `MOGU_CHROMIUM`，不会下载浏览器。CI 未运行此项。

```sh
npm run e2e              # 运行全部 e2e/*.spec.mjs；截图保存在它打印的沙箱目录里
```

修改协议时，必须在同一次改动中更新 `web/src/protocol/types.ts`；Go 侧的方法、事件、错误码或 JSON 字段在其中缺失时，`npm test` 会失败。

## 文档

项目 README、贡献指南、[文档导航](docs/README.zh-CN.md)、使用手册、协议和通知 都需同步更新中英文。Web README 在同一文件内维护中文说明。功能落地后按首次提交日期（北京时间）在两份 README 的路线图中记录，未排期的方向不填日期。新增文档时补充导航并核对相对路径、标题锚点与示例。

协议名称以 [proto.go](internal/proto/proto.go)、[routes.go](internal/proto/routes.go) 和 [pairing.go](internal/proto/pairing.go) 为准。

## 源码发布检查单

目前没有发布自动化。打标签或发布源码包之前：

1. 从干净的源码副本开始（例如重新克隆，或导出到临时目录），不要直接用工作目录。
2. 在该副本中运行上面的完整隔离测试，再做一次沙箱 `--check`。
3. 确认版本：`bin/mogud --version`（daemon 版本，位于 `internal/daemon/server.go`）和 `bin/mogu --version`（协议版本 `proto.Version`）。只有不兼容变更才提升协议版本，并在发布说明中写明。
4. 写明支持的后端（Pi 和原生 Codex App Server）、测试平台（Linux）和[已知限制](docs/guide.zh-CN.md#已知限制)。分别说明模拟进程、离线握手与真实推理的验证范围。
5. 如发布二进制，只包含 `bin/mogu` 和 `bin/mogud`；`bin/ptyshot` 是开发工具，不属于发布内容。
6. 源码包排除构建产物（`bin/`）、沙箱目录、daemon 与客户端状态、凭据、缓存、会话文件及所有个人后端目录。
7. 保持 `LICENSE` 不变（包括现有版权声明），保留源码中“移植自 pi-goui”的注释。
8. 安装说明包含 `git clone https://github.com/yaocccc/mogu.git` 后 `make build`，以及 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`；确认两种方式在打标签的源码上仍可用。发布流程真正提供二进制之前，不写下载地址。
9. 核对中英文文档内容一致。
