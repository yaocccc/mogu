# Mogu（蘑菇）

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | 简体中文 · [快速开始](#构建与运行) · [浏览器客户端](web/README.md#简体中文) · [文档](#文档) · [路线图](#路线图)

Mogu 是一个开源、轻量、灵活的 agent 编排器。daemon 负责运行编程 agent 并保持会话存活；客户端通过一份公开的 WebSocket JSON 协议连接 daemon，因此关掉终端后可以重新接回，可以在多台设备上实时查看同一会话，也可以自行编写客户端。

<a id="demo"></a>

https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b

英文演示（15 秒） · 模拟会话 · [MP4 文件](docs/media/mogu.mp4)

> Mogu 仍在活跃开发中。终端与浏览器客户端均支持 [Pi](https://pi.dev/) RPC、原生 Codex App Server 与 Antigravity CLI（`agy acp`）。如需指定后端，启动前先看[选择后端](docs/configuration.zh-CN.md#选择后端)。

源码：<https://github.com/yaocccc/mogu>（Go 模块 `github.com/yaocccc/mogu`），构建两个程序：

- **`mogud`**：daemon。负责管理 Pi RPC、原生 Codex App Server 与 Antigravity CLI（`agy acp`）进程、维护运行中会话状态与操作回执、托管可选 Lua 插件，并提供统一 WebSocket 协议（RPC v11）。
- **`mogu`**：终端界面，纯协议客户端。不读 daemon 主机文件，也不启动 agent，本机与远程连接方式一致。

## 环境要求

- Linux（目前唯一开发与测试过的平台）。
- 从源码构建需要 Go 1.26+ 与 `make`（Node.js 仅在使用可选的[浏览器客户端](web/README.md#简体中文)时需要）。
- 在 daemon 主机安装并配置要启用的 `pi`、`codex`、`agy` 或其组合；Mogu 不代为登录。

## 构建与运行

### 1. 构建或安装

**从本地源码构建**（生成 `bin/mogud` 和 `bin/mogu`；固定版本请先检出对应标签）：

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build
```

**也可以用 `go install` 安装**（固定版本请将两条命令中的 `@latest` 换为如 `@v0.3.0`；将 `$GOBIN` 或 `$(go env GOPATH)/bin` 加入 `PATH` 后，下文命令可省略 `bin/`）：

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

### 2. 选择后端

先在 daemon 主机确认要使用的原生 CLI 能独立回复一条简单消息。已有 `mogud.json` 时跳过初始化；否则执行下表中的**任一条**命令明确启用后端：

| 后端 | 命令 |
| --- | --- |
| 仅 Pi | `bin/mogud init --backend pi` |
| 仅 Codex（无需安装 Pi） | `bin/mogud init --backend codex` |
| 仅 Antigravity CLI | `bin/mogud init --backend agy` |
| Codex 和 Pi | `bin/mogud init --backend codex,pi` |

直接运行 `bin/mogud init` 可交互式选择；加 `--dry-run` 仅预览 JSON 不写文件。初始化是可选的，不会覆盖已有配置。未显式配置 `backends` 时，`mogud` 启用 Pi，并在启动时自动发现可执行文件和存储目录均可用的 Codex 和 Antigravity CLI。TUI 与 Web 各自按 daemon 记住上次明确选择的模型。新草稿尚未选模时，优先使用该实例上的同一模型，否则按目录顺序选首个可用模型。详见[选择后端](docs/configuration.zh-CN.md#选择后端)。

### 3. 启动 daemon 并发送第一条消息

终端 1 —— 先做离线本机自检，通过后在前台运行 `mogud`（`Ctrl+C` 停止）：

```sh
bin/mogud doctor && bin/mogud
```

终端 2 —— 检查连通性与协议兼容性，再打开终端界面：

```sh
bin/mogu --check && bin/mogu
```

未指定 `--url` 和 `MOGU_URL` 时，`--check` 经私有 Unix socket 检查本机 daemon（无需配对），交互启动 `mogu` 则可能连回上次使用的 daemon。两者都不会启动 `mogud` 或测试模型。

- 若出现「设置项目」，核对 daemon 主机目录并按 `Enter` 创建（也可用 `bin/mogu --cwd /path/to/project` 指定目录）。之后可用 `/project` 切换或添加目录，点侧栏顶部的 daemon 菜单核对所连主机。
- 按 `Ctrl+L` 选择模型，发送一条简单消息（例如「只回复你好，不要使用工具」）。首次发送才创建会话，真实请求可能计费。用 `/resume` 重开历史，用 `/help` 查看快捷键。

想免账号体验终端界面？运行 [`make dev`](CONTRIBUTING.zh-CN.md#构建与免账号体验)，在临时沙箱中使用模拟后端体验。

### 4. 可选：启动浏览器客户端

保持 `mogud` 运行，安装受支持的 [Node.js 版本](docs/testing.zh-CN.md#web-测试与-e2e)后，在仓库根目录执行：

```sh
cd web
npm ci
npm run dev
```

打开 Vite 打印的地址（通常为 `http://127.0.0.1:5174/`）。在 daemon 主机另开终端运行 `bin/mogud --pair`（在 `PATH` 中则用 `mogud --pair`），在网页点「添加 daemon」并填入配对信息，核对两端 6 位校验码后在主机批准。即使本机浏览器也必须配对。静态部署与远程访问见 [Web 指南](web/README.md#简体中文)。

## 功能

[![终端、桌面浏览器和手机浏览器中的同一条 Mogu 会话](docs/media/mogu-poster.webp)](#demo)

- **持久多会话工作区：** 多标签会话、流式 Markdown、工具卡片、直接发送（支持运行中注入）、中止与按轮[分叉](docs/guide.zh-CN.md#从此轮分叉)。客户端断开不会中断运行中的任务，多端可同时跟随同一会话。
- **同级多后端路由：** 在 `/model` 本地选择模型、思考档位与下一轮的原生 Codex 速度。会话固定归属一个实例；换实例须用 `/handoff` 准备含脱敏 Markdown [交接节选](docs/configuration.zh-CN.md#选择后端)的独立草稿，核对后显式发送。
- **统一 Dashboard 与多机追踪：** 「概览」卡片汇总今日统计、活动热力图和近 7 天 Token 用量；另有内置[套餐额度](docs/configuration.zh-CN.md#套餐额度与账号)（默认关闭），以及[启动时关注](docs/configuration.zh-CN.md#启动时关注)的各主机实时会话。
- **交互对话框与统一问卷：** 在 TUI 和 Web 响应后端审批、输入及单题/多步[交互问卷](docs/guide.zh-CN.md#问卷与对话框)（Pi MCP `ask_question`、Codex 原生 `request_user_input` 与 Antigravity CLI 原生 ACP 表单；多端先答先得）。
- **可扩展 Lua 插件与声明式工具视图：** 显式启用的 daemon 侧 [Lua 插件](docs/plugins.zh-CN.md)（共享 Todo、`/context`、提示词模板、[Telegram 通知](docs/notifications.zh-CN.md)与声明式[工具视图及 Worker](docs/tool-views.zh-CN.md)），TUI 与 Web 原生共享渲染。
- **桌面与移动 Web 客户端：** 响应式抽屉布局、助手回复文件原地预览与各端独立本地偏好。

## 安全与数据

- **Mogu 不是沙箱。** 任何已配对设备都能以 daemon 用户的权限运行启用的 agent 与工具。只配对可信设备，丢失时用 `mogud pair revoke` 立即撤销。见[配对与远程访问](docs/configuration.zh-CN.md#配对与远程访问)。
- **同时备份状态目录与原生历史。** `mogud` 将配置、凭据与会话索引存在 `~/.config/mogu`（`MOGU_STATE_DIR`），对话正文归 Pi、Codex 与 Antigravity CLI 保存。升级或迁移前请[停写并同时备份两者](docs/configuration.zh-CN.md#停写备份与恢复)，切勿让其他 daemon 或独立原生 CLI 并发写入同一会话。
- **WebSocket 加密不等于 HTTPS。** `mogud` 默认监听回环地址，所有 TCP WebSocket 即使经 `ws://` 也使用 Noise 加密，无明文回退。但经 `http://` 加载的网页仍可能在传输中被篡改：仅在回环或可信网络使用 HTTP，跨不可信网络请用可信 HTTPS/WSS 反向代理或 [SSH 隧道](docs/configuration.zh-CN.md#ssh-隧道)。见[私网直连](docs/configuration.zh-CN.md#私网直连)与[传输加密](docs/protocol.zh-CN.md#传输加密)。
- **套餐额度对外请求控制。** 内置额度默认关闭，但第三方客户端仍可直接订阅 `usage.plans`；启动 `mogud` 时加 `--no-plan-usage` 可禁止全部额度查询。

## 自己写客户端

任何支持 JSON 和 WebSocket 的语言都可接入 `mogud`。[协议指南](docs/protocol.zh-CN.md)涵盖连接、Noise/CPace 传输加密、订阅、路由提交、回执恢复及完整协议索引。参考无 Mogu 包依赖的[最小 Go 客户端](examples/minimal-client/main.go)。

## 理念

- **协议优先。** daemon 的全部能力经同一份公开 WebSocket + JSON 协议暴露，官方客户端没有私有通道。
- **核心小而清晰。** daemon 负责进程、状态与投递安全；客户端负责展示与偏好。
- **把定制权交给用户。** 像 Pi 一样，鼓励可组合的扩展与可替换客户端，而非固化流程。

## 路线图

已发布变更见 [CHANGELOG.md](CHANGELOG.md)，当前限制见[已知限制](docs/configuration.zh-CN.md#已知限制)。较大改动请先开 issue 讨论（见[贡献指南](CONTRIBUTING.zh-CN.md)）。

| 方向 | 现状 | 目标 |
| --- | --- | --- |
| 更多客户端 | TUI 与 Web 共用[协议 v11](docs/protocol.zh-CN.md)，偏好各端本地保存 | 完善 Web 并探索 Android 等客户端，与第三方客户端保持同等能力 |
| 插件系统 | 试用：显式启用的 Lua 插件支持事件、命令、状态、卡片、摘要与[声明式工具视图](docs/tool-views.zh-CN.md) | 扩展安全的插件集成与界面块能力 |
| 更多后端 | Pi、原生 Codex App Server 与 Antigravity CLI（`agy acp`）同级接入 `driver.Driver` | 扩展 Antigravity CLI 可选能力（见[遗留问题与验收条件](docs/testing.zh-CN.md#遗留问题与验收条件)），并在保持协议兼容的前提下评估 Claude Code 等其他后端 |
| 多机与中继 | 多机侧栏、启动时关注、私网/SSH/TLS 代理直连 | 丰富的跨 daemon 视图与经认证的中继转发 |

## 文档

| 角色 / 想做什么 | 从这里开始 |
| --- | --- |
| **日常使用（TUI）** | [使用指南](docs/guide.zh-CN.md)（Dashboard、侧栏、`/model`、快捷键、命令、`tui.json`） |
| **浏览器客户端** | [Web 指南](web/README.md#简体中文)（启动、配对、移动布局、文件预览、Web 开发） |
| **配置与运维** | [配置与运维](docs/configuration.zh-CN.md)（选后端、`mogud.json`、CLI 参数、配对、SSH/私网、额度、systemd、备份、排障） |
| **插件、Worker 与通知** | [Lua 插件](docs/plugins.zh-CN.md) · [工具视图与 Worker](docs/tool-views.zh-CN.md) · [Telegram 通知](docs/notifications.zh-CN.md) |
| **编写客户端与协议规范** | [协议指南与索引](docs/protocol.zh-CN.md) · [最小 Go 客户端](examples/minimal-client/main.go) |
| **架构设计与新增后端** | [架构设计与 MCP](docs/architecture.zh-CN.md) · [后端接入指南](docs/backends.zh-CN.md) · [贡献指南](CONTRIBUTING.zh-CN.md) |
| **会话重构任务** | [02 身份与索引](tasks/02-session-identity.zh-CN.md) · [03 消息队列](tasks/03-message-queue.zh-CN.md) · [04 投递与结算](tasks/04-delivery-settlement.zh-CN.md) · [05 后端契约](tasks/05-backend-contract.zh-CN.md) · [06 第三方后端评估（v1 已实现）](tasks/06-third-backend-evaluation.zh-CN.md) |
| **测试回归与 AI 开发上下文** | [测试指南](docs/testing.zh-CN.md) · [AGENTS.md](AGENTS.md) |
| **安全与版本记录** | [安全政策](SECURITY.md) · [变更记录](CHANGELOG.md) |

## 许可证

[MIT](LICENSE)。
