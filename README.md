# Mogu（蘑菇）

[![CI](https://github.com/yaocccc/mogu/actions/workflows/ci.yml/badge.svg)](https://github.com/yaocccc/mogu/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[快速开始](#安装与运行) · [文档](#文档) · [English](README.en.md)

让 [Pi](https://pi.dev/)、Codex 或 Antigravity CLI 在电脑上继续工作，随时用终端、浏览器或手机接着同一段对话。

<a id="demo"></a>

[![终端、浏览器和手机上的同一会话](docs/media/mogu-poster.webp)](https://github.com/user-attachments/assets/ecc8785c-a641-4354-aaf3-321e093dbc8b)

[15 秒演示](docs/media/mogu.mp4)（英文，模拟会话）

<a id="requirements"></a>
<a id="build-and-run"></a>
<a id="构建与运行"></a>

## 安装与运行

**Linux x86_64（amd64）**：无需 Go。下载 `mogud` 即可用浏览器，使用终端再下载 `mogu`。[Android APK](web/README.md#android-版)

从 [GitHub 最新版](https://github.com/yaocccc/mogu/releases/latest) 下载。升级前先[停写并备份](docs/configuration.md#停写备份与恢复)，客户端与服务用同一版本。若下载报 404，改用[旧版压缩包命令](docs/configuration.md#旧版-linux-压缩包)。

```sh
url=https://github.com/yaocccc/mogu/releases/latest/download
mkdir -p bin
curl -fL "$url/mogud" -o bin/mogud && chmod +x bin/mogud
curl -fL "$url/mogu" -o bin/mogu && chmod +x bin/mogu
```

**终端 1：启动服务。** 先确认已登录的 `pi`、`codex` 或 `agy` 能独立回复。首次运行 `bin/mogud init` 选工具，按 `y` 确认。已有配置只需[核对后端](docs/configuration.md#选择后端)。

<a id="security-and-data"></a>

> 共享主机请先[要求 Web 配对](docs/configuration.md#配对与远程访问)。默认允许其他本机用户和通过端口转发连接回环地址的人以服务账号的权限操作。

```sh
bin/mogud doctor && bin/mogud
```

**开始对话。** 保持服务运行，打开它打印的 Web 地址，或另开终端，在同一目录执行：

```sh
bin/mogu --check && bin/mogu
```

核对主机，用 `/model` 选模型后发消息（可能计费）。`/quit` 只退出客户端，重开后用 `/resume` 继续。要停服务，在终端 1 按 `Ctrl+C`。[排查问题](docs/configuration.md#故障速查)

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
