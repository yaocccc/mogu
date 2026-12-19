# The Mogu Protocol: Write Your Own Client

[简体中文](protocol.zh-CN.md) · [Back to README](../README.md) · [User guide](guide.md) · [Roadmap](../README.md#roadmap) · [Documentation](../README.md#documentation)

Build a client in any language: the terminal UI, a web page, a mobile app, an editor plugin, a script or a bot can all use the same JSON protocol over WebSocket. The official terminal client `mogu` uses the public [`internal/proto`](../internal/proto/proto.go) definitions and has no private channel to `mogud`. You need a WebSocket library, a JSON parser and, for TCP, [transport encryption](#transport-encryption). You do not need Go or repository code. No SDKs or language bindings are available yet.

**First connection (protocol 1):**

1. [Connect and authenticate](#connecting). The TCP transport version (`auth: 2`) is separate from the JSON protocol version.
2. [Check the version](#version-check) and [negotiate features](#feature-negotiation) on every connection. Changes within protocol 1 are backward compatible; see [Compatibility](#compatibility).
3. [Discover sessions, open one and subscribe](#typical-client-flow). Before writing, read [Routed submissions](#routed-submissions) and [Errors](#errors). **If a reply is lost, look up the original operation. Do not resend automatically.**

See the [method and event index](guide.md#protocol-overview). The wire names and types live in [proto.go](../internal/proto/proto.go), [routes.go](../internal/proto/routes.go), [pairing.go](../internal/proto/pairing.go) and the display types in [view.go](../internal/view/view.go) and [dashboard.go](../internal/view/dashboard.go). [Snapshot.Apply](../internal/proto/apply.go) defines how to apply patches.

## A complete example

[minimal-client](../examples/minimal-client/main.go) uses only the Go standard library, a WebSocket library and `github.com/flynn/noise` for the encrypted TCP transport. It checks the protocol version, negotiates supported features and lists live sessions. Set `MOGU_OPERATION_ID` to look up an existing operation. It never submits a prompt. It escapes control characters in server-provided titles, paths and diagnostics before printing them to the terminal.

Start `bin/mogud` in another terminal. The sample expects an existing device credential obtained via [pairing](#connecting). It does not implement `/pair` itself. Use the credential returned to this client on approval. Neither the PIN nor the private token in `daemon.json` works here. The sample accepts `wss://` or loopback `ws://` only. From the repository root, run the following in Bash.

```bash
(
  read -rs -p 'Device credential: ' MOGU_TOKEN || exit 1
  printf '\n'
  export MOGU_TOKEN MOGU_URL=ws://127.0.0.1:8765/ws
  go run ./examples/minimal-client
)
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
| `GET /ws` | device credential, proven inside the encrypted channel | The protocol. One WebSocket per client connection |
| `GET /pair` | PIN via CPace, then encrypted | Pairing: obtain a device credential |
| `GET /healthz` | none | Liveness check: `{"ok":true,"protocol":1,"auth":2}` |

The daemon listens on loopback, `127.0.0.1:8765` by default, and optionally on literal private IPv4 addresses (`mogud --listen`, comma separated). From another machine, connect with `wss://` through a trusted TLS reverse proxy, with `ws://` through an SSH tunnel to a loopback address, or, on a private network, with `ws://` to the daemon's private IPv4 address. On TCP, both WebSocket paths always run the [encrypted transport](#transport-encryption), including over plain `ws://`; TLS or SSH add an outer layer. Do not use plain `ws://` to a public address or a host name, and do not follow redirects.

The daemon's private token is never accepted over TCP. Send no credential or PIN in the upgrade: the daemon refuses with HTTP `401` an `Authorization` header, a URL query, or any subprotocol offer other than exactly `mogu.noise.v1` (including the old `mogu.v1`/`mogu.auth.…`). Revoking a device closes its open connections. JSON requests start after the handshake below.

**Pair a device.** See [pairing.go](../internal/proto/pairing.go) for the wire types.

1. On the host, run `mogud --pair` or `mogud pair open` to display a single-use, seven-digit PIN valid for at most two minutes.
2. Open `GET /pair` (replace the final `ws` path segment with `pair`). Complete the [pairing handshake](#pairing-handshake), then send one encrypted message: `{"version":2,"invite":"<PIN>","label":"<device name>"}`.
3. On `{"version":2,"state":"pending","check":"123456","expiresAt":<ms>}`, display the check code. The user compares it with the host's code and approves on the host.
4. Accept `{"version":2,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}` **only after `pending` on the same connection**. Use the credential to connect to `/ws`.

A wrong PIN, exhausted attempts, host cancellation, expiry or disconnect yields `{"version":2,"state":"failed"}` or a closed connection, without a reason.

**Where the URL and credential come from.**

- A client on another machine (and any browser) gets its credential by pairing; the user supplies the URL. The official client reads `MOGU_URL` and `MOGU_TOKEN` (the device credential); doing the same keeps your client familiar. See [Pairing](guide.md#pairing).
- Local clients of the official TUI do not pair: they use the private Unix socket `<state dir>/daemon.sock` (mode `0600`) with the daemon's private token, both found in the discovery record `<state dir>/daemon.json` (mode `0600`, fields `pid`, `url` (first loopback listener, otherwise the first listener), `urls` (all listen addresses; absent in records of older daemons), `socket`, `token`, `agentDir`, `startedAt`; see `Endpoint` in [proto.go](../internal/proto/proto.go)). The private token is accepted only on that socket, never over TCP. The file is removed when the daemon exits cleanly.

**Message size.** Snapshots of long sessions can be several megabytes. Limits apply to each decrypted JSON message: the daemon accepts up to 16 MiB on `/ws` and 1 KiB on `/pair`; official clients accept 128 MiB and 4 KiB.

### Transport encryption

`auth` in `/healthz` versions the TCP transport (now 2); `protocol` (1) versions the JSON frames, unchanged. The local Unix socket is unchanged: private token in `Authorization`, JSON text frames, no encryption.

Offer exactly the subprotocol `mogu.noise.v1` and check that the daemon selected it. Every later message is a binary WebSocket message; never fall back to plaintext. Notation: strings are UTF-8, `||` concatenates, `HMAC` is HMAC-SHA256. Both paths use `Noise_NNpsk0_25519_ChaChaPoly_SHA256` with empty handshake payloads, so each Noise handshake message is 48 bytes (ephemeral key and tag). The daemon allows 10 s for a handshake and at most 16 concurrent `/ws` and 4 `/pair` handshakes (more get HTTP `503`).

**`/ws` (paired device).**

1. `V = SHA-256(credential)` over the whole `mogu_dev_…` string. Pick a random 32-byte `nonce`. `tag = HMAC(V, "mogu.noise.v1/lookup" || nonce)`, `psk = HMAC(V, "mogu.noise.v1/key" || nonce)`, `prologue = "mogu.noise.v1/ws" || nonce || tag`.
2. Client → `nonce || tag || msg1` (112 bytes). The daemon matches `tag` against its stored hashes; with no match it closes with code `4401`.
3. Daemon → `msg2` (48 bytes). The client sends nothing more until `msg2` authenticates.
4. The first encrypted message from the client is the credential itself (not JSON). The daemon checks `SHA-256(credential) = V` and answers the encrypted text `ok`, then rechecks the device against its current list before handling requests (a device revoked meanwhile may see `ok` and then be closed). Only after `ok` send JSON. The stored hash alone does not grant access.

Close code `4401` is unauthenticated. Report it as "credential not accepted", but never delete the credential, try another one or fall back because of it.

<a id="pairing-handshake"></a>**`/pair` (PIN).**

1. CPace over ristretto255 as implemented by [filippo.io/cpace](https://pkg.go.dev/filippo.io/cpace), with password = the raw 32 bytes of `SHA-256(PIN)`, `idA = "client"`, `idB = "daemon"`, `ad = "mogu.noise.v1/pair"`.
2. Client → `A` (48 bytes). On a complete `A` the daemon spends one of the window's 5 attempts (shared by all clients, never refunded, even if the client disconnects), then answers `B` (32 bytes).
3. The 32-byte CPace output is the Noise `psk`, `prologue = "mogu.noise.v1/pair" || A || B`. Client → `msg1` (48 bytes, no prefix), daemon → `msg2` (48 bytes). With a wrong PIN this fails and the connection closes; the transcript does not allow offline guessing.
4. The encrypted pairing JSON above follows.

**Records.** Each direction uses its Noise transport cipher (counter nonces, empty associated data). A JSON message is split into chunks of at most 65,518 bytes. Each chunk gets one leading flag byte (`1` = more follows, `0` = last) and is encrypted into one binary WebSocket message of at most 65,535 bytes. Non-final chunks must be full. Empty messages, other flags, oversize messages and failed decryption (tampering, replay, reordering, truncation) end the connection; never reuse its keys. Deliver a message only after all of its chunks authenticate.

**Protects** the PIN, credential and every frame from eavesdropping and modification on the network path, with fresh ephemeral keys per connection. **Does not protect:** traffic metadata (addresses, timing, sizes, path) or `/healthz`; a browser page whose code can be altered (for example served over plain `http://`); a credential that has already leaked, such as one sent over plain `ws://` by earlier versions (revoke it and pair again). The hashes in `paired-devices.json` authenticate the daemon: whoever holds them can impersonate the daemon to those devices and receive their credentials, so protect that file as a secret. This design has not been independently audited.

**Compatibility and upgrade.** Auth 1 and auth 2 do not interoperate in either direction, and clients do not fall back. Upgrade `mogud`, remote TUIs, the WebUI assets and custom clients together. Existing pairings keep working: credentials and `paired-devices.json` are unchanged, and the WebUI keeps its saved credentials at the same page origin and daemon address, so no pairing is needed again.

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

Each nonempty line below is a separate JSON frame. The paths are shortened.

```jsonl
{"id":1,"method":"daemon.info","params":{}}
{"id":1,"result":{"version":"0.1.0","protocol":1,"features":["logicalSessionsV1","modelRoutesV1","nativeHandoff"],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

### Ordering

Frames sent to one connection are totally ordered and consistent with the daemon's state. A response that carries a snapshot is sent before any patch produced after that snapshot, and the patches of one session carry consecutive revision numbers. A client that falls too far behind is disconnected; reconnecting and subscribing again is always safe.

## Version check

Call `daemon.info` first and compare `protocol` with the version you implement (currently `1`). The version only changes for incompatible changes; within a version, the daemon may add methods, events and fields at any time. `now` is the daemon's clock (Unix milliseconds), useful for countdowns when client and daemon clocks differ. `/healthz` also reports the protocol version without authentication.

The optional `daemon.info.buildRevision` identifies the mogud build (short Git revision, with `-dirty` for local changes). Use `protocol` and `features` for compatibility decisions. Builds without revision metadata omit the field.

<a id="logical-session-negotiation"></a>
### Feature negotiation

Read `daemon.info.features` on **every connection**. Without negotiation the daemon exposes the legacy Pi view. Request `logicalSessionsV1` to list and reopen native sessions. For routed sends, also request `modelRoutesV1` if advertised. When both are offered, send this request after `daemon.info`.

```json
{"id":2,"method":"client.enableFeatures","params":{"features":["logicalSessionsV1","modelRoutesV1"]}}
```

Wait for the reply. **Do not assume that requested features were enabled.**

- `logicalSessionsV1`: refresh `sessions.live`, `sessions.list` and `sessions.dirs` after enabling it.
- `modelRoutesV1`: use routes only when the reply confirms **both** features.

Read `filePreviewV1`, `nativeHandoff`, `pluginsV1`, `pluginActionsV1`, `pluginSettingsV1`, `pluginReloadV1`, [usageSettingsV1](#plan-usage-settings), [toolDisplayV1 and toolViewsV1](#declarative-tool-views), and [pluginBlocksV1 and the legacy pluginPanelsV1](#plugin-command-panels) directly from `daemon.info.features`. These are advertisements, not features to negotiate. They do not appear in the reply.

#### Listing and reopening sessions

`logicalId` is the persistent session ID assigned by Mogu. It differs from the backend's native ID and the temporary `session` handle. Each new session maps to a single native session on one backend instance. Legacy mixed sessions keep their IDs and members.

- **Read a row.** Look for `logicalId`, optional `parentLogicalId`, instance `source`, `availability` and per-instance `discovery` status. A mixed row combines live state across segments and takes its history title from the first. `storage_changed` means another inode replaced the original path, not that the file is `missing`.
- **Page or refresh.** Pass `next` as `cursor` with the same query. If the query or list generation changes (`unavailable/list_changed`), restart at page one. Set `refresh:true` for an asynchronous rescan. On `sessions.changed`, fetch the list again. Directory discovery is independent of pagination.
- **Reopen.** Pass exactly one of `logicalId` and `file` to `session.open`. After reconnecting, negotiate `logicalSessionsV1` again and prefer `logicalId`. Only a compatible pure Pi session can fall back to `file`; never substitute a native ID for a missing file name. Use the returned `session` as a temporary handle.
- **Read without a writer.** Listing, opening and subscribing do not acquire a writer. Unverified segment boundaries in mixed history yield `segments_unavailable` rather than a misleading transcript.
- **Hidden sessions.** With `logicalSessionsV1` negotiated, snapshots and `sessions.live` mark hidden sessions with the optional `hidden:true`. A running hidden session stays in `sessions.live`; show it only in the hidden list. Hide/restore refreshes the list and live row without stopping the writer or changing native history.

- **Indexed lists.** After negotiation, send `indexed:true` to answer from the daemon's session index and in-memory titles without waiting for native history; the default page is 20. `query` or `source` implies `indexed`. Without `indexed`, the old behavior stays: 200 rows per page and titles read synchronously. `total` counts every match of the current `cwd`, `hidden`, `query` and `source`, including `0`. The search does not cover transcript bodies, and no body text is persisted. Untitled rows get their titles in the background, at best effort: `titlesPending:true` means titles are still loading, so a search may find more after the next `sessions.changed`. Very large searches have a bounded background budget, so a title not yet loaded can be missed. The continuation also covers the filters and the matching rows; when they change, restart at page one on `list_changed`.

After negotiation, use `sessions.list {"logicalIds":["id1","id2"]}` to read summaries for up to 200 sessions across projects without opening them. Combine it only with `indexed`. The result includes only visible, non-hidden sessions. Match by `logicalId` and ignore unrelated rows in case an older daemon ignored the filter.

#### Legacy segmented history

These rules apply only to legacy mixed histories. When the ledger contains ordered segments, a negotiated reader gets one timeline through `session.subscribe`. Each block carries optional `source` (instance) and `segmentId`; changes of segment indicate a source boundary, not another user turn. Item/tool IDs are opaque and scoped to the segment. `role:"history_gap"` has `historyGap` `history_unavailable`, `handoff_unverified` or `native_tail_advanced` and does not count as a message. No raw transfer prefix is returned. `native_tail_advanced` means the native history of a sealed segment was appended externally past its fixed boundary: the transcript keeps that boundary, does not show the appended content and does not switch back to that backend. While a handoff is attempting delivery or its outcome is unknown, the source is shown only through the saved tail, never with later appends. An oversized complete subscription returns `unavailable/history_too_large`; a complete subscriber overtaken by such a reload receives `session.closed` with the same reason. Subscribe with `maxBytes`, then use `session.history` and `session.itemChunk` at that revision. Never silently treat one page as the full transcript.

#### Renaming, deleting and hiding sessions

`sessions.rename` accepts `logicalId,name`; for one native Pi history on any Pi instance it renames the native session. For a non-Pi or mixed session this changes only the Mogu alias. `sessions.delete {logicalId}` deletes that native history; `nativeDelete` signals this option on rows without `file`. The hint describes the session type, not readiness. A delete by `logicalId` cannot force past a busy run (including a legacy prompt) or unresolved operations. Refusal stops nothing: it may return `busy` or `unavailable` (for example `writer_busy` or `native_mutation_unavailable`). A delete by `logicalId` requires confirmation that the attached writer is idle. For a client that negotiated `logicalSessionsV1`, renaming or deleting the default Pi instance’s single native session by `logicalId` or `file` checks the exact member, file identity, outstanding operations and writer idleness, not legacy compatibility. `session.selectRoute` alone does not revoke that access; clients without negotiation remain subject to the legacy restrictions. Only deletion by `file` can force a legacy prompt to stop; it cannot bypass outstanding routed operations.

With `logicalSessionsV1`, `sessions.delete` can permanently remove an entry for a single native Pi session whose `.jsonl` is missing. For a confirmed missing session, the list omits the old path and signals deletion by `logicalId` with `nativeDelete`. Use `archivedId` for a still-archived session. A cached `file` for the default Pi instance can clear a missing entry only if it uniquely identifies an unarchived session. The original instance must verify the original storage root and confirm the file is absent. A list status, an unreachable root, a symlink, a replacement file or a permission error is not proof of absence. A writer or outstanding operation blocks deletion even with `force`. Success records permanent deletion in the index, retaining ownership and receipts without deleting any files.

To delete **only if still archived** after negotiating `logicalSessionsV1`, send `sessions.delete {"archivedId":"…"}` for each confirmed row, using its `logicalId` as the value. Omit `file`, `logicalId` and `force`. The daemon checks the archive state again under the same reservation used by `sessions.restore`; a visible row returns `unavailable/delete_changed`. All normal native deletion checks and `deleteAll` confirmation requirements still apply. Older daemons ignore `archivedId` and reject the unaddressed request. Never retry with a different address.

For a Codex or mixed session with `deleteAll` in its summary or metadata, explicitly confirm permanent deletion of **every native history and all Codex-spawned descendant threads**. Then send `sessions.delete {"logicalId":"…","deleteAll":"…"}` with the exact value from the selected row. Omit `file`. The selected route does not determine the scope. Without confirmation these sessions still return `unavailable/hide_only`. If membership changes, refresh and confirm again after `delete_changed`.

The daemon verifies ownership, idleness and pending operations before deleting anything. It deletes each native member once even if several segments use it. Cross-backend deletion has no rollback. An older Codex without deletion support returns `hide_only` if nothing was deleted. `delete_referenced` means Codex refused removal because a fork or attached thread still references this history. In both cases, ask separately before hiding. After `delete_partial`, refresh and confirm again to delete the remaining members. After `delete_unknown`, inspect native history and never retry automatically. A partial or uncertain result can close the old handle with `session.closed` reason `history_changed`. Successfully deleted groups disappear from both regular and hidden lists.

`sessions.hide` and `sessions.restore` take `logicalId`; query `sessions.list({"hidden":true})` to find hidden rows. Hiding does not delete native files. Unnegotiated clients cannot open or mutate a mixed member by reusing an earlier Pi file or handle.

#### Handoff disclosure

When `daemon.info.features` advertises `nativeHandoff`, negotiate the usual `logicalSessionsV1` and `modelRoutesV1` on each connection. Stage selections in the tab. Send `localRoute:true`, `routeId`, optional `thinking` and the current `expectedSelectionVersion` in `session.submit`. Local routes are independent of the shared selection version. Requests without `localRoute` still check the shared selection set by `session.selectRoute`. Use the older protocol when the advertisement is absent.

Stay on the same handle for a same-instance send. A cross-instance `next` creates a separate native session. Its first user message contains the public history in Markdown and the current request; render it as an ordinary message.

1. Read the receipt for the original `operationId`. Its `logicalId` identifies the source, `targetLogicalId` the destination. **Only the initiating tab** follows the destination using `session.open` and `session.subscribe`.
2. Approval may be needed before the submit reply. If a `send_attempting` event identifies the destination, subscribe provisionally. Send approvals and stops to the actual destination handle. Return to the source on definite non-delivery.
3. After a disconnect, query the original operation ID. Never resend automatically.

#### Legacy handoff metadata

The following disclosure fields apply only to legacy mixed histories. The leading `user` or `history_gap` block of a target segment may contain `details.handoff`. A verified example is `{"status":"excerpted","target":"reused","included":{"records":2,"ranges":[[1,1],[4,4]]},"omitted":{"records":2,"ranges":[[2,3]]}}`. `target` means `first` use of this native identity in this legacy mixed session, or `reused`; it is not a claim about model memory. `complete` means no records were omitted **from this transfer's delta**, not that the whole transcript was sent. Ranges are inclusive, one-based logical record ordinals, not turns or item IDs. Each list shows the first three ranges at most; optional `more` counts additional ranges and `records` counts all records in that list. Do not infer coverage for unlisted ordinals. No text, native key, receipt or hash is included.

For legacy segmented handoffs, an ACK without verified readback, a changed input, or an unreadable target yields only `{"status":"unverified"}`. Export redacts plain credentials in curl `-u VALUE`, `-uVALUE`, `--user VALUE`, `--user=VALUE`, combined short options such as `curl -su user:pass`, and URL `user:pass@`; when credentials are ambiguous, the entire optional assistant reply counts toward `omitted`. Required records with ambiguous credentials block the handoff with `handoff_credential_material`. The `-u` rule applies to curl, not to `git push -u` or `sort -u`. Do not interpret tool details as disclosure. Missing metadata (old daemon, first segment, or a window starting after the boundary) makes no claim. Old clients can ignore these fields. `operations.acknowledge` is an explicit decision to stop waiting, not a native receipt. The browser asks for a second confirmation; it does not unlock the native tail, send input or drain the queue.

<a id="routed-submissions-p3-integration"></a>

### Routed submissions

The daemon advertises `modelRoutesV1` when at least one backend is ready at startup. The client must [negotiate](#feature-negotiation) it before using a routed `session.new`. A successful negotiation does not verify login, model availability or permission to perform a particular handoff.

**Choose a route and create a session**

Use `models.preview` or `session.models` to get `routes`. Treat `routeId` as opaque. For a new draft without a user selection, `models.preview` may suggest a `defaultRoute` from `defaultBackend` (first enabled instance if unset). If that route is unavailable, the hint is omitted.

To create the session, send `session.new {creationId,cwd,routeId,thinking?}`. If the outcome is unclear, query `operations.get {operationId: creationId}`. **Do not create again with a new ID.**

- With `nativeHandoff`, keep the selection [in the tab](#handoff-disclosure). For shared selection, `session.selectRoute {session,routeId,thinking?,expectedSelectionVersion}` changes only the **next** selection. Session metadata distinguishes its version from the active route. On `unavailable/selection_conflict`, refresh the selection and keep the draft. Do not reroute.
- When checking a selected instance, `unavailable/model_catalog_timeout` and `unavailable/model_catalog_unavailable` mean the model directory could not be verified. Unlike `route_unavailable`, these are not evidence that the model disappeared. No fallback or automatic resend is performed.
- Optional `routes[].speeds` lists supported speed overrides. Only a `next` submission may set `session.submit.speed` to a value from that list. Omission inherits the backend setting. `normal` requests standard speed. The queue preserves the choice and the writer checks support again before sending. This field is independent of Pi’s `fast.set`.

**Submit an input**

`session.submit {session,operationId,routeId,expectedSelectionVersion,intent,text,images?,speed?,localRoute?,thinking?}` accepts `next`, `steer` or `followUp`. Check two optional hints in the session metadata at the current `revision`:

- `switchState` describes routing (`waiting`, `preparing`, `transferring`, `dispatching`, `blocked` or `unknown`). If absent, do not infer a state or permission to write.
- `intents` lists the intents currently available for plain input. If absent on an older daemon, availability is unknown. Default to `next` except for an eligible busy, unsegmented Pi file session, which keeps its legacy `steer` default.

During handoff, route selections and `next` inputs can queue. The daemon refuses `steer` and `followUp`, which require a matching active configuration. If a Pi extension command or input hook handles the input (`handled`), the operation immediately becomes `completed` without a history entry.

- Registration freezes the route, thinking level, speed and attachments. Only the head of the queue reads the source branch. After acceptance, consecutive queued messages from that connection to the same instance follow the new session. Only the first includes history. Other connections retain their queues.
- If the entire follow-up batch would exceed the destination queue limit (8 pending inputs or 16 MiB of encoded submissions per session), all of those inputs remain queued on the paused source. Cancel or explicitly resume them there. The accepted first message stays at the destination.
- Native handoffs silently mask common credential values in copied history and preserve ordinary terminology. If line continuations or escapes make the credential boundary ambiguous, the daemon replaces that historical message with `[redacted]`. A credential match produces no failure receipt or notification. Unverifiable history, unknown capacity or insufficient space can still yield `handoff_unverified`, `handoff_model_window_unconfirmed` or `handoff_budget`. The current request and attachments follow normal target rules.
- If creation succeeded but the first send was refused, the destination retains its own identity and receipt. A persisted destination can be opened separately. Replaying the same submission never creates or sends again.

**Manage the queue**

The daemon keeps queue bodies only in memory. **Keep a local copy until native acceptance.** When SQLite cannot confirm a preflight queue change or a dispatch permit, the daemon pauses and retries the read. A confirmed queued input returns to the front. A permit discovered by readback never authorizes a send. After a failure, abort or uncertain outcome, check the original receipt and the latest subscription before acting.

| Observed state | Client action |
| --- | --- |
| `queued` and `queuePaused` | Offer `session.cancelPending {session,operationId}` for an undispatched entry or `session.resumePending {session}` for the queue. Wait for the user to choose. A new `next` joins the back of the queue. |
| Cancellation reply lost | Query the original ID. A `cancelled` receipt confirms withdrawal. A missing preview alone proves nothing about delivery. |
| `failed` with `dispatch_fenced` | The native send did not start. Return the saved input to the draft without resending. |
| Idle, writable and queue empty | A new `next` can dispatch without an explicit resume. |

Subscribers may receive `meta.queuedPreviews` for `next` inputs still in memory. Show an excerpt only while its operation ID is `queued` in `pendingOperations`. Each excerpt contains up to 256 characters plus an ellipsis if truncated, and an image count. Previews omit image data and stay out of receipts. Never reconstruct a draft or resend from a preview.

**Recover a receipt after a disconnect**

After reconnecting, negotiate again. Query each outstanding receipt with `operations.get {operationId}` using the **original operation ID**. Reopen sessions by `logicalId`; subscribers may also receive `session.operationChanged`. Identical replays of a submit ID return the existing state; different payloads conflict. Recovery never resends input.

- Distinguish `queued`, `accepted`, `completed`, `failed`, `cancelled`, `interrupted_unsent` and `unknown`. An `accepted` send with reason `terminal_unknown` is not confirmed complete.
- Operation responses, `session.operationChanged` and `meta.pendingOperations` include an optional `seq` (nondecreasing for one operation ID). Ignore a lower sequence; if either value is absent or zero, use the previous status handling.
- `operations.acknowledge {operationId}` records that a person has seen the uncertain outcome. It does not resend input, lift the independent tail fence or authorize another write.

For a read-only recovery example, run [minimal-client](../examples/minimal-client/main.go) with the paired connection settings and `MOGU_OPERATION_ID` set to the **original** ID. It checks that the new connection negotiated both features, then verifies that the reply contains the requested `operationId` and a nonempty `state`. It never submits input. An old server, a lookup error or `not_found` does not grant a retry. See [backup and restore](guide.md#stop-back-up-and-restore) before changing server versions.

**Identify a write barrier**

- `unavailable/reconciliation_required`: `session.submit` or `session.resumePending` could not record native acceptance or lacks necessary native evidence. Neither retries the input.
- `history_checkpoint_unverified` in `meta.error`: the end of a segmented turn could not be verified. Before dispatch the daemon rereads and commits the checkpoint under the same writer and `bindingEpoch`. If that fails, submit or resume returns `unavailable/history_checkpoint_unverified` without sending. This barrier is independent of `queuePaused`.
- On this pre-registration checkpoint refusal or a post-registration `failed/source_tail_unverified` receipt, restore the text and any attachments still in memory to the draft. Do not resend them.

Recovery checks receipts against the actual native destination and holds idle proof through commit. Only legacy mixed sessions require additional segment and prefix checks.

- For Pi, the stable branch must match the member and file identity. For an `accepted/terminal_unknown` send, the user message nearest the active leaf must be timestamped at or after dispatch (registration if no dispatch time was stored). The assistant tail must be timestamped at or after that user message and not in the future: `stop` or `length` gives `completed`; `error` or `aborted` gives `failed/turn_failed`. With a verified idle branch but no such evidence, including missing native times, the result is `failed/interrupted`, not proof the input never completed. Native history remains authoritative. Unreadable history, including a branch file over 512 MiB or a single JSONL record over 256 MiB, leaves the fence in place.
- For Codex, reconciliation uses the persisted turn ID, not the thread tail. After writer exit and idle history readback, terminal evidence yields `completed` or `failed/turn_failed`; a turn still nonterminal after writer exit yields `failed/interrupted`. Readable idle history can release an acknowledged submit fence; acknowledgement alone cannot. A missing turn does not settle an accepted send. Idle reconciliation does not rewrite an unacknowledged `unknown`. Terminal sends leave `meta.pendingOperations`. An acknowledged receipt stays `acknowledged` and may leave `meta.pendingOperations` before its fence is released. Once verification succeeds and no other barrier remains, new input can proceed; old input is not resent.

## Typical client flow

Use a distinct ID for each scope.

| ID | Lifetime and use |
| --- | --- |
| Frame `id` | Match one request and response on this connection. |
| `logicalId` | Reopen a session on the same daemon across reconnects. |
| `session` | Address a temporary handle for subscriptions and actions. |
| `creationId` or `operationId` | Look up the original creation or submission after a lost reply. |
| `bindingEpoch` | Guard an action against a change of writer. |

### 1. Discover

- `sessions.live`: sessions that are running on the daemon now (they have an agent process).
- `sessions.list` `{"cwd":"...","limit":N}`: session history on disk, newest first; both fields optional. Negotiated clients can page and search it on the daemon (see [indexed lists](#listing-and-reopening-sessions)).
- `projects.list`: named project directories, pinned projects first, then most recently used first (`lastUsed` descending; equal values keep the stored order). Every `projects.*` reply and `projects.changed` uses this order; it is only the order of the list sent, not of the stored file. `sessions.dirs`: recently used directories.
- A project reference combines its name and directory. Several names may share a directory. An edit that creates a duplicate pair, addresses an ambiguous pair or would exceed the 4 MiB file limit returns `bad_request` and preserves the stored list.

Global events keep these lists fresh without polling: `sessions.live` (full replacement), `sessions.changed` (history changed; call `sessions.list` again) and `projects.changed` (full replacement).

### 2. Get a session handle

A `SessionInfo.session` handle can be reclaimed. Keep the daemon identity and `logicalId` for reopening.

The optional `SessionInfo.workingStartedAt` is the start of the current active run in Unix milliseconds on the daemon clock. It appears in `sessions.live`, so a client can show elapsed time without subscribing; correct it with the offset from `daemon.info.now`. It is absent when no run is active and on older daemons. The daemon does not push updates just to advance the clock.

- For a new routed session, keep the draft locally until the first send. Use `models.preview` to choose an available route, then call `session.new` with `creationId`, `cwd` and `routeId` as described in [Routed submissions](#routed-submissions).
- For history, call `session.open` with `{"logicalId":"…"}` after negotiation.
- Legacy Pi clients use `session.new` with `cwd` and optional `provider`, `modelId`, `thinking`, or `session.open` with `{"file":"/abs/path.jsonl"}` for compatible files.

`session.new` and `session.open` return `{"session":{...SessionInfo...}}`. A cold open does not start a writer. If the handle already owns a writer, reopening joins its live view without rereading native history. A just-finished turn may still arrive in a later `Patch`.

- **No route selected.** This alone does not make an available session `readOnly`. Stage a route locally with `nativeHandoff`; on older route-aware daemons, use `session.selectRoute`. A healthy legacy multi-segment session reopened by `logicalId` has `readOnly=false` and can use `session.submit` with its existing selection.
- **`readOnly`.** Apart from read-only aliases, this signals a writer conflict, a history gap or unavailability. If only the instance ID changed and the driver and root stayed the same, verified single-member history can reopen read-only. The send selection does not migrate. Select a route again before sending.
- **`unavailable/binding_changed`.** The member or binding changed during the request. If membership changes during open and a writer or write barrier prevents the old handle from retiring, the daemon returns this error rather than waiting. Reopen by `logicalId` and subscribe again. This error says nothing about input delivery.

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

`meta` is the session state (`SessionMeta`: status, model, queues, pending dialogs, plan, Git status and more). `items` is the transcript as display items (`view.Item`).

**Validate each `session.patch` in full before changing local state.** Match it to the subscribed handle. If any check below fails, leave the snapshot unchanged and **resubscribe** to replace it.

1. Require `windowReset` to be absent or false, a nonnegative `itemBase` (default 0) and `revision` exactly one greater than the current revision.
2. If `items` is present, calculate the new tail starting at absolute index `start`. Reject a negative start, a gap after the current end or a replacement that ends before `itemBase`. For a paged snapshot, skip replacement items before the base. An empty replacement truncates the tail.
3. Check `deltas` against the **resulting** items. Reject negative indices. Skip nonnegative indices before `itemBase`. Otherwise `index - itemBase` must locate a loaded item with matching ID, not a placeholder or tool summary.

Then apply in this order: replace `meta` wholesale if present, replace the tail if supplied, append `text` and `thinking` for each applicable delta, and finally advance `revision`.

Example of two successive patches, starting from revision 6 with item `live-2/0` already at index 8.

```jsonl
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":8,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

See [`Snapshot.Apply`](../internal/proto/apply.go) for the reference implementation. A fresh subscription replaces the local snapshot.

**Paged history.** Without `maxBytes`, subscriptions still return the full snapshot. To fetch just the latest items, send e.g. `{"session":"X","maxBytes":65536}`. This budgets encoded transcript items, not metadata or the entire WebSocket message. Snapshot `itemBase` is the absolute index of the first returned item (default 0). An older daemon may return the full snapshot instead.

- At the top of the loaded history, call `session.history` with `{session,before,revision,maxBytes}`, using the current base as the exclusive `before`. The result `{revision,itemBase,items}` covers exactly `[itemBase,before)`. Prepend it only if the session, revision and boundary still match. A stale revision conflicts: discard the page rather than mixing revisions. At base 0 there is no earlier page.
- An item too large for a page is represented by a placeholder with `deferredBytes`. To load it on demand, call `session.itemChunk` with `{session,index,revision,offset}` (absolute item index; start at byte offset 0). Each reply is `{revision,data,next,done}`. Base64-decode each `data` separately, append the bytes and use `next` as the next offset until `done`. Parse the assembled item JSON only then; never combine chunks from different revisions. `deferredBytes` is the length of exactly those assembled bytes, including any complete `display`. With `toolDisplay`, a placeholder for a tool, including a running tool, can carry a compact `display` without `detail`, evaluated from the original item. It then also carries the item's `toolName` and `toolId` when each fits whole in the page budget; identifiers that do not fit are omitted, never truncated, and the card and item `id` take precedence. Show an available compact card in place of an older cached card while the full item loads. For a recording read by task, use only the placeholder's or full item's own `toolId`; never derive an ID or tool name from display text. Without a compact card, the placeholder has no tool identity.
- Add `"lazyToolDetails":true` to a paged subscription (ignored without `maxBytes`) to receive finished tools, including those with a tool view, as summaries: `toolSummary: true`, an argument hint `toolHint`, a short output preview in `text`, plus identity, status and source fields, without arguments, details, attachments or thinking. Snapshots, history pages and patches budget the summary size, so a large Bash output, file or diff no longer fills a page; summaries are never `deferredBytes` placeholders and advertise no full size. Running tools keep streaming within the page budget. A replacement can contain a `deferredBytes` placeholder for an oversized tool alongside later items. When the tool finishes, a later patch replaces it with a summary. Fetch the original only when the user expands it or opens native details, through the same `session.itemChunk` call using the item's absolute index and the current revision. Clients may cache the full item and show it in place of the summary until a patch replaces that item or the client resubscribes. Older clients that omit the flag receive full items.
- Patch indices remain absolute; for a loaded item subtract the current base before indexing the local array. On `windowReset: true`, resubscribe with the same byte budget instead of applying the patch. Clients may hold different amounts of history at the same revision.

#### Declarative tool views

If `daemon.info.features` includes `toolDisplayV1`, opt in on **each** `session.subscribe`, for example `{"session":"X","toolDisplay":true}`. It works with or without paging. Repeat the flag on resubscribe, not on `session.history` or `session.itemChunk`. Without it there is no `display`, even if a plugin is active. This is independent of `pluginsV1` and the daemon's usage accounting.

The daemon can attach a resolved [`display`](../internal/view/tool_display.go) to a tool item in snapshots, replacement patches, pages and reassembled full items. For example, the value on a lazy summary might be:

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- `plugin` identifies the source: an enabled plugin ID, or the reserved `@host` for [templates built into mogud](tool-views.md#built-in-templates-and-precedence). Do not treat `@host` as a plugin that can be listed or configured. The other fields are optional: `expanded` suggests initial expansion; `title` and `badge` are span arrays; `blocks` is the card body. Current tool cards set `genericDetail:true`: keep the host’s native tool details. They do not preload `detail` or named pages, even on a full item. A card or row may carry `timer:{startedAt,finishedAt?}` in Unix milliseconds. Tick locally until a finish is supplied.
- Each span has `text`, optional `tone` (`default`, `muted`, `dim`, `accent`, `success`, `warning`, `danger`) and optional boolean `bold`, `italic`, `underline`, `strike`, `code`. Concatenate in order. Block `kind` selects `line`, `heading`, `text` or `field` with `spans` (and a plain `label` for fields); `code`, `output` or `markdown` with a `text` string; `section` with `label`, nested `blocks` and initial `collapsed`; `list` with `rows`; or `button` with `label`. `omitted` counts clipped lines or matching rows left out.
- A row may have `spans`, `meta` (also spans), optional `marker` (spans: a leading mark or icon; if their concatenated text is exactly `[loading]`, with no extra whitespace, clients show an accent-colored animated loading indicator instead, or a static fallback if they cannot animate, regardless of tool name or `markerLabel`; elsewhere this text is literal), `markerLabel` (plain text: the marker's screen-reader and hover label, not shown separately), `hint` (spans after the title that may be truncated; it does not change the child page title), `timer` and nested `blocks`. `collapsed:true` initially folds the row’s blocks. Older clients can ignore `marker`, `markerLabel` and `hint`; the protocol version is unchanged.
- Treat all content as untrusted text. Only `markdown` allows inline emphasis, bold, strike and code; never execute HTML, links, terminal controls or commands. Skip unknown kinds. Keep the actual tool name, error state and access to the raw result. No template, callbacks or bridge instructions are needed. Missing or unusable views fall back to ordinary rendering.

**Paging and replacement.** The daemon evaluates the [active declaration](tool-views.md) against the original item, using its own segment’s driver. The native payload and history remain authoritative. The encoded card is limited to 8 KiB. Text can be shortened; invalid, empty or over-budget cards are dropped. Display bytes also count toward page limits and the full segmented-history limit (`history_too_large`; retry with paging). A page can omit a card to fit. A lazy summary or placeholder with an actionable card is enough for a named read; `session.itemChunk` still loads the original item, not the named page. Never merge a previous display into a replacement. An output change can turn an append into a tail replacement, and changing or disabling a plugin can refresh already loaded items. Honor `windowReset` and invalidate cached full items as for any other replacement.

**Read one named view.** With `toolViewsV1` advertised and `toolDisplay:true` on this connection’s subscription, a user can open a tool card’s row or button by calling `session.toolView`. Send all four fields: the subscribed `session`, its current `bindingEpoch` **even when zero**, `item` = the parent `view.Item.ID` (wire `id`, not `toolId`) and `target` = that control’s opaque `action.id`. Never send a row position, `key` or page name as the target. For example, with illustrative IDs:

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]},"transcript":{"kind":"subsession","task":0}}}
```

This is a read-only snapshot, not a new subscription. Neither loading history nor rendering a card triggers a read or a click. The daemon rechecks the subscription, history access and writer epoch on every read. It locates a unique parent in the full native snapshot and evaluates the current card again. The target binds the registry generation, session, parent, named view and stable key; the epoch is checked separately. This read runs no Lua callback, starts no writer and fetches no recording. Missing required fields give `bad_request`; inaccessible or stale targets give `not_found`. The entire encoded result is limited to **64 KiB**. Text may be shortened; `unavailable` with reason `budget_exceeded` or `too_large` means the view could not be returned.

- `open` is a read-only [PluginView](#plugin-command-panels) with `container:"inspector"`. Optional `transcript` (`view.DisplayOpen`) offers a separate recording control, not messages, a native reference or permission. Only after another explicit user action call [`session.workerTranscript`](#7-subsession-conversations) with the parent’s `toolId` and `transcript.task`. Keep the inspector usable without a recording.
- While the page is open, coalesce parent updates, avoid parallel reads of the same target on a slow link and discard replies for a superseded target or binding. After reconnecting, resubscribe first. Reread only for the same daemon, logical session, plugin and parent, using the unique matching row or button `key` on the new card and its **current** target and epoch. On missing or ambiguous identity, expiry or failure, show unavailability or native details. Never guess by position, initiate a recording read or replay `plugins.run` or `plugins.act` during recovery.
- **Legacy wire format.** These fields remain available to clients that implement the old controls. The current TUI and Web clients do not invoke those controls. Without `toolViewsV1` they show readable content and keep native tool details available. A legacy full item may supply inspector blocks in `detail` (up to 64 KiB, possibly shortened or omitted; otherwise use `blocks`); `genericDetail:true` still selects native details. A legacy `row.open` such as `{"kind":"subsession","task":0}` offers an explicit recording read using `open.task` instead of a named view. A legacy `collapsed:true` row has nested blocks instead of `open`. Look up the full detail row by task number first: only it may carry `open.header` and `open.intro` projected from `subsession.header` and `subsession.intro` when both rows refer to the same task. These read-only arrays (`[]DisplayBlock`) and the row body remain usable without a recording. For either recording control, show the header once before the intro in the scrolling page, even when a recorded user message replaces the intro; `open.collapseTools:true` on the old control or `transcript.collapseTools:true` on the new one initially folds recorded tool calls and results.

**Usage is not display data.** A Pi [usage declaration](tool-views.md#usage-projection) can contribute live counters to `meta.working` and finalized activity to Dashboard statistics even for clients that omit `toolDisplay`. Use the daemon totals; do not add counters from the card or child transcript again. Built-in `@host` templates never count usage; without an enabled declaration, such as the Pi Worker example, usage reported inside tool details is not counted.

#### Native Codex file changes and unknown items

For a `fileChange` tool, the full `view.Item.arguments` remains an array of paths and diffs. Newer daemons also project the operation in each entry’s `kind`. For `add` and `delete`, `diff` contains the complete source. For `update`, it contains a unified diff and `kind.move_path` may name the destination. Preserve the original path. Older entries without a kind can still show their supplied patch text.

`details.status` distinguishes a declined, failed or interrupted change. Use the item's result and error flags before claiming success. A live patch may be replaced during approval. When `details.deferred` is true, wait for recorded history to supply the large patch. If there was no textual output, a terminal item can carry a short result in `text` with `details.summary` set. A client showing the structured result can omit that duplicate. Lazy tool summaries still require loading the full item for the diff.

Each unrecognized native history item retains a separate `custom` row. Its text includes `[unsupported Codex item]`, a short type tag when safe, and its one-based position within the original turn. No raw native envelope is exposed.

#### Session extension views

**Legacy compatibility.** Current daemons no longer populate `SessionMeta.extensions` from `tool_result` or `extension_state`. The formats below describe older producers, not a subscription required for tool cards or recordings.

`SessionMeta.extensions` is an optional ordered array sent only to subscribers of this session. No extra WebSocket subscription is needed. The first snapshot can arrive before the views. Replace the whole array with each new `meta` (absent array means empty); a patch without `meta` leaves it untouched. Example element:

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` identifies the stream. The local plugin declaration selects `renderer`, not the payload. Skip unknown renderers and invalid views. Official Web and TUI clients display no renderer, including `todos`; the field and format remain for compatibility and third-party clients. A valid `todos` view has a `steps` array whose entries each have a unique nonempty string `id`, a nonempty string `goal` and a `status` of `pending`, `in_progress` or `completed`; an empty array means no steps. No legacy `planPlacement` is involved. Treat all backend text as untrusted plain text.

**Tool result source.** An explicit `source = "tool_result"` declaration maps selected `details` fields from the latest successful top-level tool result in the active Pi segment. The daemon restores this view from available history, independent of client pagination, and assigns stream-local revisions. No Pi bridge call or new WebSocket method is involved. The same data size and nesting limits apply.

**Optional Pi provider contract (not a Mogu WebSocket method).** Only for a live Pi with subscribers, the daemon reads a snapshot asynchronously once per `extension_state` key and accepts full replacements. It never starts a cold session to do so. Providers own persistence and restoration; expose only public display data suitable for every subscriber to the session. Lua never receives the contents and the daemon does not infer RPC state from tools or history. Below are the request after extension command discovery via `get_commands`, a correlated reply and an independent push. The last two lines are the `message` strings of Pi `extension_ui_request` frames with `method: "notify"`:

```text
/pi-ui-rpc {"id":"goui-ext-42","method":"extension.state.get","params":{"key":"demo.progress"}}
pi-ui:rpc:v1:{"id":"goui-ext-42","result":{"key":"demo.progress","revision":1,"data":{"steps":[]}}}
pi-goui:event:v1:{"name":"extension.state.changed","data":{"key":"demo.progress","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}}
```

The reply key must match the request. Use strictly increasing integer revisions from 1 to 2^53−1 per key and live Pi instance, independent of the session patch revision. Gaps are fine; duplicates and late values are ignored. For a reset or deletion send a higher revision with `data: null`; that view disappears from the array. Otherwise `data` must be a JSON object of at most 16 KiB and 32 levels of nesting; the state object including key and revision is limited to 17 KiB. A new Pi instance may restart numbering. The bridge is optional: without the extension command no slash request is sent.

### 4. Act

Use [`session.submit`](#routed-submissions) for routed input. The `session.prompt` and model setter rows below describe the legacy Pi path. Check backend capabilities before offering actions.

| Method | Params | Effect |
| --- | --- | --- |
| `session.prompt` | `{"session","text","images"?,"behavior"?}` | Send a message. While the session is busy, `behavior` is `"steer"` (default, interrupt at the next boundary) or `"followUp"` (wait for the run to end) |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | Stop the current run. Even on a pure Pi handle, clients may pin the displayed writer generation and the running operation ID. A mismatch stops nothing and returns `unavailable` with `stale_binding` or `stale_operation`, respectively. Without either guard, the request applies to whatever is running. |
| `session.dequeue` | `{"session"}` | Take back Pi's native steering and follow-up messages without starting a writer. Route-aware clients can do this on a visible, Pi-only alias even while a turn is active. Matched submissions end as `failed` / `dequeued`; restore the returned text only once, not again from the receipt. |
| `session.compact` | `{"session","instructions"?}` | Compact the context. Pi accepts optional `instructions`; Codex does not support custom instructions, so omit the field. Success is returned only after compaction finishes. |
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

For native backend requests, subscribe after negotiating `logicalSessionsV1` and `modelRoutesV1`. Send the displayed `bindingEpoch` and opaque dialog ID with your explicit choice; neither is a native RPC ID. A history-only subscriber sees no native action, scope or answer token. After reconnect, use the new subscription snapshot, never replay an answer. A withdrawn, expired or replaced request cannot be approved. For Pi this includes a request whose run already settled while the writer was starting, even if its native ID is later reused. Only a proven unwritten answer to a still-pending request can be offered again, with a fresh ID. An `unknown` answer outcome is not permission to retry. Routed Pi errors expose only a fixed classification, not raw native error text in replies or `session.notify`.

The Codex response deadline also covers waiting for the transport and writing the response. Expiry can send a denial. Never repeat a grant when delivery is uncertain.

Supported native Codex approvals (`confirm` or `select`) may include `"trustDirectory":"/home/me/work/mogu"`. Display the full path and a non-default **Trust (mogu)** action. Send `"trustDirectory":true` with the session, dialog and `bindingEpoch`, without `value`, `confirmed` or `cancelled`. Clients never choose a path. The daemon rejects unadvertised grants and legacy `trustSession:true`. Native choices such as allowing a specific command or host for a session are separate.

Only a successful one-time answer can persist the bound working directory in [mogud.json](guide.md#mogudjson). If saving fails the current approval may already have taken effect. The daemon automatically submits one-time answers for eligible pending and future approvals in Codex sessions with that exact cwd, across clients and restarts. Claimed, withdrawn and expired requests and ordinary questions are excluded. Commands, network access, file changes and permissions can affect resources outside that directory. Global `trustAll` is configurable only on the daemon host.

Codex async questions use an `input` dialog titled `pi-goui:ask-question:v1`. The JSON string in `placeholder` contains `questions` with `question` and optional `options`. Answer via `session.dialog` with a JSON string in `value`, for example `{"answers":[{"completed":true,"answers":["A"]}],"cancelled":false}`. Supply one answer per question in order. Use `cancelled:true` to dismiss. An explicit answer to an asynchronous assistant message becomes user input, steering the same running turn or starting a new turn after completion. Cancellation sends no input.

### 6. Leave

- `session.unsubscribe` `{"session"}`: this client is done with the session (it closed its tab). When the last subscriber leaves, an idle session is stopped; a busy one keeps running in the background until it has been idle for the daemon's idle timeout.
- `session.close` `{"session","force"?}`: stop the agent for **every** client. A busy session needs `"force":true`. Even on a pure Pi handle, a forced close may include the displayed `bindingEpoch`. If the writer generation changed, nothing is stopped and the reply is `unavailable/stale_binding`; omitting the epoch preserves the unguarded behavior. If a forced close overtakes an ordinary Pi close during its idle check, the ordinary close returns `unavailable/stale_binding` without stopping anything. A concurrent close returns `unavailable/binding_closing` while the controller releases its writer or a native rename or deletion by `logicalId` is still in progress. While the native process exits after a forced close, other subscribers can still read history but new writes are refused. While it exits for another reason (an ordinary close, an idle release, a deletion, a failure), requests for that session are answered in order once it has exited; up to 32 requests (16 MiB of parameters) wait and further ones get `unavailable/binding_closing`. Requests for other sessions are not delayed. The same bound applies while a request waits for the daemon to read its session index, and to requests that a busy session has not handled yet; requests for that session beyond it get `busy`. Failed writer cleanup returns `unavailable/cleanup_pending` and keeps the write barrier. An in-flight send with no confirmed outcome stays uncertain and is never automatically resent.
- A disconnect is **not** an unsubscribe. Running sessions wait for the idle timeout. Reconnect and [negotiate again](#feature-negotiation).
- `session.closed` invalidates the handle (for example, after deletion). Discard a stale handle if a later request returns `not_found`.
- `daemon.shutdown` requests shutdown of the whole daemon and affects every client. Reserve it for an explicit administrative action.

**Restoring the view:** If the session still exists, [reopen it](#listing-and-reopening-sessions) by negotiated `logicalId` when available. Fall back to `file` only for compatible pure Pi file sessions. Subscribe again and replace the local snapshot. Check outstanding receipts by their original IDs, not by replaying inputs.

<a id="7-worker-task-conversations"></a>

### 7. Subsession conversations

`session.workerTranscript` keeps its historical name but is generic: it reads only rows that an enabled plugin [declares as a subsession](tool-views.md#read-only-subsession) for a Pi tool. Mogu has no built-in reader for any tool. Without such a declaration, for example while the [Worker example](tool-views.md#try-workerlua) is off, a Pi `worker` task cannot be read and requests return `not_found`. Built-in `@host` templates and Codex rows never offer recordings. The method does not require the display flag.

Address a task either by the parent item's `toolId` plus `transcript.task` (legacy `row.open.task`) or by a recording `id` (UUID). Never infer an ID from a row position or display text. Send exactly one form, never both (`bad_request`). The declaration, not this protocol, defines where tasks, indices and recording descriptors (`{"version":1,"id":"<uuid>"}`) live in `details`; for Pi Worker these are defined by its extension and read by [worker.lua](../examples/plugins/worker.lua). The method returns that task's own conversation as ordinary display items, the same `view.Item` blocks as the session transcript (the history the task inherited from its fork is left out). A routed reader must be subscribed to the current pure Pi writer; echo the snapshot's `bindingEpoch` (optional only on its first generation). During the first turn of a Pi draft with a reserved logical ID, only its creating connection can read a recording before publication. The daemon also checks the file identity captured at startup and the live grant for this generation. Other connections receive `unavailable` / `identity_pending`. Reading does not publish the draft. A selection for the next turn does not redirect this read. Mixed histories, stale epochs and recordings not reported by a live tool on this writer cannot be read through another bridge:

```jsonl
{"id":10,"method":"session.workerTranscript","params":{"session":"X5ND…","id":"<uuid>"}}
{"id":11,"method":"session.workerTranscript","params":{"session":"X5ND…","toolId":"call_1","task":0,"revision":42}}
```

The result has `id`, `revision`, `items` (absent when empty), `omitted` (leading items left out to keep a reply below about 8 MiB), `model` (the task's model, such as `provider/id`), `busy` (the task is producing records), `ended` (no further records are expected), `status` (the recording's terminal status as reported by the provider) and `incomplete`, `reason`, `error` (see below).

- **Message layouts.** Recorded `user` and `assistant` items may carry `item.display.detail` blocks from the active plugin. Show them with expandable original `item.text`, or use the text alone if absent or unsupported. The layout does not replace the text.
- **Polling.** While `ended` is `false`, ask again (for example every 500 ms) with the last `revision`. If nothing changed the reply is only `{"id","revision","unchanged":true}` plus the current `busy` and `ended`. Revisions are unique within one daemon run. All clients share one read of a recording, at most about four reads a second; a finished recording is not read again.
- **Temporary read failure.** With `incomplete:true`, `reason:"failed"` and `ended:false`, keep the displayed items and continue polling. The daemon retries from the last verified cursor after about two seconds. If a read times out locally, retry the same read on the same binding.
- **Only the session's own recordings.** The daemon resolves the current top-level Pi tool, its active declaration, task and recording, never a client-selected method or path. Every read also requires that the running Pi reported this recording for this tool and declaration in a live update; history alone cannot grant access. A grant is tied to the declared method and tool name, so a different reader or a reused tool ID cannot inherit it; reloading the declarations restarts cursors. Unknown or undeclared recordings return `not_found`. The daemon uses the running Pi’s [extension bridge](#subsession-bridge-v1) with the declared method, never local files.
- **No agent is started.** Without a running agent the request fails, and a recording read earlier is dropped once its agent stops.
- **Incomplete recordings.** `incomplete:true` means the recording ended without a complete terminal record, the task ended without one, or a read failed after content was shown. Only in the last case `reason` is set (one of the reasons below); `error` is the backend's untranslated detail, if any.

Failures use code `unavailable` and a machine-readable `reason` in the error object, for example `{"code":"unavailable","message":"…","reason":"missing"}`. Use `reason` to explain the cause in your own language; `message` is an untranslated detail:

| `reason` | Meaning |
| --- | --- |
| `not_live` | The session has no running agent; nothing was started |
| `unsupported` | The agent lacks the extension bridge or the requested recording reader |
| `not_recorded` | The task saved no recording (only when addressed by `toolId` and `task`) |
| `missing` | The recording is gone or was cleaned up |
| `denied` | The agent may not read the recording |
| `invalid` | The descriptor, the reply or the records are malformed |
| `failed` | The read failed or timed out; asking again retries after about 2 s |

#### Subsession bridge v1

For Pi extension authors, **not** a new WebSocket method. A [Lua declaration](tool-views.md#read-only-subsession) fixes a method matching `^[a-z][a-z0-9_]*\.transcript$` (at most 128 bytes). Only the running Pi can serve it. Use the [Pi extension command and correlated notify reply](#session-extension-views), for example:

```text
/pi-ui-rpc {"id":"goui-ext-43","method":"audit.transcript","params":{"descriptor":{"version":1,"id":"457fa3eb-c96e-4a15-897b-23f68c0951cc"}}}
pi-ui:rpc:v1:{"id":"goui-ext-43","result":{"cursor":"793dc569-1969-46e3-b586-c727fddcf316","reset":true,"records":[{"type":"worker_transcript_header","cwd":"/repo","entries":[]}],"more":false,"partial":false}}
```

- The daemon sends `params.descriptor` from an eligible parent row: `version:1`, UUID-shaped `id`, optional boolean `incomplete` and string `error`. No extra descriptor fields are forwarded. Validate ownership in the provider too. First read: no `params.cursor`. Continue with the previous result's opaque UUID-shaped `cursor`, required even for an empty batch. Neither ID nor cursor is a path or offset. Do not reuse a cursor across readers, parent occurrences, writer changes or declaration replacements.
- Return ordered `records` with nonempty `type`. Start with `worker_transcript_header` (`cwd`, Pi history `entries` for inherited context), then ordinary Pi events, then `{"type":"worker_transcript_end","status":"completed","complete":true}` (optional `error`). The `worker_` prefix is a historical v1 name and applies to every declared reader. Set `reset:true` to replace the replay; the first nonempty replacement batch must start with a header. Set `more:true` for another batch already available, `partial:true` for an unfinished trailing record. Do not send a record fragment. A partial tail at stop, an incomplete descriptor, a failed/incomplete end or an inactive task without an end after the grace period can produce an incomplete conversation.
- Instead of `result`, reply with `error:{"code":"transcript-not-found","message":"…"}`. Bridge codes `unavailable`, `transcript-not-found`, `transcript-permission`, `invalid-transcript` map to `unsupported`, `missing`, `denied`, `invalid` respectively; other read failures map to `failed`. Failed batches do not advance the verified cursor. The daemon currently allows 15 seconds per read, a 3-second task-end grace period and up to 16 cached recordings per session (5 minutes idle).

### 8. Fork from a turn

**Codex.** Negotiate both `logicalSessionsV1` and `modelRoutesV1` and explicitly accept a result identified by `logicalId` with `allowLogical: true`. Pass the full user item ID from the transcript, not a turn ID:

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"<user-item-id>","allowLogical":true}}
```

The daemon uses `thread/fork` with `lastTurnId` to retain history through the entire completed native turn. This requires backend support for that boundary and verified ownership of a single Codex history; mixed histories are unsupported. The cold result includes `nativeId`, `name`, `cwd`, `turn`, empty `file` and `parentFile`, and the new `logicalId` and source `parentLogicalId`. Check the parent against the source before calling `session.open` with only the new `logicalId`. History lists group the fork under its parent.

**Pi.** Forking requires a compatible file session on the first Pi instance. `session.fork` copies a session's conversation up to the end of one turn into a new session file, the way pi-goui's "fork from this turn" does. Name the turn by its user message: `entry` is that message's item `id` from the transcript (the part before `/` is enough).

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

The fork holds the current branch through the turn's reply and tool results, stopping before the next user message. It is written next to the source file (mode `0600`, never overwriting a file), its header has `parentSession` (the source path) and the `piGouiFork` mark, and it is named `[n]<source name>` with `n` counting up within the project. The source session is not changed: its file is only read, nothing is sent to its agent besides `get_entries`, and a running turn keeps running. No agent is started and no handle is returned. The result is `{"file","nativeId","name","cwd","parentFile","turn"}` (`turn` counts from 1); open it with `session.open`. Every connection also gets `sessions.changed`, and `sessions.list` shows the fork with `parentFile`.

A running session is read through its agent, so earlier turns can be forked while a later one streams. A session without a running agent is read from its file. A session without a usable native writer fails with `read_only`; writes by other processes are not detected. Other failures use code `unavailable` with a `reason`:

| `reason` | Meaning |
| --- | --- |
| `unsupported_fork` | The session, client or backend does not support this fork |
| `delivery_unknown` | A fork may have been created. Check history; never retry automatically. |
| `fork_busy_turn` | That turn is still running (the last turn can be forked once the session is idle) |
| `fork_incomplete_reply` | The turn's reply did not finish: an error, an abort or a tool call without a result |
| `fork_changed` | The conversation changed while reading; choose the turn again |
| `fork_no_turn` | `entry` is not a user message of this session |
| `fork_failed` | Reading the source or creating the fork failed; `message` has the detail |

## Other subscriptions and data

These do not need a session:

- **Dashboard.** `dashboard.subscribe` returns the full current statistics (`view.Dashboard`) at once; after that, `dashboard.changed` events carry full replacements to subscribed connections only. `dashboard.unsubscribe` stops them. Both are idempotent, per connection. `revision` only compares within one daemon lifetime, so subscribe again after reconnecting. On a daemon advertising `pluginsV1`, `{"passive":true}` subscribes without starting or keeping history scans: the connection gets the same snapshots and events, including `pluginCards` and `pluginMeters`. Use it when no history widget is shown, or after a full subscription failed with `unavailable/no_pi_history`; passive subscriptions succeed without history sources, with `failed` set. Subscribing again switches the mode. Without parameters (or without `pluginsV1`) the method behaves as before. Do not send `passive` to older daemons, which ignore it and would scan.
  The activity heatmap covers 36 weeks including the current week. `window.counts` contains 252 daily counts starting on the daemon-local Monday `window.start`; `todayIndex` indexes that array. For N visible weeks use `window.stats.byWeeks[N-1]` when available (unique sessions and projects, not a sum).

### Plugin commands and Dashboard cards (`pluginsV1`)

The daemon advertises `pluginsV1` in `daemon.info.features`; no `client.enableFeatures` call is needed.

**Read commands and host bindings.** `daemon.info.pluginCommands` lists qualified names (`pluginId.command`). With `pluginBlocksV1`, `daemon.info.pluginBindings` maps semantic host IDs to `proto.PluginBinding` values. Missing fields mean empty. If either changes, even if only an opaque ID changes, `plugins.commandsChanged` sends **both full replacements** to every connection. Apply events received after the `daemon.info` reply in order. Replace the map with `plugins.commandsChanged.bindings`; an omitted `bindings` clears it. `{"commands":[]}` clears both; the event data is never a bare array.

```json
{"event":"plugins.commandsChanged","data":{"commands":["context.context"],"bindings":{"header.ctx_stat":{"command":"context.context","id":"opaque-generation"}}}}
```

**Run a command.** For a slash command omit `binding` entirely (neither `null` nor `""`). Call `plugins.run` with the qualified `name` and optional plain-text `args`. Only the requester gets the result. Show `notify` as a notice and offer `editor` as an unsent draft; never submit it or run it as a command. A timeout, error or disconnect can leave the outcome unknown. Do not resend automatically.

**Resolve slash commands in the client.** Plugin IDs match `[a-z][a-zA-Z0-9_-]{0,31}` and local command names match `[\p{L}\p{N}_-]{1,32}`; both are case-sensitive (`notes.记录` is valid). The wire always uses the qualified `id.name`. Official clients accept `/name [args]` for a short name or `/id.name [args]` to select a plugin explicitly.

- Precedence: client built-ins, plugin commands, then Pi commands.
- If several plugins register the same short name, keep the draft, send nothing and ask for `/id.name`.
- Names removed by a reload stay reserved for the current connection only. After reconnecting, an unknown slash command may go to Pi as before. Always intercept the legacy `/plugin:id.name` form, even for unknown commands or older daemons, so its arguments never become a prompt.

**Discover widgets.** `daemon.info.pluginWidgets` lists registrations from running plugins and the built-in `quota` meter when tracking is available and enabled, even without visible data. See `proto.PluginWidget`. Identify each widget by `(kind, id)`. Dashboard cards (`card`) and sidebar items (`sidebar`) use `pluginId.name`. Dashboard meters (`meter`) use `quota` (older daemons can also use a plugin ID). Ignore unknown kinds and sanitize titles as plain text. The registry carries no card bodies, meter readings or actions. When older daemons omit it, clients can discover visible contributions from current snapshots.

**Render Dashboard cards.** Both kinds of content arrive only through Dashboard subscriptions. Clients can keep separate order and visibility preferences for each card.

- `view.Dashboard.pluginCards` and sidebar items share [`view.PluginCard`](../internal/view/dashboard.go). Each has `id`, `title` and fallback `text`. With `pluginBlocksV1`, render valid `blocks` **instead of** the fallback. If unsupported or invalid, show plain text without actions. Block cards omit legacy top-level `actions`. An empty contribution removes the card from the snapshot.
- `view.Dashboard.pluginMeters` contains history-independent meter cards. The host still publishes native `quota` here. Older daemons may append plugin meters sorted by `id`; new plugins use `meter` blocks in ordinary cards. Show nothing if absent. Each card has up to 64 meters; `variant` defaults to `bars` or can be `compact` (no bars); `popover` defaults to `none`. Meters and optional `details` share the footer format below, not its data. Hide a card with no meters even if it has details.

**Shared blocks.** Cards and [command views](#plugin-command-panels) use the same [`DisplayBlock` and `DisplayRow`](../internal/view/tool_display.go) data as tool cards, not templates. Use `spans` or plain `text` for text blocks. A `section` or `list` can nest blocks. For a `meter`, `percent` runs from 0 to 100 (keep zero); `resetAt` uses Unix milliseconds. A `table` carries a rectangular string matrix in `table` and is not used in the sidebar. Only containers can use `tabs`. Keep tab selection and folds local; use stable `key` values, not positions, across replacements.

**Optional inline styles.** On legacy cards (including sidebar items), action rows and panel `heading`, `text` and `meter` blocks, `spans` decorate `text` only. On either kind of meter detail row they decorate `value` only. Plain text remains available to older clients. Titles, button labels, table cells and numbers are unchanged; styling never creates an action or changes the meaning of `checked`.

Example: `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`. Accept 1–64 nonempty text fragments only if they concatenate in order to the exact sanitized fallback; otherwise show the fallback alone. Boolean styles are limited to `bold`, `italic`, `strike`, `underline`, `code`; optional `tone` to `default`, `muted`, `accent`, `success`, `warning`, `danger`. Only the daemon parses explicit Lua inline `markdown`; clients treat all text as untrusted literals, never interpreting Markdown, HTML, CSS or ANSI controls. Styles and meter presentation options add no feature flag or RPC.

### Plugin command panels

If the daemon advertises `pluginBlocksV1` and the client can render native views, send `blocks:true` on each `plugins.run` or `plugins.act`. For `plugins.run` from an existing subscription, `pluginBlocksV1` or the older `pluginPanelsV1` also lets you include `session` and the displayed `bindingEpoch` together (even zero). Omit both on drafts or without either feature. Neither field belongs to `plugins.act`.

**Host activation.** For a user click on `header.ctx_stat`, check that the current binding still names an advertised command. Send that exact `command` as `name`, its opaque `id` as `binding`, and no arguments. Never hard-code a plugin name. The daemon checks ownership before reading a snapshot and again before execution. An empty or null `binding` is a `bad_request`; a stale ID or mismatched command fails with `backend`. If the binding is absent, changed or rejected, keep the native context display. Never retry without the binding or silently switch to a new owner. For the event above:

```json
{"id":23,"method":"plugins.run","params":{"name":"context.context","binding":"opaque-generation","blocks":true,"session":"s1","bindingEpoch":0}}
```

**One-shot results.** Both methods return `proto.PluginRunResult` to the caller alone. With `blocks:true` the optional `open` is a [`view.PluginView`](../internal/view/tool_display.go): `container` (`modal` or `inspector`), `title` and `blocks`. The command or action view is read-only, up to 256 KiB of encoded JSON. Without the flag the daemon appends a plain-text rendering to `notify` instead. No container registers actions or becomes session or subscription state.

Present the result only in the still-current originating view. Browse, select and scroll locally. Ignore unsupported views without losing `notify` or `editor`. Use native controls, not plugin renderer code. Discard late replies after navigation, a binding change or disconnect; do not rerun a command to reopen its view.

**Legacy panel format** (at most 256 KiB of encoded JSON). The daemon still advertises `pluginPanelsV1` for compatibility. When only that older capability is available for views, omit `blocks` and `binding` and accept the optional read-only `panel` on `plugins.run` only, never `plugins.act`. Apply the same local navigation and lifetime rules:

- A panel has a `title` and 1–8 `tabs`. Each tab has a `title` and summary `blocks`, list `items`, or both, summary first. Each of up to 200 items per tab has a `title`, an optional trailing `value` label and `detail` blocks.
- Each summary or detail has at most 64 blocks. The `kind` determines the fields: `heading` or `text` uses `text`; `meter` uses a `text` label and a numeric `value` from 0 to 1 (default 0); `table` uses rectangular `rows` of strings, 1–64 rows including the first (header) row and 1–6 columns.
- UTF-8 limits: 256 bytes per title or label (including headings), 8192 per text body and 1024 per table cell.

The [optional snapshot](guide.md#command-panels-and-snapshots) is input to the Lua command, not a client field. Clients cannot select a provider or supply its arguments. The daemon checks the subscription, epoch and history access before sharing data. The command may still return a fallback if the snapshot is unavailable.

### Plugin card actions (`pluginActionsV1`)

Check `daemon.info.features` for `pluginActionsV1` before enabling `plugins.act`; no negotiation is required. On a Dashboard or sidebar block card, `action` is the block’s or row’s primary control. A row’s `actions` are separate secondary controls. Use each `label` as its accessible name even when showing only an `icon`. A missing `checked` means this is not a checklist row; `false` means unchecked. Neither `checked` nor styling grants an action. Never treat text as a command or send a tool card’s target to `plugins.act`.

**Legacy cards without blocks.** For a valid, nonempty `actions` list, display each row in order with its own sanitized text and optional spans. Otherwise display the original `text`. Never evaluate code or interpret displayed text as a slash command.

For a `view.PluginAction` without `checked`, show a separate button. When `checked` is `false`, show an empty checkbox and make the entire row actionable. When `checked` is `true`, keep the task in place with a green check and dimmed, struck-through text. Completed checkboxes are read-only by default. The optional boolean `canUncheck` applies only to checkbox rows. When it is `true`, activating a completed row requests that the plugin reopen the task. A lone sidebar checklist can omit the visible heading.

A checkbox row may also supply `deleteActionId`, an opaque ID for removing that one item. Show a separate control at the end of the row only when this field is present. This binding is independent of `canUncheck`. Use `deleteActionId` as the `actionId` in `plugins.act` only when the user activates the delete control. A checkbox click still uses the row’s `id`. Keep both controls disabled while a request for that row is pending. Older clients can ignore the extra field.

The optional `view.PluginCard.checklist` flag identifies a checklist even when it has no tasks. When true, every action must have a boolean `checked`. Show a static checked-box icon with the Dashboard title and the number of checked rows over the total on the right. With no actions, show `0/0` and the fallback text. Count only validated rows from the current snapshot. For invalid rows, show the plain text without actions or a count. Older clients can ignore the flag.

**Activate a published control.** Only on an explicit click send `proto.PluginActParams` on the connection that supplied the card. The sidebar workspace and chat can belong to different hosts. Use the current `cardId` and the selected control’s opaque ID as `actionId`. Request `blocks` only with `pluginBlocksV1`. There is no `binding`, command name or argument for this call.

```json
{"id":24,"method":"plugins.act","params":{"cardId":"todo.tasks","actionId":"opaque-action","blocks":true}}
```

The daemon resolves the command or private callback and arguments from its published snapshot at execution time. It rejects stale, mismatched or read-only targets with `backend`. Callback names and arguments stay on the daemon. Unchanged controls can retain IDs; replace the whole card on each update. Never recover a click by row number, label or old ID after removal, reload or restart. Disable duplicate activation while pending and wait for the next snapshot to change the check mark or count.

The result is a caller-only `proto.PluginRunResult`. Offer `editor` only to the original tab on the same daemon if the draft remains empty and unchanged. Never send automatically or replay on disconnection, timeout or failure. Shared updates keep the usual `dashboard.changed` and `plugins.sidebarChanged` scopes. The protocol does not expose private state files.

### Plugin sidebar and footer (`pluginsV1`)

**Read and render sidebar items.** `daemon.info.pluginSidebar` lists the current sidebar body items, reusing `view.PluginCard` (including `blocks` and fallback `text`) and sorted by qualified `id` (`pluginId.name`). Omission means none. Items are read-only unless the daemon advertises card actions. Sanitize the text like other backend text: no HTML, Markdown or terminal controls. Their names do not clash with `pluginCards`, and no `dashboard.subscribe` is needed.

**Read and render the footer.** The optional `daemon.info.pluginFooter` (`view.PluginFooter`) is fixed below the sidebar body, not a card. `variant` defaults to `compact`; `minimal` summarizes the first percentage and the remaining count. `popover` defaults to `hover`.

- Each meter is `{"label","short"?,"percent","tone"?,"resetAt"?}`. There are at most 8 meters in the footer. `percent` is 0–100 and `tone` is empty, `"warning"` or `"danger"`.
- The footer and each Dashboard meter card independently carry up to 64 snapshot `details` rows (`view.PluginFooterDetail`). Show them after the meters in that popover only, never inline or borrowed from another view. Each has a single-line `label` (≤128 bytes) and `value` (≤64 bytes); optional row `tone` and `resetAt` follow the meter rules. For a details-only footer, show a neutral trigger without a percentage unless `popover` is `none`.
- Both accept `popover`: `hover` previews on hover and allows click/tap to pin; `click` opens only on click/tap; `none` disables the popover. Opening, pinning, scrolling and dismissing are local; never call the plugin or request data.
- Use `titleZh` in Chinese UIs when present. Color meters only by `tone` and derive a missing `short` from `label`. `resetAt` is in Unix milliseconds; calculate reset time using the daemon's clock.
- If the footer is absent, show nothing there. The daemon builds the quota footer independently of plugin sidebar items. Plugins do not compete for the footer. A details-only footer can appear without a Dashboard `quota` card. Render each snapshot as supplied; do not fall back to `usage.plans`.

**Replace items and footer together.** `plugins.sidebarChanged` sends the whole state to every authenticated connection. It carries `{"items":[...]}` plus the optional `footer`; `{"items":[]}` clears the list (never a bare array), and an omitted `footer` clears the footer. The daemon can coalesce rapid updates but always sends the final state. An event received after the `daemon.info` reply supersedes it, even during `client.enableFeatures` negotiation.

Both displays belong to the daemon host shown in the sidebar workspace, not to the active conversation's host. Older clients ignore the sidebar fields and event; older daemons omit them.

### Plugin settings (`pluginSettingsV1`)

The daemon advertises `pluginSettingsV1` in `daemon.info.features`. It requires no `client.enableFeatures` call and does not change `pluginsV1`.

**List plugins.** `plugins.list` (no params) returns a `proto.PluginList` sorted by `id`. It includes plugins with safe sources in the daemon's `plugins/` directory (at most 256 directory entries read per listing), plus all configured or running plugins, even if their source is missing or beyond that limit. The legacy plugin IDs `quota` and `planUsage` are reserved for migration: neither is listed, loaded as Lua or accepted by `plugins.setEnabled` (`bad_request`). Listing can evaluate a restricted Lua declaration in an isolated VM without host APIs. It does not run `onLoad` or `onUnload`, subscribe to usage or trigger a fetch.

Each `proto.PluginInfo` has `id` and the following settings and status:

- Read `name`, `description`, `descriptionZh` and `version` from the response. Current daemons use the plugin’s returned metadata, not the old `-- @name`, `-- @description`, `-- @descriptionZh` or `-- @version` comments. Display the ID if the name is missing and allow an empty description. Prefer a nonempty `descriptionZh` for Simplified Chinese. Treat display text as untrusted and use the exact `id` for requests.
- `enabled` means listed in `mogud.json`; `active` means running. `available` means the source is safe and readable, not that it will load successfully.
- Optional `PluginInfo.toolViews` lists the running plugin's declared `driver:tool` keys, not templates or a guarantee of selection. The lexically first plugin ID wins each key independently for cards, usage and recordings. Overriding a card does not replace its usage or recording declaration. Optional `PluginInfo.toolViewRPCs` lists the distinct subsession method names from those declarations for display in settings. Clients cannot choose the RPC method.

**Version and reload capability.** When the daemon advertises `pluginReloadV1`, the optional fields on `proto.PluginInfo` distinguish the source version (`version`) from the loaded one (`activeVersion`). Missing versions are unknown. Use `sourceChanged` and `configChanged` for drift, even if the version strings match. The latter also covers an unreadable configuration. The last failed load can set `loadError` to `source`, `config`, `compile`, `setup` or `load`. The wire code `setup` still denotes initialization failure (`onLoad`). A running plugin keeps its loaded display metadata until replacement. The daemon never returns fingerprints, private settings or raw Lua diagnostics.

**Reload one plugin.** Send `plugins.reload` with `{"id":"todo"}` (`proto.PluginReloadParams`) only when `pluginReloadV1` is advertised. The ID must already be enabled in the daemon configuration. This replaces one VM for all clients without editing the enable list or restarting its peers. Success returns `proto.PluginList`. A failed replacement retains the previous VM if present. Re-read `plugins.list` after a failure or `plugins.changed`. Never retry a write of unknown outcome automatically. On an older daemon, omit the control.

**Enable or disable a plugin.** `plugins.setEnabled` (for example `{"id":"todo","enabled":true}`) sets a target state; it is not a toggle and `enabled` is required. It affects every client, never installs missing sources and accepts no paths, sources or other settings. The daemon updates `plugins` in its own `mogud.json` (it may also migrate the legacy quota preference to `planUsage`), then starts or stops only that plugin, leaving other VMs running. The reply is the updated `PluginList`.

**Refresh and recover.** Plugin changes, reloads and changes to the built-in quota switch can send `plugins.changed` to every authenticated connection. Refetch `plugins.list` if displaying it. When the event contains a `widgets` array, replace `daemon.info.pluginWidgets` in full. An empty array clears registrations. An omitted field, including a legacy `{}` event, leaves them unchanged. If the outcome of a change is unknown, refetch the list and avoid automatic retries.

### Plan usage settings

Check `daemon.info.features` for `usageSettingsV1` on each connection. Do not send it to `client.enableFeatures`. These are daemon-wide RPCs for plan quotas across backend instances, not session or plugin commands. They use the daemon host's logins. Preferences apply to all clients. None of these calls changes the connection's `usage.changed` subscription.

- `usage.settings` (no parameters) reads the current settings without requesting fresh quotas.
- `usage.setEnabled` takes `{"enabled":true}` to turn on built-in quota tracking and display, or `{"enabled":false}` to turn it off. This preserves individual source preferences.
- `usage.setSource` takes e.g. `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`. It changes just this source, even with the master switch off. Both writes persist a target state, not a toggle.

All three return the full `proto.UsageSettings`: `available` indicates whether settings can be changed, `enabled` is the saved master switch, and `sources` is an array (possibly empty). An advertised feature does not imply availability or fresh data. When `available:false`, show saved preferences read-only. In particular, `--no-plan-usage` stops quota reads even for direct subscribers: `sources` and the `plans` array from `usage.plans` are empty, but preferences are preserved. Unsafe or inconsistent state can also prevent writes.

#### Configure usage sources

Each `proto.UsageSource` has `instanceId`, `provider`, `item`, a display-only `label` and its own `enabled` (on by default). Copy the exact triple from the current list; never match labels or invent items. The directory contains reported items, not provider defaults. It can include previously discovered items while polling is stopped. A failed read clears live values but retains the directory; a successful report replaces that group's items, even with an empty list.

The daemon polls by `(instanceId, provider)`. For example, Pi and native Codex logins for `openai-codex` are separate groups, while Claude and Fable on one Pi instance share an `anthropic` group. When enabled and available, built-in tracking requests a group for discovery when it has no known items, or while any known item is enabled. Disabling one item filters it out of the built-in footer and Dashboard, not the upstream response. Disabling every known item stops demand for that group from tracking. A direct `usage.plans` subscription independently requests **all** groups, without these filters. Neither Dashboard nor sidebar rendering requires a direct subscription.

**Validation and recovery.** Send exactly the fields shown, with a boolean `enabled`. Missing, duplicate, extra, mis-cased or mistyped fields and unknown source triples give `bad_request`. `instanceId` and `provider` match `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`; `item` matches `[A-Za-z0-9._-]{1,96}`. Writes can return `unavailable` when tracking is disabled by the daemon, or `backend` on a save failure. Source validation comes first: an unlisted triple still gives `bad_request`. At most eight usage settings calls may be pending per connection; excess calls return `busy`. If the outcome is unclear, reread instead of replaying a write.

**Refresh.** On a preference or source directory change, the daemon sends `{"event":"usage.settingsChanged","data":{}}` to every authenticated connection, including the caller. No subscription is required. A no-op write does not invalidate settings. Refetch `usage.settings` if showing it; the event carries neither settings nor readings. Do not rely on `plugins.changed` for source changes.

**Compatibility.** Older daemons may expose `PluginInfo.usage` and `PluginList.usageSources` through `pluginSettingsV1`. Current `plugins.list` omits both. The legacy `plugins.setUsageSource` accepts the same fields as `usage.setSource` **plus** `"id":"quota"` only (other IDs give `bad_request`). It updates the same preference but returns a `PluginList` with optional `usageSources` (source rows plus `id:"quota"`), not `UsageSettings`. Prefer the native methods when advertised.

### Assistant file previews (`filePreviewV1`)

If `daemon.info.features` advertises `filePreviewV1` (Unix), call `fs.preview` only on an explicit click. No `client.enableFeatures` is needed for this capability. Otherwise omit preview controls. Send the session subscribed on this connection, its displayed `bindingEpoch` **even when zero**, and the path. The daemon rechecks access, subscription, cwd and binding before replying. It accepts no draft cwd and starts no writer.

- Use a path relative to the session cwd or an absolute path inside it (≤ 4096 bytes). Only single-link regular files owned by the daemon user qualify. No `..`, hidden components or symlinks, including in the cwd; state, agent and enabled backend roots are excluded.
- Extension and content must match. PNG, JPEG, GIF and WebP: ≤ 8 MiB, ≤ 16,384 pixels per side and ≤ 16,777,216 pixels total. UTF-8 HTML and SVG: ≤ 1 MiB. Treat the returned base64 bytes as untrusted, not a URL. Never access the daemon host filesystem directly. Web renders SVG only as an image and isolates sanitized HTML without scripts, network access or related local files.
- Malformed or incomplete parameters give `bad_request`; missing files, denied paths or access, and stale subscriptions or bindings all give `not_found`. Capacity limits give `busy`. For `unavailable`, check `reason`: `too_large` (byte limit) or `unsupported` (including invalid content or dimensions).

### Other features and compatibility

- **Legacy plan placement (`pluginsV1`).** `daemon.info.planPlacement` and the connection-wide `plugins.planChanged` replacement (`{"placement":"..."}`) only govern legacy `SessionMeta.plan`. Clients that still show it treat `"floating"` and `"sidebar"` as enabled and absent or other values as hidden; official clients no longer show it. Current daemons do not publish plugin plan placement or derive `plan` from history; older clients ignore [session extension views](#session-extension-views).
- **Reload.** `daemon.reload` takes no parameters: the daemon rereads its own `mogud.json` and enabled plugin sources, then applies only the `plugins` list (including private configuration of enabled plugins, the shared `plugins/config.json`), `planUsage` and `handoff.maxBytes`. Callers cannot supply paths, sources or settings. The result (`proto.ReloadResult`) lists the active plugin IDs, including ones kept at their previous version, and one safe diagnostic per failed plugin. An invalid `mogud.json` returns `backend` and changes nothing; a reload already in progress returns `busy`; older daemons return `unknown_method`. It affects every client (plugin state resets, and the usual `plugins.*` events follow) and is not retried automatically. Local `SIGHUP` does the same.
- **Plan usage.** `usage.plans` returns the cached plan quotas of every backend instance (possibly empty at first) and idempotently subscribes the connection; later changes arrive as full `usage.changed` replacements, only to subscribers, until `usage.unsubscribe` (no params) or disconnect. This direct feed is independent of [plan usage settings](#plan-usage-settings) and unfiltered by the saved switches. Without direct subscribers, only built-in tracking can keep a group polling. The official clients do not subscribe. Each quota (`view.PlanQuota`) names its `instanceId` and `provider` plus an optional `item`, a stable key for that quota within its provider, and carries no credentials, usernames or account identifiers. Every reported window and every credit balance is a separate quota with its own `item`; nothing is merged. The optional `windowMinutes` is the window length the backend reported (10080 for a week), absent when unknown; `credits` / `unlimitedCredits` describe a credit balance.
- **Accounts.** `accounts.list` and `accounts.unsubscribe` follow the same pattern with `accounts.changed`. Items are public login metadata per instance and provider: `driver`, `type` (`oauth` or `api_key`) and an optional `username`. Usernames or emails are visible to every subscribed client; keys, tokens, account IDs and file paths are never sent.
- **Pi Fastmode** uses `fast.get`, `fast.set` and `fast.changed`. Native Codex uses the [per-turn speed](#routed-submissions) instead.
- **Daemon host helpers** also include `models.preview` and `fs.dirs` (directory completion).
- **Git worktree** queries use `fs.git` for a directory without requiring a session. The default returns lightweight status. Request `withLines:true` for Dashboard counts, which can share a two-second cache for the same directory. A truncated status listing (`truncated:true`) gives a lower bound on changed files. Treat omitted added or deleted line counts as zero only when `linesKnown:true`. Line totals sum staged and unstaged text diffs, excluding untracked files and submodules.
- **File completion** uses `fs.files`. Specify `session` for its working directory or leave it empty and pass `cwd` for a draft. The query never starts Pi. Paths are relative to the search root and directories end in `/`. Matching defaults to case-insensitive path substrings. When the daemon echoes a request for `fuzzy:true`, it matches case-insensitive subsequences in order, ranking file names ahead of paths. Without that echo, treat the results as substring matches.
  The current daemon checks up to 20,000 entries. It ranks nonempty fuzzy queries before limiting results and preserves traversal order for empty queries. An omitted or nonpositive `limit` defaults to 80 results. Positive limits are capped at 2,000. Query again when extending the input after a full page. The search follows a symlink naming the root but does not descend through links inside it. Concurrent nonempty fuzzy queries on the same connection and root can share a traversal. Overload can return `busy`. Display only the latest result for the requesting tab.
- **Projects and history.** `projects.add`, `projects.use`, `projects.rename`, `projects.pin`, `projects.delete`, `sessions.rename`, `sessions.delete`.

Ignore any of these if your client does not need them. A script that only sends prompts can skip all of them.

## Errors

| Code | Meaning | What to do |
| --- | --- | --- |
| `bad_request` | Invalid parameters | Fix the request |
| `conflict` | Stale history revision or conflicting reuse of an operation ID | Discard stale pages and resync. For an operation, query the original ID before taking further action |
| `unknown_method` | The daemon does not know the method | Treat the feature as unavailable (for example, an older daemon) |
| `not_found` | Unknown handle, dialog or file | For a session handle: reopen by negotiated `logicalId`; fall back to `file` only for a compatible pure Pi file session |
| `busy` | Session or operation is busy | Wait for idle. Only use `force` on methods that support it and with explicit confirmation. It cannot bypass safety checks when deleting by `logicalId` |
| `read_only` | No usable writer right now (native writer unavailable or busy, history gap). Writes by other processes are not detected | Show the session read-only |
| `backend` | The agent rejected the command or failed | Show the message |
| `unknown` | **The outcome is unknown** (timeout, agent exited) | **Never retry automatically**: the action may already have happened. Let the user decide |
| `internal` | Daemon bug | Report it |
| `shutting_down` | The daemon is stopping | Reconnect later |
| `unavailable` | The requested data cannot be provided; the error's optional `reason` says why (see [Subsession conversations](#7-subsession-conversations) and [Fork from a turn](#8-fork-from-a-turn)) | Explain `reason`; do not treat it as a failed action |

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
- **No built-in TLS, but encrypted WebSockets.** The daemon listens on loopback and, optionally, on literal private IPv4 addresses; every TCP WebSocket uses the [encrypted transport](#transport-encryption). Use a trusted TLS reverse proxy (`wss://`) or an SSH tunnel across the internet, and pair the client.
