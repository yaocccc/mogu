# Mogu（蘑菇）

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[快速开始](#构建与运行) · [文档](#文档) · [English](README.en.md)

在电脑上让 Codex 跑测试，关掉终端，用手机看结果、回答问题。Mogu 的后台服务 `mogud` 在你的机器上运行 [Pi](https://pi.dev/)、Codex 或 Antigravity CLI。只要服务还在运行，终端和浏览器就能接着用同一个会话。

<a id="demo"></a>

[![终端、浏览器和手机上的同一会话](docs/media/mogu-poster.webp)](https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b)

[15 秒演示](docs/media/mogu.mp4)（英文，模拟会话）

<a id="requirements"></a>
<a id="build-and-run"></a>

## 构建与运行

仅在 Linux 上验证。**安装发布版**只需 Go 1.26+，无需克隆仓库或安装 Node.js：

```sh
go install github.com/yaocccc/mogu/cmd/mogud@latest
go install github.com/yaocccc/mogu/cmd/mogu@latest
```

`@latest` 优先选最高的正式版标签。**v0.5.0 及更早版本**的 Go 安装不含 Web；后续发布版默认内嵌 Web，仅用终端可在 `go install` 后加 `-tags noweb`。将 `$GOBIN`（默认 `$(go env GOPATH)/bin`）加入 `PATH`，下文去掉 `bin/`。两个程序使用同一版本。

<details>
<summary>从源码构建最新 Web，或免账号试用</summary>

另需 Git、Bash 和 Make：

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
```

- **免账号试用：** 运行 [`make dev`](CONTRIBUTING.md#构建与免账号体验)，发送 `hello`，用 `/quit` 退出。模拟后端另需 Python 3.9+ 和支持 pidfd 的 Linux。
- **从源码构建：** 装好 [Node.js 和 npm](docs/testing.md#web-测试与-e2e)，运行 `make build`，生成带 Web 的 `bin/mogud` 和终端客户端 `bin/mogu`。

</details>

**从旧版升级？** 启动前先[停写并同时备份状态目录和原生历史](docs/configuration.md#停写备份与恢复)。旧索引可能会被重建。

**终端 1：启动服务。** 先登录一个工具，确认 `pi`、`codex` 或 `agy` 能独立回复。首次运行 `bin/mogud init` 选工具，按 `y` 确认。已有配置只需[核对后端列表](docs/configuration.md#选择后端)，省略列表默认启用 Pi。

<a id="security-and-data"></a>

共享主机请先[关闭 Web 免配对](docs/configuration.md#配对与远程访问)。默认情况下，其他本机用户和通过端口转发访问回环地址的人也能以服务账号的权限操作。

```sh
bin/mogud doctor && bin/mogud
```

**终端 2：打开会话。** 保持终端 1 运行，在同一仓库目录执行：

```sh
bin/mogu --check && bin/mogu
```

也可打开服务打印的 Web 地址。核对对话主机，用 `/model` 选模型，发送「只回复你好，不使用工具」（可能计费）。用 `/quit` 退出终端客户端，重开后用 `/resume` 找回会话。要停服务，在终端 1 按 `Ctrl+C`。[没收到回复？](docs/configuration.md#故障速查)

<a id="documentation"></a>

## 文档

- **使用：** [日常操作](docs/guide.md) · [快捷键](docs/guide.md#快捷键) · [Web 与 Android](web/README.md#简体中文) · [手机配对与 SSH](docs/configuration.md#配对与远程访问)
- **配置：** [设置说明](docs/configuration.md) · [后台常驻](docs/configuration.md#systemd-用户服务) · [备份与升级](docs/configuration.md#停写备份与恢复)
- **扩展：** [Lua 插件](docs/plugins.md) · [Telegram 通知](docs/notifications.md) · [工具视图与 Worker](docs/tool-views.md)
- **开发：** [贡献指南](CONTRIBUTING.md) · [架构](docs/architecture.md) · [后端接入](docs/backends.md) · [协议](docs/protocol.md) · [测试](docs/testing.md)

<a id="roadmap"></a>

## 路线图

完善 Web、Android、插件、多机协作和 [Antigravity CLI 支持](docs/testing.md#遗留问题与验收条件)，评估更多后端和认证中继。

[已知限制](docs/configuration.md#已知限制) · [变更记录](CHANGELOG.md) · [安全政策](SECURITY.md)
