# 通知（Telegram）

[English](notifications.md) · [文档导航](../README.zh-CN.md#文档) · [Lua 插件](plugins.zh-CN.md) · [插件源码](../examples/plugins/tgNotify.lua)

Pi、Codex 或 Antigravity CLI 的轮次结束，或在等待你回答、审批时，`tgNotify` Lua 插件可以发送 Telegram 通知。`mogud` 提供事件并将 HTTPS 请求入队，即使没有客户端在线也能通知。

> **隐私。** 通知可能包含会话输入、最终回复、问题和审批摘要。这些内容会经过 Telegram。`mogud` 会遮盖常见格式的凭据，但不能识别正文里的所有秘密。请使用自己控制的私聊、私有群组或私有频道。

## 配置

1. **准备 Telegram 机器人。** 在 Telegram 中向 [@BotFather](https://t.me/BotFather) 发送 `/newbot`。发往私聊时，先给机器人发 `/start`；发往群组时，先把机器人拉进群，再发一条它能收到的消息（例如一条发给它的命令）。
2. **确定接收方。** 在 `https://api.telegram.org/bot<TOKEN>/getUpdates` 的响应中查看 `result[].message.chat.id`。URL 含有 Token，请在私密客户端会话中查询，不要留在浏览历史、日志、截图或代码仓库里。公开频道也可用 `@channelusername`（机器人须是有发帖权限的管理员），但不要向公开频道发送私密会话内容。
3. **在 daemon 主机上安装。** 从仓库根目录复制示例，不覆盖已有文件或符号链接。如果使用自定义[状态目录](configuration.zh-CN.md#状态目录与安全)，替换下面的 `$HOME/.config/mogu`。

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/tgNotify.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/tgNotify.lua "$dest"
   fi
   ```

4. **填写凭据。** 编辑 `<状态目录>/plugins/config.json`，这是 daemon 用户拥有的私有文件（Unix 权限 `0600`）。添加 `tgNotify` 分组并保留其他分组，替换以下示例值：

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

5. **启用通知。** 在 TUI 中打开 `/setting` →「插件」（或直接执行 `/setting plugins`），或在 Web 中打开 **设置 → 插件**，启用 `tgNotify`。也可将 `"tgNotify"` 加入 [`mogud.json`](configuration.zh-CN.md#mogudjson) 的 `plugins` 列表，再在客户端执行 `/reload`、向 `mogud` 发送 `SIGHUP` 或重启它。修改凭据或 Lua 代码后再次重载；停用插件即可停止通知。

| 字段 | 可用值 |
|---|---|
| `tg_token` | Bot Token，不超过 256 字节：冒号前是数字，冒号后可用字母、数字、`_` 或 `-`。插件将它放入 Telegram 请求 URL。 |
| `tg_chat` | 非零数字 Chat ID 或 `@channelusername`。数字 ID 建议写成字符串；JSON 数字必须是绝对值不超过 2⁵³−1 的整数。字符串最多 128 字节。 |

插件通过 `mogu.config` 只读取自己的分组；客户端不能读写 Token 或 Chat ID。两个字段都不存在或都为空字符串时，插件不订阅也不发送。值无效或有多余字段时，仅此插件初始化失败，错误不回显配置值。共享文件的 JSON、结构或权限无效时，重载会报错，通知投递也会停止。替换失败时可能保留旧插件，但如果配置已变更或无法读取，旧版不会继续投递。

### 自定义消息

修改已安装的 `tgNotify.lua`，然后重新加载。如果只想接收完成通知，把原有的 `EVENTS` 声明替换为：

```lua
local EVENTS = { "turn.completed" }
```

修改 `message(e)` 可调整措辞和字段，也可在 `send` 回调中按条件过滤。默认 HTML 模板显示状态、项目和耗时，省略与输入重复的标题，并将输入放在可展开的引用块中。用模板的 `add` 插入动态文本：它在 UTF-8 边界截断并转义 `<`、`>`、`&`。如需纯文本，同时修改模板并省略 `parse_mode`。Telegram 将 `text` 限制在 4096 个字符内；示例在转义前还应用了更小的字节预算。

- `mogu.on(name, fn, { payload = true })` 订阅带正文的事件，回调中的 `e.payload` 是 v1 [事件数据](#事件格式)（Lua 表）。不带此选项时，回调只能看到 `event`、`backend` 和 `logicalId`。
- `mogu.http.post(url, { json = table })` 只能在有 `e.payload` 且获准投递的回调中提交最多一次请求。返回值只表示是否入队，不包含 HTTP 响应，也不代表送达。不能在 `onLoad`、命令、渲染、`onUnload` 或回调结束后发送。仅允许公网 HTTPS 目的地，参见[执行、HTTP 与安全限制](plugins.zh-CN.md#执行http-与安全限制)。
- 插件组装 [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) 请求，包含 `chat_id`、`text` 及 `link_preview_options`、`disable_notification` 等可选字段。保留示例的凭据校验，只安装可信代码，不把 Token 写入日志或发往 Telegram 以外的目的地。若要另装一份副本，将文件名、脚本返回的 `id` 和配置分组改成同一个新 ID。

## 投递

- **尽力异步投递。** 每个插件都有有界的事件队列，以及由两个协程处理、容量为 64 的发送队列。任一队列满时丢弃新事件或请求（发送队列满时 `mogu.http.post` 返回 `false`）。不保证到达顺序。
- **不重试，不跟随重定向。** 每个请求的超时为 10 秒、请求体上限为 256 KiB。`mogud` 将 HTTP `2xx` 视为成功，不检查 Telegram 响应正文；其他状态码、超时或网络失败会记录一行简短错误，不含 URL 或请求体。待发请求不持久化，重启或恢复连接后也不补发。
- **变更只对后续轮次生效。** 修改插件源码、配置分组或启用状态时，旧发送队列会停用，正在进行的请求会被取消，接收方已经收到的消息无法撤回。变更前开始的轮次不会投递到新订阅，修改单个插件也不影响其他插件的队列。

## 排障

没有收到通知时，先看 `mogud` 日志：前台运行时在标准错误输出，[systemd 用户服务](configuration.zh-CN.md#systemd)用 `journalctl --user -u mogud.service` 查看。投递成功不写日志；每次失败记录一行 `mogud: notify: POST not delivered: <原因>`，不含 URL 和请求体。

| 原因 | 含义与处理 |
|---|---|
| `destination not allowed` | 主机名解析到了回环、私网或保留地址，`mogud` 拒绝连接。透明代理或 TUN 的 fake-IP DNS（例如返回 `198.18.0.0/15` 内的地址）会触发这一条。改用返回真实公网地址的 DNS 模式，或按[经代理访问 Telegram](#经代理访问-telegram) 设置代理。 |
| `request timed out`、`request failed` | 请求没有在 10 秒内完成，或遇到其他网络错误（DNS 解析失败、连接被重置或 TLS 握手失败）。常见原因是主机只能经代理访问 Telegram，见[经代理访问 Telegram](#经代理访问-telegram)。 |
| `HTTP status <状态码>` | 请求已到达 Telegram 但被拒绝。核对 `tg_token` 与 `tg_chat`，并确认机器人已收到 `/start` 或已加入目标群组。 |

没有 `mogud: notify:` 日志只说明没有请求失败，不代表请求已发出：收到 `2xx` 应答和插件未发送的事件都不记日志。请确认插件已启用、`tg_token` 和 `tg_chat` 指向你正在查看的聊天，并在修改后重新加载。修改生效前已开始的轮次不会通知。

### 经代理访问 Telegram

`mogud` 默认直接连接 Telegram，**不读取 `HTTPS_PROXY`、`ALL_PROXY` 等环境变量**。代理会代替 `mogud` 解析主机名并发起连接，`mogud` 无法核对实际连接的是不是公网地址，所以不会自动使用。主机只能经代理访问 Telegram 时，有三种办法：

- **显式指定代理。** 在 [`mogud.json`](configuration.zh-CN.md#mogudjson) 中加入 `"pluginHttpProxy": "http://127.0.0.1:7890"`（支持 `http`、`https`、`socks5`、`socks5h`，不支持用户名密码），然后重启 `mogud`。此后所有插件的 HTTP 请求都经该代理发出，`mogud` 不再核对实际连接地址是否属于回环或私网范围。URL 仍须是 `https://`，仍校验 Telegram 的 TLS 证书：只转发连接的代理看不到 Token 和消息正文，但若代理用本机信任的证书颁发机构解密 TLS，则两者都能看到。只填写你信任的代理，完整说明见 [`mogud.json`](configuration.zh-CN.md#mogudjson) 的 `pluginHttpProxy`。
- **使用透明代理或 TUN。** 不需要改配置，但 DNS 必须返回真实公网地址；fake-IP 模式会被拒绝并记录 `destination not allowed`。
- **换一台主机。** 在能直接访问 Telegram 的主机上运行 `mogud`。

## 事件格式

`e.payload` 是一个 v1 事件对象，Go 类型与大小限制见 [event.go](../internal/daemon/plugin/notify/event.go)。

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
|---|---|---|
| `version` | number | 格式版本，当前为 `1`。 |
| `id` | string | 事件唯一 ID。 |
| `event` | string | 事件类型，见[事件类型](#事件类型)。 |
| `timestamp` | number | 事件产生时间，Unix 毫秒时间戳。 |
| `source.name` | string | daemon 所在主机的 hostname，用于区分多台机器。 |
| `backend` | string | Agent 后端，例如 `pi`、`codex` 或 `agy`。 |
| `session.logicalId` | string | 实际执行会话的 Mogu 会话 ID（如有）。交接到其他后端时可能创建新的目标会话。 |
| `session.title` | string | 会话标题（已知时）。 |
| `session.project` | string | 项目名（已知时）。 |
| `session.cwd` | string | 会话工作目录。 |
| `model.provider`、`model.id`、`model.thinking` | string | 模型提供方、模型 ID 和思考等级（后端提供时）。 |
| `turn.input` | string | 本轮用户输入。 |
| `turn.output` | string | Agent 最终回复（仅 `turn.completed`）。 |
| `turn.durationMs` | number | 本轮耗时，毫秒。 |
| `questions[]` | array | 仅 `input.required`：`question`（string）、`options`（string 数组）、`multiSelect`（boolean）。 |
| `approval` | object | 仅 `approval.required`：`type`、`title`、`description`（string）。 |
| `error` | object | 仅 `turn.failed`：`type`、`message`（string）。 |

Lua 中将缺失的可选字段视为 `nil`；省略 `multiSelect` 表示 false。自由输入题没有 `options`；事件过大时也可能省略末尾的问题或选项。`mogud` 会截断长文本并加省略号（单个字段最多 32 KiB，整个事件最多 256 KiB）。

事件不包含模型推理正文、完整工具参数和结果、配置中的凭据、系统提示词，以及显式交接草稿输入（`session.submit` 带 `handoff:true` 时省略 `turn.input`，即使用户编辑交接 Markdown 也不会泄露历史；普通消息不会按 Markdown 标题解析）。Codex 确认框可能包含后端提供的理由；带选项的审批不附带描述，以免泄露命令或主机名。

忽略未知字段和事件类型，它们可以在不改变 `version` 的情况下新增。`error.type` 和 `approval.type` 仅作描述，取值并不固定。

## 事件类型

| 事件 | 触发时机 |
|---|---|
| `turn.completed` | 本轮执行完成且结果已确认，成功的自动派发轮次除外。 |
| `turn.failed` | 后端已确认主会话本轮执行失败。 |
| `turn.cancelled` | 用户主动中止执行。 |
| `input.required` | Agent 等待用户输入文本或选择选项。 |
| `approval.required` | Agent 等待用户审批操作或权限。 |

触发规则：

- 每轮只在整轮结算后触发一次轮次事件，单次工具调用、模型内部多步执行、自动重试、运行中注入的输入都不会单独触发。Worker 子任务属于主 Agent 本轮的一部分，不单独通知。
- 子会话派发成功时向父会话自动回报，不另发 `turn.completed` 通知。审批、问卷、失败和取消仍产生事件。你直接在子会话发起的轮次按普通规则通知。
- 无法确认结果时（例如后端异常退出），不触发轮次结束事件。
- `input.required` 和 `approval.required` 对每个需要人工回答的请求只触发一次。[启用目录或全局信任](protocol.zh-CN.md#5-回答对话框)后自动处理的审批、设置对话框和内部界面交互不触发。多客户端订阅、断线重连、重新打开会话都不会重复触发。

### turn.failed

```json
{
  "version": 1, "id": "0d6c4e1f8b2a4c7e5dee068937add348", "event": "turn.failed",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "codex",
  "session": { "logicalId": "session-id", "title": "修复 CI", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "id": "gpt-5-codex" },
  "turn": { "input": "修复失败的 CI 任务", "durationMs": 42000 },
  "error": { "type": "turn_failed", "message": "The backend reported a failed turn." }
}
```

### turn.cancelled

```json
{
  "version": 1, "id": "6a9f2d0c1b3e4f58d619990ba0f55a07", "event": "turn.cancelled",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "pi",
  "session": { "logicalId": "session-id", "title": "重构解析器", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "provider": "anthropic", "id": "claude-sonnet-4", "thinking": "medium" },
  "turn": { "input": "重构配置解析器", "durationMs": 15000 }
}
```

### input.required

```json
{
  "version": 1, "id": "9b1e7c3a5d2f4e60ab210f6e6b4945c0", "event": "input.required",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "pi",
  "session": { "logicalId": "session-id", "title": "发布计划", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "questions": [{ "question": "要更新哪个环境？", "options": ["staging", "production"] }]
}
```

### approval.required

```json
{
  "version": 1, "id": "3c8d1f6e0a2b4d97e345db50fa8b8f00", "event": "approval.required",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "codex",
  "session": { "logicalId": "session-id", "title": "清理构建", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "id": "gpt-5-codex" },
  "approval": { "type": "commandExecution", "title": "Run command once", "description": "重新构建前移除旧的构建产物" }
}
```
