# Lua 插件

[文档](../README.md#文档) · [工具视图与 Worker](tool-views.zh-CN.md) · [通知](notifications.zh-CN.md) · [English](plugins.md)

Lua 插件仅在后台服务（`mogud`）中运行（`gopher-lua`，Lua 5.1），终端（TUI）与 Web 原生渲染同一份数据。你可以直接启用内置示例，也可开发事件、命令、卡片、摘要和声明式工具视图。内置套餐额度独立于插件，见[套餐额度与账号](configuration.zh-CN.md#套餐额度与账号)。

## 示例插件

`examples/plugins/` 提供 4 个独立示例（Mogu 绝不自动安装或启用；示例命令只填草稿或改清单，绝不代发消息）：

| 示例 | 作用 | 命令 |
| --- | --- | --- |
| [`todo.lua`](../examples/plugins/todo.lua) | 多客户端共享的侧栏待办（[用法](#共享待办-todo)）。 | `/todo <内容>`、`/todo_clear [done]` |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | 评审、排障与交接草稿模板（内置 `/handoff` 优先，故用全名）。 | `/review [重点]`、`/debug <日志>`、`/devFlow.handoff [下一步]` |
| [`worker.lua`](../examples/plugins/worker.lua) | Pi Worker 批次卡片、任务详情与实时用量（[启用](tool-views.zh-CN.md#启用-pi-worker)）。 | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | 后台发送 Telegram 通知（[配置](notifications.zh-CN.md)）。 | — |

## 安装并启用

在运行 `mogud` 的主机操作。插件只从[状态目录](configuration.zh-CN.md#状态目录与安全)加载（默认 `~/.config/mogu`，可用 `MOGU_STATE_DIR` 或 `--state-dir` 指定），不读项目目录或 `add-ons/`。相关目录和文件须归服务用户所有，禁止符号链接，且组和其他用户不可写；建议目录 `0700`、文件 `0600`，配置与持久化数据不可对他人开放任何权限。

| 路径 | 用途与限制 |
| --- | --- |
| `<状态目录>/plugins/<id>.lua` 或 `<id>/init.lua` | 源码（两种布局不可共存，单个 ≤64 KiB）。 |
| `<状态目录>/plugins/config.json` | 共享私有配置（可选，≤64 KiB，见[插件配置](#插件配置)）。 |
| `<状态目录>/plugin-data/<id>.json` | 由 `mogud` 维护的持久化状态（≤64 KiB）。 |
| `<状态目录>/mogud.json`（`plugins`） | 已启用插件 ID 列表（最多 16 个）。 |

以共享待办为例（安装其他示例时将 `id=todo` 改为 `worker`、`tgNotify` 等）：

1. **审查源码。** 插件是可信本地代码，启用前先阅读脚本。
2. **复制脚本。** 在仓库根目录执行（使用 `--state-dir` 时先修改 `state_dir`；若目标已存在请先核对，不覆盖）：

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

3. **开启并验证。** 在 TUI 运行 `/setting plugins` 或 Web 打开「设置 → 插件」打开启用开关（立即写入 [`mogud.json`](configuration.zh-CN.md#mogudjson) 并仅启停该插件，对全部客户端生效，停用清空内存状态）；也可手动编辑 `plugins` 列表后[重载](#重载)。在详情页核对运行状态和版本（源码或配置变化即使未改版本号也会标出）。

设置面板不能编辑源码或 `plugins/config.json`（TUI 列表按 `r` 仅刷新不重载）。各侧栏卡片的客户端显隐在插件详情单独切换（空卡片也可设），保存在本机（`tui.json` 或浏览器存储），不停用插件，重开后沿用。

## 插件配置

`<状态目录>/plugins/config.json` 是以合法插件 ID 为键的严格 JSON 对象，每个值为对象（允许嵌套对象、数组、字符串、有限数字和布尔值，拒绝 `null` 和重复键）：

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- **读取与隔离。** 从 `onLoad` 起，`mogu.config` 提供本插件分组的独立副本（JSON 数组转为 1 起始 Lua 数组；缺失返回 `{}`）。客户端协议无法读写此文件。
- **宿主键 `"toolViews": false`。** 跳过该插件的声明式工具视图、用量投影与摘要来源，保留其他功能；其余键由插件自行校验。
- **生效与错误。** 修改后须[重载](#重载)（新启用自动读取最新文件）。文件 JSON、结构或权限错误会阻止重载：已加载插件保留旧 VM，但无法读取自身分组的插件会停止发送 HTTP 请求；停用仍可用。

## 重载

`mogud` 没有文件监听，按改动选择生效方式：

| 改动 | 生效方式 |
| --- | --- |
| 设置面板启停 / 客户端侧栏显隐 | 立即生效（启停影响全部客户端；显隐仅本机）。 |
| 审批信任列表 | 每次审批自动重读，无需重载。 |
| 单个插件源码或其 `config.json` 分组 | 在「设置 → 插件」点「重新加载插件」（多主机先核对面板主机名）。 |
| `mogud.json` 的 `planUsage`、`plugins`、`handoff.maxBytes`，或全部插件与配置 | 在 TUI/Web 运行无参数 `/reload`（作用于当前对话所在服务，不新建会话），或确认进程后 `kill -HUP <pid>`（`SIGHUP`）。 |
| 监听地址、后端、`pluginHttpProxy`、程序升级 | 重启 `mogud`（Pi、Pi 扩展与 `tui.json` 不随重载更新）。 |

**失败保护。** `mogud.json` 校验失败不改动运行状态。重载成功会为保留的插件启动新 VM（清空全局变量、保留 `plugin-data`）并卸载未列出的插件。单插件加载失败时保留旧 VM（若有）并仅报脱敏故障类别，不影响其他插件；启动失败只记日志，不阻塞服务启动。

## 共享待办 Todo

启用 [`todo.lua`](../examples/plugins/todo.lua) 后，用 `/todo <任务>` 添加任务。同一后台服务的客户端共享最多 8 条单行任务（含已完成，每条 ≤180 字节），保存在 `plugin-data/todo.json`（早期无完成标记的条目按未完成载入），与 Pi 的 `update_plan` 无关。

- **录入与操作。** 单独 `/todo` 或添加成功后自动预填 `/todo ` 方便连续录入（清掉前缀即可聊天）。点击切换完成状态（空清单隐藏侧栏条目）；行尾叉号（窄屏 Web 用 **… → Delete task**）立即对全客户端删除单项；`/todo_clear` 清空全部、`/todo_clear done` 只清已完成项（均不可撤销）。
- **路由与显隐。** 勾选、恢复和删除保留未发送草稿；侧栏操作发往工作区服务，斜杠命令发往当前对话所在服务。单客户端显隐在「设置 → 插件 → Todo」切换（隐藏后命令仍可用）；在 `plugins/config.json` 设 `{"todo":{"sidebar":false}}` 并 `/reload` 可从服务端关闭侧栏注册（改 `true` 重载恢复）。

## 排障

| 现象 | 排查主路径 |
| --- | --- |
| 未列出或加载失败 | 核对文件名与 `id` 一致、无双布局、[归属与权限](#安装并启用)及 ≤64 KiB。[`mogud doctor`](configuration.zh-CN.md#mogud-doctor) 检查已启用插件的文件、配置与 Lua 语法；运行状态看 `/setting plugins`。 |
| 修改未生效 | 无文件监听，按[重载](#重载)刷新或重启，并核对 `plugins/config.json` 格式与权限。 |
| `/<命令>` 未触发 | 同名冲突改用 `/<id>.<命令>`；内置命令优先于插件（如 `/handoff` 优先于 `/devFlow.handoff`）。 |
| 状态或卡片异常 | 渲染报错或超限会回滚本次状态写入；`plugin-data/<id>.json` 损坏时先停 `mogud` 并核对备份后修复。 |
| 通知未送达 | 见[通知排障](notifications.zh-CN.md#排障)。 |

## 开发插件

以下面向插件开发者。声明式工具视图与用量投影（`mogu.tools.register`、`mogu.tools.usage`）见[工具视图与 Worker](tool-views.zh-CN.md)。

<a id="生命周期与管理"></a>

### 元数据、发现与生命周期

- **元数据表。** 文件须返回表：必填与文件名匹配的 `id`（`[a-z][a-zA-Z0-9_-]{0,31}`）和非空白 `description`（≤512 字节）；可选 `descriptionZh`（≤512 字节）、`name`（≤96 字节，默认 `id`）、`version`（1–48 字符，匹配 `[0-9][0-9A-Za-z.+_-]{0,47}`）、`onLoad`、`onUnload`。字符串须为单行可打印字符，拒绝未知键。
- **发现与生命周期。** 列出插件（含未启用）在无库、无宿主数据、无 API 的独立 VM 求值顶层声明；AST 仅允许局部常量、表、局部函数和末尾 `return`（禁止调用与循环），不执行钩子。启用时在新 VM 求值并在 `onLoad(mogu)` 完成注册，`onLoad` 与首次渲染都成功后发布；`onUnload(mogu)` 在替换、停用或正常关闭时调用，阶段只读。

### 插件持久化

`mogu.state.read()` 返回 `<状态目录>/plugin-data/<id>.json` 的独立副本（初始 `{}`）。命令、操作与事件回调内可用 `mogu.state.save(table)` 暂存完整替换，同次回调后续读取与卡片渲染立即可见（建议每次回调开头读取，避免失败写入残留全局变量）。

编码后 ≤64 KiB、嵌套深度 ≤32，根键为字符串，支持对象、1 起始连续数组、UTF-8 字符串、有限数字与布尔值（禁止循环引用、稀疏数组、混合键）；`onLoad`、`render`、`onUnload` 只读。回调与全部卡片渲染成功后原子写盘再发布，失败保留旧文件与旧卡片。

### 事件与命令

注册均在 `onLoad` 内完成：

- **事件。** `mogu.on(name, fn[, { payload = true }])`（每事件每插件限一个），支持 `turn.completed`、`turn.failed`、`turn.cancelled`、`input.required`、`approval.required`。默认仅给 `event`、`backend`、`logicalId`；开启 `{ payload = true }` 后附带 v1 `e.payload`（见[事件格式](notifications.zh-CN.md#事件格式)）并允许本次回调最多调用一次 `mogu.http.post`。每插件独立副本，经容量 32 的队列派发（满时丢弃新事件）。
- **命令与操作。** 最多 16 个命令（`mogu.command(name, fn[, opts])`）及另计 16 个私有操作（`mogu.action(name, fn)`）。命令名区分大小写，1–32 个任意文字字母、数字、`_` 或 `-`；卡片与摘要名须匹配 `[a-z][a-z0-9_-]{0,31}`。通知、草稿与面板仅返回发起者（不自动发送、不重试），共享卡片同步全部客户端。
- **上下文与路由。** `ctx.args` ≤4096 字节、`ctx:notify(text)` ≤1024 字节、`ctx:set_editor(text)` ≤8192 字节（UTF-8，控制字符仅限 LF 和制表符）；结果方法仅在本次回调内有效。线上命令为 `<id>.<命令>`，优先级 **内置命令 > 插件命令 > 后端命令**；短名冲突时不发出，改用 `/<id>.<命令>`；当前连接内已卸载命令在重连前仍拦截；旧写法 `/plugin:<id>.<命令>` 始终保留。

### 命令面板与快照

命令或私有操作每次最多调用一次 `ctx:open({ kind = "modal", title = "...", blocks = { ... } })`（`kind` 取 `"modal"` 或 `"inspector"`，非空块编码后 ≤256 KiB），返回仅发起者可见的只读快照，支持本地页签与折叠，无按钮、回调或实时订阅。

仅 `mogu.command` 可在第三参数申请快照（未知选项拒绝加载）。三种模式均在 1.5 秒预算内校验订阅、`bindingEpoch` 与历史读取权限，会话换代即丢弃：

| 选项 | 来源、内容与限制 | `ctx.unavailable` |
| --- | --- | --- |
| `{ snapshot = true }` | 后端扩展快照（`SnapshotExtension`，不启写者、不回退；内置后端冷会话报 `not_live`、运行中报 `unsupported`）。 | `no_session`、`not_live`、`unsupported`、`unavailable` |
| `{ snapshot = "session" }` | daemon 内存投影（不请求后端、不读文件）：`driver`、`phase`（`live`/`cold`）、`model`、`usedTokens`、`contextWindow`、`contextPercent`、`cacheRead`、`cacheWrite`、`groups.user`/`groups.assistant`/`groups.thinking`/`groups.tool`/`groups.other`（`{count, tokens}`）、`tools[]`（`{name?, count, tokens, errors, running}`，≤64 有名项加无名汇总）、`partial`。不含 ID、路径、正文或参数。 | `no_session`、`unavailable` |
| `{ snapshot = "context" }` | 同 `"session"`，在完整校验通过的 Pi 分支满足 8192 条 / 8 MiB 预算时附加可选 `recorded`：`categories`（`system`/`instructions`/`skills`/`tools`/`user`/`assistant`/`thinking`/`calls`/`output`/`extensions`/`compacted`/`other`）、`tools[]`（≤64 条 `{name, description?, tokens}`）与独立 `partial`。 | `no_session`、`unavailable` |

`recorded` 缺失属正常情况；`description`（尽力过滤、折叠空白并截断至 512 字节）为不可信纯文本，切勿当作指令执行或复制到提示词、通知与持久化/共享数据。

### 会话摘要

标题栏最右侧摘要按钮（TUI 亦可用 `/summary`、`Alt+PgUp`/`Alt+PgDown`）与内置[子任务](guide.zh-CN.md#子会话)共用面板；开关与折叠仅存内存，插件摘要仅在打开时拉取刷新。

在 `onLoad` 最多调用 8 次 `mogu.summary.register(name, spec)`（唯一名、单行 `title` ≤128 字节），`render(ctx)` 与声明式 `source` **二选一**；可选 `emptyText`（非空白单行 ≤128 字节）与 `countRows = true`（含省略行，空显 `0`）。声明式 `source` 在 Go 侧求值且受 `"toolViews": false` 控制，见[优先级与摘要来源](tool-views.zh-CN.md#优先级与摘要来源)。

Lua `render(ctx)` 接收 `ctx.logicalId` 与 `ctx.session`（同 `"session"` 快照），只读状态、不可绑点击；返回 `{}`、报错或超限时省略卡片（`turns.lua`）：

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

在 `onLoad` 用 `mogu.sidebar.register` 注册常驻卡片（每插件 ≤2 张，单行字面 `title` ≤64 字节，Lua 输入预算 8 KiB，编码后 ≤16 KiB/卡）。无参 `render` 须返回连续块数组（`{}` 隐藏但保留设置开关；禁裸字符串或 `nil`）。每次事件、命令或操作后整体重绘该插件全部卡片，任意错误或超限会失败并保留旧卡片与旧状态。

- **块类型。** 字面文本用 `text`/`spans`，可信格式用 `markdown`，分组用 `section`，列项用 `list`（`rows`），`table` 禁用于侧栏，`tabs` 仅限 Modal/Inspector；`meter`（`label`、`percent` 0–100、可选 Unix 毫秒 `resetAt`）内联展示无悬停浮层。
- **操作。** 按钮或行 `on.click` 绑定本地 `command` 或私有 `action`（行点击须有标签；每行另支持 ≤8 个次要 `actions` 与布尔 `checked`）；用同级唯一稳定键和内部 ID 作 `args`（勿用行号），过期点击会被拒绝。

点击 **Greet** 触发私有操作 `greet` 并打开只读 Inspector（`hello.lua`）：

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

- **预算与队列。** 单插件单 VM（最多 16 个），串行执行回调，每插件 32 容量任务队列（满丢弃新事件）。加载含首次渲染限时 100 ms，每次回调含全部卡片渲染限时 100 ms；报错或超时不影响 `mogud`。
- **开放库。** 顶层求值后仅开放基础函数（`assert`、`error`、`ipairs`、`next`、`pairs`、`select`、`tonumber`、`tostring`、`type`、`_VERSION`）、安全 `string`（`byte`、`char`、`len`、`lower`、`reverse`、`sub`、`upper`）和 `math`（无 `math.randomseed`）——无 `os`、`io`、`require`、`load`、`debug`、shell、模式匹配，且仅 `mogu.http.post` 可联网。
- **HTTP（`mogu.http.post`）。** `mogu.http.post(url, { json = table })` 仅在带 `e.payload` 的 `{ payload = true }` 事件回调内可用且限一次（其余返回 `false`）。`url` 须为绝对 `https://`（≤4096 字节，无用户信息与片段），拨号 IP 须为公网（拒绝回环、私网、链路本地、保留地址及非点分数字主机如 `127.1`、`0x7f000001`），忽略环境代理变量。
- **代理与投递。** 在 [`mogud.json`](configuration.zh-CN.md#mogudjson) 设 `pluginHttpProxy` 并重启后经代理发请求（须 ASCII 主机名，由代理解析拨号，`mogud` 不再验目标 IP）。队列、取消与代理排障见[通知投递](notifications.zh-CN.md#投递)。
- **信任边界。** 插件是可信本地代码，非内存沙箱，无按插件能力细分。任意已启用插件可读自身 `plugins/config.json` 全部分组（含凭据）、接收 `{ payload = true }` 会话正文、向任意公网 HTTPS POST 并持久化数据。所有已认证客户端可见已发布卡片并调用命令，切勿在卡片、通知、日志或待办数据中存放凭据。
