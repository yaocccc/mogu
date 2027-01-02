# 变更记录 / Changelog

## Unreleased

[English](#english)

### English

[简体中文](#unreleased)

## v0.6.0 (2027-01-02)

[English](#v060-english)

- [安装](README.md#安装与运行)：GitHub Release 分别提供 `mogud`、`mogu` 和 `mogu-android.apk`，不再合并打包 Linux 程序。校验值见 `SHA256SUMS`。
- **[RPC v17](docs/protocol.md) 不向后兼容。** 请先[停写并备份 Mogu 状态和后端原生历史](docs/configuration.md#停写备份与恢复)，再同步升级 `mogud`、`mogu`、Web、Android 和第三方客户端（`mogu.rpc.v17`）。
  - **插件：** 移除 `todo.lua` 示例、`mogu.sidebar.register`、`mogu.action`、`plugins.act` 和不提供数据的 `{ snapshot = true }`。升级前请[停用使用旧接口的脚本](docs/plugins.md)；升级不会自动删除脚本或状态数据。命令、只读面板、会话摘要、工具视图和通知仍可用。
  - **协议：** 移除 `daemon.info.pluginSidebar`、`plugins.sidebarChanged`、`DisplayAction.icon`、`DisplayRow.actions` 和卡片顶层的 `PluginCard.spans`。摘要注册改用 `daemon.info.pluginSummaries` 和 `plugins.changed.summaries`；内置额度底栏改用 `daemon.info.quotaFooter` 和 `usage.footerChanged`。
- 终端和 Web 新草稿选定 Pi 后，输入 `/` 就能补全当前项目的后端命令，不必先发消息。预览会加载项目扩展，但不会创建会话。修复首轮结束后和回复时命令消失的问题。
- 父会话可按 `operationId` 查单次派发或追加的回执，也可按 `logicalId` 筛选子会话，用 `compact:true` 跳过历史和模型查询。自动回报正文上限从 2048 提至 8192 字节，列表摘要仍限 2048 字节，两者均标明截断。
- 修复父会话可能向用户正在进行的轮次追加指令的问题。回执用 `action` 区分主派发和追加，追加的 ID 不能用于中断或归档。
- 终端的 `/summary` 和 Web 的「摘要」面板按首次派发时间从早到晚列出子任务，刷新或状态变化时不再换位。
- 父会话可用 `archive_subagent` 归档已结束的直属子会话。Web 和终端的子任务列表默认隐藏空闲的归档项，仍显示进行中、待应答或投递未决的任务。归档不删除历史或工作树，恢复后可再次派发。
- 创建独立工作树前先检查子会话配置和后端可用性。若创建后派发失败或投递尚未确认，会提示工作树和分支已保留。
- 重建[工作树](docs/guide.md#新会话的工作树)时，重置同名本地分支前会先请求确认。要保留分支上的独有提交，请取消并改名。
- 删除未打开的 Pi 会话前会核对未决回执。修复父会话中断后 Pi 子会话仍有输入排队的问题。
- Web 控件样式随主题切换，手机打开侧栏时收起键盘。
- Web 设置移除「侧栏」分区和排序偏好。状态分组固定先显示「进行中」，再显示「空闲」，仍可分别折叠。
- 设置：按 `Tab` / `Shift+Tab` 或点击分组切换，方向键不再换组。编辑子会话配置时，选中名称或描述即可输入，选择「保存」才写入。点击当前分组可返回列表，放弃修改前会先询问。

### v0.6.0 (English)

[简体中文](#v060-2027-01-02)

- [Installation](README.en.md#install-and-run): GitHub Releases now ship `mogud`, `mogu`, and `mogu-android.apk` separately instead of bundling the Linux binaries. See `SHA256SUMS` for checksums.
- **[RPC v17](docs/protocol.md#english) is a breaking change.** [Stop writes and back up Mogu state and native backend history](docs/configuration.md#backup-and-restore), then upgrade `mogud`, `mogu`, Web, Android, and third-party clients together (`mogu.rpc.v17`).
  - **Plugins:** Removed the `todo.lua` example, `mogu.sidebar.register`, `mogu.action`, `plugins.act`, and the no-data `{ snapshot = true }` option. [Disable scripts that use the old APIs](docs/plugins.md#english) before upgrading. The upgrade does not delete scripts or stored state. Commands, read-only panels, session summaries, tool views, and notifications remain available.
  - **Protocol:** Removed `daemon.info.pluginSidebar`, `plugins.sidebarChanged`, `DisplayAction.icon`, `DisplayRow.actions`, and the top-level `PluginCard.spans`. Summary registrations now use `daemon.info.pluginSummaries` and `plugins.changed.summaries`. The built-in quota footer now uses `daemon.info.quotaFooter` and `usage.footerChanged`.
- In a new terminal or Web draft, select Pi and type `/` to see project commands before sending a message. The preview loads project extensions without creating a session. Commands also stay available after the first turn and during replies.
- Parents can look up a dispatch or steer receipt by `operationId`, filter children by `logicalId` and skip history and model lookups with `compact:true`. Automatic report bodies now allow 8192 bytes instead of 2048. List summaries retain the 2048-byte cap. Both indicate truncation.
- Parents can no longer steer an active user turn. Receipts now distinguish dispatches from steers via `action`. Steer IDs cannot interrupt or archive a child.
- The terminal’s `/summary` and the Web **Summary** panel keep subtasks in first-dispatch order across refreshes and status changes.
- Parents can use `archive_subagent` to archive a settled direct child. Web and terminal subtask lists hide idle archives by default but still show running tasks, pending requests and unresolved deliveries. Archiving keeps history and worktrees. Restore a child to reuse it.
- Mogu checks the subagent configuration and backend availability before creating a separate worktree. If dispatch fails or delivery is unconfirmed, a notice explains that the worktree and branch remain.
- Recreating a [worktree](docs/guide.md#worktrees-for-new-sessions) now asks before resetting an existing local branch. Cancel and choose another name to keep its unique commits.
- Mogu checks pending receipts before deleting an unopened Pi session. Fixed input left queued in Pi subagents after a parent interruption.
- Web controls follow the theme. Opening the sidebar on a phone dismisses the keyboard.
- Removed the Sidebar section and ordering preferences from Web settings. In status mode, In progress always appears before Idle. Both groups still fold independently.
- Settings: use `Tab` / `Shift+Tab` or click a group to switch, instead of using the arrow keys. In a subagent profile, focus the name or description to start typing. Only **Save** writes your changes. Click the active group to return to the list. You’ll be asked before discarding edits.

## v0.5.1 (2026-12-30)

[English](#v051-english)

- Android：新版 APK 可从当前配对的 `mogud` [手动更新 Web](web/README.md#构建-android-apk)，首次启动失败会回到内置版。更新后的代码能访问已保存的所有配对，请只从自己信任的主机下载。
- 安装：Release 和 `go install` 的 `mogud` 默认内嵌 Web，无需安装 Node.js，不再单独提供 Web 压缩包。共享主机升级前请[关闭本机 Web 免配对](docs/configuration.md#配对与远程访问)，或用 `go install -tags noweb` 保留无网页版本。
- 界面：精简 Web 和终端的模型与后端标识，修复 Web 的 Git 变更行数刷新滞后。Android 在系统字体偏好的基础上将 WebView 字号缩小 7%。
- 文档：默认首页改为[中文](README.md)。除根 README 外，每个主题的中英文合在同一页。原中文链接请去掉文件名中的 `.zh-CN`。日常操作见[使用指南](docs/guide.md)，设置与运维见[配置说明](docs/configuration.md)。

### v0.5.1 (English)

[简体中文](#v051-2026-12-30)

- Android: The new APK lets you [update Web manually](web/README.md#android-apk) from the currently paired `mogud`. If the first launch fails, the app falls back to the built-in version. Only download from a trusted host: the new code can access all saved pairings.
- Installation: Both release binaries and `go install` now include Web in `mogud` by default. No Node.js installation is needed, and there is no separate Web archive. On shared hosts, [require pairing for local Web access](docs/configuration.md#pairing-and-remote-access) before upgrading, or use `go install -tags noweb` to leave Web out.
- UI: Simplified model and backend labels in Web and the terminal. Fixed stale Git line counts in Web. Android reduces the WebView text size by 7% relative to the system font preference.
- Documentation: The default README is now in Chinese. Use [README.en.md](README.en.md) for English. Other guides now have both languages on one page. Append `#english` to open the [user guide](docs/guide.md#english) or [configuration](docs/configuration.md#english) in English.

## v0.5.0 (2026-12-30)

[English](#v050-english)

- 相比 v0.4.0，RPC v16 和配对 v3 不变。从 v0.3.0 或更早版本升级，请先阅读 [v0.4.0 的备份与升级步骤](#v040-2026-12-30)。

- [试验性 Android 客户端](web/README.md#构建-android-apk)打包 Web 界面，不在手机上运行 daemon。扫码或手动连接已有的 `mogud`，核对目标和两端六位校验码后在主机确认。支持系统返回、软键盘避让和回到前台时重连，不含后台保活和系统推送。
- Web 和 TUI 设置支持按 Antigravity CLI 实例禁用工具。安装或卸载原生 `PreToolUse` Hook 须明确确认。变更对新启动的写者进程生效，不改变运行中的进程。

### v0.5.0 (English)

[简体中文](#v050-2026-12-30)

- RPC v16 and pairing v3 are unchanged from v0.4.0. Upgrading from v0.3.0 or earlier? Read the [v0.4.0 backup and upgrade steps](#v040-english) first.

- The [experimental Android client](web/README.md#android-apk) packages the Web UI, not a daemon. Pair with an existing `mogud` by QR code or manually. Review the target and confirm the six-digit check on the host. Android Back, keyboard insets and foreground reconnection are supported; there is no background service or push notification.
- In Web and TUI settings you can disable tools per Antigravity CLI instance. Installing or removing the native `PreToolUse` hook requires explicit confirmation. Changes apply to new writer processes, not running ones.

## v0.4.0 (2026-12-30)

[English](#v040-english)

**从 v0.3.0 升级前（不兼容变更）**

1. [停写并离线备份](docs/configuration.md#停写备份与恢复)。另存草稿，等待任务结束，记录未决操作 ID，停止 `mogud` 和原生写者。保留权限，同时备份整个状态目录（含 SQLite 的 WAL/SHM 文件）和各后端的原生存储。
2. **索引从 schema 13 升到 14，重建而不迁移。** `mogud` 先将可读的旧索引备份至 `sessions/backup-v<ver>-*.sqlite`，再从原生历史重新发现会话。旧逻辑 ID、仅存于索引的名称、归档状态、选模偏好、父子关系、回执和去重账本仅留在备份中。投递结果不明时，核对旧回执和原生历史，切勿自动重发。
3. 同时升级 `mogud`、`mogu`、Web 和第三方客户端（[RPC v16](docs/protocol.md)、`mogu.rpc.v16`、配对 v3）。从 `mogud.json` 移除 `publicUrl` 和 `webUrl`。如需指定分享链接，将 `--public-url` 和 `--web-url` 改为 `mogud --pair --url URL`。
4. **重启前核对访问范围。** 在 `mogud.json` 的 `listen` 中只填写私网地址时，也会监听默认回环地址；命令行 `--listen` 则完整覆盖监听列表。能通过回环访问内嵌 Web 的人，包括其他本机账号和端口转发使用者，默认可免配对控制 daemon。要强制配对，请将 `localWebAutoConnect` 设为 `false`。私网地址仍需配对，除非显式加上 `trust@` 前缀。
5. 检查 [Lua 插件](docs/plugins.md)。Dashboard 和标题栏绑定已移除。请将 `mogu.dashboard.register` 卡片改用 `mogu.sidebar.register`，移除 `mogu.bind("header.ctx_stat", …)`。不再提供 `/context` 和 `updatePlan.lua` 示例。标题栏仍显示上下文用量，点击不再打开面板。

**主要变化**

- **Web 与配对。** `make build` 将 Web 内嵌到 `mogud`，与 daemon 共用端口。打开[配对链接或扫描二维码](docs/configuration.md#配对与远程访问)，使用 43 字符一次性邀请，核对两端 6 位校验码一致后再批准。直接用 `go install` 安装的版本不内嵌 Web。
- **[持久子会话](docs/guide.md#子会话)。** 用 `/setting delegates` 管理配置。Pi 和 Codex 父会话可向 Pi、Codex 或 Antigravity CLI 派发任务，复用子会话并自动接收结果，无需轮询。父会话行提示待应答请求，普通分叉仍独立显示。
- **删除确认后立即生效，不再有撤销窗口。** 删除父会话会一并删除直属子会话（含已归档项）及列出的子会话独占工作树，其中未提交的修改和未跟踪文件会丢失。父会话自己的工作树须另行勾选。
- **会话。** 新会话草稿取代 Dashboard。两端侧栏按最近一次确认送达的用户消息排序，不因助手回复而重排。Mogu 别名优先显示，不覆盖原生名称。修复首条消息重复显示、Pi 中止后仍显示运行中，以及并行任务结果归属错误。
- **性能。** TUI 直接用 Goldmark 渲染 Markdown，`mogud` 发送预压缩的 JavaScript 和 CSS，带哈希的资源可长期缓存。用 `make build LDFLAGS=` 保留调试符号。减少会话分页、历史响应、文件补全、TUI 渲染和长工具预览的开销，修复大批量编辑预览导致的浏览器调用栈溢出。

### v0.4.0 (English)

[简体中文](#v040-2026-12-30)

**Before upgrading from v0.3.0 (breaking changes)**

1. [Stop writes and back up offline](docs/configuration.md#backup-and-restore). Save drafts separately, let tasks finish, record unresolved operation IDs and stop `mogud` and native writers. Back up the entire state directory (including SQLite WAL/SHM files) and all native stores together, preserving permissions.
2. **Schema 13 → 14 rebuilds the index without migrating it.** Before rebuilding, `mogud` saves a readable old index to `sessions/backup-v<ver>-*.sqlite`. Discovery reads native histories. Old logical IDs, index-only names, archive flags, model preferences, parent links, receipts and deduplication records stay in the backup. Check uncertain deliveries against the old receipts and native history; do not resend automatically.
3. Upgrade `mogud`, `mogu`, Web and third-party clients together ([RPC v16](docs/protocol.md#english), `mogu.rpc.v16`, pairing v3). Remove `publicUrl` and `webUrl` from `mogud.json`. Replace `--public-url` and `--web-url` with `mogud --pair --url URL` when overriding a share link.
4. **Review access before restarting.** A private-only `listen` list in `mogud.json` also opens the default loopback listeners. The `--listen` flag replaces the entire list. Anyone who can reach the embedded Web UI over loopback, including other local users and port-forwarding clients, may control the daemon without pairing. Set `localWebAutoConnect` to `false` to require pairing. Private addresses require pairing unless explicitly prefixed with `trust@`.
5. Review [Lua plugins](docs/plugins.md#english). Dashboard and the header binding are gone. Replace `mogu.dashboard.register` cards with `mogu.sidebar.register` and remove `mogu.bind("header.ctx_stat", …)`. The `/context` and `updatePlan.lua` examples were removed. The header still shows context usage but no longer opens a panel.

**Highlights**

- **Web and pairing.** `make build` embeds Web in `mogud` on the daemon port. Open a [pairing link or QR code](docs/configuration.md#pairing-and-remote-access) with a single-use, 43-character invitation and compare the six-digit check code on both devices before approving. Plain `go install` builds do not embed Web.
- **[Persistent subagents](docs/guide.md#subagents).** Configure profiles with `/setting delegates`. Pi and Codex parents can delegate to Pi, Codex or Antigravity CLI, reuse a child session and receive results without polling. The parent row shows pending requests. Ordinary forks stay separate.
- **Deletion takes effect on confirmation, without an undo window.** Deleting a parent also deletes its direct children, including archived ones, and the listed exclusive child worktrees. Uncommitted and untracked files there are lost. The parent's own worktree is a separate opt-in.
- **Sessions.** A new draft replaces Dashboard. Both sidebars sort by the last confirmed user send, not assistant activity. Mogu aliases take precedence over native names without overwriting them. Fixed duplicate first messages, stalled Pi turns after abort and misattributed results during parallel runs.
- **Performance.** The TUI uses Goldmark directly and `mogud` serves precompressed JavaScript and CSS with long-lived caching for hashed assets. Use `make build LDFLAGS=` for debug symbols. Reduced work in session listing, history replies, file completion, TUI rendering and long tool previews. Large edits no longer overflow the browser's call stack.

## v0.3.0 (2026-12-27)

[English](#v030-english)

**从 v0.2.1 升级前（不兼容变更）**

1. [停止写入](docs/configuration.md#停写备份与恢复)。先将草稿另存到 Mogu 之外（Web 的 `views:v3` 不导入 v2 草稿），等任务结束，记下结果未明的操作 ID，停止 `mogud`，确认所有原生后端均已停止写入。
2. [离线备份](docs/configuration.md#停写备份与恢复)。同时复制整个状态目录（包括现有的 SQLite WAL/SHM 文件）和所有原生后端存储，保留文件权限。**Schema 13 重建索引，不迁移旧数据。** 启动时，`mogud` 会先将有效的 v1–v12 索引备份到 `sessions/backup-v<ver>-*.sqlite`，再重建索引。重新发现会话只读取原生历史；旧逻辑 ID、仅存于索引的名称、归档状态、模型偏好、父子关系、回执和去重记录仅留在备份中。
3. **重启前**检查 `mogud.json`。全局 `trustAll` 和 `trustedDirectories` 现在对 Codex 和 Antigravity CLI 都优先生效。若只想自动批准 Codex 的请求，请将这两项移到 `backendTrust.codex` 下。审批弹窗以**信任此会话**取代持久化的目录信任，仅在 `mogud` 重启前有效。
4. 同步升级 daemon、TUI、Web 和第三方客户端至 [RPC v11](docs/protocol.md)（`mogu.rpc.v11`）。`session.new` 不再接受 `creationId`。创建失败或响应丢失时，草稿保留在原项目和工作树下。**不会自动重发。** 若 `session.submit` 后无法确认是否送达，请先用原 `operationId` 查询回执，再决定是否重试。

**主要变化**

- **侧栏导航。** TUI 和 Web 均可在侧栏切换 daemon、搜索历史、打开首页或新建会话。支持按状态或项目分组，标记已完成但未读的会话，并可逐个列表加载更多历史。
- **[Git 工作树](docs/guide.md#新会话的工作树)。** 在新会话草稿中选择或创建工作树（TUI 使用 `/worktree`，Web 使用工作树选择器）。创建立即生效，即使不发送消息也会保留。**删除会话时可选一并强制移除工作树，不检查本地改动或其他会话。** 分支仍会保留。即使工作树移除失败，会话也已删除。
- **原生后端。** 除 Pi 和 Codex 外，现支持 Antigravity CLI（`agy acp`），提供流式输出、图片、权限审批和原生表单。Antigravity CLI 不支持分叉、压缩、永久删除或 Mogu MCP `ask_question`。单题问卷作答即提交，多题问卷仍需复核确认。
- **运行中直接输入与交接。** 运行中调用 `session.submit` 须匹配当前路由和思考设置，并省略 `speed`。Codex 通过 `turn/steer` 指定轮次，Pi 使用原生 steer，agy 在同一会话中再发一次请求。Mogu 不排队。切换实例时，用 `/handoff` 生成可编辑的历史摘录，确认后手动发送。
- **Web 修复。** 遇到同名工作树时要求明确选择，避免图片消息重复显示，交接覆盖草稿时丢弃尚未处理完的图片选择。

### v0.3.0 (English)

[简体中文](#v030-2026-12-27)

**Before upgrading from v0.2.1 (breaking changes)**

1. [Stop writes](docs/configuration.md#backup-and-restore). Save drafts outside Mogu (Web `views:v3` does not import v2 drafts), let runs finish, record unresolved operation IDs, stop `mogud` and make sure all native writers are idle or stopped.
2. [Back up offline](docs/configuration.md#backup-and-restore). Copy the entire state directory, including any SQLite WAL/SHM files, and all native backend stores together, preserving permissions. **Schema 13 rebuilds rather than migrates the index.** On startup, `mogud` saves a valid v1–v12 index to `sessions/backup-v<ver>-*.sqlite` before rebuilding. Discovery reads native histories; old logical IDs, index-only names, archive flags, model preferences, parent links, receipts and deduplication records stay in the backup.
3. Review `mogud.json` **before restarting**. Global `trustAll` and `trustedDirectories` now take precedence for both Codex and Antigravity CLI. Move them under `backendTrust.codex` for Codex-only auto-approval. **Trust this session** replaces persistent directory trust in approval dialogs and lasts only until `mogud` restarts.
4. Upgrade the daemon, TUI, Web and third-party clients together to [RPC v11](docs/protocol.md#english) (`mogu.rpc.v11`). `session.new` no longer accepts `creationId`. If creation fails or the reply is lost, the draft stays with its original project and worktree. **No automatic resend.** If delivery is uncertain after `session.submit`, check the original `operationId` before retrying.

**Highlights**

- **Sidebar navigation.** Switch daemons, search history, or open Home and New session in TUI and Web. Group sessions by status or project, spot unread completions and load more history per list.
- **[Git worktrees](docs/guide.md#worktrees-for-new-sessions).** Choose or create a checkout in a new draft (TUI `/worktree` or Web). Creation is immediate, even if you never send. **Removing the worktree when deleting a session is optional and force-removes the checkout without checking for local changes or other sessions.** The branch remains. If removal fails, the session is still deleted.
- **Native backends.** Antigravity CLI (`agy acp`) joins Pi and Codex with streaming, images, permission prompts and native forms. Antigravity CLI does not support fork, compact, permanent deletion or Mogu MCP `ask_question`. Single-question forms submit immediately; multi-question forms keep the review step.
- **Direct input and handoff.** During a run, `session.submit` must match the active route and thinking setting and omit `speed`. Codex targets the turn with `turn/steer`; Pi uses native steer and agy sends another prompt in the same session. Mogu never queues input. To switch instances, use `/handoff` to prepare an editable history excerpt and send it explicitly.
- **Web fixes.** Web asks you to choose between same-name worktrees, avoids duplicate image messages and discards pending image selections when a handoff replaces the draft.

## v0.2.1 (2026-12-22)

[English](#v021-english)

- **本补丁含不兼容的命令行变更：** 已移除 `mogud --reset-index`，请从升级脚本中删除该调用。RPC v4 和索引 schema 10 不变，v0.2.0 的有效索引不会重建。
- **旧版索引。** 升级前请[停写并备份](docs/configuration.md#停写备份与恢复)。启动时，`mogud` 会先备份使用旧版 schema 的有效 Mogu 索引，再新建空索引。重新扫描会为仍可访问的原生历史分配新的逻辑会话 ID，无法重新拼合混合会话。原逻辑会话 ID、索引元数据、操作收据和防重记录仅保留在备份中。发送结果不明时，请对照原生历史核实，切勿自动重发。
- **Pi 关闭。** 停止事件处理前，先等待正在写入的 RPC 请求返回写入结果，避免将已完成的写入误判为失败。
- **TUI。** `@file` 补全跳过不必要的路径评分，最近会话列表渲染减少内存分配。

### v0.2.1 (English)

[简体中文](#v021-2026-12-22)

- **Breaking CLI change in this patch:** `mogud --reset-index` has been removed. Remove calls to it from upgrade scripts. RPC v4 and index schema 10 are unchanged; a valid v0.2.0 index is not rebuilt.
- **Older indexes.** [Stop writes and back up](docs/configuration.md#backup-and-restore) before upgrading. At startup, `mogud` backs up a valid older-schema Mogu index before creating an empty one. Discovery assigns new logical IDs to available native histories; it cannot reassemble mixed sessions. Old IDs, index metadata, receipts and deduplication records remain only in backups. Check uncertain deliveries against native history; never resend automatically.
- **Pi shutdown.** Let an in-flight RPC write report its result before stopping the event pump, so a completed write is not mistaken for a failed one.
- **TUI.** Skip unnecessary path scoring in `@file` completion and reduce allocations when rendering recent sessions.

## v0.2.0 (2026-12-22)

[English](#v020-english)

- **升级前先停写。** 等待任务结束，记下未结算的操作 ID，停止 mogud 并确认所有写者已退出。[备份](docs/configuration.md#停写备份与恢复)**整个 Mogu 状态目录**，包括 `sessions/index.sqlite` 及可能存在的 WAL 和 SHM 文件。另行备份**每个后端的原生目录及全部历史**。
- **会话索引与回滚。** 仅支持 schema 10。版本不符时，mogud 先备份可读索引，只重建可识别且确认无数据的空库，否则拒绝启动。不要删除索引。回滚时在独立目录恢复升级前的完整备份，配套使用对应版本和原生历史。核对会话 ID、历史和回执后再恢复写入。
- **可选的离线重置。** 若因可识别的非空旧版索引而拒绝启动，先对照原生历史核对未结算回执，结果不明时切勿自动重发。保持停写，对同一状态目录运行 `mogud --reset-index`。仅在接受丢失逻辑会话 ID、仅存于索引的名称、归档状态、所选模型与思考级别、父子关系和未结算回执后，输入 `RESET` 确认。命令先保存一致备份，再创建空索引，不导入任何数据。重启 mogud 后从原生历史重新发现会话。
- **不兼容升级：[RPC v4](docs/protocol.md)。** 升级并重启 mogud，同步升级所有 TUI、Web 和第三方客户端，重新构建并加载 Web 静态资源。连接 `/ws` 时，私有 Unix socket 使用 `mogu.rpc.v4`，TCP 须按顺序提供 `mogu.noise.v1, mogu.rpc.v4`。认证（v2）、Noise 和配对不变。无旧版回退，不做数据迁移。移除通过标题识别的问卷交互。档位通知不再用 `codex.` 前缀，改用 `tier.settings-saved`、`tier.settings-invalid-level` 和 `tier.settings-error`。将 `not_primary_pi`、`no_pi_history` 判断改为 `not_primary_store`、`no_history_store`。TUI 设置中的旧主题名 `pi`、`claude`、`codex` 分别换成 `gradient-classic`、`gradient-clay`、`gradient-mint`。
- **客户端要求。** 使用路由提交和分页历史。按当前会话的操作授权和路由速度档位显示功能，不按提供方名称或路径猜测。用按实例区分的速度偏好和 `SessionMeta.speed` 替代 `fast.*` 与 `SessionMeta.fast`。移除旧能力开关、直接发送及切换模型或思考级别的方法和插件文本回退。请停用旧额度插件并重新选择侧栏偏好。
- **本地状态。** 不再支持旧混合历史，也不再迁移旧位置的配对设备、热力图起始日期和旧额度过滤设置。受影响的设备需重新配对，请重新选择过滤条件。
- **更新 mogud 启动脚本和服务单元。** 将 `--pi PATH` 换成 `--backend-bin ID=PATH`，`--agent-dir DIR` 换成 `--backend-root ID=DIR`（绝对路径）。去掉 `--`，为每个目标 Pi 实例逐个用 `--backend-arg ID=VALUE` 传递原先跟在后面的参数。ID 为已启用的实例 ID（默认 `pi`）。`PI_BIN` 必须是 `PATH` 中的可执行文件名或可信的绝对路径。mogud 拒绝 `PI_BIN=./bin/pi` 这样的相对路径。
- mogud 启动时不再在状态目录中创建 `AGENTS.md`，已有文件保持不变。
- **问卷。** Pi 和原生 Codex App Server 会话可通过 MCP 工具 `ask_question` 在 TUI 和 Web 中提问。若 Codex 要求审批，允许本次调用不会提交答案。原生 `request_user_input` 保持不变。
- **后端工具。** 在 TUI 或 Web 设置中按实例停用或重新启用工具。更改从该实例下次启动会话进程时生效，不影响运行中的进程。
- **空闲写者。** 回收与订阅无关。默认前台持续空闲满 2 小时后，mogud 再次确认可安全释放才回收。空闲写者超过 20 个时，按空闲时间从长到短检查，只回收已空闲至少 1 小时的写者。后端不可见的独立后台任务仍可能被中断。
- **会话视图。** TUI 和 Web 按会话保留滚动位置和自动跟随状态。移动版 Web 在会话标题旁显示项目名，窄屏下优先截短过长的 Git 分支名，为两者留出空间。
- **减少重复工作。** 首页回执采样使用固定大小的缓冲区，搜索只为返回的行生成 `deleteAll` 确认值。TUI 不再重建已排序的扁平最近会话列表，Web 在恢复会话列表中移动光标时复用行操作。
- **会话摘要。** TUI 和 Web 可按会话固定或隐藏摘要、单独折叠各区块。草稿可预览插件占位内容，不会因此启动会话。`updatePlan` 和 `worker` 示例提供摘要，移除 `review.lua` 示例。
- **Pi 会话。** 升级后重启 mogud。首个 Pi 实例与其他实例统一由控制器执行，无需迁移原生历史。客户端请移除对已无来源的 `shutting_down` 错误和模型私有字段 `baseUrl` 的引用。
- **删除和审批权限。** 删除前须先单独确认停止忙碌写者，不能再按文件强删。归档不撤销仍有效的审批，须保持订阅并使用本次对话框的一次性 ID 和绑定代次作答。归档后仍可在核实 Pi 写者空闲后安全停机改名或删除。
- **[Todo](docs/plugins.md#共享待办-todo)** 支持连续录入：单独输入 `/todo` 或添加成功后，输入框自动预填 `/todo `。清单保留完成数，不再单独显示进度条。
- **[Lua 插件](docs/plugins.md)不兼容升级。** 先备份本地脚本、停用未迁移的插件，升级并重启 mogud，再更新 TUI 和 Web。将定制合入配套示例：返回元数据和 `onLoad` / `onUnload`，不再使用 `setup` / `teardown`；卡片返回块数组，仪表改用 `meter` 块，只读视图用 `ctx:open`。移除旧计划占位、后端和账号订阅。将 `mogu.tools.view` 拆成卡片、用量和记录的[独立声明](docs/tool-views.md)。Worker 先打开任务，用户明确点击后才读取完整记录。
- **[套餐额度](docs/configuration.md#套餐额度与账号)已内置。** 新安装默认关闭，无需安装 `quota.lua`。在 TUI 的 `/setting quota`（`Ctrl+S` → 额度）或 Web 的「设置 → 套餐额度」为整个 daemon 启用额度并选择来源。侧栏底栏和首页保留原有额度详情，首页卡片显隐仍由各客户端决定。第三方通过 `usage.plans` 直接订阅不受上述设置影响，但仍受 `--no-plan-usage` 限制。Lua 移除 `mogu.usage` 和 `mogu.sidebar.footer`。
- **插件 HTTP 可经代理发出。** 插件请求（`mogu.http.post`，包括 Telegram 通知）默认仍直接连接并忽略环境代理变量。需要经你信任的代理发出时，在 `mogud.json` 中设置 [`pluginHttpProxy`](docs/configuration.md#服务端配置mogudjson) 并重启。此时由代理解析并连接目的地，mogud 不再核对实际连接的是否为公网地址，主机名须为 ASCII，其他请求规则不变。无论是否使用代理，以数字结尾却不是点分 IPv4 地址的主机（如 `127.1`）现在在请求入队时即被拒绝。见[通知排障](docs/notifications.md#排障)。回退到旧版 mogud 前请先移除此键，旧版遇到未知键会拒绝启动。
- **单个会话变慢不再拖住同一客户端的其他会话。** 某个会话的 Pi 退出缓慢，或会话索引读取缓慢、正忙于写入时，同一连接上发给其他会话的请求不必等待即可应答。发给该会话本身的请求保持顺序，随后应答；等待的请求超过 32 个时，daemon 返回 `unavailable/binding_closing` 或 `busy`（见 [`session.close`](docs/protocol.md#6-离开)）。请求所需的索引写入仍可能让该会话自身等待。
- **重新打开会话索引。** 取消写入或会话列表的分页请求后，mogud 会等待事务回滚完成。此前，停机后立即重新打开索引可能因回滚尚未结束而失败。
- **会话索引改用预写日志。** mogud 运行期间和崩溃之后，`sessions/index.sqlite` 旁会有 `index.sqlite-wal` 与 `index.sqlite-shm`，它们是索引的一部分。每次改动仍在落盘后才确认。[备份与恢复](docs/configuration.md#停写备份与恢复)仍是在 mogud 停止后复制整个状态目录。

### v0.2.0 (English)

[简体中文](#v020-2026-12-22)

- **Before upgrading, stop all writes.** Let active work finish, record unresolved operation IDs, stop mogud and confirm all writers have exited. [Back up](docs/configuration.md#backup-and-restore) the **entire Mogu state directory**, including `sessions/index.sqlite` and any WAL and SHM files. Separately back up **every native backend directory and its history**.
- **Session index and rollback.** Only schema 10 is supported. On a mismatch mogud backs up a readable index and rebuilds only a recognized, provably empty index. Otherwise it refuses to start. Do not delete the index. To roll back, restore the complete pre-upgrade backup separately with the matching release and native histories. Verify session IDs, history and receipts before resuming writes.
- **Optional offline reset.** If mogud refuses a recognized, nonempty older index, check unsettled receipts against native history first. Never automatically resend uncertain input. With all writers stopped, run `mogud --reset-index` against the same state directory. Type `RESET` only if you accept losing logical session IDs, index-only names, archive status, model and thinking level selections, parent-child links and unsettled receipts. The command saves a consistent backup, then creates an empty index. It imports nothing. Restart mogud to rediscover native histories.
- **Breaking change: [RPC v4](docs/protocol.md#english).** Upgrade and restart mogud and update all TUI, Web and third-party clients together. Rebuild and reload static Web assets. For `/ws`, offer `mogu.rpc.v4` on a private Unix socket, or `mogu.noise.v1, mogu.rpc.v4` in that order over TCP. Authentication (v2), Noise and pairing are unchanged. There is no fallback or data migration. The title-based questionnaire flow has been removed. Tier notices now use `tier.settings-saved`, `tier.settings-invalid-level` and `tier.settings-error` instead of the `codex.` prefix. Update checks for `not_primary_pi` and `no_pi_history` to `not_primary_store` and `no_history_store`. In TUI settings, replace old theme names `pi`, `claude` and `codex` with `gradient-classic`, `gradient-clay` and `gradient-mint`, respectively.
- **Client requirements.** Use routed submissions and paged history. Use the current session’s action grants and route speeds, not provider names or paths. Replace `fast.*` and `SessionMeta.fast` with per-instance speed preferences and `SessionMeta.speed`. Old feature flags, direct prompt/model/effort methods and plugin text fallbacks are gone. Disable old quota plugins and reselect sidebar preferences.
- **Local state.** Old mixed histories and migrations for the previous paired-device location, heatmap start date and quota filters are gone. Re-pair affected devices and reselect filters.
- **Update mogud startup scripts and service units.** Replace `--pi PATH` with `--backend-bin ID=PATH`, `--agent-dir DIR` with `--backend-root ID=DIR` (absolute path), and `--` plus trailing Pi arguments with one `--backend-arg ID=VALUE` per argument for each intended instance. Use the enabled instance ID (`pi` by default). Use an executable name on `PATH` or a trusted absolute path for `PI_BIN`. mogud rejects relative paths such as `PI_BIN=./bin/pi`.
- mogud no longer creates `AGENTS.md` in the state directory on startup. Existing files are left untouched.
- **Questionnaires.** Pi and native Codex App Server sessions can use the MCP tool `ask_question` in the TUI and Web. If Codex asks for approval, allowing that call does not submit answers. Native `request_user_input` is unchanged.
- **Backend tools.** Disable or re-enable tools per instance in TUI or Web settings. Changes apply to the next session process, not a running one.
- **Idle writers.** Regardless of subscriptions, mogud rechecks that release is safe after two hours of foreground inactivity by default. With more than 20 idle writers, it checks the oldest first after at least one idle hour. Detached jobs invisible to the backend may be interrupted.
- **Session views.** The TUI and Web keep scroll position and auto-follow separate for each session. Mobile Web shows the project beside the session title and shortens long Git branch names to keep both visible on narrow screens.
- **Less repeated work.** Dashboard receipt sampling uses a bounded buffer. Search computes `deleteAll` confirmations only for returned rows. The TUI skips rebuilding already ordered flat recents, and Web reuses row actions as you move through the resume list.
- **Session summaries.** In the TUI and Web, pin or hide the summary and fold individual sections. Drafts preview plugin placeholders without opening a session. The `updatePlan` and `worker` examples provide summaries; the `review.lua` example has been removed.
- **Pi sessions.** Restart mogud after upgrading. The first Pi instance now uses the same controller as every other instance. Existing native histories need no migration. Client authors: remove references to the unused `shutting_down` error and the private model field `baseUrl`.
- **Deletion and approval permissions.** Stop a busy writer separately before deleting its history. A file delete can no longer force a stop. Stay subscribed and use the current dialog’s one-time ID and binding epoch to answer an approval, even after archiving. A verified idle Pi writer can be stopped to rename or delete archived history.
- **[Todo](docs/plugins.md#shared-todo-list)** pre-fills `/todo ` after a bare command or a successful addition so you can enter the next task right away. Checklist counts replace the separate progress bar.
- **Breaking change for [Lua plugins](docs/plugins.md#english).** Back up local scripts, disable unmigrated plugins, upgrade and restart mogud, then update the TUI and Web clients. Merge your changes into the matching examples: return metadata and `onLoad` / `onUnload` instead of `setup` / `teardown`, render cards as blocks (including `meter`), and use `ctx:open` for read-only views. The old plan placement, backend and account subscriptions are gone. Replace `mogu.tools.view` with [separate declarations](docs/tool-views.md#english) for cards, usage and recordings. Worker opens a task first and reads the full recording only on request.
- **[Plan quota](docs/configuration.md#plan-usage-and-accounts) is built in.** New installations start with quota off. No `quota.lua` is needed. Enable quota and choose sources for the daemon in the TUI (`/setting quota`, `Ctrl+S` → **Quota**) or Web (**Settings → Plan quota**). The sidebar footer and Dashboard keep their quota details; hiding the card remains local. Direct `usage.plans` subscriptions bypass these settings, but not `--no-plan-usage`. Lua no longer exposes `mogu.usage` or `mogu.sidebar.footer`.
- **Plugin HTTP through a proxy.** Plugin requests (`mogu.http.post`, including Telegram notifications) still connect directly and ignore environment proxy variables by default. To send them through a proxy you trust, set [`pluginHttpProxy`](docs/configuration.md#mogudjson) in `mogud.json` and restart. The proxy then resolves and connects to each destination, so mogud no longer checks that the connected address is public, and host names must be ASCII; the other request rules are unchanged. With or without a proxy, a host that ends in a number without being a dotted IPv4 address, such as `127.1`, is now refused when the request is queued. See [notification troubleshooting](docs/notifications.md#troubleshooting). Remove the key before rolling back to an older mogud, which refuses to start on unknown keys.
- **One slow session no longer holds a client's other sessions.** While a session's Pi is slow to exit, or the session index is slow to read or busy with a write, requests for other sessions on the same connection are answered without waiting. Requests for the slow session itself keep their order and are answered afterwards; beyond 32 waiting requests the daemon answers `unavailable/binding_closing` or `busy` (see [`session.close`](docs/protocol.md#6-leave)). A write to the index that a request needs can still delay that session.
- **Reopening the session index.** When a write or a request for a page of sessions is cancelled, mogud waits for the transaction to roll back. Previously, reopening the index immediately after shutdown could fail while that cleanup was still running.
- **Session index uses a write-ahead log.** While mogud runs, and after a crash, `sessions/index.sqlite` has `index.sqlite-wal` and `index.sqlite-shm` beside it; they belong to the index. Every change is still synced to disk before it is confirmed. [Back up and restore](docs/configuration.md#backup-and-restore) the whole state directory with mogud stopped, as before.

## v0.1.4 (2026-12-18)

[English](#v014-english)

- **Pi Worker 改为插件。** 批次卡片、只读任务记录和任务用量改由 [worker.lua](examples/plugins/worker.lua) 1.0.4 提供，不再内置。请先升级并重启 mogud，再把插件复制到 `<state-dir>/plugins/worker.lua`，在 `/setting plugins` 中启用 **Worker**（见 [Pi Worker 示例](docs/tool-views.md#启用-pi-worker)）。未安装时，Pi Worker 调用显示为通用工具卡片。Codex 原生协作卡片无需该插件，仍照常显示。
- **工具视图。** 插件可用 [`mogu.tools.view`](docs/tool-views.md) 为工具声明卡片、详情、只读子会话记录和用量，TUI 与 Web 共用。新增 `review.lua` 示例，显示 `review` 工具的目标、结论和发现。在 `plugins/config.json` 中对应的插件 ID 下设置 `"toolViews": false` 可关闭单个插件的工具视图。
- **移除计划面板。** 官方客户端不再显示会话计划，`examples/plugins/plan.lua` 已删除。如不再需要，请关闭并删除旧的 `plan` 和 `planTodos` 副本。`ask_question` 的历史记录改用通用卡片和详情，问答流程不变。
- **大条目。** 大型工具条目（如运行中的 Worker 批次）等待加载时，TUI 显示随占位下发的紧凑卡片，而非旧卡片。
- **长会话与队列。** 长时间运行的 Codex 会话实时预览持续更新，Web 在断档或重置后会重新订阅。派发失败时队列保持原有顺序，结果不确定的回执在重连和交接后可恢复。
- **Web。** 草稿和附件在切换页面和恢复连接时互不串扰。移除「下一轮」按钮，改用 Alt+Enter。顶栏不再显示为零的 Git 行数。图片、问答、输入法输入和滚动位置更加稳定。
- **`/context` 支持 Pi 与 Codex。** 重启本版 mogud 后启用配套的 `context.lua` 0.4.0，即可在 TUI 和 Web 查看运行中或未运行的会话，无需 Pi 扩展，也无需 Pi 在运行；仅 `/reload` 不会更新 mogud。较新的 Pi 会话有记录时，面板按类别估算最后记录的上下文，并列出已记录的工具定义及过滤后的说明；否则（如 Codex 或旧版 Pi）回退为历史与工具块估算。估算不完整时会有提示，缺失的读数不会显示为零。
- **插件。** 命令可用 `{ snapshot = "session" }` 显式请求[会话统计](docs/plugins.md#命令面板与快照)，经 `ctx.data` 获得计数、估算 token 和清洗后的标签，不含消息正文。`{ snapshot = "context" }` 另附可选的已记录估算和经过过滤、仍不可信的工具说明。`{ snapshot = true }` 保持原样；示例 Pi 扩展（`examples/pi/context.ts`）已移除。协议 v1 不变。

### v0.1.4 (English)

[简体中文](#v014-2026-12-18)

- **Pi Worker moves to a plugin.** Batch cards, read-only task recordings and task usage now come from [worker.lua](examples/plugins/worker.lua) 1.0.4 instead of being built in. Restart the updated mogud first, then copy the plugin to `<state-dir>/plugins/worker.lua` and enable **Worker** in `/setting plugins` (see the [Pi Worker example](docs/tool-views.md#pi-worker-setup)). Without it, Pi Worker calls show as generic tool cards. Native Codex collaboration cards still work without the plugin.
- **Tool views.** Plugins can declare cards, details, read-only subsession recordings and usage for a tool with [`mogu.tools.view`](docs/tool-views.md#english); the TUI and Web share them. The new `review.lua` example shows a `review` tool's target, verdict and findings. Set `"toolViews": false` under the plugin's ID in `plugins/config.json` to turn off its views.
- **Plan panel removed.** Official clients no longer show a session plan, and `examples/plugins/plan.lua` is gone. Turn off and remove old `plan` and `planTodos` copies if you no longer need them. `ask_question` history uses the generic card and details; the questionnaire itself works as before.
- **Large items.** While a large tool item, such as a running Worker batch, waits to load, the TUI shows the compact card sent with it instead of an older card.
- **Long sessions and queues.** Long Codex sessions keep their live preview updating, and the Web resubscribes after gaps or resets. Queued inputs keep their order when dispatch fails, and uncertain receipts recover after reconnects and handoffs.
- **Web.** Drafts and attachments stay separate across pages and recovery. The next-turn button is removed; use Alt+Enter. The header hides zero Git line counts. Images, questionnaires, IME input and scroll position are more reliable.
- **`/context` for Pi and Codex.** Restart this mogud, then enable the matching `context.lua` 0.4.0 to inspect live or cold sessions in the TUI and Web. No Pi extension or running Pi is required; `/reload` alone does not update mogud. When newer Pi sessions record it, the panel estimates the last recorded context by category and lists recorded tool definitions with filtered descriptions. Otherwise, as with Codex or older Pi, it falls back to history and tool block estimates. It flags incomplete estimates and distinguishes missing usage from zero.
- **Plugins.** Commands can opt in with `{ snapshot = "session" }` to receive [session statistics](docs/plugins.md#command-panels-and-snapshots) as `ctx.data`: counts, estimated tokens and sanitized labels, never message text. `{ snapshot = "context" }` adds optional recorded estimates and filtered, untrusted tool descriptions. `{ snapshot = true }` works as before; the example Pi extension (`examples/pi/context.ts`) has been removed. Protocol v1 is unchanged.

## v0.1.3 (2026-12-16)

[English](#v013-english)

- **Web 侧栏。** 在「设置 → 侧栏」中拖动模块和分隔线，调整顺序与上下分组。浏览器会记住布局和折叠状态。最近会话可独立滚动，不必全部加载就能收起到五条。手机端长按条目可打开更多操作。
- **会话界面。** 点击会话标题打开菜单，右上角显示上下文用量，电脑端另显示 Git 变更。输入框向上展开，显示完整模型名和思考档位，可在「设置 → 外观」选择回车发送或换行。运行统计在计划下方独立显示。Web 和 TUI 统一使用可展开的简洁计划标题。
- **上下文与插件面板。** 点击上下文用量即可查看当前会话。安装并启用可选的 Context 插件和 Pi 扩展后，可在只读面板中查看用量、工具、技能和消息，支持本地搜索。没有快照时，Web 仍显示 token 用量。
- **Web 预览。** 点击助手回复中指向会话工作目录内图片或 HTML 文件的链接，即可原地预览。加载时骨架屏保持弹窗大小稳定，HTML 不能运行脚本或加载外部资源。
- **插件。** TUI 和 Web 的插件面板和卡片支持文字样式。[Todo 示例](https://github.com/yaocccc/mogu/blob/v0.1.3/examples/plugins/todo.lua)在 Web 侧栏淡化已完成任务，在首页为其添加删除线，`quota.lua` 示例在首页和侧栏底栏分别显示额度详情。已安装的示例脚本需手动更新。
- **插件指南。** 新状态目录中的 `AGENTS.md` 改为简明参考，附完整插件指南链接。已有文件不会被覆盖。

### v0.1.3 (English)

[简体中文](#v013-2026-12-16)

- **Web sidebar.** Reorder sections and choose top or bottom placement in Settings → Sidebar. The browser remembers the layout and folded groups. Recent sessions scroll independently and can return to five rows before the last page. Long-press a row on phones for additional actions.
- **Conversations.** The session title opens the menu. The header shows context usage and, on desktop, Git changes. The composer expands upward, shows the full model and thinking level, and offers an Enter key preference in Settings → Appearance. Run statistics sit below the plan. Web and TUI use a compact, expandable plan heading.
- **Context and plugin panels.** Click context usage to inspect the session. With the optional Context plugin and Pi extension, inspect usage, tools, skills and messages in a searchable, read-only panel. Without a snapshot, Web still shows token counts.
- **Web previews.** Click an image or HTML file in an assistant reply to preview it in place. Files must be inside the session’s working directory. The dialog holds its size while loading, and HTML cannot run scripts or fetch external resources.
- **Plugins.** The TUI and Web render styled text in plugin panels and cards. The [Todo example](https://github.com/yaocccc/mogu/blob/v0.1.3/examples/plugins/todo.lua) dims completed tasks in the Web sidebar and strikes them through on the Dashboard, and the `quota.lua` example shows separate details on the Dashboard and in the sidebar footer. Update installed scripts manually to use these changes.
- **Plugin guide.** New state directories include a short `AGENTS.md` with links to the full plugin guide. Existing files are left untouched.

## v0.1.2 (2026-12-16)

[English](#v012-english)

**升级前**，请在旧插件仍运行时，先另存仅保存在内存中的任务和笔记，并[一起备份 Mogu 状态和原生历史](docs/configuration.md#停写备份与恢复)。建议同步更新 mogud、TUI 和 Web。Mogu 不会自动替换已安装的 Lua 脚本或迁移插件数据。详见[插件迁移说明](docs/plugins.md#共享待办-todo)。

- **插件管理。** 在 `/setting plugins` 中核对运行版本和文件版本，查看源码与配置变化，单独重载已启用的插件。替换失败时旧版继续运行。`mogud doctor` 支持离线检查，不执行插件代码。
- **Todo。** [示例插件](https://github.com/yaocccc/mogu/blob/v0.1.2/examples/plugins/todo.lua)在同一台 daemon 的会话间共享持久化清单。用 `/todo` 添加任务，点击任务即可原地勾选或恢复，点击行尾叉号删除单项。`/todo_clear done` 清理已完成项，`/todo_clear` 清空全部。
- **首页和侧栏。** 首页的插件组件可独立排序和隐藏。每个客户端可分别设置 Todo 在首页和侧栏的显隐，首页卡片显示已完成数和总数。Plan 和 Quota 示例的 ID 分别由 `planTodos`、`planUsage` 改为 `plan`、`quota`。
- **多机关注。** TUI 支持[启动时关注指定主机](docs/configuration.md#启动时关注)。主机列表显示运行中和待答数量。从「活跃」中打开标有 `?` 的会话即可答复，当前工作区保持不变。
- **Codex。** 两端都支持逐文件展示 `fileChange` 的变更、移动路径和执行结果，可查看完整差异或已拒绝的补丁。未知历史条目逐条保留，显示所在位置和可安全展示的类型名。
- **导航。** 两端的模型面板会记住后端分组。空格应用并保留面板，回车应用并关闭。左右键在模型列表中切换分组，在 Thinking 或 Fastmode 行调整对应设置。历史分页等标题就绪后再显示并保留选择。TUI 最近会话浮窗的归档、删除按钮保持对齐。
- **开发测试。** 测试成功后自动清理沙箱，失败时保留诊断文件。设置 `MOGU_KEEP_E2E=1` 可保留沙箱以供检查。
- **兼容性。** 协议仍为 v1。卡片交互和单插件重载均为可选能力。解析 `mogu --version` 或 `mogud --version` 的脚本需兼容可选的 Git 短修订号和 `-dirty` 后缀。

### v0.1.2 (English)

[简体中文](#v012-2026-12-16)

**Before upgrading**, save any tasks or notes kept only in memory while your old plugins are still running. Back up [Mogu state and native histories](docs/configuration.md#backup-and-restore). Upgrade mogud, the TUI and Web together. Mogu leaves installed Lua scripts and their data in place. See the [plugin migration guide](docs/plugins.md#shared-todo-list).

- **Plugins.** In `/setting plugins`, compare the loaded and on-disk versions, see source and configuration changes, and reload a single enabled plugin. A failed replacement keeps the previous version running. `mogud doctor` checks enabled plugins offline without executing them.
- **Todo.** The [Todo example](https://github.com/yaocccc/mogu/blob/v0.1.2/examples/plugins/todo.lua) shares a persistent list across sessions on one daemon. Use `/todo` to add a task. Click to check or reopen it in place, use the trailing cross to delete one item, or run `/todo_clear done` to clear completed tasks. `/todo_clear` clears the entire list.
- **Dashboard and sidebar.** Move or hide each Dashboard widget independently. Choose where Todo appears on each client. Its Dashboard card shows completed and total counts. The Plan and Quota examples use the IDs `plan` and `quota` in place of `planTodos` and `planUsage`.
- **Multiple hosts.** The TUI can [follow selected daemons at startup](docs/configuration.md#follow-on-startup). The daemon menu shows running and waiting counts. Open a conversation marked `?` in Active to answer a request without switching workspaces.
- **Codex.** Both clients show per-file changes, moves and outcomes for `fileChange`. Inspect the full diff or review a declined patch. Unknown history items remain visible with their position and a safe type name when available.
- **Navigation.** Both model pickers remember the backend group. Space applies a model and keeps the panel open. Enter applies and closes. Left and Right switch groups on the model list and adjust the focused Thinking or Fastmode setting. History pages wait for titles and preserve selection. Archive and Delete stay aligned in TUI tooltips.
- **Development.** Test sandboxes are cleaned up on success and keep diagnostics on failure. Set `MOGU_KEEP_E2E=1` to retain a sandbox for inspection.
- **Compatibility.** Protocol v1 is unchanged. Card actions and single-plugin reload are optional capabilities. Scripts parsing `mogu --version` or `mogud --version` should allow a short Git revision and an optional `-dirty` suffix.

## v0.1.1 (2026-12-15)

[English](#v011-english)

**升级前**请停写并[一起备份状态目录和原生历史](docs/configuration.md#停写备份与恢复)。daemon 会检查受支持的旧索引，先保存一致的索引备份，再升级到 schema 9。回退时请保留原索引，用兼容的 daemon 恢复同一时间点的完整停机备份。协议仍为 v1。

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

参阅[源码发布检查单](CONTRIBUTING.md#源码发布检查单)和[故障恢复与维护](docs/configuration.md#故障恢复)。

### v0.1.1 (English)

[简体中文](#v011-2026-12-15)

**Before upgrading**, stop writes and [back up the state directory and native histories together](docs/configuration.md#backup-and-restore). The daemon checks supported older indexes and saves a consistent index backup before migrating to schema 9. For rollback, restore a matching stopped backup with a compatible daemon. Keep the original index. Protocol v1 is unchanged.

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

See the [release checklist](CONTRIBUTING.md#source-release-checklist) and [maintenance guide](docs/configuration.md#recovery).
