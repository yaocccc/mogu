# The Mogu Protocol: Write Your Own Client

[简体中文](protocol.zh-CN.md) · [Back to README](../README.md) · [User guide](guide.md) · [Roadmap](roadmap.md)

Mogu is **protocol-first**. The daemon `mogud` exposes everything it can do through one documented protocol: JSON messages over a WebSocket. Any program that speaks it is a full Mogu client: a terminal UI, a web page, a mobile app, an editor plugin, a script, a chat bot, or anything else you can think of.

The official terminal client `mogu` is just one implementation. It has no private channel to the daemon: it uses exactly the methods and events described here, and it imports the same [`internal/proto`](../internal/proto/proto.go) definitions any Go client could copy. You do not need Go, an SDK or any code from this repository: a WebSocket library and a JSON parser are enough.

> **Status:** protocol version **1**. The project is early, and the protocol will keep growing, but only in backward-compatible ways (see [Compatibility](#compatibility)). No SDKs or bindings for other languages exist yet.

**Source of truth.** This page explains the protocol and how to use it. Exact field lists live in the source: [internal/proto/proto.go](../internal/proto/proto.go) (methods, events, parameters, results, error codes), [internal/proto/apply.go](../internal/proto/apply.go) (reference patch logic), and [internal/view/view.go](../internal/view/view.go) and [internal/view/dashboard.go](../internal/view/dashboard.go) (display data). JSON field names in those files are the wire names. A table of every method and event is in the [user guide](guide.md#protocol-overview).

## A complete example

[examples/minimal-client/main.go](../examples/minimal-client/main.go) is a working client in about a hundred lines. It imports nothing from this module, only the Go standard library and a WebSocket library. It connects, checks the protocol version and lists running sessions:

```sh
# terminal 1
bin/mogud
# terminal 2: pair this client (see "Pairing"), then use its device credential
export MOGU_URL=ws://127.0.0.1:8765/ws
export MOGU_TOKEN=mogu_dev_...   # the paired device credential; keep it out of shell history
go run ./examples/minimal-client
```

Example output:

```text
mogud 0.1.0 on myhost (protocol 1)
1 running session(s)
  X5NDXAJYEVRMMM4NLDID6D7MYS  idle     Fix the login bug  (/home/me/project)
```

## Connecting

| Endpoint | Auth | Purpose |
| --- | --- | --- |
| `GET /ws` | device credential | The protocol. One WebSocket per client connection |
| `GET /pair` | PIN in the first frame | Pairing: obtain a device credential |
| `GET /healthz` | none | Liveness check: `{"ok":true,"protocol":1,"auth":1}` |

The daemon listens on loopback, `127.0.0.1:8765` by default, and optionally on literal private IPv4 addresses (`mogud --listen`, comma separated). From another machine, connect with `wss://` through a trusted TLS reverse proxy, with `ws://` through an SSH tunnel to a loopback address, or, on a trusted private network only, with plain `ws://` to the daemon's private IPv4 address (unencrypted: the PIN, the credential and all traffic can be read or altered on that network). Never send a PIN or credential over plain `ws://` to a public address or a host name, and do not follow redirects. Authenticate at the WebSocket upgrade with a paired device credential (`mogu_dev_…`), either:

- an `Authorization: Bearer <credential>` header (preferred), or
- from browsers, which cannot set headers, the WebSocket subprotocol list `mogu.v1, mogu.auth.<credential>`; the daemon selects only `mogu.v1` and never echoes the credential.

URL query tokens are not accepted, and neither is the daemon's private token. A missing, wrong or revoked credential gets HTTP `401`; revoking a device also closes its open connections. There is no other handshake: once the WebSocket is open you can send requests.

**Pairing.** The host opens a window (`mogud --pair`, or `mogud pair open`) that shows a seven-digit, single-use PIN valid for at most two minutes. The client opens `GET /pair` (same prefix as `/ws`, last path segment `pair`) and sends one text frame `{"version":1,"invite":"<PIN>","label":"<device name>"}`. On a matching PIN the daemon replies `{"version":1,"state":"pending","check":"123456","expiresAt":<ms>}`; show the check code to the user, who compares it with the host and approves there. The same connection then receives `{"version":1,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}`. Any other outcome (wrong PIN, five wrong PINs in total, host cancel, expiry, disconnect) is `{"state":"failed"}` or a closed connection, without a reason. Accept `approved` only after `pending` on the same connection. The authoritative definitions are in [internal/proto/pairing.go](../internal/proto/pairing.go).

**Where the URL and credential come from.**

- A client on another machine (and any browser) gets its credential by pairing; the user supplies the URL. The official client reads `MOGU_URL` and `MOGU_TOKEN` (the device credential); doing the same keeps your client familiar. See [Pairing](guide.md#pairing).
- Local clients of the official TUI do not pair: they use the private Unix socket `<state dir>/daemon.sock` (mode `0600`) with the daemon's private token, both found in the discovery record `<state dir>/daemon.json` (mode `0600`, fields `pid`, `url` (first loopback listen address), `urls` (all listen addresses; absent in records of older daemons), `socket`, `token`, `agentDir`, `startedAt`; see `Endpoint` in [proto.go](../internal/proto/proto.go)). The private token is accepted only on that socket, never over TCP. The file is removed when the daemon exits cleanly.

**Message size.** Snapshots of long sessions can be several megabytes; raise your WebSocket library's read limit (the official client allows 128 MiB). The daemon accepts incoming messages up to 16 MiB.

## Messages

Every message is one JSON text frame with one of three shapes (`Frame` in proto.go):

```text
client -> daemon   request    {"id":N,"method":"...","params":{...}}
daemon -> client   response   {"id":N,"result":...}   or   {"id":N,"error":{"code":"...","message":"..."}}
daemon -> client   event      {"event":"...","data":{...}}
```

- **Requests.** The client picks `id`s: start at 1 and keep them unique on the connection. Send `"params":{}` for methods without parameters.
- **Responses.** Every request gets exactly one response with the same `id`, either `result` or `error`. A method with no result returns `"result":{}`. Responses are not necessarily in request order, and events may arrive between a request and its response, so match responses by `id`.
- **Events.** Pushed by the daemon, never answered. Tell them apart from responses by the `event` field.

A real exchange with a daemon (paths shortened):

```json
{"id":1,"method":"daemon.info","params":{}}
{"id":1,"result":{"version":"0.1.0","protocol":1,"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

### Ordering

Frames sent to one connection are totally ordered and consistent with the daemon's state. A response that carries a snapshot is sent before any patch produced after that snapshot, and the patches of one session carry consecutive revision numbers. A client that falls too far behind is disconnected; reconnecting and subscribing again is always safe.

## Version check

Call `daemon.info` first and compare `protocol` with the version you implement (currently `1`). The version only changes for incompatible changes; within a version, the daemon may add methods, events and fields at any time. `now` is the daemon's clock (Unix milliseconds), useful for countdowns when client and daemon clocks differ. `/healthz` also reports the protocol version without authentication.

## Typical client flow

### 1. Discover

- `sessions.live`: sessions that are running on the daemon now (they have an agent process).
- `sessions.list` `{"cwd":"...","limit":N}`: session history on disk, newest first; both fields optional.
- `projects.list`: named project directories, pinned projects first, then most recently used first (`lastUsed` descending; equal values keep the stored order). Every `projects.*` reply and `projects.changed` uses this order; it is only the order of the list sent, not of the stored file. `sessions.dirs`: recently used directories.

Global events keep these lists fresh without polling: `sessions.live` (full replacement), `sessions.changed` (history changed; call `sessions.list` again) and `projects.changed` (full replacement).

### 2. Get a session handle

Sessions are addressed by a **handle** (`SessionInfo.session`), a string chosen by the daemon and valid for that daemon's lifetime.

- `session.new` `{"cwd":"/abs/dir"}` starts a new session (optional `provider`, `modelId`, `thinking`). Clients usually keep a new session as a local draft and call this only when the user sends the first message.
- `session.open` `{"file":"/abs/path.jsonl"}` opens a session from history; opening the same file twice returns the same handle.

Both return `{"session":{...SessionInfo...}}`. A session opened from history is first a read-only view of the file (phase `cold`); the first write-like request starts the agent.

### 3. Subscribe and follow

`session.subscribe` `{"session":"<handle>"}` returns a **Snapshot**: the full state at one revision. Abbreviated (`…` marks omitted content):

```text
{"id":4,"result":{
  "revision":3,
  "meta":{"session":"X5ND…","title":"Fix the login bug","cwd":"/home/me/project","phase":"live","status":"idle","busy":false,
          "model":{"id":"fixture-model","provider":"test","contextWindow":200000},"thinking":"medium",
          "stats":{…},"working":{…},"messageCount":7, …},
  "items":[{"id":"e0/0","role":"user","text":"Hello","messageIndex":1}, …]
}}
```

`meta` is `SessionMeta` (status, model, queues, pending dialogs, plan, Git status and more); `items` is the transcript as display items (`view.Item`). After that, the daemon sends `session.patch` events, each moving the snapshot from `revision - 1` to `revision`. Apply a patch in this order:

1. If `revision` is not your revision + 1, stop and **subscribe again**.
2. `meta`, if present, replaces your meta wholesale.
3. `items`, if present, replaces the tail of the transcript: `items[start:] = items.items` (an empty list truncates).
4. `deltas` append streamed text to existing items: `items[index].text += text`, `items[index].thinking += thinking`. If the item at `index` does not have the given `id`, **subscribe again**.

Patches seen during a streaming reply (from a real daemon, handle shortened):

```json
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":9,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

[`Snapshot.Apply`](../internal/proto/apply.go) is the reference implementation, about 40 lines you can port to any language. Resubscribing is always correct: it returns a fresh snapshot.

**Paged history.** Without `maxBytes`, subscriptions still return the full snapshot. To fetch just the latest items, send e.g. `{"session":"X","maxBytes":65536}`. This budgets encoded transcript items, not metadata or the entire WebSocket message. Snapshot `itemBase` is the absolute index of the first returned item (default 0). An older daemon may return the full snapshot instead.

- At the top of the loaded history, call `session.history` with `{session,before,revision,maxBytes}`, using the current base as the exclusive `before`. The result `{revision,itemBase,items}` covers exactly `[itemBase,before)`. Prepend it only if the session, revision and boundary still match. A stale revision conflicts: discard the page rather than mixing revisions. At base 0 there is no earlier page.
- An item too large for a page is represented by a placeholder with `deferredBytes`. To load it on demand, call `session.itemChunk` with `{session,index,revision,offset}` (absolute item index; start at byte offset 0). Each reply is `{revision,data,next,done}`. Base64-decode each `data` separately, append the bytes and use `next` as the next offset until `done`. Parse the assembled item JSON only then; never combine chunks from different revisions.
- Patch indices remain absolute; for a loaded item subtract the current base before indexing the local array. On `windowReset: true`, resubscribe with the same byte budget instead of applying the patch. Clients may hold different amounts of history at the same revision.

### 4. Act

| Method | Params | Effect |
| --- | --- | --- |
| `session.prompt` | `{"session","text","images"?,"behavior"?}` | Send a message. While the session is busy, `behavior` is `"steer"` (default, interrupt at the next boundary) or `"followUp"` (wait for the run to end) |
| `session.abort` | `{"session"}` | Stop the current run |
| `session.dequeue` | `{"session"}` | Take back queued steering and follow-up messages |
| `session.compact` | `{"session","instructions"?}` | Compact the context |
| `session.models` / `session.setModel` | `{"session"}` / `{"session","provider","id"}` | List / choose the model |
| `session.thinkingLevels` / `session.setThinking` | `{"session"}` / `{"session","level"}` | List / choose the thinking level |
| `session.commands` | `{"session"}` | Slash commands the agent offers |

Progress is reported through patches, not through the response. Patches can arrive before the response to the request that caused them.

### 5. Answer dialogs

Extensions running in the agent can ask the user something. Pending questions appear in `meta.dialogs` (`Dialog`: `id`, `method` = `select` | `confirm` | `input` | `editor`, `title`, `message`, `options`, `timeoutMs`, …). Answer with `session.dialog`:

```json
{"id":9,"method":"session.dialog","params":{"session":"X5ND…","dialog":"<dialog id>","value":"Option A"}}
```

Use `value` for `select`, `input` and `editor`, `confirmed` (`true`/`false`) for `confirm`, or `"cancelled":true` for any dialog. Any subscribed client may answer; the first answer wins and the dialog disappears from everyone's `meta.dialogs`. `session.notify` and `session.editor` events carry extension notifications and "set the input text" requests. A `session.notify` (`session`, `level` = `info` | `warning` | `error`, `message`) for a known extension fact may also carry an optional `code` and `params` holding only the values that code needs (for example `{"code":"filter.redacted","params":{"path":"…"}}`), so a client can word it in its own language. `message` is always present (currently in Chinese) and is the fallback for a missing or unknown `code`; values inside `params` (names, paths, reasons, messages) are shown as they are. The codes are listed in `internal/view/notice.go`; new ones may be added without a protocol version change.

### 6. Leave

- `session.unsubscribe` `{"session"}`: this client is done with the session (it closed its tab). When the last subscriber leaves, an idle session is stopped; a busy one keeps running in the background until it has been idle for the daemon's idle timeout.
- `session.close` `{"session","force"?}`: stop the agent for **every** client. A busy session needs `"force":true`.
- Dropping the connection is not an unsubscribe. Running sessions wait for the idle timeout, so a client can reconnect, call `session.open` again with the file, and subscribe.
- The `session.closed` event means the handle is gone (for example the session was deleted). If a later request returns `not_found`, open the session again by its file.

### 7. Worker task conversations

A Worker tool item (`toolName` `worker`, `details.kind` `worker-ui`) lists its tasks in `details.tasks`; a task that saved a recording has `transcript: {"version":1,"id":"<uuid>"}`. `session.workerTranscript` returns that task's own conversation as ordinary display items, the same `view.Item` blocks as the session transcript (the history the task inherited from its fork is left out). Address the task by recording id, or by the Worker item's `toolId` and the task's `index`:

```json
{"id":10,"method":"session.workerTranscript","params":{"session":"X5ND…","id":"<uuid>"}}
{"id":11,"method":"session.workerTranscript","params":{"session":"X5ND…","toolId":"call_1","task":0,"revision":42}}
```

The result has `id`, `revision`, `items` (absent when empty), `omitted` (leading items left out to keep a reply below about 8 MiB), `model` (the task's model, such as `provider/id`), `busy` (the task is producing records), `ended` (no further records are expected), `status` (the recording's terminal status as Worker reports it) and `incomplete`, `reason`, `error` (see below).

- **Polling.** While `ended` is `false`, ask again (for example every 500 ms) with the last `revision`. If nothing changed the reply is only `{"id","revision","unchanged":true}` plus the current `busy` and `ended`. Revisions are unique within one daemon run. All clients share one read of a recording, at most about four reads a second; a finished recording is not read again.
- **Only the session's own recordings.** The daemon accepts only recording ids that a Worker item in the session's current transcript declares; any other id is `not_found`. Clients never send or receive file paths: the daemon reads recordings through the running agent's extension bridge (`worker.transcript` of the optional Worker and pi-ui extensions), never from disk.
- **No agent is started.** Without a running agent the request fails, and a recording read earlier is dropped once its agent stops.
- **Incomplete recordings.** `incomplete:true` means the recording ended without a complete terminal record, the task ended without one, or a read failed after content was shown. Only in the last case `reason` is set (one of the reasons below); `error` is the backend's untranslated detail, if any.

Failures use code `unavailable` and a machine-readable `reason` in the error object, for example `{"code":"unavailable","message":"…","reason":"missing"}`. Use `reason` to explain the cause in your own language; `message` is an untranslated detail:

| `reason` | Meaning |
| --- | --- |
| `not_live` | The session has no running agent; nothing was started |
| `unsupported` | The agent lacks the extension bridge or the Worker reader |
| `not_recorded` | The task saved no recording (only when addressed by `toolId` and `task`) |
| `missing` | The recording is gone or was cleaned up |
| `denied` | The agent may not read the recording |
| `invalid` | The descriptor, the reply or the records are malformed |
| `failed` | The read failed or timed out; asking again retries after about 2 s |

### 8. Fork from a turn

`session.fork` copies a session's conversation up to the end of one turn into a new session file, the way pi-goui's "fork from this turn" does. Name the turn by its user message: `entry` is that message's item `id` from the transcript (the part before `/` is enough).

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

The fork holds the current branch through the turn's reply and tool results, stopping before the next user message. It is written next to the source file (mode `0600`, never overwriting a file), its header has `parentSession` (the source path) and the `piGouiFork` mark, and it is named `[n]<source name>` with `n` counting up within the project. The source session is not changed: its file is only read, nothing is sent to its agent besides `get_entries`, and a running turn keeps running. No agent is started and no handle is returned. The result is `{"file","nativeId","name","cwd","parentFile","turn"}` (`turn` counts from 1); open it with `session.open`. Every connection also gets `sessions.changed`, and `sessions.list` shows the fork with `parentFile`.

A running session is read through its agent, so earlier turns can be forked while a later one streams. A session without a running agent is read from its file under a short writer lease. A session written by another process fails with `read_only`. Other failures use code `unavailable` with a `reason`:

| `reason` | Meaning |
| --- | --- |
| `fork_busy_turn` | That turn is still running (the last turn can be forked once the session is idle) |
| `fork_incomplete_reply` | The turn's reply did not finish: an error, an abort or a tool call without a result |
| `fork_changed` | The conversation changed while reading; choose the turn again |
| `fork_no_turn` | `entry` is not a user message of this session |
| `fork_failed` | Reading the source or writing the new file failed; `message` has the detail |

## Other subscriptions and data

These do not need a session:

- **Dashboard.** `dashboard.subscribe` returns the full current statistics (`view.Dashboard`) at once; after that, `dashboard.changed` events carry full replacements to subscribed connections only. `dashboard.unsubscribe` stops them. Both are idempotent, per connection. `revision` only compares within one daemon lifetime, so subscribe again after reconnecting.
- **Plan usage.** `usage.plans` returns the daemon host's plan quotas; `usage.changed` is sent to all connections when they change.
- **Codex fast mode.** `fast.get`, `fast.set` and the `fast.changed` event.
- **Daemon host helpers.** `models.preview`, `fs.dirs` (directory completion), `fs.files` (`@file` completion: by `session`, or by `cwd` when `session` is empty for a draft; never starts Pi), `fs.git` (work tree summary).
- **Projects and history.** `projects.add`, `projects.use`, `projects.rename`, `projects.pin`, `projects.delete`, `sessions.rename`, `sessions.delete`.

Ignore any of these if your client does not need them. A script that only sends prompts can skip all of them.

## Errors

| Code | Meaning | What to do |
| --- | --- | --- |
| `bad_request` | Invalid parameters | Fix the request |
| `unknown_method` | The daemon does not know the method | Treat the feature as unavailable (for example, an older daemon) |
| `not_found` | Unknown handle, dialog or file | For a session handle: `session.open` the file again |
| `busy` | The session is running | Retry with `force`, or abort first |
| `read_only` | Another Mogu daemon holds the session's write lock | Show the session read-only |
| `backend` | The agent rejected the command or failed | Show the message |
| `unknown` | **The outcome is unknown** (timeout, agent exited) | **Never retry automatically**: the action may already have happened. Let the user decide |
| `internal` | Daemon bug | Report it |
| `shutting_down` | The daemon is stopping | Reconnect later |
| `unavailable` | The requested data cannot be provided; the error's optional `reason` says why (see [Worker task conversations](#7-worker-task-conversations) and [Fork from a turn](#8-fork-from-a-turn)) | Explain `reason`; do not treat it as a failed action |

## Compatibility

The protocol is a public contract for third-party clients:

- **It only grows.** New methods, events and fields are added in backward-compatible ways. Existing names and meanings do not change within a protocol version.
- **Ignore what you do not know.** Clients must ignore unknown fields and unknown events. That is what lets the daemon add features without breaking your client.
- **Optional fields may be missing.** Many fields are omitted when empty; treat a missing field as its zero value.
- **Incompatible changes bump the version.** Only then does `proto.Version` (and `protocol` in `daemon.info`) change.

## What belongs to the client

- **Presentation state is yours:** which sessions are open as tabs, drafts not sent yet, scroll positions, layout, theme and other preferences. The daemon does not track them.
- **Everything else comes from the daemon over the protocol.** A client never reads files on the daemon host and never starts agents. It may run on a different machine, and the official client works the same way.
- **A device credential is powerful.** Anyone holding it can make the daemon run the agent and its tools (read and write files, run commands) as the daemon user. Store it like a password, and do not log it or put it in URLs that end up in logs. Dashboard subscribers also see aggregate statistics for every project on the daemon host.
- **No built-in TLS.** The daemon speaks plain `ws://` on loopback and, optionally, on literal private IPv4 addresses (trusted private networks only). For other remote use, put it behind a trusted TLS reverse proxy (then use `wss://`) or an SSH tunnel, and pair the client.
