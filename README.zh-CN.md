# Mogu（蘑菇）

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | 简体中文 · [快速开始](#构建与运行) · [浏览器客户端](web/README.md#简体中文) · [文档导航](docs/README.zh-CN.md) · [路线图](#路线图)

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

克隆仓库，在仓库根目录构建：

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build        # 生成 bin/mogu 和 bin/mogud
```

也可以用 `go install` 安装到 `$GOBIN`，默认位置为 `$(go env GOPATH)/bin`。将安装目录加入 `PATH` 后，下文命令改用 `mogud` 和 `mogu`。

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

未配置 `backends` 时，daemon 默认使用 Pi。若本机 Codex 命令和存储目录可用，启动时还会扫描其历史，已配对客户端可浏览这些记录。只用 Pi 可加 `--auto-backends=false`。显式配置的[后端列表](docs/guide.zh-CN.md#选择后端)优先。

在一个终端启动 daemon。它在前台运行，按 `Ctrl+C` 结束。

```sh
bin/mogud
```

本机 TUI 从状态目录发现 daemon，通过私有 Unix socket 连接，无需配对。daemon 的私有 token 只在该 socket 上使用。

在第二个终端进入同一仓库根目录，检查连接并打开界面：

```sh
bin/mogu --check
bin/mogu
```

`mogu` 不会自动启动 daemon；`mogud` 没在运行时会提示并以状态码 1 退出。要在其他本机项目工作，可用 `bin/mogu --cwd /path/to/project`。

选择或添加项目，按 `Ctrl+L` 选模型，输入消息后按 `Enter`。首次发送才创建会话。用 `/resume` 打开历史，`/help` 查看快捷键。

`mogud` 在 `--` 之后的参数会传给每个 Pi 实例，但只接受 `--model`、`--thinking`、`--extension` 之类的启动选项：

```sh
bin/mogud -- --thinking high
```

### 启动浏览器客户端

保持 daemon 运行。另开终端，在仓库根目录使用 Node.js 20.19+ 和 npm 执行以下命令。

```sh
cd web
npm ci
npm run dev
```

打开 Vite 打印的地址（通常是 `http://127.0.0.1:5174/`）。另开终端在仓库根目录运行 `bin/mogud --pair`，在浏览器选择「添加 daemon」，核对校验码后在主机批准。静态部署与远程访问见 [Mogu Web](web/README.md#简体中文)。

## 功能

[![终端、桌面浏览器和手机浏览器中的同一条 Mogu 会话](docs/media/mogu-poster.webp)](#demo)

- 多会话标签、流式 Markdown、工具卡片，支持插话、追加消息和中止。
- 客户端断开后会话不会丢：忙碌的会话在后台跑完，重连后恢复标签。
- 选择模型与思考档位，回答对话框与问卷。原生 Codex 的速度选项取决于模型，Pi Fastmode 需要可选扩展。
- 多个客户端可以同时查看同一会话，共享实时更新。
- 主机批准配对后，TUI 和 Web 自动保存凭据并进入该工作区。Web 还可按 daemon 单独开启「启动时关注活跃会话」。
- 手机 Web 顶栏显示当前 daemon 和新会话按钮，布局适配软键盘与安全区。触屏手机按 Enter 换行，点「发送」发送。
- 空会话显示 Dashboard：活动热力图、Token 与模型用量、Git 工作区和套餐额度。
- 项目和历史；[自用示例 `planTodos`](docs/guide.zh-CN.md#lua-插件试用) 可在消息区底部展示 Pi 的 `update_plan` 工具返回的计划；显示设置（包括界面语言：English 或简体中文）只保存在各自的客户端（`/setting`）。
- 同一实例内发送会继续当前会话。跨实例发送会新建独立会话，切回也会新建。新会话的首条消息包含公开对话的 Markdown 节选和本次请求。切换前请确认[目标后端能收到哪些内容](docs/guide.zh-CN.md#选择后端)。

## 安全与数据

- `mogud` 监听回环地址（默认 `127.0.0.1:8765`）。`--listen`（或 `mogud.json` 的 `listen`）可以再加上私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`），在私网中提供 `ws://`；通配地址、公网地址和主机名都会被拒绝。**持有凭据的人可以用 daemon 用户的权限运行启用的 agent 及其工具（读写文件、执行命令）。** Mogu 不是沙箱。
- 会话正文由 Pi JSONL 或 Codex 线程保存。备份时请同时保护原生历史和[已停机的状态目录](docs/guide.zh-CN.md#停写备份与恢复)。SQLite 索引保存身份引用和收据。Mogu 不对其他进程加会话锁，请避免另一个 daemon 或独立运行的 CLI 同时写入同一会话。
- 通过 TCP 连接的客户端（远程 TUI、WebUI、脚本）都必须**配对**：在 daemon 主机运行 `bin/mogud --pair`，在设备上输入 7 位 PIN，核对两边显示的 6 位校验码，并在主机输入该码批准。每台设备有独立凭据，可用 `mogud pair list` 查看、`mogud pair revoke ID` 撤销。详见[配对](docs/guide.zh-CN.md#配对)。
- TCP 上的 WebSocket（`/ws`、`/pair`）始终加密（Noise，PIN 配对使用 CPace），明文 `ws://` 也不例外，且不会回退到明文。没有内置 TLS：跨公网请通过可信 TLS 反向代理使用 `wss://`，或用 SSH 隧道转到回环地址。Go 客户端和 TUI 只对回环地址或私网 IPv4 字面地址接受明文 `ws://`，WebUI 在 `http://` 页面下接受 `ws://`。通过明文 `http://` 加载的页面本身可能在网络上被篡改，只应在你信任的网络中使用（见[私网直连](docs/guide.zh-CN.md#私网直连明文-ws)、[传输加密](docs/protocol.zh-CN.md#传输加密)）。daemon 不提供 WebUI 网页：请在另一个端口提供 `web/dist`。
- 升级到加密传输后已有配对继续有效，但新旧版本之间无法互连：请同时升级 `mogud`、远程 TUI 和 WebUI 文件。`paired-devices.json` 须保密：其中的哈希也用于向设备证明 daemon 的身份。
- 状态保存在 `~/.config/mogu`（可用 `MOGU_STATE_DIR` 覆盖），包括发现记录、私有 socket、token、项目列表（`projects.json`）、Dashboard 与套餐额度缓存和客户端设置 `tui.json`。daemon 配置（`mogud.json`）和已配对设备（仅凭据哈希，`paired-devices.json`）也在状态目录中；旧版本留在 `~/.config/mogud` 的设备文件会在启动时迁移进来。目录权限 `0700`，敏感文件 `0600`。Pi 自己的数据（Pi agent 目录中的设置、登录、模型和会话）仍由 Pi 保存在原处。
- Dashboard 历史统计汇总 daemon 已配置的 Pi agent 目录和原生 Codex 会话文件中的各个项目，只配对可信设备。
- 套餐额度按需获取，约每分钟一次，仅在客户端显式订阅或 `planUsage` 等已启用插件订阅时查询。每个 Pi 实例用自己已有的 OAuth 登录查询 `chatgpt.com` 和 `api.anthropic.com`；原生 Codex 实例向自己的 App Server 查询。凭据不会发给客户端或插件。`mogud --no-plan-usage` 对所有实例关闭套餐额度。账号元数据（`accounts.list`）可能向已认证客户端及订阅的插件显示用户名或邮箱。侧栏底栏和 Dashboard 只有启用示例插件 `planUsage` 后才显示套餐额度：那里只显示每周额度，其他窗口和点数余额只在悬停详情中逐项显示；`/setting` →「插件」可对该插件逐条关闭已上报的额度项，某个上游请求的各项都无人需要时才停止请求。

## 自己写客户端

Mogu 的客户端可以是任何形式：终端界面、网页、手机应用、编辑器插件、脚本、聊天机器人。只要符合协议，它就能列出和打开会话、接收流式回复、发送消息、插话、中止、回答扩展对话框，能力与 `mogu` 相同。你不需要 Go，也不需要本仓库的任何代码，任何语言里的一个 WebSocket 库、[协议](docs/protocol.zh-CN.md#传输加密)所述的 Noise/CPace 传输加密（仅 TCP 需要，本机 Unix socket 不需要）加一个 JSON 解析器就够了。

- [协议指南](docs/protocol.zh-CN.md)（[English](docs/protocol.md)）：连接、消息格式、会话流程、错误码与兼容性规则。
- [最小客户端](examples/minimal-client/main.go)可检查版本、列出活动会话、查询操作回执，不引用本模块的任何包。

协议当前为版本 1，仍在增长，但只做向后兼容的新增。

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

### 后续方向

以下方向尚未排期。当前限制见[使用手册](docs/guide.zh-CN.md#已知限制)。较大的改动请按[贡献指南](CONTRIBUTING.zh-CN.md)先开 issue 讨论。

| 方向 | 已有基础 | 计划 |
| --- | --- | --- |
| 更多客户端 | TUI 和早期 Web 客户端共用[公开协议](docs/protocol.zh-CN.md)，显示偏好由各客户端保存 | 完善 Web 客户端，提供 Android 等客户端，保持第三方客户端同等访问能力 |
| 插件系统 | 试用：显式启用的 Lua 插件在 mogud 中运行，可处理轮次事件、添加 `/todo` 等斜杠命令，显示纯文本 Dashboard 卡片，在侧栏固定显示纯文本，并启用会话计划（todos），可用 `/reload` 重载，见[示例](examples/plugins)（[使用说明](docs/guide.zh-CN.md#lua-插件试用)） | 让用户通过插件替换集成或提供 Dashboard 内容 |
| 更多后端 | daemon 已适配 Pi 与原生 Codex App Server，客户端不接触原生文件和进程 | 后续评估 Claude Code 和 ACP（目前均不可配置），保持协议向后兼容 |
| 多机部署 | 客户端保留一个前台工作区；本次连过的多台 daemon 的会话一起留在「活跃」列表中，选中即在所属 daemon 上打开，不切换工作区。Web 可按 daemon 选择启动时关注其活跃会话 | 在同一客户端更完整地使用多台机器，例如 TUI 跨重启恢复多机列表和更多跨 daemon 视图 |
| 中继 | 目前可通过可信私网、SSH 隧道或 TLS 反向代理直连 | 通过中继转发经过认证的 WebSocket 通信，让客户端与 daemon 无需直连 |

## 文档

- **[按任务查找文档](docs/README.zh-CN.md)** · [English](docs/README.md) · [Web 客户端](web/README.md#简体中文)
- [使用手册](docs/guide.zh-CN.md)（[English](docs/guide.md)）：全部参数、环境变量、会话生命周期、界面、设置，以及方法/事件索引。
- [协议](docs/protocol.zh-CN.md)（[English](docs/protocol.md)）：如何编写自己的客户端。
- [通知](docs/notifications.zh-CN.md)（[English](docs/notifications.md)）：`tgNotify` 插件、在插件共享私有配置 `plugins/config.json` 中的 `tg_token`、`tg_chat`及交给 Lua 的事件格式。消息包含会话正文，只应发往你自己控制的会话。
- [贡献指南](CONTRIBUTING.zh-CN.md)（[English](CONTRIBUTING.md)）：开发、隔离测试和发布检查。

## 许可证

[MIT](LICENSE)。部分代码改编自同为 MIT 许可的 pi-goui 项目，其版权声明保留在许可证文件中。
