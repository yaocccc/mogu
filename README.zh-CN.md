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

克隆仓库，构建 daemon 和终端客户端：

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build
```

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

本机客户端通过私有 Unix socket 连接，无需配对。连接检查不能确认模型能否回复，客户端也不会自动启动 daemon。要打开其他项目，可用 `bin/mogu --cwd /path/to/project`。

选择或添加项目，按 `Ctrl+L` 打开模型列表，从想用的后端选一个模型，按 `Enter` 应用。发送一条简单消息，例如「只回复你好，不要使用工具」。首次发送才创建会话。收到回复才说明这个模型的整条链路可用；真实请求可能计费。用 `/resume` 重新打开会话，或用 `/help` 查看快捷键。

也可以用 Go 安装，然后直接从 `PATH` 运行 `mogu` 和 `mogud`，不再加 `bin/` 前缀。Go 将程序装到 `$GOBIN`，未设置时装到 `$(go env GOPATH)/bin`。

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

### 启动浏览器客户端

保持 `mogud` 运行。安装[受支持的 Node.js 版本](CONTRIBUTING.zh-CN.md#web-客户端)和 npm 后，在仓库根目录执行：

```sh
cd web
npm ci
npm run dev
```

打开 Vite 打印的地址（通常是 `http://127.0.0.1:5174/`）。另开终端，在仓库根目录运行 `bin/mogud --pair`。在浏览器选择「添加 daemon」并填入配对信息，核对浏览器与 daemon 主机上的校验码，再在主机批准。即使浏览器在本机也要配对。静态部署和远程访问见 [Web 指南](web/README.md#简体中文)。

## 功能

