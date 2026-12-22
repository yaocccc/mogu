# Mogu（蘑菇）

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | 简体中文 · [快速开始](#构建与运行) · [浏览器客户端](web/README.md#简体中文) · [文档](#文档) · [路线图](#路线图)

Mogu 的目标是成为一个开源、好用、轻量、灵活的 agent 编排器。daemon 负责运行编程 agent 并让会话保持存活；客户端通过一份开放的协议连接到 daemon，因此关掉终端后可以再接回来，可以在多个地方同时查看同一个会话，也可以自己编写客户端。

<a id="demo"></a>

https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b

英文演示（15 秒） · 模拟会话 · [MP4 文件](docs/media/mogu.mp4)

> Mogu 仍在早期开发中。终端和浏览器客户端均支持 Pi 与原生 Codex App Server。需要指定后端时，启动前先看[选择后端](docs/guide.zh-CN.md#选择后端)。

源码：<https://github.com/yaocccc/mogu>（Go 模块 `github.com/yaocccc/mogu`），构建出两个程序：

- **`mogud`**：daemon。负责管理 [Pi](https://pi.dev/) RPC 和原生 Codex App Server 进程、维护运行中会话的状态，并对外提供统一的 WebSocket 协议。
- **`mogu`**：终端界面，纯客户端。它不读会话文件，也不自己启动 agent。所有数据和操作都通过协议完成，因此也能连接另一台机器上的 daemon。

## 环境要求

- 从源码构建需要 Go 1.26 或更新版本，以及 `make`。
- 在 daemon 主机上安装并配置要启用的 `pi`、`codex` 或两者；Mogu 不代为登录。
- Linux。开发和测试都在 Linux 上进行，其他平台未经测试。

## 构建与运行

### 1. 从源码构建

**从本地源码构建：** `make build` 用当前检出的代码构建两个程序，放在 `bin/` 下。克隆后通常位于默认分支。要构建特定版本，请在运行 `make build` 前检出对应的提交。

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build
```

**也可以用 Go 安装。** `@latest` 选择最新的模块版本，不使用本地源码。要固定到 v0.2.0，请把下面两条命令中的 `@latest` 都换成 `@v0.2.0`。

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

将 `$GOBIN`（未设置时为 `$(go env GOPATH)/bin`）加入 `PATH`，后续命令省略 `bin/` 前缀。

### 2. 选择后端

在 daemon 主机上安装要用的原生 CLI，先确认它能独立回复一条简单消息。若需登录或配置模型，请使用对应的 CLI，Mogu 不会代劳。

已有 `mogud.json` 就跳过初始化。否则，从下表**任选一条**命令来明确启用哪些后端：

| 后端 | 命令 |
| --- | --- |
| 仅 Pi | `bin/mogud init --backend pi` |
| 仅 Codex（不需要安装 Pi） | `bin/mogud init --backend codex` |
| Pi 和 Codex，以 Codex 为默认后端 | `bin/mogud init --backend pi,codex --default codex` |

最后一条命令去掉 `--default codex`，就会以 Pi 为默认后端。也可用 `bin/mogud init` 交互式初始化，或在表中的命令后加 `--dry-run`，只预览 JSON，不写入文件。初始化是可选的，不会覆盖已有配置。没有显式配置后端列表时，daemon 仍默认使用 Pi，并在 Codex 可用时自动发现它。详见[选择后端](docs/guide.zh-CN.md#选择后端)。

### 3. 启动 daemon 并发送第一条消息

在第一个终端先做只读的本机检查，检查通过后再启动 daemon。检查不会验证登录状态、列出模型或发送消息。daemon 在前台运行，按 `Ctrl+C` 停止。

```sh
bin/mogud doctor && bin/mogud
```

在第二个终端进入同一目录，检查 daemon 是否可连接、协议是否兼容，再打开终端界面：

```sh
bin/mogu --check && bin/mogu
```

未指定 `--url` 且未设置 `MOGU_URL` 时，`--check` 检查本机 daemon（通过私有 Unix socket 连接，无需配对），交互启动时则可能连回上次使用的 daemon。两者都不会启动 daemon 或测试模型。

如果出现「设置项目」，核对 daemon 主机上的目录，按需修改项目名，按 `Enter` 创建项目。要从其他目录启动，用 `bin/mogu --cwd /path/to/project`。如果上级目录已登记为项目，可能会选中该项目。

发送前，点击[侧栏](docs/guide.zh-CN.md#侧栏)底部的 daemon 选择器核对地址。要切换项目或添加这台主机上的其他目录，在消息输入框中输入 `/project`。

按 `Ctrl+L` 打开模型列表，从想用的后端选一个模型，按 `Enter` 应用。发送一条简单消息，例如「只回复你好，不要使用工具」。首次发送才创建会话。收到回复才说明这个模型的整条链路可用；真实请求可能计费。用 `/resume` 重新打开会话，或用 `/help` 查看快捷键。

### 启动浏览器客户端

保持 `mogud` 运行，使用与 daemon 版本一致的源码。安装[受支持的 Node.js 版本](CONTRIBUTING.zh-CN.md#web-客户端)和 npm 后，在仓库根目录执行：

```sh
cd web
npm ci
npm run dev
```

打开 Vite 打印的地址（通常是 `http://127.0.0.1:5174/`）。在 daemon 主机另开终端，从仓库根目录运行 `bin/mogud --pair`。若 `mogud` 已在 `PATH` 中，运行 `mogud --pair` 即可。在浏览器选择「添加 daemon」并填入配对信息，核对浏览器与 daemon 主机上的校验码，再在主机批准。即使浏览器在本机也要配对。静态部署和远程访问见 [Web 指南](web/README.md#简体中文)。

## 功能

[![终端、桌面浏览器和手机浏览器中的同一条 Mogu 会话](docs/media/mogu-poster.webp)](#demo)

- 多会话标签、流式 Markdown、工具卡片，支持插话、追加消息和中止。
- 客户端断开后会话不会丢：忙碌的会话在后台跑完，重连后恢复标签。
- 选择模型与思考档位，在对话框中输入、选择或确认。原生 Codex 的速度选项取决于模型。
- 多个客户端可以同时查看同一会话，共享实时更新。
- 主机批准配对后，TUI 和 Web 自动保存凭据并进入该工作区。两端均可按主机单独开启[启动时关注](docs/guide.zh-CN.md#启动时关注)。
- 手机 Web 顶栏显示当前 daemon 和新会话按钮，布局适配软键盘与安全区。触屏手机按 Enter 换行，点「发送」发送。
- 空会话的 Dashboard 显示活动热力图、Token 与模型用量、Git 工作区和插件卡片。进入 `/setting dashboard` 可单独排序或隐藏每张卡片。插件摘要可常驻首页和侧栏。仪表是内容块，不是独立卡片。
- 使用 [worker.lua](examples/plugins/worker.lua) 时，选择工具卡片中的任务，按需加载 Inspector，查看最近最多五条活动。原始工具详情仍可查看。
- 在 `/setting plugins` → **Todo** 中分别设置[共享清单](docs/guide.zh-CN.md#共享待办-todo)在首页和侧栏的显隐。`TODO` 卡片显示已完成数和总数。勾选后任务留在原位，显示绿色勾号，文字变暗并划线。再点一次可恢复为未完成。悬停后点击行尾叉号可单独删除该任务。用 `/todo_clear done` 清理已完成项，`/todo_clear` 清空全部。
- 套餐额度已内置，默认关闭，无需安装 `quota.lua`。TUI 打开 `/setting quota`（`Ctrl+S` → 额度），Web 打开「设置 → 套餐额度」。启用和选择来源会影响该 daemon 的所有客户端。侧栏底栏和首页 `QUOTA` 卡片显示每周剩余百分比，详情中可查看其他周期和余额。首页卡片显隐和界面语言只影响当前客户端。
- 同一实例内发送会继续当前会话。跨实例发送会新建独立会话，切回也会新建。新会话的首条消息包含公开对话的 Markdown 节选和本次请求。切换前请确认[目标后端能收到哪些内容](docs/guide.zh-CN.md#选择后端)。

## 安全与数据

- **只配对可信设备。** 持有有效凭据的设备可用 daemon 用户的权限运行 agent 和工具。Mogu 不是沙箱。参阅[配对与撤销](docs/guide.zh-CN.md#配对)。
- **同时保护 Mogu 状态和原生历史。** Mogu 默认将配置、凭据和会话索引保存在 `~/.config/mogu`（可用 `MOGU_STATE_DIR` 覆盖），会话正文由 Pi 和 Codex 保存。[升级或迁移前应备份两者](docs/guide.zh-CN.md#停写备份与恢复)。如果索引打不开，保留原文件，在另一处恢复备份。不要让另一个 daemon 或独立运行的后端同时写入同一会话。
- **WebSocket 加密不等于 HTTPS。** daemon 默认监听回环地址。它的 TCP WebSocket 即使走 `ws://` 也使用 Noise，不会回退到明文。但单独提供的网页若通过 `http://` 加载，仍可能在传输中被篡改。只在回环地址或可信网络使用 HTTP；跨不可信网络请用可信 HTTPS/WSS 代理或 [SSH 隧道](docs/guide.zh-CN.md#ssh-隧道)。参阅[私网直连](docs/guide.zh-CN.md#私网直连)和[传输加密](docs/protocol.zh-CN.md#传输加密)。
- 即使关闭内置额度或隐藏来源，第三方客户端仍可通过 `usage.plans` 直接订阅。启动 `mogud` 时加 `--no-plan-usage` 可禁用所有套餐额度查询。对外请求和凭据处理见[套餐额度与账号](docs/guide.zh-CN.md#套餐额度与账号对外请求)。
- **升级 Lua 插件：** 请同步更新 daemon 和客户端。旧脚本不兼容，请先备份已安装的脚本，将自定义改动合并到当前[示例](examples/plugins)后再重载。

## 自己写客户端

任何支持 JSON 和 WebSocket 的语言都可以编写客户端。[协议指南](docs/protocol.zh-CN.md)介绍如何发现 daemon、跟随会话更新、提交消息和处理故障。TCP 客户端还必须实现[加密传输](docs/protocol.zh-CN.md#传输加密)，私有 Unix socket 则不需要。

[最小 Go 客户端](examples/minimal-client/main.go)不引用任何 Mogu 包，即可检查版本、列出活动会话、查询操作回执。

## 理念

- **协议优先。** daemon 的全部能力都通过一份公开的 WebSocket + JSON 协议提供。任何会说这份协议的程序都是完整的客户端，官方终端客户端也没有任何私有通道。
- **核心小而清晰。** daemon 管进程、锁和会话状态；客户端只负责展示，并通过一份有文档的协议发请求。
- **把定制权交给用户。** 像 Pi 一样，Mogu 希望由使用者来塑造：界面、行为和集成都应该可以扩展或替换，而不是写死的选择。
- **走不同的路线。** Mogu 不打算成为另一个 T3 Code、Orca 或 Paseo。它在气质上更接近 Pi，面向喜欢自己定制工具的用户。

## 路线图

已发布和待发布的变更见[变更记录](CHANGELOG.md)。

### 后续方向

以下方向尚未排期。当前限制见[使用手册](docs/guide.zh-CN.md#已知限制)。较大的改动请按[贡献指南](CONTRIBUTING.zh-CN.md)先开 issue 讨论。

| 方向 | 已有基础 | 计划 |
| --- | --- | --- |
| 更多客户端 | TUI 和早期 Web 客户端共用[公开协议](docs/protocol.zh-CN.md)，显示偏好由各客户端保存 | 完善 Web 客户端，提供 Android 等客户端，保持第三方客户端同等访问能力 |
| 插件系统 | 试用：显式启用的 Lua 插件在 mogud 中运行，可处理轮次事件、添加 `/todo` 等斜杠命令，保存插件数据，展示交互式摘要并按需打开详情，可用 `/reload` 重载，见[示例](examples/plugins)（[使用说明](docs/guide.zh-CN.md#lua-插件试用)） | 让用户通过插件替换集成或提供 Dashboard 内容 |
| 更多后端 | daemon 已适配 Pi 与原生 Codex App Server，客户端不接触原生文件和进程 | 后续评估 Claude Code 和 ACP（目前均不可配置），保持协议向后兼容 |
| 多机部署 | 客户端保留一个前台工作区；本次连过的多台 daemon 的会话一起留在「活跃」列表中，选中即在所属 daemon 上打开，不切换工作区。TUI 和 Web 均可按主机选择启动时关注活跃会话 | 增加跨 daemon 视图 |
| 中继 | 目前可通过可信私网、SSH 隧道或 TLS 反向代理直连 | 通过中继转发经过认证的 WebSocket 通信，让客户端与 daemon 无需直连 |

## 文档

| 想做什么 | 从这里开始 |
| --- | --- |
| 配置 Mogu | [使用手册](docs/guide.zh-CN.md) · [daemon 配置](docs/guide.zh-CN.md#mogudjson) · [选择后端](docs/guide.zh-CN.md#选择后端) |
| 连接浏览器或其他设备 | [Web 指南](web/README.md#简体中文) · [配对](docs/guide.zh-CN.md#配对) · [SSH 隧道](docs/guide.zh-CN.md#ssh-隧道) |
| 使用会话 | [会话生命周期](docs/guide.zh-CN.md#会话模型) · [从此轮分叉](docs/guide.zh-CN.md#从此轮分叉) · [终端快捷键](docs/guide.zh-CN.md#快捷键) |
| 接收后台通知 | [配置 Telegram 插件](docs/notifications.zh-CN.md)。通知可能包含会话内容，只应发往你控制的聊天。 |
| 排查安装问题或确认支持范围 | [故障速查](docs/guide.zh-CN.md#故障速查) · [兼容性](docs/guide.zh-CN.md#兼容性) |
| 维护 Mogu 或处理故障 | [故障恢复与维护](docs/guide.zh-CN.md#故障恢复与维护) · [备份与恢复](docs/guide.zh-CN.md#停写备份与恢复)。如果不知道消息是否送达，先[查回执](docs/guide.zh-CN.md#消息结束后仍提示写入被阻止怎么办)，不要自动重发。 |
| 编写客户端或参与开发 | [协议指南](docs/protocol.zh-CN.md) · [方法、事件与错误码](docs/guide.zh-CN.md#协议概览) · [贡献指南](CONTRIBUTING.zh-CN.md) · [Web 开发](web/README.md#开发与验证) |
| 报告漏洞 | [安全政策](SECURITY.md) |
| 查看版本变更 | [变更记录](CHANGELOG.md) |

想免账号体验终端界面？运行 [`make dev`](CONTRIBUTING.zh-CN.md#免账号体验)。

## 许可证

[MIT](LICENSE)。
