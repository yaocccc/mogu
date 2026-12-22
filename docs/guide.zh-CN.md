# Mogu 使用指南

[English](guide.md) · [文档导航](../README.zh-CN.md#文档) · [配置与运维](configuration.zh-CN.md) · [浏览器客户端](../web/README.md#简体中文) · [Lua 插件](plugins.zh-CN.md)

`mogud` 在后端主机上运行 [Pi](https://pi.dev/) 或 Codex App Server，负责管理写者、会话状态、排队输入、扩展对话框和原生历史读取。

`mogu`（Bubble Tea TUI）与 [Mogu Web](../web/README.md#简体中文) 都是纯 WebSocket 协议客户端：两者都不启动后端、不直接读取 daemon 主机文件，也都可在另一台机器上运行。

**不要从其他 daemon 或独立原生 CLI（`pi` 或 `codex`）并发写入同一会话**；Mogu 仅在单个 daemon 内保证每个会话最多一个写者，不加跨进程会话锁。

- **日常使用** · [启动与连接](#启动与连接) · [首页](#首页dashboard) · [侧栏](#侧栏) · [模型面板](#模型面板) · [工具结果](#工具结果与视图) · [分叉](#从此轮分叉) · [问卷与对话框](#问卷与对话框)
- **TUI 参考** · [快捷键](#快捷键) · [斜杠命令](#斜杠命令) · [客户端设置](#客户端设置) · [`tui.json`](#客户端配置-tuijson) · **其他文档：** [配置与运维](configuration.zh-CN.md) · [协议索引](protocol.zh-CN.md#协议索引)

## 启动与连接

按[快速开始](../README.zh-CN.md#构建与运行)在 Linux 上构建，先以 daemon 用户身份验证原生 CLI，然后启动：

```sh
bin/mogud doctor && bin/mogud
bin/mogu --check && bin/mogu
```

已安装到 `PATH` 时可省略 `bin/` 前缀。

- **`--check` 与交互启动的区别。** 未指定 `--url` 且未设置 `MOGU_URL` 时，`--check` 始终探测本机 daemon，输出 `daemon.info` JSON 并以 `0` 退出，不读取也不修改已保存的 daemon 状态；交互式 `mogu` 则可能连回上次使用的 daemon（`lastDaemon`）。
- **`mogu` 绝不启动 `mogud`。** 本机发现找不到运行中的 daemon 时，`mogu` 提示先启动 `mogud` 并以 `1` 退出。
- **项目匹配与 `--cwd`。** 使用 `--cwd` 指定启动目录。客户端按完整路径段匹配 `projects.json` 中最深的上级项目；若没有匹配项目，则打开「设置项目」表单，在 daemon 主机上登记该目录。
- **首次发送才创建会话。** 新会话先作为本地草稿存在（`Ctrl+N` / `/new`），首次发送时才在 daemon 创建会话并应用暂存的模型与思考路由。

后端配置、命令行参数、配对、远程访问、状态目录安全、备份恢复与排障见[配置与运维](configuration.zh-CN.md)。

## 首页（Dashboard）

未直接打开或恢复会话时，TUI 默认进入首页。在首页与草稿之间切换会保留未发送输入，也不会停止正在运行的任务。

- **首页与草稿。** 按 `Ctrl+N` 打开所选项目的草稿，`Ctrl+H` 返回首页，`Ctrl+R` 搜索历史。「新会话」旁的小圆点表示当前项目有未发送草稿；点击新会话页中央的项目名可原地切换项目（恢复目标项目草稿并聚焦输入框）。在 Git 仓库中，点击中央的分支/Worktree 行（或在 TUI 中执行 `/worktree`）可选择已有 Worktree，或配置在首次发送时于 `<状态目录>/worktrees`（`worktreeRoot`）下自动创建托管 Worktree。在首页直接输入或粘贴即可编辑草稿，按 `/` 打开命令补全。
- **内置组件与插件卡片。** 仅在首页显示（草稿和空会话不显示）：活动热力图（悬停看日期与轮数）、今日统计、当前项目 Git 工作区、近 7 天模型和 Token 用量、项目活动、每周活动、快捷键、内置[套餐额度](configuration.zh-CN.md#套餐额度与账号)（开启后显示）及[插件卡片](plugins.zh-CN.md)（返回空块列表时自动隐藏）。宽屏并排展示，窄屏单列排布。
- **统计范围与共享缓存。** 历史统计覆盖 daemon 上**所有已启用的 Pi 与原生 Codex 实例**（按 daemon 本地日历日计算；不同后端的同一工作目录合为一个项目，会话仍按存储分开）。所有打开首页的客户端共享同一份后台扫描快照，至多约每分钟刷新一次；浏览首页绝不启动 Pi 或 Codex，也不调用模型。切到会话或断线即退订。隐藏全部历史组件时，客户端仍保留被动订阅（不触发扫描），以继续接收插件卡片和内置套餐额度。
- **Codex 扫描限制。** 扫描各 `CODEX_HOME/sessions/` 下的 `rollout-*.jsonl` 与 `.jsonl.zst`（排除归档目录；后续归档或删除不会抹去已计入的活动），跳过损坏压缩包、解压窗口超过 8 MiB 或解压后超过 512 MiB 的文件。
- **Git 工作区与标题栏。** 每个状态条目只计一次（同一文件同时有已暂存和未暂存改动不重复计数）。增删行数合计已暂存与未暂存文本差异，不计未跟踪文件、二进制文件和子模块（冲突或差异不完整时省略）。TUI 会话标题栏右侧依次显示上下文占比、Git 分支与非零 `+增-删` 行数，以及摘要按钮。
- **布局调整。** 在 TUI 中运行 `/setting dashboard`，按 `Enter`/`Space` 开关组件，按 `[`/`]` 调整顺序（每张插件卡片按标题独立排序）。欢迎语编辑器中按 `Ctrl+S` 暂存文字（`""` 隐藏标题）；「恢复默认布局」重置组件顺序与显隐并保留欢迎语草稿。选「应用并保存」（`Ctrl+S`）统一落盘，按 `Esc` 放弃。Web 端直接拖拽排序并即时保存。

## 侧栏

默认位于左侧（可在 `tui.json` 的 `sidebarPosition` 或 `/setting` 中修改）。从上到下依次为：

- **项目头。** 显示当前项目名称和会话数。点击（或执行 `/project`）可切换、置顶/重命名/删除（`→` 或 `⋯`），或在 daemon 主机上添加目录。项目保存在 daemon 的 `projects.json` 中，当前选中项属于客户端状态。启动时匹配启动目录或其最深上级项目（指定远端地址且无 `--cwd` 时，先尝试本机当前目录再尝试 daemon 默认目录，绝不自动登记本机路径；无匹配时打开「设置项目」，`--continue` 会等待此步完成）。
- **新会话 / 首页。** 打开当前项目的本地草稿或返回首页，不关闭已有会话。
- **活跃会话。** 每项两行：第一行是标题（`✓` 已完成未读、`?` 等待输入或审批、运行中有一道暗带扫过、悬停显示「关闭」），第二行是项目名。跨多台 daemon 或多后端时附加 `主机名 · `（启动关注的主机始终显示主机名；自定义别名优先于主机名）与 ` · 后端名`，右侧显示运行时长（需要 daemon 在 `sessions.live` 中提供 `workingStartedAt`）。
  - 启动时合并前台及关注 daemon 上所有可见的运行中/待答会话与本机已校验条目（仅由其他客户端持有的空闲会话不计入）。前台最多自动订阅 8 个运行中或待答会话（其余选中后才加载正文）。
  - 关闭条目只从本地列表移除并退订，不停止任务（下次启动若仍在运行会重新列出，出现新提问时也会显示摘要）。选中其他 daemon 的会话只切换对话，不改变当前工作区 daemon、项目头和最近会话。后台监控配置见[启动时关注](configuration.zh-CN.md#启动时关注)。
- **最近会话。** 当前项目的历史会话，按分支缩进（运行中标题扫过暗带，静态 `?` 表示等待答复）；在项目的 Git Worktree 中新建的会话仍归属该项目并显示 Worktree 标记（目录删除后显示删除线）。悬停显示详情，支持归档的会话在浮窗右上角同时显示**归档**与**删除**；归档或删除会话不会删除对应的 Git Worktree 或目录文件。
- **底栏。** 左侧 daemon 选择器（`● ›` / `● 名称 ›`，已连接为绿色，断开为错误色）可打开 `DAEMON` 列表，用于切换工作区、重命名 daemon（`daemonAliases`，最多 40 字符）、切换启动关注、删除书签（删除某端点的最后一个书签会同时清除其别名、凭据和关注设置），或点击「+ 添加 daemon」（见[配对与远程访问](configuration.zh-CN.md#配对与远程访问)，保存到 `daemonBookmarks` 与 `daemon-tokens.json`）。最右侧 `󰒓` 打开 `/setting`。
- **QUOTA。** 开启[套餐额度](configuration.zh-CN.md#套餐额度与账号)后，在选择器右侧显示最多 8 项周额度剩余百分比（严格 10,080 分钟窗口；首页最多 64 项），≤25% 显示警告色、≤10% 显示危险色（窄屏时整项收起为 ` | …`）。悬停（移动端轻触；TUI 可滚轮滚动）弹出详情浮窗，含进度条、重置倒计时及最多 64 行附加明细。

**原生 Codex 自动标题。** 新建未命名会话接受首条包含文字的用户消息后，Mogu 会在只读临时线程中用所选模型额外执行一次后台推理（取开头最多 960 字节纯文本、不含图片，可能消耗配额）并将标题写回原生线程。手动重命名优先；恢复、分叉与跨实例交接不会触发自动命名。

**窄屏与调宽。** 窄屏下侧栏自动隐藏，点击标题栏 `◫` 可全屏打开。`Tab` 默认不聚焦侧栏，如需键盘聚焦请绑定 `mogu.sidebar.focus`。拖动分隔线可调整宽度（侧栏 ≥24 列、对话区 ≥40 列；仅当前客户端运行期有效，不保存）。

## 模型面板

- **打开与分组切换。** 按 `Ctrl+L`（Web 端取决于浏览器快捷键放行）、点击页脚模型名或运行 `/model` 打开。配置多个后端时，`Tab`/`Shift+Tab`（列表内亦可用 `←`/`→`）在「全部」（不可选的后端分组标题树）与各后端分组间循环；客户端记住上次使用的分组（`modelGroup`），而非已选模型所属的组。`Space` 应用并保持打开，`Enter` 应用并关闭，`Esc` 仅关闭不撤销已应用的更改。
- **Thinking 与 Fastmode。** `↑`/`↓` 可到达 `Thinking` 和 `Fastmode` 行（按模型支持显示，`←`/`→` 调整；TUI 也可用 `Alt+←`/`Alt+→` 切 Fastmode、点击下拉或滚轮切换；Web 端为分档滑条与按钮）。
- **客户端本地记忆。** 思考档位与 Codex 速度均按 daemon、实例、提供方和模型分别保存在本地（TUI 写入 `tui.json` 的 `routeThinking` / `routeSpeed`，Web 存于浏览器本地存储；若 TUI 无法落盘会提示并在退出前保持生效）。切模型或新建草稿无记录（或旧档位不再支持）时，思考档位依次回退 `high` → `medium` → `xhigh`，均不支持则不指定。原生 Codex 速度（模型支持服务档位时显示）中，`normal` 保存为显式标准速度，`auto` 清除覆盖以沿用线程设置；速度仅作用于 `next` 新轮次，不影响插话或追加。
- **冷预览与历史匹配。** 修改 Pi 配置后重新打开 `/model` 即可刷新。Pi 未启动前，Mogu 根据本地 `models-store.json` + `models.json` 及显式 `defaultProvider`/`defaultModel` 并经 `enabledModels` 筛选预览，实际可用性由运行中的 Pi 确认。重开历史会展示记录的路由，但仅在唯一匹配时于首次发送沿用。
- **同实例与跨实例切换。** 同实例换模型会继续原原生会话；跨实例切换会等待当前工作完成，在同一标签新建独立会话并附带脱敏后的 Markdown 交接摘要（见[选择后端](configuration.zh-CN.md#选择后端)）。

## 工具结果与视图

- **原生 Codex 实时预览与条目。** 单轮实时预览上限 256 个条目与 4 MiB（超长输出以 `[output truncated]` 结尾；轮次结束核验原生历史后恢复完整记录）。事件突发填满队列时，Mogu 会关闭 Codex 连接以免漏掉审批或轮次结束，重发前请先检查会话状态。`fileChange` 卡片展开后按文件显示增删改移统计，详情页展示完整补丁（仅已完成的调用标为已应用，拒绝/失败/中断仍保留原提议补丁）。未知 Codex 条目以 `[unsupported Codex item] · futureType · 2/5` 等标记保留显示。
- **TUI 工具组与详情面板。** 点击工具组标题展开或折叠整组（运行中最新一组默认打开，手动收起后不会自动重开）。展开的组显示最近 4 次调用以及仍在运行、失败或手动展开的更早调用（点击「更早的 N 次调用」查看其余）；`Ctrl+O` 切换全部工具卡片。悬停已展开卡片的右上角点击 `查看 ↗` 打开并排详情面板（`Esc` 或 `关闭 ×` 返回；拖动左边框调宽 ≥20 列且对话区留 ≥40 列，不保存——拖动时仅裁剪、松开后再重排；宽度不足 60 列时全屏显示）。
- **Web 预览截断。** Mogu Web 中收起的工具卡片仅在文本预览中截断超过 8,192 个 UTF-16 码元的单行，展开详情即可查看全文。
- **声明式工具视图。** 可选摘要卡片会标明来源（`@host` 或插件 ID），点击按需加载只读页面，绝不重新执行工具（TUI 按 `F7` 循环选择可见链接，`Enter` 打开）。原生原始详情（**查看 ↗**）与失败标记始终保留；已启用插件若声明相同后端和工具将覆盖内置卡片，不请求视图的客户端不会收到 `display` 字段。原生 Codex 协作（`codex:worker`）使用唯一的内置 `@host` 模板；Pi Worker（`pi:worker`）无内置视图，需按需启用 `worker.lua` 插件。安装、优先级与声明 DSL 见[Worker 与内置模板](tool-views.zh-CN.md#worker-与内置模板)。

## 从此轮分叉

分叉始终留在原会话的后端，不受下一轮所选模型影响（更换后端请见[选择后端](configuration.zh-CN.md#选择后端)）。

- **触发方式。** 在已保存会话中悬停自己的消息点击 `[从此轮fork]`，或运行 `/fork`（按最新在前列出各轮；对应动作 `app.session.fork`，默认未绑定）。选择后立即执行，无二次确认。
- **Pi 规则。** 要求会话可见、支持分叉且 daemon 已核验历史。空闲时选最后一条消息会复制整个当前分支（即使中止、失败或缺少工具结果）；选更早消息要求该轮回复已完成且所有工具调用均有结果，并在下一条用户消息之前截断。同目录下生成 `[n]<原名>` 兄弟文件。
- **Codex 规则。** 分叉至所选已完成原生轮次结束（含该轮所有工具调用与追加输入），要求归属已核验且 Codex 支持带 `lastTurnId` 的 `thread/fork`。
- **结果与断线。** 新分叉在获得焦点的新标签中以空草稿冷打开，并列于历史中的原会话下方；原标签及其任务、滚动位置与草稿保持不变。轮次运行中、未完成、已过期或缺少写者时会拒绝分叉；创建中途断线时结果未知，请检查历史列表，切勿重试。

## 问卷与对话框

- **扩展对话框（`select`、`confirm`、`input`、`editor`）。** 同时推给所有已连接客户端，**先作答者胜出**，其余客户端或超时后自动清除。TUI 将提问卡片内联显示在滚动对话末尾，不遮挡历史消息：按 `Tab` 暂缓、`Esc` 取消，点击卡片或在空输入框按 `Enter` 继续作答。切换会话会保留已选项与输入内容。
- **`ask_question` MCP 问卷（Pi 与 Codex）。** `mogud` 为每个写者临时注册本机回环 `ask_question` MCP 工具（独立凭据，写者退出或回收即撤销），不改写用户设置。TUI 与 Web 均提供逐题标签页（TUI 用 `←`/`→` 切题）、候选项、`Space` 切换多选（`multiSelect: true`）及自定义「自己输入…」（多选题可与候选项混用；`Enter` 保存本题，`Esc` 退出文本输入）。
- **必须经总结确认页提交。** 即使只有一题，也须在**总结确认**页明确选择**确认提交**后才会把结果返回给工具调用（选中任意题可返回修改；TUI 用 `Shift+↑`/`↓` 滚动长答案；取消则丢弃整批）。结果仅返回原工具调用（单选/文本为字符串，多选为数组），绝不作为新用户消息发送。
- **Codex 审批与原生输入。** Codex 若要求审批 `ask_question`，会先弹出一次性工具调用审批——目录信任不会代为批准，批准调用也不会提交问卷答案（工具超时 24 小时）。Codex 原生 `request_user_input` 仅支持单题阻塞提问（多题请求会被拒绝）。Codex 审批除一次性选项外还可能提供「信任(目录名)」，按精确工作目录跨重启持久化信任；详见 [`mogud.json`](configuration.zh-CN.md#mogudjson) 与[本机 MCP 服务（`ask_question`）](architecture.zh-CN.md#本机-mcp-服务ask_question)。

## 快捷键

下表为默认键位，运行 `/help` 可查看当前生效键位。Windows/WSL 下部分默认键位会调整（如 `Alt+V` 粘贴、`Ctrl+Q` 追加、`Alt+Q` 取回队列、`Alt+P` 上一个模型）。所有键位均可在 `tui.json` 中自定义。

| 范围 | 键 | 动作 |
| --- | --- | --- |
| 输入 | `Enter` | 发送；运行中若路由支持则插话，否则在允许时排队下一轮 |
| | `Alt+Enter` | 支持时追加 follow-up，否则排队下一轮 |
| | `Ctrl+J`、`Shift+Enter` | 换行 |
| | `Ctrl+G` | 在客户端本机用 `$EDITOR`、`$VISUAL` 或 `vi` 编辑草稿（如 `EDITOR='code --wait'`）；失败保留原草稿 |
| | `Esc` | 优先关闭补全/浮层，否则中止当前运行 |
| | `Ctrl+V`（Windows/WSL 为 `Alt+V`） | 从系统剪贴板粘贴（`[imageN]`、`@路径` 或文本） |
| | `Ctrl+C` | 清空输入；空输入连按两次退出客户端 |
| | `Ctrl+C`、`Ctrl+X`（有鼠标选区时） | 再次复制当前选区（优先于清空或退出） |
| | `Alt+↑` | 将排队消息取回输入框 |
| | `Alt+R` | 查询回执、取回保留输入、确认知悉不确定结果或继续暂停队列 |
| | `↑`（空输入） | 回溯已发送消息 |
| | `Tab` | 接受当前补全 |
| 会话 | `Ctrl+N` | 在当前项目新建本地草稿 |
| | `Ctrl+H` | 返回首页，不丢弃草稿也不停止任务 |
| | `Ctrl+R` | 在输入框中打开会话列表（`/resume`），保留草稿 |
| | `Ctrl+↑` / `Ctrl+↓` | 切换到上一个 / 下一个已打开会话 |
| | `Ctrl+D` | 关闭当前标签（任务在后台继续）；仅剩空草稿时退出客户端 |
| | `F2` | 重命名当前会话或侧栏选中项 |
| | （未绑定） | `app.session.fork`：从某一轮分叉（同 `/fork`） |
| 模型 | `Ctrl+L` | 打开模型面板（或点击页脚模型名） |
| | `Ctrl+P` / `Shift+Ctrl+P` | 切换到下一个 / 上一个模型 |
| | `Shift+Tab` | 循环切换思考档位 |
| 视图 | `Alt+H` | 显示/隐藏思考内容 |
| | `Ctrl+S` | 打开设置（同 `/setting`） |
| | `Ctrl+T` | 显示/隐藏内置终端（同 `/terminal`；仅限本机 Unix socket daemon） |
| | `Ctrl+O` | 展开/折叠全部工具卡片 |
| | `PgUp` / `PgDn` | 翻页滚动 |
| | `Ctrl+Home` / `Ctrl+End` | 跳到开头 / 回到最新并跟随 |
| 侧栏 | `Alt+S` | 显示/隐藏侧栏 |
| | `Delete`、`Ctrl+D`、`Ctrl+Backspace` | 侧栏聚焦时删除选中会话（需确认） |
| | `Ctrl+R` | 在 `/resume` 中重命名；「已归档」中 `Ctrl+R` 仅恢复不打开、`Enter` 恢复并打开、`Delete`/`Ctrl+D` 永久删除 |

- **`/` 与 `@` 补全。** 行首 `/` 补全内置命令、插件命令及运行时的后端命令。`@` 补全 daemon 主机上的文件与目录（会话工作目录或项目目录；文件名优先于路径；每次最多显示 50 项）。daemon 最多扫描 20,000 个条目并跳过 `.git`、`node_modules`、`.cache` 和 `.venv`；搜索进行中会阻止 `Tab`/发送键误选旧结果。
- **剪贴板粘贴。** `Ctrl+V`（`app.clipboard.pasteImage`）调用 `wl-paste`（Wayland）或 `xclip`（X11），不可用时回退 OSC 52 文本。图片以 `[imageN]` 附加（删除标记即移除图片；复制的非图片文件转为本机 `@路径` 引用）。消息连同图片须小于 16 MiB 帧上限；发送失败会一并恢复文本与图片。
- **点击看图。** 单击已发送消息中的 `[imageN]` 或助手回复中的本地图片路径（PNG、JPEG、GIF、WebP，不含 HTTP 网址；需已订阅会话，点击时经 `fs.preview` 读取会话目录内文件）。优先使用 Kitty 图形协议，其次按需尝试 `ueberzugpp`（Linux X11 且设置 `DISPLAY`）；均不可用时助手路径按 `linkClick` 处理。
- **内置终端。** `/terminal` 或 `Ctrl+T`（`mogu.terminal.toggle`）切换客户端本机当前项目目录下的 shell（`$SHELL`，缺省 `/bin/sh`）。**仅在**通过私有 Unix socket 连接本机 daemon 时可用（经 TCP、隧道或远端 daemon 一律拒绝）。支持 `floating`（带框浮窗，宽高 40–100%，默认 85%）与 `pane`（替换消息区与输入框）；隐藏期间 shell 持续运行。
- **划选复制与 Markdown。** 左键拖动对话区、详情面板或草稿即可通过 OSC 52 复制（拖过边缘自动滚动；草稿复制合并软折行并保留手动换行；SSH/tmux 可能需 `set -g set-clipboard on`；按住 `Shift` 使用终端原生选区）。助手代码块右上角提供「复制」按钮，保留原始缩进并去掉围栏和自动折行。滚动时最右一列短暂显示不可点击的滚动条。
- **文件与链接。** 点击对话消息中的链接或文件路径按 `linkClick` 执行：`open`（默认：`http`/`https` 用 `xdg-open`/`open` 打开；普通文件在**客户端本机**用 `$EDITOR` / `$VISUAL` / `vi` 打开，忽略 `:行[:列]` 后缀，拒绝目录与网络路径，本机缺失时复制路径）或 `copy`（OSC 52）。

## 斜杠命令

| 命令 | 说明 |
| --- | --- |
| `/new` | 在当前项目新建本地草稿 |
| `/home` | 返回首页 Dashboard |
| `/project` | 在侧栏切换、添加、置顶、重命名或删除项目 |
| `/summary` | 查看当前会话的只读插件摘要 |
| `/resume` | 浏览、搜索、恢复与继续会话（分页与加载说明见下） |
| `/worktree` | 为当前新会话草稿选择已有 Git Worktree，或配置在首次发送时自动创建 |
| `/model` | 打开模型面板（模型、思考档位、Fastmode） |
| `/name [名称]` | 重命名当前会话（省略时弹出输入） |
| `/fork` | 从选定轮次分叉至新标签 |
| `/archive` | 确认归档当前会话（保留原生历史，可在「已归档」恢复） |
| `/delete` | 确认永久删除当前会话的全部原生历史与 Codex 子线程 |
| `/close` | 关闭当前标签（运行中任务继续在 daemon 执行） |
| `/compact [说明]` | 压缩上下文（Pi 支持可选说明；Codex 不接受参数） |
| `/abort` | 中止当前运行 |
| `/setting [分组]` | 打开客户端设置（`appearance`、`dashboard`、`quota`、`terminal`、`plugins`、`connection`、`backend-tools`） |
| `/terminal` | 显示/隐藏内置终端（仅本机 Unix socket daemon；无参数） |
| `/reload` | 重载当前对话所在 daemon 的插件与热设置（见[重载](plugins.zh-CN.md#重载)） |
| `/help` | 查看当前生效的快捷键与斜杠命令 |
| `/quit` | 退出客户端（daemon 与任务继续运行） |

- **恢复列表与按需加载（`/resume`）。** 分组覆盖「当前项目」「全部项目」「已归档」及各后端实例（`Tab`/`Shift+Tab` 保留筛选词）。列表每页加载 20 条（侧栏默认 5 条 + 「加载更多」/「收起」）；筛选跨全部页面匹配标题、首条消息、目录与 ID。已归档项按 `Enter` 恢复并打开、`Ctrl+R` 仅恢复不打开，或按 `Delete`/`Ctrl+D` 永久删除。对话初始加载 ≤64 KiB / 100 条，滚近顶部预取 ≤256 KiB / 256 条，延后的超大条目滚动临近时按需加载（等待时显示紧凑卡片；加载失败时 TUI 重开标签或 Web 点击「重试」）。
- **插件命令。** 通过 `/<cmd> [参数]`、`/<id>.<cmd>` 或保留的旧写法 `/plugin:<id>.<cmd>` 调用 daemon [Lua 插件](plugins.zh-CN.md)命令（草稿中也可用）。优先级为 **内置命令 > 插件命令 > 后端命令**（短名冲突时须用 `/<id>.<cmd>`）；其他未知 `/命令` 原样交给 Pi。

## 客户端设置

通过 `/setting [分组]`（TUI 快捷键 `Ctrl+S`）或底栏齿轮 `󰒓` 打开设置；Web 端提供分组弹窗（含侧栏模块拖拽排序）。

- **TUI 导航。** 分组包括 `appearance`、`dashboard`、`quota`、`terminal`、`plugins`、`connection`、`backend-tools`。用 `←`/`→` 或 `Shift+Tab`/`Tab` 切换分组，`Enter` 切换或进入子列表，`Esc` 返回或关闭。浏览主题时实时预览（`Enter` 保存、`Esc` 恢复）；首页布局先写入草稿直至 `Ctrl+S` 保存；悬浮终端宽高可用 `[`/`]` 或 `Enter` 以 5% 步进调整。
- **客户端本地 vs daemon 全局。** `appearance`、`dashboard`、`terminal`、`connection` 中的书签/别名/关注以及各客户端插件卡片与侧栏显隐保存在本地（TUI 存 `tui.json`，Web 存浏览器存储）。插件启停（`plugins`）、内置[套餐额度](configuration.zh-CN.md#套餐额度与账号)总开关与来源（`quota`）以及后端禁用工具（`backend-tools`）保存在 daemon 状态目录（`mogud.json`、`plugin-usage.json` 与 `backend-tools.json`），对同一 daemon 的所有客户端生效。
- **后端工具（`backend-tools`）。** 按后端实例禁用工具（宽屏 TUI 左栏选实例、右栏切工具；窄屏独立展开），在**下次启动写者**时生效（包括重开已回收会话，不影响运行中的写者）。Pi 支持建议项或区分大小写的精确工具名（如 `mcp__mogu__ask_question`，不支持通配符；撤销不覆盖 Pi 启动参数）；Codex 提供 5 个原生开关（`web_search`、`update_plan`、`request_user_input`、`view_image` 及同时控制 `exec_command` 与 `write_stdin` 的 `shell_tool`）。该选项仅作工具过滤，不是安全沙箱。

## 客户端配置 tui.json

位于客户端主机的状态目录（默认 `~/.config/mogu/tui.json`，并发写入通过 `tui.json.lock` 串行化）。保存单个设置时保留其余键值；无效值会在启动时提示并回退默认。

```json
{
  "theme": "gradient-classic",
  "sidebarPosition": "left",
  "dashboard": [{"id": "worktree"}, {"id": "weekly-activity", "hidden": true}],
  "dashboardWelcome": "",
  "hiddenPluginSidebar": ["todo.tasks"],
  "language": "en",
  "linkClick": "open",
  "messageStyle": "style2",
  "terminalMode": "floating",
  "terminalWidth": 85,
  "terminalHeight": 85,
  "keybindings": {
    "app.session.new": "ctrl+n",
    "tui.input.newLine": ["ctrl+j"],
    "app.thinking.toggle": [],
    "mogu.terminal.toggle": "f12"
  }
}
```

**用户可编辑偏好：**

| 键 | 默认值 / 可选值 | 说明 |
| --- | --- | --- |
| `theme` | `"gradient-classic"` | 20 套内置配色加 `"random"`（每次启动随机选取一次）；兼容旧别名。 |
| `sidebarPosition` | `"left"` / `"right"` | 侧栏位置。 |
| `dashboard` | 内置默认顺序 | `{"id", "hidden"}` 数组；支持内置组件 ID、`card:<plugin>.<card>` 与 `meter:quota`。 |
| `dashboardWelcome` | `null`（默认文字） | 自定义首页欢迎语；`""` 隐藏标题。 |
| `hiddenPluginSidebar` | `[]` | 本地隐藏的插件侧栏完整 ID 数组（如 `["todo.tasks"]`）。 |
| `language` | `"en"` / `"zh"` | 仅改变 Mogu 客户端界面文字；省略或无效时依次按 `LC_ALL`、`LC_MESSAGES`、`LANG` 中首个非空值判断（`zh*` 为中文，其余英文）。 |
| `linkClick` | `"open"` / `"copy"` | 点击对话消息中的链接或文件路径时的动作。 |
| `messageStyle` | `"style1"` / `"style2"` / `"style3"` | 默认 `style2`（无边框柔和底色）；`style1` 带边框和 `│`/`└` 工具引导线；`style3` 带左侧归属标记、卡片底色用户气泡与 `│`/`└` 引导线。内容栏居中宽度：110..180 列（≤110 占满，其余 `110 + 80%` 超出宽度，上限 180）。 |
| `terminalMode` | `"floating"` / `"pane"` | 内置终端布局（带框浮窗或替换消息区与输入框）。 |
| `terminalWidth`、`terminalHeight` | `85`（`40`–`100`） | 悬浮终端占 TUI 宽高的整数百分比。 |
| `keybindings` | 见 [`defaults.json`](../internal/tui/config/defaults.json) | 动作名到键字符串或键数组的映射（`[]` 解绑）。 |

**客户端自动维护的持久化键**（经界面更新；绝不存放凭据，凭据存于 `daemon-tokens.json`）：

| 键 | 说明 |
| --- | --- |
| `lastDaemon` | 上次连接的 daemon 键（`local` 或规范化 `ws://`/`wss://` 地址），用于未设 `--url` 与 `MOGU_URL` 时自动重连。 |
| `daemonBookmarks` | 已保存的远端 `ws://`/`wss://` daemon 地址列表（不含凭据、查询参数或片段）。 |
| `daemonAliases` | daemon 键（`local` 或规范化地址）到显示名称的映射（≤40 字符，禁止控制和格式字符）。 |
| `daemonFollowAtStartup` | 启动时自动关注活跃会话的 daemon 键列表（`local` 或已保存并配对的地址）。 |
| `routeThinking` | 按 daemon、实例、提供方和模型记住的思考档位。 |
| `routeSpeed` | 按 daemon、实例、提供方和模型记住的 Codex 服务档位速度覆盖（选择 `auto` 时删除该项）。 |
| `modelGroup` | `/model` 面板上次使用的后端分组筛选（`""` 表示全部，否则为后端 ID）。 |
