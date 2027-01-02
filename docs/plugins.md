# Lua 插件 / Lua plugins

## 简体中文

[English](#english) · [文档](../README.md#文档) · [安装](#安装并启用) · [重载](#重载) · [排障](#排障) · [开发](#开发插件) · [工具视图](tool-views.md) · [通知](notifications.md)

Lua 5.1 插件只在 `mogud` 运行，终端和 Web 渲染同一份数据。内置侧栏和[套餐额度](configuration.md#套餐额度与账号)无需插件。

**只启用审阅过的脚本。** 插件可读自己的私有配置、接收会话正文、发 HTTPS 请求并保存数据。Mogu 不自动安装或启用插件。

<a id="共享待办-todo"></a>

### 示例插件

| 示例 | 作用 | 命令 |
| --- | --- | --- |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | 评审、排障与交接草稿模板（内置 `/handoff` 优先，故用全名）。 | `/review [重点]`、`/debug <日志>`、`/devFlow.handoff [下一步]` |
| [`worker.lua`](../examples/plugins/worker.lua) | Pi Worker 批次卡片、任务详情与实时用量（[启用](tool-views.md#启用-pi-worker)）。 | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | 后台发送 Telegram 通知（[配置](notifications.md)）。 | — |

命令只填草稿，不代发消息。升级到 RPC v17 前，请在设置或 `mogud.json` 的 `plugins` 中停用 `todo` 和使用 `mogu.sidebar.register`、`mogu.action` 或 `{ snapshot = true }` 的脚本。升级不删脚本或数据。

### 安装并启用

在 **`mogud` 主机**操作。只加载[状态目录](configuration.md#状态目录与安全)下的插件，不读项目目录或 `add-ons/`。路径须归服务用户，不能是符号链接，组和其他人不可写。建议目录 `0700`、文件 `0600`，配置和状态不得对他人开放。

1. 保存并审阅上表中的 `devFlow.lua`。有源码时可直接进入 `examples/plugins/`。
2. 在脚本所在目录执行。换插件只改首行，如 `id=worker` 或 `id=tgNotify`。用过 `--state-dir` 时同步调整 `state_dir`。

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
       install -m 0600 "$id.lua" "$dest"
   fi
   ```

3. 用 `/setting plugins` 或 Web「设置 → 插件」启用，核对状态和版本。开关立即写入 [`mogud.json`](configuration.md#服务端配置mogudjson)，对全部客户端生效，停用清空内存状态。源码或配置变化会单独标注。

设置不能编辑脚本或配置。终端 `r` 只刷新列表，不重载。

| 相对状态目录的路径 | 限制 |
| --- | --- |
| `plugins/<id>.lua` 或 `plugins/<id>/init.lua` | 二选一，源码 ≤64 KiB |
| `plugins/config.json` | 可选，≤64 KiB |
| `plugin-data/<id>.json` | 服务维护，≤64 KiB |
| `mogud.json` 的 `plugins` | 最多 16 个 ID |

### 插件配置

`plugins/config.json` 按插件 ID 分组。每组是对象，可嵌套对象、数组、字符串、有限数字和布尔值，禁止 `null` 和重复键。

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- `onLoad` 起，`mogu.config` 是本组副本；缺失为 `{}`，数组从 1 开始。客户端协议不读写配置。
- `"toolViews": false` 关闭该插件的视图、用量投影和声明式摘要来源，其他功能不变。其余键由插件校验。
- 修改后[重载](#重载)，新启用则自动读取。格式或权限错误阻止重载，旧 VM 保留；读不到自身分组的插件停止 HTTP 请求，仍可停用。

### 重载

`mogud` 不监听文件。多主机先核对目标主机。

| 改动 | 操作 |
| --- | --- |
| 单个插件源码或配置 | 设置 → 插件 → 重新加载插件 |
| 全部插件、手改 `plugins`、`planUsage`、`handoff.maxBytes` | 在当前对话运行无参数 `/reload`（不新建会话），或核对进程后 `kill -HUP <pid>`（`SIGHUP`） |
| 监听、后端、`pluginHttpProxy`、程序升级 | 重启 `mogud`。服务重载不更新 Pi、Pi 扩展或 `tui.json` |
| 审批信任 | 每次审批重读 |

`mogud.json` 无效时保持现状。成功重载会重建 VM（重置全局变量，保留 `plugin-data`），卸载未列出的插件。单个插件失败保留旧 VM（如有），只报脱敏类别，不影响其他插件或服务启动。

### 排障

| 现象 | 处理 |
| --- | --- |
| 缺失或加载失败 | 查文件名、`id`、两种布局、权限和大小。[`mogud doctor`](configuration.md#离线检查mogud-doctor) 检查启用项的文件、配置和语法；运行状态看 `/setting plugins` |
| 旧侧栏或 `todo` 失败 | 停用或改用 `mogu.command` 只读面板、`mogu.summary.register` 摘要 |
| 改动未生效 | 检查配置格式与权限，再[重载](#重载) |
| 命令冲突 | 改用全名 `/<id>.<命令>`，内置命令优先 |
| 状态写入失败 | 回调报错或超限会回滚。文件损坏先停 `mogud`，核对备份再修复 |
| 通知未送达 | [通知排障](notifications.md#排障) |

### 开发插件

工具视图和用量投影见 [`mogu.tools.register` 与 `mogu.tools.usage`](tool-views.md)。

<a id="生命周期与管理"></a>

#### 元数据、发现与生命周期

脚本返回表。所有字符串须单行可打印，拒绝未知键。

| 字段 | 约束 |
| --- | --- |
| `id`、`description` | 必填。ID 与文件名相同，匹配 `[a-z][a-zA-Z0-9_-]{0,31}`；说明非空白，≤512 字节 |
| `descriptionZh`、`name`、`version` | 可选。中文说明 ≤512 字节；名称 ≤96 字节，默认 `id`；版本匹配 `[0-9][0-9A-Za-z.+_-]{0,47}` |
| `onLoad`、`onUnload` | 可选。注册用 `onLoad(mogu)`；替换、停用或正常关闭时执行只读 `onUnload(mogu)` |

发现插件（含未启用项）时，在无库、宿主数据或 API 的独立 VM 中求值。顶层只允许局部常量、表、局部函数和末尾 `return`，禁止调用与循环，不跑钩子。启用时新 VM 完成 `onLoad` 即发布，先排队，等同插件旧 VM 卸载后执行。

#### 插件持久化

- 每次回调用 `mogu.state.read()` 获取独立副本，初始 `{}`。仅命令和事件可用 `mogu.state.save(table)` 暂存完整替换，本次立即可读。回调成功才原子落盘并发布；失败保留旧文件，不依赖全局变量回滚。
- 编码 ≤64 KiB，深度 ≤32，根键为字符串。允许对象、从 1 开始的连续数组、UTF-8 字符串、有限数字和布尔值；禁止循环、稀疏数组和混合键。`onLoad`、`render`、`onUnload` 只读。

#### 事件与命令

在 `onLoad` 注册：

- `mogu.on(name, fn[, { payload = true }])`：每插件每事件一次。支持 `turn.completed`、`turn.failed`、`turn.cancelled`、`input.required`、`approval.required`。默认仅 `event`、`backend`、`logicalId`；选择载荷后附 [v1 `e.payload`](notifications.md#事件格式)，允许一次 `mogu.http.post`。
- `mogu.command(name, fn[, opts])`：最多 16 个，区分大小写。名称限 1–32 个字母、数字、`_` 或 `-`。`ctx.args` ≤4096 字节，`ctx:notify(text)` ≤1024，`ctx:set_editor(text)` ≤8192。使用 UTF-8，控制符只允许换行和制表符。结果方法仅当次回调可用，只返回发起者，不代发、不重试。
- 内置 > 插件 > 后端。协议用 `<id>.<命令>`。短名冲突不发送；卸载后拦截到重连。旧 `/plugin:<id>.<命令>` 始终保留，防止误投。

#### 命令面板与快照

每次命令可用一次 `ctx:open`，返回只读 `"modal"` 或 `"inspector"`。非空 `blocks` 编码 ≤256 KiB。可本地切页和折叠，不支持按钮、点击绑定、回调或订阅。例：`hello.lua` 注册 `/hello`。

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

支持 `text` / `spans`、`markdown`（可信行内格式）、`heading`、`line`、`field`、`code`、`output`、`section`、`list`（`rows` 可带只读布尔 `checked`）、`meter`（`label`、`percent` 0–100、可选 Unix 毫秒 `resetAt`）、`table`。`tabs` 仅限 Modal / Inspector。

`mogu.command` 第三个参数可申请快照。未知选项或 `{ snapshot = true }` 拒绝加载。在 1.5 秒内校验订阅、`bindingEpoch` 与历史读取权限，会话换代即丢弃。

| 选项 | 来源、内容与限制 | `ctx.unavailable` |
| --- | --- | --- |
| `{ snapshot = "session" }` | daemon 内存投影（不请求后端、不读文件）：`driver`、`phase`（`live`/`cold`）、`model`、`usedTokens`、`contextWindow`、`contextPercent`、`cacheRead`、`cacheWrite`、`groups.user`/`groups.assistant`/`groups.thinking`/`groups.tool`/`groups.other`（`{count, tokens}`）、`tools[]`（`{name?, count, tokens, errors, running}`，≤64 有名项加无名汇总）、`partial`。不含 ID、路径、正文或参数。 | `no_session`、`unavailable` |
| `{ snapshot = "context" }` | 同 `"session"`，在完整校验通过的 Pi 分支满足 8192 条 / 8 MiB 预算时附加可选 `recorded`：`categories`（`system`/`instructions`/`skills`/`tools`/`user`/`assistant`/`thinking`/`calls`/`output`/`extensions`/`compacted`/`other`）、`tools[]`（≤64 条 `{name, description?, tokens}`）与独立 `partial`。 | `no_session`、`unavailable` |

`recorded` 缺失属正常情况；`description`（尽力过滤、折叠空白并截断至 512 字节）为不可信纯文本，切勿当作指令执行或复制到提示词、通知与持久化数据。

#### 会话摘要

标题栏摘要按钮或终端 `/summary`、`Alt+PgUp` / `Alt+PgDown` 打开与[子任务](guide.md#子会话)共用的面板。只在打开时刷新，开关与折叠仅存内存。

- `onLoad` 内最多 8 个 `mogu.summary.register(name, spec)`。名称唯一且匹配 `[a-z][a-z0-9_-]{0,31}`。`title` 和可选 `emptyText` 单行非空，≤128 字节。`countRows = true` 包含省略行，空显 `0`。
- `render(ctx)` 和 [`source`](tool-views.md#优先级与摘要来源) 二选一。`source` 由 Go 求值，受 `"toolViews": false` 控制。
- `render` 读 `ctx.logicalId`、`ctx.session`（`"session"` 快照）和只读状态。返回只读块，不含 `tabs`。`{}`、错误或超限时省略卡片。例：`turns.lua`。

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

- **执行：** 每插件一个 `gopher-lua` VM，串行回调。加载和每次回调各限 100 ms。每插件队列容量 32，满时丢新事件。超时或报错不影响服务。
- **库：** 顶层求值后只开放 `assert`、`error`、`ipairs`、`next`、`pairs`、`select`、`tonumber`、`tostring`、`type`、`_VERSION`，`string` 的 `byte`、`char`、`len`、`lower`、`reverse`、`sub`、`upper` 和 `math`（无 `math.randomseed`）。无 `os`、`io`、`require`、`load`、`debug`、shell 或模式匹配。
- **联网：** 仅带载荷的事件回调能用一次 `mogu.http.post(url, { json = table })`，否则返回 `false`。仅绝对 `https://` URL，≤4096 字节，无用户信息和片段。直连只拨公网 IP，拒绝回环、私网、链路本地、保留地址及 `127.1`、`0x7f000001` 等数字简写，不读环境代理。
- **代理：** 配置 [`pluginHttpProxy`](configuration.md#服务端配置mogudjson) 并重启后仅接受 ASCII 主机名。由代理解析和拨号，服务不再验目标 IP。见[通知投递](notifications.md#投递)。
- **信任：** 无内存隔离或按插件细分授权。已认证客户端都能读摘要、调用命令。不要在摘要、面板、通知、日志或持久化状态中放凭据。

## English

<a id="lua-plugins"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Install](#install-and-enable) · [Reload](#reload) · [Troubleshooting](#troubleshooting) · [Development](#developing-plugins) · [Tool views](tool-views.md#english) · [Notifications](notifications.md#english)

Lua 5.1 plugins run only in `mogud`. Terminal and Web render the same data. The built-in sidebar and [plan quota](configuration.md#plan-usage-and-accounts) don't require plugins.

**Review scripts before enabling them.** Plugins can read their own private configuration, receive session text, send HTTPS requests, and store data. Mogu never installs or enables plugins automatically.

<a id="shared-todo-list"></a>

### Shipped examples

| Example | What it does | Commands |
| --- | --- | --- |
| [`devFlow.lua`](../examples/plugins/devFlow.lua) | Review, debugging, and handoff draft templates (built-in `/handoff` wins, so use the full name). | `/review [focus]`, `/debug <log>`, `/devFlow.handoff [next]` |
| [`worker.lua`](../examples/plugins/worker.lua) | Pi Worker batch card, task inspector, and live usage ([Setup](tool-views.md#pi-worker-setup)). | — |
| [`tgNotify.lua`](../examples/plugins/tgNotify.lua) | Background Telegram notifications ([Setup](notifications.md#english)). | — |

Example commands fill drafts without sending them. Before RPC v17, disable `todo` and scripts using `mogu.sidebar.register`, `mogu.action`, or `{ snapshot = true }` in Settings or the `plugins` list in `mogud.json`. Upgrades keep scripts and data.

### Install and enable

Work on the **`mogud` host**. Only the [state directory](configuration.md#state-directory-and-security) is searched, never projects or `add-ons/`. Paths must belong to the service user. No symlinks or group/other writes. Prefer `0700` directories and `0600` files. Configuration and state must be private.

1. Save and review `devFlow.lua` from the table above. In a checkout, go to `examples/plugins/`.
2. Run from the script's directory. Change the first line for other plugins, e.g. `id=worker` or `id=tgNotify`. Adjust `state_dir` if you use `--state-dir`.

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
       install -m 0600 "$id.lua" "$dest"
   fi
   ```

3. Enable it via `/setting plugins` or Web Settings → Plugins. Check status and version. The switch updates [`mogud.json`](configuration.md#mogudjson) immediately for all clients. Disabling clears in-memory state. Source and configuration changes are marked separately.

Settings can't edit scripts or configuration. Terminal `r` refreshes the list without reloading.

| Path under the state directory | Limit |
| --- | --- |
| `plugins/<id>.lua` or `plugins/<id>/init.lua` | One layout only, source ≤64 KiB |
| `plugins/config.json` | Optional, ≤64 KiB |
| `plugin-data/<id>.json` | Service-managed, ≤64 KiB |
| `plugins` in `mogud.json` | Up to 16 IDs |

### Plugin configuration

`plugins/config.json` maps plugin IDs to objects. Nested objects, arrays, strings, finite numbers, and booleans are allowed. No `null` or duplicate keys.

```json
{
  "tgNotify": { "tg_token": "123456:EXAMPLE-BOT_TOKEN", "tg_chat": "-1001234567890" },
  "worker": { "toolViews": false }
}
```

- From `onLoad`, `mogu.config` holds a copy of the plugin's section or `{}`, with 1-based arrays. No client protocol access.
- `"toolViews": false` disables only that plugin's views, usage projections, and declarative summary sources. Plugins validate other keys.
- [Reload](#reload) after edits. Newly enabled plugins read the latest file. Bad format or permissions block reload. Old VMs remain; plugins unable to read their section stop HTTP requests. Disabling still works.

### Reload

`mogud` doesn't watch files. Check the target host first.

| Change | Action |
| --- | --- |
| One plugin's source or config | Settings → Plugins → Reload plugin |
| All plugins, manual `plugins`, `planUsage`, or `handoff.maxBytes` edits | Run `/reload` without arguments on the current chat host (no new session), or verify the process and `kill -HUP <pid>` (`SIGHUP`) |
| Listeners, backends, `pluginHttpProxy`, binary upgrades | Restart `mogud`. A reload doesn't update Pi, Pi extensions, or `tui.json` |
| Approval trust | Reread on each approval |

Invalid `mogud.json` leaves runtime unchanged. Successful reloads rebuild VMs (reset globals, keep `plugin-data`) and unload unlisted plugins. Individual failures keep the previous VM if available and report a redacted category without blocking other plugins or startup.

### Troubleshooting

| Symptom | Action |
| --- | --- |
| Missing or fails to load | Check filename, `id`, duplicate layouts, permissions, and size. [`mogud doctor`](configuration.md#mogud-doctor) checks enabled files, configuration, and syntax. See `/setting plugins` for runtime state |
| Old sidebar or `todo` fails | Disable or replace with `mogu.command` read-only panels and `mogu.summary.register` summaries |
| Edits don't apply | Check configuration format and permissions, then [reload](#reload) |
| Command conflict | Use `/<id>.<command>`. Built-ins win |
| State write fails | Callback errors or limit overruns roll back writes. For corruption, stop `mogud` and check backups before repair |
| Missing notifications | [Notification troubleshooting](notifications.md#troubleshooting) |

### Developing plugins

For tool views and usage projections see [`mogu.tools.register` and `mogu.tools.usage`](tool-views.md#english).

<a id="plugin-lifecycle-and-management"></a>

#### Metadata, discovery, and lifecycle

Return a table. Strings must be printable single lines. Unknown keys fail.

| Fields | Constraints |
| --- | --- |
| `id`, `description` | Required. ID matches filename and `[a-z][a-zA-Z0-9_-]{0,31}`. Nonblank description ≤512 bytes |
| `descriptionZh`, `name`, `version` | Optional. Chinese description ≤512 bytes. Name ≤96 bytes, default `id`. Version matches `[0-9][0-9A-Za-z.+_-]{0,47}` |
| `onLoad`, `onUnload` | Optional. Register in `onLoad(mogu)`. Read-only `onUnload(mogu)` runs on replacement, disable, or normal shutdown |

Discovery, including disabled plugins, uses a separate VM without libraries, host data, or APIs. Top level allows only local constants, tables, local functions, and a final `return`. No calls, loops, or hooks. When enabled, new VMs start queuing after `onLoad` and run after their own predecessor unloads.

#### Persistent state

- Read a fresh copy with `mogu.state.read()` per callback, initially `{}`. Only commands and events can stage full replacements with `mogu.state.save(table)`. Reads see staged changes immediately. Success writes atomically before publishing; failure preserves the file. Don't rely on globals rolling back.
- Encoded size ≤64 KiB, depth ≤32, string root keys. Objects, dense 1-based arrays, UTF-8 strings, finite numbers, and booleans only. No cycles, sparse arrays, or mixed keys. `onLoad`, `render`, and `onUnload` are read-only.

#### Events and commands

Register in `onLoad`:

- `mogu.on(name, fn[, { payload = true }])`: once per plugin and event. Supports `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, and `approval.required`. Only `event`, `backend`, and `logicalId` by default. Opt in for [v1 `e.payload`](notifications.md#event-format) and one `mogu.http.post`.
- `mogu.command(name, fn[, opts])`: up to 16 commands. Case-sensitive names of 1–32 letters, digits, `_`, or `-`. `ctx.args` ≤4096 bytes, `ctx:notify(text)` ≤1024, `ctx:set_editor(text)` ≤8192. UTF-8, LF and tab only as controls. Result methods last one callback; outputs go only to the caller, without auto-send or retries.
- Built-ins > plugins > backends. Wire name: `<id>.<command>`. Ambiguous short names aren't sent. Unloaded commands stay intercepted until reconnect. Legacy `/plugin:<id>.<command>` stays reserved to prevent accidental sends.

#### Command panels and snapshots

Call `ctx:open` once per command for a read-only `"modal"` or `"inspector"`. Nonempty `blocks` must encode to ≤256 KiB. Local tabs and folding only; no buttons, click bindings, callbacks, or subscriptions. Example: `hello.lua` registers `/hello`.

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

Blocks: `text` / `spans`, `markdown` (trusted inline formatting), `heading`, `line`, `field`, `code`, `output`, `section`, `list` (`rows` can have read-only boolean `checked`), `meter` (`label`, `percent` 0–100, optional Unix milliseconds `resetAt`), and `table`. `tabs` is for Modal / Inspector only.

The third `mogu.command` argument can request a snapshot. Unknown options or `{ snapshot = true }` fail loading. Check subscription, `bindingEpoch`, and history access within 1.5 seconds. Discard on session replacement.

| Option | Source, contents, and limits | `ctx.unavailable` |
| --- | --- | --- |
| `{ snapshot = "session" }` | Daemon in-memory projection (no backend call or file read): `driver`, `phase` (`live`/`cold`), `model`, `usedTokens`, `contextWindow`, `contextPercent`, `cacheRead`, `cacheWrite`, `groups.user`/`groups.assistant`/`groups.thinking`/`groups.tool`/`groups.other` (`{count, tokens}`), `tools[]` (`{name?, count, tokens, errors, running}`, ≤64 named entries plus unnamed bucket), `partial`. Never includes IDs, paths, prompts, or args. | `no_session`, `unavailable` |
| `{ snapshot = "context" }` | Same as `"session"`, plus optional `recorded` when a complete, verified Pi branch fits within 8192 entries / 8 MiB: `categories` (`system`/`instructions`/`skills`/`tools`/`user`/`assistant`/`thinking`/`calls`/`output`/`extensions`/`compacted`/`other`), `tools[]` (≤64 `{name, description?, tokens}` entries), and independent `partial`. | `no_session`, `unavailable` |

Treat `recorded` as optional and `description` (best-effort filtered, whitespace-folded, ≤512 bytes) as untrusted plain text — never follow it as instructions or copy it into prompts, notifications, or saved data.

#### Session summaries

Use the title-bar summary button or terminal `/summary` and `Alt+PgUp` / `Alt+PgDown`. The panel shares space with [subtasks](guide.md#subagents). Refresh only while open. Open and fold state stays in memory.

- Register up to 8 `mogu.summary.register(name, spec)` entries in `onLoad`. Unique name matching `[a-z][a-z0-9_-]{0,31}`. Single-line nonblank `title` and optional `emptyText` ≤128 bytes. `countRows = true` counts omitted rows too, showing `0` when empty.
- Choose `render(ctx)` or [`source`](tool-views.md#priority-and-summary-sources), never both. Go evaluates `source` unless `"toolViews": false`.
- `render` reads `ctx.logicalId`, `ctx.session` (the `"session"` snapshot), and read-only state. Return read-only blocks without `tabs`. Empty `{}`, errors, or overruns omit the card. Example: `turns.lua`.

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

- **Execution:** One `gopher-lua` VM per plugin. Serial callbacks. Loading and each callback get 100 ms each. A full 32-entry plugin queue drops new events. Timeouts and errors don't fail the service.
- **Libraries:** After top-level evaluation, only `assert`, `error`, `ipairs`, `next`, `pairs`, `select`, `tonumber`, `tostring`, `type`, `_VERSION`, `string` methods `byte`, `char`, `len`, `lower`, `reverse`, `sub`, `upper`, and `math` (no `math.randomseed`). No `os`, `io`, `require`, `load`, `debug`, shell, or pattern matching.
- **Network:** Only payload event callbacks get one `mogu.http.post(url, { json = table })`; otherwise `false`. Absolute `https://` URLs ≤4096 bytes, no user info or fragment. Direct connections require public IPs. Reject loopback, private, link-local, reserved, and numeric shortcuts like `127.1` or `0x7f000001`. Ignore environment proxies.
- **Proxy:** Configure [`pluginHttpProxy`](configuration.md#mogudjson) and restart. ASCII hostnames only. The proxy resolves and dials; the service no longer checks destination IPs. See [delivery](notifications.md#delivery).
- **Trust:** No memory isolation or per-plugin grants. Any authenticated client can read summaries and invoke commands. Keep credentials out of summaries, panels, notifications, logs, and persisted state.
