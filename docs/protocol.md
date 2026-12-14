# The Mogu Protocol: Write Your Own Client

[简体中文](protocol.zh-CN.md) · [Back to README](../README.md) · [User guide](guide.md) · [Roadmap](../README.md#roadmap) · [Documentation](README.md)

Mogu is **protocol-first**. The daemon `mogud` exposes everything it can do through one documented protocol: JSON messages over a WebSocket. Any program that speaks it is a full Mogu client: a terminal UI, a web page, a mobile app, an editor plugin, a script, a chat bot, or anything else you can think of.

The official terminal client `mogu` is just one implementation. It has no private channel to the daemon: it uses exactly the methods and events described here, and it imports the same [`internal/proto`](../internal/proto/proto.go) definitions any Go client could copy. You do not need Go, an SDK or any code from this repository: a WebSocket library, the [transport encryption](#transport-encryption) (TCP only) and a JSON parser are enough.

> **Status:** protocol version **1**. The project is early, and the protocol will keep growing, but only in backward-compatible ways (see [Compatibility](#compatibility)). No SDKs or bindings for other languages exist yet.

Read [Connecting](#connecting) → [Version check](#version-check) → [Typical client flow](#typical-client-flow). For writes, read [Routed submissions](#routed-submissions) and [Errors](#errors) before sending.

See the [method and event index](guide.md#protocol-overview). The wire names and types live in [proto.go](../internal/proto/proto.go), [routes.go](../internal/proto/routes.go), [pairing.go](../internal/proto/pairing.go) and the display types in [view.go](../internal/view/view.go) and [dashboard.go](../internal/view/dashboard.go). [Snapshot.Apply](../internal/proto/apply.go) defines how to apply patches.

## A complete example

[minimal-client](../examples/minimal-client/main.go) uses only the Go standard library, a WebSocket library and `github.com/flynn/noise` for the encrypted TCP transport. It checks the protocol version, negotiates supported features and lists live sessions. Set `MOGU_OPERATION_ID` to look up an existing operation. It never submits a prompt.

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

**Pairing.** The host opens a window (`mogud --pair`, or `mogud pair open`) that shows a seven-digit, single-use PIN valid for at most two minutes. The client opens `GET /pair` (same prefix as `/ws`, last path segment `pair`), completes the [pairing handshake](#pairing-handshake) and sends one encrypted message `{"version":2,"invite":"<PIN>","label":"<device name>"}`. The daemon replies `{"version":2,"state":"pending","check":"123456","expiresAt":<ms>}`; show the check code to the user, who compares it with the host and approves there. The same connection then receives `{"version":2,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}`. Any other outcome (wrong PIN, attempts used up, host cancel, expiry, disconnect) is `{"state":"failed"}` or a closed connection, without a reason. Accept `approved` only after `pending` on the same connection. The authoritative definitions are in [internal/proto/pairing.go](../internal/proto/pairing.go).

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

<a id="logical-session-negotiation"></a>
### Feature negotiation

Read `daemon.info.features` on **every connection**. Without negotiation the daemon exposes the legacy Pi view. Request `logicalSessionsV1` to list and reopen native sessions. For routed sends, also request `modelRoutesV1` if advertised. When both are offered, send this request after `daemon.info`.

```json
{"id":2,"method":"client.enableFeatures","params":{"features":["logicalSessionsV1","modelRoutesV1"]}}
```

Wait for the response and check the returned feature names. Refresh `sessions.live`, `sessions.list` and `sessions.dirs` once `logicalSessionsV1` is enabled. Routes require both features. `nativeHandoff` and `pluginsV1` are advertisements in `daemon.info` and are absent from the negotiation response.

#### Listing and reopening sessions

`logicalId` is the persistent session ID assigned by Mogu. It differs from the backend's native ID and the temporary `session` handle. Each new session maps to a single native session on one backend instance. Legacy mixed sessions keep their IDs and members.

The session list returns `logicalId`, optional `parentLogicalId`, instance `source`, `availability` and per-instance `discovery` status. A mixed row combines live state across segments and takes its history title from the first segment. `storage_changed` means a different inode replaced the original path, not that it is `missing`. Pass `next` as `cursor` with the same query: a different query or list generation returns `unavailable/list_changed`. Restart at page one. Set `refresh:true` for an explicit asynchronous rescan; `sessions.changed` invalidates the listing. Directory discovery is independent of session pagination. `session.open` takes **one** of `logicalId` and `file`; the returned `session` is a transient subscription handle. A missing file name is not a native session ID. After reconnecting, negotiate `logicalSessionsV1` again and reopen by `logicalId` when available. Only a compatible pure Pi file session can fall back to `file`. Mixed history without verified segment boundaries reports `segments_unavailable` instead of returning a misleading transcript. Opening, subscribing and listing do not acquire a writer.

After negotiation, use `sessions.list {"logicalIds":["id1","id2"]}` to read summaries for up to 200 sessions across projects without opening them. Use this parameter alone. The result includes only visible, non-hidden sessions. Match by `logicalId` and ignore unrelated rows in case an older daemon ignored the filter.

#### Legacy segmented history

These rules apply only to legacy mixed histories. When the ledger contains ordered segments, a negotiated reader gets one timeline through `session.subscribe`. Each block carries optional `source` (instance) and `segmentId`; changes of segment indicate a source boundary, not another user turn. Item/tool IDs are opaque and scoped to the segment. `role:"history_gap"` has `historyGap` `history_unavailable`, `handoff_unverified` or `native_tail_advanced` and does not count as a message. No raw transfer prefix is returned. `native_tail_advanced` means the native history of a sealed segment was appended externally past its fixed boundary: the transcript keeps that boundary, does not show the appended content and does not switch back to that backend. While a handoff is attempting delivery or its outcome is unknown, the source is shown only through the saved tail, never with later appends. An oversized complete subscription returns `unavailable/history_too_large`; a complete subscriber overtaken by such a reload receives `session.closed` with the same reason. Subscribe with `maxBytes`, then use `session.history` and `session.itemChunk` at that revision. Never silently treat one page as the full transcript.

#### Renaming, deleting and hiding sessions

`sessions.rename` accepts `logicalId,name`; for one native Pi history on any Pi instance it renames the native session. For a non-Pi or mixed session this changes only the Mogu alias. `sessions.delete {logicalId}` deletes that native history; `nativeDelete` signals this option on rows without `file`. The hint describes the session type, not readiness. A delete by `logicalId` cannot force past a busy run (including a legacy prompt) or unresolved operations. Refusal stops nothing: it may return `busy` or `unavailable` (for example `writer_busy` or `native_mutation_unavailable`). A delete by `logicalId` requires confirmation that the attached writer is idle. For a client that negotiated `logicalSessionsV1`, renaming or deleting the default Pi instance’s single native session by `logicalId` or `file` checks the exact member, file identity, outstanding operations and writer idleness, not legacy compatibility. `session.selectRoute` alone does not revoke that access; clients without negotiation remain subject to the legacy restrictions. Only deletion by `file` can force a legacy prompt to stop; it cannot bypass outstanding routed operations.

To delete **only if still archived** after negotiating `logicalSessionsV1`, send `sessions.delete {"archivedId":"…"}` for each confirmed row, using its `logicalId` as the value. Omit `file`, `logicalId` and `force`. The daemon checks the archive state again under the same reservation used by `sessions.restore`; a visible row returns `unavailable/delete_changed`. All normal native deletion checks and `deleteAll` confirmation requirements still apply. Older daemons ignore `archivedId` and reject the unaddressed request. Never retry with a different address.

For a Codex or mixed session with `deleteAll` in its summary or metadata, explicitly confirm permanent deletion of **every native history and all Codex-spawned descendant threads**. Then send `sessions.delete {"logicalId":"…","deleteAll":"…"}` with the exact value from the selected row. Omit `file`. The selected route does not determine the scope. Without confirmation these sessions still return `unavailable/hide_only`. If membership changes, refresh and confirm again after `delete_changed`.

The daemon verifies ownership, idleness and pending operations before deleting anything. It deletes each native member once even if several segments use it. Cross-backend deletion has no rollback. An older Codex without deletion support returns `hide_only` if nothing was deleted. `delete_referenced` means Codex refused removal because a fork or attached thread still references this history. In both cases, ask separately before hiding. After `delete_partial`, refresh and confirm again to delete the remaining members. After `delete_unknown`, inspect native history and never retry automatically. A partial or uncertain result can close the old handle with `session.closed` reason `history_changed`. Successfully deleted groups disappear from both regular and hidden lists.

`sessions.hide` and `sessions.restore` take `logicalId`; query `sessions.list({"hidden":true})` to find hidden rows. Hiding does not delete native files. Unnegotiated clients cannot open or mutate a mixed member by reusing an earlier Pi file or handle.

#### Handoff disclosure

When `daemon.info.features` advertises `nativeHandoff`, negotiate the usual `logicalSessionsV1` and `modelRoutesV1` on each connection. Stage selections in the tab. Send `localRoute:true`, `routeId`, optional `thinking` and the current `expectedSelectionVersion` in `session.submit`. Local routes are independent of the shared selection version. Requests without `localRoute` still check the shared selection set by `session.selectRoute`. Use the older protocol when the advertisement is absent.

A same-instance send keeps its handle. A cross-instance `next` creates a new native session. Render its first user message normally, including the Markdown history and current request. Operation receipts keep the submitted session in `logicalId` and identify the destination in `targetLogicalId`. Only the initiating tab tracking this `operationId` should follow it with `session.open` and `session.subscribe`. A `send_attempting` event may precede an approval. Subscribe provisionally then, return to the source on definite non-delivery, and address approvals and stops to the actual destination handle. Query the original operation ID after reconnecting. Never resend automatically.

#### Legacy handoff metadata

The following disclosure fields apply only to legacy mixed histories. The leading `user` or `history_gap` block of a target segment may contain `details.handoff`. A verified example is `{"status":"excerpted","target":"reused","included":{"records":2,"ranges":[[1,1],[4,4]]},"omitted":{"records":2,"ranges":[[2,3]]}}`. `target` means `first` use of this native identity in this legacy mixed session, or `reused`; it is not a claim about model memory. `complete` means no records were omitted **from this transfer's delta**, not that the whole transcript was sent. Ranges are inclusive, one-based logical record ordinals, not turns or item IDs. Each list shows the first three ranges at most; optional `more` counts additional ranges and `records` counts all records in that list. Do not infer coverage for unlisted ordinals. No text, native key, receipt or hash is included.

For legacy segmented handoffs, an ACK without verified readback, a changed input, or an unreadable target yields only `{"status":"unverified"}`. Export redacts plain credentials in curl `-u VALUE`, `-uVALUE`, `--user VALUE`, `--user=VALUE`, combined short options such as `curl -su user:pass`, and URL `user:pass@`; when credentials are ambiguous, the entire optional assistant reply counts toward `omitted`. Required records with ambiguous credentials block the handoff with `handoff_credential_material`. The `-u` rule applies to curl, not to `git push -u` or `sort -u`. Do not interpret tool details as disclosure. Missing metadata (old daemon, first segment, or a window starting after the boundary) makes no claim. Old clients can ignore these fields. `operations.acknowledge` is an explicit decision to stop waiting, not a native receipt. The browser asks for a second confirmation; it does not unlock the native tail, send input or drain the queue.

<a id="routed-submissions-p3-integration"></a>

### Routed submissions

The daemon advertises `modelRoutesV1` when at least one backend is ready at startup. The client must [negotiate](#feature-negotiation) it before using a routed `session.new`. A successful negotiation does not verify login, model availability or permission to perform a particular handoff.

* After negotiation, `models.preview` / `session.models` add `routes`. Treat `routeId` as opaque. In `models.preview`, optional `defaultRoute` identifies the route for a new draft with no user selection from `defaultBackend` (the first enabled instance if unset). If its route is unavailable, the hint is omitted. A routed draft uses `session.new {creationId,cwd,routeId,thinking?}`; an ambiguous creation can be queried via `operations.get {operationId: creationId}`. Do not repeat creation with a new ID.
* When checking a selected instance, `unavailable/model_catalog_timeout` and `unavailable/model_catalog_unavailable` mean the model directory could not be verified. Unlike `route_unavailable`, these are not evidence that the model disappeared. No fallback or automatic resend is performed.
* `session.selectRoute {session,routeId,thinking?,expectedSelectionVersion}` changes the **next** selection only. Its version and the actual active route are separate fields in session metadata. `unavailable/selection_conflict` means refresh the selection and keep the draft, not send it somewhere else.
* Optional `routes[].speeds` lists supported speed overrides. Only a `next` submission may set `session.submit.speed` to a value from that list. Omission inherits the backend setting. `normal` requests standard speed. The queue preserves the choice and the writer checks support again before sending. This field is independent of Pi’s `fast.set`.
* `session.submit {session,operationId,routeId,expectedSelectionVersion,intent,text,images?,speed?,localRoute?,thinking?}` accepts `next`, `steer` or `followUp`. Optional session metadata `switchState` describes the current routing state (`waiting`, `preparing`, `transferring`, `dispatching`, `blocked`, or `unknown`); if absent, do not infer a state or permission to write. Optional `intents` lists the intents available for plain input now; if absent (older daemon), availability is unknown: ordinary input defaults to `next`, except that an eligible busy, unsegmented Pi file session keeps its legacy `steer` default. These hints are published with the session `Revision`. During cross-backend handoff, route selections and `next` inputs can queue; `steer` and `followUp` are refused. A Pi extension command or input hook that handles the input (`handled`) completes the operation immediately as `completed` without a history entry.
* Registration freezes the route, thinking level, speed and attachments. Only the head of the queue reads the source branch. After acceptance, consecutive queued messages from that connection to the same instance follow the new session. Only the first includes history. Other connections retain their queues. Native steer and followUp require the matching active configuration.
* Native handoffs silently mask common credential values in copied history and preserve ordinary terminology. A credential match produces no failure receipt or notification. Unverifiable history, unknown capacity or insufficient space can still yield `handoff_unverified`, `handoff_model_window_unconfirmed` or `handoff_budget`. The current request and attachments follow normal target rules.
* If creation succeeded but the first send was refused, the destination retains its own identity and receipt. A persisted destination can be opened separately. Replaying the same submission never creates or sends again. Use `session.cancelPending {session,operationId}` for unsent entries and `session.resumePending {session}` to resume a paused queue.
* Reconnect by `logicalId` and query `operations.get`; subscribers can also receive `session.operationChanged`. Identical replays of a submit ID return its existing state, differing payloads conflict. Distinguish `queued`, `accepted`, `completed`, `failed`, `cancelled`, `interrupted_unsent` and `unknown`. An accepted send with reason `terminal_unknown` is not a confirmed completion. Queue bodies exist only in daemon memory: retain the draft until native acceptance. Recovery never replays input. `operations.acknowledge {operationId}` records human acknowledgement of an uncertain result; the independent tail fence remains. Acknowledgement alone neither resends the input nor authorizes another write.
* If native acceptance could not be recorded or the necessary native evidence is missing, `session.submit` and `session.resumePending` return `unavailable/reconciliation_required`; neither retries the input. A separate `history_checkpoint_unverified` in `meta.error` means the end of a segmented turn could not be verified. Before dispatch the daemon rereads and commits the checkpoint under the same writer and `bindingEpoch`. If that fails, submit or resume returns `unavailable/history_checkpoint_unverified` without sending. This pre-registration submit refusal and a post-registration `failed/source_tail_unverified` receipt both justify returning the text and any attachments still in memory, not resending them. This barrier is independent of `queuePaused`.
* Recovery checks receipts against the actual native destination and holds idle proof through commit. Only legacy mixed sessions require additional segment and prefix checks.
* For Pi, the stable branch must match the member and file identity. For an `accepted/terminal_unknown` send, the user message nearest the active leaf must be timestamped at or after dispatch (registration if no dispatch time was stored). The assistant tail must be timestamped at or after that user message and not in the future: `stop` or `length` gives `completed`; `error` or `aborted` gives `failed/turn_failed`. With a verified idle branch but no such evidence, including missing native times, the result is `failed/interrupted`, not proof the input never completed. Native history remains authoritative. Unreadable history, including a branch file over 512 MiB or a single JSONL record over 256 MiB, leaves the fence in place.
* For Codex, reconciliation uses the persisted turn ID, not the thread tail. After writer exit and idle history readback, terminal evidence yields `completed` or `failed/turn_failed`; a turn still nonterminal after writer exit yields `failed/interrupted`. Readable idle history can release an acknowledged submit fence; acknowledgement alone cannot. A missing turn does not settle an accepted send. Idle reconciliation does not rewrite an unacknowledged `unknown`. Terminal sends leave `meta.pendingOperations`. An acknowledged receipt stays `acknowledged` and may leave `meta.pendingOperations` before its fence is released. Once verification succeeds and no other barrier remains, new input can proceed; old input is not resent.
* Session subscribers may receive `meta.queuedPreviews`, keyed by operation ID for `next` inputs still in memory. Each preview gives up to 256 characters of text (plus an ellipsis if truncated) and an image count. Display it only for a still-`queued` entry in `pendingOperations`. Previews carry no image data and stay out of receipts. Never restore a draft or resend from a preview. A missing preview says nothing about delivery.
* Failure, abort or uncertainty never releases already queued input. Use `resumePending` or cancel it; new `next` joins the end of a paused, nonempty queue. If idle, writable and the queue is empty, a new `next` dispatches without resuming.
* Operation responses, `session.operationChanged` and `meta.pendingOperations` include an optional `seq` (nondecreasing for one operation ID). Ignore a lower sequence; if either value is absent or zero, use the previous status handling. With `logicalSessionsV1` negotiated, snapshots and `sessions.live` mark hidden sessions with the optional `hidden:true`. A running hidden session stays in `sessions.live`; show it only in the hidden list. Hide/restore refreshes the list and live row without stopping the writer or changing native history.

For a read-only recovery example, run [minimal-client](../examples/minimal-client/main.go) with the paired connection settings and `MOGU_OPERATION_ID` set to the **original** ID. It checks the feature acknowledgement on the new connection, queries the receipt and never submits anything. An old server, a lookup error or `not_found` does not grant a retry. See [backup and restore](guide.md#stop-back-up-and-restore) before changing server versions.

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
- `sessions.list` `{"cwd":"...","limit":N}`: session history on disk, newest first; both fields optional.
- `projects.list`: named project directories, pinned projects first, then most recently used first (`lastUsed` descending; equal values keep the stored order). Every `projects.*` reply and `projects.changed` uses this order; it is only the order of the list sent, not of the stored file. `sessions.dirs`: recently used directories.

Global events keep these lists fresh without polling: `sessions.live` (full replacement), `sessions.changed` (history changed; call `sessions.list` again) and `projects.changed` (full replacement).

### 2. Get a session handle

A `SessionInfo.session` handle can be reclaimed. Keep the daemon identity and `logicalId` for reopening.

The optional `SessionInfo.workingStartedAt` is the start of the current active run in Unix milliseconds on the daemon clock. It appears in `sessions.live`, so a client can show elapsed time without subscribing; correct it with the offset from `daemon.info.now`. It is absent when no run is active and on older daemons. The daemon does not push updates just to advance the clock.

- For a new routed session, keep the draft locally until the first send. Use `models.preview` to choose an available route, then call `session.new` with `creationId`, `cwd` and `routeId` as described in [Routed submissions](#routed-submissions).
- For history, call `session.open` with `{"logicalId":"…"}` after negotiation.
- Legacy Pi clients use `session.new` with `cwd` and optional `provider`, `modelId`, `thinking`, or `session.open` with `{"file":"/abs/path.jsonl"}` for compatible files.

Both return `{"session":{...SessionInfo...}}`. A cold open does not start a writer. Reopening a session whose handle already owns a writer joins that handle's live view; it is not re-read from native history, and the items of a turn that has just finished may arrive as a later `Patch`. An available session without a selected route is not `readOnly`: stage the route locally on a daemon advertising `nativeHandoff`, or use `session.selectRoute` on older route-aware daemons. A healthy legacy multi-segment session reopened by `logicalId` has `readOnly=false` and can use `session.submit` with its existing selection; no new `session.selectRoute` is needed. `unavailable/binding_changed` means the member or binding changed during the request. If membership changes during open and a writer or write barrier prevents the old handle from retiring, the daemon returns this error rather than waiting. Retry the open by `logicalId` and subscribe again. It is not a delivery receipt. Apart from read-only aliases, `readOnly` signals a writer conflict, a history gap or unavailability. After an instance ID change with the same driver and root, a verified single-member history can reopen read-only; the send selection does not migrate. Select a route again before sending.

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

1. On `windowReset:true` or a revision other than the current revision + 1, **resubscribe**. Validate the whole patch before mutating local state.
2. `meta`, if present, replaces your meta wholesale.
3. For `items`, replace the transcript tail starting at the absolute `start` index. In a paged snapshot, keep only the part overlapping the loaded window. Resubscribe if the replacement leaves a gap or truncates before `itemBase`.
4. Apply `deltas` to the resulting items. Ignore nonnegative indices before `itemBase`. Append `text` and `thinking` at `index - itemBase`. Resubscribe on invalid indices, mismatched IDs or deltas targeting a placeholder or tool summary. Advance the revision after success.

Example of two successive patches, starting from revision 6 with item `live-2/0` already at index 8.

```jsonl
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":8,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

See [`Snapshot.Apply`](../internal/proto/apply.go) for the reference implementation. A fresh subscription replaces the local snapshot.

**Paged history.** Without `maxBytes`, subscriptions still return the full snapshot. To fetch just the latest items, send e.g. `{"session":"X","maxBytes":65536}`. This budgets encoded transcript items, not metadata or the entire WebSocket message. Snapshot `itemBase` is the absolute index of the first returned item (default 0). An older daemon may return the full snapshot instead.

- At the top of the loaded history, call `session.history` with `{session,before,revision,maxBytes}`, using the current base as the exclusive `before`. The result `{revision,itemBase,items}` covers exactly `[itemBase,before)`. Prepend it only if the session, revision and boundary still match. A stale revision conflicts: discard the page rather than mixing revisions. At base 0 there is no earlier page.
- An item too large for a page is represented by a placeholder with `deferredBytes`. To load it on demand, call `session.itemChunk` with `{session,index,revision,offset}` (absolute item index; start at byte offset 0). Each reply is `{revision,data,next,done}`. Base64-decode each `data` separately, append the bytes and use `next` as the next offset until `done`. Parse the assembled item JSON only then; never combine chunks from different revisions.
- Add `"lazyToolDetails":true` to a paged subscription (ignored without `maxBytes`) to receive finished tools, including `worker`, as summaries: `toolSummary: true`, an argument hint `toolHint`, a short output preview in `text`, plus identity, status and source fields, without arguments, details, attachments or thinking. Snapshots, history pages and patches budget the summary size, so a large Bash output, file or diff no longer fills a page; summaries are never `deferredBytes` placeholders and advertise no full size. Running tools still stream in full; when one finishes, a later patch replaces it with a summary. Fetch the original only when the user expands it or opens details, through the same `session.itemChunk` call using the item's absolute index and the current revision. Clients may cache the full item and show it in place of the summary until a patch replaces that item or the client resubscribes. Older clients that omit the flag receive full items.
- Patch indices remain absolute; for a loaded item subtract the current base before indexing the local array. On `windowReset: true`, resubscribe with the same byte budget instead of applying the patch. Clients may hold different amounts of history at the same revision.

#### Session extension views

`SessionMeta.extensions` is an optional ordered array sent only to subscribers of this session. No extra WebSocket subscription is needed. The first snapshot can arrive before the views. Replace the whole array with each new `meta` (absent array means empty); a patch without `meta` leaves it untouched. Example element:

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` identifies the stream. The local plugin declaration selects `renderer`, not the payload. Skip unknown renderers and invalid views. Web and TUI use the first valid `todos` view: each entry in the `steps` array has a unique nonempty string `id`, a nonempty string `goal` and a `status` of `pending`, `in_progress` or `completed`. An empty array hides the panel. No legacy `planPlacement` is needed. Treat all backend text as untrusted plain text.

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

For native backend requests, subscribe after negotiating `logicalSessionsV1` and `modelRoutesV1`. Send the displayed `bindingEpoch` and opaque dialog ID with your explicit choice; neither is a native RPC ID. A history-only subscriber sees no native action, scope or answer token. After reconnect, use the new subscription snapshot, never replay an answer. A withdrawn, expired or replaced request cannot be approved. Only a proven unwritten answer to a still-pending request can be offered again, with a fresh ID. An `unknown` answer outcome is not permission to retry. Routed Pi errors expose only a fixed classification, not raw native error text in replies or `session.notify`.

Supported native Codex approvals (`confirm` or `select`) may include `"trustDirectory":"/home/me/work/mogu"`. Display the full path and a non-default **Trust (mogu)** action. Send `"trustDirectory":true` with the session, dialog and `bindingEpoch`, without `value`, `confirmed` or `cancelled`. Clients never choose a path. The daemon rejects unadvertised grants and legacy `trustSession:true`. Native choices such as allowing a specific command or host for a session are separate.

Only a successful one-time answer can persist the bound working directory in [mogud.json](guide.md#mogudjson). If saving fails the current approval may already have taken effect. The daemon automatically submits one-time answers for eligible pending and future approvals in Codex sessions with that exact cwd, across clients and restarts. Claimed, withdrawn and expired requests and ordinary questions are excluded. Commands, network access, file changes and permissions can affect resources outside that directory. Global `trustAll` is configurable only on the daemon host.

Codex async questions use an `input` dialog titled `pi-goui:ask-question:v1`. The JSON string in `placeholder` contains `questions` with `question` and optional `options`. Answer via `session.dialog` with a JSON string in `value`, for example `{"answers":[{"completed":true,"answers":["A"]}],"cancelled":false}`. Supply one answer per question in order. Use `cancelled:true` to dismiss. An explicit answer to an asynchronous assistant message becomes user input, steering the same running turn or starting a new turn after completion. Cancellation sends no input.

### 6. Leave

- `session.unsubscribe` `{"session"}`: this client is done with the session (it closed its tab). When the last subscriber leaves, an idle session is stopped; a busy one keeps running in the background until it has been idle for the daemon's idle timeout.
- `session.close` `{"session","force"?}`: stop the agent for **every** client. A busy session needs `"force":true`. Even on a pure Pi handle, a forced close may include the displayed `bindingEpoch`. If the writer generation changed, nothing is stopped and the reply is `unavailable/stale_binding`; omitting the epoch preserves the unguarded behavior. If a forced close overtakes an ordinary Pi close during its idle check, the ordinary close returns `unavailable/stale_binding` without stopping anything. A concurrent close returns `unavailable/binding_closing` while the controller releases its writer or a native rename or deletion by `logicalId` is still in progress. While the native process exits, other subscribers can still read history but new writes are refused. Failed writer cleanup returns `unavailable/cleanup_pending` and keeps the write barrier. An in-flight send with no confirmed outcome stays uncertain and is never automatically resent.
- Dropping the connection is not an unsubscribe. Running sessions wait for the idle timeout, so a client can reconnect, reopen, and subscribe. Use `session.open` with `logicalId` if known and `logicalSessionsV1` is negotiated on the new connection; fall back to `file` only for a compatible pure Pi file session.
- The `session.closed` event means the handle is gone (for example the session was deleted). If a later request returns `not_found`, discard the stale handle. If the session still exists, reopen by negotiated `logicalId`, or by `file` only for a compatible pure Pi file session.
- `daemon.shutdown` requests shutdown of the whole daemon and affects every client. Reserve it for an explicit administrative action.

### 7. Worker task conversations

A Worker tool item (`toolName` `worker`, `details.kind` `worker-ui`) lists its tasks in `details.tasks`; a task that saved a recording has `transcript: {"version":1,"id":"<uuid>"}`. `session.workerTranscript` returns that task's own conversation as ordinary display items, the same `view.Item` blocks as the session transcript (the history the task inherited from its fork is left out). Address the task by recording id, or by the Worker item's `toolId` and the task's `index`. A routed reader must be subscribed to the current pure Pi writer; echo the snapshot's `bindingEpoch` (optional only on its first generation). A selection for the next turn does not redirect this read. Mixed histories, stale epochs and recordings not declared by a live tool on this writer cannot be read through another bridge:

```jsonl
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
- **Plugins (`pluginsV1`).** The feature is an advertisement in `daemon.info.features` and needs no `client.enableFeatures`. `daemon.info.pluginCommands` lists the current qualified command names (`pluginId.command`); omitted means none. When a reload on the daemon host changes that list, `plugins.commandsChanged` sends the full replacement to every connection as `{"commands":[...]}` (`{"commands":[]}` when empty, never a bare array). A list event received after the `daemon.info` reply supersedes it. `plugins.run` runs one command with `name` and optional plain-text `args`; the result (`notify`, `editor`) goes only to the requester. Show `notify` as a notice and offer `editor` as an unsent draft; never submit it or run it as a command. A timeout, error or disconnect leaves the outcome unknown: do not resend automatically. `pluginCards` in `view.Dashboard` are plain-text cards (`id`, `title`, `text`) delivered only through Dashboard subscriptions; sanitize them like other backend text and never render them as HTML or Markdown. `pluginMeters` in `view.Dashboard` are meter cards `{"id","title","titleZh"?,"meters":[...]}` (`id` is the plugin ID, sorted by it; meters as in the sidebar footer below, up to 64), also delivered only through Dashboard subscriptions and independent of history; omitted means none. Clients render them with the same rules as the footer and show nothing when absent. Plugin IDs match `[a-z][a-zA-Z0-9_-]{0,31}` (case-sensitive); the local command name matches `[\p{L}\p{N}_-]{1,32}` (case-sensitive, so `todo.待办` is valid). The wire always uses the qualified `id.name`; short names are a client-side convention. Official clients accept `/name [args]` for the registered name and `/id.name [args]` to pick a plugin, then call `plugins.run` with the qualified name. Precedence is client built-in commands, then plugin commands, then Pi commands. When several plugins register the same short name, the short name is ambiguous: the client keeps the draft, sends nothing and asks for `/id.name`. Names removed by a reload stay reserved only for the current connection; after reconnecting, an unknown slash command may go to Pi as before. The legacy form `/plugin:id.name` remains reserved and is always intercepted, even if the command is unknown or the daemon is older, so its arguments never become a prompt.
- **Plugin sidebar (`pluginsV1`).** `daemon.info.pluginSidebar` lists the daemon's current plain-text sidebar items; omitted means none. Items reuse `view.PluginCard` (`id`, `title`, `text`), sorted by the qualified `id` (`pluginId.name`). They are independent of Dashboard cards: names do not clash with `pluginCards`, and no `dashboard.subscribe` is needed. When the list changes, `plugins.sidebarChanged` sends the full replacement `{"items":[...]}` to every authenticated connection (`{"items":[]}` clears it, never a bare array). The daemon may coalesce rapid intermediate changes, but the final state is always sent. An event received after the `daemon.info` reply supersedes that snapshot, including one that arrives while `client.enableFeatures` is still being negotiated. Items belong to the daemon host, not to a session: render them for the workspace host the sidebar is showing, not the host of the active conversation. Items are read-only and carry no actions. Sanitize the text like other backend text (no HTML, Markdown or terminal controls). Older clients ignore the field and event; an older daemon simply omits them.
- **Plugin sidebar footer (`pluginsV1`).** `daemon.info.pluginFooter` is the optional `view.PluginFooter` `{"title","titleZh"?,"meters":[...],"details"?:[...]}` shown in the sidebar footer with a hover/tap detail; each meter is `{"label","short"?,"percent","tone"?,"resetAt"?}` (`percent` 0–100, `tone` empty, `"warning"` or `"danger"`, `resetAt` Unix milliseconds). `details` (`view.PluginFooterDetail`, at most 64) are text rows `{"label","value","tone"?,"resetAt"?}` shown only in the hover/tap detail after the meters, never in the compact row or the Dashboard. `meters` holds at most 8 and may be empty when `details` is not; clients then show a neutral entry (no percentage) that opens the detail. Omitted means no footer: clients show nothing there and do not fall back to `usage.plans`. `plugins.sidebarChanged` also carries `footer`; the event replaces items and footer together, and an absent `footer` clears it. Use `titleZh` for Chinese UIs when present, color meters only by `tone`, derive a missing `short` from `label`, and count reset time on the daemon's clock. Like items, the footer belongs to the browsed daemon host. The `planUsage` example plugin produces both this footer and its Dashboard `pluginMeters` card; the official clients do not call `usage.plans` for either.
- **Plugin settings (`pluginSettingsV1`).** Advertised in `daemon.info.features`; needs no `client.enableFeatures` and leaves `pluginsV1` unchanged. `plugins.list` (no params) returns `proto.PluginList`: plugins with a safe source in the daemon's `plugins/` directory (each listing reads at most 256 directory entries) plus every configured or running plugin, even if its source is missing or beyond that limit, sorted by `id`. Listing never executes Lua. Each `proto.PluginInfo` has `id`, `name` (from an optional `-- @name <name>` header comment, else the ID), `description` (optional `-- @description <text>`, else `""`), `enabled` (listed in `mogud.json`), `active` (running) and `available` (a safe readable source exists; it may still fail to load). `plugins.setEnabled` (for example `{"id":"planUsage","enabled":true}`) sets a target state (not a toggle; `enabled` is required): the daemon rewrites only the `plugins` list in its own `mogud.json`, keeping other keys, then starts or stops only that plugin, leaving other VMs running. It affects every client, never installs a missing source and accepts no paths, sources or other settings. It returns the updated `PluginList`. Do not resend automatically after an unknown outcome; refetch `plugins.list`. After an enable, disable, usage-source change, catalog update or reload, every connection may receive `plugins.changed` (`{}`, an invalidation): refetch `plugins.list` if you show it. `PluginInfo.usage` (optional) marks a plugin that subscribes to plan usage or has a standalone `-- @usage` line in its leading header comments, so its sources can be configured while it is off; the tag does not subscribe, the plugin must still call `mogu.usage.subscribe()` in `setup`. `PluginList.usageSources` (optional) lists one `proto.PluginUsageSource` per usage plugin and reported quota item (`id` is the plugin ID, plus `instanceId`, `provider`, `item`, a display-only `label` and `enabled`). The items are exactly those the instances have actually reported, never prefilled per provider, so two items of one provider (for example Claude and Fable) are separate entries; before any enabled subscriber has received data the list is empty, and `plugins.list` never subscribes or fetches. Items whose polling has stopped are kept with their last known label so they can be re-enabled. `plugins.setUsageSource` (`proto.PluginSetUsageSourceParams`, all fields required, e.g. `{"id":"planUsage","instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`) sets a target state for that exact identity and returns the updated `PluginList`. It applies at once for every client, only to that plugin: the item disappears from its `mogu.usage.plans()` and so from its sidebar footer and Dashboard meters, while other plugins and `usage.plans` subscribers are unaffected. An upstream request is still made while any subscriber needs another item it returns, and stops only when none does. The daemon persists the preference in its state directory.
- **Legacy plan placement (`pluginsV1`).** `daemon.info.planPlacement` and the connection-wide `plugins.planChanged` replacement (`{"placement":"..."}`) only govern legacy `SessionMeta.plan`. Official clients treat `"floating"` and `"sidebar"` as enabled and absent or other values as hidden. New daemons do not derive `plan` from history; older clients ignore [session extension views](#session-extension-views).
- **Reload.** `daemon.reload` takes no parameters: the daemon rereads its own `mogud.json` and enabled plugin sources, then applies only the `plugins` list (including private configuration of enabled plugins, the shared `plugins/config.json`) and `handoff.maxBytes`. Callers cannot supply paths, sources or settings. The result (`proto.ReloadResult`) lists the active plugin IDs, including ones kept at their previous version, and one safe diagnostic per failed plugin. An invalid `mogud.json` returns `backend` and changes nothing; a reload already in progress returns `busy`; older daemons return `unknown_method`. It affects every client (plugin state resets, and the usual `plugins.*` events follow) and is not retried automatically. Local `SIGHUP` does the same.
- **Plan usage.** `usage.plans` returns the cached plan quotas of every backend instance (possibly empty at first) and idempotently subscribes the connection; later changes arrive as full `usage.changed` replacements, only to subscribers, until `usage.unsubscribe` (no params) or disconnect. The daemon polls only while a connection has explicitly subscribed or an enabled plugin is subscribed; the official clients do not subscribe. Each quota (`view.PlanQuota`) names its `instanceId` and `provider` plus an optional `item`, a stable key for that quota within its provider (the same key plugins see as `plan.item` and send to `plugins.setUsageSource`), and carries no credentials, usernames or account identifiers. Every reported window and every credit balance is a separate quota with its own `item`; nothing is merged. The optional `windowMinutes` is the window length the backend reported (10080 for a week), absent when unknown; `credits` / `unlimitedCredits` describe a credit balance.
- **Accounts.** `accounts.list` and `accounts.unsubscribe` follow the same pattern with `accounts.changed`. Items are public login metadata per instance and provider: `driver`, `type` (`oauth` or `api_key`) and an optional `username`. Usernames or emails are visible to every subscribed client; keys, tokens, account IDs and file paths are never sent.
- **Pi Fastmode** uses `fast.get`, `fast.set` and `fast.changed`. Native Codex uses the [per-turn speed](#routed-submissions) instead.
- **Daemon host helpers.** `models.preview`, `fs.dirs` (directory completion), `fs.files` (`@file` completion: by `session`, or by `cwd` when `session` is empty for a draft; never starts Pi; optional `fuzzy:true` asks for a case-insensitive in-order subsequence match with file names ranked first, and a supporting daemon echoes `fuzzy:true` in the result, otherwise the query is a case-insensitive path substring), `fs.git` (work tree summary).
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
- **No built-in TLS, but encrypted WebSockets.** The daemon listens on loopback and, optionally, on literal private IPv4 addresses; every TCP WebSocket uses the [encrypted transport](#transport-encryption). Use a trusted TLS reverse proxy (`wss://`) or an SSH tunnel across the internet, and pair the client.
