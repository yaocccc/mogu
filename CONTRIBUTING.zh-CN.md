# 参与 Mogu 开发

[文档](README.md#文档) · [测试指南](docs/testing.zh-CN.md) · [English](CONTRIBUTING.md)

欢迎提交 [Issue 和 PR](https://github.com/yaocccc/mogu)。较大改动，尤其是[路线图](README.md#路线图)方向，请先开 Issue 讨论方案。安全问题请按[安全政策](SECURITY.md)私下报告。

## 构建与免账号体验

在支持 pidfd 的 Linux 上准备 Go 1.26+（见 `go.mod`）、Bash、`make`、`git` 和 Python 3.9+（`python3`）。在仓库根目录先试运行，不需要模型账号或 Node.js：

```sh
make dev
```

它在临时目录中启动隔离的后台服务和模拟 Pi。发送 `hello` 后用 `/quit` 退出并清理。非交互环境会在 `mogud doctor` 和 `mogu --check` 通过后退出。

要生成 `bin/mogu` 和带内嵌 Web 的 `bin/mogud`，另装 [Node.js 和 npm](docs/testing.zh-CN.md#web-测试与-e2e)，再运行 `make build`。

## 常用改动与验证

| 关注领域 | 主要位置 |
| --- | --- |
| 后台服务（`mogud`）与后端适配 | `cmd/mogud`、`internal/daemon/**`（后端与提供方逻辑仅在 `internal/daemon/backend/`） |
| 终端（TUI）与无界面客户端 | `cmd/mogu`、`internal/tui/**`、`internal/client` |
| Web 客户端与试验性 Android 壳 | `web/`（见 [Web 开发与验证](web/README.md#开发与验证)） |
| 协议、展示模型与加密传输 | `internal/proto`（v16）、`internal/view`、`internal/secure`、`internal/endpoint` |
| 架构守卫、测试沙箱与文档 | `internal/archtest`、`tests/`、`docs/`、`examples/` |

从仓库根目录运行 `make test`。它和 PR CI 按相同规则选择检查。后端测试只用隔离沙箱与模拟程序，不读个人登录和会话。

| 目的 | 命令 |
| --- | --- |
| 预览改动会触发哪些检查 | `make test PLAN=1` |
| 检查整个分支，包括已提交的改动 | `make test BASE=main` |
| 只跑一个 Go 包，例如协议包 | `make test PKG=./internal/proto` |
| 修改测试设施或发布前全量检查 | `make verify` |

[测试指南](docs/testing.zh-CN.md)列出了用例筛选、压测、沙箱隔离、Web E2E、PTY 脚本和 CI 复现方法。

## 架构与边界

`internal/archtest/`（`deps_test.go`、`backend_test.go`、`backend_boundary_test.go`）与 `web/tests/backend-boundary.test.ts` 强制守护以下边界：

- **纯客户端：** `cmd/mogu`、`internal/tui/**` 与 `internal/client` 不导入 `internal/daemon`；`cmd/mogud` 与 `internal/daemon/**` 不导入 `client`、`tui` 或 Bubble Tea；`examples/**` 不导入本模块任何包。
- **同级后端：** 后端和模型提供方特有逻辑只放在 `internal/daemon/backend/`。核心 daemon、终端（TUI）和 Web 只按能力和接口判断；后端标识字面量（从 `backend/*.go` 自动扫描）及硬编码提供方名称在 `internal/daemon/backend/` 之外和 Web 生产代码中均被禁止。
- **依赖隔离：** `modernc.org/sqlite` 直接导入仅限 `internal/daemon/catalog` 与只读的 `internal/daemon/backend/agy/store`（传递依赖受 `deps_test.go` 守卫）；`gopher-lua` 仅限 `internal/daemon/plugin/...`；`github.com/modelcontextprotocol/go-sdk` 仅限 `internal/daemon/mcp/...`。
- **1.0 前演进策略：** 不保留旧数据格式、旧协议回退或迁移代码。必须保留 Pi/Codex/Antigravity CLI 原生历史读取、防重复发送的投递账本（回执与结算）以及破坏性变更前的一致备份。
- **协议同步：** 不兼容改动提升 `proto.Version`（握手拒绝版本不符）；同版本内忽略未知字段和事件。改协议须同一次提交同步更新 [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md) 与 [docs/protocol.md](docs/protocol.md)（含协议索引），在仓库根目录运行 `go generate ./internal/proto` 重新生成 `web/src/protocol/types.generated.ts`（源自 `internal/proto` 和 `internal/view`），并按需更新 `web/src/protocol/types.ts` 的 RPC 与事件映射。

完整依赖矩阵、会话/索引/MCP 架构与新增后端检查单见[架构设计](docs/architecture.zh-CN.md)与[后端接入指南](docs/backends.zh-CN.md)；AI 协作快速边界见 [AGENTS.md](AGENTS.md)。

## 文档规范

每个主题保持单一权威来源，通过链接关联，避免重复维护。改动须同步中英文双语文档：

- 首页：`README.md`（中文默认）与 `README.en.md`（英文）
- 贡献指南：`CONTRIBUTING.zh-CN.md` 与 `CONTRIBUTING.md`
- 专题文档：`docs/*.zh-CN.md` 对应 `docs/*.md`
- Web 文档：`web/README.md`（同页双语，中文在前）

新增文档须在 [README 文档导航](README.md#文档) 与英文首页文档导航补充入口。在保留 Git 元数据的仓库中运行 `python3 tests/check-docs.py`（需 Python 3.9+、`luac`、`sh`、Bash），校验仓内链接、标题锚点、围栏示例语法（`json`/`jsonl`/`sh`/`bash`/`lua`）、表格列宽、双语标题与行内技术词镜像，以及相对全部非测试 `internal/proto/*.go` 文件（如 [proto.go](internal/proto/proto.go) 和 [routes.go](internal/proto/routes.go)）的协议索引完整性。

## 源码发布检查单

每项用户可见改动均记录在 [CHANGELOG.md](CHANGELOG.md) 的 **Unreleased** 下，发布时手动打语义化标签（`vMAJOR.MINOR.PATCH`）。`0.x` 阶段破坏性变更提升次版本号并写明影响与备份步骤；`v2` 起遵循 Go 主版本模块路径规则（`/v2`）。

打标签或发布源码包前，逐项核对：

1. 在发布提交中将 [internal/version/version.go](internal/version/version.go)、[web/package.json](web/package.json) 与 [web/package-lock.json](web/package-lock.json) 根包版本改为去掉 `v` 的标签，并将 `CHANGELOG.md` 的 **Unreleased** 移入带日期条目。
2. 在该提交的干净副本中运行全量验证 `make verify`（详见 [CI 与本地复现](docs/testing.zh-CN.md#ci-与本地复现)）。
3. 用 `bin/mogud --version` 与 `bin/mogu --version` 核对版本（`mogu` 另输出 `proto.Version`，仅协议不兼容时变更）。
4. 写明支持的后端（Pi、原生 Codex App Server 与 Antigravity CLI）、测试平台（Linux）与[已知限制](docs/configuration.zh-CN.md#已知限制)，分别注明模拟测试、离线握手与真实推理的验证范围。
5. 命令行二进制包仅包含 `bin/mogu` 和 `bin/mogud`（`bin/ptyshot` 为开发工具）。如另发试验性 Android 包，递增 `web/android/app/build.gradle` 的 `versionCode`，运行 `make apk`，核对版本、签名有效性与签名者一致性后单独上传，切勿发布密钥库。
6. 源码包排除构建产物（`bin/`）、沙箱、daemon/客户端状态、凭据、缓存、会话文件及个人后端目录。
7. 确认 `git clone https://github.com/yaocccc/mogu.git` + `make build` 与 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` 在标签源码上可用；实际发布二进制前不写下载地址，并确认中英文文档一致。
