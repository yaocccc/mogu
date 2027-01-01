# Mogu 使用指南 / User guide

## 简体中文

[English](#english) · [首页](../README.md) · [配置](configuration.md) · [Web 与手机](../web/README.md#简体中文)

首次使用先[启动服务](../README.md#构建与运行)。下文以终端为例，Web 也支持大多数命令。用 `/help` 查当前可用的命令和[快捷键](#快捷键)。

### 斜杠命令

| 想做什么 | 怎么做 |
| --- | --- |
| 开始任务 | `/new` 开草稿 → `/project` 选目录 → `/model` 选模型 → [发送](#发送消息) |
| 接着上次做 | `/resume` [查历史](#侧栏)，`/name 名称` 改别名 |
| 暂时离开 | `/quit` 退出终端或关掉网页，保持服务运行。要中止任务用 `/abort` |
| 换个方案 | [`/fork` 分叉](#从此轮分叉) · [`/handoff` 换后端](#交接到其他后端) · [`/worktree` 换工作树](#新会话的工作树) |
| 查进度 | `/summary` 查看[子任务](#子会话)和插件摘要 |
| 压缩上下文 | 会话进程已启动且空闲时用 `/compact`。Pi 可附说明，Codex 不带参数，Antigravity CLI 不支持 |
| 整理历史 | [`/archive` 归档，`/delete` 永久删除](#归档和删除) |
| 改设置 | [`/setting [分组]`](#客户端设置) · [`/reload` 重载插件和部分配置](configuration.md#服务端配置mogudjson) |

行首输入 `/` 补全。新草稿选定支持命令预览的后端（如 Pi）后，不必先发消息就能看到该项目的后端命令。预览会加载项目扩展，但不会创建会话。重名时按内置、[插件](plugins.md)、后端的顺序匹配。用 `/<id>.<cmd>` 或 `/plugin:<id>.<cmd>` 指定插件。未知命令可能作为普通消息发出。

### 启动与连接

`mogu` 不会启动 `mogud`。源码构建后，在仓库根目录给以下命令加 `bin/`：

```sh
mogu                         # 打开终端
mogu --cwd /home/me/project  # 指定服务主机上的目录
mogu -c                      # 继续当前目录的最近会话
```

- **核对主机。** 首次默认连本机，之后可能恢复上次连接。左上角可切换工作区或[配对](configuration.md#配对与远程访问)。打开[关注主机](configuration.md#启动时关注)的会话不会切换工作区，**对话主机可能与左上角不同**。
- **选目录。** 项目是共享的常用目录，各客户端独立选择。点项目旁的 `+` 打开草稿；不加项目也能聊天。
- **新建会话。** 每个客户端为每台主机保留一份「新会话」草稿。切换项目保留输入，回到目标项目的主工作区。首次发送才创建会话，**刷新或退出会丢失临时草稿**。

多个客户端可接续同一会话，但不要用另一个 `mogud` 或原生 CLI 同时写入。

### 侧栏

按 `Ctrl+R` 搜标题、首条消息、目录或 ID。输入框里从当前项目开始搜，侧栏里从全部项目开始。找不到？按 `Tab` 切到「全部项目」「已归档」或指定后端，再核对主机。搜索跨页生效。

- **看状态：** `●` 待答，转圈表示运行中，`✓` 已完成未读。左侧图标代表后端。每组先列 5 条空闲历史，当前、活跃、待答和未读会话可额外显示。按最近确认送达的用户消息排序，打开历史不置顶。
- **按项目看：** 点分组按钮或聚焦标题按 `g`。工作树按归属分组，无记录时只匹配相同目录。悬停项目名查看路径。
- **用键盘：** 先给 `mogu.sidebar.focus` [绑定按键](configuration.md#终端配置tuijson)。在「项目」标题按 `n` 加目录，在项目行按 `n` 开草稿、`→` 或 `m` 管理项目。分页行按 `→` 加载、`←` 收起。

### 发送消息

运行中可补充要求，不能同时换模型、思考档位或速度。不支持追加时会拒绝，不排队。Antigravity CLI 另发请求，不保证加入当前轮。

**断线或超时不要直接重发。** 输入恢复不代表没送达。

| 状态 | 怎么处理 |
| --- | --- |
| 正在发送 | 等待接收。已接收不等于已完成 |
| 明确未送达 | 原客户端有副本时恢复文字、图片和交接草稿。修正后再发 |
| 送达不明 | 可能恢复输入，不自动重发。`Alt+R` 只查当前会话未决回执，查不到仍要核对原会话历史 |
| 已接收，结果不明 | 不恢复输入。[核对原操作和历史](configuration.md#故障恢复) |

恢复输入会**覆盖同一输入框的新内容**，重复回执不会再次覆盖。新建失败或断线时按原项目和工作树找草稿。Web 还可查「未发送草稿」；未决消息的文字可能存入浏览器本地存储，图片只留在内存，刷新后丢失。

#### 文件和图片

- `@` 搜服务主机上的项目文件，`Tab` 补全。粘贴本机路径不会上传文件。终端点路径默认在本机打开，找不到就复制路径；Web 可[预览服务端文件](../web/README.md#预览助手回复中的文件)。
- `Ctrl+V` 粘贴图片，删 `[imageN]` 移除。终端消息含图片须小于 16 MiB；[Web 限制不同](../web/README.md#会话与交互)。
- 拖选即复制，按住 `Shift` 用终端原生选区。代码块即使折叠，点「复制」也能复制全文。

#### 工具结果与视图

点工具组展开，点「更早的调用」查旧记录，点「查看 ↗」看详情。`F7` 选择[工具视图](tool-views.md)链接，`Enter` 打开，`Esc` 返回，不会重跑工具。

Codex 的失败或被拒卡片也可能展示补丁，**只有已完成的调用才表示补丁已应用**。输出截断时，等本轮结束再查[完整历史](protocol.md#原生-codex-文件变更与未知条目)。

#### 问卷与对话框

- `Tab` 暂缓；按 `F6` 或点问题继续。多端同时回答，先提交的生效。
- 单题答完即提交。多题用 `←`/`→` 切题，`Space` 勾选，`Enter` 保存本题，在总结页确认提交。取消丢弃整组。Mogu 问卷可自由输入，原生表单可能限选。
- **批准工具不等于回答问题。** Codex 可能先请求一次性批准 `ask_question`。[信任此会话](configuration.md#审批与信任)不会替你批准这类请求。

### 换一种方式继续任务

#### 模型面板

`/model` 中按 `Tab` 换后端分组，`↑`/`↓` 选模型，`Enter` 应用并关闭。`Space` 应用但不关闭，`Esc` 不撤销。新草稿可选任一实例，已有会话只能在原实例内换模型，下一轮生效。

需要区分后端时，模型名前的标识在 Web 上只显示所选后端的图标（悬停可查看全名），在终端只显示 `short`。缺少对应标识时显示后端名称或实例 ID。

终端与 Web 分别记住每台主机上次手选的模型。不可用时，新草稿预选首个可用模型，不改偏好。[找不到模型？](configuration.md#故障速查)

支持时，在 `Thinking` 和 `Fastmode` 行按 `←`/`→` 调整，按实例、提供方和模型记忆。无偏好时思考档位依次尝试 `high`、`medium`、`xhigh`，否则不指定。Codex `normal` 指定标准速度，`auto` 沿用线程设置。

#### 从此轮分叉

在已有会话用 `/fork` 或悬停自己的消息。**选中轮次立即创建独立会话**，原任务和草稿不变。断线先查历史，别重复创建。

Pi 空闲时可从末条消息复制当前分支，较早轮次须有完整回复和工具结果。Codex 从已完成轮次末尾分叉，含追加输入。Antigravity CLI 不支持。[分叉规则](protocol.md#7-从某一轮分叉)

#### 交接到其他后端

1. 用 `/handoff` 选目标实例。有旧草稿时确认覆盖或取消。
2. 检查摘要（[默认 32 KiB](configuration.md#服务端配置mogudjson)，不含图片、推理、工具调用和结果）。[自动脱敏](protocol.md#交接摘要)可能遗漏密钥、私有代码或个人信息。
3. 确认目标可接收后手动发送，才会启动新任务。两边历史独立。

#### 新会话的工作树

在 Git 工作树根目录开新草稿，用 `/worktree` 选择现有工作树，或输入名称确认创建。切换保留输入，不复制历史。

新工作树从 `HEAD` 建同名分支，默认放在 `~/.config/mogu/worktrees/<名称>`。**确认后立即创建，不发消息也会保留**。不复制未提交改动，不自动合并。断线先查列表，发送前核对目录。

删除工作树后，本地分支仍会保留。再次用同名分支创建时，终端和 Web 会先询问是否覆盖。**覆盖会把分支重置到所选起点（默认 `HEAD`），可能丢失该分支独有的提交。** 要保留这些提交，请取消并换一个分支名。其他工作树正在使用的分支不能覆盖。

创建失败后，用 `git worktree list --porcelain` 检查是否有标为 `locked mogu: checkout incomplete` 的工作树。它不会出现在选择器中。确认创建已停止、核查分支和目录后，才能用 `git worktree unlock <path>` 解锁并手动处理。

Web 右上角的 Git 增删行数与终端一样，合计已暂存和未暂存的文本差异。页面可见且在线时，任务运行中或工作区有改动就每 5 秒刷新一次。任务结束时立即刷新，两秒缓存过期后再查一次。切回页面或窗口重新聚焦也会刷新。

#### 子会话

[配置 `review`](configuration.md#子会话配置) 后，新开 Pi 或 Codex 会话，告诉它：「用 review 子会话审查当前改动，只报告问题。」子会话有独立上下文，默认共用目录。并行改代码可要求独立工作树。只允许一层，不能脱离父会话。

父会话的 MCP 工具说明会提示它复用已有子会话、划分写入范围并核验结果，无需安装全局 Skill。需要独立审查时，可以明确要求：「另开一个只读子会话，检查实现和测试是否符合需求。」

- `/summary` →「子任务」看进度。列表按首次派发时间从早到晚排列，状态变化和后续消息不会改变顺序。`Alt+↑`/`Alt+↓` 选择，`Alt+Enter` 进入，`Alt+↑` 返回父会话。
- 侧栏的父会话提示待答时按 `→`，Web 点「应答子任务」。归档后也可从「子任务待应答」进入。
- 完成或失败会自动汇报。迟到的报告不会唤醒已停止的父会话。服务崩溃后不保证补发，请核对结果，别把空闲当成功。[派发与中断规则](architecture.md#子会话归属)
- 子任务或审查结束后，工具说明建议父会话默认保留子会话，方便追问或复用。只有整项工作完成、确认不再需要跟进时，才考虑用 `archive_subagent` 归档已结束的直属子会话。「子任务」默认隐藏已归档项，但仍显示运行中、待应答或投递未决的任务。需要再次派发时，请先在[已归档](#归档和删除)中恢复。
- 独立工作树从 `HEAD` 创建，不包含未提交改动。工作树和分支不会随派发失败自动删除。如果首条回执表示投递中、失败或结果未知，`create_subagent` 会附加 `worktreeNotice`。投递中请等待结果，不要重发。手动清理前先用 `git worktree list` 和 `git branch --list 'agent-*'` 核对。

### 归档和删除

**只想隐藏就用 `/archive`**，保留历史、子会话和工作树。`/resume` →「已归档」中按 `Enter` 恢复并打开，`Ctrl+R` 只恢复。

`/delete` **永久删除原生历史**。先停相关任务，核对确认范围：

- 删父会话也会删直属子会话（含已归档）、相关原生子线程和列出的子会话独占工作树，不含普通分叉。
- 当前会话的「删除工作树」默认不勾选。移除会丢失**未提交改动和未跟踪文件**，保留分支。共享或归属不明的目录跳过；移除失败不恢复会话。
- Web「清空」删除**所有项目**可批量删除的归档会话，含筛选范围外的条目，不移除工作树。
- 结果不明先查原生历史，不要重试。Antigravity CLI 还可能删除派生会话；结果不明时禁止续写或再删。任务结束后重启 `mogud` 仅解除限制，不补删也不证明成功。[删除规则](protocol.md#改名删除与隐藏)

### 客户端设置

<a id="客户端配置-tuijson"></a>

在终端用 `/setting` 打开设置，按 `Tab` / `Shift+Tab` 或点击分组切换。`↑` / `↓` 选择条目，`Enter` 打开或应用，`Esc` 返回。查看详情时，点击当前分组或左栏当前条目可返回上一级；点击其他条目可直接切换。

在「子会话」中，用方向键或鼠标选中名称、描述即可输入。描述中按 `Enter` 换行、`Ctrl+S` 移到下一项。切换字段保留草稿，只有选择「保存」才会写入修改。

外观和按键只改本机 [`tui.json`](configuration.md#终端配置tuijson) 或当前浏览器。终端与 Web 的[共享设置](configuration.md#改哪里何时生效)和 `/reload` 作用于**当前对话主机**，保存前核对主机名。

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

New here? [Start the service](../README.en.md#build-and-run) first. These examples use the terminal. Most commands also work on the Web. `/help` shows available commands and [shortcuts](#key-bindings).

### Slash commands

| Task | How |
| --- | --- |
| Start work | `/new` for a draft → `/project` for a directory → `/model` for a model → [send](#sending-messages) |
| Pick up where you left off | `/resume` to [search history](#sidebar), `/name <name>` to set an alias |
| Leave a task running | `/quit` the terminal or close the page. Keep the service running. Use `/abort` to stop the task |
| Try another approach | [`/fork` from a turn](#fork-from-a-turn) · [`/handoff` to another backend](#hand-off-to-another-backend) · [`/worktree` for a separate checkout](#worktrees-for-new-sessions) |
| Check progress | `/summary` for [subtasks](#subagents) and plugin summaries |
| Compact context | Use `/compact` with a running but idle session process. Pi accepts instructions, Codex takes no arguments, and Antigravity CLI doesn't support it |
| Organize history | [`/archive` to hide, `/delete` to permanently delete](#archiving-and-deletion) |
| Change settings | [`/setting [group]`](#client-settings) · [`/reload` for plugins and selected settings](configuration.md#mogudjson) |

Type `/` at the start of a line for completions. Select a backend that supports command previews (such as Pi) to see project commands in a new draft before sending the first message. Previewing loads project extensions without creating a session. Built-ins take precedence over [plugins](plugins.md#english), then backend commands. Use `/<id>.<cmd>` or `/plugin:<id>.<cmd>` for a specific plugin. Unknown commands may be sent as ordinary messages.

<a id="first-run-recap"></a>

### Starting and connecting

`mogu` doesn't start `mogud`. For a source build, run these from the repository root with a `bin/` prefix:

```sh
mogu                         # Open the terminal client
mogu --cwd /home/me/project  # Pick a directory on the service host
mogu -c                      # Resume the latest session in this directory
```

- **Check the host.** The first run defaults to the local host. Later runs may restore the last connection. Switch workspaces or [pair](configuration.md#pairing-and-remote-access) at the top left. Opening a session on a [followed host](configuration.md#follow-on-startup) doesn't switch workspaces. **The chat can be on a different host.**
- **Pick a directory.** Projects are shared shortcuts to directories. Each client chooses its own. Click `+` next to a project to open a draft, or chat without a project.
- **Mind the draft.** Each client keeps one New Session draft per host. Switching projects keeps the input but selects the new project's main worktree. The first send creates the session. **Refreshing or quitting discards temporary drafts.**

You can use several clients, but don't write to the same session from another `mogud` or native CLI at the same time.

### Sidebar

Press `Ctrl+R` to search titles, first messages, directories, or IDs. Search starts in the current project from the editor, or all projects from the sidebar. Can't find a session? Press `Tab` for All projects, Archived, or a specific backend, then check the host. Search covers all pages.

- **Status:** `●` needs a reply, a spinner means running, and `✓` means completed but unread. The left icon identifies the backend. Each group starts with 5 idle sessions plus current, active, pending, or unread sessions. The last confirmed user message determines order, not when you opened a session.
- **Projects:** Click the grouping control or press `g` on a focused heading. Worktrees appear under their project. Without a recorded link, only exact directory matches count. Hover over a project for its path.
- **Keyboard:** [Bind a key](configuration.md#tuijson) to `mogu.sidebar.focus`. Press `n` on the Projects heading to add a directory. On a project, `n` opens a draft and `→` or `m` opens its menu. On a pagination row, `→` loads more and `←` collapses.

### Sending messages

During a run you can add instructions but can't also change the model, thinking level, or speed. Unsupported follow-ups are rejected, not queued. Antigravity CLI sends a separate request that may not join the current turn.

**Don't resend after a disconnect or timeout.** Restored input doesn't prove non-delivery.

| Status | What to do |
| --- | --- |
| Sending | Wait for acceptance. Accepted doesn't mean finished |
| Definitely not delivered | The original client restores text, images, and handoff drafts if it still has a copy. Fix the issue before resending |
| Delivery unknown | Input may return. Nothing is resent automatically. `Alt+R` checks only this session's pending receipts. Check the original history even if there's no match |
| Accepted, outcome unknown | Input isn't restored. [Check the original operation and history](configuration.md#recovery) |

Restoring input **overwrites new text in the same editor without asking**. Duplicate receipts don't overwrite later edits again. If creation fails or disconnects, look under the original project and worktree. On the Web, also check Unsent drafts. The browser may save pending text in local storage. Images stay in memory and are lost on refresh.

#### Files and images

- Type `@` to search project files on the service host, then `Tab` to complete. Pasting a local path doesn't upload the file. The terminal opens paths locally by default or copies missing paths. Web can [preview remote files](../web/README.md#preview-files-in-assistant-replies).
- `Ctrl+V` pastes an image. Delete its `[imageN]` marker to remove it. Keep terminal messages under 16 MiB including images. [Web limits differ](../web/README.md#sessions-and-controls).
- Drag to copy. Hold `Shift` for the terminal's native selection. Copy on a folded code block still copies all the code.

#### Tool results and views

Click a tool group to expand it, earlier calls for older entries, or View ↗ for details. `F7` selects [tool view](tool-views.md#english) links, `Enter` opens one, and `Esc` returns. Opening a view doesn't rerun the tool.

Even failed or rejected Codex calls may show a proposed patch. **Only a completed call indicates an applied change.** For truncated output, check the [full history](protocol.md#native-codex-file-changes-and-unknown-items) after the turn.

#### Questionnaires and dialogs

- Press `Tab` to defer. Press `F6` or click the question to resume. Across devices, the first submission wins.
- Single answers submit immediately. For multiple questions, `←`/`→` switches questions, `Space` selects options, and `Enter` saves an answer. Confirm on the summary page. Cancelling discards all answers. Mogu accepts free text; native forms may restrict choices.
- **Tool approval isn't an answer.** Codex may first request one-time approval for `ask_question`. [Session trust](configuration.md#approvals-and-trust) doesn't approve these requests for you.

### Ways to continue a task

#### Model picker

In `/model`, switch backend groups with `Tab`, select with `↑`/`↓`, and apply and close with `Enter`. `Space` applies without closing. `Esc` doesn't undo changes. A new draft can use any available instance. Existing sessions stay on their original instance. Changes apply next turn.

When distinguishing backends, Web shows only the selected backend’s icon before the model name (hover for the full name). The terminal shows only its `short`. If the corresponding identifier is missing, the client shows the backend name or instance ID.

The terminal and Web remember your last manual choice separately for each host. If unavailable, new drafts preselect the first available model without changing your preference. [Missing a model?](configuration.md#troubleshooting)

Use `←`/`→` on `Thinking` and `Fastmode` when supported. Choices are stored by instance, provider, and model. Without a preference, thinking tries `high`, `medium`, then `xhigh`, otherwise stays unspecified. Codex `normal` sets standard speed; `auto` uses the thread setting.

#### Fork from a turn

Use `/fork` in a saved session or hover over your message. **Selecting a turn immediately creates a separate session.** The original task and draft stay intact. Check history after a disconnect to avoid duplicates.

When idle, Pi can copy the current branch from the last message. Earlier turns require complete replies and tool results. Codex forks at the end of a completed turn, including later input in that turn. Antigravity CLI doesn't support forks. [Fork rules](protocol.md#7-fork-from-a-turn)

#### Hand off to another backend

1. Use `/handoff` to choose the target instance. Confirm replacement of any existing draft or cancel.
2. Check the summary ([32 KiB by default](configuration.md#mogudjson), excluding images, reasoning, tool calls, and results). [Automatic redaction](protocol.md#handoff-disclosure) can miss secrets, private code, or personal data.
3. Verify the destination before sending manually. Only then does the new task start. The histories stay separate.

#### Worktrees for new sessions

Open a draft at a Git worktree root. Use `/worktree` to select an existing worktree or enter a name and confirm creation. Switching keeps your input but doesn't copy history.

New worktrees use a same-named branch from `HEAD`, under `~/.config/mogu/worktrees/<name>` by default. **Creation is immediate, even if you never send.** Uncommitted changes aren't copied. Nothing merges automatically. Check the list after a disconnect and verify the directory before sending.

Removing a worktree leaves its local branch behind. When you create another worktree with the same branch name, the terminal and Web ask before overwriting it. **Resetting to the selected starting point (`HEAD` by default) may lose commits unique to that branch.** To keep them, cancel and choose another branch name. You cannot overwrite a branch in use by another worktree.

After a failed creation, check `git worktree list --porcelain` for entries marked `locked mogu: checkout incomplete`. They stay out of the picker. Only after creation has stopped and you have checked the branch and directory should you run `git worktree unlock <path>` and finish recovery manually.

Like the terminal, the Web header counts both staged and unstaged text changes. While the page is visible and connected, Git line counts refresh every 5 seconds during a run or while the worktree has changes. They refresh when a run ends, again after the two-second cache expires, and when you return to the page or refocus the window.

#### Subagents

[Set up a `review` profile](configuration.md#subagent-profiles). In a new Pi or Codex session, ask: “Use the review subagent to check my changes. Report issues only.” Children have separate contexts but share the directory by default. Request a separate worktree for parallel edits. Children can't detach or delegate further.

The parent's MCP tool descriptions guide it to reuse children, assign non-overlapping files and verify results. No global skill is needed. For an independent review, try: “Start a fresh read-only subagent to check the implementation and tests against the requirements.”

- `/summary` lists subtasks in the order they were first delegated, earliest first. Status changes and follow-up messages don't reorder them. Select with `Alt+↑`/`Alt+↓`, open with `Alt+Enter`, and return to the parent with `Alt+↑`.
- When the parent row shows a pending request, press `→` or use the subtask reply control on the Web. Archived tasks can still appear under pending requests.
- Children report completion or failure automatically. Late reports don't wake a stopped parent. After a service crash, notifications may be lost. Check the result; idle doesn't mean success. [Dispatch and interruption](architecture.md#subagent-ownership)
- The tool guidance recommends keeping children available for reuse after a subtask or review ends. The parent should consider using `archive_subagent` on a settled direct child only when the overall request is complete and it’s clear no follow-up is needed. The subtask list hides archived entries by default but keeps running tasks, pending requests and unresolved deliveries visible. [Restore the child](#archiving-and-deletion) before asking the parent to reuse it.
- A separate worktree starts at `HEAD` without uncommitted changes. A failed dispatch does not automatically remove the checkout or branch. If the first receipt reports pending, failed or unknown delivery, `create_subagent` includes a `worktreeNotice`. Wait for pending delivery instead of resending. Check `git worktree list` and `git branch --list 'agent-*'` before any manual cleanup.

### Archiving and deletion

**Use `/archive` to hide a session** without losing history, children, or worktrees. In `/resume` → Archived, `Enter` restores and opens; `Ctrl+R` only restores.

`/delete` **permanently removes native history**. Stop related tasks and check the confirmation:

- Deleting a parent includes direct children (even archived ones), related native subthreads, and listed exclusive child worktrees, not ordinary forks.
- Delete worktree is unchecked by default for the current session. Removal loses **uncommitted changes and untracked files** but keeps the branch. Shared or unverified directories are skipped. Removal failure doesn't restore sessions.
- Clear on the Web deletes eligible archived sessions **across all projects**, even outside the filter. It doesn't remove worktrees.
- If uncertain, check native history instead of retrying. Antigravity CLI may also delete derived sessions. Unknown results block writes and deletion. Restarting `mogud` after tasks finish only lifts the block; it neither retries nor confirms deletion. [Deletion rules](protocol.md#renaming-deleting-and-hiding-sessions)

### Client settings

<a id="client-configuration-tuijson"></a>

In the terminal, open `/setting` and switch groups with `Tab` / `Shift+Tab` or by clicking a group. Use `↑` / `↓` to select an item, `Enter` to open or apply it, and `Esc` to go back. In a detail view, click the current group or the selected item in the left column to go back one level, or click another item to open it directly.

In **Subagents**, use the arrow keys or click to focus **Name** or **Description** and start typing. In the description, `Enter` inserts a line break and `Ctrl+S` moves to the next field. Moving between fields keeps your draft. Only **Save** writes your changes.

Appearance and keys affect only the local [`tui.json`](configuration.md#tuijson) or browser. In both clients, [shared settings](configuration.md#where-and-when-settings-apply) and `/reload` target the **current chat host**. Check the hostname before saving.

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
