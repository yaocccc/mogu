# Mogu 文档导航

[English](README.md) · [项目首页](../README.zh-CN.md) · [路线图](../README.zh-CN.md#路线图)

第一次使用，先按[构建与运行](../README.zh-CN.md#构建与运行)启动 `mogud`，再用 `mogu --check` 检查连接。终端和浏览器都连接同一个 daemon。会话保存在 daemon 主机的原生后端中，客户端各自管理标签、草稿和显示偏好。

## 使用与配置

| 我要做什么 | 从哪里开始 |
| --- | --- |
| 浏览界面和基本操作 | [观看 Mogu 英文演示（15 秒）](../README.zh-CN.md#demo) · 模拟会话 |
| 选择 Pi、Codex 或两者 | [选择后端](guide.zh-CN.md#选择后端) · [仅 Pi](../examples/backends/pi-only.json) · [仅 Codex](../examples/backends/codex-only.json) · [双后端](../examples/backends/pi-and-codex.json) |
| 配置启动参数 | [mogud](guide.zh-CN.md#mogud-参数) · [mogud.json](guide.zh-CN.md#mogudjson) · [mogu](guide.zh-CN.md#mogu-参数) · [环境变量](guide.zh-CN.md#环境变量) |
| 从浏览器或另一台机器连接 | [Web 客户端](../web/README.md#简体中文) · [配对与撤销](guide.zh-CN.md#配对) · [SSH 隧道](guide.zh-CN.md#ssh-隧道) · [可信私网](guide.zh-CN.md#私网直连明文-ws) |
| 使用终端界面 | [侧栏与项目](guide.zh-CN.md#侧栏) · [模型面板](guide.zh-CN.md#模型面板) · [快捷键](guide.zh-CN.md#快捷键) · [斜杠命令](guide.zh-CN.md#斜杠命令) · [tui.json](guide.zh-CN.md#客户端配置-tuijson) |
| 继续会话或换后端 | [会话生命周期](guide.zh-CN.md#会话模型) · [从此轮分叉](guide.zh-CN.md#从此轮分叉) · [跨实例发送](multi-backend/README.md#会话边界) |
| 查看统计与用量 | [Dashboard](guide.zh-CN.md#dashboard空会话首页) · [套餐额度与外部请求](guide.zh-CN.md#套餐额度对外请求) · [Codex 上下文](guide.zh-CN.md#codex-上下文占用) |
| 接收后台通知 | [Webhook 配置与事件](notifications.zh-CN.md) · [Cloudflare Worker 转发到 Telegram](../examples/cloudflare-worker/README.zh-CN.md) |

## 故障排查与数据保护

- **连接失败**时，先在 daemon 主机检查 `bin/mogu --check`。远程设备和本机浏览器都需要[单独配对](guide.zh-CN.md#配对)。网页端口提供静态文件，daemon 端口提供 `/ws` 和 `/pair`。
- **断线后无法确认消息是否送达**时，保留操作 ID 和输入，按[写入被阻止时的处理步骤](guide.zh-CN.md#消息结束后仍提示写入被阻止怎么办)核对回执。不要自动重发。
- **升级、回退或迁移**前，检查[状态目录与权限](guide.zh-CN.md#状态目录与安全)，按[停写、备份与恢复](guide.zh-CN.md#停写备份与恢复)同时保护 Mogu 状态和原生历史。索引异常时保留现场，参阅[离线恢复规则（英文）](../internal/daemon/catalog/README.md#backup-and-restore-offline)。

## 编写客户端与参与开发

| 任务 | 文档与实现 |
| --- | --- |
| 编写第一个客户端 | [协议指南](protocol.zh-CN.md) · [最小客户端源码](../examples/minimal-client/main.go) · [方法、事件与错误码索引](guide.zh-CN.md#协议概览) |
| 实现会话与流式更新 | [能力协商](protocol.zh-CN.md#协商逻辑会话) · [订阅、分页与补丁](protocol.zh-CN.md#3-订阅并跟随) · [路由与回执](protocol.zh-CN.md#路由提交) · [错误处理](protocol.zh-CN.md#错误) |
| 核对公开契约 | [协议定义](../internal/proto/proto.go) · [路由](../internal/proto/routes.go) · [配对](../internal/proto/pairing.go) · [补丁参考实现](../internal/proto/apply.go) · [展示数据](../internal/view/) |
| 修改项目、运行测试或发布 | [贡献指南](../CONTRIBUTING.zh-CN.md) · [仓库开发约束](../AGENTS.md) · [Web 开发（英文）](../web/README.md#develop) · [MIT 许可](../LICENSE) |
| 了解后端架构与演进 | [原生会话与跨实例发送](multi-backend/README.md) · [索引设计（英文）](../internal/daemon/catalog/README.md) · [旧版混合会话验收档案](multi-backend/README.md#历史档案) |

[使用手册](guide.zh-CN.md)说明当前行为和已知限制。[路线图](../README.zh-CN.md#路线图)列出功能实现日期与后续计划。历史档案保留原测试条件、结果和局限，复验当前版本请使用贡献指南中的命令。
