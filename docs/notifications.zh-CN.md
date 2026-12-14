# 通知（Telegram）

[English](notifications.md) · [文档导航](README.zh-CN.md) · [Lua 插件](guide.zh-CN.md#lua-插件试用) · [插件源码](../examples/plugins/tgNotify.lua)

会话需要你关注时，`mogud` 可以把消息发到 Telegram：一轮执行完成、失败或被中止，或者 agent 正在等待你回答问题或审批操作。通知由 daemon 自己发出，所以即使没有 TUI 或 WebUI 连接、会话在后台跑完，也照样会发送。Pi、Codex 以及以后的后端使用同一种事件格式。

通知由 `tgNotify` [Lua 插件](guide.zh-CN.md#lua-插件试用)（[examples/plugins/tgNotify.lua](../examples/plugins/tgNotify.lua)）提供。Mogu 只提供标准事件和通用 HTTP `POST`；插件订阅事件、校验自己的配置、决定是否发送，组装消息以及 Telegram 的 URL 和请求体，再用 `mogu.http.post` 提交。只需配置 `tg_token` 和 `tg_chat` 两个参数。

> **隐私提醒。** 消息包含会话正文：你的输入、agent 的最终回复、问题内容和审批描述，会经过 Telegram 的服务器。daemon 会遮盖常见格式的凭据，但不能保证识别正文里的所有秘密。只发往你自己控制的私聊、群组或频道。

## 配置

1. **创建机器人**：在 Telegram 中与 [@BotFather](https://t.me/BotFather) 对话，发送 `/newbot` 得到 Bot Token（形如 `123456:ABC-DEF…`）。Token 等同于机器人的密码，不要贴进聊天、日志、截图或代码仓库。
2. **取得 Chat ID**：先在要接收通知的私聊里给新机器人发一次 `/start`（机器人不能主动给从未与它对话的用户发消息）；群组则把机器人拉进群并在群里发一条消息。随后在浏览器打开 `https://api.telegram.org/bot<Token>/getUpdates`，在返回结果的 `message.chat.id` 中找到 ID（私聊为正数，群组为负数，如 `-1001234567890`）。公开频道也可以直接写 `@频道用户名`，但需先把机器人设为频道管理员。
3. **安装插件**（仅在目标不存在时复制，不覆盖已有副本）：

   ```sh
   install -d -m 0700 ~/.config/mogu/plugins        # 或 <状态目录>/plugins
   dest=~/.config/mogu/plugins/tgNotify.lua
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/tgNotify.lua "$dest"
   fi
   ```

4. **填写插件配置**：所有插件共用一个私有文件 `<状态目录>/plugins/config.json`（规则见[使用手册](guide.zh-CN.md#lua-插件试用)的**配置**），按插件 ID 分组。在其中加入或修改 `tgNotify` 分组，保留其他插件的分组：

   ```sh
   umask 077 && $EDITOR ~/.config/mogu/plugins/config.json   # 或 <状态目录>/plugins/config.json
   ```

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:ABC-DEF1234ghIkl-zyx57W2v1u123ew11",
       "tg_chat": "-1001234567890"
     }
   }
   ```

5. **启用插件**：在 TUI 的 `/setting` →「插件」中打开 `tgNotify`；或在 `mogud.json`（见[使用手册](guide.zh-CN.md#mogudjson)）的 `plugins` 列表中加入 `"tgNotify"`，然后在客户端执行 `/reload`（或发送 `SIGHUP`、重启 daemon）：

   ```json
   {
     "plugins": ["tgNotify"]
   }
   ```

| 字段 | 说明 |
|---|---|
| `tg_token` | Bot Token，冒号前是数字，后面可用字母、数字、`_` 和 `-`。由插件拼入请求 URL。 |
| `tg_chat` | 接收方 Chat ID：整数（`123456789`、`-1001234567890`）、同样内容的字符串，或 `@频道用户名`。较大的 ID 建议写成字符串。 |

这两项是普通的插件配置：插件通过 `mogu.config` 读取自己的分组并自行校验。没有 `config.json`、没有 `tgNotify` 分组，或两个字段都是空字符串时，插件可以加载，但不订阅事件也不发送。填错值（如 Token 或 Chat ID 格式错误、多出字段）只会让 `tgNotify` 加载失败，错误不回显配置值，其他插件不受影响。`config.json` 的结构、JSON 或权限无效时，所有插件的 `/reload` 仍会报错，`tgNotify` 的请求也会停止。修改 `config.json` 或插件源码后执行 `/reload` 生效；停用插件即关闭通知。

其他插件读不到 `tgNotify` 分组。客户端只能通过插件开关启停 `tgNotify`，不能通过客户端协议读取或修改 Token 与 Chat ID。

### 自定义消息

示例用 Telegram HTML 排版：首行显示状态、项目和耗时，标题与输入重复时省略标题。输入放在可展开的引用块中，回复直接作为正文。编辑模板时，请用 `add` 插入动态文本：它先按 UTF-8 边界截断，再转义 `<`、`>` 和 `&`，避免会话内容被当成标签。下面的最小示例只发纯文本。

Telegram 相关逻辑全部在 Lua 中，可直接编辑已安装的 `tgNotify.lua`：从订阅中去掉某个事件即不再通知该事件；修改 `message(e)` 即可调整措辞、字段或过滤条件。核心结构如下（这里省略了 `tg_token`、`tg_chat` 的校验，你的副本中请保留）：

```lua
return {
  id = "tgNotify",
  setup = function(mogu)
    local c = mogu.config -- 本插件自己的分组
    if (c.tg_token or "") == "" and (c.tg_chat or "") == "" then return end
    local url = "https://api.telegram.org/bot" .. c.tg_token .. "/sendMessage"
    local function send(e)
      if not e.payload then return end
      mogu.http.post(url, { json = {
        chat_id = c.tg_chat,
        text = "✅ " .. (e.payload.session.project or "") .. " 已完成",
      } })
    end
    mogu.on("turn.completed", send, { payload = true }) -- 只发送完成通知
  end,
}
```

- `mogu.on(name, fn, { payload = true })` 连同正文订阅一种事件：该回调期间 `e.payload` 是下文[事件格式](#事件格式)中的标准 v1 事件（Lua 表）。不加 `{ payload = true }` 时回调只收到 `event`、`backend` 与 `logicalId`。
- `mogu.http.post(url, { json = table })` 把一个 JSON `POST` 放入发送队列，URL 由插件自己拼出，这里是 [Telegram `sendMessage`](https://core.telegram.org/bots/api#sendmessage) 地址，请求体可含 `chat_id`、`text`、`parse_mode`、`link_preview_options`、`disable_notification` 等字段。Telegram 限制 `text` 最多 4096 个字符，示例会自行截断。通用规则（只接受公网 `https://` URL、带 `e.payload` 的回调中最多一次、不返回响应、不重试不重定向）见[使用手册](guide.zh-CN.md#lua-插件试用)的 **HTTP**。
- 返回值只表示请求是否已进入发送队列，不代表 Telegram 已送达。`setup`、命令、渲染和 `teardown` 中都不能发送，回调结束后保存下来的函数也会失效。
- 以上都不依赖 `tgNotify` 这个 ID：换个 ID 并配上自己的 `config.json` 分组，副本同样可用。插件是受信任的本地代码，能读取自己分组里的凭据和所订阅事件的正文；只安装你读过的 `tgNotify.lua`，并确保它只把 Token 发给 Telegram，不写入通知或日志。

### 从旧版本迁移

- 旧版本在 `mogud.json` 的 `notify.webhook` 中配置通用 Webhook。该入口已移除，保留 `notify` 键会使 `mogud.json` 校验失败：请删除 `notify`，改按上面的步骤配置 `tgNotify`。
- 早期 `tgNotify` 的私有配置在 `plugins/tgNotify.json`，现已不再读取：把其中的 `tg_token`、`tg_chat` 原样移入 `plugins/config.json` 的 `"tgNotify"` 分组（已有 `config.json` 时只添加该分组，不改动其他插件的分组），执行 `/reload` 确认通知恢复后删除 `tgNotify.json`（文件含 Token）。
- 曾经安装过的 `webhook` 插件（`plugins/webhook.lua`、`plugins/webhook.json`）已不再支持：从 `plugins` 列表中移除 `"webhook"`，并删除这两个文件（`webhook.json` 中可能含有凭据）。
- 原来通过 Cloudflare Worker 等接收端转发到 Telegram 的，现在可以直接使用 `tgNotify`，不再需要自建接收服务。
- 为旧版 daemon 写的 `tgNotify` 脚本调用 `mogu.http.post("sendMessage", ...)`，并依赖 daemon 读取 `tg_token`，这种形式已不可用。请同时升级 daemon 和脚本：对比已安装的 `tgNotify.lua` 与 `examples/plugins/tgNotify.lua`，自行合并改动；只有从未定制过时才直接替换（先备份）。`config.json` 中的分组不变。

## 投递

- 异步投递，不会阻塞会话执行、事件处理和客户端响应。事件先进入插件 VM 的有界队列；回调提交的请求再进入两个发送协程共用、容量为 64 的发送队列，每个请求超时 10 秒，正文不超过 256 KiB。各插件的请求独立投递。到达顺序不保证；任一队列满时丢弃新事件或请求（此时 `mogu.http.post` 返回 `false`）。
- 任何 `2xx` 响应都算成功；其他状态码、超时或网络错误都算失败。不跟随 HTTP 重定向。
- 不自动重试，也没有持久化队列。daemon 退出时尚未发出的消息，以及 Telegram 不可用期间的消息，都不会补发。
- 用 `/reload` 或插件开关更改某个插件的源码、它在 `config.json` 中的分组（如 Token、Chat ID）或启用状态时，取消该插件已排队和进行中的请求；这些请求以及变更前已开始的轮次的事件都不会交给新版本。其他插件不受影响。
- 发送失败时 daemon 记录简短错误；日志不包含 URL（其中可能有 Token）和请求体。

## 事件格式

`e.payload` 是一个 v1 事件对象，结构与大小限制见 [event.go](../internal/daemon/plugin/notify/event.go)。

```json
{
  "version": 1,
  "id": "unique-event-id",
  "event": "turn.completed",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "pi",
  "session": {
    "logicalId": "session-id",
    "title": "优化行情服务",
    "project": "bitlv",
    "cwd": "/home/yao/code/bitlv"
  },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "turn": {
    "input": "检查行情服务内存占用问题",
    "output": "已完成优化，相关测试通过。",
    "durationMs": 126000
  }
}
```

| 字段 | 类型 | 说明 |
|---|---|---|
| `version` | number | 格式版本，当前为 `1`。 |
| `id` | string | 事件唯一 ID。 |
| `event` | string | 事件类型，见下文。 |
| `timestamp` | number | 事件产生时间，Unix 毫秒时间戳。 |
| `source.name` | string | daemon 所在主机的 hostname，用于区分多台机器。 |
| `backend` | string | Agent 后端，例如 `pi`、`codex`。 |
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

后端无法提供的可选字段会直接省略，Mogu 不会伪造数据，Lua 中读取时请处理 `nil`。文本字段过长时会截断并加省略号（单个文本字段约 32 KiB，整个事件约 256 KiB）；截短文本后仍超过上限时，可能省略末尾的问题。Telegram 单条消息最多 4096 个字符，示例插件会再按字节截断。

daemon 不采集 Thinking 推理正文、完整工具调用参数及结果、认证信息、系统提示词，以及跨后端交接时添加的历史前缀。Codex 确认对话框提供理由时，用它作为描述。审批选项列表的描述留空，以免理由泄露命令或主机名。`multiSelect` 省略时为 false。

格式只做向后兼容的新增：以后可能在不改版本号的情况下增加字段和事件类型，Lua 中应忽略未知字段。`error`、`approval` 中的 `type` 只是描述性取值，可能变化或增加。

## 事件类型

| 事件 | 触发时机 |
|---|---|
| `turn.completed` | 主会话本轮执行完成，且结果已确认。 |
| `turn.failed` | 后端已确认主会话本轮执行失败。 |
| `turn.cancelled` | 用户主动中止执行。 |
| `input.required` | Agent 等待用户回答问题或问卷。 |
| `approval.required` | Agent 等待用户审批操作或权限。 |

触发规则：

- 每轮只在整轮结算后触发一次轮次事件，单次工具调用、模型内部多步执行、自动重试、插话都不会单独触发。Worker 子任务属于主 Agent 本轮的一部分，不单独通知。
- 无法确认结果时（例如后端异常退出），不触发轮次结束事件。
- `input.required` 和 `approval.required` 对每个需要人工回答的请求只触发一次。[启用目录或全局信任](protocol.zh-CN.md#5-回答对话框)后自动处理的审批、设置对话框和内部界面交互不触发。多客户端订阅、断线重连、重新打开会话都不会重复触发。

### turn.failed

```json
{
  "version": 1,
  "id": "0d6c4e1f8b2a4c7e",
  "event": "turn.failed",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "codex",
  "session": { "logicalId": "session-id", "title": "修复 CI", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "id": "gpt-5-codex" },
  "turn": { "input": "修复失败的 CI 任务", "durationMs": 42000 },
  "error": { "type": "turn_failed", "message": "The turn failed." }
}
```

### turn.cancelled

```json
{
  "version": 1,
  "id": "6a9f2d0c1b3e4f58",
  "event": "turn.cancelled",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "pi",
  "session": { "logicalId": "session-id", "title": "重构解析器", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "provider": "anthropic", "id": "claude-sonnet-4", "thinking": "medium" },
  "turn": { "input": "重构配置解析器", "durationMs": 15000 }
}
```

### input.required

```json
{
  "version": 1,
  "id": "9b1e7c3a5d2f4e60",
  "event": "input.required",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "pi",
  "session": { "logicalId": "session-id", "title": "发布计划", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "questions": [
    { "question": "要更新哪个环境？", "options": ["staging", "production"], "multiSelect": false },
    { "question": "需要运行哪些检查？", "options": ["单元测试", "lint", "e2e"], "multiSelect": true }
  ]
}
```

没有固定选项（自由输入）的问题不带 `options`。

### approval.required

```json
{
  "version": 1,
  "id": "3c8d1f6e0a2b4d97",
  "event": "approval.required",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "codex",
  "session": { "logicalId": "session-id", "title": "清理构建", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "id": "gpt-5-codex" },
  "approval": {
    "type": "commandExecution",
    "title": "执行命令？",
    "description": "重新构建前移除旧的构建产物"
  }
}
```
