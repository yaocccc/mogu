# Notifications (Webhook)

[简体中文](notifications.zh-CN.md) · [Documentation](README.md) · [Daemon configuration](guide.md#mogudjson) · [Telegram example](../examples/cloudflare-worker/README.md)

`mogud` can tell an external service when a session needs you: a turn finished, failed or was aborted, or the agent is waiting for an answer or an approval. The daemon raises the notification itself, so it is sent even when no TUI or WebUI is connected and the session finishes in the background. Pi, Codex and future backends share one event format.

Mogu only produces standard events and delivers them. Channels, message layout, translations and filtering belong to the receiving service. A ready-to-deploy Telegram forwarder for Cloudflare Workers is in [examples/cloudflare-worker](../examples/cloudflare-worker/README.md) ([简体中文](../examples/cloudflare-worker/README.zh-CN.md)).

This is **not** part of the client protocol: clients cannot read or change the notification settings, and the webhook URL and headers never reach them.

> **Privacy warning.** Events contain session content: your input, the agent's final reply, questions, and approval descriptions. The daemon masks common credential patterns, but arbitrary secrets in your text may still be sent. Configure only a service you trust, use `https://`, and protect the endpoint with a secret header.

## Configuration

Add an optional `notify` object to `mogud.json` (see the [guide](guide.md#mogudjson)) then run `/reload` in a client (or send `SIGHUP`, or restart the daemon):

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

| Field | Required | Meaning |
|---|---|---|
| `notify` | no | Notification settings. Without it, notifications are off and nothing changes. |
| `notify.webhook.url` | Required when `webhook` is present | Absolute HTTP or HTTPS URL. Use HTTPS for remote delivery. |
| `notify.webhook.headers` | Optional | Additional headers as string pairs, e.g. `Authorization`. `Host`, `Content-Length`, `Transfer-Encoding` and `Connection` are rejected. |

There is no `enabled` switch: remove `notify` to turn notifications off. Because `mogud.json` may now hold a token, keep it an owner-only file (`0600`) to protect it. Webhook is the only delivery method in this version; other methods may be added under `notify` later.

## Delivery

- Each delivery is one HTTP `POST` containing a single JSON event and your configured headers. The default `Content-Type` is `application/json`.
- Any `2xx` response means delivered. Anything else, a timeout or a network error is a failure.
- Delivery is asynchronous. It never blocks a session, event processing or client replies. Two senders share a 64-event queue. Each request times out after 10 seconds. Events can arrive out of order; when the queue is full, new events are dropped.
- There is no retry and no persistent queue. Events waiting at shutdown or lost while the receiver is down are not resent. Use the `id` field to drop duplicates if your own pipeline retries.
- Changing the webhook URL or headers with `/reload` drops events still queued for the old target and never sends them, or events of turns started before the change, to the new one.
- Redirects are not followed. A `3xx` response is a failure, so give the final URL.
- On failure the daemon logs a short error. Logs never include the request headers, URL query parameters or the event body.

## Event format

Each request contains one JSON object. See [event.go](../internal/daemon/notify/event.go) for the event types and size limits.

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
    "title": "Optimize the market data service",
    "project": "bitlv",
    "cwd": "/home/yao/code/bitlv"
  },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "turn": {
    "input": "Check the memory usage of the market data service",
    "output": "Done. The related tests pass.",
    "durationMs": 126000
  }
}
```

| Field | Type | Meaning |
|---|---|---|
| `version` | number | Format version, currently `1`. |
| `id` | string | Unique event ID. |
| `event` | string | Event type, see below. |
| `timestamp` | number | Unix time in milliseconds when the event was raised. |
| `source.name` | string | The daemon host's hostname, to tell machines apart. |
| `backend` | string | Agent backend, e.g. `pi` or `codex`. |
| `session.logicalId` | string | The executing session’s Mogu session ID, when available. A handoff can create a new target session. |
| `session.title` | string | Session title, if known. |
| `session.project` | string | Project name, if known. |
| `session.cwd` | string | Session working directory. |
| `model.provider`, `model.id`, `model.thinking` | string | Model provider, model ID and thinking level, when the backend reports them. |
| `turn.input` | string | The user's input for this turn. |
| `turn.output` | string | The agent's final reply. |
| `turn.durationMs` | number | Turn duration in milliseconds. |
| `questions[]` | array | `input.required` only: `question` (string), `options` (strings), `multiSelect` (boolean). |
| `approval` | object | `approval.required` only: `type`, `title`, `description` (strings). |
| `error` | object | `turn.failed` only: `type`, `message` (strings). |

Optional fields are left out when the backend cannot provide them; Mogu does not fill in guesses. Text fields are kept whole where possible; very long values are cut with an ellipsis so that one event stays bounded (roughly 32 KiB per text field, 256 KiB per request). If the payload still exceeds the limit after clipping, trailing questions may be omitted. Use a connected client to review the full request.

The daemon excludes thinking text, tool payloads and results, authentication headers, system prompts and the history prefix added during handoff. For Codex confirmation dialogs, the description uses the supplied reason when available. For multiple-choice approvals, the daemon leaves it empty because the reason could include a command or host. A missing `multiSelect` means false.

### Compatibility

The format only grows. New fields and new event types may appear without a version change, so receivers must ignore unknown fields and unknown `event` values. `type` values inside `error` and `approval` are descriptive and may change or grow; do not rely on a fixed list.

## Events

| Event | When |
|---|---|
| `turn.completed` | A turn of the main session finished and its result is confirmed. |
| `turn.failed` | The backend confirmed that the turn failed. |
| `turn.cancelled` | The user aborted the turn. |
| `input.required` | The agent is waiting for an answer to a question or questionnaire. |
| `approval.required` | The agent is waiting for approval of an action or permission. |

When events are raised:

- A turn event is sent once, after the whole turn has settled, not for each tool call, internal model step, automatic retry or steering message. Worker subtasks are part of the main agent's turn and produce no notification of their own.
- A result that cannot be confirmed (for example the backend exits unexpectedly) does not generate a terminal notification.
- `input.required` and `approval.required` are sent once when a request needs a manual answer. Approvals handled automatically under [directory or global trust](protocol.md#5-answer-dialogs), settings dialogs and internal UI interactions do not notify. Several clients, reconnects and reopening a session do not repeat events.

### turn.completed

See the example above.

### turn.failed

```json
{
  "version": 1,
  "id": "0d6c4e1f8b2a4c7e",
  "event": "turn.failed",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "codex",
  "session": { "logicalId": "session-id", "title": "Fix CI", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "id": "gpt-5-codex" },
  "turn": { "input": "Fix the failing CI job", "durationMs": 42000 },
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
  "session": { "logicalId": "session-id", "title": "Refactor parser", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "provider": "anthropic", "id": "claude-sonnet-4", "thinking": "medium" },
  "turn": { "input": "Refactor the config parser", "durationMs": 15000 }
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
  "session": { "logicalId": "session-id", "title": "Deploy plan", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "questions": [
    { "question": "Which environment should be updated?", "options": ["staging", "production"], "multiSelect": false },
    { "question": "Which checks should run?", "options": ["unit tests", "lint", "e2e"], "multiSelect": true }
  ]
}
```

A question without fixed options (free text) has no `options`.

### approval.required

```json
{
  "version": 1,
  "id": "3c8d1f6e0a2b4d97",
  "event": "approval.required",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "codex",
  "session": { "logicalId": "session-id", "title": "Clean build", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "id": "gpt-5-codex" },
  "approval": {
    "type": "commandExecution",
    "title": "Run command?",
    "description": "Remove old build artifacts before rebuilding"
  }
}
```

## Testing a receiver

Replace the URL and placeholder header with values for your test receiver. Use a synthetic event. This command sends a real request.

```sh
curl -i https://notify.example.com/mogu \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer xxxxxxxxx' \
  -d '{"version":1,"id":"test-1","event":"turn.completed","timestamp":1797058800000,"source":{"name":"home-server"},"backend":"pi","session":{"logicalId":"s1","title":"Test","cwd":"/tmp"},"turn":{"input":"hello","output":"hi","durationMs":1000}}'
```
