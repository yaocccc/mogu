# Changelog / 变更记录

## Unreleased

### English

- **`/context` for Pi and Codex.** Restart this mogud, then enable the matching [context.lua](examples/plugins/context.lua) 0.4.0 to inspect live or cold sessions in the TUI and Web. No Pi extension or running Pi is required; `/reload` alone does not update mogud. When newer Pi sessions record it, the panel estimates the last recorded context by category and lists recorded tool definitions with filtered descriptions. Otherwise, as with Codex or older Pi, it falls back to history and tool block estimates. It flags incomplete estimates and distinguishes missing usage from zero.
- **Plugins.** Commands can opt in with `{ snapshot = "session" }` to receive [session statistics](docs/guide.md#command-panels-and-snapshots) as `ctx.data`: counts, estimated tokens and sanitized labels, never message text. `{ snapshot = "context" }` adds optional recorded estimates and filtered, untrusted tool descriptions. `{ snapshot = true }` and the optional [Pi extension](examples/pi/context.ts) work as before. Protocol v1 is unchanged.

### 简体中文

- **`/context` 支持 Pi 与 Codex。** 重启本版 mogud 后启用配套的 [context.lua](examples/plugins/context.lua) 0.4.0，即可在 TUI 和 Web 查看运行中或未运行的会话，无需 Pi 扩展，也无需 Pi 在运行；仅 `/reload` 不会更新 mogud。较新的 Pi 会话有记录时，面板按类别估算最后记录的上下文，并列出已记录的工具定义及过滤后的说明；否则（如 Codex 或旧版 Pi）回退为历史与工具块估算。估算不完整时会有提示，缺失的读数不会显示为零。
- **插件。** 命令可用 `{ snapshot = "session" }` 显式请求[会话统计](docs/guide.zh-CN.md#命令面板与快照)，经 `ctx.data` 获得计数、估算 token 和清洗后的标签，不含消息正文。`{ snapshot = "context" }` 另附可选的已记录估算和经过过滤、仍不可信的工具说明。`{ snapshot = true }` 和可选的 [Pi 扩展](examples/pi/context.ts)保持原样。协议 v1 不变。

## v0.1.3 (2026-12-16)

### English

- **Web sidebar.** Reorder sections and choose top or bottom placement in Settings → Sidebar. The browser remembers the layout and folded groups. Recent sessions scroll independently and can return to five rows before the last page. Long-press a row on phones for additional actions.
- **Conversations.** The session title opens the menu. The header shows context usage and, on desktop, Git changes. The composer expands upward, shows the full model and thinking level, and offers an Enter key preference in Settings → Appearance. Run statistics sit below the plan. Web and TUI use a compact, expandable plan heading.
- **Context and plugin panels.** Click context usage to inspect the session. With the optional [Context plugin](examples/plugins/context.lua) and [Pi extension](examples/pi/context.ts), inspect usage, tools, skills and messages in a searchable, read-only panel. Without a snapshot, Web still shows token counts.
- **Web previews.** Click an image or HTML file in an assistant reply to preview it in place. Files must be inside the session’s working directory. The dialog holds its size while loading, and HTML cannot run scripts or fetch external resources.
- **Plugins.** The TUI and Web render styled text in plugin panels and cards. The [Todo example](examples/plugins/todo.lua) dims completed tasks in the Web sidebar and strikes them through on the Dashboard, and [Quota](examples/plugins/quota.lua) shows separate details on the Dashboard and in the sidebar footer. Update installed scripts manually to use these changes.
- **Plugin guide.** New state directories include a short `AGENTS.md` with links to the full plugin guide. Existing files are left untouched.

### 简体中文

- **Web 侧栏。** 在「设置 → 侧栏」中拖动模块和分隔线，调整顺序与上下分组。浏览器会记住布局和折叠状态。最近会话可独立滚动，不必全部加载就能收起到五条。手机端长按条目可打开更多操作。
- **会话界面。** 点击会话标题打开菜单，右上角显示上下文用量，电脑端另显示 Git 变更。输入框向上展开，显示完整模型名和思考档位，可在「设置 → 外观」选择回车发送或换行。运行统计在计划下方独立显示。Web 和 TUI 统一使用可展开的简洁计划标题。
- **上下文与插件面板。** 点击上下文用量即可查看当前会话。安装并启用可选的 [Context 插件](examples/plugins/context.lua)和 [Pi 扩展](examples/pi/context.ts)后，可在只读面板中查看用量、工具、技能和消息，支持本地搜索。没有快照时，Web 仍显示 token 用量。
- **Web 预览。** 点击助手回复中指向会话工作目录内图片或 HTML 文件的链接，即可原地预览。加载时骨架屏保持弹窗大小稳定，HTML 不能运行脚本或加载外部资源。
- **插件。** TUI 和 Web 的插件面板和卡片支持文字样式。[Todo 示例](examples/plugins/todo.lua)在 Web 侧栏淡化已完成任务，在首页为其添加删除线，[Quota 示例](examples/plugins/quota.lua)在首页和侧栏底栏分别显示额度详情。已安装的示例脚本需手动更新。
- **插件指南。** 新状态目录中的 `AGENTS.md` 改为简明参考，附完整插件指南链接。已有文件不会被覆盖。

## v0.1.2 (2026-12-16)

### English

**Before upgrading**, save any tasks or notes kept only in memory while your old plugins are still running. Back up [Mogu state and native histories](docs/guide.md#stop-back-up-and-restore). Upgrade mogud, the TUI and Web together. Mogu leaves installed Lua scripts and their data in place. See the [plugin migration guide](docs/guide.md#shared-todo-list).

- **Plugins.** In `/setting plugins`, compare the loaded and on-disk versions, see source and configuration changes, and reload a single enabled plugin. A failed replacement keeps the previous version running. `mogud doctor` checks enabled plugins offline without executing them.
- **Todo.** The [Todo example](examples/plugins/todo.lua) shares a persistent list across sessions on one daemon. Use `/todo` to add a task. Click to check or reopen it in place, use the trailing cross to delete one item, or run `/todo_clear done` to clear completed tasks. `/todo_clear` clears the entire list.
- **Dashboard and sidebar.** Move or hide each Dashboard widget independently. Choose where Todo appears on each client. Its Dashboard card shows completed and total counts. The Plan and Quota examples use the IDs `plan` and `quota` in place of `planTodos` and `planUsage`.
- **Multiple hosts.** The TUI can [follow selected daemons at startup](docs/guide.md#follow-on-startup). The daemon menu shows running and waiting counts. Open a conversation marked `?` in Active to answer a request without switching workspaces.
- **Codex.** Both clients show per-file changes, moves and outcomes for `fileChange`. Inspect the full diff or review a declined patch. Unknown history items remain visible with their position and a safe type name when available.
- **Navigation.** Both model pickers remember the backend group. Space applies a model and keeps the panel open. Enter applies and closes. Left and Right switch groups on the model list and adjust the focused Thinking or Fastmode setting. History pages wait for titles and preserve selection. Archive and Delete stay aligned in TUI tooltips.
- **Development.** Test sandboxes are cleaned up on success and keep diagnostics on failure. Set `MOGU_KEEP_E2E=1` to retain a sandbox for inspection.
- **Compatibility.** Protocol v1 is unchanged. Card actions and single-plugin reload are optional capabilities. Scripts parsing `mogu --version` or `mogud --version` should allow a short Git revision and an optional `-dirty` suffix.

### 简体中文

**升级前**，请在旧插件仍运行时，先另存仅保存在内存中的任务和笔记，并[一起备份 Mogu 状态和原生历史](docs/guide.zh-CN.md#停写备份与恢复)。建议同步更新 mogud、TUI 和 Web。Mogu 不会自动替换已安装的 Lua 脚本或迁移插件数据。详见[插件迁移说明](docs/guide.zh-CN.md#共享待办-todo)。

- **插件管理。** 在 `/setting plugins` 中核对运行版本和文件版本，查看源码与配置变化，单独重载已启用的插件。替换失败时旧版继续运行。`mogud doctor` 支持离线检查，不执行插件代码。
- **Todo。** [示例插件](examples/plugins/todo.lua)在同一台 daemon 的会话间共享持久化清单。用 `/todo` 添加任务，点击任务即可原地勾选或恢复，点击行尾叉号删除单项。`/todo_clear done` 清理已完成项，`/todo_clear` 清空全部。
- **首页和侧栏。** 首页的插件组件可独立排序和隐藏。每个客户端可分别设置 Todo 在首页和侧栏的显隐，首页卡片显示已完成数和总数。Plan 和 Quota 示例的 ID 分别由 `planTodos`、`planUsage` 改为 `plan`、`quota`。
- **多机关注。** TUI 支持[启动时关注指定主机](docs/guide.zh-CN.md#启动时关注)。主机列表显示运行中和待答数量。从「活跃」中打开标有 `?` 的会话即可答复，当前工作区保持不变。
- **Codex。** 两端都支持逐文件展示 `fileChange` 的变更、移动路径和执行结果，可查看完整差异或已拒绝的补丁。未知历史条目逐条保留，显示所在位置和可安全展示的类型名。
- **导航。** 两端的模型面板会记住后端分组。空格应用并保留面板，回车应用并关闭。左右键在模型列表中切换分组，在 Thinking 或 Fastmode 行调整对应设置。历史分页等标题就绪后再显示并保留选择。TUI 最近会话浮窗的归档、删除按钮保持对齐。
- **开发测试。** 测试成功后自动清理沙箱，失败时保留诊断文件。设置 `MOGU_KEEP_E2E=1` 可保留沙箱以供检查。
- **兼容性。** 协议仍为 v1。卡片交互和单插件重载均为可选能力。解析 `mogu --version` 或 `mogud --version` 的脚本需兼容可选的 Git 短修订号和 `-dirty` 后缀。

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
