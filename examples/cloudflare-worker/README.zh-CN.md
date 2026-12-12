# Cloudflare Worker：Mogu → Telegram

[English](README.md) · [文档导航](../../docs/README.zh-CN.md) · [Webhook 事件](../../docs/notifications.zh-CN.md#事件类型) · [Worker 源码](worker.js)

`worker.js` 接收 `mogud` 发送的标准 Webhook 事件，并以 MarkdownV2 格式转发到 Telegram。单文件，零依赖，无需构建，独立于 Mogu 核心，可自行修改消息样式、过滤策略或接入其他推送渠道。

> **隐私提醒：** Webhook 会发送会话正文，包括用户输入和最终回复。`notify.webhook.url` 只应配置为可信服务。

## 支持的事件

| 事件 | 消息内容 |
|---|---|
| `turn.completed` | 主机、项目、会话标题、后端、模型、思考等级、耗时、用户输入和最终回复 |
| `turn.failed` | 同上头部信息，加错误类型和描述 |
| `turn.cancelled` | 同上头部信息，有用户输入时一并显示 |
| `input.required` | 全部问题及选项，多题问卷编号显示，多选题附带标注 |
| `approval.required` | 审批类型、标题和描述 |

未来新增的未知事件会以 🔔 通用格式显示。缺失的可选字段不会显示。

## 部署

1. 打开 Cloudflare 控制台 **Workers & Pages → Create → Worker**，创建后点击 **Edit code**。
2. 用 `worker.js` 的内容替换编辑器中的代码，点击 **Deploy**。
3. 在 **Settings → Variables and Secrets** 中添加以下三个 **Secret**：

| Secret | 值 |
|---|---|
| `WEBHOOK_TOKEN` | 足够长的随机字符串，例如 `openssl rand -hex 32` 的输出。mogud 需发送 `Authorization: Bearer <token>` |
| `TG_TOKEN` | 从 [@BotFather](https://t.me/BotFather) 获取的 Bot Token |
| `TG_CHAT_ID` | 目标聊天 ID（个人、群组或频道均可）。先给 Bot 发一条消息，再从 `https://api.telegram.org/bot<TG_TOKEN>/getUpdates` 返回的 `chat.id` 中获取 |

使用 Wrangler 时，可执行 `wrangler secret put WEBHOOK_TOKEN`，另外两个同理。

## 配置 mogud

在 daemon 主机的 [`mogud.json`](../../docs/guide.zh-CN.md#mogudjson) 中合并此配置。把地址换成部署后的 Worker 地址，用对应密钥替换 `<WEBHOOK_TOKEN>`。将文件权限设为 `0600`，重启 `mogud`。Telegram 的 Bot Token 和聊天 ID 仅配置在 Worker 中。

```json
{
  "notify": {
    "webhook": {
      "url": "https://mogu-notify.example.com",
      "headers": {
        "Authorization": "Bearer <WEBHOOK_TOKEN>"
      }
    }
  }
}
```

## curl 测试

请替换示例域名和密钥。每次成功请求都会向配置的 Telegram 聊天发送消息，建议使用测试聊天和模拟数据。

```bash
curl -i https://mogu-notify.example.com \
  -H 'Authorization: Bearer <WEBHOOK_TOKEN>' \
  -H 'Content-Type: application/json' \
  -d '{
    "version": 1,
    "id": "test-1",
    "event": "turn.completed",
    "timestamp": 1797058800000,
    "source": { "name": "home-server" },
    "backend": "pi",
    "session": { "logicalId": "s1", "title": "优化行情服务", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
    "model": { "provider": "openai-codex", "id": "gpt-5.2", "thinking": "high" },
    "turn": { "input": "检查行情服务内存占用问题", "output": "已完成优化，相关测试通过。", "durationMs": 126000 }
  }'
```

测试多题问卷：

```bash
curl -i https://mogu-notify.example.com \
  -H 'Authorization: Bearer <WEBHOOK_TOKEN>' \
  -H 'Content-Type: application/json' \
  -d '{"version":1,"id":"test-2","event":"input.required","timestamp":1797058800000,"source":{"name":"home-server"},"backend":"codex","session":{"logicalId":"s1","project":"bitlv"},"questions":[{"question":"部署到哪个环境？","options":["staging","prod"],"multiSelect":false},{"question":"运行哪些检查？","options":["unit","e2e"],"multiSelect":true}]}'
```

## 响应状态

| 状态码 | 含义 |
|---|---|
| `200` | 已发送到 Telegram |
| `400` | 请求体不是有效的事件 JSON |
| `401` | `Authorization` 缺失或错误 |
| `405` | 不是 `POST` 请求 |
| `413` | 请求体超过 1 MiB |
| `500` | 有 Secret 未配置 |
| `502` | Telegram 拒绝发送或请求失败。日志会隐去 Bot Token，也不会打印消息正文 |

mogud 将所有非 2xx 响应视为投递失败，且不会重试。

## 自定义

- **消息样式：** 修改 `format()`。普通文本经 `esc()` 做 MarkdownV2 转义；超过 3900 字符的消息由 `split()` 自动分片，不会从转义序列中间切断。
- **过滤策略：** 在 `fetch` 发送前提前返回即可，例如 `if (event.event === 'turn.cancelled') return text('ignored', 202);`。
- **其他渠道：** 替换 `sendTelegram()`。
- **发送顺序：** 分片按顺序逐条发送。若后续分片发送失败，之前的分片已经发出。
