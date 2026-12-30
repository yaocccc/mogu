# Mogu（蘑菇）

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[快速开始](#构建与运行) · [使用指南](docs/guide.zh-CN.md) · [配置](docs/configuration.zh-CN.md) · [Web 与手机](web/README.md#简体中文) · [全部文档](#文档) · [English](README.en.md)

Mogu 让你在终端、浏览器和手机上接着用同一个编程会话。比如，在电脑上让 Codex 跑测试，关掉终端，再用手机查看结果、回答问题。

后台服务 **`mogud`** 在你的机器上运行 [Pi](https://pi.dev/)、Codex 或 Antigravity CLI。只要主机和服务还在运行，退出终端客户端 **`mogu`** 或关闭网页都不会中止任务。

<a id="demo"></a>

[![同一会话在终端、桌面浏览器和手机上的显示效果](docs/media/mogu-poster.webp)](https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b)

[观看 15 秒演示](docs/media/mogu.mp4)（英文，模拟会话）

<a id="requirements"></a>
<a id="build-and-run"></a>

## 构建与运行

目前只在 Linux 上验证。准备 Git、Go 1.26+、Bash 和 Make，先取源码：

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
```

**只想试试？** 运行 [`make dev`](CONTRIBUTING.zh-CN.md#构建与免账号体验)，发送 `hello`，用 `/quit` 退出。它使用模拟后端，不需要模型账号，退出后清理临时数据。另需 Python 3.9+ 和支持 pidfd 的 Linux。

### 1. 安装

日常使用推荐构建带网页的版本，另需 [Node.js 和 npm](docs/testing.zh-CN.md#web-测试与-e2e)：

```sh
make build
```

<details>
<summary>只用终端？也可以用 Go 安装，无需克隆仓库或安装 Node.js。</summary>

```sh
go install github.com/yaocccc/mogu/cmd/mogud@latest
go install github.com/yaocccc/mogu/cmd/mogu@latest
```

将 `$GOBIN`（未设时为 `$(go env GOPATH)/bin`）加入 `PATH`。后面的命令去掉 `bin/`。需要固定版本时，两条命令都把 `@latest` 换成同一个版本标签。

</details>

### 2. 启动后台服务

先在这台机器上安装并登录**一个**编程工具，确认直接运行 `pi`、`codex` 或 `agy` 能正常对话。Mogu 不代为登录。

在终端 1 运行以下命令，选择已安装的工具，输入 `y` 确认。已有 `mogud.json` 就跳过初始化，改为[核对 `backends`](docs/configuration.zh-CN.md#选择后端)。**只用 Codex 或 Antigravity CLI 时请显式配置**，省略列表会默认启用 Pi。

```sh
bin/mogud init
```

**共享主机请注意：** 内嵌网页默认允许能访问回环端口的人免配对操作，包括其他本机用户和端口转发使用者。可先[关闭免配对](docs/configuration.zh-CN.md#配对与远程访问)。

检查配置并启动服务。看到监听地址后，保持这个终端打开：

```sh
bin/mogud doctor && bin/mogud
```

### 3. 发第一条消息

在终端 2 进入同一个仓库目录，检查连接并打开终端界面：

```sh
bin/mogu --check && bin/mogu
```

也可以直接打开终端 1 打印的 Web 地址，通常是 `http://127.0.0.1:8765/`。

1. 用 `/new` 打开草稿，确认[当前对话主机](docs/guide.zh-CN.md#启动与连接)。用 `/project` 选工作目录；试聊可以跳过。
2. 用 `/model` 选模型，发送「只回复你好，不使用工具」。首次发送才创建会话，真实请求可能计费。
3. 收到回复后，用 `/quit` 退出终端界面。重新打开后用 `/resume` 找回会话。要停服务，在终端 1 按 `Ctrl+C`。

没收到回复？`doctor` 只查本机配置，`--check` 只查连接和协议。[按现象排查](docs/configuration.zh-CN.md#故障速查)。

<a id="documentation"></a>

## 文档

| 我想…… | 从这里开始 |
| --- | --- |
| 日常使用 | [使用指南](docs/guide.zh-CN.md) · [找回会话](docs/guide.zh-CN.md#侧栏) · [快捷键](docs/guide.zh-CN.md#快捷键) · [命令](docs/guide.zh-CN.md#斜杠命令) |
| 修改设置 | [配置说明](docs/configuration.zh-CN.md) · [选择后端](docs/configuration.zh-CN.md#选择后端) · [改界面和按键](docs/configuration.zh-CN.md#tuijson) |
| 换设备接着用 | [Web 与 Android](web/README.md#简体中文) · [手机配对与 SSH](docs/configuration.zh-CN.md#配对与远程访问) |
| 维护服务 | [随登录启动](docs/configuration.zh-CN.md#systemd) · [备份与恢复](docs/configuration.zh-CN.md#停写备份与恢复) · [升级](docs/configuration.zh-CN.md#升级回退与卸载) |
| 添加功能 | [Lua 插件](docs/plugins.zh-CN.md) · [Telegram 通知](docs/notifications.zh-CN.md) · [工具视图与 Worker](docs/tool-views.zh-CN.md) |

**开发者：** [参与开发](CONTRIBUTING.zh-CN.md) · [架构](docs/architecture.zh-CN.md) · [接入后端](docs/backends.zh-CN.md) · [测试](docs/testing.zh-CN.md) · [AGENTS.md](AGENTS.md)。官方客户端也使用[公开协议](docs/protocol.zh-CN.md)，可从[最小 Go 客户端](examples/minimal-client/main.go)开始写自己的客户端。

<a id="security-and-data"></a>

**安全与数据：** Mogu 不是沙箱。只配对可信设备，它们可以用服务账号的权限运行工具。不要让其他服务或原生 CLI 同时写入同一会话。升级前须一起备份 Mogu 的索引和各工具保存的对话正文。

<a id="roadmap"></a>

## 路线图

计划完善 Web 与试验性 Android 客户端、插件和多机协作，补齐 [Antigravity CLI 能力](docs/testing.zh-CN.md#遗留问题与验收条件)，评估更多后端和经认证的中继。较大改动请先开 issue 讨论。

[已知限制](docs/configuration.zh-CN.md#已知限制) · [变更记录](CHANGELOG.md) · [安全政策](SECURITY.md) · [MIT 许可证](LICENSE)
