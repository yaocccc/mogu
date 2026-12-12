# Cloudflare Worker: Mogu → Telegram

[中文](README.zh-CN.md) · [Documentation](../../docs/README.md) · [Webhook events](../../docs/notifications.md#events) · [Worker source](worker.js)

`worker.js` receives the standard webhook events that `mogud` sends and forwards them to Telegram with MarkdownV2 formatting. It is a single file with no dependencies and no build step. It is separate from Mogu core, so you can edit the message style or filters, or switch to another push channel.

> **Privacy:** the webhook carries session content, including the user input and the final reply. Point `notify.webhook.url` only at a service you trust.

## Supported events

| Event | Message |
|---|---|
| `turn.completed` | Host, project, session title, backend, model, thinking level, duration, user input and final reply |
| `turn.failed` | Same header, plus the error type and message |
| `turn.cancelled` | Same header, plus the user input if available |
| `input.required` | Every question and its options; multi-question forms are numbered and multi-select is labelled |
| `approval.required` | Approval type, title and description |

Unknown future events still produce a generic message with a 🔔 icon. Missing optional fields are left out of the message.

## Deploy

1. In the Cloudflare dashboard, open **Workers & Pages → Create → Worker**. Create a worker and click **Edit code**.
2. Replace the editor contents with `worker.js` and click **Deploy**.
3. Under **Settings → Variables and Secrets**, add these three **Secrets**:

| Secret | Value |
|---|---|
| `WEBHOOK_TOKEN` | A long random string, e.g. `openssl rand -hex 32`. mogud must send `Authorization: Bearer <token>` |
| `TG_TOKEN` | Bot token from [@BotFather](https://t.me/BotFather) |
| `TG_CHAT_ID` | Target chat ID (a user, group or channel). Send the bot a message, then read `chat.id` from `https://api.telegram.org/bot<TG_TOKEN>/getUpdates` |

With Wrangler you can run `wrangler secret put WEBHOOK_TOKEN` and repeat it for the other two.

## Configure mogud

Merge this section into [`mogud.json`](../../docs/guide.md#mogudjson) on the daemon host. Replace the URL with the deployed Worker address and `<WEBHOOK_TOKEN>` with the matching secret. Keep the file private (`0600`) and restart `mogud`. The Telegram bot token and chat ID stay in the Worker.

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

## Test with curl

Replace the example host and token. Each successful request sends a message to the configured Telegram chat. Use a test chat and synthetic data.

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
    "session": { "logicalId": "s1", "title": "Tune market service", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
    "model": { "provider": "openai-codex", "id": "gpt-5.2", "thinking": "high" },
    "turn": { "input": "Check memory usage", "output": "Done, tests pass.", "durationMs": 126000 }
  }'
```

A multi-question test:

```bash
curl -i https://mogu-notify.example.com \
  -H 'Authorization: Bearer <WEBHOOK_TOKEN>' \
  -H 'Content-Type: application/json' \
  -d '{"version":1,"id":"test-2","event":"input.required","timestamp":1797058800000,"source":{"name":"home-server"},"backend":"codex","session":{"logicalId":"s1","project":"bitlv"},"questions":[{"question":"Which env?","options":["staging","prod"],"multiSelect":false},{"question":"Which checks?","options":["unit","e2e"],"multiSelect":true}]}'
```

## Responses

| Status | Meaning |
|---|---|
| `200` | Delivered to Telegram |
| `400` | Body is not a valid event JSON |
| `401` | `Authorization` is missing or wrong |
| `405` | Not a `POST` request |
| `413` | Body is larger than 1 MiB |
| `500` | One of the secrets is missing |
| `502` | Telegram rejected the message or could not be reached. The log redacts the bot token and never prints the message body |

mogud treats any non-2xx response as a failed delivery and does not retry.

## Customising

- **Message style:** edit `format()`. Plain text goes through `esc()` for MarkdownV2. `split()` splits messages longer than 3900 characters and never cuts inside an escape sequence.
- **Filtering:** return early in `fetch` before sending, for example `if (event.event === 'turn.cancelled') return text('ignored', 202);`.
- **Other channels:** replace `sendTelegram()`.
- **Delivery order:** chunks go out one after another. If a later chunk fails, the earlier chunks have already been sent.
