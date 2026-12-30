# Lua 插件

[文档](../README.md#文档) · [工具视图与 Worker](tool-views.zh-CN.md) · [通知](notifications.zh-CN.md) · [English](plugins.md)

Lua 插件只在后台服务（`mogud`）中运行（`gopher-lua`，Lua 5.1），终端（TUI）与 Web 原生渲染同一份数据。启用现成示例即可获得共享待办、开发提示词模板、Pi Worker 视图或 Telegram 通知；插件开发者也可编写事件回调、斜杠命令、侧栏卡片、会话摘要与声明式工具视图。

内置套餐额度独立于插件，在[套餐额度与账号](configuration.zh-CN.md#套餐额度与账号)中管理。

## 示例插件

仓库在 `examples/plugins/` 下提供 4 个相互独立的示例，按需任选启用（Mogu 绝不自动安装或启用任何插件）：

| 示例 | 何时选用 / 作用 | 命令 |
| --- | --- | --- |
| [`todo.lua`](../examples/plugins/todo.lua) | 多客户端共享的侧栏待办清单（见[共享待办 Todo](#共享待办-todo)）。 | `/todo <内容>`、`/todo_clear [done]` |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | 评审改动、排障与交接的提示词草稿模板（内置 `/handoff` 优先，故用全名 `/devFlow.handoff`）。 | `/review [重点]`、`/debug <日志>`、`/devFlow.handoff [下一步]` |
| [`worker.lua`](../examples/plugins/worker.lua) | 为 Pi Worker 增加批次卡片、按需任务详情页与实时用量（见[启用 Pi Worker](tool-views.zh-CN.md#启用-pi-worker)）。 | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | 后台发送 Telegram 轮次与审批通知（见[通知](notifications.zh-CN.md)）。 | — |

示例命令只填写草稿或更新清单，绝不替你向模型发送消息。

## 安装并启用

在运行 `mogud` 的主机上操作。插件只从[状态目录](configuration.zh-CN.md#状态目录与安全)下加载（默认 `~/.config/mogu`，可用 `MOGU_STATE_DIR` 或 `--state-dir` 指定），不从项目或 `add-ons/` 加载。目录和文件须归服务用户所有，不能是符号链接或允许组、其他用户写入。建议目录用 `0700`、文件用 `0600`；配置和持久化数据不能给其他人任何权限。

| 路径 | 用途与限制 |
| --- | --- |
| `<状态目录>/plugins/<id>.lua` 或 `<状态目录>/plugins/<id>/init.lua` | 插件源码（不可共存，单个 ≤64 KiB）。 |
| `<状态目录>/plugins/config.json` | 共享私有配置（可选，≤64 KiB，见[插件配置](#插件配置)）。 |
| `<状态目录>/plugin-data/<id>.json` | 由 `mogud` 维护的单插件持久化状态（≤64 KiB）。 |
| `<状态目录>/mogud.json`（`plugins`） | 已启用插件 ID 列表（最多同时启用 16 个）。 |

下面以共享待办为例。安装其他示例时，把第一行 `id=todo` 换成对应的 ID（如 `id=worker` 或 `id=tgNotify`）。

1. **审查源码。** 插件是可信本地代码，启用前先阅读脚本。
2. **复制脚本。** 在仓库根目录执行。若服务用 `--state-dir` 指定了目录，先把 `state_dir` 改成该路径。已有同名脚本或目录时，先检查已安装的版本，不要覆盖。

   ```sh
   id=todo
   state_dir="${MOGU_STATE_DIR:-$HOME/.config/mogu}"
   dir="$state_dir/plugins"
   dest="$dir/$id.lua"
   if [ -L "$state_dir" ] || [ -L "$dir" ] || [ -e "$dest" ] || [ -L "$dest" ] ||
      [ -e "$dir/$id" ] || [ -L "$dir/$id" ]; then
     echo 'Check existing paths before installing.' >&2
   else
     install -d -m 0700 "$state_dir" "$dir" &&
       install -m 0600 "examples/plugins/$id.lua" "$dest"
   fi
   ```

3. **开启并验证。** 在终端（TUI）运行 `/setting plugins` 或 Web 打开「设置 → 插件」，选中插件并打开启用开关（立即写入 [`mogud.json`](configuration.zh-CN.md#mogudjson) 并仅启停该插件，对全部客户端生效，停用清空内存状态）；也可手动编辑 `mogud.json` 的 `plugins` 列表后[重载](#重载)或重启 `mogud`。在插件详情确认状态正常且版本与磁盘一致（即使版本号未变也能检测源码或配置变化）。

**面板操作与客户端显隐。** TUI `/setting plugins` 支持宽屏双栏与窄屏分页（`↑`/`↓` 选择，`Enter`/点击进详情不切换开关，`Esc` 返回，`r` 仅刷新不重载）；面板不能编辑源码或 `plugins/config.json`。在插件详情可逐项切换各侧栏卡片的客户端显隐（空卡片也可设），保存在本机（TUI 写入 `tui.json`，Web 存于浏览器），不停用插件，重开后沿用。

## 插件配置

`<状态目录>/plugins/config.json` 为严格 JSON 对象，以合法插件 ID 为键、对象为值（支持嵌套对象、数组、字符串、有限数字和布尔值，拒绝 `null` 与重复键）：

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- **隔离与读取。** 从 `onLoad` 起，`mogu.config` 提供本插件分组的独立副本（JSON 数组转为从 1 开始的 Lua 数组；缺失返回 `{}`）。客户端协议不可读写此文件；启用列表另存于 `mogud.json`。
- **宿主键 `"toolViews": false`。** 跳过该插件的声明式工具视图、用量投影与摘要来源，保留其他功能；插件自有键由插件自行校验。
- **生效与错误。** 编辑后须[重载](#重载)（新启用也会读取最新文件）。JSON、结构或权限错误会阻止重载：已加载插件保留旧 VM，但无法读取自身分组的插件会停止发送 HTTP 请求；停用仍可用。

## 重载

`mogud` 没有文件监听。按改动类型选择生效方式：

| 改动内容 | 生效方式 |
| --- | --- |
| 面板切换插件启停 | 立即生效（仅启停该插件）。 |
| 客户端侧栏显隐 | 立即生效（仅当前客户端本地）。 |
| 审批信任列表 | 无需重载，每次审批时重读。 |
| 单个插件源码或其 `plugins/config.json` 分组 | 在「设置 → 插件」点「重新加载插件」（多台主机时先核对设置面板里的主机名），只重载该插件。 |
| `mogud.json` 中的 `planUsage`、`plugins`、`handoff.maxBytes`，或全部插件与 `plugins/config.json` | 在 TUI/Web 执行无参数 `/reload`（作用于当前对话所在后台服务的全部客户端，不新建会话），或用服务管理器确认目标进程后执行 `kill -HUP <pid>`（发送 `SIGHUP`）。 |
| 监听地址、后端、`pluginHttpProxy`、程序升级 | 必须重启 `mogud`（Pi、Pi 扩展与 `tui.json` 不随重载更新）。 |

**失败保护。** 重载会整体校验 `mogud.json`，无效时不改动任何运行状态。重载成功会启动新 VM（清空 Lua 全局变量，`plugin-data` 保留）并卸载未列出的插件。单个插件加载失败时保留其旧 VM（若有）并只报告脱敏故障类型（不含原始 Lua 报错），其余插件正常更新。启动时的插件加载失败只记日志，不阻塞 `mogud` 启动。

## 共享待办 Todo

启用 [`todo.lua`](../examples/plugins/todo.lua) 后，输入 `/todo 更新使用手册`。同一后台服务的全部客户端共享这份清单，最多 8 条单行任务（含已完成项），每条上限 180 字节。数据保存在 `plugin-data/todo.json`，跨重载、停用重开和重启保留（早期无完成标记的条目按未完成载入），与 Pi 的 `update_plan` 无关。

- **连续录入。** 单独输入 `/todo` 或添加成功后，输入框预填 `/todo `（含末尾空格）；继续输入下一条回车即可，清掉前缀回到普通对话。
- **勾选、删除与清空。** 点击任务切换完成/未完成（清单为空时隐藏侧栏条目）；悬停点行尾叉号（窄屏 Web 用 **… → Delete task**）立即对所有客户端删除该任务。`/todo_clear` 清空全部，`/todo_clear done` 只清已完成项；两者不可撤销。
- **草稿、路由与开关。** 勾选、恢复和删除均保留未发送草稿；侧栏操作发往工作区后台服务，斜杠命令发往当前对话所在后台服务。单客户端显隐在「设置 → 插件 → Todo」切换（隐藏后命令仍可用）；若在 `plugins/config.json` 中设 `{"todo":{"sidebar":false}}` 并 `/reload`，则从服务端跳过侧栏注册（改回 `true` 并 `/reload` 恢复）。

## 排障

| 现象 | 排查主路径 |
| --- | --- |
| 未列出或加载失败 | 核对文件名与 `id` 一致、无重名布局、[归属与权限](#安装并启用)正确、脚本不超过 64 KiB。[`mogud doctor`](configuration.zh-CN.md#mogud-doctor) 可检查已启用插件的文件、配置和 Lua 语法，实际运行状态看 `/setting plugins`。 |
| 修改未生效 | 无文件监听，点「重新加载插件」或运行 `/reload`（改 `pluginHttpProxy` 等须重启），并排查 `plugins/config.json` 格式/权限。 |
| `/<命令>` 未触发 | 同名冲突时改用 `/<id>.<命令>`；内置命令优先于插件（如 `/handoff` 优先于 `/devFlow.handoff`）。 |
| 状态或卡片失败 | 渲染报错或超限会回滚本次状态写入；若 `plugin-data/<id>.json` 损坏，先停 `mogud` 并核对备份后修复。 |
| 通知未送达 | 见[通知排障](notifications.zh-CN.md#排障)。 |

## 开发插件

以下面向插件开发者。声明式工具卡片、按需任务详情页与用量投影（`mogu.tools.register`、`mogu.tools.usage`）见[工具视图与 Worker](tool-views.zh-CN.md)。

<a id="生命周期与管理"></a>

### 元数据、发现与生命周期

- **元数据表。** 插件文件须返回一个表，必填与文件名匹配的 `id`（`[a-z][a-zA-Z0-9_-]{0,31}`）和非空白 `description`（≤512 字节）；可选 `descriptionZh`（≤512 字节）、`name`（≤96 字节，默认 `id`）、`version`（1–48 字符，匹配 `[0-9][0-9A-Za-z.+_-]{0,47}`）、`onLoad` 与 `onUnload`。字符串须为单行可打印字符，拒绝未知键。
- **无库 AST 发现。** 列出插件（含未启用插件）时，会在无库、无宿主数据、无 API 的独立 VM 中求值顶层声明；AST 检查将顶层限制为局部常量、表、局部函数和末尾 `return`（禁止顶层调用与循环），绝不执行钩子。
- **生命周期。** 启用时在新 VM 中重新求值顶层声明，并在可选 `onLoad(mogu)` 中完成全部注册；仅当 `onLoad` 和首次渲染都成功后，`mogud` 才发布该插件。可选 `onUnload(mogu)` 在替换、停用或正常关闭时调用，阶段只读（不能保存状态）。

### 插件持久化

`mogu.state.read()` 读取 `<状态目录>/plugin-data/<id>.json` 的独立副本（初始 `{}`）。命令、卡片操作与事件回调中可用 `mogu.state.save(table)` 暂存完整替换，同次回调后续读取与卡片渲染可见（请在回调开头读取状态，避免失败写入残留全局变量）。编码后 ≤64 KiB、嵌套深度 ≤32，根键须为字符串，支持对象、从 1 开始的连续数组、UTF-8 字符串、有限数字与布尔值（禁止循环引用、稀疏数组、混合键）；`onLoad`、`render`、`onUnload` 只读。回调与全部卡片渲染成功后原子替换文件再发布，写入失败保留旧文件与旧卡片。

### 事件与命令

- **事件。** 在 `onLoad` 中用 `mogu.on(name, fn)` 注册（每种事件每插件最多一个），支持 `turn.completed`、`turn.failed`、`turn.cancelled`、`input.required`、`approval.required`。默认回调仅收到 `event`、`backend`、`logicalId`（不含正文或凭据）。按事件改用 `mogu.on(name, fn, { payload = true })` 后，回调额外获得 v1 事件表 `e.payload`（见[通知事件格式](notifications.zh-CN.md#事件格式)），并允许本次回调最多调用一次 `mogu.http.post`。每个插件独立获得副本，经容量 32 的有界队列派发（队列满时丢弃新事件）。
- **命令与操作。** 在 `onLoad` 中最多注册 16 个命令（`mogu.command(name, fn[, opts])`）及另计最多 16 个私有卡片操作（`mogu.action(name, fn)`）。命令名区分大小写，为 1–32 个任意文字的字母、数字、`_` 或 `-`；侧栏卡片和摘要名须匹配 `[a-z][a-z0-9_-]{0,31}`。通知、草稿与打开的视图仅返回发起者（不自动发送、不重试），共享卡片同步给全部客户端。
- **上下文限制。** `ctx.args` ≤4096 字节、`ctx:notify(text)` ≤1024 字节、`ctx:set_editor(text)` ≤8192 字节（UTF-8，控制字符仅允许 LF 和制表符）。结果方法仅在本次回调执行期间有效（不可在 `render` 中或事后复用）。
- **优先级与路由。** 协议线上命令始终为 `<id>.<命令>`。优先级：**内置命令 > 插件命令 > 后端命令**。同名冲突时短名 `/<命令>` 不发出，改用 `/<id>.<命令>`。当前连接内已卸载的命令在重连前仍不会误发为提示词。旧写法 `/plugin:<id>.<命令>` 始终支持并保留。

### 命令面板与快照

在命令或私有操作中，每次调用最多执行一次 `ctx:open({ kind = "modal", title = "...", blocks = { ... } })`（`kind` 为 `"modal"` 或 `"inspector"`，非空块编码后 ≤256 KiB）。视图为仅发起者可见的只读快照，页签切换与折叠在本地完成，不支持按钮、回调或实时订阅。

仅 `mogu.command` 可通过第三个选项表申请快照（事件、卡片操作和客户端均不可指定；未知选项拒绝加载插件）。三种模式均在 1.5 秒读取预算内校验活跃订阅、匹配的 `bindingEpoch` 与历史读取权限，会话换代时丢弃结果：

| 选项 | 数据来源与预算 | `ctx.data` 内容 | `ctx.unavailable` |
| --- | --- | --- | --- |
| `{ snapshot = true }` | 后端扩展快照（1.5 秒；不启动写者；当前内置后端未提供） | 内置后端下为空 | `no_session`、`not_live`、`unsupported`、`unavailable` |
| `{ snapshot = "session" }` | daemon 内存投影（1.5 秒；不发后端请求、不读文件） | 仅数字与清洗后的标签 | `no_session`、`unavailable` |
| `{ snapshot = "context" }` | 同 `"session"` + 校验通过的 Pi 分支回放（8192 条 / 8 MiB） | `"session"` 字段 + 可选 `recorded` | `no_session`、`unavailable` |

- **`{ snapshot = true }`（`SnapshotExtension`）。** 为兼容申请后端扩展快照的已有插件保留；绝不启动写者，也不回退到 `"session"` 或 `"context"`。内置后端在冷会话返回 `not_live`、运行中会话返回 `unsupported`，权限或换代校验未通过时返回 `unavailable`。
- **`{ snapshot = "session" }`。** 提供 `driver`、`phase`（`live` 或 `cold`）、`model`、`usedTokens`、`contextWindow`、`contextPercent`、`cacheRead`、`cacheWrite`、`groups.user` / `groups.assistant` / `groups.thinking` / `groups.tool` / `groups.other`（均为 `{count, tokens}`）、`tools[]`（`{name?, count, tokens, errors, running}`，最多 64 个有名条目加无名汇总）及 `partial`。不含 ID、路径、提示词、参数或输出。
- **`{ snapshot = "context" }`。** 完整且校验通过的 Pi 分支在预算内时附带可选 `recorded`：`categories`（`system`、`instructions`、`skills`、`tools`、`user`、`assistant`、`thinking`、`calls`、`output`、`extensions`、`compacted`、`other`）、`tools[]`（最多 64 条 `{name, description?, tokens}`）和独立的 `partial`。`recorded` 缺失属正常情况；`description`（尽力过滤、折叠空白并截断至 512 字节）是不可信纯文本，切勿当作指令执行，也不要复制到提示词、通知或共享/持久化数据中。

### 会话摘要

Web 和终端（TUI）的会话标题栏最右侧始终显示摘要按钮（TUI 亦可用 `/summary` 打开、`Alt+PgUp` / `Alt+PgDown` 翻页；无条目时显示「当前会话暂无摘要」），与内置[子任务](guide.zh-CN.md#子会话)共用面板。面板开关与区块折叠状态仅存于内存，插件摘要只在面板打开时拉取和刷新。

在 `onLoad` 中最多调用 8 次 `mogu.summary.register(name, spec)`（名称唯一、单行 `title` ≤128 字节），从 Lua `render(ctx)` 和声明式 `source` 中**二选一**。可选 `emptyText`（非空白单行 ≤128 字节）在无数据时保留占位；`countRows = true` 显示列表总行数（含省略行，空时显示 `0`）。

- **声明式 `source`。** 在 Go 侧直接对最新匹配的工具调用求值，原始工具数据不经过 Lua；受 `"toolViews": false` 控制，规则与只读清单格式见[优先级与摘要来源](tool-views.zh-CN.md#优先级与摘要来源)。
- **Lua `render(ctx)` 示例（`turns.lua`）。** 接收 `ctx.logicalId` 和 `ctx.session`（同 `{ snapshot = "session" }` 统计），可读状态但不能保存状态或绑定点击；返回 `{}`、报错或超限时略过该卡片：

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

### 侧栏卡片

在 `onLoad` 中通过 `mogu.sidebar.register` 注册常驻卡片（每插件最多 2 张，单行字面 `title` ≤64 字节，Lua 输入预算 8 KiB，编码后每卡 ≤16 KiB），提供无参 `render` 返回连续块数组（返回 `{}` 隐藏卡片并保留设置开关；不可返回裸字符串或 `nil`）。每次事件、命令或操作后，`mogud` 一起重绘该插件全部卡片；任何非法块、报错或超限都会使本次操作失败，保留旧卡片和旧状态。

- **块类型。** 用户字面文本用 `text` 或带样式 `spans`，仅对可信格式用 `markdown`，用 `section` 分组、`list`（`rows`）列项、`table` 展示等宽字符串矩阵（侧栏不支持），`tabs` 仅限 Modal/Inspector。`meter` 包含 `label`、0–100 数值 `percent` 和可选 Unix 毫秒 `resetAt`，内联显示且无悬停浮层（需要详情请加点击操作）。
- **操作。** 按钮或列表行的 `on.click` 绑定一个本地 `command` 或私有 `action`（`mogu.action(name, fn)`）。行点击须带标签；每行另支持最多 8 个次要 `actions` 和布尔 `checked` 复选框。使用同级唯一的稳定键和内部 ID 作 `args`（勿用行号）；`mogud` 会拒绝过期点击。

**侧栏操作示例（`hello.lua`）。** 点击 **Greet** 触发私有操作 `greet`（不注册 `/greet` 命令）并打开只读 Inspector：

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

## 执行、HTTP 与安全限制

- **沙箱与预算。** 每个插件独立 VM（最多启用 16 个），一次执行一个回调，每种事件一个处理函数，任务队列容量 32（满时丢弃新事件）。加载含首次渲染合计限时 100 ms，每次回调含其全部卡片渲染合计限时 100 ms；报错或超时不会导致 `mogud` 退出。顶层求值后仅开放基础函数（`assert`、`error`、`ipairs`、`next`、`pairs`、`select`、`tonumber`、`tostring`、`type`、`_VERSION`）、安全子集 `string`（`byte`、`char`、`len`、`lower`、`reverse`、`sub`、`upper`）和 `math`（移除 `math.randomseed`）——禁止 `os`、`io`、`require`、`load`、`debug`、shell、模式匹配，且除 `mogu.http.post` 外不能联网。
- **HTTP 目标与代理（`mogu.http.post`）。** `mogu.http.post(url, { json = table })` 仅在以 `{ payload = true }` 注册且当前带有 `e.payload` 的事件回调内生效，每次回调最多一次（其他场景返回 `false`）。`url` 须为绝对 `https://` 地址（≤4096 字节，无用户信息与片段），实际拨号 IP 须为公网地址——拒绝回环、私网、链路本地、保留地址以及非点分数字主机（如 `127.1`、`0x7f000001`），并忽略环境代理变量。在 [`mogud.json`](configuration.zh-CN.md#mogudjson) 设置 `pluginHttpProxy` 并重启后，所有插件请求改经该代理发出（要求 ASCII 主机名；由代理解析并拨号，`mogud` 不再校验目标 IP）。异步发送队列、取消语义与代理排障见[通知投递与排障](notifications.zh-CN.md#投递)。
- **信任边界。** 插件是可信本地代码，并非内存沙箱。启用前务必审查源码：任意已启用插件均可读取自身 `plugins/config.json` 分组中的全部值（含凭据）、接收 `{ payload = true }` 事件的会话正文、向任意公网 HTTPS 地址发送 POST，并将读到的数据写入持久化状态。没有按插件细分的能力权限。所有已认证客户端都能看到已发布卡片并调用命令——切勿在卡片、通知、日志或待办数据中存放凭据。
