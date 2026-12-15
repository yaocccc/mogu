# Changelog / 变更记录

## Unreleased

- Native Codex `fileChange` results now show per-file patches and outcomes in the TUI and Web. Unknown history items remain visible with a safe type tag and position.
- TUI 和 Web 按文件展示原生 Codex `fileChange` 的差异和结果。未知历史条目逐条保留，附带可安全显示的类型和位置。
- The TUI shows newly reported questions and approvals in Active. Selecting a row opens the conversation.
- TUI 在活跃列表中直接显示新上报的待答会话，选中后即可查看和答复。
- Both model pickers remember the backend group. Space applies a model and keeps the panel open, while Enter applies it and closes the panel. Left and Right switch groups on the model list and adjust the focused setting on Thinking or Fastmode.
- 两端的模型面板会记住后端分组。空格应用模型并保留面板，回车应用并关闭。在模型列表按左右键切换分组，移到 Thinking 或 Fastmode 后按左右键调整该项。
- History pages wait for session titles and keep the current selection. Archive and Delete stay aligned in the TUI recent session tooltip.
- 历史列表会等会话标题就绪后再显示新页，并保留当前选择。TUI 最近会话浮窗中的归档和删除按钮在悬停时保持对齐。
- Check plugin versions, spot local changes and reload one enabled plugin in `/setting plugins`. `mogud doctor` checks enabled plugins offline. Builds can show a short revision alongside their version.
- `/setting plugins` 可核对版本、查看文件变化并单独重载一个已启用的插件。`mogud doctor` 离线检查已启用的插件。构建版本可附带短修订号。
- Scripts parsing `mogu --version` or `mogud --version` should allow an optional Git revision with a possible `-dirty` suffix. The protocol version remains 1.
- 解析 `mogu --version` 或 `mogud --version` 的脚本需要兼容可选的 Git 修订号和 `-dirty` 后缀。协议版本仍为 1。
- Plan (`plan`) replaces `planTodos` and Quota (`quota`) replaces `planUsage`. Both clients use the headings `PLAN`, `TODO` and `QUOTA` in both languages. The Todo Dashboard card shows the number completed out of the total.
- Plan（`plan`）和 Quota（`quota`）分别接替 `planTodos` 和 `planUsage`。两端的中英文标题统一为 `PLAN`、`TODO`、`QUOTA`，Todo 首页卡片右侧显示已完成数和总数。
- Move or hide each plugin card independently in `/setting dashboard`. Use `/setting plugins` → **Todo** to choose Dashboard and sidebar visibility separately on this client.
- `/setting dashboard` 支持单独排列、隐藏每张插件卡片。在 `/setting plugins` → **Todo** 中可分别设置本机首页和侧栏的显隐。
- Lua plugins can persist state and offer private card actions through `pluginActionsV1`. [Todo](docs/guide.md#shared-todo-list) replaces `board`. Click a task to mark it complete in place with a green check and struck-through text. Click again to reopen it. Use the trailing cross to delete an individual task. Use `/todo_clear done` for completed items or `/todo_clear` for the whole list. The `pin` example is retired. Save old in-memory tasks and notes before switching.
- Lua 插件支持独立持久化和卡片专用操作。[Todo](docs/guide.zh-CN.md#共享待办-todo) 取代 `board`，点击任务行即可勾选，已完成项保留在原位，显示绿色勾号和暗色划线文字。再点一次可恢复为未完成。点击行尾叉号可删除单项。用 `/todo_clear done` 清理完成项，`/todo_clear` 清空全部。仓库移除 `pin` 示例，切换前请先另存旧插件内存里的任务和便签。
- The TUI can [follow selected daemons on startup](docs/guide.md#follow-on-startup). The daemon menu shows running and waiting counts. The existing foreground workspace stays selected.
- TUI 可在[启动时关注](docs/guide.zh-CN.md#启动时关注)指定的 daemon，在主机列表显示运行中和待答会话的数量，保持前台工作区不变。

## v0.1.1 (2026-12-15)

### English

**Before upgrading**, stop writes and [back up the state directory and native histories together](docs/guide.md#stop-back-up-and-restore). The daemon checks supported older indexes and saves a consistent index backup before migrating to schema 9. For rollback, restore a matching stopped backup with a compatible daemon. Keep the original index. Protocol v1 is unchanged.

- The terminal and Web clients support Pi and native Codex App Server, independent native sessions, cross-instance handoff, device pairing and multiple daemons. Experimental Lua plugins provide commands, notifications, dashboard content and session plans.
- Added archive and restore, backend filters and indexed search across pages of 20 sessions. Unchanged discovery scans avoid index writes. Missing native histories require verification before their archived entries can be removed.
- Fixed Web keyboard selection when loading a fork's parent reorders history. Viewing a chat on another daemon preserves the expanded list and scroll position in an unchanged workspace. Long theme names have more room.
- Fixed a race where a plugin settings change immediately after a list reply could receive a spurious `busy` error.
- Pi aborts no longer show a running turn solely because queued input remains. Mogu verifies Pi draft settings and keeps creation recovery in the initiating tab. The TUI also improves pairing, project forms and pasted text handling.
- Updated browser and terminal integration tests. CI now checks history paging, archives and daemon switching. Web builds on Node 22 require 22.22.2 or later in that line.
- Added optional `mogud init` for Pi, Codex, or both. It can preview the configuration without writing and never overwrites an existing file. Starting without a configuration still works as before.
- Added read-only, offline `mogud doctor` for local configuration and backend checks. It does not verify login, models, or inference. The TUI and Web client now give clearer guidance when models are unavailable.
- Added bilingual quickstarts, troubleshooting, compatibility notes, upgrade, rollback and uninstall instructions, and a systemd user-service example. CI checks documentation and exercises all three first-run paths with simulated backends.
- Both `mogud --version` and `mogu --version` now show the project version. `mogu` also shows the protocol version. Update scripts that match the old `mogu --version` output exactly.
- Added `make dev` to try Mogu with simulated Pi in a temporary workspace, without using real accounts, and templates for issues and pull requests.

See the [release checklist](CONTRIBUTING.md#source-release-checklist) and [maintenance guide](docs/guide.md#recovery-and-maintenance).

### 简体中文

**升级前**请停写并[一起备份状态目录和原生历史](docs/guide.zh-CN.md#停写备份与恢复)。daemon 会检查受支持的旧索引，先保存一致的索引备份，再升级到 schema 9。回退时请保留原索引，用兼容的 daemon 恢复同一时间点的完整停机备份。协议仍为 v1。

- TUI 和 Web 支持 Pi 与原生 Codex App Server、独立原生会话、跨实例交接、设备配对和多机管理。试用中的 Lua 插件可提供命令、通知、Dashboard 内容和会话计划。
- 新增归档与恢复、后端筛选和索引搜索，每页加载 20 条会话，支持跨页查找。扫描结果不变时避免写入索引。清理原生历史缺失的归档项前须核实缺失状态。
- 修复 Web 加载父会话导致列表重排后键盘选中项错位的问题。跨主机查看对话时，工作区历史未变化就保留展开的列表和滚动位置。主题选择器为长名称留出更多空间。
- 修复收到插件列表后立即修改设置可能误报 `busy` 的竞态问题。
- 修复 Pi 中止后因仍有排队输入而显示运行中的问题。核验 Pi 草稿设置，将创建恢复限定在发起标签。改进 TUI 配对、项目表单和粘贴文本处理。
- 更新浏览器与终端联调测试，CI 新增历史分页、归档和多机切换检查。使用 Node 22 构建 Web 时至少需要 22.22.2。
- 新增可选的 `mogud init`，支持仅启用 Pi、仅启用 Codex 或同时启用两者。可预览配置而不写入，不会覆盖已有文件。没有配置文件时仍可照常启动。
- 新增只读、离线的 `mogud doctor`，用于检查本机配置和后端，不验证登录、模型或推理。TUI 和 Web 客户端在模型不可用时会给出更明确的提示。
- 新增双语快速开始、故障排查、兼容性说明、升级、回退与卸载指南，以及 systemd 用户服务示例。CI 检查文档，并用模拟后端验证三种首次运行流程。
- `mogud --version` 和 `mogu --version` 现在都显示项目版本，`mogu` 仍附带协议版本。请更新精确匹配旧版 `mogu --version` 输出的脚本。
- 新增 `make dev`，可在临时工作区用模拟 Pi 体验 Mogu，无需真实账号；同时新增 Issue 和 PR 模板。

参阅[源码发布检查单](CONTRIBUTING.zh-CN.md#源码发布检查单)和[故障恢复与维护](docs/guide.zh-CN.md#故障恢复与维护)。
