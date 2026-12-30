# The Mogu Protocol (v16)

[Documentation](../README.en.md#documentation) · [Architecture](architecture.md) · [Protocol index](#protocol-index) · [简体中文](protocol.zh-CN.md)

The terminal client (`mogu`, TUI), Web, and third-party clients all use the same public WebSocket JSON RPC v16 protocol to reach `mogud`. The official clients have no special API. You need a WebSocket library, a JSON parser, and [transport encryption](#transport-encryption) for TCP. You don't need Go or this repository's code.

1. [Connect and authenticate](#connecting). TCP `auth: 3` is independent of the JSON protocol version.
2. [Check the protocol version](#version-check). Protocol 16 needs no [feature negotiation](#feature-negotiation). Incompatible connections [are rejected](#compatibility).
3. Follow the [typical flow](#typical-client-flow) to discover, subscribe to, and act on sessions. For a working example, see the [minimal Go client](../examples/minimal-client/main.go).

**Before writing, read [Routed submissions](#routed-submissions) and [Errors](#errors).** If a submission reply is lost, look up the original `operationId`. Never resend automatically.

Authoritative wire definitions live in [proto.go](../internal/proto/proto.go), [routes.go](../internal/proto/routes.go), [pairing.go](../internal/proto/pairing.go), [view.go](../internal/view/view.go), and [Snapshot.Apply](../internal/proto/apply.go).

| Looking for | Section | Key endpoints / methods / events |
| --- | --- | --- |
| Connecting, pairing, Noise encryption | [Connecting](#connecting) · [Transport encryption](#transport-encryption) | `/ws`, `/pair`, `/healthz`, `/web/local` |
| Framing, ordering, version check | [Messages](#messages) · [Version check](#version-check) | `daemon.info`, `client.enableFeatures` |
| Discovery, session lists, deletion, worktrees | [1. Discover](#1-discover) · [Listing and reopening](#listing-and-reopening-sessions) · [Renaming, deleting and hiding](#renaming-deleting-and-hiding-sessions) · [Git worktrees](#git-worktrees) | `sessions.live`, `sessions.list`, `sessions.delete`, `projects.list`, `worktrees.list` |
| Handles, subscribe, patches, paging | [2. Get a session handle](#2-get-a-session-handle) · [3. Subscribe and follow](#3-subscribe-and-follow) | `session.new`, `session.open`, `session.subscribe`, `session.patch`, `session.history`, `session.itemChunk` |
| Tool views, Codex changes, extensions | [Declarative tool views](#declarative-tool-views) · [Native Codex file changes](#native-codex-file-changes-and-unknown-items) · [Session extension views](#session-extension-views) | `session.toolView` |
| Routed send, receipts, handoff, actions | [4. Act](#4-act) · [Routed submissions](#routed-submissions) · [Handoff disclosure](#handoff-disclosure) | `session.submit`, `session.handoff`, `operations.get`, `operations.acknowledge`, `session.abort`, `session.compact` |
| Dialogs/questionnaires, close/idle, fork | [5. Answer dialogs](#5-answer-dialogs) · [6. Leave](#6-leave) · [7. Fork from a turn](#7-fork-from-a-turn) | `session.dialog`, `session.close`, `session.fork`, `session.closed` |
| Plugins, settings, quotas, host queries, previews | [Other subscriptions and data](#other-subscriptions-and-data) | `plugins.run`, `plugins.act`, `session.summary`, `backend.tools`, `delegates.list`, `usage.settings`, `fs.preview`, `daemon.reload` |
| Errors, compatibility, client scope, example | [Errors](#errors) · [Compatibility](#compatibility) · [What belongs to the client](#what-belongs-to-the-client) · [A complete example](#a-complete-example) · [Protocol index](#protocol-index) | Complete method / event / error index |

## Connecting

| Endpoint | Auth | Purpose |
| --- | --- | --- |
| `GET /ws` | device or embedded Web credential, proven inside the encrypted channel | The protocol. One WebSocket per client connection |
| `GET /pair` | Noise with a single-use invite | Pairing: obtain a device credential |
| `GET /healthz` | none | Liveness check: `{"ok":true,"protocol":16,"auth":3}` |
| `GET /` | none | Embedded Web UI, if built in |
| `POST /web/local` | same origin on an eligible listener | Temporary embedded Web credential |

The daemon listens on loopback, `127.0.0.1:8765` and, if available, `[::1]:8765` by default, and optionally on literal private IPv4 addresses (`mogud --listen`, comma separated). From another machine, connect with `wss://` through a trusted TLS reverse proxy, with `ws://` through an SSH tunnel to a loopback address, or, on a private network, with `ws://` to the daemon's private IPv4 address. On TCP, both WebSocket paths always run the [encrypted transport](#transport-encryption), including over plain `ws://`; TLS or SSH add an outer layer. Do not use plain `ws://` to a public address or a host name, and do not follow redirects.

The daemon's private token is never accepted over TCP. Send no credential or PIN in the upgrade: the daemon refuses with HTTP `401` an `Authorization` header, a URL query, or an incorrect subprotocol offer. Revoking a device closes its open connections. JSON requests start after the handshake below.

**Pair a device.** See [pairing.go](../internal/proto/pairing.go) for the wire types.

1. On the host, run `mogud --pair` or `mogud pair open` to display a single-use, 43-character invite (`PIN:`) valid for at most two minutes.
2. Open `GET /pair` (replace the final `ws` path segment with `pair`). Complete the [pairing handshake](#pairing-handshake), then send one encrypted message: `{"version":3,"invite":"<PIN>","label":"<device name>"}`.
3. On `{"version":3,"state":"pending","check":"123456","expiresAt":<ms>}`, display the check code. The user compares it with the host's code and approves on the host.
4. Accept `{"version":3,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}` **only after `pending` on the same connection**. Use the credential to connect to `/ws`.

A wrong PIN, exhausted attempts, host cancellation, expiry or disconnect yields `{"version":3,"state":"failed"}` or a closed connection, without a reason.

**Where the URL and credential come from.**

- A remote client that needs pairing (including standalone Web) gets its credential by pairing; the user supplies the URL. The official client reads `MOGU_URL` and `MOGU_TOKEN` (the device credential); doing the same keeps your client familiar. See [Pairing and remote access](configuration.md#pairing-and-remote-access).
- Embedded Web links use `http(s)://host[:port]/#pin=…`. Derive `ws(s)://host[:port]/ws` from the page origin. Remove the fragment before connecting. An explicit `#daemon=…&pin=…` takes precedence; never fall back on an invalid address.
- Embedded Web can request a credential via `POST /web/local` (no query; plain text, `no-store`). Issuance and use on `/ws` require the same listener, matching port and exact HTTP `Origin`. On loopback (`localWebAutoConnect`, default on), the peer must be loopback and the host must match the listener IP or be `localhost`. Private listeners require explicit `trust@` and a literal private IPv4 host, which may differ from the bind IP for TCP forwarding. Forwarded headers never grant access. Anyone reaching an enabled listener can use it. Keep the credential in memory and request it again on reconnect. It expires with the listener and is not a paired device.
- Local clients of the official TUI do not pair: they use the private Unix socket `<state dir>/daemon.sock` (mode `0600`) with the daemon's private token, both found in the discovery record `<state dir>/daemon.json` (mode `0600`, fields `pid`, `url` (first loopback listener, otherwise the first listener), `urls` (all listen addresses), `web` (optional, embedded UI available), `socket`, `token`, `agentDir`, `startedAt`; see `Endpoint` in [proto.go](../internal/proto/proto.go)). The private token is accepted only on that socket, never over TCP. The file is removed when the daemon exits cleanly.

**Message size.** Snapshots of long sessions can be several megabytes. Limits apply to each decrypted JSON message: the daemon accepts up to 16 MiB on `/ws` and 1 KiB on `/pair`; official clients accept 128 MiB and 4 KiB.

### Transport encryption

`/healthz` reports the TCP transport version (`auth: 3`) and JSON protocol version (`protocol: 16`). The `/ws` upgrade rejects a mismatched RPC version. On the private Unix socket, offer only `mogu.rpc.v16` for `/ws` and verify that it is selected. Use the private token in `Authorization` and unencrypted JSON text frames.

Over TCP, offer exactly `mogu.noise.v1, mogu.rpc.v16` in that order in one `Sec-WebSocket-Protocol` header for `/ws`, and only `mogu.noise.v1` for `/pair`. Verify that the daemon selected `mogu.noise.v1` on either path. Every later message is a binary WebSocket message; never fall back to plaintext. Notation: strings are UTF-8, `||` concatenates, `HMAC` is HMAC-SHA256. Both paths use `Noise_NNpsk0_25519_ChaChaPoly_SHA256` with empty handshake payloads, so each Noise handshake message is 48 bytes (ephemeral key and tag). The daemon allows 10 s for a handshake and at most 16 concurrent `/ws` and 4 `/pair` handshakes (more get HTTP `503`).

**`/ws` (paired device or embedded Web).**

1. `V = SHA-256(credential)` over the whole `mogu_dev_…` string. Pick a random 32-byte `nonce`. `tag = HMAC(V, "mogu.noise.v1/lookup" || nonce)`, `psk = HMAC(V, "mogu.noise.v1/key" || nonce)`, `prologue = "mogu.noise.v1/ws" || nonce || tag`.
2. Client → `nonce || tag || msg1` (112 bytes). The daemon matches `tag` against its stored hashes and, for eligible requests, the temporary credential hash; with no match it closes with code `4401`.
3. Daemon → `msg2` (48 bytes). The client sends nothing more until `msg2` authenticates.
4. The first encrypted message from the client is the credential itself (not JSON). The daemon checks `SHA-256(credential) = V` and answers the encrypted text `ok`, then for paired devices rechecks the device against its current list before handling requests (a device revoked meanwhile may see `ok` and then be closed). Only after `ok` send JSON. The stored hash alone does not grant access.

Close code `4401` is unauthenticated. Report it as "credential not accepted", but never delete the credential, try another one or fall back because of it.

<a id="pairing-handshake"></a>**`/pair` (PIN).**

1. The host encodes 32 cryptographically random bytes as 43 unpadded base64url characters. Accept only canonical encodings (including zero unused bits). Use the decoded 32 bytes directly as the Noise `psk`, with `prologue = "mogu.noise.v1/pair"`. Never substitute a short code or a user-chosen password.
2. Client → `msg1` (48 bytes, no prefix). A complete message spends one of the window's 5 attempts, shared by all clients and never refunded, even on authentication failure or disconnect. After verification, daemon → `msg2` (48 bytes).
3. Only after verifying `msg2` does the client send the encrypted pairing JSON above, with the original 43-character string as `invite`. Close on handshake failure; never fall back to the old 7-digit PIN.

**Records.** Each direction uses its Noise transport cipher (counter nonces, empty associated data). A JSON message is split into chunks of at most 65,518 bytes. Each chunk gets one leading flag byte (`1` = more follows, `0` = last) and is encrypted into one binary WebSocket message of at most 65,535 bytes. Non-final chunks must be full. Empty messages, other flags, oversize messages and failed decryption (tampering, replay, reordering, truncation) end the connection; never reuse its keys. Deliver a message only after all of its chunks authenticate.

**Protects** the PIN, credential and every frame from eavesdropping and modification on the network path, with fresh ephemeral keys per connection. **Does not protect:** traffic metadata (addresses, timing, sizes, path) or `/healthz`; a browser page whose code can be altered (for example served over plain `http://`); an already leaked credential (revoke it and pair again). The hashes in `paired-devices.json` authenticate the daemon: whoever holds them can impersonate the daemon to those devices and receive their credentials, so protect that file as a secret. This design has not been independently audited.

## Messages

Each logical message is a JSON object. TCP carries it in one or more [encrypted binary records](#transport-encryption); the private Unix socket carries it in one WebSocket text message. The object has one of three shapes (`Frame` in proto.go):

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
{"id":1,"result":{"version":"0.2.1","protocol":16,"features":[],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

### Ordering

Frames sent to one connection are totally ordered and consistent with the daemon's state. A response that carries a snapshot is sent before any patch produced after that snapshot, and the patches of one session carry consecutive revision numbers. A client that falls too far behind is disconnected; reconnecting and subscribing again is always safe.

## Version check

Call `daemon.info` first and compare `protocol` with the version you implement (currently `16`). The version only changes for incompatible changes; within a version, the daemon may add methods, events and fields at any time. `now` is the daemon's clock (Unix milliseconds), useful for countdowns when client and daemon clocks differ. `/healthz` also reports the protocol version without authentication.

The optional `daemon.info.buildRevision` identifies the mogud build (short Git revision, with `-dirty` for local changes). Use `protocol` for compatibility decisions. Builds without revision metadata omit the field.

### Feature negotiation

Protocol 16 includes all current methods and events. `daemon.info.features` is `[]`. The optional `client.enableFeatures` request returns `{"features":[]}`; no negotiation is needed. Backend and route availability still vary. The handshake rejects any protocol version mismatch. Feature negotiation cannot downgrade the protocol.

## Typical client flow

Use a distinct ID for each scope.

| ID | Lifetime and use |
| --- | --- |
| Frame `id` | Match one request and response on this connection. |
| `logicalId` | Reopen a session on the same daemon across reconnects. |
| `session` | Address a temporary handle for subscriptions and actions. |
| `operationId` | Look up the original submission after a lost reply. |
| `bindingEpoch` | Guard an action against a change of writer. |

### 1. Discover

- `sessions.live`: sessions that are running on the daemon now (they have an agent process).
- `sessions.list` `{"cwd":"...","limit":N}`: session history on disk, newest first; both fields optional. Clients can page and search it on the daemon (see [indexed lists](#listing-and-reopening-sessions)).
- `projects.list`: named project directories, pinned projects first, then most recently used first (`lastUsed` descending; equal values keep the stored order). Every `projects.*` reply and `projects.changed` uses this order; it is only the order of the list sent, not of the stored file. `sessions.dirs`: recently used directories.
- A project reference combines its name and directory. Several names may share a directory. An edit that creates a duplicate pair, addresses an ambiguous pair or would exceed the 4 MiB file limit returns `bad_request` and preserves the stored list.

Global events keep these lists fresh without polling: `sessions.live` (full replacement), `sessions.changed` (history changed; call `sessions.list` again) and `projects.changed` (full replacement).

#### Listing and reopening sessions

`logicalId` is the persistent session ID assigned by Mogu. It differs from the backend's native ID and the temporary `session` handle. Each new session maps to a single native session on one backend instance.

- **Read a row.** Look for `logicalId`, optional `parentLogicalId`, instance `source`, `availability` and per-instance `discovery` status. `storage_changed` means another inode replaced the original path, not that the file is `missing`.
- **Page or refresh.** Pass `next` as `cursor` with the same query. If the query or list generation changes (`unavailable/list_changed`), restart at page one. Set `refresh:true` for an asynchronous rescan. On `sessions.changed`, fetch the list again. Directory discovery is independent of pagination.
- **Reopen.** Pass exactly one of `logicalId` and `file` to `session.open`. Use `file` for an explicit initial open and `logicalId` to reopen. Use the returned `session` as a temporary handle.
- **Read without a writer.** Listing, opening and subscribing do not acquire a writer.
- **Delegated sessions.** In `SessionInfo` and `SessionSummary`, optional `delegatedBy` names the delegating session’s `logicalId` on the same daemon. Unlike `parentLogicalId` (a fork), this does not imply shared history. Ordinary lists exclude children before counting and pagination, except when an earlier version permanently deleted the parent but kept the child. Such rows retain `delegatedBy`. Directory suggestions still exclude all children. Explicit `logicalIds` lookups, archives and `sessions.live` retain them. Use live child activity and outstanding requests on the parent row; open a child by its own `logicalId`.
- **Hidden sessions.** Snapshots and `sessions.live` mark hidden sessions with the optional `hidden:true`. A running hidden session stays in `sessions.live`. Omit its ordinary sidebar row. If a hidden child needs approval or an answer, link to the request from the parent row, or show an unnamed action when that row is unavailable. Opening the request does not restore the session. Hide/restore refreshes the list and live row without stopping the writer or changing native history.

- **Indexed lists.** Send `indexed:true` to answer from the daemon's session index and in-memory titles without waiting for native history; the default page is 20. `query` or `source` implies `indexed`. Without `indexed`: 200 rows per page and titles read synchronously. `total` counts every match of the current directory filter, `hidden`, `query` and `source`, including `0`. The search does not cover transcript bodies, and no body text is persisted. Missing native names and search previews are filled in the background on a best-effort basis, even for rows with an indexed alias: `titlesPending:true` means titles are still loading, so a search may find more after the next `sessions.changed`. Very large searches have a bounded background budget, so a title not yet loaded can be missed. The continuation also covers the filters and the matching rows; when they change, restart at page one on `list_changed`.

`sessions.list {"byLastUser":true}` sorts by the last confirmed user send, newest first. It works on plain pages, including `indexed` and either `cwd` or `projectCwd`, but not with `query`, `source` or `logicalIds`. Keep the sort fixed across pages. Rows with known times precede unknown ones, which fall back to `modified` order.

On `byLastUser` pages, `SessionSummary` includes optional `lastUserAt`, also available in `SessionInfo` on `sessions.live`. It is the original dispatch time in Unix milliseconds, omitted when unknown. Assistant output and turn completion do not advance it.

`sessions.list {"projectCwd":"/app"}` matches one project path against either the recorded `projectCwd` or the actual `cwd`. This optional filter excludes both `cwd` and `logicalIds`. A `cwd` filter still matches only the exact working directory. Keep the project, filters and page size fixed across list and search pages.

`SessionInfo` and `SessionSummary` expose optional `projectCwd`; default to `cwd` when absent. Match either path for Recents, current-project history and live updates. A fork created by `session.fork` inherits the original session's project. Removing a worktree does not erase indexed ownership. No ownership is inferred for native sessions in independently managed worktrees.

Use `sessions.list {"delegatedBy":"parent-id"}` to page through published direct children across projects, including archived ones. Pending creations do not enter the page or its total. This implies `indexed` and accepts only `indexed`, `limit` and `cursor`. A child's optional `lastDispatch` is the recorded outcome of the latest delegated task (`completed`, `failed` or `interrupted`). Omission means no known final outcome. Prefer live activity or pending requests over that outcome; idle alone does not imply success.

Use `sessions.list {"logicalIds":["id1","id2"]}` to read summaries for up to 200 sessions across projects without opening them. Combine it only with `indexed`. The result includes only visible, non-hidden sessions. Match by `logicalId` and ignore unrelated rows.

#### Renaming, deleting and hiding sessions

`sessions.rename` takes `logicalId,name` or, for a session with a public file path, `file,name`. On every backend it sets only the alias in the Mogu index, even during a run. It neither stops the writer nor writes native history.

Since protocol 15, `SessionInfo` and `SessionSummary` no longer return a combined `name`. They always include `indexName` (the indexed alias, including a delegated session’s initial `title`), `nativeName` (the known native name), and `title`, with empty strings for missing values. Native renames update `nativeName` without overwriting or clearing `indexName`. `mogud` chooses `title` from `indexName`, then `nativeName`, then the first visible user message with text. Only the message fallback collapses whitespace and is limited to 100 Unicode code points including the ellipsis. Clients display `title` directly or a localized placeholder if empty. In history lists, `firstMessage` is a separate search preview. Reconnecting does not replay offline native renames.

`sessions.delete {logicalId}` deletes a single native Pi history on any Pi instance; `nativeDelete` signals this option on rows without `file`. The hint describes the session type, not readiness. Neither `file` nor `logicalId` deletion can force past a busy run or unresolved operations. Refusal stops nothing: it may return `busy` or `unavailable` (for example `writer_busy` or `native_mutation_unavailable`). Deletion requires confirmation that the attached writer is idle. Deleting the default Pi instance’s single native session by `logicalId` or `file` checks the exact member, file identity, outstanding operations and writer idleness.

`sessions.delete` can permanently remove an entry for a single native Pi session whose `.jsonl` is missing. For a confirmed missing session, the list omits the old path and signals deletion by `logicalId` with `nativeDelete`. Use `archivedId` for a still-archived session. A cached `file` for the default Pi instance can clear a missing entry only if it uniquely identifies an unarchived session. The original instance must verify the original storage root and confirm the file is absent. A list status, an unreachable root, a symlink, a replacement file or a permission error is not proof of absence. A writer or outstanding operation blocks deletion even with `force`. Success records permanent deletion in the index, retaining ownership and receipts without deleting any files.

To delete **only if still archived**, send `sessions.delete {"archivedId":"…"}` for each confirmed row, using its `logicalId` as the value. Omit `file`, `logicalId` and `force`. The daemon checks the archive state again under the same reservation used by `sessions.restore`; a visible row returns `unavailable/delete_changed`. All normal native deletion checks and `deleteAll` confirmation requirements still apply. Never retry with a different address.

For a Codex session with `deleteAll` in its summary or metadata, explicitly confirm permanent deletion of **every native history and all Codex-spawned descendant threads**. Then send `sessions.delete {"logicalId":"…","deleteAll":"…"}` with the exact value from the selected row. Omit `file`. The selected route does not determine the scope. Without confirmation these sessions still return `unavailable/hide_only`. If membership changes, refresh and confirm again after `delete_changed`.

For Antigravity CLI, use the same `deleteAll` confirmation and warn that the CLI may also remove spawned subagents. The daemon passes only the selected full ID to `agy conversations clean --yes`, without a preview or a store-wide idle check. For an existing session, it records deletion only if the command succeeds and the selected database is gone. If an archived session’s database is already missing, the daemon skips the command and clears the archive entry only after confirming that the ID has no summary or upload directory. A failed command may already have removed data. An ambiguous result returns `delete_unknown` and blocks writes and further deletion attempts for that session until `mogud` restarts.

Before deletion the daemon verifies ownership and checks for pending operations. It must confirm that any attached writer for the target is idle and release it normally. With no attached writer, the daemon leaves cleanup to Antigravity CLI without checking a separate native idle flag. An older Codex without deletion support returns `hide_only` if nothing was deleted. `delete_referenced` means Codex refused removal because a fork or attached thread still references this history. In both cases, ask separately before hiding. After `delete_partial`, refresh and confirm again to delete the remaining members. After `delete_unknown`, inspect native history and never retry automatically. A partial or uncertain result can close the old handle with `session.closed` reason `history_changed`. Successfully deleted groups disappear from both regular and hidden lists.

**Direct subagents.** Permanent deletion of a parent always includes all its direct children (`delegatedBy`), including archived sessions and native subthreads, not forks via `parentLogicalId`. Before confirmation, call read-only `sessions.deletePreview` with the same address (`file`, `logicalId` or `archivedId`) and `deleteAll` selector as `sessions.delete`. It returns `{}` when there are no direct children, otherwise `deleteSubagents`, `subagentCount` and optionally `subagentWorktreeCount`.

Show the child and exclusive worktree counts in the single permanent deletion confirmation. Warn about loss of uncommitted and untracked files. After confirmation, preserve the address and `deleteAll` and echo `deleteSubagents` unchanged. It binds the group and verified checkout identities. A missing or mismatched token, including a child added after an empty preview, returns `conflict` (`reason:"subagents_changed"`); refresh and ask again. Never confirm automatically when clearing the archive.

The daemon checks the whole group for busy writers, pending operations and deletion eligibility before deleting children first and the parent last. This is not atomic: stop on `delete_partial` or `delete_unknown` and inspect remaining histories; never retry automatically.

For a single `sessions.delete` (including `archivedId`), optionally set `removeWorktree` to the selected session’s exact `cwd` after explicit confirmation. Never substitute the current tab’s directory or set this field when clearing the archive. **Delete worktree** controls only the parent’s own worktree and starts unchecked. Do not offer this option for individual subagents. Only `deleteSubagents` authorizes removal of verified worktrees created for those subagents, never the shared parent directory.

Only after actual native history removal and complete session deletion does the daemon verify the path and Git membership against the indexed `projectCwd` and `cwd`, exclude the main worktree and run `git worktree remove --force`. It rechecks each child checkout before the parent checkout and skips shared or unverifiable directories. It does not check local changes or delete branches. Without any worktree cleanup the result is `{}`. If `subagentWorktreesIncomplete` is true, some confirmed child worktree removals could not be verified; warn the user. Only interpret `worktreeRemoved` when `removeWorktree` was requested: `{"worktreeRemoved":true}` or `{"worktreeRemoved":false}`. The latter means session deletion succeeded but removal was skipped or failed (including when history was only confirmed missing). Do not retry session deletion.

`sessions.hide` and `sessions.restore` take `logicalId`; query `sessions.list({"hidden":true})` to find hidden rows. Hiding does not delete native files or revoke a pending approval for a current subscriber. Answer with the current dialog ID and binding epoch. For a hidden Pi session, the daemon must verify ownership and delivery state and confirm the writer is idle before stopping it to delete the history. Use the refreshed action grants after restoring a session.

#### Git worktrees

`worktrees.list {cwd}` checks only the given absolute directory on the daemon host, resolving symlinks but never searching parents. Outside a checkout root (including ordinary subdirectories and bare repositories), it returns `{"worktrees":[]}`. Otherwise it returns `{worktrees,defaultDir?}`, skipping bare, prunable and missing entries. **The selected checkout comes first**, even when linked. Each row is `{cwd,branch?,head?}`: resolved absolute path, short branch name (absent for detached HEAD) and commit hash (absent before the first commit). `defaultDir` points to `worktrees/` in the daemon state directory (normally `~/.config/mogu/worktrees`). Listing does not create it. Without a configured state directory, the daemon omits `defaultDir` and requires an explicit `path` for creation. More than 256 other checkouts is an error, not a truncated list.

`worktrees.create {cwd,name,base?,branch?,path?}` requires such a checkout root and returns the new worktree object directly. Creation is rejected at the list limit.

- `name` is required: one nonblank directory component other than `.`, `..` or `.git`. Neither the name nor the optional fields may contain control characters.
- `base` defaults to the selected checkout’s `HEAD` and must resolve locally to a commit. `branch` defaults to `name` and must be a valid new branch without namespace conflicts, not `HEAD`. Neither may start with `-`.
- `path` defaults to `defaultDir/name`. It must be a clean absolute path that does not exist, even as a symlink. After resolving existing parent symlinks, it must contain no `.git` component and must not equal or fall inside any registered checkout of this repository.

Creation makes missing parents, the destination and a branch without upstream tracking, then checks out files. It creates no project or session. Git hooks and fetching are disabled; creation fails if smudge/process filters cannot be ruled out. Each daemon allows four concurrent lists (5 s) and one create (60 s); excess requests get `busy`. Missing roots return `not_found`, invalid inputs or excess checkouts `bad_request`, branch or path collisions `conflict`, and Git or filesystem failures can return `backend`. Errors do not expose Git output.

Disconnecting does not cancel an admitted create. Failures can leave partial changes. On `unknown`, timeout or lost reply, **never retry or clean up automatically**. List again and inspect the branch and path before deciding.

### 2. Get a session handle

A `SessionInfo.session` handle can be reclaimed. Keep the daemon identity and `logicalId` for reopening.

In `meta.working`, `turn` counts model calls in this run, not conversation history. Zero means unknown; omit that metric. When the optional `lineOnly` flag is true, show statistics on the working line only: the request can finish without a corresponding transcript item. For Antigravity CLI, `input` (including cache reads) and `output` are cumulative request snapshots, not deltas or context occupancy. A final snapshot replaces the live one. Usage does not acknowledge delivery.

The optional `SessionInfo.workingStartedAt` is the start of the current active run in Unix milliseconds on the daemon clock. It appears in `sessions.live`, so a client can show elapsed time without subscribing; correct it with the offset from `daemon.info.now`. It is absent when no run is active. The daemon does not push updates just to advance the clock.

The optional `daemon.info.backends` map (`map[string]view.BackendIdentity`, keyed by backend instance ID on that daemon) publishes presentation-only visual identity metadata (`name`, `short`, `logo`) without credentials, storage roots, or raw configuration; always scope lookups to the originating daemon's `daemon.info`. For running sessions before native history publication populates `SessionInfo.source`, optional `SessionInfo.backendId` names the owning backend instance so clients can display its identity without inspecting models or treating the session as saved.

- For a new routed session, keep the draft locally until the first send. Use `models.preview` to choose an available route, then call `session.new` with `cwd` and `routeId` as described in [Routed submissions](#routed-submissions).
- For history, call `session.open` with `{"logicalId":"…"}`.

`session.new` and `session.open` return `{"session":{...SessionInfo...}}`. A cold open does not start a writer. If the handle already owns a writer, reopening joins its live view without rereading native history. A just-finished turn may still arrive in a later `Patch`.

- **No route selected.** This alone does not make an available session `readOnly`. Stage a route locally.
- **`readOnly`.** The writer or session is unavailable. If only the instance ID changed and the driver and storage root stayed the same, verified history remains readable by its original `logicalId`. Even when `source` names the new instance and `availability` is `available`, submitting on its route returns `unavailable/history_unavailable` and `session.handoff` returns `unavailable/handoff_unverified`. Neither starts a writer.
- **`unavailable/binding_changed`.** The native binding changed during the request. If it changes during open and a writer or write barrier prevents the old handle from retiring, the daemon returns this error rather than waiting. Reopen by `logicalId` and subscribe again. This error says nothing about input delivery.

### 3. Subscribe and follow

The chat projection omits identified internal reports to a parent and successful delegation tool activity. It keeps user input, assistant replies, errors and requests for user action. Subscription snapshots, patches, history pages and item chunks use this same projection. Only visible user messages can be fork targets. Do not filter messages by their text or adjust indices to account for hidden native items.

`session.subscribe` `{"session":"<handle>","maxBytes":65536,"toolDisplay":true}` returns a **Snapshot**: session metadata and a window of recent items at one revision. Abbreviated (`…` marks omitted content):

```text
{"id":4,"result":{
  "revision":3,
  "meta":{"session":"X5ND…","title":"Fix the login bug","cwd":"/home/me/project","phase":"live","status":"idle","busy":false,
          "model":{"id":"fixture-model","provider":"test","contextWindow":200000},"thinking":"medium",
          "stats":{…},"working":{…},"messageCount":7, …},
  "items":[{"id":"e0/0","role":"user","text":"Hello","messageIndex":1}, …]
}}
```

`meta` is the session state (`SessionMeta`: status, model, `pendingOperations`, pending dialogs, Git status and more). `items` is the transcript as display items (`view.Item`).

A `user` item may carry `operationId` (string) when the current writer can associate it with a submission. Replace only the matching local echo once the item is displayed, including after deferred loading. Do not match by text or attachments: the backend may rewrite both. This hint may be absent, including on history reload. It is not a receipt, delivery evidence or a fork cursor.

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

See [`Snapshot.Apply`](../internal/proto/apply.go) for the reference implementation. On `ErrResync`, resubscribe and replace the local snapshot.

**Paged history.** The `maxBytes` budget defaults to 64 KiB if omitted or zero. It covers encoded transcript items, not metadata or the entire WebSocket message. Snapshot `itemBase` is the absolute index of the first returned item (default 0).

- At the top of the loaded history, call `session.history` with `{session,before,revision,maxBytes}`, using the current base as the exclusive `before`. The result `{revision,itemBase,items}` covers exactly `[itemBase,before)`. Prepend it only if the session, revision and boundary still match. A stale revision conflicts: discard the page rather than mixing revisions. At base 0 there is no earlier page.
- An item too large for a page is represented by a placeholder with `deferredBytes`. When space permits, a placeholder without a card may include a plain `text` preview: the beginning of a user message or the latest assistant or tool output. It is still a placeholder: never append deltas to the preview or splice it into the original. To load the original on demand, call `session.itemChunk` with `{session,index,revision,offset}` (absolute item index; start at byte offset 0). Each reply is `{revision,data,next,done}`. Base64-decode each `data` separately, append the bytes and use `next` as the next offset until `done`. Parse the assembled item JSON only then; never combine chunks from different revisions. `deferredBytes` is the length of exactly those assembled bytes, including any complete `display`. With `toolDisplay`, a placeholder for a tool, including a running tool, can carry a compact `display` without `detail`, evaluated from the original item. It then also carries the item's `toolName` and `toolId` when each fits whole in the page budget; identifiers that do not fit are omitted, never truncated, and the card and item `id` take precedence. Show an available compact card in place of an older cached card while the full item loads. Without a compact card, the placeholder has no tool identity.
- Add `"lazyToolDetails":true` to a paged subscription to receive finished tools, including those with a tool view, as summaries: `toolSummary: true`, an argument hint `toolHint`, a short output preview in `text`, plus identity, status and source fields, without arguments, details, attachments or thinking. Snapshots, history pages and patches budget the summary size, so a large Bash output, file or diff no longer fills a page; summaries are never `deferredBytes` placeholders and advertise no full size. Running tools keep streaming within the page budget. If the whole replacement would exceed the budget, it can include a `deferredBytes` placeholder for a running tool alongside later items, even if the tool would fit by itself. When the tool finishes, a later patch replaces it with a summary. Fetch the original only when the user expands it or opens native details, through the same `session.itemChunk` call using the item's absolute index and the current revision. Clients may cache the full item and show it in place of the summary until a patch replaces that item or the client resubscribes.
- Patch indices remain absolute; for a loaded item subtract the current base before indexing the local array. On `windowReset: true`, resubscribe with the same byte budget instead of applying the patch. Clients may hold different amounts of history at the same revision.

#### Declarative tool views

Request `toolDisplay:true` on **each** `session.subscribe`, including resubscriptions, not on `session.history` or `session.itemChunk`. Without it there is no `display`, even if a plugin is active.

The daemon can attach a resolved [`display`](../internal/view/tool_display.go) to a tool item in snapshots, replacement patches, pages and reassembled full items. For example, the value on a lazy summary might be:

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- `plugin` identifies the source: an enabled plugin ID, or the reserved `@host` for [templates built into mogud](tool-views.md#worker-and-built-in-templates). Do not treat `@host` as a plugin that can be listed or configured. The other fields are optional: `expanded` suggests initial expansion; `title` and `badge` are span arrays; `blocks` is the card body. Current tool cards set `genericDetail:true`: keep the host’s native tool details. They do not preload `detail` or named pages, even on a full item. A card or row may carry `timer:{startedAt,finishedAt?}` in Unix milliseconds. Tick locally until a finish is supplied.
- Each span has `text`, optional `tone` (`default`, `muted`, `dim`, `accent`, `success`, `warning`, `danger`) and optional boolean `bold`, `italic`, `underline`, `strike`, `code`. Concatenate in order. Block `kind` selects `line`, `heading`, `text` or `field` with `spans` (and a plain `label` for fields); `code`, `output` or `markdown` with a `text` string; `section` with `label`, nested `blocks` and initial `collapsed`; `list` with `rows`; or `button` with `label`. `omitted` counts clipped lines or matching rows left out.
- A row may have `spans`, `meta` (also spans), optional `marker` (spans: a leading mark or icon; if their concatenated text is exactly `[loading]`, with no extra whitespace, clients show an accent-colored animated loading indicator instead, or a static fallback if they cannot animate, regardless of tool name or `markerLabel`; elsewhere this text is literal), `markerLabel` (plain text: the marker's screen-reader and hover label, not shown separately), `hint` (spans after the title that may be truncated; it does not change the named view title), `timer` and nested `blocks`. `collapsed:true` initially folds the row’s blocks.
- Treat all content as untrusted text. Only `markdown` allows inline emphasis, bold, strike and code; never execute HTML, links, terminal controls or commands. Skip unknown kinds. Keep the actual tool name, error state and access to the raw result. No template, callbacks or bridge instructions are needed. Missing or unusable views fall back to ordinary rendering.

**Paging and replacement.** The daemon evaluates the [active declaration](tool-views.md) against the original item. The native payload and history remain authoritative. The encoded card is limited to 8 KiB. Text can be shortened; invalid, empty or over-budget cards are dropped. Display bytes also count toward page limits. A page can omit a card to fit. A lazy summary or placeholder with an actionable card is enough for a named read; `session.itemChunk` still loads the original item, not the named page. Never merge a previous display into a replacement. An output change can turn an append into a tail replacement, and changing or disabling a plugin can refresh already loaded items. Honor `windowReset` and invalidate cached full items as for any other replacement.

**Read one named view.** With `toolDisplay:true` on this connection’s subscription, a user can open a tool card’s row or button by calling `session.toolView`. Send all four fields: the subscribed `session`, its current `bindingEpoch` **even when zero**, `item` = the parent `view.Item.ID` (wire `id`, not `toolId`) and `target` = that control’s opaque `action.id`. Never send a row position, `key` or page name as the target. For example, with illustrative IDs:

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]}}}
```

This is a read-only snapshot, not a new subscription. Neither loading history nor rendering a card triggers a read or a click. The daemon rechecks the subscription, history access and writer epoch on every read. It locates a unique parent in the full native snapshot and evaluates the current card again. The target binds the registry generation, session, parent, named view and stable key; the epoch is checked separately. This read runs no Lua callback and starts no writer. Missing required fields give `bad_request`; inaccessible or stale targets give `not_found`. The entire encoded result is limited to **64 KiB**. Text may be shortened; `unavailable` with reason `budget_exceeded` or `too_large` means the view could not be returned.

- `open` is a read-only [PluginView](#plugin-command-panels) with `container:"inspector"`.
- While the page is open, coalesce parent updates, avoid parallel reads of the same target on a slow link and discard replies for a superseded target or binding. After reconnecting, resubscribe first. Reread only for the same daemon, logical session, plugin and parent, using the unique matching row or button `key` on the new card and its **current** target and epoch. On missing or ambiguous identity, expiry or failure, show unavailability or native details. Never guess by position or replay `plugins.run` or `plugins.act` during recovery.

**Usage is not display data.** A Pi [usage declaration](tool-views.md#usage-projection) can contribute live counters to `meta.working` even for clients that omit `toolDisplay`. Use the daemon totals; do not add counters from the card again. Built-in `@host` templates never count usage; without an enabled declaration, such as the Pi Worker example, usage reported inside tool details is not counted.

#### Native Codex file changes and unknown items

For a `fileChange` tool, the full `view.Item.arguments` remains an array of paths and diffs. Newer daemons also project the operation in each entry’s `kind`. For `add` and `delete`, `diff` contains the complete source. For `update`, it contains a unified diff and `kind.move_path` may name the destination. Preserve the original path. Older entries without a kind can still show their supplied patch text.

`details.status` distinguishes a declined, failed or interrupted change. Use the item's result and error flags before claiming success. A live patch may be replaced during approval. When `details.deferred` is true, wait for recorded history to supply the large patch. If there was no textual output, a terminal item can carry a short result in `text` with `details.summary` set. A client showing the structured result can omit that duplicate. Lazy tool summaries still require loading the full item for the diff.

Each unrecognized native history item retains a separate `custom` row. Its text includes `[unsupported Codex item]`, a short type tag when safe, and its one-based position within the original turn. No raw native envelope is exposed.

#### Session extension views

Current daemons do not populate `SessionMeta.extensions` from `tool_result` or `extension_state`. Tool cards do not require this field.

`SessionMeta.extensions` is an optional ordered array sent only to subscribers of this session. No extra WebSocket subscription is needed. The first snapshot can arrive before the views. Replace the whole array with each new `meta` (absent array means empty); a patch without `meta` leaves it untouched. Example element:

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` identifies the stream. The local plugin declaration selects `renderer`, not the payload. Skip unknown renderers and invalid views. Official Web and TUI clients display no renderer, including `todos`; the field and format remain for compatibility and third-party clients. A valid `todos` view has a `steps` array whose entries each have a unique nonempty string `id`, a nonempty string `goal` and a `status` of `pending`, `in_progress` or `completed`; an empty array means no steps. Treat all backend text as untrusted plain text.

### 4. Act

Use [`session.submit`](#routed-submissions) for routed input. Offer only actions granted by the latest `meta.actions`. For commands, compaction, handoff and fork, echo the displayed `target` (`phase`, `bindingEpoch`) to reject stale requests.

| Method | Params | Effect |
| --- | --- | --- |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | Stop the current run. Even on a pure Pi handle, clients may pin the displayed writer generation and the running operation ID. A mismatch stops nothing and returns `unavailable` with `stale_binding` or `stale_operation`, respectively. Without either guard, the request applies to whatever is running. Returns `{}` or `{"draft":string}` only to the caller. After an acknowledged stop, Pi can return unprocessed steering and follow-up text (in that order, separated by blank lines). Prepend it to the same editor's current draft for manual review; never auto-submit. Delivery receipts do not change. |
| `session.compact` | `{"session","instructions"?,"target"?}` | Compact the context on an existing live, idle, published writer. Cold sessions and unpublished drafts are rejected as `unavailable` without starting a writer. Pi accepts optional `instructions`; Codex does not support custom instructions, so omit the field. At most one compaction may be active per session; repeated or incompatible concurrent requests return `busy` immediately without queuing. Success is returned only after compaction finishes. |
| `session.models` | `{"session"}` | List models on the session's owning backend instance |
| `session.handoff` | `{"session","targetBackend","target"?}` | Prepare a read-only sanitized Markdown handoff draft for another ready backend instance ([Handoff disclosure](#handoff-disclosure)) |
| `session.commands` | `{"session","target"?}` | Slash commands the agent offers |

Progress is reported through patches, not through the response. Patches can arrive before the response to the request that caused them.

#### Routed submissions

Protocol support does not verify login, model availability or permission to perform a particular handoff.

**Choose a route and create a session**

Use `models.preview` for drafts and `session.models` for existing sessions to get `routes` (`session.models` returns only routes belonging to the session's owning backend instance). Treat `routeId` as opaque. For a new draft without an explicit selection, TUI and Web each look for the last `routeId` the user selected on this daemon among routes with `available: true`. If there is no match, use the first available route in response order without overwriting the saved choice. For handoffs, restrict both steps to `targetBackend`. Never silently substitute a route for an explicit selection.

To create the session, send `session.new {cwd,routeId,thinking?,projectCwd?}`. Creation takes no client operation ID. If creation fails or the reply is lost, keep the original project, worktree, text and images for the user to retry. Never replay `session.new` automatically or submit input without a session identity.

For a linked [Git worktree](#git-worktrees), pass the selected project's absolute checkout root as `projectCwd` and the other checkout's canonical path from `worktrees.list` as `cwd`. For ordinary sessions omit `projectCwd` or set it equal to `cwd`. Clients need not rediscover worktrees on first send. Before starting a new writer the daemon verifies that `cwd` is still a distinct checkout registered to that project; a mismatch returns `bad_request` without creating a session. This check does not lock out concurrent filesystem or Git changes.

- Keep model, thinking and speed preferences on the client. Pass an available `routeId` directly on every `session.submit`. Choose optional `thinking` from `routes[].thinking` and attach images only if `routes[].images` is true. Selections do not require version coordination.
- When checking a selected instance, `unavailable/model_catalog_timeout` and `unavailable/model_catalog_unavailable` mean the model directory could not be verified. Unlike `route_unavailable`, these are not evidence that the model disappeared. No fallback or automatic resend is performed.
- Optional `routes[].speeds` lists supported speed overrides. Only a submission starting a new turn may set `session.submit.speed` to a value from that list. Omission inherits the backend setting. `normal` requests standard speed. The writer checks support again before sending. Live `SessionMeta.model` and `SessionMeta.thinking` describe backend state, not client preferences. `SessionMeta.speed` appears only for verified live speed.

**Submit an input**

`session.submit {session,operationId,routeId,text,images?,speed?,handoff?,thinking?}` sends directly on the session's owning backend instance. Set `handoff:true` on the explicit submission of a prepared handoff draft so notifications omit `turn.input` without having to parse the editable Markdown. Check two optional hints in the session metadata at the current `revision`:

- `switchState` describes routing (`preparing`, `dispatching`, `blocked` or `unknown`). If absent, do not infer a state or permission to write.
- `activeRoute` and `activeThinking` describe the running request. Match both exactly (including omission) and omit `speed` during a run. The daemon rejects mismatches and busy states that cannot accept input before writing, without changing settings.

An idle session starts a turn. During a run the backend injects input natively, without a general guarantee of targeting a specific turn. The daemon never queues input, even on abort. If a Pi extension command or input hook handles the input (`handled`), the operation immediately becomes `completed` without a history entry. Cross-instance continuation uses explicit [`session.handoff`](#handoff-disclosure) instead of rewriting receipts.

**Send and restore input**

Clear the composer on `Enter` or Send. If a step fails before attempting `session.submit` (e.g. `session.new` fails), restore locally. Restoration replaces any new draft in the same tab with the original text and images without prompting.

For a local submission with unknown delivery, Web and TUI warn once and restore the original text, images and any handoff draft. A missing lookup result alone triggers neither a notice nor restoration. Only a `session.submit` rejection (`Error`) or terminal `failed` or `interrupted_unsent` receipt (`OperationStatus`) with `notDelivered:true` establishes non-delivery. This optional `boolean` cannot be inferred from reason names, transport error text or state alone. On confirmed non-delivery, restore and show the reason once, even after an uncertainty warning. Duplicate receipts must not overwrite later edits. After acceptance, an unknown outcome warrants one warning; neither it nor a turn failure restores input. Neither client acknowledges or retries automatically.

Codex uses `turn/steer` with `expectedTurnId`. Pi uses `streamingBehavior: 'steer'`; its native `queued` acknowledgement means backend acceptance, not a Mogu queue. A mid-run `started` acknowledgement without a turn ID does not inherit the preceding run’s outcome; it can remain `accepted/terminal_unknown`. agy sends a second `session/prompt` in the same session, with an independent result for each RPC. There is no general guarantee of targeting a particular turn.

**Recover a receipt after a disconnect**

`operations.get` and `operations.acknowledge` handle only `session.submit` receipts. Internal creation IDs return `not_found`. After reconnecting, query each outstanding receipt with `operations.get {operationId}` using the **original operation ID**. Reopen sessions by `logicalId`; subscribers may also receive `session.operationChanged`. Identical replays of a submit ID return the existing state; different payloads conflict. Recovery never resends input.

- Distinguish `accepted`, `completed`, `failed`, `interrupted_unsent` and `unknown`. An `accepted` send with reason `terminal_unknown` is not confirmed complete.
- Operation responses, `session.operationChanged` and `meta.pendingOperations` include an optional `seq` (nondecreasing for one operation ID). Ignore a lower sequence; if either value is absent or zero, use the previous status handling.
- `operations.acknowledge {operationId}` records that a person has seen the uncertain outcome. It does not resend input, lift the independent tail fence or authorize another write.

For a read-only recovery example, run [minimal-client](../examples/minimal-client/main.go) with the paired connection settings and `MOGU_OPERATION_ID` set to the **original** ID. It verifies that the reply contains the requested `operationId` and a nonempty `state`. It never submits input. An old server, a lookup error or `not_found` does not grant a retry. See [backup and restore](configuration.md#backup-and-restore) before changing server versions.

**Identify a write barrier**

- For `session.submit`, `unavailable/reconciliation_required` blocks the input before dispatch. With `unknown/reconciliation_required`, the receipt could not be confirmed after registration and the backend may have already accepted the input. Check the original operation; never resend it automatically.
- `pendingOperations` and `switchState` may still reflect uncertainty. Neither an earlier uncertain submit nor its acknowledged tail fence alone blocks a fresh `session.submit` with a distinct `operationId`. Writer safety and creation checks still apply. This exception does not change guards for other operations.

Recovery checks receipts against the actual native destination and holds idle proof through commit.

- For Pi, the stable branch must match the member and file identity. For `accepted/terminal_unknown`, distinct consumed user records must line up with the dispatch order in a single run of the active branch. A later independent dispatch, a skipped branch or an ambiguous assignment cannot supply another submission’s result. User times must be ordered and no earlier than the respective dispatch (registration if missing); the assistant tail must follow or equal them and not be in the future. `stop` or `length` gives `completed`, `error` gives `failed/turn_failed`, and `aborted` gives `failed/interrupted`. A verified idle branch with insufficient evidence also gives `failed/interrupted`, not proof that the input never completed or was not delivered. Native history is authoritative. Unreadable history, including a branch file over 512 MiB or a single JSONL record over 256 MiB, leaves the fence in place.
- For Codex, reconciliation uses the persisted turn ID, not the thread tail. After writer exit and verified cold readback, `completed` gives `completed`, `failed` gives `failed/turn_failed`, and `interrupted` or a still nonterminal turn gives `failed/interrupted`. A missing turn or a success contradicted by the turn’s own error cannot settle an accepted send. A thread-level `systemError` is not proof of either a turn outcome or idle.

Readable idle history can release an acknowledged submit fence; acknowledgement alone cannot. Idle reconciliation does not rewrite an unacknowledged `unknown`. Terminal sends leave `meta.pendingOperations`. An acknowledged receipt stays `acknowledged` and may leave `meta.pendingOperations` before its fence is released. Once verification succeeds and no other barrier remains, new input can proceed; old input is not resent.

#### Handoff disclosure

A logical session permanently belongs to one backend instance. For a writable session, `session.submit` rejects routes from other instances with `unavailable/handoff_required`. Changing the instance ID does not transfer write access; see [read-only sessions](#2-get-a-session-handle).

When `meta.actions.handoff` is `true`, a client may prepare an explicit cross-backend draft by calling `session.handoff {"session","targetBackend","target"?}`. The daemon reads a verified, consistent snapshot of the source history and returns `{"targetBackend","cwd","projectCwd"?,"text"}` containing a bounded Markdown excerpt ending with `## Current Request`:

1. `session.handoff` is strictly read-only: it never starts a destination writer, creates a session, submits a prompt or modifies the source session. At most one `session.handoff` request runs per session at a time (concurrent requests return `unavailable/handoff_busy`), bounded server-wide and cancelled on requester disconnect or session exit.
2. Verify that the returned `targetBackend` matches the request, then populate the editable New session draft with `text` (prompting before overwriting existing unsent input) while pinning `targetBackend` (and `cwd` / `projectCwd`) without falling back to a model on any other backend. Only after explicit user submission does the client call `session.new` and `session.submit` (with `handoff:true`) on the destination backend; render the resulting first message as an ordinary user message.
3. Copied history silently masks common credential values and preserves ordinary terminology. If line continuations or escapes make a credential boundary ambiguous, that historical message is replaced with `[redacted]`. Refusals return `unavailable` with reasons such as `handoff_unsupported`, `handoff_target_unavailable`, `handoff_busy`, `handoff_empty`, `handoff_budget`, `handoff_credential_material`, `handoff_unextractable_text`, `handoff_unverified` or `cwd_changed`.

### 5. Answer dialogs

Extensions running in the agent can ask the user something. Pending questions appear in `meta.dialogs` (`Dialog`: `id`, `method` = `select` | `confirm` | `input` | `editor`, `title`, `message`, `options`, `timeoutMs`, …). Answer with `session.dialog` using the current subscription’s one-time dialog ID and binding epoch, never the agent’s request ID:

```json
{"id":9,"method":"session.dialog","params":{"session":"X5ND…","dialog":"<dialog id>","bindingEpoch":1,"value":"Option A"}}
```

Use `value` for `select`, `input` and `editor`, `confirmed` (`true`/`false`) for `confirm`, or `"cancelled":true` for any dialog. Any subscribed client may answer; the first answer wins and the dialog disappears from everyone's `meta.dialogs`. `session.notify` and `session.editor` events carry extension notifications and "set the input text" requests. A `session.notify` (`session`, `level` = `info` | `warning` | `error`, `message`) may also carry an optional `code` and `params` holding only the values that code needs, so a client can word it in its own language. `message` is always present and is the fallback for a missing or unknown `code`; values inside `params` (paths, reasons, messages) are shown as they are. The codes are listed in `internal/view/notice.go`; new ones may be added without a protocol version change.

A `select` or `input` form may include a `questionnaire` snapshot. An optional top-level `message` provides shared form context shown across every page; use `questions` for the tabs, prompts, optional option descriptions (`optionDescriptions`), and saved answers. `active` is zero-based; when there are multiple questions, `active` equal to `questions.length` means review, while a single-question form has no review page (`active` stays `0`). Send exactly one action per `session.dialog`: `"page":0` to visit a page without saving, or `"answer":{"choices":["Option A"],"custom":["My answer"]}` to save the active question. Use the exact displayed options for `choices` and literal text for `custom` (omitting `custom` when `noCustom: true`). A single answer requires one entry; `multiSelect` accepts up to 64 distinct entries; an `optional: true` question accepts an empty `"answer":{}` to skip or clear, while required questions reject empty answers. A page change or saved answer is shared and produces a fresh dialog ID. Only the first response to each occurrence wins.

A single-question form submits directly when the question is answered, without a review step; if validation fails, the same question is re-issued with a fresh dialog ID and an inline `problem`. On multi-question review, show every answer and allow edits; an incomplete or invalid batch has no `submit` and shows `problem` when present; only after explicit confirmation send the current review’s `submit` string as `value`, never preselected. Cancelling discards the entire batch. Ordinary dialog methods and `value` remain available for one question at a time.

For native backend requests, subscribe. Send the displayed `bindingEpoch` and opaque dialog ID with your explicit choice; neither is a native RPC ID. After reconnect, use the new subscription snapshot, never replay an answer. A withdrawn, expired or replaced request cannot be approved. For Pi this includes a request whose run already settled while the writer was starting, even if its native ID is later reused. Only a proven unwritten answer to a still-pending request can be offered again, with a fresh ID. An `unknown` answer outcome is not permission to retry. Routed Pi errors expose only a fixed classification, not raw native error text in replies or `session.notify`.

The Codex response deadline also covers waiting for the transport and writing the response. Expiry can send a denial. Never repeat a grant when delivery is uncertain.

Supported native Codex and Antigravity CLI approvals (`confirm` or `select`) may include `"trustSession":true`. Display a non-default **Trust this session** action. Send `"trustSession":true` with the session, dialog and `bindingEpoch`, without `value`, `confirmed` or `cancelled`. The daemon rejects unadvertised or malformed grants. Native choices such as allowing a specific command or host for a session are separate (and Antigravity CLI persistent options such as `allow_always` are never exposed or sent).

Only a successful one-time answer grants in-memory trust for that logical session in the running daemon (never persisted to disk and never shared with other sessions). The daemon automatically submits one-time answers for eligible pending and future approvals on that logical session across clients and idle writer reopens until the daemon restarts (or the session is deleted). Claimed, withdrawn and expired requests, ambiguous multi-`allow_once` or malformed prompts, out-of-turn requests, and ordinary questions are excluded. Commands, network access, file changes and permissions can affect resources outside the working directory. Persistent auto-approval rules are configured only on the daemon host in [mogud.json](configuration.md#mogudjson) with precedence: global top-level `trustAll` / `trustedDirectories` (highest, covering every opted-in backend type), then per-backend `backendTrust.<kind>` (`trustAll` / `trustedDirectories`).

Use `method` to choose the dialog UI. Treat `title` and `placeholder` as display text, not as a protocol. Native Codex `item/tool/requestUserInput` and native Antigravity CLI ACP `elicitation/create` (`mode: "form"`) both emit standard `select` or `input` dialogs carrying a `questionnaire` snapshot (single or multi-question). For `input`, `options` are suggestions: accept a label or free text. For `select`, the answer must match an offered label. Unsupported requests (such as secret/password fields, URL elicitations, or complex nested schemas) are rejected; asynchronous assistant messages do not open dialogs or send user input.

### 6. Leave

- `session.unsubscribe` `{"session"}`: stop this client's subscription. Unsubscribing or disconnecting neither stops a running task nor resets the writer's idle timer.
- `session.close` `{"session","force"?}`: stop the agent for **every** client. A busy session needs `"force":true`. Even on a pure Pi handle, a forced close may include the displayed `bindingEpoch`. If the writer generation changed, nothing is stopped and the reply is `unavailable/stale_binding`; omitting the epoch preserves the unguarded behavior. If a forced close overtakes an ordinary Pi close during its idle check, the ordinary close returns `unavailable/stale_binding` without stopping anything. A concurrent close returns `unavailable/binding_closing` while the controller releases its writer or a native deletion by `logicalId` is still in progress. While the native process exits after a forced close, other subscribers can still read history but new writes are refused. During an orderly shutdown (including automatic idle release), requests for that session are answered in order once it has exited; up to 32 requests (16 MiB of parameters) wait and further ones get `unavailable/binding_closing`. Requests for other sessions are not delayed. The same bound applies while a request waits for the daemon to read its session index, and to requests that a busy session has not handled yet; requests for that session beyond it get `busy`. Failed writer cleanup returns `unavailable/cleanup_pending` and keeps the write barrier. An in-flight send with no confirmed outcome stays uncertain and is never automatically resent.
- The daemon may release a foreground-idle writer even with subscribers. By default it does so after `2h` of continuous inactivity. When more than `20` writers are idle across the daemon, it first considers those idle the longest, with a minimum of `1h` for early release. `--idle-timeout=0` disables both forms of automatic release. Subscribing or reading history does not extend the interval. The daemon rechecks foreground runs, pending dialogs and unsettled operations and retains the writer if foreground activity is unknown. Ordinary close and automatic release additionally check Codex command lifetimes and loaded threads. A command without a matching completion, a busy child or an inconclusive probe prevents release, not foreground settlement. Pi RPC lacks a general background task list. Checks do not inspect tool output; jobs invisible to the native protocol may be interrupted. The session leaves `sessions.live`; subscribers to a saved session keep the same handle in `cold` phase. The next write starts a new writer.
- `session.closed` invalidates the handle (for example, after deletion or when a session without a conversation stops). Discard a stale handle if a later request returns `not_found`.
- `daemon.shutdown` requests shutdown of the whole daemon and affects every client. Reserve it for an explicit administrative action.

**Restoring the view:** If the session still exists, [reopen it](#listing-and-reopening-sessions) by `logicalId`. Subscribe again and replace the local snapshot. Check outstanding receipts by their original IDs, not by replaying inputs.

### 7. Fork from a turn

**Codex.** Pass the full user item ID from the transcript, not a turn ID:

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"<user-item-id>"}}
```

The daemon uses `thread/fork` with `lastTurnId` to retain history through the entire completed native turn. This requires backend support for that boundary and verified ownership of a single Codex history. The cold result includes `nativeId`, `name`, `cwd`, `turn`, empty `file` and `parentFile`, and the new `logicalId` and source `parentLogicalId`. Check the parent against the source before calling `session.open` with only the new `logicalId`. History lists group the fork under its parent.

**Pi.** Forking requires a visible, compatible session, the owner's fork grant and verifiable history on the current branch. Name the turn by its user message: `entry` is that message's item `id` from the transcript (the part before `/` is enough).

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

- **Latest user message:** The session must be idle. The daemon copies the entire saved branch, even if the assistant never replied, the reply was aborted or failed, or a tool call has no result.
- **Earlier user message:** The copy stops just before the next user message. The selected turn must have a completed assistant reply and no unresolved tool calls.

The new file is written next to the source file (mode `0600`, never overwriting a file), its header has `parentSession` (the source path) and Mogu’s `moguFork` field, and the session is named `[n]<source name>` with `n` counting up within the project. The source session is not changed: its file is only read, nothing is sent to its agent besides `get_entries`, and a running turn keeps running. No agent is started and no handle is returned. Open the result by `logicalId` when present, otherwise by its returned `file`. Every connection also gets `sessions.changed`.

Pi and Codex can both fork a cold session without a running source writer. Pi reads through the resident writer when present, so earlier completed turns can be forked while a later one streams. Otherwise it reads the file directly. A busy native writer reported by the backend yields `read_only`; writes by other processes are not detected. Common `unavailable` reasons include:

| `reason` | Meaning |
| --- | --- |
| `unsupported_fork` | The session or backend does not support this fork |
| `delivery_unknown` | A fork may have been created. Check history; never retry automatically. |
| `fork_busy_turn` | That turn is still running (the last turn can be forked once the session is idle) |
| `fork_incomplete_reply` | An earlier Pi turn lacks a completed reply or has an unresolved tool call, or the selected Codex turn did not complete successfully |
| `fork_changed` | The conversation changed while reading, or a compaction/writer open is in progress (concurrent `session.fork` is rejected immediately with `unavailable` / `fork_changed` rather than `busy` and never queues); choose the turn again |
| `fork_no_turn` | `entry` is not a user message of this session |
| `fork_failed` | Reading the source or creating the fork failed; `message` has the detail |

## Other subscriptions and data

These features do not require an open session and can be ignored if unused (a script that only sends prompts can skip all of them): [Plugin commands and sidebar cards](#plugin-commands-and-sidebar-cards) · [Command panels](#plugin-command-panels) · [Card actions](#plugin-card-actions) · [Session summaries](#session-summaries) · [Sidebar and footer](#plugin-sidebar-and-footer) · [Plugin settings](#plugin-settings) · [Backend tool settings](#backend-tool-settings) · [Subagent settings](#subagent-settings) · [Plan usage settings](#plan-usage-settings) · [File previews](#assistant-file-previews) · [Reload, quotas, accounts, host queries](#other-features-and-compatibility).

### Plugin commands and sidebar cards

**Read commands.** `daemon.info.pluginCommands` lists qualified names (`pluginId.command`). An omitted field means an empty list. Whenever the list changes, `plugins.commandsChanged` sends the full replacement to every connection. Apply events received after the `daemon.info` reply in order. `{"commands":[]}` clears the list.

```json
{"event":"plugins.commandsChanged","data":{"commands":["demo.inspect"]}}
```

**Run a command.** Call `plugins.run` with the qualified `name` and optional plain-text `args`. Only the requester gets the result. Show `notify` as a notice and offer `editor` as an unsent draft; never submit it or run it as a command. A timeout, error or disconnect can leave the outcome unknown. Do not resend automatically.

**Resolve slash commands in the client.** Plugin IDs match `[a-z][a-zA-Z0-9_-]{0,31}` and local command names match `[\p{L}\p{N}_-]{1,32}`; both are case-sensitive (`notes.记录` is valid). The wire always uses the qualified `id.name`. Official clients accept `/name [args]` for a short name or `/id.name [args]` to select a plugin explicitly.

- Precedence: client built-ins, plugin commands, then Pi commands.
- If several plugins register the same short name, keep the draft, send nothing and ask for `/id.name`.
- Names removed by a reload stay reserved for the current connection only. After reconnecting, an unknown slash command may go to Pi as before. Always intercept the legacy `/plugin:id.name` form, even for unknown commands, so its arguments never become a prompt.

**Discover widgets.** `daemon.info.pluginWidgets` lists sidebar items (`sidebar`) and session summaries (`summary`) registered by running plugins, even without visible data. See `proto.PluginWidget`. Identify each by `(kind, id)`, with a qualified ID of `pluginId.name`. Ignore unknown kinds and sanitize titles as plain text. The registry carries no bodies or actions.

**Render sidebar cards.** Sidebar items use [`view.PluginCard`](../internal/view/plugin_cards.go). Each has `id`, `title` and fallback `text`. Render valid `blocks` **instead of** the fallback. If unsupported or invalid, show plain text without actions. An empty contribution removes the card from the snapshot.

**Shared blocks.** Cards and [command views](#plugin-command-panels) use the same [`DisplayBlock` and `DisplayRow`](../internal/view/tool_display.go) data as tool cards, not templates. Use `spans` or plain `text` for text blocks. A `section` or `list` can nest blocks. For a `meter`, `percent` runs from 0 to 100 (keep zero); `resetAt` uses Unix milliseconds. A `table` carries a rectangular string matrix in `table` and is not used in the sidebar. Only containers can use `tabs`. Keep tab selection and folds local; use stable `key` values, not positions, across replacements.

**Optional inline styles.** On card and panel `heading`, `text` and `meter` blocks, `spans` decorate `text` only. On footer detail rows they decorate `value` only. Titles, button labels, table cells and numbers are unchanged; styling never creates an action or changes the meaning of `checked`.

Example: `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`. Accept 1–64 nonempty text fragments only if they concatenate in order to the exact sanitized fallback; otherwise show the fallback alone. Boolean styles are limited to `bold`, `italic`, `strike`, `underline`, `code`; optional `tone` to `default`, `muted`, `accent`, `success`, `warning`, `danger`. Only the daemon parses explicit Lua inline `markdown`; clients treat all text as untrusted literals, never interpreting Markdown, HTML, CSS or ANSI controls. Styles and footer presentation options add no feature flag or RPC.

### Plugin command panels

For `plugins.run` from an existing subscription, you can include `session` and the displayed `bindingEpoch` together (even zero). Omit both on drafts. Neither field belongs to `plugins.act`.

```json
{"id":23,"method":"plugins.run","params":{"name":"demo.inspect","session":"s1","bindingEpoch":0}}
```

**One-shot results.** Both methods return `proto.PluginRunResult` to the caller alone. The optional `open` is a [`view.PluginView`](../internal/view/tool_display.go): `container` (`modal` or `inspector`), `title` and `blocks`. The command or action view is read-only, up to 256 KiB of encoded JSON. No container registers actions or becomes session or subscription state.

Present the result only in the still-current originating view. Browse, select and scroll locally. Ignore unsupported views without losing `notify` or `editor`. Use native controls, not plugin renderer code. Discard late replies after navigation, a binding change or disconnect; do not rerun a command to reopen its view.

The [optional snapshot](plugins.md#command-panels-and-snapshots) is input to the Lua command, not a client field. Clients cannot select a provider or supply its arguments. The daemon checks the subscription, epoch and history access before sharing data. The command may still return a fallback if the snapshot is unavailable.

### Plugin card actions

On a sidebar block card, `action` is the block’s or row’s primary control. A row’s `actions` are separate secondary controls. Use each `label` as its accessible name even when showing only an `icon`. A missing `checked` means this is not a checklist row; `false` means unchecked. Neither `checked` nor styling grants an action. Never treat text as a command or send a tool card’s target to `plugins.act`.

**Activate a published control.** Only on an explicit click send `proto.PluginActParams` on the connection that supplied the card. The sidebar workspace and chat can belong to different hosts. Use the current `cardId` and the selected control’s opaque ID as `actionId`. Do not send a command name or arguments.

```json
{"id":24,"method":"plugins.act","params":{"cardId":"todo.tasks","actionId":"opaque-action"}}
```

The daemon resolves the command or private callback and arguments from its published snapshot at execution time. It rejects stale, mismatched or read-only targets with `backend`. Callback names and arguments stay on the daemon. Unchanged controls can retain IDs; replace the whole card on each update. Never recover a click by row number, label or old ID after removal, reload or restart. Disable duplicate activation while pending and wait for the next snapshot to change the check mark or count.

The result is a caller-only `proto.PluginRunResult`. Offer `editor` only to the original tab on the same daemon if the draft remains empty and unchanged. Never send automatically or replay on disconnection, timeout or failure. Shared sidebar updates use `plugins.sidebarChanged`. The protocol does not expose private state files.

### Session summaries

Offer the panel whenever `daemon.info.pluginWidgets` contains `kind:"summary"`, including on drafts. Apply full registry replacements from `plugins.changed.widgets`. Only request data for a subscribed session with a registration.

Merge cards by ID in registry order. On drafts and for cards absent from a successful read, use the optional registration `emptyText` as plain text with the registered title; otherwise omit that section. Do not substitute placeholders for request errors. Optional `countRows:true` shows a single list's row count (including omitted rows) instead of progress, or zero for its placeholder.

`session.summary` is a read, not a new subscription. Send the displayed `{session, bindingEpoch}`, including epoch zero. Missing fields give `bad_request`; no current subscription on this connection, no history access or a stale binding gives `not_found`. The result `{revision, cards}` identifies the snapshot actually read and replaces all read-only `PluginCard` entries (`id`, `title`, `blocks`; `text` may be empty). The result is capped at 256 KiB. With no data or no remaining registrations, `cards:[]` clears prior cards.

`plugins.summaryChanged` sends `{}` to all authenticated connections. It only signals possibly stale plugin state and carries no session data. Read on open, then coalesce this event and session updates into on-demand refreshes while open. Discard replies for a previous session, binding or registry.

### Plugin sidebar and footer

**Read and render sidebar items.** `daemon.info.pluginSidebar` lists the current sidebar body items, reusing `view.PluginCard` (including `blocks` and fallback `text`) and sorted by qualified `id` (`pluginId.name`). Omission means none. Only published controls are actionable. Sanitize the text like other backend text: no HTML, Markdown or terminal controls.

**Read and render the footer.** The optional `daemon.info.pluginFooter` (`view.PluginFooter`) is fixed below the sidebar body, not a card. `variant` defaults to `compact`; `minimal` summarizes the first percentage and the remaining count. `popover` defaults to `hover`.

- Each meter is `{"label","short"?,"logo"?,"percent","tone"?,"resetAt"?}`. There are at most 8 meters in the footer. `percent` is 0–100 and `tone` is empty, `"warning"` or `"danger"`. Optional `logo` is a trusted symbolic presentation asset reference (`[a-z0-9][a-z0-9-]{0,31}`, never raw SVG or a URL); Web clients resolve only locally bundled artwork on compact footer readouts (neutral logo above percentage) and detail popovers (omitting unknown or absent logos and falling back to a neutral gauge icon), while TUI renders `short` before the percentage in compact mode when present (and omits `short` in `minimal` mode or ultra-narrow widths).
- The footer carries up to 64 snapshot `details` rows (`view.PluginFooterDetail`). Show them after the meters in that popover only, never inline or borrowed from another view. Each has a single-line `label` (≤128 bytes) and `value` (≤64 bytes); optional row `tone` and `resetAt` follow the meter rules. For a details-only footer, show a neutral trigger without a percentage unless `popover` is `none`.
- The footer accepts `popover`: `hover` previews on hover and allows click/tap to pin; `click` opens only on click/tap; `none` disables the popover. Opening, pinning, scrolling and dismissing are local; never call the plugin or request data.
- Use `titleZh` in Chinese UIs when present. Color meters only by `tone`. `resetAt` is in Unix milliseconds; calculate reset time using the daemon's clock.
- If the footer is absent, show nothing there. The daemon builds the quota footer independently of plugin sidebar items. Plugins do not compete for the footer. Render each snapshot as supplied; do not fall back to `usage.plans`.

**Replace items and footer together.** `plugins.sidebarChanged` sends the whole state to every authenticated connection. It carries `{"items":[...]}` plus the optional `footer`; `{"items":[]}` clears the list (never a bare array), and an omitted `footer` clears the footer. The daemon can coalesce rapid updates but always sends the final state. An event received after the `daemon.info` reply supersedes it.

Both displays belong to the daemon host shown in the sidebar workspace, not to the active conversation's host.

### Plugin settings

**List plugins.** `plugins.list` (no params) returns a `proto.PluginList` sorted by `id`. It includes plugins with safe sources in the daemon's `plugins/` directory (at most 256 directory entries read per listing), plus all configured or running plugins, even if their source is missing or beyond that limit. Listing can evaluate a restricted Lua declaration in an isolated VM without host APIs. It does not run `onLoad` or `onUnload`, subscribe to usage or trigger a fetch.

Each `proto.PluginInfo` has `id` and the following settings and status:

- Read `name`, `description`, `descriptionZh` and `version` from the response. Display the ID if the name is missing and allow an empty description. Prefer a nonempty `descriptionZh` for Simplified Chinese. Treat display text as untrusted and use the exact `id` for requests.
- `enabled` means listed in `mogud.json`; `active` means running. `available` means the source is safe and readable, not that it will load successfully.
- Optional `PluginInfo.toolViews` lists the running plugin's declared `driver:tool` keys, not templates or a guarantee of selection. The lexically first plugin ID wins each key independently for cards and usage. Overriding a card does not replace its usage declaration.

**Version and reload capability.** The optional fields on `proto.PluginInfo` distinguish the source version (`version`) from the loaded one (`activeVersion`). Missing versions are unknown. Use `sourceChanged` and `configChanged` for drift, even if the version strings match. The latter also covers an unreadable configuration. The last failed load can set `loadError` to `source`, `config`, `compile`, `setup` or `load`. The wire code `setup` still denotes initialization failure (`onLoad`). A running plugin keeps its loaded display metadata until replacement. The daemon never returns fingerprints, private settings or raw Lua diagnostics.

**Reload one plugin.** Send `plugins.reload` with `{"id":"todo"}` (`proto.PluginReloadParams`). The ID must already be enabled in the daemon configuration. This replaces one VM for all clients without editing the enable list or restarting its peers. Success returns `proto.PluginList`. A failed replacement retains the previous VM if present. Re-read `plugins.list` after a failure or `plugins.changed`. Never retry a write of unknown outcome automatically.

**Enable or disable a plugin.** `plugins.setEnabled` (for example `{"id":"todo","enabled":true}`) sets a target state; it is not a toggle and `enabled` is required. It affects every client, never installs missing sources and accepts no paths, sources or other settings. The daemon updates `plugins` in its own `mogud.json`, then starts or stops only that plugin, leaving other VMs running. The reply is the updated `PluginList`.

**Refresh and recover.** Plugin changes and reloads can send `plugins.changed` to every authenticated connection. Quota settings use `usage.settingsChanged`. Refetch `plugins.list` if displaying it. When the event contains a `widgets` array, replace `daemon.info.pluginWidgets` in full. An empty array clears registrations. An omitted field leaves them unchanged. If the outcome of a change is unknown, refetch the list and avoid automatic retries.

### Backend tool settings

`backend.tools` (no parameters) lists instances of registered backends and their saved exclusions. An instance without `pending` and with `customNames: false` and `tools: []` is read-only: no tools can be disabled through Mogu, and `disabledTools` is `[]` without erasing saved preferences. `backend.setToolDisabled` takes exactly `{"instanceId":"work","tool":"bash","disabled":true}`; use `false` to remove that exclusion. Each write sets one target state idempotently. Both methods return the same snapshot, for example:

```json
{"instances":[{"instanceId":"work","label":"Work","tools":["read","bash"],"customNames":true,"disabledTools":["bash"]}]}
```

All lists are arrays, even when empty. Only `instanceId` identifies a row; `label` is for display. Names are exact, case-sensitive and match `^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`. If `customNames` is false, only names in `tools` are accepted; otherwise these are suggestions. Invalid parameters, unknown instances, unsupported tools or exceeding 128 exclusions per instance give `bad_request`. A full request queue gives `busy`; unreadable or unwritable settings give `unavailable`.

When a required native hook is not ready, the optional `pending` object holds the editable `tools`, `customNames` and `disabledTools` instead. Display these exclusions as pending. The top-level fields stay `[]`, `false` and `[]` respectively so older clients see a read-only instance rather than reporting inactive exclusions as enabled. Ordinary tool switches never change native files.

Only instances supporting management include `hook`: `path` is the full path on the daemon host; `installed` indicates a matching entry, not guaranteed interception. An absent `problem` allows installation or removal. With `conflict` (different entry with the same name), `unavailable` (unsafe to modify), or an unknown problem, disable both actions. With `runtime_missing`, allow only removal of an installed entry.

`backend.setToolHook` takes exactly `{"instanceId":"work","action":"install","confirmPath":"/home/work/.gemini/config/hooks.json"}` or the same fields with `"action":"uninstall"`. Before sending, show the host, full path, backup and shared-file impact; require explicit confirmation (default Cancel). Echo the displayed `hook.path`; the daemon chooses the destination and template. Unsupported instances, invalid fields and path mismatches give `bad_request`; unsafe changes give `unavailable`. A successful request returns the full `BackendTools` snapshot. The operation is idempotent, backs up existing files before replacement, and changes only the matching built-in entry. Instances sharing the file share hook status, not exclusions.

Changes affect future session process starts and resumes, not running processes. The list is not a live inventory or a permission boundary. An actual change sends `{"event":"backend.toolsChanged","data":{}}` to all authenticated clients including the caller. Refresh with `backend.tools` on invalidation or if a write is unconfirmed.

### Subagent settings

`delegates.list` (no parameters) returns the current daemon's profiles for new writers, not a list of sessions. Both methods return `{"profiles":[]}` when empty, otherwise the complete snapshot sorted by name. Each [profile](configuration.md#subagent-profiles) has string fields `name`, `backend` (enabled instance ID), `model`, `description` and optional `thinking`.

`delegates.update` changes one profile in `mogud.json`. Supply only `after` to create, both `before` and `after` to edit or rename atomically, or only `before` to delete. Omit unused fields; do not send `null`. Example creation:

```json
{"after":{"name":"review","backend":"work","model":"provider/model","description":"Review code changes"},"cwd":"/work/project"}
```

Use available `models.preview` routes. Optional `cwd` scopes validation of `after` and is not saved. Deletion needs no model lookup. Send the complete original `before`, not a newer copy. A stale value, name collision or manual change to `delegates` on disk returns `conflict`. A running writer keeps its original profiles for both discovery and use.

An actual change sends `{"event":"delegates.changed","data":{}}` to all authenticated clients including the caller. After invalidation or an unconfirmed write, refresh with `delegates.list`; never replay the write automatically.

### Plan usage settings

These are daemon-wide RPCs for plan quotas across backend instances, not session or plugin commands. They use the daemon host's logins. Preferences apply to all clients. None of these calls changes the connection's `usage.changed` subscription.

- `usage.settings` (no parameters) reads the current settings without requesting fresh quotas.
- `usage.setEnabled` takes `{"enabled":true}` to turn on built-in quota tracking and display, or `{"enabled":false}` to turn it off. This preserves individual source preferences.
- `usage.setSource` takes e.g. `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`. It changes just this source, even with the master switch off. Both writes persist a target state, not a toggle.

All three return the full `proto.UsageSettings`: `available` indicates whether settings can be changed, `enabled` is the saved master switch, and `sources` is an array (possibly empty). When `available:false`, show saved preferences read-only. In particular, `--no-plan-usage` stops quota reads even for direct subscribers: `sources` and the `plans` array from `usage.plans` are empty, but preferences are preserved. Unsafe or inconsistent state can also prevent writes.

#### Configure usage sources

Each `proto.UsageSource` has `instanceId`, `provider`, `item`, a display-only `label` and its own `enabled` (on by default). Copy the exact triple from the current list; never match labels or invent items. The directory contains reported items, not provider defaults. It can include previously discovered items while polling is stopped. A failed read clears live values but retains the directory; a successful report replaces that group's items, even with an empty list.

The daemon polls by `(instanceId, provider)`. For example, Pi and native Codex logins for `openai-codex` are separate groups, while Claude and Fable on one Pi instance share an `anthropic` group. When enabled and available, built-in tracking requests a group for discovery when it has no known items, or while any known item is enabled. Disabling one item filters it out of the built-in footer, not the upstream response. Disabling every known item stops demand for that group from tracking. A direct `usage.plans` subscription independently requests **all** groups, without these filters. Sidebar rendering does not require a direct subscription.

**Validation and recovery.** Send exactly the fields shown, with a boolean `enabled`. Missing, duplicate, extra, mis-cased or mistyped fields and unknown source triples give `bad_request`. `instanceId` and `provider` match `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`; `item` matches `[A-Za-z0-9._-]{1,96}`. Writes can return `unavailable` when tracking is disabled by the daemon, or `backend` on a save failure. Source validation comes first: an unlisted triple still gives `bad_request`. At most eight usage settings calls may be pending per connection; excess calls return `busy`. If the outcome is unclear, reread instead of replaying a write.

**Refresh.** On a preference or source directory change, the daemon sends `{"event":"usage.settingsChanged","data":{}}` to every authenticated connection, including the caller. No subscription is required. A no-op write does not invalidate settings. Refetch `usage.settings` if showing it; the event carries neither settings nor readings. Do not rely on `plugins.changed` for source changes.

### Assistant file previews

Call `fs.preview` only on an explicit click. Send the session subscribed on this connection, its displayed `bindingEpoch` **even when zero**, and the path. The daemon rechecks access, subscription, cwd and binding before replying. It accepts no draft cwd and starts no writer.

- Send an absolute path or one relative to the session cwd (≤ 4096 bytes). `..` and hidden components are allowed. The reply’s `path` is normalized relative to the cwd and may start with `../`.
- The cwd is a base, not an access boundary. Any authenticated client with the required subscription can request supported files the daemon user can read, including those in other projects, the state directory and backend stores. Only regular files with a single hard link qualify. No path component may be a symlink.
- Extension and content must match. PNG, JPEG, GIF and WebP: ≤ 8 MiB, ≤ 16,384 pixels per side and ≤ 16,777,216 pixels total. UTF-8 HTML and SVG: ≤ 1 MiB. Treat the returned base64 bytes as untrusted, not a URL. Never access the daemon host filesystem directly. Web renders SVG only as an image and isolates sanitized HTML without scripts, network access or related local files.
- Malformed or incomplete parameters give `bad_request`; missing files, denied paths or access, and stale subscriptions or bindings all give `not_found`. Capacity limits give `busy`. For `unavailable`, check `reason`: `too_large` (byte limit) or `unsupported` (including invalid content or dimensions).

### Other features and compatibility

- **Reload.** `daemon.reload` takes no parameters: the daemon rereads its own `mogud.json` and enabled plugin sources, then applies only the `plugins` list (including private configuration of enabled plugins, the shared `plugins/config.json`), `planUsage` and `handoff.maxBytes`. Callers cannot supply paths, sources or settings. The result (`proto.ReloadResult`) lists the active plugin IDs, including ones kept at their previous version, and one safe diagnostic per failed plugin. An invalid `mogud.json` returns `backend` and changes nothing; a reload already in progress returns `busy`. It affects every client (plugin state resets, and the usual `plugins.*` events follow) and is not retried automatically. Local `SIGHUP` does the same.
- **Plan usage.** `usage.plans` returns the cached plan quotas of every backend instance (possibly empty at first) and idempotently subscribes the connection; later changes arrive as full `usage.changed` replacements, only to subscribers, until `usage.unsubscribe` (no params) or disconnect. This direct feed is independent of [plan usage settings](#plan-usage-settings) and unfiltered by the saved switches. Without direct subscribers, only built-in tracking can keep a group polling. The official clients do not subscribe. Each quota (`view.PlanQuota`) names its `instanceId` and `provider` plus an optional `item`, a stable key for that quota within its provider, and carries no credentials, usernames or account identifiers. Optional `short` and `logo` carry independent presentation metadata for compact terminal and Web displays. Every reported window and every credit balance is a separate quota with its own `item`; nothing is merged. The optional `windowMinutes` is the window length the backend reported (10080 for a week), absent when unknown; `credits` / `unlimitedCredits` describe a credit balance.
- **Accounts.** `accounts.list` and `accounts.unsubscribe` follow the same pattern with `accounts.changed`. Items are public login metadata per instance and provider: `driver`, `type` (`oauth` or `api_key`) and an optional `username`. Usernames or emails are visible to every subscribed client; keys, tokens, account IDs and file paths are never sent.
- **Daemon host helpers** also include `models.preview` and `fs.dirs` (directory completion).
- **Git worktree** queries use `fs.git` for a directory without requiring a session. The default returns lightweight status. Request `withLines:true` for changed-file and line counts. Queries for the same directory can share a two-second cache. Each changed file counts once even if it has both staged and unstaged edits. A truncated status listing (`truncated:true`) gives a lower bound on changed files. Treat omitted added or deleted line counts as zero only when `linesKnown:true`. Line totals sum staged and unstaged text diffs, excluding untracked files and submodules.
- **File completion** uses `fs.files`. Specify `session` for its working directory or leave it empty and pass `cwd` for a draft. The query never starts Pi. Paths are relative to the search root and directories end in `/`. Matching defaults to case-insensitive path substrings. When the daemon echoes a request for `fuzzy:true`, it matches case-insensitive subsequences in order, ranking file names ahead of paths. Without that echo, treat the results as substring matches.
  The current daemon checks up to 20,000 entries. It ranks nonempty fuzzy queries before limiting results and preserves traversal order for empty queries. An omitted or nonpositive `limit` defaults to 80 results. Positive limits are capped at 2,000. Query again when extending the input after a full page. The search follows a symlink naming the root but does not descend through links inside it. Concurrent nonempty fuzzy queries on the same connection and root can share a traversal. Overload can return `busy`. Display only the latest result for the requesting tab.

## Errors

| Code | Meaning | What to do |
| --- | --- | --- |
| `bad_request` | Invalid parameters | Fix the request |
| `conflict` | Stale history revision or conflicting reuse of an operation ID | Discard stale pages and resync. For an operation, query the original ID before taking further action |
| `unknown_method` | The daemon does not know the method | Treat the feature as unavailable |
| `not_found` | Unknown handle, dialog or file | For a session handle: reopen by `logicalId` |
| `busy` | Session or operation is busy | Wait for idle. Only use `force` on methods that support it and with explicit confirmation. It cannot bypass safety checks when deleting by `logicalId` |
| `read_only` | No usable writer right now (native writer unavailable or busy). Writes by other processes are not detected | Show the session read-only |
| `backend` | The agent rejected the command or failed | Show the message |
| `unknown` | **The outcome is unknown** (timeout, agent exited) | **Never retry automatically**: the action may already have happened. Let the user decide |
| `internal` | Daemon bug | Report it |
| `unavailable` | The requested data cannot be provided; the error's optional `reason` says why (see [Fork from a turn](#7-fork-from-a-turn)) | Explain `reason`; do not treat it as a failed action |

## Compatibility

The protocol is a public contract for third-party clients:

- **It only grows.** New methods, events and fields are added in backward-compatible ways. Existing names and meanings do not change within a protocol version.
- **Ignore what you do not know.** Clients must ignore unknown fields and unknown events. That is what lets the daemon add features without breaking your client.
- **Optional fields may be missing.** Many fields are omitted when empty; treat a missing field as its zero value.
- **Incompatible changes bump the version.** Only then does `proto.Version` (and `protocol` in `daemon.info`) change.

## What belongs to the client

- **Client state and protocol boundary.** Presentation state (open tabs, unsent drafts, scroll positions, layout, theme, preferences) stays on the client; everything else comes from `mogud` over the public protocol — never read daemon host files or start agents directly (see [Architecture: Transports and state ownership](architecture.md#transports-and-state-ownership)).
- **Device credentials grant execution access.** Anyone holding a credential can run agents and tools as the daemon user. Store it like a password and never log it or place it in logged URLs.
- **Public network protection.** Every TCP WebSocket uses [transport encryption](#transport-encryption), but across untrusted networks always add a trusted TLS reverse proxy (`wss://`) or SSH tunnel and pair the client.

## A complete example

[minimal-client](../examples/minimal-client/main.go) uses only the Go standard library, a WebSocket library and `github.com/flynn/noise` for the encrypted TCP transport. It checks the protocol version and lists live sessions. Set `MOGU_OPERATION_ID` to look up an existing operation. It never submits a prompt. It escapes control characters in server-provided titles, paths and diagnostics before printing them to the terminal.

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
mogud 0.2.1 on myhost (protocol 16)
1 running session(s)
  X5NDXAJYEVRMMM4NLDID6D7MYS  idle     Fix the login bug  (/home/me/project)
```

## Protocol index

All methods, events and error codes defined across non-test `internal/proto/*.go` files (currently [proto.go](../internal/proto/proto.go) and [routes.go](../internal/proto/routes.go)) for protocol `16` (validated by `tests/check-docs.py`).

| Section | Methods |
| --- | --- |
| [Daemon](#version-check) | `daemon.info`, `client.enableFeatures`, [`daemon.reload`](#other-features-and-compatibility), [`daemon.shutdown`](#6-leave) |
| [Session lists](#listing-and-reopening-sessions) | `sessions.live`, `sessions.list` (`indexName`, `nativeName`, `title`, `projectCwd`, `byLastUser`, `lastUserAt`, `delegatedBy`, `lastDispatch`), `sessions.dirs` |
| [Git worktrees](#git-worktrees) | `worktrees.list`, `worktrees.create` |
| [History management](#renaming-deleting-and-hiding-sessions) | `sessions.rename`, `sessions.delete` (`deleteSubagents`, `subagentCount`, `subagentWorktreeCount`, `removeWorktree`, `worktreeRemoved`, `subagentWorktreesIncomplete`), `sessions.deletePreview`, `sessions.hide`, `sessions.restore` |
| [Projects](#1-discover) | `projects.list`, `projects.add`, `projects.use`, `projects.rename`, `projects.pin`, `projects.delete` |
| [Host queries](#other-features-and-compatibility) | `models.preview`, `fs.dirs`, `fs.files`, `fs.git` |
| [File preview](#assistant-file-previews) | `fs.preview` |
| [Session handles](#2-get-a-session-handle) | `session.new` (`projectCwd`), `session.open` |
| [Subscription & history](#3-subscribe-and-follow) | `session.subscribe`, `session.history`, `session.itemChunk` (optional `view.Item.operationId`) |
| [Tool views](#declarative-tool-views) | `session.toolView` |
| [Routing & recovery](#routed-submissions) | `session.submit`, [`session.handoff`](#handoff-disclosure), `operations.get`, `operations.acknowledge` |
| [Session actions](#4-act) | `session.abort`, `session.compact`, `session.models`, `session.commands` |
| [Dialogs & questionnaires](#5-answer-dialogs) | `session.dialog` |
| [Leave](#6-leave) | `session.unsubscribe`, `session.close` |
| [Fork](#7-fork-from-a-turn) | `session.fork` |
| [Plugin commands](#plugin-commands-and-sidebar-cards) | `plugins.run` |
| [Card actions](#plugin-card-actions) | `plugins.act` |
| [Summaries](#session-summaries) | `session.summary` |
| [Plugin settings](#plugin-settings) | `plugins.list`, `plugins.setEnabled`, `plugins.reload` |
| [Backend tools](#backend-tool-settings) | `backend.tools`, `backend.setToolDisabled`, `backend.setToolHook` (`pending`, `hook`) |
| [Subagents](#subagent-settings) | `delegates.list`, `delegates.update` |
| [Plan usage settings](#plan-usage-settings) | `usage.settings`, `usage.setEnabled`, `usage.setSource` |
| [Plan usage & accounts](#other-features-and-compatibility) | `usage.plans`, `usage.unsubscribe`, `accounts.list`, `accounts.unsubscribe` |

| Audience | Events |
| --- | --- |
| All connections | [`sessions.live`, `sessions.changed`, `projects.changed`](#1-discover), [`usage.settingsChanged`](#plan-usage-settings), [`backend.toolsChanged`](#backend-tool-settings), [`delegates.changed`](#subagent-settings) |
| All connections (plugins) | [`plugins.commandsChanged`](#plugin-commands-and-sidebar-cards), [`plugins.sidebarChanged`](#plugin-sidebar-and-footer), [`plugins.summaryChanged`](#session-summaries), [`plugins.changed`](#plugin-settings) |
| Session subscribers | [`session.patch`](#3-subscribe-and-follow), [`session.operationChanged`](#routed-submissions), [`session.notify`, `session.editor`](#5-answer-dialogs), [`session.closed`](#6-leave) |
| Usage / account subscribers | [`usage.changed`, `accounts.changed`](#other-features-and-compatibility) |

[Error codes](#errors): `bad_request`, `conflict`, `unknown_method`, `not_found`, `busy`, `read_only`, `backend`, `unknown`, `internal`, `unavailable`
