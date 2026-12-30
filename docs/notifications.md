# Notifications (Telegram)

[Documentation](../README.en.md#documentation) · [Lua plugins](plugins.md) · [简体中文](notifications.zh-CN.md)

The [`tgNotify.lua`](../examples/plugins/tgNotify.lua) plugin sends Telegram notifications asynchronously from the background service (`mogud`) when a Pi, Codex, or Antigravity CLI turn finishes or waits for input or approval, even when no TUI or Web client is connected.

> **Privacy.** Notifications may include session input, final replies, questions, and approval summaries routed through Telegram. `mogud` masks common credential patterns but cannot catch every secret — use a private chat, group, or channel you control.

## Setup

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

## Delivery

- **Async queues.** Bounded per-plugin event queue plus a 64-item send queue served by 2 workers; full queues drop new events or requests (`mogu.http.post` returns `false` when the send queue is full). Order is not guaranteed.
- **No retries, redirects, or persistence.** 10 s timeout, 256 KiB body limit; HTTP `2xx` counts as success (response body ignored), and failures log one short line omitting URL and body. Pending requests are not replayed after restarts or reconnects.
- **Turn boundary.** Changing source, config group, or enabled state retires the old queue and cancels in-flight requests (delivered messages cannot be recalled). Turns started before the change do not notify the new subscription, and other plugins' queues are unaffected.

## Troubleshooting

1. **Check the `mogud` log.** Use stderr in the foreground or `journalctl --user -u mogud.service` for the [systemd user service](configuration.md#systemd). Successes are unlogged; each failure logs `mogud: notify: POST not delivered: <reason>` (no URL or body).
2. **Match the logged reason:**

   | Reason | Meaning and fix |
   | --- | --- |
   | `destination not allowed` | Host resolved to a loopback, private, or reserved address (common with transparent proxy / TUN fake-IP such as `198.18.0.0/15`). Use DNS returning real public IPs, or configure an explicit proxy under [Proxy](#proxy). |
   | `request timed out`, `request failed` | Hit the 10 s timeout or a network/DNS/TLS error; usually the host needs a proxy to reach Telegram — see [Proxy](#proxy). |
   | `HTTP status <code>` | Telegram rejected the request; verify `tg_token` and `tg_chat`, and confirm `/start` or group membership. |

3. **No `mogud: notify:` line.** That only means no request failed (`2xx` and skipped events are unlogged). Check that `/setting plugins` shows it enabled and healthy, credentials match the chat you are watching, you reloaded after edits, and you tested a **turn started after the change took effect**.

### Proxy

`mogud` connects directly by default and **ignores `HTTPS_PROXY`, `ALL_PROXY`, and other environment variables** (`mogud` cannot verify dialed public IPs through a proxy, so it never uses one automatically). Pick one option when direct access is unavailable:

- **Explicit proxy (most common).** Set `"pluginHttpProxy": "http://127.0.0.1:7890"` in [`mogud.json`](configuration.md#mogudjson) (`http`, `https`, `socks5`, `socks5h`; no credentials) and **restart `mogud`** (not hot-reloaded). All plugin requests then route through it without dialed-IP checks, while still requiring `https://` and verifying Telegram's TLS certificate (a tunneling proxy sees neither token nor body, whereas a TLS-intercepting proxy with a locally trusted CA sees both — name only a proxy you trust).
- **Transparent proxy or TUN.** No config change needed if DNS returns real public addresses (fake-IP fails with `destination not allowed`).
- **Another host.** Run `mogud` where Telegram is reachable directly.

<a id="customize-messages"></a>

## Customizing messages and plugin hooks

Edit the installed `tgNotify.lua` and reload. For example, to send only completion notices, replace `EVENTS`:

```lua
local EVENTS = { "turn.completed" }
```

- **Template and extra copies.** Edit `message(e)` or filter in `send`; the default HTML template uses `add` to clip at UTF-8 boundaries and escape `<`, `>`, `&` (for plain text, also omit `parse_mode`; Telegram limits `text` to 4096 chars). Requests use [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) (supporting `link_preview_options`, `disable_notification`, etc.). Keep credential checks and never log or send the token elsewhere. To run a second copy, rename the file, returned `id`, and config group together.
- **Plugin hooks.** `mogu.on(name, fn, { payload = true })` opts into the v1 [event format](#event-format) (`e.payload`) and permits at most one `mogu.http.post(url, { json = table })` call in that callback (returns enqueue status only). See [Execution, HTTP, and security limits](plugins.md#execution-http-and-security-limits) for scope, public HTTPS, and trust boundaries.

## Event format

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

## Event types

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

### Event-specific field examples

All events share the `turn.completed` envelope above (`turn.cancelled` simply omits `turn.output`); event-specific fields are:

```json
{
  "turn.failed": { "error": { "type": "turn_failed", "message": "The backend reported a failed turn." } },
  "input.required": { "questions": [{ "question": "Which environment should be updated?", "options": ["staging", "production"] }] },
  "approval.required": { "approval": { "type": "commandExecution", "title": "Run command once", "description": "Remove old build output before rebuilding" } }
}
```
