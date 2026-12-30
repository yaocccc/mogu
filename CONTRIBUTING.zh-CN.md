# 参与 Mogu 开发

[English](CONTRIBUTING.md) · [README](README.zh-CN.md) · [文档导航](README.zh-CN.md#文档) · [架构设计](docs/architecture.zh-CN.md) · [测试指南](docs/testing.zh-CN.md)

本文介绍仓库结构、开发规范、文档约定与源码发布流程。`mogud` 运行 Pi、原生 Codex App Server 与 Antigravity CLI（`agy acp`）；`mogu`（TUI）、[Mogu Web](web/README.md#简体中文) 及第三方客户端均通过[公开协议](docs/protocol.zh-CN.md)连接。

欢迎在 <https://github.com/yaocccc/mogu> 提交 issue 与 PR。较大改动——尤其是[路线图](README.zh-CN.md#路线图)方向——请先开 issue 对齐方案。不要在公开渠道报告漏洞，请遵循[安全政策](SECURITY.md)。

## 环境要求

- Linux（目前唯一测试过的平台）。
- Go 1.26（见 `go.mod`）。
- Bash、`make`、`git` 与 `python3`，用于沙箱隔离、临时 Git 仓库与假后端夹具。

常规测试使用模拟的 Pi、Codex 与 Antigravity CLI 进程，无需真实模型账号或凭据。`web/` 所需的 Node.js（`^22.22.2 || ^24.15.0 || >=26.0.0`）与 Chromium 要求见[测试指南](docs/testing.zh-CN.md#web-测试与-e2e)。

## 目录结构

```text
cmd/mogud           daemon 入口（手动启动，客户端绝不自动拉起）
cmd/mogu            终端界面（纯协议客户端）
internal/proto      公开 WebSocket 协议 v16：方法、事件、线格式 DTO
internal/view       daemon 产出、客户端渲染的展示模型
internal/endpoint   状态目录路径与本机发现记录（daemon.json）
internal/secure     Noise NNpsk0 加密传输与记录分片
internal/daemon/**  同级后端、driver/execution/catalog、交接、MCP、插件、toolview、额度、WS
internal/filematch  共用的 @文件补全排序
internal/statefile  原子状态文件读写辅助
internal/maputil    轻量 map 辅助
internal/version    共用项目版本与 Git 构建修订号
internal/require    测试专用断言辅助
internal/client     无界面的 WebSocket 客户端库
internal/tui/**     Bubble Tea 终端客户端、渲染、输入、主题、tui.json
internal/archtest   依赖方向与后端边界守卫测试
examples/           独立协议客户端、Lua 插件与 systemd 用户服务示例
web/                Vue 3 + Tailwind CSS v4 + TypeScript 单页应用（见 web/README.md）
tests/              假 Pi/Codex/AGY、e2e-env.sh 沙箱、分片运行器、ptyshot、check-docs.py
docs/               双语使用指南、协议参考、架构、后端与测试文档
```

## 架构与边界

`internal/archtest/`（`deps_test.go`、`backend_test.go`、`backend_boundary_test.go`）与 `web/tests/backend-boundary.test.ts` 强制守护以下分层：

- **纯客户端：** `cmd/mogu`、`internal/tui/**` 与 `internal/client` 不导入 `internal/daemon`；`cmd/mogud` 与 `internal/daemon/**` 不导入 `client`、`tui` 或 Bubble Tea；`examples/**` 不导入本模块任何包。
- **同级后端：** 后端和模型提供方特有逻辑只放 `internal/daemon/backend/`。核心 daemon、TUI 和 Web 只按能力与接口判断；后端标识字面量（从 `backend/*.go` 自动扫描）及硬编码提供方名称在 `internal/daemon/backend/` 之外及 Web 生产源码中均被禁止。
- **依赖隔离：** `modernc.org/sqlite` 的直接导入仅限 `internal/daemon/catalog` 与只读的 `internal/daemon/backend/agy/store` 适配包（传递依赖受 `deps_test.go` 守卫）；`gopher-lua` 仅限 `internal/daemon/plugin/...`；`github.com/modelcontextprotocol/go-sdk` 仅限 `internal/daemon/mcp/...`。
- **1.0 前演进策略：** 不保留旧数据格式、旧协议回退或迁移代码。必须保留 Pi/Codex/Antigravity CLI 原生历史读取、防重复发送的投递账本（回执与结算）以及破坏性变更前的备份。
- **协议同步：** 不兼容改动提升 `proto.Version`（握手拒绝版本不符）；同版本内忽略未知字段和事件。改协议须同一次提交同步更新 [docs/protocol.md](docs/protocol.md)、[docs/protocol.zh-CN.md](docs/protocol.zh-CN.md)（含协议索引）与 Web 类型。在仓库根目录运行 `go generate ./internal/proto`，从 `internal/proto` 和 `internal/view` 重新生成 `web/src/protocol/types.generated.ts`。按需更新 `web/src/protocol/types.ts` 中的 RPC 和事件映射。

完整依赖矩阵、会话/索引/MCP 架构与新增后端检查单，分别见[架构设计](docs/architecture.zh-CN.md)与[后端接入指南](docs/backends.zh-CN.md)；AI Agent 快速上下文见 [AGENTS.md](AGENTS.md)。

## 构建与免账号体验

```sh
make build          # 生成 bin/mogu 与内嵌 Web 的 bin/mogud（需要 Node.js 和 npm）
make dev            # 用模拟 Pi 启动隔离的回环沙箱体验（无需账号）
```

`make dev` 创建临时主目录、状态目录与工作目录并启动模拟 Pi（需要 Bash、支持 pidfd 的 Linux 与支持 pidfd 的 Python 3.9+）。直接发送 `hello`，再用 `/quit` 退出并自动清理。无终端时只运行 `mogud doctor` 与 `mogu --check` 后退出。

## 验证与测试

在仓库根目录执行，全程使用隔离沙箱（`HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME` 与假后端）。验证遵循「改动了什么，就验证什么」，本地与 PR CI 共用同一套选择逻辑：

| 场景 | 覆盖范围 | 命令 |
| --- | --- | --- |
| 日常开发与 PR | 按改动选择文档、设施自测、Go 整包及反向依赖（仅能确定影响范围的测试改动可精确到用例）、自动 `-race`、Web 单测、静态守卫、类型检查与 E2E | `make test`（多笔提交用 `BASE=main`；`PLAN=1` 预览计划） |
| 定向调试 | 指定 Go 包/用例（或在 `web/` 跑单文件 Vitest / `e2e/*.spec.mjs`） | `make test PKG=... [RUN=...] [RACE=1]` |
| 全量验证兜底 | 全量 `gofmt`、`go vet`、文档、测试设施自测、Web 单测与构建、`first-run`、全量 Go `-race` 与全量 E2E | `make verify`（设施改动、发布前、`main`、定时 CI） |
| 按需 · 压测 | Go 与 Web 压测（需安装 Web 依赖），或仅复跑 Go（零命中报错） | `make test-stress` 或 `make test-stress PKG=... RUN=... REPEAT=10` |

沙箱机制（`tests/e2e-env.sh`）、CPU 预算（`MOGU_CPUS`）、CI 复现、Web E2E 隔离规则、PTY/多后端脚本及基准测试详见[测试指南](docs/testing.zh-CN.md)。

## 文档规范

每个知识点保持单一权威来源，通过链接关联，避免重复维护。改动须同步对应的中英文双语文档（`README`、`CONTRIBUTING`、`docs/*.md` + `docs/*.zh-CN.md`，以及 `web/README.md` 的双语章节）。新增文档需在 [README 文档导航](README.zh-CN.md#文档)补充入口。

在保留 Git 元数据的仓库副本中运行 `python3 tests/check-docs.py`（需 Python 3.9+、`luac`、`sh` 和 Bash），校验仓内链接、标题锚点、围栏示例语法（`json`/`jsonl`/`sh`/`bash`/`lua`）、表格列宽、双语标题及行内技术词镜像，以及相对全部非测试 `internal/proto/*.go` 文件（如 [proto.go](internal/proto/proto.go) 和 [routes.go](internal/proto/routes.go)）的协议索引完整性。

## 源码发布检查单

每项用户可见改动均记录在 [CHANGELOG.md](CHANGELOG.md) 的 **Unreleased** 下。手动打语义化版本标签（`vMAJOR.MINOR.PATCH`）。`0.x` 阶段破坏性变更提升次版本号并写明影响与备份步骤；`v2` 起遵循 Go 主版本模块路径规则（`/v2`）。

打标签或发布源码包之前：

1. 在发布提交中将 [internal/version/version.go](internal/version/version.go)、[web/package.json](web/package.json) 与 [web/package-lock.json](web/package-lock.json) 的根包版本改为去掉 `v` 的标签，并将 `CHANGELOG.md` 的 **Unreleased** 移入带日期条目。
2. 在该提交的干净副本中运行全量验证（`make verify`，详见 [CI 与本地复现](docs/testing.zh-CN.md#ci-与本地复现)）。
3. 用 `bin/mogud --version` 与 `bin/mogu --version` 核对版本（`mogu` 另输出 `proto.Version`，仅协议不兼容时变更）。
4. 写明支持的后端（Pi、原生 Codex App Server 与 Antigravity CLI）、测试平台（Linux）与[已知限制](docs/configuration.zh-CN.md#已知限制)，分别注明模拟测试、离线握手与真实推理的验证范围。
5. 命令行二进制包仅包含 `bin/mogu` 和 `bin/mogud`（`bin/ptyshot` 为开发工具）。如另发试验性 Android 包，递增 `web/android/app/build.gradle` 的 `versionCode`，执行 `make apk`，核对 APK 版本、签名有效性与签名者一致性后单独上传。切勿发布密钥库。
6. 源码包排除构建产物（`bin/`）、沙箱、daemon/客户端状态、凭据、缓存、会话文件及个人后端目录。
7. 确认 `git clone https://github.com/yaocccc/mogu.git` + `make build` 与 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` 在标签源码上均可用；实际发布二进制前不写下载地址。
8. 核对中英文文档一致。
