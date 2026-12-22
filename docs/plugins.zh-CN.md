# Lua 插件

[English](plugins.md) · [文档导航](../README.zh-CN.md#文档) · [工具视图与 Worker](tool-views.zh-CN.md) · [通知](notifications.zh-CN.md) · [协议](protocol.zh-CN.md)

启用的 Lua 插件只在 `mogud` 中运行（`gopher-lua`，Lua 5.1），TUI 和 Web 原生渲染同一份数据。插件可处理轮次事件与斜杠命令、持久化 JSON 状态、发布首页和侧栏卡片、注册会话摘要、按需打开只读视图，或声明工具视图和用量规则。默认看摘要、按需取详情的设计思路见[插件 UI 设计](design/plugin-ui.zh-CN.md)。

内置套餐额度独立于 Lua 插件，在[套餐额度与账号](configuration.zh-CN.md#套餐额度与账号)中单独管理。

## 示例插件

仓库在 `examples/plugins/` 下提供 7 个相互独立的示例，可按需任选启用：

| 示例 | 命令 | 作用 |
| --- | --- | --- |
| [`todo.lua`](../examples/plugins/todo.lua) | `/todo <内容>`、`/todo_clear [done]` | 首页和侧栏共享的 daemon 级待办清单（见[共享待办 Todo](#共享待办-todo)）。 |
| [`code-fast.lua`](../examples/plugins/code-fast.lua) | `/fast`、`/fast normal`、`/fast fast`、`/fast ultrafast` | 校验参数，向当前会话发送一次命令。 |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | `/review [重点]`、`/debug <日志>`、`/handoff [下一步]` | 评审改动、排障与交接的编码提示词模板。 |
| [`context.lua`](../examples/plugins/context.lua) | [`/context`](#命令面板与快照)（绑定 `header.ctx_stat`） | 运行中或冷会话（Pi 与 Codex）的只读上下文分析 Modal。 |
| [`worker.lua`](../examples/plugins/worker.lua) | — | 声明式 Pi Worker 批次卡片、按需任务 Inspector、会话摘要与用量投影（见[启用 Pi Worker](tool-views.zh-CN.md#启用-pi-worker)）。 |
| [`updatePlan.lua`](../examples/plugins/updatePlan.lua) | — | 声明式 Pi `update_plan` 只读任务清单会话摘要（见[摘要来源](tool-views.zh-CN.md#优先级与摘要来源)）。 |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | — | 通过 `mogu.http.post` 发送后台 Telegram 通知（见[通知](notifications.zh-CN.md)）。 |

**使用 `/fast`。** 按下方步骤把 `todo.lua` 换成 `code-fast.lua`，启用 `code-fast`。当前会话须已在运行且可写。Mogu 不检查后端类型或命令列表，不识别 `/fast` 的后端可能把它当作普通提示词。插件不修改 Mogu 的 Fastmode 设置。参数不合法时只提示用法，不发送。短名冲突时可输入 `/code-fast.fast ultrafast`，实际转发 `/fast ultrafast`。

## 安装并启用

1. **检查源码。** 只在 daemon 主机安装可信代码。`mogud` 只加载 `<状态目录>/plugins/<id>.lua` 或 `<状态目录>/plugins/<id>/init.lua`，两者不可共存。[状态目录](configuration.zh-CN.md#状态目录与安全)（`0700`）、`plugins/`（`0700`）与源码（`0600`）必须归 daemon 用户所有且组及其他用户不可写；拒绝符号链接，单个源码上限 64 KiB，且不从项目目录或 `add-ons/` 加载插件。
2. **复制示例。** 在仓库根目录运行（若设置了 `MOGU_STATE_DIR` 请替换为实际路径），不覆盖已有文件或符号链接：

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/todo.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/todo.lua "$dest"
   fi
   ```

3. **启用插件。** 在 TUI 中打开 `/setting plugins` 或在 Web 中打开「设置 → 插件」，选中插件并开启启用开关（立即生效，无需手动重载）。也可以将插件 ID（最多同时启用 16 个）加入 [`mogud.json`](configuration.zh-CN.md#mogudjson) 的 `plugins` 列表，然后[重载](#重载)或重启 `mogud`。

Mogu 不会自动安装或启用 `worker.lua`；安装步骤及用 `{"worker":{"toolViews":false}}` 关闭其工具视图见[启用 Pi Worker](tool-views.zh-CN.md#启用-pi-worker)。

## 共享待办 Todo

安装并启用 [`todo.lua`](../examples/plugins/todo.lua) 后，输入 `/todo 更新使用手册`。同一台 daemon 的所有客户端共享这份清单，最多 8 条单行任务（含已完成项），每条上限 180 字节。

- **连续添加。** 单独输入 `/todo` 或成功添加一条后，输入框会预填 `/todo `（含末尾空格）；继续输入下一条回车即可，清掉前缀即可回到普通对话。
- **勾选、恢复与删除。** 点击任务可在首页和侧栏同步切换完成/未完成状态（清空后首页提示添加方式，侧栏条目隐藏）。悬停任务行点击行尾叉号（窄屏 Web 可用 **… → Delete task**）会立即对所有客户端删除该任务，即使未完成。
- **清空清单。** `/todo_clear` 清空全部任务；`/todo_clear done` 只移除已完成项并保留其余顺序。两者都作用于该 daemon 的全部客户端且不可撤销。
- **草稿与路由。** 勾选、恢复和删除均保留未发送草稿。侧栏操作发往工作区 daemon，斜杠命令发往当前对话所在的 daemon。
- **客户端显隐。** 在「设置 → 插件 → Todo」可按客户端独立切换「首页」和「侧栏」（默认都开启；全部隐藏后命令仍可用；在「设置 → 首页」调整卡片顺序）。
- **daemon 覆盖与持久化。** 若在 `plugins/config.json` 的 `"todo"` 分组中将 `dashboard` 或 `sidebar` 设为 `false`，会从 daemon 端跳过对应注册；改为 `true` 并 `/reload` 可恢复开关。数据保存在 `plugin-data/todo.json`，跨重载、停用重开和重启保留（早期无完成标记的条目按未完成载入）。该清单与 Pi 的 `update_plan` 无关。

## 生命周期与管理

- **元数据表。** 插件文件须返回一个表，必填与文件名匹配的 `id`（`[a-z][a-zA-Z0-9_-]{0,31}`）和非空白的 `description`（≤512 字节）；可选键包括 `descriptionZh`（≤512 字节）、`name`（≤96 字节，默认用 `id`）、`version`（1–48 个字符，匹配 `[0-9][0-9A-Za-z.+_-]{0,47}`）、`onLoad` 与 `onUnload`。字符串须为单行可打印字符，拒绝未知键。设置页区分磁盘版本与运行版本，即使版本号不变也能检测源码或配置变化。
- **无库 AST 发现。** 即使插件未启用，列出插件时也会在独立的无库、无宿主数据、无 API 的 VM 中求值顶层声明；AST 检查将顶层限制为局部常量、表、局部函数和末尾 `return`（禁止顶层调用与循环），绝不执行钩子。[`mogud doctor`](configuration.zh-CN.md#mogud-doctor) 仅检查 Lua 语法编译，不验证元数据或 `onLoad`。
- **生命周期。** 启用时在新 VM 中重新求值顶层声明，并在可选的 `onLoad(mogu)` 中完成全部注册；仅当 `onLoad` 和首次渲染都成功后，`mogud` 才发布该插件。可选的 `onUnload(mogu)` 在替换、停用或正常关闭时调用，阶段只读（不能保存状态）。
- **启用与停用。** 在 TUI 的 `/setting plugins`（宽屏双栏、窄屏分页；`↑`/`↓` 移动，`Enter` 或点击进入详情但不切换开关，`Esc` 返回，`r` 仅刷新列表不重载）或 Web「设置 → 插件」中管理。切换启用开关会立即写入 `mogud.json` 的 `plugins` 列表，只启停该插件并对所有客户端生效；其他插件 VM 不受影响，停用会清空内存状态。面板不能编辑 Lua 源码或 `plugins/config.json`。
- **客户端显隐。** 在插件详情中逐项切换首页卡片或侧栏条目，空卡片也可设置。显隐保存在本机（TUI 写入 `tui.json`，Web 存于当前浏览器），不会停用插件，重开插件后沿用已保存的顺序和显隐。

## 插件配置

所有插件共用私有文件 `<状态目录>/plugins/config.json`（归 daemon 用户所有、权限 `0600`、禁止符号链接、上限 64 KiB）。顶层是以合法插件 ID 为键的 JSON 对象，每个值都是对象（严格 JSON：允许嵌套对象、数组、字符串、有限数字和布尔值，拒绝 `null` 与重复键）：

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- **通过 `mogu.config` 读取。** 从 `onLoad` 起，`mogu.config` 为插件提供自身分组的独立副本（JSON 数组转为从 1 开始的 Lua 数组；文件或分组缺失时返回 `{}`）。修改后须重载；启用插件时也会读取最新文件。客户端协议不能读写该文件，启用列表另存于 `mogud.json`。
- **宿主键 `toolViews` 与错误处理。** 宿主识别 `"toolViews": false`，用来跳过该插件的声明式工具视图、用量规则和摘要来源，同时保留其他功能；插件自有配置键（如 `tg_token`）由插件自行校验。JSON、结构或权限错误会阻止重载：已加载插件保留旧 VM，但无法再读取自身分组的插件会停止发送 HTTP 请求；此时仍可停用插件。

## 插件持久化

`mogu.state.read()` 从 `<状态目录>/plugin-data/<id>.json`（`0600`、禁止符号链接）读取插件自有 JSON 对象的独立副本（初始为 `{}`）。命令、卡片操作和事件回调中可调用 `mogu.state.save(table)` 暂存完整替换，同次回调的后续读取及卡片渲染都能看到更新；请在每次回调开头读取状态，避免失败的写入残留在 Lua 全局变量里。

- **数据结构与只读阶段。** 编码后的状态上限 64 KiB、最大嵌套深度 32；根键必须为字符串，嵌套值支持对象、从 1 开始的连续数组、UTF-8 字符串、有限数字和布尔值（禁止循环引用、稀疏数组和混合键）。`onLoad`、`render` 与 `onUnload` 阶段只读。
- **原子提交与修复。** 回调及全部卡片渲染成功后，`mogud` 先原子替换数据文件再发布新卡片；写入失败则保留旧文件和原发布内容。损坏或权限不安全的文件会被拒绝——请先停掉 `mogud` 并核对备份后再修复。

## 重载

- **单独重载。** 在「设置 → 插件」（查看跨机客座对话时请先核对显示的主机名）中选择已启用插件并点击「重新加载插件」，只重新加载其源码和 `plugins/config.json` 分组，不影响其他插件。
- **全局重载。** 在 TUI 或 Web 执行不带参数的 `/reload`（作用于当前对话所在 daemon 及其全部客户端，不新建会话），或在主机上发送 `SIGHUP`（核实 `daemon.json` 中的 PID 后执行 `kill -HUP <pid>`），或重启 `mogud`。没有文件监听。
- **热重载范围。** `mogud` 重读并校验整个 `mogud.json`，但仅热应用 `planUsage`、`plugins`、已启用插件源码、`plugins/config.json` 和 `handoff.maxBytes`。监听地址、后端、`pluginHttpProxy` 与程序升级均需重启；信任列表在每次审批时重读；不重载 Pi、Pi 扩展和 `tui.json`。
- **失败保护。** 重载成功会启动新 VM（清空 Lua 全局变量，`plugin-data` 保留）并卸载未列出的插件。`mogud.json` 无效时不改动任何运行状态。单个插件加载失败时保留其旧 VM（若有）并仅报告脱敏故障类型（不含原始 Lua 报错），其余插件正常更新。启动时的插件加载失败只记日志，不阻塞 `mogud` 启动。

## 事件与命令

- **事件。** 在 `onLoad` 中用 `mogu.on(name, fn)` 注册事件处理函数（每种事件每插件最多一个），支持 `turn.completed`、`turn.failed`、`turn.cancelled`、`input.required` 和 `approval.required`。默认回调仅收到 `event`、`backend` 与 `logicalId`（不含提示词、回复或凭据）。按事件改用 `mogu.on(name, fn, { payload = true })` 后，回调会额外获得 v1 事件表 `e.payload`（含会话正文，见[通知事件格式](notifications.zh-CN.md#事件格式)），并允许在本次回调内最多调用一次 `mogu.http.post`。每个订阅插件各得独立副本，事件经插件有界队列派发（队列满时丢弃新事件）。
- **命令与操作。** 在 `onLoad` 中最多注册 16 个命令（`mogu.command(name, fn[, opts])`）及另计最多 16 个私有卡片操作（`mogu.action(name, fn)`）。命令名区分大小写，为 1–32 个任意文字的字母、数字、`_` 或 `-`；插件 ID 须匹配 `[a-z][a-zA-Z0-9_-]{0,31}`；卡片、侧栏和摘要名须匹配 `[a-z][a-z0-9_-]{0,31}`。通知、草稿与打开的视图仅返回给发起者（不自动发送也不重试），共享卡片则同步更新给所有客户端。
- **上下文限制。** `ctx.args` 上限 4096 字节、`ctx:notify(text)` 上限 1024 字节、`ctx:set_editor(text)` 上限 8192 字节（UTF-8，控制字符仅允许 LF 和制表符）。结果方法只在本次命令或操作回调执行期间有效（不可在 `render` 中或事后复用）。
- **转发原生命令。** 只有用户显式输入的斜杠命令可调用一次无参数的 `ctx:forward_native()`，请求客户端按用户原参数转发[同名原生命令](protocol.zh-CN.md#插件命令与-dashboard-卡片)。Lua 不能指定替代文本，也不能与 `ctx:notify`、`ctx:set_editor` 或 `ctx:open` 混用。卡片操作和宿主绑定不能转发。提交失败时客户端提示错误，不自动重试。
- **优先级与路由。** 协议线上的命令始终为 `<id>.<命令>`。优先级为：客户端内置命令 > 插件命令 > 后端命令。两个插件注册同名命令时，短名 `/<命令>` 不会发出，请改用 `/<id>.<命令>`。当前连接内已卸载的命令仍不会误发为提示词，直到重连。旧写法 `/plugin:<id>.<命令>` 仍受支持且始终保留。

## 命令面板与快照

- **只读面板。** 在命令或私有操作中，每次调用最多执行一次 `ctx:open({ kind = "modal", title = "...", blocks = { ... } })`（`kind` 取 `"modal"` 或 `"inspector"`，非空块编码后 ≤256 KiB）。视图为仅发起者可见的只读快照，页签切换与折叠均在本地完成，不支持按钮、回调或实时订阅。
- **标题栏绑定。** 在 `onLoad` 中可调用一次 `mogu.bind("header.ctx_stat", { command = "context" })`（须在 `onLoad` 结束前注册该本地命令）。多个运行中插件声明时按插件 ID 字典序最小者生效，其余命令仍可用全名调用。点击 TUI 标题栏上下文控件或 Web 上下文用量数字会调用当前绑定（未绑定或失败时回退为内置用量，不改动草稿）。
- **使用 [`context.lua`](../examples/plugins/context.lua)。** 支持运行中或冷会话的 Pi 与 Codex，无需 Pi 扩展。运行 `/context`（或点击标题栏用量入口）可浏览概览、工具与历史页签（TUI 用 `Tab`，工具页用 `↑`/`↓`、`Enter`、`Esc`）。顶部显示后端最近读数（`unknown` 表示无读数或已失效，`0` 是真实读数，超窗显示警告）。持有完整且校验通过的 Pi 原生记录分支时，概览按类别估算已记录上下文（约 4 字符/token，回放预算 8192 条 / 8 MiB），否则回退为投影历史估算。`partial` 标示跳过、过滤或触顶的数据；非零累计缓存读写在历史页单独展示，不计入上下文用量。

仅 `mogu.command` 可通过第三个选项表申请快照（事件、卡片操作和客户端均不可指定）；不认识的选项会拒绝加载插件。三种模式均在 1.5 秒读取预算内校验活跃订阅、匹配的 `bindingEpoch` 与历史读取权限，会话换代时丢弃结果：

| 选项 | 数据来源与预算 | `ctx.data` 内容 | `ctx.unavailable` |
| --- | --- | --- | --- |
| `{ snapshot = true }` | 支持 `PluginSnapshot` 的运行中写者（1.5 秒；不启动写者） | 扩展返回的 JSON 对象 | `no_session`、`not_live`、`unsupported`、`unavailable` |
| `{ snapshot = "session" }` | daemon 内存投影（1.5 秒；不发后端请求、不读文件） | 仅数字与清洗后的标签 | `no_session`、`unavailable` |
| `{ snapshot = "context" }` | 同 `"session"` + 校验通过的 Pi 分支回放（8192 条 / 8 MiB） | `"session"` 字段 + 可选 `recorded` | `no_session`、`unavailable` |

- **`{ snapshot = true }`（`SnapshotExtension`）。** 向已处于运行中的会话写者查询扩展数据，并在调用前后均核验绑定身份；绝不启动或恢复写者。
- **`{ snapshot = "session" }`。** 提供 `driver`、`phase`（`live` 或 `cold`）、`model`、`usedTokens`、`contextWindow`、`contextPercent`、`cacheRead`、`cacheWrite`、`groups.user` / `groups.assistant` / `groups.thinking` / `groups.tool` / `groups.other`（均为 `{count, tokens}`）、`tools[]`（`{name?, count, tokens, errors, running}`，最多 64 个有名条目外加无名汇总）及 `partial`。不含任何 ID、路径、提示词、参数或输出。
- **`{ snapshot = "context" }`。** 当完整且校验通过的 Pi 分支在预算内时额外附带可选 `recorded` 对象：`categories`（`system`、`instructions`、`skills`、`tools`、`user`、`assistant`、`thinking`、`calls`、`output`、`extensions`、`compacted`、`other`）、`tools[]`（最多 64 条工具定义 `{name, description?, tokens}`）以及独立的 `partial`。`recorded` 缺失属于正常情况；`description`（尽力过滤、折叠空白并截断至 512 字节）是不可信的纯文本，切勿当作指令执行，也不要复制到提示词、通知或共享/持久化数据中。

## 会话摘要

只要有插件注册了摘要，TUI（`` 或 `/summary`）和 Web 就会在会话标题栏最右侧显示摘要图标，草稿页也不例外。面板默认不固定且各区块展开，仅在打开时拉取和刷新，每个区块可独立折叠。悬停（触屏轻点）可固定或取消固定：点外部只收起未固定面板，标题栏图标可隐藏并重开已固定面板而不取消固定，按 `Esc` 不关闭。各会话的固定与折叠状态仅存在内存中。TUI 中可用 `Alt+PgUp` / `Alt+PgDown` 翻阅长摘要。

在 `onLoad` 中最多调用 8 次 `mogu.summary.register(name, spec)`（名称唯一、单行 `title` ≤128 字节），并从 Lua `render(ctx)` 和声明式 `source` 中**二选一**。可选 `emptyText`（非空白单行 ≤128 字节）在无数据时保留占位；`countRows = true` 显示列表总行数（含省略行，空时显示 `0`）。

- **声明式 `source` 与 [`updatePlan.lua`](../examples/plugins/updatePlan.lua)。** 在 Go 中直接对最新匹配的工具调用求值，原始工具数据不经过 Lua（`"toolViews": false` 会禁用它，见[摘要来源](tool-views.zh-CN.md#优先级与摘要来源)）。`updatePlan.lua` 将 Pi `update_plan` 映射为 `PLAN` 清单（`✓`、`[loading]`、`☐`，无数据时显示 `Empty`）。仅当列表每一行都只有正文与上述三种精确标记、无操作且无嵌套块时，客户端才渲染为只读清单，并只对未截断的单清单摘要卡片显示完成进度。
- **Lua `render(ctx)` 示例（`turns.lua`）。** `render(ctx)` 接收 `ctx.logicalId` 和 `ctx.session`（同 `{ snapshot = "session" }` 统计），可读状态但不能保存状态或绑定点击，沿用首页卡片预算；返回 `{}`、报错或超限时略过该卡片：

```lua
return {
  id = "turns", name = "Turns", version = "1.0.0",
  description = "Count user messages in the current session.",
  onLoad = function(mogu)
    if not mogu.summary then return end
    mogu.summary.register("messages", {
      title = "User messages",
      render = function(ctx)
        local s = ctx.session
        return {{kind = "text", text = tostring(s.groups.user.count) .. (s.partial and " (partial)" or "")}}
      end,
    })
  end,
}
```

## 首页与侧栏卡片

在 `onLoad` 中注册常驻卡片，提供名称、字面标题和返回连续块数组的无参 `render`（返回 `{}` 隐藏卡片但保留设置开关；不可返回裸字符串或 `nil`）。

| 注册方法 | 每插件上限 | 标题 | Lua 输入预算 | 编码后每卡上限 |
| --- | --- | --- | --- | --- |
| `mogu.dashboard.register` | 8 | 128 字节 | 16 KiB | 24 KiB |
| `mogu.sidebar.register` | 2 | 64 字节，单行 | 8 KiB | 16 KiB |

每次事件、命令或操作后，`mogud` 会一起重绘该插件的全部卡片；任何非法块、报错或超限都会使本次操作失败，保留旧卡片和旧状态。

- **块类型。** 用户字面输入用 `text` 或带样式的 `spans`，仅对可信格式用 `markdown`，用 `section` 分组、`list`（`rows`）列项、`table` 展示等宽字符串矩阵（侧栏不支持），`tabs` 仅限 Modal/Inspector。`meter` 块包含 `label`、0–100 的数值 `percent` 和可选 Unix 毫秒 `resetAt`，内联显示且无悬停浮层（需要详情请加点击操作）。
- **操作。** 按钮或列表行的 `on.click` 绑定一个本地 `command` 或私有 `action`（`mogu.action(name, fn)`）。行点击须带标签；每行另支持最多 8 个次要 `actions` 和布尔 `checked` 复选框。请提供同级唯一的稳定键，并用内部 ID 作 `args`（勿用行号）；`mogud` 会拒绝过期点击。

**侧栏操作示例（`hello.lua`）。** 点击 **Greet** 触发私有操作 `greet`（不会注册 `/greet` 命令）并打开只读 Inspector：

```lua
return {
  id = "hello", name = "Hello", version = "1.0.0",
  description = "Open a greeting from the sidebar.",
  descriptionZh = "从侧栏打开问候语。",
  onLoad = function(mogu)
    mogu.action("greet", function(ctx)
      ctx:open({kind = "inspector", title = "Hello", blocks = {
        {kind = "text", text = "Hello!"}
      }})
    end)
    mogu.sidebar.register("welcome", {
      title = "Hello",
      render = function()
        return {
          {kind = "button", label = "Greet", on = {click = {action = "greet"}}}
        }
      end
    })
  end
}
```

**首页仪表与持久化示例（`counter.lua`）。** 点击 **+1** 或运行 `/counter.add` 递增同一持久化计数器，达到 100% 后按钮隐藏：

```lua
return {
  id = "counter", description = "Count up to four steps.",
  onLoad = function(mogu)
    mogu.command("add", function()
      local data = mogu.state.read()
      data.count = math.min(4, (data.count or 0) + 1)
      mogu.state.save(data)
    end)
    mogu.dashboard.register("steps", {
      title = "Build",
      render = function()
        local count = mogu.state.read().count or 0
        local blocks = {{kind = "meter", label = "Steps", percent = count * 25}}
        if count < 4 then
          blocks[2] = {kind = "button", label = "+1", on = {click = {command = "add"}}}
        end
        return blocks
      end
    })
  end
}
```

声明式工具卡片、按需任务 Inspector 与工具用量投影（`mogu.tools.register` 与 `mogu.tools.usage`）见[工具视图与 Worker](tool-views.zh-CN.md)。

## 执行、HTTP 与安全限制

- **沙箱与预算。** 每个插件独立一个 VM（最多启用 16 个），一次执行一个回调，每种事件一个处理函数，每个插件拥有容量 32 的任务队列（满时丢弃新事件）。加载含首次渲染合计限时 100 ms，每次回调含其全部卡片渲染合计限时 100 ms；报错或超时不会导致 `mogud` 退出。顶层求值后仅开放基础函数（`assert`、`error`、`ipairs`、`next`、`pairs`、`select`、`tonumber`、`tostring`、`type`、`_VERSION`）、安全子集的 `string`（`byte`、`char`、`len`、`lower`、`reverse`、`sub`、`upper`）和 `math`（移除 `math.randomseed`）——禁止 `os`、`io`、`require`、`load`、`debug`、shell、模式匹配，且除 `mogu.http.post` 外不能联网。
- **HTTP 目标与代理（`mogu.http.post`）。** `mogu.http.post(url, { json = table })` 仅在以 `{ payload = true }` 注册且当前带有 `e.payload` 的事件回调内生效，每次回调最多一次（其他场景返回 `false`）。`url` 须为绝对 `https://` 地址（≤4096 字节，无用户信息与片段），且实际拨号 IP 必须为公网地址——拒绝回环、私网、链路本地、保留地址以及非点分数字主机（如 `127.1`、`0x7f000001`），并忽略环境代理变量。在 [`mogud.json`](configuration.zh-CN.md#mogudjson) 设置 `pluginHttpProxy` 后，所有插件请求改经该代理发出（要求 ASCII 主机名；由代理解析并拨号，`mogud` 不再校验目标 IP）。
- **HTTP 投递与取消。** 请求以异步 JSON `POST` 发送（64 容量发送队列、2 个工作协程、10 秒超时、256 KiB 请求体上限；不返回响应、不重试、不跟随重定向；失败日志不含 URL 与正文）。停用插件或改动其源码、`plugins/config.json` 分组时，会取消已排队和进行中的请求，且变更前开始的轮次不再投递。投递与代理排障见[通知](notifications.zh-CN.md)。
- **信任边界。** 插件是可信本地代码，并非内存沙箱。启用前务必审查源码：任意已启用插件均可读取自身 `plugins/config.json` 分组中的全部值（含凭据）、接收 `{ payload = true }` 事件的会话正文、向任意公网 HTTPS 地址发送 POST，并将读到的数据写入持久化状态。没有按插件细分的能力权限。所有已认证客户端都能看到已发布的卡片并调用命令——切勿在卡片、通知、日志或待办数据中存放凭据。
