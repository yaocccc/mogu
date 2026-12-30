# Lua 插件 / Lua plugins

## 简体中文

[English](#english) · [文档](../README.md#文档) · [工具视图与 Worker](tool-views.md) · [通知](notifications.md)

Lua 插件仅在后台服务（`mogud`）中运行（`gopher-lua`，Lua 5.1），终端（TUI）与 Web 原生渲染同一份数据。你可以直接启用内置示例，也可开发事件、命令、会话摘要和声明式工具视图。内置侧栏（会话、子任务、套餐额度）独立于插件，见[套餐额度与账号](configuration.md#套餐额度与账号)。

<a id="共享待办-todo"></a>

### 示例插件

`examples/plugins/` 提供 3 个独立示例（Mogu 绝不自动安装或启用；示例命令只填草稿，绝不代发消息）：

| 示例 | 作用 | 命令 |
| --- | --- | --- |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | 评审、排障与交接草稿模板（内置 `/handoff` 优先，故用全名）。 | `/review [重点]`、`/debug <日志>`、`/devFlow.handoff [下一步]` |
| [`worker.lua`](../examples/plugins/worker.lua) | Pi Worker 批次卡片、任务详情与实时用量（[启用](tool-views.md#启用-pi-worker)）。 | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | 后台发送 Telegram 通知（[配置](notifications.md)）。 | — |

> **升级提示（RPC v17）：** 已移除示例 `todo.lua`、`mogu.sidebar.register`、`mogu.action` 和 `{ snapshot = true }`。升级前请在插件设置中停用 `todo` 和使用这些接口的自定义插件，或从 `mogud.json` 的 `plugins` 列表中移除对应 ID。升级不会删除脚本或状态数据。

### 安装并启用

在运行 `mogud` 的主机操作。插件只从[状态目录](configuration.md#状态目录与安全)加载（默认 `~/.config/mogu`，可用 `MOGU_STATE_DIR` 或 `--state-dir` 指定），不读项目目录或 `add-ons/`。相关目录和文件须归服务用户所有，禁止符号链接，且组和其他用户不可写；建议目录 `0700`、文件 `0600`，配置与持久化数据不可对他人开放任何权限。

| 路径 | 用途与限制 |
| --- | --- |
| `<状态目录>/plugins/<id>.lua` 或 `<id>/init.lua` | 源码（两种布局不可共存，单个 ≤64 KiB）。 |
| `<状态目录>/plugins/config.json` | 共享私有配置（可选，≤64 KiB，见[插件配置](#插件配置)）。 |
| `<状态目录>/plugin-data/<id>.json` | 由 `mogud` 维护的持久化状态（≤64 KiB）。 |
| `<状态目录>/mogud.json`（`plugins`） | 已启用插件 ID 列表（最多 16 个）。 |

以 `devFlow` 为例（安装其他示例时将 `id=devFlow` 改为 `worker`、`tgNotify` 等）：

1. **审查源码。** 插件是可信本地代码，启用前先阅读脚本。
2. **复制脚本。** 在仓库根目录执行（使用 `--state-dir` 时先修改 `state_dir`；若目标已存在请先核对，不覆盖）：

   ```sh
   id=devFlow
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

3. **开启并验证。** 在 TUI 运行 `/setting plugins` 或 Web 打开「设置 → 插件」打开启用开关（立即写入 [`mogud.json`](configuration.md#服务端配置mogudjson) 并仅启停该插件，对全部客户端生效，停用清空内存状态）；也可手动编辑 `plugins` 列表后[重载](#重载)。在详情页核对运行状态和版本（源码或配置变化即使未改版本号也会标出）。

设置面板不能编辑源码或 `plugins/config.json`（TUI 列表按 `r` 仅刷新不重载）。

### 插件配置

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

### 重载

`mogud` 没有文件监听，按改动选择生效方式：

| 改动 | 生效方式 |
| --- | --- |
| 设置面板启停 | 立即生效（影响全部客户端）。 |
| 审批信任列表 | 每次审批自动重读，无需重载。 |
| 单个插件源码或其 `config.json` 分组 | 在「设置 → 插件」点「重新加载插件」（多主机先核对面板主机名）。 |
| `mogud.json` 的 `planUsage`、`plugins`、`handoff.maxBytes`，或全部插件与配置 | 在 TUI/Web 运行无参数 `/reload`（作用于当前对话所在服务，不新建会话），或确认进程后 `kill -HUP <pid>`（`SIGHUP`）。 |
| 监听地址、后端、`pluginHttpProxy`、程序升级 | 重启 `mogud`（Pi、Pi 扩展与 `tui.json` 不随重载更新）。 |

**失败保护。** `mogud.json` 校验失败不改动运行状态。重载成功会为保留的插件启动新 VM（清空全局变量、保留 `plugin-data`）并卸载未列出的插件。单插件加载失败时保留旧 VM（若有）并仅报脱敏故障类别，不影响其他插件；启动失败只记日志，不阻塞服务启动。

### 排障

| 现象 | 排查主路径 |
| --- | --- |
| 未列出或加载失败 | 核对文件名与 `id` 一致、无双布局、[归属与权限](#安装并启用)及 ≤64 KiB。[`mogud doctor`](configuration.md#离线检查mogud-doctor) 检查已启用插件的文件、配置与 Lua 语法；运行状态看 `/setting plugins`。 |
| 旧侧栏或 `todo` 脚本无法加载 | 停用旧脚本，或改用 `mogu.command` 打开只读面板、用 `mogu.summary.register` 展示会话摘要。 |
| 修改未生效 | 无文件监听，按[重载](#重载)刷新或重启，并核对 `plugins/config.json` 格式与权限。 |
| `/<命令>` 未触发 | 同名冲突改用 `/<id>.<命令>`；内置命令优先于插件（如 `/handoff` 优先于 `/devFlow.handoff`）。 |
| 状态写入异常 | 回调报错或超限会回滚本次状态写入；`plugin-data/<id>.json` 损坏时先停 `mogud` 并核对备份后修复。 |
| 通知未送达 | 见[通知排障](notifications.md#排障)。 |

### 开发插件

以下面向插件开发者。声明式工具视图与用量投影（`mogu.tools.register`、`mogu.tools.usage`）见[工具视图与 Worker](tool-views.md)。

<a id="生命周期与管理"></a>

#### 元数据、发现与生命周期

- **元数据表。** 文件须返回表：必填与文件名匹配的 `id`（`[a-z][a-zA-Z0-9_-]{0,31}`）和非空白 `description`（≤512 字节）；可选 `descriptionZh`（≤512 字节）、`name`（≤96 字节，默认 `id`）、`version`（1–48 字符，匹配 `[0-9][0-9A-Za-z.+_-]{0,47}`）、`onLoad`、`onUnload`。字符串须为单行可打印字符，拒绝未知键。
- **发现与生命周期。** 列出插件（含未启用）在无库、无宿主数据、无 API 的独立 VM 求值顶层声明；AST 仅允许局部常量、表、局部函数和末尾 `return`（禁止调用与循环），不执行钩子。启用时在新 VM 求值并在 `onLoad(mogu)` 完成注册，`onLoad` 成功后发布；`onUnload(mogu)` 在替换、停用或正常关闭时调用，阶段只读。换代时新队列先接收任务，等同一插件的旧 VM 完成 `onUnload` 后才执行；其他插件不必等待。

#### 插件持久化

`mogu.state.read()` 返回 `<状态目录>/plugin-data/<id>.json` 的独立副本（初始 `{}`）。命令与事件回调内可用 `mogu.state.save(table)` 暂存完整替换，同次回调后续读取立即可见（建议每次回调开头读取，避免失败写入残留全局变量）。

编码后 ≤64 KiB、嵌套深度 ≤32，根键为字符串，支持对象、1 起始连续数组、UTF-8 字符串、有限数字与布尔值（禁止循环引用、稀疏数组、混合键）；`onLoad`、摘要 `render` 与 `onUnload` 只读。回调成功后原子写盘再发布，失败保留旧文件。

#### 事件与命令

注册均在 `onLoad` 内完成：

- **事件。** `mogu.on(name, fn[, { payload = true }])`（每事件每插件限一个），支持 `turn.completed`、`turn.failed`、`turn.cancelled`、`input.required`、`approval.required`。默认仅给 `event`、`backend`、`logicalId`；开启 `{ payload = true }` 后附带 v1 `e.payload`（见[事件格式](notifications.md#事件格式)）并允许本次回调最多调用一次 `mogu.http.post`。每插件独立副本，经容量 32 的队列派发（满时丢弃新事件）。
- **命令。** 最多 16 个命令（`mogu.command(name, fn[, opts])`）。命令名区分大小写，1–32 个任意文字字母、数字、`_` 或 `-`；摘要名须匹配 `[a-z][a-z0-9_-]{0,31}`。通知、草稿与面板仅返回发起者（不自动发送、不重试）。
- **上下文与路由。** `ctx.args` ≤4096 字节、`ctx:notify(text)` ≤1024 字节、`ctx:set_editor(text)` ≤8192 字节（UTF-8，控制字符仅限 LF 和制表符）；结果方法仅在本次回调内有效。线上命令为 `<id>.<命令>`，优先级 **内置命令 > 插件命令 > 后端命令**；短名冲突时不发出，改用 `/<id>.<命令>`；当前连接内已卸载命令在重连前仍拦截；旧写法 `/plugin:<id>.<命令>` 始终保留，避免误当作消息投递。

#### 命令面板与快照

命令每次最多调用一次 `ctx:open({ kind = "modal", title = "...", blocks = { ... } })`（`kind` 取 `"modal"` 或 `"inspector"`，非空块编码后 ≤256 KiB），返回仅发起者可见的只读快照，支持本地页签与折叠，无按钮、点击绑定、回调或实时订阅。支持只读块类型：`text`/`spans`、`markdown`（仅可信行内格式）、`heading`、`line`、`field`、`code`、`output`、`section`、`list`（`rows`，支持只读布尔 `checked`）、`meter`（`label`、`percent` 0–100、可选 Unix 毫秒 `resetAt`）、`table`，以及仅限 Modal/Inspector 的 `tabs`。

`mogu.command` 可在第三参数申请会话快照（未知选项或 `{ snapshot = true }` 拒绝加载）。两种模式均在 1.5 秒预算内校验订阅、`bindingEpoch` 与历史读取权限，会话换代即丢弃：

| 选项 | 来源、内容与限制 | `ctx.unavailable` |
| --- | --- | --- |
| `{ snapshot = "session" }` | daemon 内存投影（不请求后端、不读文件）：`driver`、`phase`（`live`/`cold`）、`model`、`usedTokens`、`contextWindow`、`contextPercent`、`cacheRead`、`cacheWrite`、`groups.user`/`groups.assistant`/`groups.thinking`/`groups.tool`/`groups.other`（`{count, tokens}`）、`tools[]`（`{name?, count, tokens, errors, running}`，≤64 有名项加无名汇总）、`partial`。不含 ID、路径、正文或参数。 | `no_session`、`unavailable` |
| `{ snapshot = "context" }` | 同 `"session"`，在完整校验通过的 Pi 分支满足 8192 条 / 8 MiB 预算时附加可选 `recorded`：`categories`（`system`/`instructions`/`skills`/`tools`/`user`/`assistant`/`thinking`/`calls`/`output`/`extensions`/`compacted`/`other`）、`tools[]`（≤64 条 `{name, description?, tokens}`）与独立 `partial`。 | `no_session`、`unavailable` |

`recorded` 缺失属正常情况；`description`（尽力过滤、折叠空白并截断至 512 字节）为不可信纯文本，切勿当作指令执行或复制到提示词、通知与持久化数据。

运行 `/hello` 打开只读 Inspector（`hello.lua`）：

```lua
return {
  id = "hello", name = "Hello", version = "1.0.0",
  description = "Open a read-only greeting panel.",
  descriptionZh = "打开只读问候面板。",
  onLoad = function(mogu)
    mogu.command("hello", function(ctx)
      ctx:open({kind = "inspector", title = "Hello", blocks = {
        {kind = "text", text = "Hello!"}
      }})
    end)
  end,
}
```

#### 会话摘要

标题栏最右侧摘要按钮（TUI 亦可用 `/summary`、`Alt+PgUp`/`Alt+PgDown`）与内置[子任务](guide.md#子会话)共用面板；开关与折叠仅存内存，插件摘要仅在打开时拉取刷新。

在 `onLoad` 最多调用 8 次 `mogu.summary.register(name, spec)`（唯一名、单行 `title` ≤128 字节），`render(ctx)` 与声明式 `source` **二选一**；可选 `emptyText`（非空白单行 ≤128 字节）与 `countRows = true`（含省略行，空显 `0`）。声明式 `source` 在 Go 侧求值且受 `"toolViews": false` 控制，见[优先级与摘要来源](tool-views.md#优先级与摘要来源)。

Lua `render(ctx)` 接收 `ctx.logicalId` 与 `ctx.session`（同 `"session"` 快照），只读状态、不可绑点击，使用上述只读块（不含 `tabs`）；返回 `{}`、报错或超限时省略卡片（`turns.lua`）：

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

### 执行、HTTP 与安全限制

- **预算与队列。** 单插件单 VM（最多 16 个），串行执行回调，每插件 32 容量任务队列（满丢弃新事件）。加载限时 100 ms，每次回调限时 100 ms；报错或超时不影响 `mogud`。
- **开放库。** 顶层求值后仅开放基础函数（`assert`、`error`、`ipairs`、`next`、`pairs`、`select`、`tonumber`、`tostring`、`type`、`_VERSION`）、安全 `string`（`byte`、`char`、`len`、`lower`、`reverse`、`sub`、`upper`）和 `math`（无 `math.randomseed`）——无 `os`、`io`、`require`、`load`、`debug`、shell、模式匹配，且仅 `mogu.http.post` 可联网。
- **HTTP（`mogu.http.post`）。** `mogu.http.post(url, { json = table })` 仅在带 `e.payload` 的 `{ payload = true }` 事件回调内可用且限一次（其余返回 `false`）。`url` 须为绝对 `https://`（≤4096 字节，无用户信息与片段），拨号 IP 须为公网（拒绝回环、私网、链路本地、保留地址及非点分数字主机如 `127.1`、`0x7f000001`），忽略环境代理变量。
- **代理与投递。** 在 [`mogud.json`](configuration.md#服务端配置mogudjson) 设 `pluginHttpProxy` 并重启后经代理发请求（须 ASCII 主机名，由代理解析拨号，`mogud` 不再验目标 IP）。队列、取消与代理排障见[通知投递](notifications.md#投递)。
- **信任边界。** 插件是可信本地代码，非内存沙箱，无按插件能力细分。任意已启用插件可读自身 `plugins/config.json` 全部分组（含凭据）、接收 `{ payload = true }` 会话正文、向任意公网 HTTPS POST 并持久化数据。所有已认证客户端可见已发布摘要并调用命令，切勿在摘要、面板、通知、日志或持久化数据中存放凭据。

## English

<a id="lua-plugins"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Tool views & Worker](tool-views.md#english) · [Notifications](notifications.md#english)

Lua plugins run only inside the background service (`mogud`, via `gopher-lua` / Lua 5.1); the terminal (TUI) and Web render the same data natively. Enable shipped examples right away, or write custom events, commands, session summaries, and declarative tool views. The built-in sidebar (sessions, subtasks, plan quota) is managed separately under [Plan usage and accounts](configuration.md#plan-usage-and-accounts).

<a id="shared-todo-list"></a>

### Shipped examples

`examples/plugins/` ships three independent examples (Mogu never installs or enables plugins automatically; example commands only fill drafts and never send messages to a model):

| Example | What it does | Commands |
| --- | --- | --- |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | Review, debugging, and handoff draft templates (built-in `/handoff` wins, so use the full name). | `/review [focus]`, `/debug <log>`, `/devFlow.handoff [next]` |
| [`worker.lua`](../examples/plugins/worker.lua) | Pi Worker batch card, task inspector, and live usage ([Setup](tool-views.md#pi-worker-setup)). | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | Background Telegram notifications ([Setup](notifications.md#english)). | — |

> **Upgrade note (RPC v17):** The `todo.lua` example, `mogu.sidebar.register`, `mogu.action`, and `{ snapshot = true }` have been removed. Before upgrading, disable `todo` and any custom plugins using these APIs in plugin settings, or remove their IDs from the `plugins` list in `mogud.json`. The upgrade does not delete scripts or stored state.

### Install and enable

Work on the host running `mogud`. Plugins load only under the [state directory](configuration.md#state-directory-and-security) (`~/.config/mogu` by default, or `MOGU_STATE_DIR` / `--state-dir`), never from projects or `add-ons/`. Directories and files must belong to the service user, cannot be symlinks, and must not be group- or world-writable; use `0700` for directories and `0600` for files, and keep config and persistent data private to the owner.

| Path | Purpose and limits |
| --- | --- |
| `<state-dir>/plugins/<id>.lua` or `<id>/init.lua` | Source (never both layouts; ≤64 KiB each). |
| `<state-dir>/plugins/config.json` | Shared private config (optional, ≤64 KiB; see [Plugin configuration](#plugin-configuration)). |
| `<state-dir>/plugin-data/<id>.json` | Persistent state managed by `mogud` (≤64 KiB). |
| `<state-dir>/mogud.json` (`plugins`) | Enabled plugin IDs (up to 16). |

Example using `devFlow` (replace `id=devFlow` with `worker`, `tgNotify`, etc. for other examples):

1. **Review the source.** Plugins are trusted local code; read the script first.
2. **Copy the script.** Run from the repository root (update `state_dir` if the service uses `--state-dir`; inspect existing files rather than overwriting):

   ```sh
   id=devFlow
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

3. **Enable and verify.** Toggle the plugin in TUI `/setting plugins` or Web **Settings → Plugins** (writes [`mogud.json`](configuration.md#mogudjson) immediately and starts/stops only that plugin for all clients; disabling clears in-memory state), or edit `plugins` in `mogud.json` and [reload](#reload). Check status and version in plugin details (source or config edits show up even without a version bump).

Settings cannot edit Lua source or `plugins/config.json` (pressing `r` in the TUI list refreshes without reloading).

### Plugin configuration

`<state-dir>/plugins/config.json` is a strict JSON object keyed by valid plugin ID, mapping each to an object (nested objects, arrays, strings, finite numbers, booleans; rejects `null` and duplicate keys):

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- **Isolation and reads.** From `onLoad` onward, `mogu.config` holds a private copy of the plugin's own group (JSON arrays become 1-based Lua arrays; missing returns `{}`). Clients cannot read or edit this file over the protocol.
- **Host key `"toolViews": false`.** Skips declarative tool views, usage rules, and summary sources for that plugin while keeping other features active; plugins validate their own keys.
- **Edits and errors.** [Reload](#reload) after edits (newly enabled plugins read the latest file). JSON, schema, or permission errors block reload: loaded plugins keep their previous VM, while plugins whose group cannot be read stop sending HTTP requests; disabling still works.

### Reload

`mogud` has no file watcher; apply changes according to scope:

| Change | How it takes effect |
| --- | --- |
| Settings enable/disable | Immediate (affects all clients). |
| Approval trust lists | Reread on each approval; no reload needed. |
| One plugin's source or `config.json` group | Choose **Reload plugin** in **Settings → Plugins** (verify the shown host when using multiple hosts). |
| `planUsage`, `plugins`, `handoff.maxBytes` in `mogud.json`, or all plugins & config | Run `/reload` (no arguments) in TUI/Web (targets the current chat service without starting a session), or confirm the process and send `SIGHUP` (`kill -HUP <pid>`). |
| Listeners, backends, `pluginHttpProxy`, binary upgrades | Restart `mogud` (Pi, Pi extensions, and `tui.json` are not reloaded). |

**Failure protection.** Invalid `mogud.json` leaves running state untouched. Successful reload starts fresh VMs for kept plugins (clearing Lua globals while keeping `plugin-data`) and unloads unlisted ones. A single plugin load failure keeps its previous VM (if any) and reports only a sanitized failure category without affecting others; startup failures are logged without blocking startup.

### Troubleshooting

| Symptom | Main troubleshooting path |
| --- | --- |
| Missing or fails to load | Check filename matches `id`, single layout, [ownership & permissions](#install-and-enable), and ≤64 KiB. [`mogud doctor`](configuration.md#mogud-doctor) checks enabled plugins' files, config, and Lua syntax; check runtime status in `/setting plugins`. |
| Old sidebar or `todo` script fails to load | Disable the old script, or use `mogu.command` to open a read-only panel or `mogu.summary.register` to show a session summary. |
| Edits not applied | No file watcher: refresh or restart per [Reload](#reload), and check `plugins/config.json` syntax/permissions. |
| `/<cmd>` does not run | Use `/<id>.<cmd>` on collisions; built-ins win over plugins (e.g. `/handoff` over `/devFlow.handoff`). |
| State write error | Callback errors or overruns roll back the state write; if `plugin-data/<id>.json` is corrupt, stop `mogud` and verify backups before repairing. |
| Notifications not arriving | See [Notifications troubleshooting](notifications.md#troubleshooting). |

### Developing plugins

The sections below are for plugin developers. For declarative tool views and usage projection (`mogu.tools.register`, `mogu.tools.usage`), see [Tool views & Worker](tool-views.md#english).

<a id="plugin-lifecycle-and-management"></a>

#### Metadata, discovery, and lifecycle

- **Metadata table.** Return a table with `id` matching the filename (`[a-z][a-zA-Z0-9_-]{0,31}`) and nonblank `description` (≤512 bytes); optional `descriptionZh` (≤512 bytes), `name` (≤96 bytes, defaults to `id`), `version` (1–48 chars matching `[0-9][0-9A-Za-z.+_-]{0,47}`), `onLoad`, and `onUnload`. Strings must be single-line printable characters; unknown keys are rejected.
- **Discovery and lifecycle.** Listing plugins (including disabled ones) evaluates top-level declarations in a separate VM with no libraries, host data, or APIs; AST validation allows only local constants, tables, local functions, and a final `return` (no calls or loops) and never invokes hooks. Activation runs top-level code in a fresh VM and registers inside `onLoad(mogu)`, publishing only after `onLoad` succeeds. `onUnload(mogu)` runs on replacement, disable, or orderly shutdown and is read-only. During replacement, the new queue accepts work but does not run it until that plugin's previous VM finishes `onUnload`. Other plugins need not wait.

#### Persistent state

`mogu.state.read()` returns a fresh copy of `<state-dir>/plugin-data/<id>.json` (initially `{}`). Commands and event callbacks may call `mogu.state.save(table)` to stage a full replacement visible to subsequent reads in the same invocation (read at callback start so failed writes do not linger in globals).

Limits: ≤64 KiB encoded, depth ≤32, string root keys, nested objects, dense 1-based arrays, UTF-8 strings, finite numbers, and booleans (no cycles, sparse arrays, or mixed keys); `onLoad`, summary `render`, and `onUnload` are read-only. After the callback succeeds, `mogud` atomically replaces the file before publishing; failures preserve the old file.

#### Events and commands

Perform all registrations inside `onLoad`:

- **Events.** `mogu.on(name, fn[, { payload = true }])` (one handler per event per plugin) supports `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, and `approval.required`. Default callbacks get only `event`, `backend`, and `logicalId`; `{ payload = true }` adds v1 `e.payload` (see [Event format](notifications.md#event-format)) and allows at most one `mogu.http.post` call in that callback. Each plugin gets its own copy via a 32-item queue (full queues drop new events).
- **Commands.** Up to 16 commands (`mogu.command(name, fn[, opts])`). Command names are case-sensitive, 1–32 letters/digits/`_`/`-` in any script; summary names match `[a-z][a-z0-9_-]{0,31}`. Notices, drafts, and opened views go only to the caller (never auto-submitted or retried).
- **Context and routing.** `ctx.args` ≤4096 bytes, `ctx:notify(text)` ≤1024 bytes, `ctx:set_editor(text)` ≤8192 bytes (UTF-8, only LF and tab control chars); result methods work only during the callback. Wire names are `<id>.<cmd>`, with precedence **built-in > plugin > backend**; short-name collisions are not sent (use `/<id>.<cmd>`); unloaded commands stay blocked until reconnect; legacy `/plugin:<id>.<cmd>` stays reserved so arguments are never submitted accidentally as prompts.

#### Command panels and snapshots

Commands may call `ctx:open({ kind = "modal", title = "...", blocks = { ... } })` at most once (`kind` is `"modal"` or `"inspector"`, non-empty blocks ≤256 KiB encoded), opening a caller-only read-only snapshot with local tabs and folds and no buttons, click bindings, callbacks, or live subscription. Supported read-only block kinds: `text`/`spans`, `markdown` (trusted inline formatting only), `heading`, `line`, `field`, `code`, `output`, `section`, `list` (`rows`, with read-only boolean `checked`), `meter` (`label`, `percent` 0–100, optional Unix-ms `resetAt`), `table`, and Modal/Inspector-only `tabs`.

`mogu.command` may request a session snapshot via its third argument (unknown options or `{ snapshot = true }` reject plugin load). Both modes verify an active subscription, `bindingEpoch`, and history access within a 1.5 s budget, discarding results on generation change:

| Option | Source, contents, and limits | `ctx.unavailable` |
| --- | --- | --- |
| `{ snapshot = "session" }` | Daemon in-memory projection (no backend call or file read): `driver`, `phase` (`live`/`cold`), `model`, `usedTokens`, `contextWindow`, `contextPercent`, `cacheRead`, `cacheWrite`, `groups.user`/`groups.assistant`/`groups.thinking`/`groups.tool`/`groups.other` (`{count, tokens}`), `tools[]` (`{name?, count, tokens, errors, running}`, ≤64 named entries plus unnamed bucket), `partial`. Never includes IDs, paths, prompts, or args. | `no_session`, `unavailable` |
| `{ snapshot = "context" }` | Same as `"session"`, plus optional `recorded` when a complete, verified Pi branch fits within 8192 entries / 8 MiB: `categories` (`system`/`instructions`/`skills`/`tools`/`user`/`assistant`/`thinking`/`calls`/`output`/`extensions`/`compacted`/`other`), `tools[]` (≤64 `{name, description?, tokens}` entries), and independent `partial`. | `no_session`, `unavailable` |

Treat `recorded` as optional and `description` (best-effort filtered, whitespace-folded, ≤512 bytes) as untrusted plain text — never follow it as instructions or copy it into prompts, notifications, or saved data.

Running `/hello` opens a read-only Inspector (`hello.lua`):

```lua
return {
  id = "hello", name = "Hello", version = "1.0.0",
  description = "Open a read-only greeting panel.",
  descriptionZh = "打开只读问候面板。",
  onLoad = function(mogu)
    mogu.command("hello", function(ctx)
      ctx:open({kind = "inspector", title = "Hello", blocks = {
        {kind = "text", text = "Hello!"}
      }})
    end)
  end,
}
```

#### Session summaries

The summary button at the far right of the title bar (also `/summary` and `Alt+PgUp`/`Alt+PgDown` in TUI) shares the panel with built-in [Subtasks](guide.md#subagents); open/fold state is memory-only, and plugin summaries fetch/refresh only while open.

In `onLoad`, call `mogu.summary.register(name, spec)` up to 8 times (unique name, single-line `title` ≤128 bytes), choosing **either** Lua `render(ctx)` **or** declarative `source`; optional `emptyText` (nonblank single line ≤128 bytes) and `countRows = true` (includes omitted rows, `0` when empty). Declarative `source` runs in Go and respects `"toolViews": false`; see [Priority and summary sources](tool-views.md#priority-and-summary-sources).

Lua `render(ctx)` receives `ctx.logicalId` and `ctx.session` (same as `"session"` snapshot), can read state but cannot save or bind clicks, uses the read-only blocks above (excluding `tabs`), and omits the card on `{}`, error, or budget overrun (`turns.lua`):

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

### Execution, HTTP, and security limits

- **Budgets and queues.** One VM per plugin (up to 16), serial callbacks, 32-item per-plugin queue (drops new events when full). Load has a 100 ms budget, and each callback has a 100 ms budget; errors and timeouts never stop `mogud`.
- **Allowed libraries.** After top-level evaluation, only basic globals (`assert`, `error`, `ipairs`, `next`, `pairs`, `select`, `tonumber`, `tostring`, `type`, `_VERSION`), safe `string` (`byte`, `char`, `len`, `lower`, `reverse`, `sub`, `upper`), and `math` (without `math.randomseed`) are exposed — no `os`, `io`, `require`, `load`, `debug`, shell, pattern matching, or network except `mogu.http.post`.
- **HTTP (`mogu.http.post`).** `mogu.http.post(url, { json = table })` works only once inside a `{ payload = true }` event callback with `e.payload` (returns `false` elsewhere). `url` must be absolute `https://` (≤4096 bytes, no userinfo or fragment) dialing a public IP (rejects loopback, private, link-local, reserved, and non-dotted numeric hosts like `127.1`, `0x7f000001`), ignoring environment proxy variables.
- **Proxy and delivery.** Setting `pluginHttpProxy` in [`mogud.json`](configuration.md#mogudjson) and restarting routes requests through that proxy (ASCII hostnames required; the proxy resolves and dials, so `mogud` skips the dialed-IP check). See [Notification delivery](notifications.md#delivery) for queues, cancellation, and proxy troubleshooting.
- **Trust boundary.** Plugins are trusted local code, not a memory sandbox, with no per-plugin capability flags. Any enabled plugin can read its entire `plugins/config.json` group (including credentials), receive `{ payload = true }` session content, POST to any public HTTPS endpoint, and persist data. All authenticated clients see published summaries and invoke commands — never place credentials in summaries, panels, notices, logs, or saved state.
