# Notifications (Telegram)

[简体中文](notifications.zh-CN.md) · [Documentation](../README.md#documentation) · [Plugins](plugins.md) · [Plugin source](../examples/plugins/tgNotify.lua)

The `tgNotify` Lua plugin sends Telegram notifications when a Pi, Codex, or Antigravity CLI turn ends or waits for your input or approval. `mogud` supplies the events and queues the HTTPS requests, so notifications work even when no client is connected.

> **Privacy.** Notifications can contain session input, the final reply, questions and approval summaries. This content goes through Telegram. `mogud` masks common credential patterns, but it cannot recognize every secret. Use a private chat, group or channel you control.

## Setup

1. **Prepare Telegram.** Create a bot with [@BotFather](https://t.me/BotFather) using `/newbot`. For a private chat, send the bot `/start` first. For a group, add the bot and post a message it can receive (for example, a command addressed to the bot).
2. **Find the destination.** Read `result[].message.chat.id` in the response from `https://api.telegram.org/bot<TOKEN>/getUpdates`. The URL contains the token—use a private client session and keep it out of browser history, logs, screenshots and repositories. A public channel also accepts `@channelusername` if the bot is an admin with post permission, but never use one for private session content.
3. **Install on the daemon host.** From the repository root, copy the example without overwriting an existing file or symlink. Replace `$HOME/.config/mogu` if you use a custom [state directory](configuration.md#state-directory-and-security).

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/tgNotify.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/tgNotify.lua "$dest"
   fi
   ```

4. **Add the credentials.** Edit `<state-dir>/plugins/config.json`, a private file owned by the daemon user (mode `0600` on Unix). Add the `tgNotify` group and preserve other groups, replacing these sample values:

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

5. **Enable notifications.** Enable `tgNotify` in the TUI (`/setting` → **Plugins**, or `/setting plugins`) or in Web (**Settings → Plugins**). Or add `"tgNotify"` to the `plugins` list in [`mogud.json`](configuration.md#mogudjson), then run `/reload` in a client, send `mogud` `SIGHUP`, or restart it. Reload again after editing credentials or Lua code; disable the plugin to stop notifications.

| Field | Accepted values |
|---|---|
| `tg_token` | Bot token, at most 256 bytes: digits, then `:`, then letters, digits, `_` or `-`. The plugin puts it in the Telegram request URL. |
| `tg_chat` | Nonzero numeric chat ID or `@channelusername`. Prefer a string for numeric IDs; JSON numbers must be integers with absolute value at most 2⁵³−1. Strings can be up to 128 bytes. |

The plugin reads only its own group through `mogu.config`; clients cannot read or edit the token or chat ID. If both keys are absent or both are empty strings, it does not subscribe or send. An invalid value or extra key fails only this plugin's setup without echoing values. Invalid JSON, structure or permissions in the shared file fail the reload and stop delivery. A failed replacement can retain the old plugin, but not its delivery subscription if configuration changed or could not be read.

### Customize messages

Edit your installed `tgNotify.lua`, then reload. To send only completion notices, replace the existing `EVENTS` declaration with:

```lua
local EVENTS = { "turn.completed" }
```

Change `message(e)` to adjust wording or fields, or filter in the `send` callback. The default HTML template shows status, project and elapsed time, omits a title that repeats the input, and places the input in an expandable quote. Use its `add` helper for dynamic text: it clips at a UTF-8 boundary and escapes `<`, `>` and `&`. For plain text, change the template and omit `parse_mode`. Telegram limits `text` to 4096 characters; the example applies a smaller byte budget before escaping.

- `mogu.on(name, fn, { payload = true })` requests the v1 [event payload](#event-format) as a Lua table in `e.payload`. Without it, the callback sees only `event`, `backend` and `logicalId`.
- `mogu.http.post(url, { json = table })` queues at most one request inside an eligible callback with `e.payload`. It returns whether the request was queued, not the HTTP response or delivery status. It cannot send from `onLoad`, commands, rendering, `onUnload` or after the callback. Only public HTTPS destinations are allowed; see [HTTP and security limits](plugins.md#execution-http-and-security-limits).
- The plugin builds the [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) request, including `chat_id`, `text` and optional fields such as `link_preview_options` or `disable_notification`. Keep the example's credential validation. Only install trusted code; never log the token or send it anywhere but Telegram. To run a separate copy, change the filename, returned `id` and configuration group to the same new ID.

## Delivery

- **Best effort and asynchronous.** Each plugin has a bounded event queue and a 64-request send queue served by two workers. A full queue drops the new event or request (`mogu.http.post` returns `false` when the send queue is full). Delivery order is not guaranteed.
- **No retries or redirects.** Each request has a 10-second timeout and a 256 KiB body limit. `mogud` treats HTTP `2xx` as success without checking the Telegram response body; other statuses, timeouts and network errors log one short line without the URL or body. Pending requests are not persisted or replayed on restart or recovery.
- **Changes apply to future turns.** Changing a plugin's source, configuration group or enabled state retires its previous delivery queue and cancels in-flight requests, without recalling messages already received. Turns started before the change do not notify the new subscription, and other plugins' queues are unaffected.

## Troubleshooting

When no notification arrives, check the `mogud` log first: stderr in the foreground, or `journalctl --user -u mogud.service` for the [systemd user service](configuration.md#systemd). Delivered requests are not logged; each failure logs one line, `mogud: notify: POST not delivered: <reason>`, without the URL or request body.

| Reason | Meaning and next step |
|---|---|
| `destination not allowed` | The host resolved to a loopback, private or reserved address, so `mogud` refused to connect. Fake-IP DNS from a transparent proxy or TUN (such as `198.18.0.0/15`) triggers this. Switch DNS to return real public addresses, or configure a proxy under [Proxy](#proxy). |
| `request timed out`, `request failed` | The request missed the 10-second timeout or hit a network error (DNS failure, reset connection or TLS handshake failure). Often the host can reach Telegram only through a proxy; see [Proxy](#proxy). |
| `HTTP status <code>` | The request reached Telegram and was refused. Check `tg_token` and `tg_chat`, and confirm the bot received `/start` or joined the target group. |

No `mogud: notify:` line means no request failed, not that one was sent: `2xx` responses and skipped events are not logged. Verify the plugin is enabled, `tg_token` and `tg_chat` point to the chat you are watching, and you reloaded after editing. Turns started before the change took effect are not notified.

### Proxy

`mogud` connects to Telegram directly and **does not read `HTTPS_PROXY`, `ALL_PROXY` or other environment variables**. A proxy resolves the host name and connects on `mogud`'s behalf, so `mogud` cannot verify that the dialed address is public and never uses one automatically. If this host reaches Telegram only through a proxy, choose one of three options:

- **Name the proxy explicitly.** Add `"pluginHttpProxy": "http://127.0.0.1:7890"` to [`mogud.json`](configuration.md#mogudjson) (`http`, `https`, `socks5` and `socks5h` are supported; credentials are not), then restart `mogud`. All plugin HTTP requests then go through that proxy, and `mogud` no longer checks dialed addresses against loopback or private ranges. URLs must still use `https://` and Telegram's TLS certificate is still verified: a tunneling proxy sees neither the token nor message text, whereas a proxy that intercepts TLS with a trusted CA sees both. Name only a proxy you trust; see `pluginHttpProxy` in [`mogud.json`](configuration.md#mogudjson).
- **Use a transparent proxy or TUN.** No config change is needed, but DNS must return real public addresses; fake-IP mode is refused as `destination not allowed`.
- **Use another host.** Run `mogud` on a host that reaches Telegram directly.

## Event format

`e.payload` is one v1 event object. See [event.go](../internal/daemon/plugin/notify/event.go) for Go types and size limits.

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
|---|---|---|
| `version` | number | Format version, currently `1`. |
| `id` | string | Unique event ID. |
| `event` | string | Event type; see [Event types](#event-types). |
| `timestamp` | number | When the event was produced, Unix milliseconds. |
| `source.name` | string | Hostname of the daemon's host, to tell machines apart. |
| `backend` | string | Agent backend, e.g. `pi`, `codex`, or `agy`. |
| `session.logicalId` | string | Mogu session ID of the session that ran, if any. A handoff to another backend may create a new target session. |
| `session.title` | string | Session title, when known. |
| `session.project` | string | Project name, when known. |
| `session.cwd` | string | Session working directory. |
| `model.provider`, `model.id`, `model.thinking` | string | Model provider, model ID and thinking level, when reported. |
| `turn.input` | string | User input for this turn. |
| `turn.output` | string | Agent final reply (`turn.completed` only). |
| `turn.durationMs` | number | Turn duration in milliseconds. |
| `questions[]` | array | `input.required` only: `question` (string), `options` (array of strings), `multiSelect` (boolean). |
| `approval` | object | `approval.required` only: `type`, `title`, `description` (strings). |
| `error` | object | `turn.failed` only: `type`, `message` (strings). |

Handle absent optional fields as `nil` in Lua; omitted `multiSelect` means false. Free-form questions omit `options`, and oversized events can drop trailing questions or options. `mogud` clips long text with an ellipsis (at most 32 KiB per field and 256 KiB per event).

The payload excludes reasoning traces, full tool arguments and results, configuration credentials, system prompts and explicit handoff draft inputs (`session.submit` with `handoff:true` omits `turn.input` so carried-over history never leaks even if edited; ordinary messages are not parsed for Markdown headings). Codex confirmations can include the backend's reason; approval choice lists omit the description to avoid disclosing commands or hostnames.

Ignore unknown fields and event types; they can be added without bumping `version`. Treat `error.type` and `approval.type` as descriptive values rather than an exhaustive list.

## Event types

| Event | When |
|---|---|
| `turn.completed` | A turn finished with a confirmed result, except for a successful delegated turn. |
| `turn.failed` | The backend confirmed the main session's turn failed. |
| `turn.cancelled` | The user aborted the turn. |
| `input.required` | The agent is waiting for text entry or a selection. |
| `approval.required` | The agent is waiting for an operation or permission to be approved. |

Rules:

- A turn event fires once after the whole turn settles. Individual tool calls, internal model steps, automatic retries and mid-run input never fire on their own. Worker subtasks belong to the main agent's turn and do not notify separately.
- A successful subagent dispatch reports to its parent instead of sending a second `turn.completed` notification. Approvals, questions, failures and cancellations still produce events. A turn you start directly in the subagent follows the usual notification rules.
- When the result cannot be confirmed (for example, the backend exits abnormally), no turn-end event fires.
- `input.required` and `approval.required` fire once per request that needs a manual answer. Approvals handled automatically under [directory or global trust](protocol.md#5-answer-dialogs), settings dialogs and internal UI interactions do not fire. Multiple clients, reconnects and reopening a session do not repeat events.

### turn.failed

```json
{
  "version": 1, "id": "0d6c4e1f8b2a4c7e5dee068937add348", "event": "turn.failed",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "codex",
  "session": { "logicalId": "session-id", "title": "Fix CI", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "id": "gpt-5-codex" },
  "turn": { "input": "Fix the failing CI job", "durationMs": 42000 },
  "error": { "type": "turn_failed", "message": "The backend reported a failed turn." }
}
```

### turn.cancelled

```json
{
  "version": 1, "id": "6a9f2d0c1b3e4f58d619990ba0f55a07", "event": "turn.cancelled",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "pi",
  "session": { "logicalId": "session-id", "title": "Refactor the parser", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "provider": "anthropic", "id": "claude-sonnet-4", "thinking": "medium" },
  "turn": { "input": "Refactor the config parser", "durationMs": 15000 }
}
```

### input.required

```json
{
  "version": 1, "id": "9b1e7c3a5d2f4e60ab210f6e6b4945c0", "event": "input.required",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "pi",
  "session": { "logicalId": "session-id", "title": "Release plan", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "questions": [{ "question": "Which environment should be updated?", "options": ["staging", "production"] }]
}
```

### approval.required

```json
{
  "version": 1, "id": "3c8d1f6e0a2b4d97e345db50fa8b8f00", "event": "approval.required",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "codex",
  "session": { "logicalId": "session-id", "title": "Clean the build", "project": "mogu", "cwd": "/home/yao/code/mogu" },
  "model": { "id": "gpt-5-codex" },
  "approval": { "type": "commandExecution", "title": "Run command once", "description": "Remove old build output before rebuilding" }
}
```
