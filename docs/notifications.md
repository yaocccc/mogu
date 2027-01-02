# Telegram 通知 / Notifications

## 简体中文

[English](#english) · [文档](../README.md#文档) · [Lua 插件](plugins.md) · [排障](#排障) · [事件](#事件类型)

[`tgNotify.lua`](../examples/plugins/tgNotify.lua) 由 `mogud` 异步通知 Pi、Codex 和 Antigravity CLI 的轮次结果、问题和审批。终端与 Web 离线也能收到。

> **只发到自己控制的聊天。** 输入、最终回复、问题和审批摘要会经 Telegram 传输，常见凭据虽会遮盖，仍可能泄密。

### 配置

1. 向 [@BotFather](https://t.me/BotFather) 发 `/newbot`。私聊机器人先发 `/start`；群聊先邀请它，再发一条它能收到的命令。
2. 用私密客户端访问 `https://api.telegram.org/bot<TOKEN>/getUpdates`，取 `result[].message.chat.id`。**URL 含 Token**，勿留在历史、日志、截图或仓库。公开频道可用 `@channelusername`，机器人须有管理员发帖权限，勿发私密内容。
3. 审阅脚本，按[安装步骤](plugins.md#安装并启用)复制（`id=tgNotify`），**暂不启用**。在 `<状态目录>/plugins/config.json` 加入以下分组，保留其他分组：

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

4. 在 `/setting plugins`、Web「设置 → 插件」或 [`mogud.json`](configuration.md#服务端配置mogudjson) 启用。手改配置、脚本后[重载](plugins.md#重载)，**新发一轮**验证。停用即停止通知。

| 字段 | 格式 |
| --- | --- |
| `tg_token` | ≤256 字节，冒号前为数字，后为字母、数字、`_` 或 `-`。会写入请求 URL |
| `tg_chat` | 非零数字 ID（建议字符串）或 `@channelusername`，≤128 字节。JSON 数字须为绝对值 ≤2⁵³−1 的整数 |

插件用 `mogu.config` 读自己的分组。设置面板不能读写凭据。两项都缺失或空时不订阅。无效值或多余键只影响本插件，错误不回显值。共享配置错误阻止重载；配置改变或不可读时，即使保留旧插件也停止投递。

### 排障

查 `mogud` 的 stderr，[systemd](configuration.md#systemd-用户服务) 用 `journalctl --user -u mogud.service`。失败仅记 `mogud: notify: POST not delivered: <原因>`，不含 URL 或正文。

| 日志 | 处理 |
| --- | --- |
| 无 `mogud: notify:` | 成功和未发送都无日志。查启用状态、聊天 ID、重载结果，用生效后的新轮次测试 |
| `destination not allowed` | DNS 返回回环、私网或保留地址（如 fake-IP `198.18.0.0/15`）。换真实公网解析或用[显式代理](#经代理访问-telegram) |
| `request timed out` / `request failed` | 超时或网络、DNS、TLS 失败。检查主机能否连接 Telegram |
| `HTTP status <状态码>` | 检查 `tg_token`、`tg_chat`、`/start` 和入群状态 |

#### 经代理访问 Telegram

默认直连，忽略 `HTTPS_PROXY`、`ALL_PROXY` 等环境变量。透明代理或 TUN 需 DNS 返回真实公网 IP。也可换能直连的主机。

显式代理：在 [`mogud.json`](configuration.md#服务端配置mogudjson) 设 `"pluginHttpProxy": "http://127.0.0.1:7890"`，**重启服务**。支持 `http`、`https`、`socks5`、`socks5h`，不支持用户名密码。

**只用可信代理。** 所有插件共享代理，不再校验目标 IP，仍要求 HTTPS 并验证证书。普通隧道看不到 Token 和正文，使用本机信任 CA 解密 TLS 的代理能看到。

### 投递

- 每插件有界事件队列，另有 2 个发送协程和 64 个请求位。满时丢弃新项，发送队满 `mogu.http.post` 返回 `false`。不保证顺序。
- 超时 10 秒，请求体 ≤256 KiB，`2xx` 即成功，不解析正文。不重试、重定向或持久化，重启或断线不补发。
- 改源码、配置分组或启停状态会停旧队列、取消在途请求，不影响其他插件。已送达无法撤回。新订阅不接收变更前开始的轮次。

<a id="自定义消息"></a>

### 自定义消息与插件开发

改已安装脚本后重载。例如只通知成功：

```lua
local EVENTS = { "turn.completed" }
```

- 在 `message(e)` 改模板，`send` 过滤。HTML 的 `add` 按 UTF-8 边界截断并转义 `<`、`>`、`&`。纯文本须去掉 `parse_mode`。[`sendMessage`](https://core.telegram.org/bots/api#sendmessage) 的 `text` ≤4096 字符，可设 `link_preview_options`、`disable_notification`。
- 保留凭据校验，勿记录或转发。多副本须同时改文件名、返回的 `id` 和配置分组名。
- `mogu.on(name, fn, { payload = true })` 订阅 [v1 事件](#事件格式)。每次回调限一次 `mogu.http.post(url, { json = table })`，返回是否入队。[HTTP 限制](plugins.md#执行http-与安全限制)

### 事件格式

`e.payload` 示例，字段定义见 [event.go](../internal/daemon/plugin/notify/event.go)：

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

- `id` 是事件唯一标识，`timestamp` 为 Unix 毫秒。`source.name` 是主机名，`backend` 如 `pi`、`codex`、`agy`。`session.logicalId` 指实际执行会话（交接可能新建）。模型信息由后端提供，`turn.durationMs` 为毫秒。
- 缺失字段在 Lua 中为 `nil`。忽略未知字段和事件，`error.type`、`approval.type` 不是固定枚举。单字段 ≤32 KiB，整事件 ≤256 KiB。截断加省略号，末尾问题或选项可能省略。
- 不含推理、完整工具参数和结果、配置凭据或系统提示。显式交接（`session.submit` 带 `handoff:true`，含改过的草稿）、自动派发和自动唤醒父会话省略 `turn.input`。普通消息即使含交接标题也保留。**最终回复仍可能泄密。**

### 事件类型

| 事件 | 触发条件与字段 |
| --- | --- |
| `turn.completed` | 确认成功才有 `turn.output`。自动派发子会话成功时仅回报父会话 |
| <a id="zh-turnfailed"></a>`turn.failed` | 确认失败，含自动派发子会话。`error` 含 `type`、`message` |
| <a id="zh-turncancelled"></a>`turn.cancelled` | 确认中断，无最终回复 |
| <a id="zh-inputrequired"></a>`input.required` | 等待回答。`questions[]` 含 `question`、`options`（自由输入时无）、`multiSelect`（默认 `false`） |
| <a id="zh-approvalrequired"></a>`approval.required` | 等待审批。`approval` 含 `type`、`title`、`description`。Codex 可附理由，选项式审批省略描述以免泄露命令或主机名 |

- 每轮结算一次。工具调用、内部步骤、自动重试、运行中追加、Worker 子任务不单发；异常退出结果不明也不发。子会话除自动派发成功外照常通知。
- 每个人工请求只发一次。[信任自动审批](protocol.md#5-回答对话框)、设置和内部界面不发，多端、重连和重开不重复。

#### 各事件特有字段示例

```json
{
  "turn.failed": { "error": { "type": "turn_failed", "message": "The backend reported a failed turn." } },
  "input.required": { "questions": [{ "question": "要更新哪个环境？", "options": ["staging", "production"] }] },
  "approval.required": { "approval": { "type": "commandExecution", "title": "Run command once", "description": "重新构建前移除旧的构建产物" } }
}
```

## English

<a id="notifications-telegram"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Lua plugins](plugins.md#english) · [Troubleshooting](#troubleshooting) · [Events](#event-types)

[`tgNotify.lua`](../examples/plugins/tgNotify.lua) lets `mogud` send Telegram alerts for Pi, Codex, and Antigravity CLI turn results, questions, and approvals, even with both clients offline.

> **Use a chat you control.** Input, final replies, questions, and approval summaries pass through Telegram. Masking common credentials won't catch every secret.

### Setup

1. Send `/newbot` to [@BotFather](https://t.me/BotFather). Send `/start` privately to the bot or add it to a group and post a command it can receive.
2. In a private client, open `https://api.telegram.org/bot<TOKEN>/getUpdates` and read `result[].message.chat.id`. **The URL contains your token**: keep it out of history, logs, screenshots, and repos. Public channels accept `@channelusername` with a bot admin allowed to post. Never send private data there.
3. Review and [install](plugins.md#install-and-enable) the script (`id=tgNotify`). **Don't enable it yet.** Add this group to `<state-dir>/plugins/config.json`, keeping existing groups:

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

4. Enable it in `/setting plugins`, Web **Settings → Plugins**, or [`mogud.json`](configuration.md#mogudjson). [Reload](plugins.md#reload) after file edits. Test with a **new turn**. Disable to stop alerts.

| Field | Format |
| --- | --- |
| `tg_token` | ≤256 bytes. Digits before the colon, then letters, digits, `_` or `-`. Included in the request URL |
| `tg_chat` | Nonzero numeric ID (prefer a string) or `@channelusername`, ≤128 bytes. JSON numbers must be integers with absolute value ≤2⁵³−1 |

The plugin reads its own `mogu.config` group. Settings can't read or edit credentials. Two empty or missing fields mean no subscription. Invalid or extra keys fail only this plugin without echoing values. Shared config errors block reload. Changed or unreadable config stops delivery even if the old plugin stays loaded.

### Troubleshooting

Check `mogud` stderr or `journalctl --user -u mogud.service` for [systemd](configuration.md#systemd). Failures log `mogud: notify: POST not delivered: <reason>` without URL or body.

| Log | Action |
| --- | --- |
| No `mogud: notify:` | Success and skipped events are silent. Check plugin health, chat ID, and reload. Start a turn after changes take effect |
| `destination not allowed` | DNS returned loopback, private, or reserved IPs (e.g. fake-IP `198.18.0.0/15`). Use real public DNS results or an [explicit proxy](#proxy) |
| `request timed out` / `request failed` | Timeout or network, DNS, or TLS failure. Check access to Telegram |
| `HTTP status <code>` | Verify `tg_token`, `tg_chat`, `/start`, and group membership |

#### Proxy

Direct by default. `HTTPS_PROXY`, `ALL_PROXY`, and other environment variables are ignored. Transparent proxies or TUN need real public DNS results. Alternatively, use a host with direct access.

For an explicit proxy set `"pluginHttpProxy": "http://127.0.0.1:7890"` in [`mogud.json`](configuration.md#mogudjson) and **restart the service**. Supports `http`, `https`, `socks5`, `socks5h` without credentials.

**Only use trusted proxies.** All plugins then share the proxy and skip destination IP checks. HTTPS and certificate verification remain mandatory. A tunnel hides the token and body; a TLS-intercepting proxy with a locally trusted CA can see both.

### Delivery

- Bounded per-plugin event queue, plus 2 workers and 64 send slots. Full queues drop new items. `mogu.http.post` returns `false` if the send queue is full. No ordering guarantee.
- Timeout 10 s, body ≤256 KiB. `2xx` counts as success without parsing the response. No retries, redirects, persistence, or replay after restart or reconnect.
- Changing source, config group, or enabled state retires the old queue and cancels in-flight requests. Other plugins are unaffected. Delivered messages can't be recalled. Earlier turns don't notify new subscriptions.

<a id="customize-messages"></a>

### Customizing messages and plugin hooks

Edit the installed script and reload. For success alerts only:

```lua
local EVENTS = { "turn.completed" }
```

- Edit `message(e)` for formatting, `send` for filtering. HTML `add` clips on UTF-8 boundaries and escapes `<`, `>`, `&`. Omit `parse_mode` for plain text. [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) limits `text` to 4096 characters and supports `link_preview_options` and `disable_notification`.
- Keep credential checks. Don't log or forward credentials. For a second copy, change the filename, returned `id`, and config group together.
- `mogu.on(name, fn, { payload = true })` subscribes to [v1 events](#event-format). A callback may call `mogu.http.post(url, { json = table })` once. It reports enqueue status only. [HTTP limits](plugins.md#execution-http-and-security-limits)

### Event format

Example `e.payload`. See [event.go](../internal/daemon/plugin/notify/event.go) for types:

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

- `id` identifies the event, `timestamp` is Unix ms, `source.name` is the hostname, `backend` e.g. `pi`, `codex`, `agy`. `session.logicalId` identifies the executing session (possibly new after handoff). The backend supplies model details. `turn.durationMs` is in milliseconds.
- Missing fields are `nil` in Lua. Ignore unknown fields and events. `error.type` and `approval.type` aren't fixed enums. At most 32 KiB per field and 256 KiB per event. Clipped text ends with an ellipsis; trailing questions or options may be omitted.
- No reasoning, full tool arguments or results, config credentials, or system prompts. Explicit handoffs (`session.submit` with `handoff:true`, even after edits), delegated turns, and automatic parent wake-ups omit `turn.input`. Ordinary messages with handoff headings don't. **Final replies can still reveal secrets.**

### Event types

| Event | Trigger and fields |
| --- | --- |
| `turn.completed` | Only confirmed success includes `turn.output`. Successful delegated turns report to the parent instead |
| <a id="turnfailed"></a>`turn.failed` | Confirmed failure, including delegated turns. `error` has `type` and `message` |
| <a id="turncancelled"></a>`turn.cancelled` | Confirmed interruption, no final reply |
| <a id="inputrequired"></a>`input.required` | Waiting for answers. `questions[]` has `question`, `options` (absent for free text), `multiSelect` (default `false`) |
| <a id="approvalrequired"></a>`approval.required` | Waiting for approval. `approval` has `type`, `title`, `description`. Codex may include a reason. Choice lists omit descriptions to avoid leaking commands or hostnames |

- Once per settled turn. No separate alerts for tool calls, internal steps, retries, mid-run input, or Worker subtasks. Unconfirmed exits don't fire. Other child events, including user-started turns, notify normally.
- Once per manual request. No [automatic approvals](protocol.md#5-answer-dialogs) or internal dialogs. More clients, reconnects, and reopens don't duplicate alerts.

#### Event-specific field examples

```json
{
  "turn.failed": { "error": { "type": "turn_failed", "message": "The backend reported a failed turn." } },
  "input.required": { "questions": [{ "question": "Which environment should be updated?", "options": ["staging", "production"] }] },
  "approval.required": { "approval": { "type": "commandExecution", "title": "Run command once", "description": "Remove old build output before rebuilding" } }
}
```
