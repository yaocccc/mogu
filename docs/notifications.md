# Notifications (Telegram)

[简体中文](notifications.zh-CN.md) · [Documentation](README.md) · [Lua plugins](guide.md#lua-plugins-trial) · [Plugin source](../examples/plugins/tgNotify.lua)

`mogud` can send you a Telegram message when a session needs you: a turn finished, failed or was aborted, or the agent is waiting for an answer or an approval. The daemon raises the notification itself, so it is sent even when no TUI or WebUI is connected and the session finishes in the background. Pi, Codex and future backends share one event format.

Notifications come from the `tgNotify` [Lua plugin](guide.md#lua-plugins-trial) ([examples/plugins/tgNotify.lua](../examples/plugins/tgNotify.lua)). Mogu only provides the standard events and a generic HTTP `POST`; the plugin subscribes to events, validates its own settings, decides whether to send, builds the message and the Telegram URL and request body, and queues the request with `mogu.http.post`. Only two settings are needed: `tg_token` and `tg_chat`.

> **Privacy warning.** Messages contain session content: your input, the agent's final reply, questions and approval descriptions, and they pass through Telegram's servers. The daemon masks common credential patterns, but arbitrary secrets in your text may still be sent. Send only to a private chat, group or channel you control.

## Configuration

1. **Create a bot**: talk to [@BotFather](https://t.me/BotFather) in Telegram and send `/newbot` to get a bot token (like `123456:ABC-DEF…`). The token is the bot's password: never paste it into chats, logs, screenshots or repositories.
2. **Find the chat ID**: first send `/start` to the new bot from the private chat that should receive notifications (a bot cannot message a user who never talked to it); for a group, add the bot and post a message in the group. Then open `https://api.telegram.org/bot<token>/getUpdates` in a browser and read `message.chat.id` from the result (positive for private chats, negative for groups, e.g. `-1001234567890`). A public channel can also be given as `@channelusername` once the bot is a channel admin.
3. **Install the plugin** (copy only when the destination does not exist; never overwrite your copy):

   ```sh
   install -d -m 0700 ~/.config/mogu/plugins        # or <state-dir>/plugins
   dest=~/.config/mogu/plugins/tgNotify.lua
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/tgNotify.lua "$dest"
   fi
   ```

4. **Write the plugin configuration**: all plugins share one private file, `<state-dir>/plugins/config.json` (rules under **Configuration** in the [guide](guide.md#lua-plugins-trial)), grouped by plugin ID. Add or edit the `tgNotify` group and keep the other plugins' groups:

   ```sh
   umask 077 && $EDITOR ~/.config/mogu/plugins/config.json   # or <state-dir>/plugins/config.json
   ```

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:ABC-DEF1234ghIkl-zyx57W2v1u123ew11",
       "tg_chat": "-1001234567890"
     }
   }
   ```

5. **Enable the plugin**: switch on `tgNotify` under **Plugins** in the TUI's `/setting`; or add `"tgNotify"` to the `plugins` list in `mogud.json` (see the [guide](guide.md#mogudjson)) and run `/reload` in a client (or send `SIGHUP`, or restart the daemon):

   ```json
   {
     "plugins": ["tgNotify"]
   }
   ```

| Field | Description |
|---|---|
| `tg_token` | Bot token, digits followed by `:` and a sequence of letters, digits, `_` or `-`. The plugin puts it into the request URL. |
| `tg_chat` | Recipient chat ID: an integer (`123456789`, `-1001234567890`), the same as a string, or `@channelusername`. Write large IDs as strings. |

The settings are ordinary plugin configuration: the plugin reads its own group through `mogu.config` and checks it itself. If there is no `config.json`, no `tgNotify` group or both values are empty strings, the plugin loads but subscribes to nothing and sends nothing. A wrong value (for example a malformed token or chat ID, or an extra key) makes only `tgNotify` fail to load, without echoing the value; other plugins are unaffected. A `config.json` with an invalid structure, JSON or permissions still makes `/reload` fail for every plugin and stops `tgNotify`'s requests. Run `/reload` after changing `config.json` or the plugin source; disable the plugin to turn notifications off.

Other plugins cannot read the `tgNotify` group. Clients can only enable or disable `tgNotify`; the client protocol does not let them read or change the token or chat ID.

### Customizing messages

The example uses Telegram HTML. The first line shows status, project and elapsed time. The title is omitted if it repeats the input. The input goes in an expandable quote and the reply is the main text. When editing the template, insert dynamic text with `add`: it clips at a UTF-8 boundary before escaping `<`, `>` and `&` so session content cannot become markup. The minimal example below sends plain text.

All Telegram logic is Lua; edit your installed `tgNotify.lua` directly. Remove an event from its subscriptions to stop notifying for it; change `message(e)` to adjust wording, fields or filters. The core structure is (validation of `tg_token` and `tg_chat` omitted here; keep it in your copy):

```lua
return {
  id = "tgNotify",
  setup = function(mogu)
    local c = mogu.config -- this plugin's own group
    if (c.tg_token or "") == "" and (c.tg_chat or "") == "" then return end
    local url = "https://api.telegram.org/bot" .. c.tg_token .. "/sendMessage"
    local function send(e)
      if not e.payload then return end
      mogu.http.post(url, { json = {
        chat_id = c.tg_chat,
        text = "✅ " .. (e.payload.session.project or "") .. " finished",
      } })
    end
    mogu.on("turn.completed", send, { payload = true }) -- only completion notices
  end,
}
```

- `mogu.on(name, fn, { payload = true })` subscribes to one event with its content: during that callback `e.payload` is the standard v1 event described in [Event format](#event-format), as a Lua table. Without `{ payload = true }` the callback gets only `event`, `backend` and `logicalId`.
- `mogu.http.post(url, { json = table })` queues one JSON `POST` to the URL the plugin built, here the [Telegram `sendMessage`](https://core.telegram.org/bots/api#sendmessage) address with fields such as `chat_id`, `text`, `parse_mode`, `link_preview_options` or `disable_notification`. Telegram limits `text` to 4096 characters; the example truncates it. The general rules (public `https://` URL only, one request per callback with `e.payload`, no response, retry or redirect) are under **HTTP** in the [guide](guide.md#lua-plugins-trial).
- The return value only says whether the request entered the send queue, not whether Telegram delivered it. `setup`, commands, rendering and `teardown` cannot send, and a function saved for later stops working once the callback returns.
- Nothing here is specific to the ID `tgNotify`: a copy under another ID with its own `config.json` group works the same way. Plugins are trusted local code that can read their group's credentials and the content of the events they subscribe to; install only a `tgNotify.lua` you have read, and never let it send the token anywhere but Telegram or write it to notices or logs.

### Migrating from earlier versions

- Earlier versions configured a generic webhook under `notify.webhook` in `mogud.json`. That entry point is gone, and a leftover `notify` key makes `mogud.json` fail validation: delete `notify` and configure `tgNotify` as above.
- Earlier `tgNotify` versions read a private `plugins/tgNotify.json`, which is no longer read: move its `tg_token` and `tg_chat` unchanged into a `"tgNotify"` group in `plugins/config.json` (if `config.json` exists, add only that group and leave the other plugins' groups alone), run `/reload`, confirm notifications work, then delete `tgNotify.json` (it contains the token).
- A previously installed `webhook` plugin (`plugins/webhook.lua`, `plugins/webhook.json`) is no longer supported: remove `"webhook"` from `plugins` and delete both files (`webhook.json` may contain credentials).
- If you forwarded to Telegram through a receiver such as a Cloudflare Worker, use `tgNotify` directly; no receiver service is needed any more.
- `tgNotify` scripts written for earlier daemons call `mogu.http.post("sendMessage", ...)` and rely on the daemon reading `tg_token`; that form no longer works. Update the daemon and the script together: compare your installed `tgNotify.lua` with `examples/plugins/tgNotify.lua` and merge the changes yourself; replace it only if you never customized it (keep a backup). The `config.json` group stays the same.

## Delivery

- Delivery is asynchronous and never blocks session execution, event handling or client responses. Events first enter the plugin VM's bounded queue; requests submitted by a callback then enter a send queue of 64 shared by two senders. Each request times out after 10 seconds and the body is at most 256 KiB. Each plugin's requests are delivered independently. Arrival order is not guaranteed; when either queue is full the new event or request is dropped (then `mogu.http.post` returns `false`).
- Any `2xx` response counts as success; any other status, a timeout or a network error is a failure. HTTP redirects are not followed.
- No automatic retries and no persistent queue. Messages still pending when the daemon exits, or produced while Telegram is unreachable, are not sent later.
- Changing a plugin's source, its `config.json` group (such as the token or chat ID) or its enabled state with `/reload` or the plugin switch cancels that plugin's queued and in-flight requests; neither they nor events of turns started before the change are delivered to the new version. Other plugins are not affected.
- On failure the daemon logs a short error that never contains the URL (which may hold the token) or the request body.

## Event format

`e.payload` is one v1 event object. See [event.go](../internal/daemon/plugin/notify/event.go) for the types and size limits.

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

Optional fields the backend cannot provide are omitted; Mogu never invents data, so handle `nil` in Lua. Long text fields are truncated with an ellipsis (about 32 KiB per text field, about 256 KiB per event); if the event is still too large, trailing questions may be dropped. A Telegram message holds at most 4096 characters, and the example plugin trims by bytes once more.

The daemon does not collect thinking content, full tool call arguments and results, credentials, system prompts, or the history prefix added on a cross-backend handoff. When a Codex confirmation provides a reason, it is used as the description. Descriptions of approval option lists are left empty so reasons cannot leak commands or hostnames. An omitted `multiSelect` means false.

The format only grows in backward-compatible ways: fields and event types may be added without a version change, so ignore unknown fields in Lua. The `type` values in `error` and `approval` are descriptive and may change or grow.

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
  "session": { "logicalId": "session-id", "title": "Refactor the parser", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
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
  "session": { "logicalId": "session-id", "title": "Release plan", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "questions": [
    { "question": "Which environment should be updated?", "options": ["staging", "production"], "multiSelect": false },
    { "question": "Which checks should run?", "options": ["unit tests", "lint", "e2e"], "multiSelect": true }
  ]
}
```

Free-form questions without fixed choices carry no `options`.

### approval.required

```json
{
  "version": 1,
  "id": "3c8d1f6e0a2b4d97",
  "event": "approval.required",
  "timestamp": 1797058800000,
  "source": { "name": "home-server" },
  "backend": "codex",
  "session": { "logicalId": "session-id", "title": "Clean the build", "project": "bitlv", "cwd": "/home/yao/code/bitlv" },
  "model": { "id": "gpt-5-codex" },
  "approval": {
    "type": "commandExecution",
    "title": "Run command?",
    "description": "Remove old build output before rebuilding"
  }
}
```
