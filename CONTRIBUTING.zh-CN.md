# 参与 Mogu 开发

[English](CONTRIBUTING.md) · [README](README.zh-CN.md)

Mogu 由 daemon（`mogud`）和终端客户端（`mogu`）组成，目前只支持 Pi 后端。本文面向本仓库的贡献者与维护者。

Mogu 是开源项目，会持续迭代，欢迎在 <https://github.com/yaocccc/mogu> 提交 issue 和 PR。较大的改动，尤其是[路线图](docs/roadmap.zh-CN.md)上的方向，请先开 issue 讨论方向，再动手写代码。

## 环境要求

- Linux（目前唯一测试过的平台）
- Go 1.26（见 `go.mod`）
- `make`、`git`、`python3`（测试会运行 Python 写的假 Pi，并创建临时 Git 仓库）

开发和测试都不需要真实的 Pi、模型账号或凭据。

## 目录与依赖规则

```
cmd/mogud           daemon 入口（手动启动，客户端不会自动拉起）
cmd/mogu            终端客户端（纯客户端）
internal/proto      WebSocket 协议：方法、事件、数据类型
internal/view       daemon 产出、客户端渲染的展示模型
internal/endpoint   状态目录与发现记录（daemon.json）
internal/daemon/**  Pi 进程、会话写锁、投影、项目、Git、WS 服务
internal/client     WebSocket 客户端库，不含界面
internal/tui/**     Bubble Tea 界面、渲染、输入、主题、tui.json
internal/archtest   依赖方向测试
examples/           只依赖协议的示例客户端
web/                浏览器客户端（Vue 3、Tailwind CSS；独立的 npm 工程，见 web/README.md）
tests/              假 Pi、e2e-env.sh 沙箱、ptyshot（PTY 截图工具）
```

`internal/archtest` 守护以下规则，新增包时同步更新：

- `view` 不导入本模块其他包；`proto` 只导入 `view`；`endpoint` 只导入 `proto` 和 `view`。
- `cmd/mogud` 与 `internal/daemon/**` 不依赖 `client`、`tui` 和 Bubble Tea。
- `internal/client` 不依赖 `tui`、`daemon` 和 Bubble Tea；`cmd/mogu` 与 `internal/tui/**` 不依赖 `internal/daemon`。
- `examples/**` 不导入本模块任何包：示例客户端只依赖协议。

协议只增不改：新增方法、事件、字段须向后兼容，接收方忽略未知内容。只有不兼容变更才提升 `proto.Version`。协议是面向第三方客户端的公开契约：改协议必须在同一次改动中同步 [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md)、[docs/protocol.md](docs/protocol.md)（以及使用手册中的索引），[examples/minimal-client](examples/minimal-client/main.go) 也必须保持不引用本模块的任何包。更多设计约束见 [AGENTS.md](AGENTS.md)。

## 构建

```sh
make build          # 生成 bin/mogu 和 bin/mogud
```

## 隔离测试

先 source 沙箱脚本，并且**在同一个 shell 里**执行后续命令。它把 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 指向临时目录，并清除 `MOGU_URL`、`MOGU_TOKEN`、`PI_BIN`，因此不会读写你真实的会话、设置、凭据或 daemon。

CI（`.github/workflows/ci.yml`）会在每次 push 和 pull request 时运行同一组命令。

```sh
. tests/e2e-env.sh
test -z "$(gofmt -l .)"
make build
go vet ./...
go test -count=1 ./...
GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s
```

测试不得调用真实模型、读取真实凭据或 OAuth 登录、访问额度接口，也不得改动用户的状态目录与会话锁（`~/.config/mogu`）、Pi agent 目录或 Pi 设置。请使用假 Pi（`tests/fake_rpc.py`、`tests/fake_daemon_*.py`）、假 HTTP transport 和临时测试数据。

### 用沙箱 daemon 手动检查

```sh
. tests/e2e-env.sh
make build
mogu_daemon_start --no-plan-usage    # 在沙箱内用假 Pi 启动 bin/mogud
bin/mogu --check                        # 以 JSON 打印 daemon.info
mogu_daemon_stop
```

`mogu_daemon_start` / `mogu_daemon_stop` 只管理沙箱状态目录里记录的 daemon。不要停止或重启不是你为测试启动的 daemon。

改动界面时，构建截图工具并在 PTY 中驱动客户端：

```sh
go build -o bin/ptyshot ./tests/ptyshot
bin/ptyshot -w 110 -h 32 -- bin/mogu -- wait:1000 key:ctrl+n wait:1200 shot
```

至少检查小终端（80×24）和大终端，并如实说明实际运行了哪些检查。

### Web 客户端

`web/` 是独立的 npm 工程（需要 Node 20.19 或更新版本）；构建 `mogu` 和 `mogud` 不需要 Node。CI 会在每次 push 和 pull request 时运行第一组命令。

```sh
cd web
npm ci
npm test                 # 单元测试，包括 src/protocol/types.ts 与 Go 源码的一致性检查
npm run build            # 类型检查，然后构建静态站点
```

浏览器测试会自己启动带假 Pi 的沙箱 daemon。它们需要本机 Playwright 缓存里的 Chromium，且不会自动下载，所以不在 CI 中运行：

```sh
npm run e2e              # 运行全部 e2e/*.spec.mjs；截图保存在它打印的沙箱目录里
```

修改协议时，必须在同一次改动中更新 `web/src/protocol/types.ts`；Go 侧的方法、事件、错误码或 JSON 字段在其中缺失时，`npm test` 会失败。

## 文档

中英文文档成对维护：`README.md` / `README.zh-CN.md`、`docs/guide.md` / `docs/guide.zh-CN.md`、`docs/roadmap.md` / `docs/roadmap.zh-CN.md`、`docs/protocol.md` / `docs/protocol.zh-CN.md`、`CONTRIBUTING.md` / `CONTRIBUTING.zh-CN.md`。同一次改动里同步修改两种语言。协议字段以 `internal/proto/proto.go` 为准；代码与文档不一致时以代码为准并修正文档。

## 源码发布检查单

目前没有发布自动化。打标签或发布源码包之前：

1. 从干净的源码副本开始（例如重新克隆，或导出到临时目录），不要直接用工作目录。
2. 在该副本中运行上面的完整隔离测试，再做一次沙箱 `--check`。
3. 确认版本：`bin/mogud --version`（daemon 版本，位于 `internal/daemon/server.go`）和 `bin/mogu --version`（协议版本 `proto.Version`）。只有不兼容变更才提升协议版本，并在发布说明中写明。
4. 确定发布范围并写进发布说明：支持的后端（仅 Pi）、测试过的平台（Linux）、手册中列出的未实现项。
5. 如发布二进制，只包含 `bin/mogu` 和 `bin/mogud`；`bin/ptyshot` 是开发工具，不属于发布内容。
6. 不要打包构建产物（`bin/`）、沙箱目录、`tui.json`、`daemon.json`、`token`、缓存、会话文件或个人 `~/.pi` 下的任何内容。
7. 保持 `LICENSE` 不变（包括现有版权声明），保留源码中“移植自 pi-goui”的注释。
8. 安装说明包含 `git clone https://github.com/yaocccc/mogu.git` 后 `make build`，以及 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`；确认两种方式在打标签的源码上仍可用。发布流程真正提供二进制之前，不写下载地址。
9. 核对中英文文档内容一致。
