# Mogu（蘑菇）

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | 简体中文

Mogu 的目标是成为一个开源、好用、轻量、灵活的 agent 编排器。daemon 负责运行编程 agent 并让会话保持存活；客户端通过一份开放的协议连接到 daemon，因此关掉终端后可以再接回来，可以在多个地方同时查看同一个会话，也可以自己编写客户端。

> **现状：** 项目处于早期，正在持续迭代。daemon（`mogud`）、TUI（`mogu`）和 WebUI 支持 Pi 和原生 Codex App Server。默认使用 Pi，启动时自动发现本机 Codex。详见[配置与恢复说明](docs/guide.zh-CN.md#选择后端)。欢迎反馈和参与。

源码：<https://github.com/yaocccc/mogu>（Go 模块 `github.com/yaocccc/mogu`），构建出两个程序：

- **`mogud`**：daemon。负责管理 [Pi](https://pi.dev/) RPC 和原生 Codex App Server 进程、持有会话写锁、维护运行中会话的状态，并对外提供统一的 WebSocket 协议。
- **`mogu`**：终端界面，纯客户端。它不读会话文件，也不自己启动 Pi。所有数据和操作都通过协议完成，因此也能连接另一台机器上的 daemon。

## 理念

- **协议优先。** daemon 的全部能力都通过一份公开的 WebSocket + JSON 协议提供。任何会说这份协议的程序都是完整的客户端，官方终端客户端也没有任何私有通道。
- **核心小而清晰。** daemon 管进程、锁和会话状态；客户端只负责展示，并通过一份有文档的协议发请求。
- **把定制权交给用户。** 像 Pi 一样，Mogu 希望由使用者来塑造：界面、行为和集成都应该可以扩展或替换，而不是写死的选择。
- **走不同的路线。** Mogu 不打算成为另一个 T3 Code、Orca 或 Paseo。它在气质上更接近 Pi，面向喜欢自己定制工具的用户。

## 自己写客户端

Mogu 的客户端可以是任何形式：终端界面、网页、手机应用、编辑器插件、脚本、聊天机器人。只要符合协议，它就能列出和打开会话、接收流式回复、发送消息、插话、中止、回答扩展对话框，能力与 `mogu` 相同。你不需要 Go，也不需要本仓库的任何代码，任何语言里的一个 WebSocket 库加一个 JSON 解析器就够了。

- [协议指南](docs/protocol.zh-CN.md)（[English](docs/protocol.md)）：连接、消息格式、会话流程、错误码与兼容性规则。
- [最小客户端](examples/minimal-client/main.go)：约一百行的可运行客户端，不引用本模块的任何包。

协议当前为版本 1，仍在增长，但只做向后兼容的新增。

## 功能

- 多会话标签、流式 Markdown、工具卡片，支持插话、追加消息和中止。
- 客户端断开后会话不会丢：忙碌的会话在后台跑完，重连后恢复标签。
- 多个客户端可以同时查看同一个会话，状态保持一致。
- 支持切换模型、思考强度，以及（安装可选扩展时的）Codex Fastmode；支持扩展对话框和问卷。
- 空会话显示 Dashboard：活动热力图、Token 与模型用量、Git 工作区和套餐额度。
- 项目、历史和侧栏 Todo；显示设置（包括界面语言：English 或简体中文）只保存在各自的客户端（`/setting`）。
- 在原模型菜单选模。同一实例内继续当前原生会话，跨实例发送时在当前标签切到新会话，首条消息包含可见的 Markdown 公开对话节选和本次请求。切回也会新建，原会话可单独继续使用。正文保存在 Pi JSONL 或 Codex 线程中，私有 SQLite 索引记录身份引用和操作收据。Mogu 的各个 daemon 共用一份按用户的写锁（`~/.config/mogu/locks`），因此两个 Mogu daemon 不会同时写同一个会话。其他程序（例如手动启动的 `pi`）不参与这把锁，不要让它们同时写 Mogu 正在打开的会话。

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

也可以把两个程序安装到 `$(go env GOPATH)/bin`（之后的命令改用 `mogud`、`mogu`，不带 `bin/`）：

```sh
go install github.com/yaocccc/mogu/cmd/mogu@latest
go install github.com/yaocccc/mogu/cmd/mogud@latest
```

在一个终端启动 daemon。它在前台运行，按 `Ctrl+C` 结束：

```sh
bin/mogud
```

未配置 `backends` 时，`bin/mogud` 会自动发现本机 Codex 并扫描其历史。已配对客户端可浏览这些记录。只用 Pi 可加 `--auto-backends=false`。显式配置的 `backends` 列表优先。

在第二个终端进入同一仓库根目录，检查连接并打开界面：

```sh
bin/mogu --check
bin/mogu
```

`mogu` 不会自动启动 daemon；`mogud` 没在运行时会提示并以状态码 1 退出。要在其他本机项目工作，可用 `bin/mogu --cwd /path/to/project`。

`mogud` 在 `--` 之后的参数会传给每个 Pi 实例，但只接受 `--model`、`--thinking`、`--extension` 之类的启动选项：

```sh
bin/mogud -- --thinking high
```

## 安全与数据

- `mogud` 监听回环地址（默认 `127.0.0.1:8765`）。`--listen`（或 `mogud.json` 的 `listen`）可以再加上私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`），在可信私网中提供明文 `ws://`；通配地址、公网地址和主机名都会被拒绝。**持有凭据的人可以用 daemon 用户的权限运行启用的 agent 及其工具（读写文件、执行命令）。** Mogu 不是沙箱。
- 本机 TUI 通过状态目录中的私有 Unix socket 连接，无需配对；daemon 的私有 token 不会经过 TCP。
- 其他客户端（远程 TUI、WebUI、脚本）都必须**配对**：在 daemon 主机运行 `bin/mogud --pair`，在设备上输入 7 位 PIN，核对两边显示的 6 位校验码，并在主机输入该码批准。每台设备有独立凭据，可用 `mogud pair list` 查看、`mogud pair revoke ID` 撤销。详见[配对](docs/guide.zh-CN.md#配对)。
- 没有内置 TLS。从其他机器连接时，请通过可信 TLS 反向代理使用 `wss://`，或用 SSH 隧道转到回环地址。Go 客户端和 TUI 只对回环地址或私网 IPv4 字面地址接受明文 `ws://`，WebUI 在 `http://` 页面下接受明文 `ws://`；此时 PIN、设备凭据和会话内容都不加密，只应在你信任的局域网或覆盖网络中使用（见[私网直连](docs/guide.zh-CN.md#私网直连明文-ws)）。daemon 不提供 WebUI 网页：请在另一个端口提供 `web/dist`。
- 状态保存在 `~/.config/mogu`（可用 `MOGU_STATE_DIR` 覆盖），包括发现记录、私有 socket、token、项目列表（`projects.json`）、Dashboard 与套餐额度缓存和客户端设置 `tui.json`。会话写锁始终在 `~/.config/mogu/locks`，不随状态目录变化。daemon 配置（`mogud.json`）和已配对设备（仅凭据哈希，`paired-devices.json`）也在状态目录中；旧版本留在 `~/.config/mogud` 的设备文件会在启动时迁移进来。目录权限 `0700`，敏感文件 `0600`。Pi 自己的数据（Pi agent 目录中的设置、登录、模型和会话）仍由 Pi 保存在原处。
- Dashboard 订阅者能看到 daemon 主机上**所有项目**的聚合统计，因此只配对可信设备。
- 套餐额度默认开启。有客户端连接时，daemon 会用 Pi 已有的 OAuth 登录查询 `chatgpt.com` 和 `api.anthropic.com`，每个提供方最多每分钟一次；凭据不会发给客户端。启动时加 `mogud --no-plan-usage` 即可关闭。

## 路线图

以下是计划，不是时间表。详见 [docs/roadmap.zh-CN.md](docs/roadmap.zh-CN.md)。

0. **更多客户端**：官方 WebUI、Android 等客户端。它们与第三方客户端地位相同、走同一份公开协议，你今天就可以自己写。早期的浏览器客户端在 [web/](web/README.md)：从源码运行，跨后端测试使用真实浏览器和 daemon、模拟原生子进程。
1. **插件系统**：把 Worker、Codex Fastmode 等定制化对接迁移为插件；Dashboard 之类的内容也可以由插件提供。
2. **更多 agent 后端**：在 Pi 和 Codex 之外扩展；尚未实现 Claude Code 或 ACP。
3. **多机部署**：daemon 部署在多台机器上，一个客户端同时连接多个 daemon。
4. **中继**：无需直连即可访问 daemon。

## 文档

- [使用手册](docs/guide.zh-CN.md)（[English](docs/guide.md)）：全部参数、环境变量、会话生命周期、界面、设置，以及方法/事件索引。
- [协议](docs/protocol.zh-CN.md)（[English](docs/protocol.md)）：如何编写自己的客户端。
- [通知](docs/notifications.zh-CN.md)（[English](docs/notifications.md)）：`mogud.json` 中可选的 `notify.webhook` 配置及 Webhook 事件格式。事件包含会话正文，只应发给可信服务。转发到 Telegram 的 Cloudflare Worker 示例见 [examples/cloudflare-worker](examples/cloudflare-worker/README.zh-CN.md)。
- [路线图](docs/roadmap.zh-CN.md)（[English](docs/roadmap.md)）：计划中的方向。
- [贡献指南](CONTRIBUTING.zh-CN.md)（[English](CONTRIBUTING.md)）：开发、隔离测试和发布检查。

## 许可证

[MIT](LICENSE)。部分代码改编自同为 MIT 许可的 pi-goui 项目，其版权声明保留在许可证文件中。
