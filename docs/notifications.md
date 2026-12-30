# Telegram 通知 / Notifications

## 简体中文

[English](#english) · [文档](../README.md#文档) · [Lua 插件](plugins.md)

Pi、Codex 或 Antigravity CLI 结束一轮，或在等待回答、审批时，[`tgNotify.lua`](../examples/plugins/tgNotify.lua) 会由后台服务（`mogud`）异步发送 Telegram 通知，即使终端（TUI）和 Web 均离线也能收到。

> **隐私。** 通知可能含会话输入、最终回复、问题和审批摘要并经 Telegram 传输。`mogud` 会遮盖常见凭据格式，但无法识别全部秘密，请使用自己控制的私聊、私有群组或私有频道。

### 配置

1. **准备机器人与接收方。** 向 [@BotFather](https://t.me/BotFather) 发送 `/newbot`。
   - 私聊先发 `/start`；群组先拉机器人进群，再发一条它能收到的消息（如发给它的命令）。
   - 用私密客户端查 `https://api.telegram.org/bot<TOKEN>/getUpdates` 取 `result[].message.chat.id`（**URL 含 Token**，勿留在浏览历史、日志、截图或仓库）。
   - 公开频道可用 `@channelusername`（机器人须为可发帖管理员），但切勿发送私密内容。
2. **安装脚本（暂不启用）。** 审阅 [`tgNotify.lua`](../examples/plugins/tgNotify.lua)，按[安装并启用](plugins.md#安装并启用)复制脚本（首行改为 `id=tgNotify`）。
3. **填写凭据。** 在 `<状态目录>/plugins/config.json` 添加 `tgNotify` 分组（保留其他分组）：

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

   | 字段 | 约束 |
   | --- | --- |
   | `tg_token` | Bot Token（≤256 字节）：冒号前为数字，冒号后为字母、数字、`_` 或 `-`，拼入 Telegram 请求 URL。 |
   | `tg_chat` | 非零数字 Chat ID 或 `@channelusername`（≤128 字节）。数字建议写字符串；JSON 数字须为绝对值 ≤2⁵³−1 的整数。 |

4. **启用并验证。** 在 `/setting plugins` 或 Web「设置 → 插件」启用 `tgNotify`（或加入 [`mogud.json`](configuration.md#服务端配置mogudjson) 并[重载](plugins.md#重载)），新发一轮对话验证。修改凭据或脚本后再次重载，停用即停止通知。

`tgNotify` 仅经 `mogu.config` 读自身分组，设置面板无法查看或修改凭据。两字段同时缺失或为空时不订阅也不发送；值无效或有多余键仅使本插件初始化失败且不回显配置值；共享 `config.json` 错误会阻止重载并停止投递（即使保留旧插件，配置变化或不可读时也不再投递）。

### 投递

- **异步队列。** 每插件有界事件队列，外加 2 协程、64 容量发送队列；队满丢弃新事件或请求（发送队满时 `mogu.http.post` 返回 `false`），不保证顺序。
- **不重试、不重定向、不持久化。** 单次超时 10 秒、请求体 ≤256 KiB；HTTP `2xx` 视为成功（不解析响应体），失败只记一行不含 URL 与正文的短日志。待发请求重启或断线后不补发。
- **变更边界。** 改动源码、配置分组或启停状态会停用旧队列并取消在途请求（已送达消息无法撤回）；变更前已开始的轮次不通知新订阅，不影响其他插件队列。

### 排障

1. **查看 `mogud` 日志。** 前台看 stderr，[systemd 用户服务](configuration.md#systemd-用户服务)运行 `journalctl --user -u mogud.service`。成功不记日志，失败记一行 `mogud: notify: POST not delivered: <原因>`（不含 URL 和正文）。
2. **按原因处理：**

   | 原因 | 含义与处理 |
   | --- | --- |
   | `destination not allowed` | 解析到了回环、私网或保留地址（常见于透明代理/TUN 的 fake-IP，如 `198.18.0.0/15`）。改用返回真实公网 IP 的 DNS，或按[代理](#经代理访问-telegram)配置显式代理。 |
   | `request timed out`、`request failed` | 超过 10 秒或网络/DNS/TLS 错误；通常主机需经代理访问 Telegram，见[代理](#经代理访问-telegram)。 |
   | `HTTP status <状态码>` | 请求已达 Telegram 但被拒；核对 `tg_token`、`tg_chat`，确认已 `/start` 或已入群。 |

3. **无 `mogud: notify:` 日志。** 仅表示无请求失败（`2xx` 与未发送均不记日志）。依次核对：插件在 `/setting plugins` 已启用且正常、凭据指向当前聊天、改后已重载、且测试的是**生效后新开始的轮次**。

#### 经代理访问 Telegram

`mogud` 默认直连并**忽略 `HTTPS_PROXY`、`ALL_PROXY` 等环境变量**（经代理时 `mogud` 无法核对拨号公网 IP，因此不自动使用）。无法直连时三选一：

- **显式代理（最常用）。** 在 [`mogud.json`](configuration.md#服务端配置mogudjson) 设 `"pluginHttpProxy": "http://127.0.0.1:7890"`（支持 `http`/`https`/`socks5`/`socks5h`，不支持用户名密码）并**重启 `mogud`**（不支持热重载）。此后所有插件请求经代理发出，不再校验目标 IP，但仍要求 `https://` 并校验 Telegram TLS 证书（隧道代理看不到 Token 和正文，而使用本机信任 CA 解密 TLS 的代理两者都能看到，请只填可信代理）。
- **透明代理或 TUN。** 无需改配置，但 DNS 须返回真实公网地址（fake-IP 会报 `destination not allowed`）。
- **更换主机。** 在可直连 Telegram 的主机运行 `mogud`。

<a id="自定义消息"></a>

### 自定义消息与插件开发

修改已安装的 `tgNotify.lua` 并重载即可定制。例如仅接收完成通知，替换 `EVENTS`：

```lua
local EVENTS = { "turn.completed" }
```

- **模板与副本。** 改 `message(e)` 调措辞或在 `send` 过滤；默认 HTML 模板用 `add` 在 UTF-8 边界截断并转义 `<`、`>`、`&`（改纯文本须同步去掉 `parse_mode`；Telegram 限 `text` ≤4096 字符）。插件组装 [`sendMessage`](https://core.telegram.org/bots/api#sendmessage)（支持 `link_preview_options`、`disable_notification` 等）；保留凭据校验，勿记日志或发往别处。另跑一份副本时同步改文件名、返回 `id` 与配置分组名。
- **插件接口。** `mogu.on(name, fn, { payload = true })` 订阅 v1 [事件格式](#事件格式)（`e.payload`），回调内限一次 `mogu.http.post(url, { json = table })`（仅返回是否入队）。作用域、公网 HTTPS 与安全边界见[执行、HTTP 与安全限制](plugins.md#执行http-与安全限制)。

### 事件格式

`e.payload` 为 v1 事件对象，Go 类型与限制见 [event.go](../internal/daemon/plugin/notify/event.go)：

```json
{
  "version": 1, "id": "3c5c3a401de90b04267d183f964a2b85", "event": "turn.completed",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "pi",
  "session": {
    "logicalId": "session-id", "title": "优化行情服务",
    "project": "mogu", "cwd": "/home/yao/code/mogu"
  },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "turn": {
    "input": "检查行情服务内存占用问题",
    "output": "已完成优化，相关测试通过。", "durationMs": 126000
  }
}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `version`、`id`、`event`、`timestamp` | number / string | 协议版本（`1`）、唯一 ID、[事件类型](#事件类型)、Unix 毫秒时间戳。 |
| `source.name`、`backend` | string | `mogud` 主机名与后端（如 `pi`、`codex`、`agy`）。 |
| `session.logicalId`、`session.title`、`session.project`、`session.cwd` | string | 实际执行会话 ID（交接可能新建会话）、标题、项目名与工作目录。 |
| `model.provider`、`model.id`、`model.thinking` | string | 模型提供方、模型 ID 与思考等级（后端提供时）。 |
| `turn.input`、`turn.output`、`turn.durationMs` | string / number | 本轮输入、最终回复（仅 `turn.completed`）与耗时（毫秒）。 |
| `questions[]` | array | 仅 `input.required`：`question`（string）、`options`（string[]）、`multiSelect`（boolean）。 |
| `approval` | object | 仅 `approval.required`：`type`、`title`、`description`（string）。 |
| `error` | object | 仅 `turn.failed`：`type`、`message`（string）。 |

- **截断与兼容。** Lua 中缺失可选字段为 `nil`（省略 `multiSelect` 为 false，自由输入无 `options`）。长文本截断加省略号（单字段 ≤32 KiB，整事件 ≤256 KiB，超限时可省末尾问题或选项）。请忽略未知字段与事件类型；`error.type`、`approval.type` 仅作描述，非固定枚举。
- **隐私边界。** 事件不含推理过程、完整工具参数和结果、配置凭据或系统提示词。显式交接（`session.submit` 带 `handoff:true`，即使草稿改过）、自动派发和自动唤醒父会话时省略 `turn.input`。普通消息即使含有交接标题也不省略。**最终回复仍可能引用敏感内容。** Codex 确认框可能含后端理由；带选项的审批不附带描述，以免泄露命令或主机名。

### 事件类型

| 事件 | 触发时机 |
| --- | --- |
| `turn.completed` | 本轮完成且结果已确认（成功的自动派发子会话轮次除外）。 |
| <a id="zh-turnfailed"></a>`turn.failed` | 后端确认本轮失败，包括自动派发的子会话。 |
| <a id="zh-turncancelled"></a>`turn.cancelled` | 后端确认本轮已中断。 |
| <a id="zh-inputrequired"></a>`input.required` | Agent 等待用户输入文本或选择选项。 |
| <a id="zh-approvalrequired"></a>`approval.required` | Agent 等待用户审批操作或权限。 |

- 轮次事件在整轮结算后触发一次；单次工具调用、内部多步、自动重试、运行中注入输入及 Worker 子任务不单独通知；异常退出无法确认结果时不触发。
- 子会话派发成功时自动回报父会话，不另发 `turn.completed`；但审批、问卷、失败、取消及你在子会话直接发起的轮次照常通知。
- `input.required`、`approval.required` 对每个需人工回答的请求只触发一次。[目录或全局信任](protocol.md#5-回答对话框)自动审批、设置/内部 UI、多客户端、重连与重开会话均不触发或重复。

#### 各事件特有字段示例

顶层结构同上方 `turn.completed`（`turn.cancelled` 仅省略 `turn.output`），其余事件的附加字段：

```json
{
  "turn.failed": { "error": { "type": "turn_failed", "message": "The backend reported a failed turn." } },
  "input.required": { "questions": [{ "question": "要更新哪个环境？", "options": ["staging", "production"] }] },
  "approval.required": { "approval": { "type": "commandExecution", "title": "Run command once", "description": "重新构建前移除旧的构建产物" } }
}
```

## English

<a id="notifications-telegram"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Lua plugins](plugins.md#english)

The [`tgNotify.lua`](../examples/plugins/tgNotify.lua) plugin sends Telegram notifications asynchronously from the background service (`mogud`) when a Pi, Codex, or Antigravity CLI turn finishes or waits for input or approval, even when no TUI or Web client is connected.

> **Privacy.** Notifications may include session input, final replies, questions, and approval summaries routed through Telegram. `mogud` masks common credential patterns but cannot catch every secret — use a private chat, group, or channel you control.

### Setup

1. **Prepare a bot and chat ID.** Send `/newbot` to [@BotFather](https://t.me/BotFather).
   - For private chats, send `/start` to the bot; for groups, add the bot and post a message it can receive (such as a command to it).
   - Query `https://api.telegram.org/bot<TOKEN>/getUpdates` in a private client and read `result[].message.chat.id` (**the URL contains the token** — keep it out of browser history, logs, screenshots, and repos).
   - Public channels also accept `@channelusername` (bot must be an admin with post permission), but never send private content there.
2. **Install the script (don't enable yet).** Review [`tgNotify.lua`](../examples/plugins/tgNotify.lua) and copy it per [Install and enable](plugins.md#install-and-enable) with `id=tgNotify`.
3. **Add credentials.** Add the `tgNotify` group to `<state-dir>/plugins/config.json` (preserving other groups):

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

   | Field | Accepted values |
   | --- | --- |
   | `tg_token` | Bot token (≤256 bytes): digits before `:`, then letters, digits, `_`, or `-`, placed in the Telegram request URL. |
   | `tg_chat` | Nonzero numeric chat ID or `@channelusername` (≤128 bytes). Prefer a string for numeric IDs; JSON numbers must be integers with absolute value ≤2⁵³−1. |

4. **Enable and verify.** Enable `tgNotify` in `/setting plugins` or Web **Settings → Plugins** (or add to [`mogud.json`](configuration.md#mogudjson) and [reload](plugins.md#reload)), then start a new turn to verify. Reload after editing credentials or code; disable to stop notifications.

`tgNotify` reads only its own `mogu.config` group; the settings panel cannot view or edit credentials. If both fields are missing or empty, it neither subscribes nor sends. Invalid values or extra keys fail only this plugin without echoing values; errors in shared `config.json` block reload and stop delivery (even if the old plugin stays loaded, delivery stops when config changes or cannot be read).

### Delivery

- **Async queues.** Bounded per-plugin event queue plus a 64-item send queue served by 2 workers; full queues drop new events or requests (`mogu.http.post` returns `false` when the send queue is full). Order is not guaranteed.
- **No retries, redirects, or persistence.** 10 s timeout, 256 KiB body limit; HTTP `2xx` counts as success (response body ignored), and failures log one short line omitting URL and body. Pending requests are not replayed after restarts or reconnects.
- **Turn boundary.** Changing source, config group, or enabled state retires the old queue and cancels in-flight requests (delivered messages cannot be recalled). Turns started before the change do not notify the new subscription, and other plugins' queues are unaffected.

### Troubleshooting

1. **Check the `mogud` log.** Use stderr in the foreground or `journalctl --user -u mogud.service` for the [systemd user service](configuration.md#systemd). Successes are unlogged; each failure logs `mogud: notify: POST not delivered: <reason>` (no URL or body).
2. **Match the logged reason:**

   | Reason | Meaning and fix |
   | --- | --- |
   | `destination not allowed` | Host resolved to a loopback, private, or reserved address (common with transparent proxy / TUN fake-IP such as `198.18.0.0/15`). Use DNS returning real public IPs, or configure an explicit proxy under [Proxy](#proxy). |
   | `request timed out`, `request failed` | Hit the 10 s timeout or a network/DNS/TLS error; usually the host needs a proxy to reach Telegram — see [Proxy](#proxy). |
   | `HTTP status <code>` | Telegram rejected the request; verify `tg_token` and `tg_chat`, and confirm `/start` or group membership. |

3. **No `mogud: notify:` line.** That only means no request failed (`2xx` and skipped events are unlogged). Check that `/setting plugins` shows it enabled and healthy, credentials match the chat you are watching, you reloaded after edits, and you tested a **turn started after the change took effect**.

#### Proxy

`mogud` connects directly by default and **ignores `HTTPS_PROXY`, `ALL_PROXY`, and other environment variables** (`mogud` cannot verify dialed public IPs through a proxy, so it never uses one automatically). Pick one option when direct access is unavailable:

- **Explicit proxy (most common).** Set `"pluginHttpProxy": "http://127.0.0.1:7890"` in [`mogud.json`](configuration.md#mogudjson) (`http`, `https`, `socks5`, `socks5h`; no credentials) and **restart `mogud`** (not hot-reloaded). All plugin requests then route through it without dialed-IP checks, while still requiring `https://` and verifying Telegram's TLS certificate (a tunneling proxy sees neither token nor body, whereas a TLS-intercepting proxy with a locally trusted CA sees both — name only a proxy you trust).
- **Transparent proxy or TUN.** No config change needed if DNS returns real public addresses (fake-IP fails with `destination not allowed`).
- **Another host.** Run `mogud` where Telegram is reachable directly.

<a id="customize-messages"></a>

### Customizing messages and plugin hooks

Edit the installed `tgNotify.lua` and reload. For example, to send only completion notices, replace `EVENTS`:

```lua
local EVENTS = { "turn.completed" }
```

- **Template and extra copies.** Edit `message(e)` or filter in `send`; the default HTML template uses `add` to clip at UTF-8 boundaries and escape `<`, `>`, `&` (for plain text, also omit `parse_mode`; Telegram limits `text` to 4096 chars). Requests use [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) (supporting `link_preview_options`, `disable_notification`, etc.). Keep credential checks and never log or send the token elsewhere. To run a second copy, rename the file, returned `id`, and config group together.
- **Plugin hooks.** `mogu.on(name, fn, { payload = true })` opts into the v1 [event format](#event-format) (`e.payload`) and permits at most one `mogu.http.post(url, { json = table })` call in that callback (returns enqueue status only). See [Execution, HTTP, and security limits](plugins.md#execution-http-and-security-limits) for scope, public HTTPS, and trust boundaries.

### Event format

`e.payload` is a v1 event object; see [event.go](../internal/daemon/plugin/notify/event.go) for Go types and limits:

```json
{
  "version": 1, "id": "3c5c3a401de90b04267d183f964a2b85", "event": "turn.completed",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "pi",
  "session": {
    "logicalId": "session-id", "title": "Optimize the market data service",
    "project": "mogu", "cwd": "/home/yao/code/mogu"
  },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "turn": {
    "input": "Check the memory usage of the market data service",
    "output": "Optimized; related tests pass.", "durationMs": 126000
  }
}
```

| Field | Type | Description |
| --- | --- | --- |
| `version`, `id`, `event`, `timestamp` | number / string | Schema version (`1`), unique ID, [event type](#event-types), and Unix ms timestamp. |
| `source.name`, `backend` | string | `mogud` hostname and backend (e.g. `pi`, `codex`, `agy`). |
| `session.logicalId`, `session.title`, `session.project`, `session.cwd` | string | Mogu session ID (handoff may create a new session), title, project, and working directory. |
| `model.provider`, `model.id`, `model.thinking` | string | Model provider, model ID, and thinking level, when reported. |
| `turn.input`, `turn.output`, `turn.durationMs` | string / number | Turn input, final reply (`turn.completed` only), and duration in ms. |
| `questions[]` | array | `input.required` only: `question` (string), `options` (string[]), `multiSelect` (boolean). |
| `approval` | object | `approval.required` only: `type`, `title`, `description` (strings). |
| `error` | object | `turn.failed` only: `type`, `message` (strings). |

- **Clipping and compatibility.** Absent optional fields are `nil` in Lua (omitted `multiSelect` is false; free-form questions omit `options`). Long text clips with an ellipsis (≤32 KiB/field, ≤256 KiB/event; oversized events may drop trailing questions or options). Ignore unknown fields and event types; `error.type` and `approval.type` are descriptive, not fixed enums.
- **Privacy.** Events exclude reasoning traces, full tool arguments and results, configuration credentials, and system prompts. `turn.input` is omitted for explicit handoffs (`session.submit` with `handoff:true`, even after editing), delegated turns, and automatic parent wake-ups. A handoff heading in an ordinary message doesn't suppress it. **Final replies may still quote sensitive content.** Codex confirmations may include a backend reason; approval choice lists omit the description to avoid exposing commands or hostnames.

### Event types

| Event | When |
| --- | --- |
| `turn.completed` | Turn finished with a confirmed result (except successful delegated subagent turns). |
| <a id="turnfailed"></a>`turn.failed` | The backend confirmed a failed turn, including a delegated subagent turn. |
| <a id="turncancelled"></a>`turn.cancelled` | The backend confirmed an interrupted turn. |
| <a id="inputrequired"></a>`input.required` | Agent is waiting for text input or a selection. |
| <a id="approvalrequired"></a>`approval.required` | Agent is waiting for operation or permission approval. |

- Turn events fire once after the whole turn settles; individual tool calls, internal model steps, automatic retries, mid-run input, and Worker subtasks never notify separately, and unconfirmed abnormal exits do not fire.
- Successful subagent dispatches report back to the parent instead of sending a second `turn.completed`; approvals, questions, failures, cancellations, and turns you start directly in the subagent notify normally.
- `input.required` and `approval.required` fire once per manual request. Approvals auto-handled under [directory or global trust](protocol.md#5-answer-dialogs), settings/UI dialogs, multi-client subscriptions, reconnects, and reopened sessions never fire or duplicate events.

#### Event-specific field examples

All events share the `turn.completed` envelope above (`turn.cancelled` simply omits `turn.output`); event-specific fields are:

```json
{
  "turn.failed": { "error": { "type": "turn_failed", "message": "The backend reported a failed turn." } },
  "input.required": { "questions": [{ "question": "Which environment should be updated?", "options": ["staging", "production"] }] },
  "approval.required": { "approval": { "type": "commandExecution", "title": "Run command once", "description": "Remove old build output before rebuilding" } }
}
```
