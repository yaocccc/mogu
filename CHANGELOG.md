# Changelog / 变更记录

## Unreleased

### English

- Added optional `mogud init` for Pi, Codex, or both. It can preview the configuration without writing and never overwrites an existing file. Starting without a configuration still works as before.
- Added read-only, offline `mogud doctor` for local configuration and backend checks. It does not verify login, models, or inference. The TUI and Web client now give clearer guidance when models are unavailable.
- Added bilingual quickstarts, troubleshooting, compatibility notes, upgrade, rollback and uninstall instructions, and a systemd user-service example. CI checks documentation and exercises all three first-run paths with simulated backends.
- Both `mogud --version` and `mogu --version` now show the project version; `mogu` still shows the protocol version as well. Update scripts that match the old `mogu --version` output exactly. These changes do not bump the protocol version or require a session-index migration.
- Added `make dev` to try Mogu with simulated Pi in a temporary workspace, without using real accounts, and templates for issues and pull requests.

See the [release checklist](CONTRIBUTING.md#source-release-checklist) and [maintenance guide](docs/guide.md#recovery-and-maintenance).

### 简体中文

- 新增可选的 `mogud init`，支持仅启用 Pi、仅启用 Codex 或同时启用两者。可预览配置而不写入，不会覆盖已有文件。没有配置文件时仍可照常启动。
- 新增只读、离线的 `mogud doctor`，用于检查本机配置和后端，不验证登录、模型或推理。TUI 和 Web 客户端在模型不可用时会给出更明确的提示。
- 新增双语快速开始、故障排查、兼容性说明、升级、回退与卸载指南，以及 systemd 用户服务示例。CI 检查文档，并用模拟后端验证三种首次运行流程。
- `mogud --version` 和 `mogu --version` 现在都显示项目版本；`mogu` 仍附带协议版本。请更新精确匹配旧版 `mogu --version` 输出的脚本。这批改动未提升协议版本，也不需要迁移会话索引。
- 新增 `make dev`，可在临时工作区用模拟 Pi 体验 Mogu，无需真实账号；同时新增 Issue 和 PR 模板。

参阅[源码发布检查单](CONTRIBUTING.zh-CN.md#源码发布检查单)和[故障恢复与维护](docs/guide.zh-CN.md#故障恢复与维护)。
