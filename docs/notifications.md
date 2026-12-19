# Notifications (Telegram)

[简体中文](notifications.zh-CN.md) · [Documentation](../README.md#documentation) · [Lua plugins](guide.md#lua-plugins-trial) · [Plugin source](../examples/plugins/tgNotify.lua)

The `tgNotify` Lua plugin sends Telegram notifications when a Pi or Codex turn ends or needs your input or approval. The daemon supplies the events and queues the HTTPS requests, so notifications work even when no client is connected.

> **Privacy.** Notifications can contain session input, the final reply, questions and approval summaries. This content goes through Telegram. The daemon masks common credential patterns, but it cannot recognize every secret. Use a private chat, group or channel you control.

## Configuration

1. **Prepare Telegram.** Create a bot with [@BotFather](https://t.me/BotFather) using `/newbot`. For a private chat, send the bot `/start` first. For a group, add the bot and post a message it can receive (for example, a command addressed to the bot).
2. **Find the destination.** Read `result[].message.chat.id` in the response from `https://api.telegram.org/bot<TOKEN>/getUpdates`. The URL contains the token. Use a private client session and keep the URL out of browser history, logs, screenshots and repositories. A public channel also accepts `@channelusername` if the bot is an admin with permission to post, but do not use it for private session content.
3. **Install on the daemon host.** From the repository root, copy the example without overwriting an existing file or symlink. If you use a custom [state directory](guide.md#state-directory-and-security), replace `$HOME/.config/mogu` below.

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/tgNotify.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/tgNotify.lua "$dest"
   fi
   ```

4. **Add the credentials.** Edit `<state-dir>/plugins/config.json`, a private file owned by the daemon user (mode `0600` on Unix). Add the `tgNotify` group and preserve the other groups. Replace these sample values:

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

5. **Enable notifications.** In the TUI, open `/setting` → **Plugins** and enable `tgNotify`. Or add `"tgNotify"` to the existing `plugins` list in [`mogud.json`](guide.md#mogudjson), then run `/reload` in a client, send the daemon `SIGHUP`, or restart it. After changing credentials or Lua code, reload again. To stop notifications, disable the plugin.

| Field | Accepted values |
|---|---|
| `tg_token` | Bot token, at most 256 bytes: digits, then `:`, then letters, digits, `_` or `-`. The plugin puts it in the Telegram request URL. |
| `tg_chat` | A nonzero numeric chat ID or `@channelusername`. Prefer a string for numeric IDs; JSON numbers must be integers with absolute value at most 2⁵³−1. Strings can be up to 128 bytes. |

The plugin reads only its own group through `mogu.config`; clients cannot read or edit the token or chat ID. If both keys are absent or both are empty strings, it does not subscribe or send. An invalid value or extra key fails only this plugin's setup, without echoing the values. Invalid JSON, structure or permissions in the shared file fail the reload and stop notification delivery. A failed replacement can retain the old plugin, but not its delivery subscription if the configuration changed or could not be read.

### Customizing messages

Edit your installed `tgNotify.lua`, then reload. To send only completion notices, replace the existing `EVENTS` declaration with:

```lua
local EVENTS = { "turn.completed" }
```

Change `message(e)` to adjust the wording or fields, or filter in the `send` callback. The default HTML template shows status, project and elapsed time, omits a title that repeats the input, and puts the input in an expandable quote. Use its `add` helper for dynamic text: it clips at a UTF-8 boundary and escapes `<`, `>` and `&`. For plain text, change the template and omit `parse_mode`. Telegram limits `text` to 4096 characters; the example applies a smaller byte budget before escaping.

- `mogu.on(name, fn, { payload = true })` requests the v1 [event payload](#event-format) as a Lua table in `e.payload`. Without it, the notification callback sees only `event`, `backend` and `logicalId`.
- `mogu.http.post(url, { json = table })` can queue one request within an eligible callback with `e.payload`. It returns whether the request was queued, not the response or delivery status. It cannot send from `onLoad`, commands, rendering, `onUnload` or after the callback. Only public HTTPS destinations are allowed; see **HTTP** in the [Lua plugin guide](guide.md#lua-plugins-trial).
- The plugin builds the [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) request, including `chat_id`, `text`, and optional fields such as `link_preview_options` or `disable_notification`. Keep the example's credential validation. Only install trusted code; do not log the token or send it anywhere but Telegram. To use a separate copy, change the filename, returned `id` and configuration group to the same new ID.

### Migrating from earlier versions

- **Daemon webhook:** remove `notify` (including `notify.webhook`) from `mogud.json`. That key now fails validation. Set up `tgNotify` directly; a relay such as Cloudflare Worker is not required.
- **Old webhook plugin:** remove `"webhook"` from the enabled list, then remove `plugins/webhook.lua` and `plugins/webhook.json`. The JSON file may contain credentials.
- **Old `tgNotify` settings:** move `tg_token` and `tg_chat` from `plugins/tgNotify.json` into the `tgNotify` group in `plugins/config.json`. Preserve other groups. The old file is no longer read; remove it after you verify delivery.
- **Old `tgNotify` source:** `mogu.http.post("sendMessage", ...)` no longer works. Upgrade the daemon and script together. The current example subscribes to events in `onLoad`. Back up your installed script, then compare it with the current example and merge any customizations. This change does not require renaming the `config.json` group.

## Delivery

- **Best effort and asynchronous.** Each plugin has a bounded event queue and a send queue of 64 requests served by two workers. A full queue drops the new event or request; an unsuccessful enqueue into the send queue makes `mogu.http.post` return `false`. Delivery order is not guaranteed.
- **No retries or redirects.** Each request has a 10-second timeout and a 256 KiB body limit. The daemon treats HTTP `2xx` as success without checking the Telegram response body. Other statuses, timeouts and network failures produce a short log entry without the URL or request body. Pending requests are not persisted or replayed on restart or recovery.
- **Changes apply to future turns.** Changing a plugin's source, configuration group or enabled state retires its previous delivery queue and cancels in-flight requests. It cannot recall a request the recipient already received. Notifications from turns that started before the change do not go to the new subscription. Other plugins' queues are unaffected by a change to one plugin.

## Troubleshooting

When no notification arrives, check the mogud log first: standard error when it runs in the foreground, or `journalctl --user -u mogud.service` for the [systemd user service](guide.md#systemd). A delivered request is not logged. Each failure logs one line, `mogud: notify: POST not delivered: <reason>`, without the URL or request body.

| Reason | Meaning and next step |
|---|---|
| `destination not allowed` | The host name resolved to a loopback, private or reserved address, so mogud refused to connect. The fake-IP DNS of a transparent proxy or TUN, which answers with addresses such as those in `198.18.0.0/15`, triggers this. Switch to a DNS mode that returns real addresses, or set a proxy as described below. |
| `request timed out`, `request failed` | The request did not finish within 10 seconds, or hit another network error such as a failed DNS lookup, a reset connection or a failed TLS handshake. A common cause is a host that reaches Telegram only through a proxy; see below. |
| `HTTP status <code>` | The request reached Telegram and was refused. Check `tg_token` and `tg_chat`, and that the bot has received `/start` or joined the target group. |

No `mogud: notify:` line means that no request failed, not that one was sent: a `2xx` answer is not logged, and neither is an event the plugin did not send. Check that the plugin is enabled, that `tg_token` and `tg_chat` are set and name the chat you are watching, and that you reloaded after changing them. Turns that started before the change took effect are not notified.

### Reaching Telegram through a proxy

mogud connects to Telegram directly and **does not read `HTTPS_PROXY`, `ALL_PROXY` or other environment variables**. A proxy resolves the host name and connects on mogud's behalf, so mogud cannot check that the connected address is public, and it never uses one on its own. If this host reaches Telegram only through a proxy, you have three options:

- **Name the proxy explicitly.** Add `"pluginHttpProxy": "http://127.0.0.1:7890"` to [`mogud.json`](guide.md#mogudjson) (use your proxy's address; `http`, `https`, `socks5` and `socks5h` are supported, credentials are not), then restart mogud. Every plugin's HTTP requests then go through that proxy. The cost is a weaker address check: the proxy resolves the host name and connects, so mogud no longer checks the connected address and no longer refuses a name that resolves to a loopback or private address. The URL must still be `https://` and Telegram's TLS certificate is still verified: a proxy that only tunnels the connection sees neither the token nor the message text, but one that inspects TLS with a certificate authority this host trusts sees both. Name only a proxy you trust; `pluginHttpProxy` under [`mogud.json`](guide.md#mogudjson) has the full description.
- **Use a transparent proxy or TUN.** This needs no configuration change, but DNS must return real public addresses; fake-IP mode is refused and logged as `destination not allowed`.
- **Use another host.** Run mogud on a host that reaches Telegram directly.

## Event format

`e.payload` is one v1 event object. See [event.go](../internal/daemon/plugin/notify/event.go) for the types and size limits.

```json
{
  "version": 1,
  "id": "3c5c3a401de90b04267d183f964a2b85",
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
    "output": "Optimized; related tests pass.",
    "durationMs": 126000
  }
}
```

| Field | Type | Description |
|---|---|---|
| `version` | number | Format version, currently `1`. |
| `id` | string | Unique event ID. |
| `event` | string | Event type, see below. |
| `timestamp` | number | When the event was produced, Unix milliseconds. |
| `source.name` | string | Hostname of the daemon's host, to tell machines apart. |
| `backend` | string | Agent backend, e.g. `pi` or `codex`. |
| `session.logicalId` | string | Mogu session ID of the session that ran, if any. A handoff to another backend may create a new target session. |
| `session.title` | string | Session title, when known. |
| `session.project` | string | Project name, when known. |
| `session.cwd` | string | Session working directory. |
| `model.provider`, `model.id`, `model.thinking` | string | Model provider, model ID and thinking level, when the backend reports them. |
| `turn.input` | string | The user's input for this turn. |
| `turn.output` | string | The agent's final reply (`turn.completed` only). |
| `turn.durationMs` | number | Turn duration in milliseconds. |
| `questions[]` | array | `input.required` only: `question` (string), `options` (array of strings), `multiSelect` (boolean). |
| `approval` | object | `approval.required` only: `type`, `title`, `description` (strings). |
| `error` | object | `turn.failed` only: `type`, `message` (strings). |

Handle absent optional fields as `nil` in Lua; omitted `multiSelect` means false. Free-form questions have no `options`, and oversized events can lose trailing questions or options. The daemon clips long text with an ellipsis (at most 32 KiB per field and 256 KiB per event).

The payload excludes reasoning traces, full tool arguments and results, credentials from configuration, system prompts and the history prefix from a backend handoff. Codex confirmations can include the backend's reason; approval choice lists omit the description to avoid disclosing commands or hostnames.

Ignore unknown fields and event types. They can be added without changing the version. Treat `error.type` and `approval.type` as descriptive values rather than an exhaustive list.

## Events

| Event | When |
|---|---|
| `turn.completed` | The main session's turn finished and the result is confirmed. |
| `turn.failed` | The backend confirmed the main session's turn failed. |
| `turn.cancelled` | The user aborted the turn. |
| `input.required` | The agent is waiting for an answer to a question or questionnaire. |
| `approval.required` | The agent is waiting for an operation or permission to be approved. |

Rules:

- A turn event fires once, after the whole turn settles. Individual tool calls, internal model steps, automatic retries and steering never fire on their own. Worker subtasks belong to the main agent's turn and do not notify separately.
- When the result cannot be confirmed (for example the backend exits abnormally), no turn-end event fires.
- `input.required` and `approval.required` fire once per request that needs a manual answer. Approvals handled automatically under [directory or global trust](protocol.md#5-answer-dialogs), settings dialogs and internal UI interactions do not fire. Several clients, reconnects and reopening a session do not repeat events.

### turn.failed

```json
{
  "version": 1,
  "id": "0d6c4e1f8b2a4c7e5dee068937add348",
  "event": "turn.failed",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "codex",
  "session": { "logicalId": "session-id", "title": "Fix CI", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "id": "gpt-5-codex" },
  "turn": { "input": "Fix the failing CI job", "durationMs": 42000 },
  "error": { "type": "turn_failed", "message": "The backend reported a failed turn." }
}
```

### turn.cancelled

```json
{
  "version": 1,
  "id": "6a9f2d0c1b3e4f58d619990ba0f55a07",
  "event": "turn.cancelled",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "pi",
  "session": { "logicalId": "session-id", "title": "Refactor the parser", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "provider": "anthropic", "id": "claude-sonnet-4", "thinking": "medium" },
  "turn": { "input": "Refactor the config parser", "durationMs": 15000 }
}
```

### input.required

```json
{
  "version": 1,
  "id": "9b1e7c3a5d2f4e60ab210f6e6b4945c0",
  "event": "input.required",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "pi",
  "session": { "logicalId": "session-id", "title": "Release plan", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "questions": [
    { "question": "Which environment should be updated?", "options": ["staging", "production"] },
    { "question": "Which checks should run?", "options": ["unit tests", "lint", "e2e"], "multiSelect": true }
  ]
}
```

### approval.required

```json
{
  "version": 1,
  "id": "3c8d1f6e0a2b4d97e345db50fa8b8f00",
  "event": "approval.required",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "codex",
  "session": { "logicalId": "session-id", "title": "Clean the build", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "id": "gpt-5-codex" },
  "approval": {
    "type": "commandExecution",
    "title": "Run command once",
    "description": "Remove old build output before rebuilding"
  }
}
```
