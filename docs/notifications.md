# Notifications (Telegram)

[Documentation](../README.en.md#documentation) · [Lua plugins](plugins.md) · [简体中文](notifications.zh-CN.md)

The [`tgNotify.lua`](../examples/plugins/tgNotify.lua) plugin sends Telegram notifications asynchronously from the background service (`mogud`) when a Pi, Codex, or Antigravity CLI turn finishes or waits for your input or approval, even when no TUI or Web client is connected.

> **Privacy.** Notifications may include session input, final replies, questions, and approval summaries sent through Telegram. `mogud` masks common credential patterns but cannot detect every secret. Use a private chat, private group, or private channel you control.

## Setup

1. **Prepare a bot and chat ID.** Send `/newbot` to [@BotFather](https://t.me/BotFather) in Telegram.
   - For a private chat, send `/start` to the bot. For a group, add the bot and post something it can receive, such as a command addressed to it.
   - In a private client, check `result[].message.chat.id` in the response from `https://api.telegram.org/bot<TOKEN>/getUpdates`. **The URL contains the token.** Keep it out of browser history, logs, screenshots, and repositories.
   - Public channels also accept `@channelusername` if the bot is an admin with post permission. Never send private content to a public channel.
2. **Install the script without enabling it yet.** Review [`tgNotify.lua`](../examples/plugins/tgNotify.lua) on the service host. Follow the first two [installation steps](plugins.md#install-and-enable) with `id=tgNotify` on the first line.

3. **Add credentials.** Edit `<state-dir>/plugins/config.json` (mode `0600`, owned by the daemon user) to add the `tgNotify` group while keeping other groups:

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
   | `tg_token` | Bot token (≤256 bytes): digits before `:`, then letters, digits, `_`, or `-`; placed in the Telegram request URL. |
   | `tg_chat` | Nonzero numeric chat ID or `@channelusername` (≤128 bytes). Prefer a string for numeric IDs; JSON numbers must be integers with absolute value ≤2⁵³−1. |

4. **Enable and verify.** Enable `tgNotify` in TUI `/setting plugins` or Web **Settings → Plugins** (or add `"tgNotify"` to `plugins` in [`mogud.json`](configuration.md#mogudjson) and [reload](plugins.md#reload)). Start a new turn to verify delivery; reload again after editing credentials or Lua code, or disable the plugin to stop notifications.

**Isolation and error handling.** `tgNotify` reads only its own `mogu.config` group. The plugin settings panel can't show or edit the token or chat ID. If both keys are absent or empty strings, the plugin neither subscribes nor sends. An invalid value or extra key fails only this plugin without echoing values; invalid JSON, structure, or permissions in the shared `config.json` fail reload and stop delivery (a failed replacement may keep the old plugin, but it stops delivering if config changed or cannot be read).

## Delivery

- **Best-effort asynchronous delivery.** Each plugin has a bounded event queue and a 64-item send queue served by two workers. Full queues drop new events or requests (`mogu.http.post` returns `false` when the send queue is full); arrival order is not guaranteed.
- **No retries, redirects, or persistence.** Each request has a 10 s timeout and a 256 KiB body limit. `mogud` treats HTTP `2xx` as success without inspecting the Telegram response body; other statuses, timeouts, and network failures log one short line omitting the URL and body. Pending requests are not persisted or replayed after restarts or reconnects.
- **Changes apply to future turns.** Changing plugin source, config group, or enabled state retires the old send queue and cancels in-flight requests (already-delivered messages cannot be recalled). Turns started before the change do not notify the new subscription, and other plugins' queues are unaffected.

## Troubleshooting

When notifications do not arrive, follow this path:

1. **Check the `mogud` log.** Use stderr in the foreground or `journalctl --user -u mogud.service` for the [systemd user service](configuration.md#systemd). Successful deliveries are not logged; each failure logs one line: `mogud: notify: POST not delivered: <reason>` (without URL or body).
2. **Match the logged reason:**

   | Reason | Meaning and fix |
   | --- | --- |
   | `destination not allowed` | The host resolved to a loopback, private, or reserved address, so `mogud` refused to connect. Fake-IP DNS from a transparent proxy or TUN (e.g. `198.18.0.0/15`) triggers this. Switch DNS to return real public addresses, or configure an explicit proxy under [Proxy](#proxy). |
   | `request timed out`, `request failed` | The request missed the 10 s timeout or hit a network error (DNS failure, connection reset, TLS handshake failure). Often the host needs a proxy to reach Telegram; see [Proxy](#proxy). |
   | `HTTP status <code>` | Telegram received and rejected the request. Check `tg_token` and `tg_chat`, and confirm the bot received `/start` or joined the target group. |

3. **If there is no `mogud: notify:` line:** That only means no request failed (`2xx` replies and skipped events are unlogged). Check that the plugin is enabled and healthy in `/setting plugins`, `tg_token` and `tg_chat` match the chat you are watching, you reloaded after editing, and you tested with a **turn started after the change took effect**.

### Proxy

`mogud` connects directly to Telegram by default and **ignores `HTTPS_PROXY`, `ALL_PROXY`, and other environment variables** (a proxy resolves and dials on `mogud`'s behalf, so `mogud` cannot verify the dialed IP is public and never uses one automatically). When direct access is unavailable, pick one option:

- **Explicit proxy (most common).** Add `"pluginHttpProxy": "http://127.0.0.1:7890"` to [`mogud.json`](configuration.md#mogudjson) (`http`, `https`, `socks5`, `socks5h`; no credentials) and **restart `mogud`** (not hot-reloaded). All plugin HTTP requests then go through that proxy and `mogud` skips the dialed-IP check. URLs still require `https://` and verify Telegram's TLS certificate: a tunneling proxy sees neither token nor body, whereas a TLS-intercepting proxy with a locally trusted CA sees both — name only a proxy you trust.
- **Transparent proxy or TUN.** No config change needed, provided DNS returns real public addresses; fake-IP mode fails with `destination not allowed`.
- **Another host.** Run `mogud` on a host with direct access to Telegram.

<a id="customize-messages"></a>

## Customizing messages and plugin hooks

The sections below are for developers customizing templates or writing custom notification plugins.

Edit the installed `tgNotify.lua` and reload. For example, to receive only completion notices, replace `EVENTS`:

```lua
local EVENTS = { "turn.completed" }
```

- **Template and fields.** Edit `message(e)` to adjust wording or filter in `send`. The default HTML template shows status, project, and elapsed time, omits titles matching the input, and puts input in an expandable quote. Use its `add` helper for dynamic text — it clips on UTF-8 boundaries and escapes `<`, `>`, and `&`. For plain text, update the template and omit `parse_mode`. Telegram caps `text` at 4096 characters; the example uses a smaller byte budget before escaping.
- **Telegram payload and extra copies.** The plugin builds a [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) request supporting optional fields such as `link_preview_options` or `disable_notification`. Keep credential validation, and never log the token or send it anywhere other than Telegram. To run another copy, rename the file, returned `id`, and `plugins/config.json` group to the same new ID.
- **Hook rules.** `mogu.on(name, fn, { payload = true })` opts into the v1 [event format](#event-format) in `e.payload` and permits at most one `mogu.http.post(url, { json = table })` call in that callback (returns enqueue status only, never the HTTP response). See [Execution, HTTP, and security limits](plugins.md#execution-http-and-security-limits) for scope, public HTTPS, and trust boundaries.

## Event format

`e.payload` is a v1 event object; see [event.go](../internal/daemon/plugin/notify/event.go) for Go types and size limits.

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
| `version` | number | Schema version, currently `1`. |
| `id` | string | Unique event ID. |
| `event` | string | Event type; see [Event types](#event-types). |
| `timestamp` | number | Creation time, Unix milliseconds. |
| `source.name` | string | Hostname of the `mogud` host, to tell machines apart. |
| `backend` | string | Agent backend, e.g. `pi`, `codex`, or `agy`. |
| `session.logicalId` | string | Mogu session ID that ran, if any (cross-backend handoff may create a new session). |
| `session.title` | string | Session title, when known. |
| `session.project` | string | Project name, when known. |
| `session.cwd` | string | Session working directory. |
| `model.provider`, `model.id`, `model.thinking` | string | Model provider, model ID, and thinking level, when reported. |
| `turn.input` | string | User input for this turn. |
| `turn.output` | string | Agent final reply (`turn.completed` only). |
| `turn.durationMs` | number | Turn duration in milliseconds. |
| `questions[]` | array | `input.required` only: `question` (string), `options` (string array), `multiSelect` (boolean). |
| `approval` | object | `approval.required` only: `type`, `title`, `description` (strings). |
| `error` | object | `turn.failed` only: `type`, `message` (strings). |

- **Omissions and clipping.** Absent optional fields are `nil` in Lua; omitted `multiSelect` means false; free-form questions omit `options`. `mogud` clips long text with an ellipsis (≤32 KiB per field, ≤256 KiB per event; oversized events may drop trailing questions or options).
- **Privacy.** Events exclude reasoning traces, full tool arguments and results, configuration credentials, and system prompts. `turn.input` is omitted for explicit handoffs (`session.submit` with `handoff:true`, even after editing), delegated turns, and automatic parent wake-ups. A handoff heading in an ordinary message doesn't suppress it. **Final replies may still quote sensitive content.** Codex confirmations may include a backend reason; approval choice lists omit the description to avoid exposing commands or hostnames.
- **Forward compatibility.** Ignore unknown fields and event types (addable without bumping `version`). Treat `error.type` and `approval.type` as descriptive rather than fixed enums.

## Event types

| Event | When |
| --- | --- |
| `turn.completed` | Turn finished with a confirmed result (except successful delegated subagent turns). |
| <a id="turnfailed"></a>`turn.failed` | The backend confirmed a failed turn, including a delegated subagent turn. |
| <a id="turncancelled"></a>`turn.cancelled` | The backend confirmed an interrupted turn. |
| <a id="inputrequired"></a>`input.required` | Agent is waiting for text input or a selection. |
| <a id="approvalrequired"></a>`approval.required` | Agent is waiting for operation or permission approval. |

Rules:

- Turn events fire once after the entire turn settles; individual tool calls, internal model steps, automatic retries, mid-run input, and Worker subtasks never notify separately.
- Successful subagent dispatches report back to the parent instead of emitting a second `turn.completed`; approvals, questions, failures, cancellations, and turns you start directly in the subagent notify normally.
- When the outcome cannot be confirmed (for example, abnormal backend exit), no turn-end event fires.
- `input.required` and `approval.required` fire once per manual request. Approvals auto-handled under [directory or global trust](protocol.md#5-answer-dialogs), settings dialogs, internal UI interactions, multi-client subscriptions, reconnects, and reopened sessions never fire or duplicate events.

### Event-specific field examples

All events share the top-level envelope shown above for `turn.completed` (`turn.cancelled` simply omits `turn.output`). Event-specific fields are:

```json
{
  "turn.failed": { "error": { "type": "turn_failed", "message": "The backend reported a failed turn." } },
  "input.required": { "questions": [{ "question": "Which environment should be updated?", "options": ["staging", "production"] }] },
  "approval.required": { "approval": { "type": "commandExecution", "title": "Run command once", "description": "Remove old build output before rebuilding" } }
}
```