[![终端、桌面浏览器和手机浏览器中的同一条 Mogu 会话](docs/media/mogu-poster.webp)](#demo)

- 多会话标签、流式 Markdown、工具卡片，支持插话、追加消息和中止。
- 客户端断开后会话不会丢：忙碌的会话在后台跑完，重连后恢复标签。
- 选择模型与思考档位，回答对话框与问卷。原生 Codex 的速度选项取决于模型，Pi Fastmode 需要可选扩展。
- 多个客户端可以同时查看同一会话，共享实时更新。
- 主机批准配对后，TUI 和 Web 自动保存凭据并进入该工作区。两端均可按主机单独开启[启动时关注](docs/guide.zh-CN.md#启动时关注)。
- 手机 Web 顶栏显示当前 daemon 和新会话按钮，布局适配软键盘与安全区。触屏手机按 Enter 换行，点「发送」发送。
- 空会话的 Dashboard 显示活动热力图、Token 与模型用量、Git 工作区和插件卡片。进入 `/setting dashboard` 可单独排序或隐藏每张卡片。插件摘要可常驻首页和侧栏。仪表是内容块，不是独立卡片。
- 使用 [worker.lua](examples/plugins/worker.lua) 时，选择工具卡片中的任务，按需加载 Inspector，查看最近最多五条活动。如有完整记录，需另行打开只读记录。原始工具详情仍可查看。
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

[最小 Go 客户端](examples/minimal-client/main.go)不引用任何 Mogu 包，即可检查版本、列出活动会话、查询操作回执。协议版本 1 只做向后兼容的新增。

## 理念

- **协议优先。** daemon 的全部能力都通过一份公开的 WebSocket + JSON 协议提供。任何会说这份协议的程序都是完整的客户端，官方终端客户端也没有任何私有通道。
- **核心小而清晰。** daemon 管进程、锁和会话状态；客户端只负责展示，并通过一份有文档的协议发请求。
- **把定制权交给用户。** 像 Pi 一样，Mogu 希望由使用者来塑造：界面、行为和集成都应该可以扩展或替换，而不是写死的选择。
- **走不同的路线。** Mogu 不打算成为另一个 T3 Code、Orca 或 Paseo。它在气质上更接近 Pi，面向喜欢自己定制工具的用户。

## 路线图

### 功能实现记录

以下日期取自功能首次进入本仓库的 Git 提交，按北京时间（UTC+8）归到当天。实际发布日期可能不同。

#### 2026-12-09

- **`mogud` 和 `mogu`** 接入 Pi RPC，支持终端多标签、原生 JSONL 历史、会话写锁、后台执行、空闲回收与断线重连。
- **WebSocket + JSON 协议 v1** 支持多个客户端订阅同一会话，接收快照与增量更新。仓库提供了[最小客户端](examples/minimal-client/main.go)。
- **对话界面** 支持流式 Markdown、切换模型和思考档位、插话、追加、中止、扩展对话框、问卷及 Pi Fastmode，提供 Worker 任务卡片和工具检查器。
- **工作区** 加入项目管理、历史列表、侧栏 Todo 和 Dashboard，可查看活动热力图、模型与 Token 用量、Git 变更和套餐额度。终端支持按客户端切换中英文。

#### 2026-12-10

- **[Mogu Web](web/README.md#简体中文)** 提供浏览器界面，支持实时会话、工具卡片、内嵌问卷、Dashboard、主题和双语界面。同日加入「最近」和「活跃」列表、思考内容显隐与设置即时保存。
- **设备配对** 支持 PIN、校验码、主机批准、二维码和设备撤销。本机 TUI 改用私有 Unix socket，增加可信私网监听、网页独立部署和客户端内切换 daemon。
- **历史与项目** 支持查看 Worker 子任务实时对话，从指定轮次分叉 Pi 会话，按最近使用时间排列项目，启动时匹配当前工作目录。
- **终端交互** 加入划选复制、拖动侧栏、滚动位置提示、打开或复制文件和链接、粘贴附件、草稿文件补全及 `Ctrl+G` 外部编辑。支持切换消息样式并预览主题和 Dashboard。

#### 2026-12-11

- **[历史分页](docs/protocol.zh-CN.md#3-订阅并跟随)** 让 TUI 和 Web 先载入最近消息，向上滚动时再读取更早的内容。超大条目可分块读取，补丁继续使用绝对索引。

#### 2026-12-12

- **原生 Codex App Server** 接入 daemon、TUI 和 Web，支持本机自动发现、显式配置多个 Pi 和 Codex 实例、按项目列出原生历史、选择模型和思考档位、调整 Codex 速度、处理审批与异步问题。
- **跨实例发送** 改为创建独立会话，首条消息包含公开对话节选和本次请求。同一实例内继续原会话。SQLite 索引记录身份与操作收据，支持按 ID 重开、隐藏、恢复、删除和核对未决输入。旧版混合历史保留兼容读取。
- **Pi 队列取回** 同步更新操作收据，工具详情可按需加载。实时对话与历史均可显示 Codex 协作调用、子任务状态和上下文用量。
- **[Telegram 通知](docs/notifications.zh-CN.md)** 覆盖任务完成、失败、中止、等待输入或审批，由 `tgNotify` Lua 插件发送，只需配置 Bot Token 和 Chat ID。
- **`@` 文件补全** 在 TUI 和 Web 中支持模糊匹配、排序与缓存。TUI 后台打开活动标签时保留焦点，多个标签使用不同后端实例时显示后端名。Web 恢复会话时保留草稿和未决输入，优化运行标记与手机项目切换。
- **消息回显** 让 TUI 和 Web 在等待原生会话记录更新时继续显示刚发出的消息。两端都按模型记住 Codex 速度，发送前核验所选路由是否仍支持该档位。
- **[Codex 审批](docs/protocol.zh-CN.md#5-回答对话框)** 支持单次授权，也可在会话内仅授权指定命令或主机。
- **Codex `/compact`** 交由原生写者执行并等待完成。TUI 和 Web 可从选定轮次分叉原生 Codex 会话。

#### 2026-12-13

- **TUI 图片预览**：鼠标停在已发送消息的 `[imageN]` 上即可预览附件，优先使用 Kitty 图形协议，其次是 `ueberzugpp`。
- **大型 Pi 会话**的历史超出 RPC 帧预算时，仍保留可见历史和实时更新；TUI Markdown 保留代码布局。会话处理、TUI 和 Web 均有提速。
- **Codex 审批**的「信任(目录名)」记住工作目录完全相同的所有 Codex 会话，重启后仍有效。见[配置与撤销](docs/guide.zh-CN.md#mogudjson)。Web 自动在「活跃」中跟随各项目正在运行或等待的会话。
- **新 Codex 会话**在首条消息被接受后自动命名，并同步原生标题；手动命名保持不变。
- **历史与多机**：Dashboard 汇总所有 Pi 和原生 Codex 实例的历史。本次连过的多台 daemon 的会话一起留在「活跃」列表中。
- **[传输加密](docs/protocol.zh-CN.md#传输加密)**：TCP 上的 WebSocket 始终使用 Noise 加密，PIN 配对改用 CPace，已有配对继续有效。Web 区分连接失败与配对被拒，并重试后台连接。
- **移除跨进程会话锁**：同一 daemon 内每个会话仍最多一个写者，旧版本留下的锁文件被忽略。见[状态目录](docs/guide.zh-CN.md#状态目录与安全)。
- **手机 Web** 适配软键盘和安全区，顶栏显示会话所属的 daemon 和新会话按钮。触屏手机按 Enter 换行。
- **Web 输入历史**：与 TUI 一样，输入为空时按 ↑ 回溯本会话已发送的消息，按 ↓ 逐条返回。
- **配对与多机**：主机批准后，TUI 和 Web 自动保存凭据并进入工作区。Web 可在启动时关注指定 daemon 的活跃会话。

#### 2026-12-14

- **[Lua 插件试用](docs/guide.zh-CN.md#lua-插件试用)** 支持热重载、命令、首页与侧栏内容和通知。Telegram 投递迁入插件。
- **TUI 和 Web** 改进 Worker 预览、工具详情、主题和 Markdown 交互。

#### 2026-12-15

- **首次运行**增加 `mogud init`、离线 `mogud doctor`、统一版本输出和免账号体验命令 `make dev`。
- **会话历史**支持归档和恢复、按后端筛选、每页 20 条的索引列表和跨页搜索。原生历史经核实已缺失时，可以清理相应归档记录。
- **会话状态**修复 Pi 保留排队输入时的中止标记，限制草稿创建恢复的影响范围。Web 翻页后按会话身份保留选中项，跨主机查看对话时保留工作区的历史列表。
- **Lua 插件**支持按插件保存数据和交互式卡片。[todo.lua](examples/plugins/todo.lua) 在首页和侧栏共享同一份待办。
- **TUI 多机关注**支持重启后在后台连接选定的 daemon，汇总运行中和待答会话。主机列表显示每台主机的任务数。

#### 2026-12-16

- **Codex 工具结果**在 TUI 和 Web 按文件显示变更和执行结果。未知条目保留可展示的类型和位置。
- **插件管理**支持在 `/setting plugins` 核对版本和单独重载，用 `mogud doctor` 离线检查。
- **活跃会话**也会显示其他客户端新产生的待答项。选择带 `?` 的会话即可查看，工作区保持不变。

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
| 配置 Mogu | [使用手册](docs/guide.zh-CN.md) · [daemon 配置](docs/guide.zh-CN.md#mogudjson) · 后端示例：[仅 Pi](examples/backends/pi-only.json)、[仅 Codex](examples/backends/codex-only.json)、[两者](examples/backends/pi-and-codex.json) |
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

[MIT](LICENSE)。部分代码改编自同为 MIT 许可的 pi-goui 项目，其版权声明保留在许可证文件中。
