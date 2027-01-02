# Mogu 使用指南 / User guide

## 简体中文

[English](#english) · [首页](../README.md) · [配置](configuration.md) · [Web 与手机](../web/README.md#简体中文)

[首次启动](../README.md#安装与运行)后，用 `/help` 查当前命令和[快捷键](#快捷键)。下文以终端为例，多数命令也适用于 Web。

### 斜杠命令

| 任务 | 命令 |
| --- | --- |
| 新任务 | `/new` 开草稿 → `/project` 选目录 → [`/model` 选模型](#模型面板) → [发送](#发送消息) |
| 继续或改名 | [`/resume` 搜历史](#侧栏) · `/name 名称` 改别名 |
| 离开或中止 | `/quit` 或关网页只退出客户端；服务保持运行。`/abort` 才中止任务 |
| 换方案 | [`/fork` 分叉](#从此轮分叉) · [`/handoff` 换后端](#交接到其他后端) · [`/worktree` 换工作树](#新会话的工作树) |
| 查进度 | `/summary` 看[子任务](#子会话)和插件摘要 |
| 压缩上下文 | 会话进程已启动且空闲时用 `/compact`。Pi 可加说明，Codex 不带参数，Antigravity CLI 不支持 |
| 整理历史 | [`/archive` 隐藏，`/delete` 永久删除](#归档和删除) |
| 设置 | [`/setting [分组]`](#客户端设置) · [`/reload` 重载插件和部分配置](configuration.md#服务端配置mogudjson) |

行首输入 `/` 补全。支持预览的后端（如 Pi）会在草稿中加载项目扩展、显示命令，不创建会话。重名按内置、[插件](plugins.md)、后端排序；用 `/<id>.<cmd>` 或 `/plugin:<id>.<cmd>` 指定插件。未知命令可能当作消息发送。

### 启动与连接

终端客户端不会启动服务。在[下载目录](../README.md#安装与运行)运行：

```sh
bin/mogu                        # 打开终端
bin/mogu --cwd /home/me/project # 指定服务主机上的目录
bin/mogu -c                     # 继续当前目录最近的会话
```

- **核对对话主机。** 首次默认本机，之后可能恢复上次连接。左上角可切工作区或[配对](configuration.md#配对与远程访问)。打开[关注主机](configuration.md#启动时关注)的会话不切工作区，主机可能与左上角不同。
- **选项目。** 项目是共享目录快捷方式，各端独立选择。点项目旁的 `+` 开草稿，也可不选项目。切项目保留输入，选中新项目的主工作树。
- **留意草稿。** 每端每台主机一份临时草稿，首次发送才创建会话。刷新或退出会丢失草稿。可多端接续，别用另一 `mogud` 或原生 CLI 同时写入。

### 侧栏

`Ctrl+R` 跨页搜标题、首条消息、目录或 ID。输入框默认搜当前项目，侧栏搜全部。用 `Tab` 切到全部项目、已归档或指定后端，找不到时再核对主机。

- **状态：** 左图标表示后端。`●` 待答，转圈运行中，`✓` 已完成未读。每组先列 5 条空闲历史，另列当前、活跃、待答和未读项。按最近确认送达的用户消息排序，打开历史不置顶。
- **分组：** 点分组按钮或聚焦标题按 `g`。工作树按归属分组，无记录时只匹配相同目录。悬停项目名看路径。
- **键盘：** 给 `mogu.sidebar.focus` [绑定按键](configuration.md#终端配置tuijson)。`n` 在「项目」标题加目录，在项目行开草稿；`→` 或 `m` 管理项目。分页行用 `→` 加载、`←` 收起。

### 发送消息

运行中可追加要求，不能同时换模型、思考档位或速度。不支持追加时拒绝、不排队；Antigravity CLI 另发请求，不保证加入当前轮。

**断线或超时不要直接重发。恢复输入不代表没送达。**

| 状态 | 下一步 |
| --- | --- |
| 正在发送 | 等待接收。接收不等于完成 |
| 明确未送达 | 原客户端有副本时恢复文字、图片和交接草稿。修正后再发 |
| 送达不明 | 可能恢复输入，不自动重发。`Alt+R` 只查本会话未决回执，查不到仍需核对原历史 |
| 已接收，结果不明 | 不恢复输入。[核对原操作和历史](configuration.md#故障恢复) |

恢复会**覆盖同一输入框的新内容**，重复回执不再覆盖。新建失败或断线后按原项目和工作树找草稿。Web 另查「未发送草稿」；未决文字可能存入本地存储，图片只在内存中，刷新即丢。

#### 文件和图片

- `@` 搜服务主机上的项目文件，`Tab` 补全。粘路径不会上传。终端默认本机打开，找不到则复制路径；Web 可[预览服务端文件](../web/README.md#预览助手回复中的文件)。
- `Ctrl+V` 粘图，删 `[imageN]` 移除。终端消息含图须小于 16 MiB；[Web 限制不同](../web/README.md#会话与交互)。
- 拖选即复制，按住 `Shift` 用终端原生选区。折叠代码块也可复制全文。

#### 工具结果与视图

点工具组展开，「更早的调用」看旧记录，「查看 ↗」看详情。`F7` 选择[工具视图](tool-views.md)链接，`Enter` 打开，`Esc` 返回，不会重跑工具。

Codex 失败或被拒的卡片也可能显示补丁，**仅完成的调用表示已应用**。截断时等本轮结束再查[完整历史](protocol.md#原生-codex-文件变更与未知条目)。

#### 问卷与对话框

- `Tab` 暂缓，`F6` 或点问题继续。多端以首次提交为准。
- 单题答完即提交。多题用 `←`/`→` 切题，`Space` 勾选，`Enter` 保存本题，在总结页提交。取消丢弃整组。Mogu 支持自由输入，原生表单可能限选。
- **工具批准不代答。** Codex 可能先请求一次性批准 `ask_question`；[会话信任](configuration.md#审批与信任)不代批。

### 换一种方式继续任务

#### 模型面板

`/model` 中用 `Tab` 换后端组，`↑`/`↓` 选模型，`Enter` 应用并关闭。`Space` 只应用，`Esc` 不撤销。新草稿可选任一实例，已有会话只在原实例换模型，下一轮生效。

- Web 用图标区分后端（悬停看全名），终端用 `short`，缺失时显示后端名或实例 ID。两端按主机分别记住手选模型。不可用时草稿预选首个可用模型，不改偏好。[排障](configuration.md#故障速查)
- 用 `←`/`→` 调整支持的 `Thinking` 和 `Fastmode`，按实例、提供方、模型记忆。思考默认依次尝试 `high`、`medium`、`xhigh`，否则不指定。Codex `normal` 用标准速度，`auto` 沿用线程设置。

#### 从此轮分叉

`/fork` 或悬停自己的消息，**选中轮次立即创建独立会话**，原任务和草稿不变。断线先查历史。Pi 空闲时可从末条消息复制当前分支，较早轮次须有完整回复和工具结果。Codex 从完成轮次末尾分叉，含追加输入。Antigravity CLI 不支持。[分叉规则](protocol.md#7-从某一轮分叉)

#### 交接到其他后端

1. `/handoff` 选目标实例，确认覆盖已有草稿或取消。
2. 检查摘要（[默认 32 KiB](configuration.md#服务端配置mogudjson)，不含图片、推理、工具调用和结果）。[自动脱敏](protocol.md#交接摘要)可能漏掉密钥、私有代码或个人信息。
3. 核对目标后手动发送才启动新任务。两边历史独立。

#### 新会话的工作树

在 Git 工作树根目录开草稿，用 `/worktree` 切换或输入名称创建。切换保留输入，不复制历史。

- **确认即创建**，未发消息也保留。默认从 `HEAD` 建同名分支，目录为 `~/.config/mogu/worktrees/<名称>`。不复制未提交改动，不自动合并。断线查列表，发送前核对目录。
- 删除工作树保留分支。重用同名分支需确认：**覆盖会重置到所选起点（默认 `HEAD`），可能丢失独有提交**。要保留请取消并改名。其他工作树占用的分支不能覆盖。
- 创建失败后用 `git worktree list --porcelain` 查 `locked mogu: checkout incomplete`；这类工作树不在选择器中。确认创建已停止并核对分支、目录，才能 `git worktree unlock <path>` 后手动处理。

#### 子会话

[配置 `review`](configuration.md#子会话配置) 后，在新 Pi 或 Codex 会话中说：「另开一个只读 review 子会话，核对实现和测试，只报告问题。」无需全局 Skill。子会话上下文独立，默认共享目录，只能一层、不能脱离。并行改代码应划分文件或要求独立工作树。

- **进度：** `/summary` →「子任务」按首次派发时间正序排列。`Alt+↑`/`Alt+↓` 选择，`Alt+Enter` 进入，`Alt+↑` 返回父会话。待答时在父会话行按 `→`，Web 点「应答子任务」。归档后仍可从「子任务待应答」进入。
- **核验：** 成功或失败自动回报。迟到报告不唤醒已停止的父会话，服务崩溃后可能漏报。空闲不代表成功。[派发与中断](architecture.md#子会话归属)
- **复用：** 默认保留。整项工作完成且无需追问后，才考虑用 `archive_subagent` 归档已结束的直属子会话。列表仍显示运行中、待答或投递未决的归档项。再次派发前先[恢复](#归档和删除)。
- **独立工作树：** 从 `HEAD` 创建，不含未提交改动。派发失败不自动清理。首条回执为投递中、失败或不明时，`create_subagent` 附 `worktreeNotice`。投递中请等待，不重发。清理前查 `git worktree list` 和 `git branch --list 'agent-*'`。

### 归档和删除

**只想隐藏用 `/archive`**，保留历史、子会话和工作树。`/resume` →「已归档」中 `Enter` 恢复并打开，`Ctrl+R` 只恢复。

`/delete` **永久删除原生历史**。先停相关任务，核对范围：

- 删父会话包括直属子会话（含已归档）、相关原生子线程、列出的子会话独占工作树，不含普通分叉。
- 当前会话默认不删除工作树。移除会丢失**未提交改动和未跟踪文件**，保留分支。跳过共享或归属不明的目录，移除失败不恢复会话。
- Web「清空」删除**所有项目**符合条件的归档项，含筛选范围外的条目，不移除工作树。
- 结果不明先查原生历史，不重试。Antigravity CLI 可能连带删除派生会话；结果不明时禁止续写和再删。任务结束后重启 `mogud` 只解除限制，不补删也不证明成功。[删除规则](protocol.md#改名删除与隐藏)

### 客户端设置

<a id="客户端配置-tuijson"></a>

- `/setting` 中用 `Tab` / `Shift+Tab` 或点击切组，`↑` / `↓` 选项，`Enter` 打开或应用，`Esc` 返回。点当前分组或选中项返回上级，点其他项直接切换。
- 「子会话」中聚焦名称、描述即可输入。描述中 `Enter` 换行，`Ctrl+S` 移到下一项。切换保留草稿，只有「保存」才写入。
- 外观和按键只改本机 [`tui.json`](configuration.md#终端配置tuijson) 或当前浏览器。[共享设置](configuration.md#改哪里何时生效)和 `/reload` 作用于**当前对话主机**，保存前核对主机名。

### 快捷键

| 终端操作 | 默认按键 |
| --- | --- |
| 发送 / 换行 | `Enter` / `Ctrl+J` 或 `Shift+Enter` |
| 补全 / 回看已发消息 / 本机编辑器 | `Tab` / 空输入框按 `↑` / `Ctrl+G` |
| 粘贴 / 再次复制选区 | `Ctrl+V` / `Ctrl+C` 或 `Ctrl+X` |
| 清空 / 退出 | 无选区时 `Ctrl+C` 清空，空输入框连按两次退出；输入框中 `Ctrl+D` 也可退出 |
| 中止 / 查未决回执 | `Esc`（先关浮层和补全）/ `Alt+R` |
| 新草稿 / 搜会话 / 改名 | `Ctrl+N` / `Ctrl+R` / `F2` |
| 继续答题 / 选择工具视图链接 | `F6` / `F7` |
| 切换会话 | `Ctrl+↑`、`Ctrl+↓` 或 `Ctrl+1` 至 `Ctrl+9`，跳过折叠组 |
| 模型面板 / 下一个 / 上一个 | `Ctrl+L` / `Ctrl+P` / `Ctrl+Shift+P` |
| 思考档位 / 显隐思考 | `Shift+Tab` / `Alt+H` |
| 设置 / 侧栏 / 全部工具卡片 | `Ctrl+S` / `Alt+S` / `Ctrl+O` |
| 翻页 / 开头 / 跟随最新 | `PgUp`、`PgDn` / `Ctrl+Home` / `Ctrl+End` |
| 侧栏删除（需确认） | `Delete`、`Ctrl+D` 或 `Ctrl+Backspace` |

Windows/WSL 粘贴和上一个模型可能用 `Alt+V`、`Alt+P`。粘图需 `wl-paste` 或 `xclip`，否则尝试 OSC 52 文本粘贴。SSH 或 tmux 复制失败时检查剪贴板权限和 `set -g set-clipboard on`。

## English

<a id="mogu-user-guide"></a>
[简体中文](#简体中文) · [Home](../README.en.md) · [Configuration](configuration.md#english) · [Web and mobile](../web/README.md#use)

[Start the service](../README.en.md#install-and-run), then use `/help` for available commands and [shortcuts](#key-bindings). Most terminal commands also work on the Web.

### Slash commands

| Task | Command |
| --- | --- |
| Start | `/new` → `/project` → [`/model`](#model-picker) → [send](#sending-messages) |
| Resume or rename | [`/resume` to search](#sidebar) · `/name <name>` for an alias |
| Leave or stop | `/quit` or closing the page leaves work running while the service runs. `/abort` stops the task |
| Change course | [`/fork` from a turn](#fork-from-a-turn) · [`/handoff` to another backend](#hand-off-to-another-backend) · [`/worktree` for a checkout](#worktrees-for-new-sessions) |
| Check progress | `/summary` for [subtasks](#subagents) and plugin summaries |
| Compact context | `/compact` needs a running but idle session process. Pi accepts instructions, Codex takes no arguments, Antigravity CLI doesn't support it |
| Manage history | [`/archive` to hide, `/delete` to erase](#archiving-and-deletion) |
| Settings | [`/setting [group]`](#client-settings) · [`/reload` for plugins and selected settings](configuration.md#mogudjson) |

Type `/` at the start of a line for completions. Backends with previews (e.g. Pi) load project extensions and show commands in drafts without creating a session. Built-ins take precedence over [plugins](plugins.md#english), then backend commands. Target a plugin with `/<id>.<cmd>` or `/plugin:<id>.<cmd>`. Unknown commands may be sent as messages.

<a id="first-run-recap"></a>

### Starting and connecting

The client doesn't start the service. Run from the [download directory](../README.en.md#install-and-run):

```sh
bin/mogu                        # Open the terminal
bin/mogu --cwd /home/me/project # Directory on the service host
bin/mogu -c                     # Resume the latest session here
```

- **Check the chat host.** The first connection defaults to local; later ones may restore the last host. Switch workspaces or [pair](configuration.md#pairing-and-remote-access) at top left. Opening a session on a [followed host](configuration.md#follow-on-startup) doesn't switch workspaces, so the chat host may differ.
- **Choose a project.** Projects are shared directory shortcuts selected per client. Click `+` for a draft, or chat without a project. Switching projects keeps input and selects the new project's main worktree.
- **Watch your draft.** Each client has one temporary draft per host. Sending creates the session; refreshing or quitting loses the draft. Share sessions across clients, not simultaneous writers such as another `mogud` or a native CLI.

### Sidebar

`Ctrl+R` searches all pages by title, first message, directory, or ID. The editor starts in the current project; the sidebar searches all. Use `Tab` for All projects, Archived, or a backend. Check the host if a session is missing.

- **Status:** The left icon identifies the backend. `●` needs a reply, a spinner means running, `✓` means finished but unread. Groups show 5 idle sessions plus current, active, pending, and unread ones. Order follows the latest confirmed user message, not when you opened history.
- **Groups:** Click the grouping control or press `g` on a heading. Worktrees group by recorded project, otherwise exact directory. Hover for the path.
- **Keyboard:** [Bind](configuration.md#tuijson) `mogu.sidebar.focus`. On Projects, `n` adds a directory; on a project, `n` starts a draft and `→` or `m` opens its menu. On a pagination row, `→` loads more and `←` collapses.

### Sending messages

During a run you can add instructions, but not change model, thinking level, or speed. Unsupported follow-ups are rejected, not queued. Antigravity CLI sends a separate request that may miss the current turn.

**Don't resend after a timeout or disconnect. Restored input doesn't prove non-delivery.**

| Status | Next step |
| --- | --- |
| Sending | Wait for acceptance. Accepted doesn't mean finished |
| Not delivered | The original client restores text, images, and handoff drafts if available. Fix the issue before resending |
| Delivery unknown | Input may return. No automatic resend. `Alt+R` checks only this session's pending receipts. Check the original history even without a match |
| Accepted, outcome unknown | No input restoration. [Check the operation and history](configuration.md#recovery) |

Restoring **overwrites new input in the same editor**, but duplicate receipts don't overwrite it again. After a failed creation or disconnect, check the original project and worktree. On the Web, also check Unsent drafts. Pending text may enter local storage; images are lost on refresh.

#### Files and images

- `@` searches project files on the service host; `Tab` completes. Pasting a path doesn't upload a file. The terminal opens paths locally or copies missing paths. Web can [preview remote files](../web/README.md#preview-files-in-assistant-replies).
- Paste images with `Ctrl+V`; remove them by deleting `[imageN]`. Keep terminal messages under 16 MiB including images. [Web limits differ](../web/README.md#sessions-and-controls).
- Drag to copy, or hold `Shift` for native selection. Copy includes all code even when folded.

#### Tool results and views

Expand a tool group, choose earlier calls, or click View ↗. `F7` selects [view links](tool-views.md#english), `Enter` opens, `Esc` returns. Views don't rerun tools.

Failed or rejected Codex calls may show patches. **Only completed calls indicate applied changes.** For truncated output, check [full history](protocol.md#native-codex-file-changes-and-unknown-items) after the turn.

#### Questionnaires and dialogs

- `Tab` defers; `F6` or a click resumes. The first submission across clients wins.
- Single answers submit immediately. For multiple questions, use `←`/`→` to navigate, `Space` to select, `Enter` to save, then confirm the summary. Cancel discards all answers. Mogu accepts free text; native forms may restrict choices.
- **Tool approval isn't an answer.** Codex may require one-time `ask_question` approval even with [session trust](configuration.md#approvals-and-trust).

### Ways to continue a task

#### Model picker

In `/model`, `Tab` switches backend groups, `↑`/`↓` selects, `Enter` applies and closes, `Space` applies without closing. `Esc` doesn't undo. Drafts can use any instance. Existing sessions stay on their original instance; changes apply next turn.

- Web identifies backends by icon (hover for the name), the terminal by `short`. Both fall back to the backend name or instance ID. Each client remembers manual choices per host. Drafts fall back to the first available model without changing preferences. [Troubleshooting](configuration.md#troubleshooting)
- Adjust supported `Thinking` and `Fastmode` options with `←`/`→`. Choices persist per instance, provider, and model. Thinking tries `high`, `medium`, then `xhigh` by default, otherwise stays unspecified. Codex `normal` means standard speed; `auto` keeps the thread setting.

#### Fork from a turn

Use `/fork` or hover over your message. **Selecting a turn creates a session immediately** without changing the original task or draft. Check history after a disconnect. Idle Pi can copy the current branch from the last message; earlier turns need complete replies and tool results. Codex forks after a completed turn including follow-ups. Antigravity CLI can't fork. [Rules](protocol.md#7-fork-from-a-turn)

#### Hand off to another backend

1. Use `/handoff` to choose an instance. Confirm replacing any draft or cancel.
2. Review the summary ([32 KiB by default](configuration.md#mogudjson); no images, reasoning, tool calls, or results). [Redaction](protocol.md#handoff-disclosure) may miss secrets, private code, or personal data.
3. Verify the destination and send manually to start the new task. Histories stay separate.

#### Worktrees for new sessions

In a draft at a Git worktree root, use `/worktree` to switch or name a new checkout. Switching keeps input, not history.

- **Confirmation creates the checkout immediately**, even without sending. Defaults: same-named branch from `HEAD` under `~/.config/mogu/worktrees/<name>`. No uncommitted changes or automatic merges. Check the list after disconnects and the directory before sending.
- Removal keeps the branch. Reuse requires confirmation: **resetting to the selected start (default `HEAD`) can lose unique commits.** Cancel and rename to keep them. Branches in use elsewhere can't be overwritten.
- After failure, check `git worktree list --porcelain` for `locked mogu: checkout incomplete` entries hidden from the picker. Confirm creation has stopped and verify branch and directory before `git worktree unlock <path>` and manual recovery.

#### Subagents

[Configure `review`](configuration.md#subagent-profiles), then ask a new Pi or Codex session: “Start a fresh read-only review subagent to check the implementation and tests. Report issues only.” No global skill needed. Children have separate contexts, share the directory by default, and can't detach or delegate. Assign separate files or request independent worktrees for parallel edits.

- **Progress:** `/summary` lists subtasks by first dispatch, oldest first. Select with `Alt+↑`/`Alt+↓`, open with `Alt+Enter`, return with `Alt+↑`. Press `→` on the parent to answer, or use the Web reply control. Archived tasks can still appear under pending requests.
- **Verify:** Completion and failure reports are automatic. Late reports don't wake stopped parents; crashes may lose reports. Idle doesn't mean success. [Dispatch and interruption](architecture.md#subagent-ownership)
- **Reuse:** Keep children available. Consider `archive_subagent` only for settled direct children once all work and follow-ups are done. Running tasks, pending requests, and unresolved deliveries stay visible even when archived. [Restore](#archiving-and-deletion) before reuse.
- **Separate worktrees:** Start at `HEAD` without uncommitted changes. Failed dispatches don't clean up. For pending, failed, or uncertain initial delivery, `create_subagent` includes `worktreeNotice`. Wait rather than resend. Check `git worktree list` and `git branch --list 'agent-*'` before cleanup.

### Archiving and deletion

**`/archive` hides sessions** but keeps history, children, and worktrees. In `/resume` → Archived, `Enter` restores and opens; `Ctrl+R` only restores.

`/delete` **permanently removes native history**. Stop related tasks and check the scope:

- Deleting a parent includes direct children (even archived), related native subthreads, and listed exclusive child worktrees, not ordinary forks.
- Removing the current worktree is opt-in. It **loses uncommitted changes and untracked files** but keeps the branch. Shared or unverified directories are skipped. Removal failure doesn't restore sessions.
- Web Clear deletes eligible archives **across all projects**, even outside the filter, without removing worktrees.
- If uncertain, check native history rather than retry. Antigravity CLI may also delete derived sessions and blocks writes and deletion on unknown outcomes. Restarting `mogud` after tasks finish only lifts the block; it neither retries nor confirms deletion. [Rules](protocol.md#renaming-deleting-and-hiding-sessions)

### Client settings

<a id="client-configuration-tuijson"></a>

- In `/setting`, switch groups with `Tab` / `Shift+Tab` or a click. `↑` / `↓` selects, `Enter` opens or applies, `Esc` goes back. Click the current group or selected item to go back, or another item to switch.
- In Subagents, focus Name or Description to type. In Description, `Enter` adds a line and `Ctrl+S` moves on. Switching keeps the draft; only Save writes it.
- Appearance and keys affect only local [`tui.json`](configuration.md#tuijson) or the current browser. [Shared settings](configuration.md#where-and-when-settings-apply) and `/reload` affect the **current chat host**. Check it before saving.

### Key bindings

| Terminal action | Default keys |
| --- | --- |
| Send / new line | `Enter` / `Ctrl+J` or `Shift+Enter` |
| Complete / recall sent input / local editor | `Tab` / `↑` in an empty editor / `Ctrl+G` |
| Paste / copy selection again | `Ctrl+V` / `Ctrl+C` or `Ctrl+X` |
| Clear / quit | With no selection, `Ctrl+C` clears. Press twice in an empty editor to quit, or use `Ctrl+D` in the editor |
| Stop / check pending receipts | `Esc` (closes overlays and completions first) / `Alt+R` |
| New draft / find sessions / rename | `Ctrl+N` / `Ctrl+R` / `F2` |
| Resume a questionnaire / select a tool view link | `F6` / `F7` |
| Switch sessions | `Ctrl+↑`, `Ctrl+↓`, or `Ctrl+1` to `Ctrl+9`, skipping collapsed groups |
| Model picker / next / previous | `Ctrl+L` / `Ctrl+P` / `Ctrl+Shift+P` |
| Cycle thinking level / toggle thinking display | `Shift+Tab` / `Alt+H` |
| Settings / sidebar / all tool cards | `Ctrl+S` / `Alt+S` / `Ctrl+O` |
| Page / start / follow latest | `PgUp`, `PgDn` / `Ctrl+Home` / `Ctrl+End` |
| Delete in sidebar (confirmation required) | `Delete`, `Ctrl+D`, or `Ctrl+Backspace` |

On Windows/WSL, paste and previous model may use `Alt+V` and `Alt+P`. Image paste needs `wl-paste` or `xclip`, otherwise the terminal tries OSC 52 text paste. For copy issues over SSH or tmux, check clipboard permissions and `set -g set-clipboard on`.
