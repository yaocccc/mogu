# 通知（Webhook）

[English](notifications.md) · [文档导航](README.zh-CN.md) · [daemon 配置](guide.zh-CN.md#mogudjson) · [Telegram 示例](../examples/cloudflare-worker/README.zh-CN.md)

会话需要你关注时，`mogud` 可以通知外部服务：一轮执行完成、失败或被中止，或者 agent 正在等待你回答问题或审批操作。通知由 daemon 自己发出，所以即使没有 TUI 或 WebUI 连接、会话在后台跑完，也照样会发送。Pi、Codex 以及以后的后端使用同一种事件格式。

Mogu 只负责生成标准事件并投递出去，通知渠道、消息排版、多语言和过滤策略都由接收服务决定。[examples/cloudflare-worker](../examples/cloudflare-worker/README.zh-CN.md)（[English](../examples/cloudflare-worker/README.md)）提供了一个可以直接部署到 Cloudflare Workers、转发到 Telegram 的参考实现。

通知**不属于**客户端协议：客户端无法读取或修改通知配置，Webhook 地址和请求头也不会发给客户端。

> **隐私提醒。** 事件包含会话正文：你的输入、agent 的最终回复、问题内容和审批描述。daemon 会遮盖常见格式的凭据，但不能保证识别正文里的所有秘密。只配置你信任的服务，使用 `https://`，并用密钥请求头保护接收端。

## 配置

在 `mogud.json`（见[使用手册](guide.zh-CN.md#mogudjson)）中加入可选的 `notify` 对象，然后在客户端执行 `/reload`（或发送 `SIGHUP`、重启 daemon）：

```json
{
  "notify": {
    "webhook": {
      "url": "https://notify.example.com/mogu",
      "headers": {
        "Authorization": "Bearer xxxxxxxxx"
      }
    }
  }
}
```

| 字段 | 是否必填 | 说明 |
|---|---|---|
| `notify` | 否 | 通知配置入口。不配置时通知关闭，现有行为不变。 |
| `notify.webhook.url` | 配置了 `webhook` 时必填 | 使用 HTTP 或 HTTPS 绝对地址，远程投递请使用 HTTPS。 |
| `notify.webhook.headers` | 否 | 请求头名称和取值均为字符串，例如 `Authorization`。禁止设置 `Host`、`Content-Length`、`Transfer-Encoding` 和 `Connection`。 |

没有 `enabled` 开关，删除 `notify` 即可关闭通知。`mogud.json` 现在可能包含 token，建议设置为仅本人可读写（`0600`）。当前版本只支持 Webhook，以后可能在 `notify` 下增加其他通知方式。

## 投递

- 每次投递发出一个 HTTP `POST`，携带配置的请求头，正文为单个 JSON 事件。`Content-Type` 默认为 `application/json`。
- 任何 `2xx` 响应都算投递成功；其他状态码、超时或网络错误都算失败。
- 异步投递，不会阻塞会话执行、事件处理和客户端响应。两个投递协程共用容量为 64 的队列，每个请求超时 10 秒。事件到达顺序不保证，队列满时丢弃新事件。
- 不自动重试，也没有持久化队列。daemon 退出时尚未发出的事件，以及接收端不可用期间的事件，都不会补发。如果你自己的链路会重试，可以用 `id` 去重。
- 用 `/reload` 更改 Webhook 地址或请求头时，旧目标队列中尚未发出的事件直接丢弃；这些事件以及变更前已开始的轮次的事件都不会发往新目标。
- 不跟随 HTTP 重定向，`3xx` 视为失败，请直接配置最终地址。
- 投递失败时 daemon 记录简短错误；日志不会包含请求头、URL 查询参数和事件正文。

## 事件格式

每个请求包含一个 JSON 对象。事件结构与大小限制见 [event.go](../internal/daemon/notify/event.go)。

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
| `turn.output` | string | Agent 最终回复。 |
| `turn.durationMs` | number | 本轮耗时，毫秒。 |
| `questions[]` | array | 仅 `input.required`：`question`（string）、`options`（string 数组）、`multiSelect`（boolean）。 |
| `approval` | object | 仅 `approval.required`：`type`、`title`、`description`（string）。 |
| `error` | object | 仅 `turn.failed`：`type`、`message`（string）。 |

后端无法提供的可选字段会直接省略，Mogu 不会伪造数据。文本字段尽量完整保留；过长时会截断并加省略号，以限制单个事件的体积（单个文本字段约 32 KiB，单个请求约 256 KiB）。截短文本后仍超过上限时，可能省略末尾的问题。请在已连接的客户端查看完整请求。

daemon 不采集 Thinking 推理正文、完整工具调用参数及结果、认证请求头、系统提示词，以及跨后端交接时添加的历史前缀。Codex 确认对话框提供理由时，通知用它作为描述。审批选项列表的描述留空，以免理由泄露命令或主机名。`multiSelect` 省略时为 false。

### 兼容性

格式只做向后兼容的新增：以后可能在不改版本号的情况下增加字段和事件类型，接收端应忽略未知字段和未知 `event`。`error`、`approval` 中的 `type` 只是描述性取值，可能变化或增加，不要依赖固定列表。

## 事件类型

| 事件 | 触发时机 |
|---|---|
| `turn.completed` | 主会话本轮执行完成，且结果已确认。 |
| `turn.failed` | 后端已确认主会话本轮执行失败。 |
| `turn.cancelled` | 用户主动中止执行。 |
| `input.required` | Agent 等待用户回答问题或问卷。 |
| `approval.required` | Agent 等待用户审批操作或权限。 |

触发规则：

- 每轮只在整轮结算后发送一次轮次事件，单次工具调用、模型内部多步执行、自动重试、插话都不会单独触发。Worker 子任务属于主 Agent 本轮的一部分，不单独通知。
- 无法确认结果时（例如后端异常退出），不发送轮次结束通知。
- `input.required` 和 `approval.required` 对每个需要人工回答的请求只发一次。[启用目录或全局信任](protocol.zh-CN.md#5-回答对话框)后自动处理的审批、设置对话框和内部界面交互不通知。多客户端订阅、断线重连、重新打开会话都不会重复发送。

### turn.completed

见上方示例。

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

## 测试接收端

替换为测试接收端的地址与认证头。以下命令会实际发出请求，请使用模拟的会话内容。

```sh
curl -i https://notify.example.com/mogu \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer xxxxxxxxx' \
  -d '{"version":1,"id":"test-1","event":"turn.completed","timestamp":1797058800000,"source":{"name":"home-server"},"backend":"pi","session":{"logicalId":"s1","title":"测试","cwd":"/tmp"},"turn":{"input":"你好","output":"你好！","durationMs":1000}}'
```
