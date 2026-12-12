# P5 · Codex App Server stdio transport

`internal/daemon/backend/codex/rpc` owns **one subprocess and one bidirectional JSONL connection**. It neither imports the daemon actor nor registers a backend. A metadata caller can start a short-lived connection, issue only `model/list`, `thread/list`, `thread/read` or paginated read requests, then close it. Connecting does not start/resume a thread, run a turn, acquire a writer lease or sign in. Do not share its server-request tokens with a later binding.

## Native baseline

In a shell sourced with `tests/e2e-env.sh`, with `HOME` checked under `/tmp/mogu-e2e.*`, `CODEX_HOME` in the same sandbox, and cwd the empty sandbox project:

```sh
codex --version
codex app-server generate-json-schema --out "$MOGU_E2E/schema"
```

Observed `codex-cli 0.153.2`. Both commands returned 0. The CLI warned that it would not create PATH aliases in a temporary Codex home; schema generation succeeded. No real app-server transport, account, inference or model request was run. The following names/shapes come from those generated files, not a pin to this version:

| Schema / frame | Relevant property |
|---|---|
| `v1/Initialize{Params,Response}` | `clientInfo.name/version`; response includes `userAgent`, `codexHome`, platform fields. Then client sends `{"method":"initialized"}`. No experimental capability is requested. |
| `v2/ModelListResponse`, `ThreadListResponse` | `data` and optional `nextCursor`; pagination cursors are not persistent history anchors. `thread/read` with `includeTurns` and the separate `thread/turns/list`, `thread/items/list` forms exist. Item list entries contain `turnId` and `item`. |
| `v2/TurnStart{Params,Response}`, `TurnSteerParams`, `TurnInterruptParams` | `turn/start` sends `threadId`, `input` and optional model/effort; receipt is `turn`, not a user-item ID. Steer includes `expectedTurnId`; interrupt includes `turnId`. |
| `ServerRequest`, `ServerNotification`, `RequestId` | `item/commandExecution/requestApproval`, `item/fileChange/requestApproval`, `item/permissions/requestApproval`, `item/tool/requestUserInput` are requests in the **opposite** direction. `serverRequest/resolved` carries a native request ID. IDs can be signed integers or strings. |
| `v2/ThreadInjectItems{Params,Response}` | Wire method `thread/inject_items`, raw `items`, empty success object: no item IDs or deduplication guarantee. Schema presence alone does not enable injection. |

## Adapter interface

- `rpc.Start(ctx, rpc.Config{Bin, Dir, Home, Env})` runs `Bin app-server` with pipes, no shell or network listener flags. `Dir` and `Home` are absolute, trusted host paths; `Bin` is a configured absolute executable or a trusted PATH command. The caller checks path ownership, storage scope and actual thread identity. The transport checks the returned home and user-agent before exposing the connection. `Env == nil` uses the configured host environment; `CODEX_HOME` is replaced, `PI_*` and `MOGU_*` are removed. No credentials are looked up, copied between products or logged. Stderr is discarded, not buffered or forwarded to the client.
- `written, err := c.Call(ctx, method, params, &typedResult)` or `c.CallWritten(ctx, method, params, &typedResult, barrier)`. A fresh barrier closes after the local write attempt, even on failure, **not** when the server accepts. A complete write may still have no native result; partial writes fail the connection and match `rpc.ErrUnknown` even when `written == false`. `*rpc.RemoteError` exposes only the numeric code (`-32601`: method unavailable); a structured error is not necessarily proof of no external effect. Validate the expected thread, turn, item, and native result shape at the driver. Timeout/exit after a write or an undecodable result is uncertain; never retransmit on that basis.
- `c.Events()` yields ordered `rpc.Event{Method, Params, Request}`. A notification has `Request == nil`. Reply via the original `Request.Reply(ctx, nativeResult)` or `Request.Reject(ctx, code)`; `ID()` returns an independent copy of the native JSON ID. Replies are single use and scoped to that connection. A resolved, duplicate or disconnected request cannot use an old token to grant the next approval. **No** permission is granted by this layer. The driver still validates binding epoch, thread, turn, item, exact requested scope and allowed answers, and owns timeouts or explicit native denials. Drain events concurrently; EOF/`Done()` invalidates any idle certificate, and `Err()` reports the local failure category.
- Limits per process: 16 MiB per JSONL frame, 64 concurrent calls, 64 outstanding server requests, 256 queued events / 32 MiB of event payload, 65,536 seen server request IDs before fail-closed turnover. The reader handles responses independently of a blocked event consumer. Overflow, conflicting envelope keys, unexpected future reply IDs, or reused server request IDs disconnect; cancelled client IDs are never reused. Startup has a 15 s ceiling, a call 30 s and a pipe write 15 s, all shortened by the caller's context.
- `Close()` interrupts I/O, signals the dedicated process group and waits for the direct child. On Linux `waitid(WNOWAIT)` watches the unreaped group leader, including when a child inherits stdout; macOS uses `EVFILT_PROC/NOTE_EXIT`. Reaping follows group signalling, not vice versa. On other Unix systems explicit close/EOF is needed if a descendant retains a pipe. Non-Unix fails before launch. A close error is not proof of cleanup; keep the owning slot/lock fenced. This is not a mechanism to kill processes that daemonize into other groups, or a guarantee of external-tool exactly-once execution.

## Offline fixture

Set the **trusted configured binary** to the absolute `tests/fake_codex_app_server.py`, keeping the normal `app-server` argv. It refuses to operate unless `HOME`, `CODEX_HOME`, and the subprocess working directory are under the same `/tmp/mogu-e2e.*` sandbox. It uses only Python's standard library and never executes the displayed tool commands or grants OS permissions. Its synthetic thread files live in `$CODEX_HOME/fixture-threads`; `$CODEX_HOME/fixture-counts.jsonl` records method/side-effect counts and synthetic native IDs independently of the transport. No prompt text is logged in that journal. `thread/read` on a new connection needs no start/resume. Models are `codex-fixture` and `codex-fixture-mini`, with `low`/`medium`/`high` efforts.

Optional sandbox-only `$CODEX_HOME/fixture.json` selects deterministic cases:

| Key | Behaviour |
|---|---|
| `pageSize`, `source`, `archived` | Force pagination (e.g. `1`); select source / archive status at creation. `thread/list` filters CWD, source, provider and archive. |
| `requests` | Sequence such as `["command","file","input","permissions"]`, issued during `turn/start`. Command output and assistant message deltas are separate notifications. Requests need the matching native answer, or can be interrupted and resolved. |
| `holdTurn`, `lostTurnAck` | Keep the turn open for steer/interrupt; or durably count native acceptance, then exit before responding. No transport retry. |
| `unavailable`, `injection` | Disable named methods (`-32601`). Injection variants: `unsupported` (default), `opaque` (empty ACK only), `readable` (fixture explicitly exposes native readback), `lostAck` (record effect, disconnect). A readable injection is a simulated capability, **not** a claim about the installed binary. |

## Evidence and limits

Tests launch the executable fixture with a private sandbox and a minimal environment. `TestCorrelationAndLateResponse` reverses concurrent replies and releases a cancelled reply after its caller went away. `TestProtocolLimitsAndPrivacy` rejects malformed/oversized envelopes, wrong IDs, wrong home, and notification overflow; a remote error exposes neither stderr nor native error data. `TestBlockedWrite` times out an actual partially written pipe frame. `TestLeaderExitReleasesDescendant` checks release of a file lock held by the simulated leader's child, which inherited stdout. `TestBidirectionalTurnAndColdRead` covers command/file/user/permission requests, exact-turn steer, interrupt, late UI reply rejection, streaming, cold read and resume. `TestLostReceiptNoReplay` reopens the fixture and checks its independently recorded native effect count. `TestThreadPagesAndFilters` and `TestInjectionEvidence` cover paged archives and four distinct injection outcomes.

Sandbox verification: `go vet ./internal/daemon/backend/codex/rpc`, `go test -count=1 ./internal/daemon/backend/codex/rpc ./internal/archtest`, and `go test -race -count=20 ./internal/daemon/backend/codex/rpc` passed on Linux. Python bytecode compilation output went only to the sandbox. macOS arm64 test binary cross-compilation passed; macOS runtime behaviour was not tested. These checks cover **transport + fake subprocess**, not production-driver wiring, thread locks, daemon/UI integration, real Codex handshake or real models.
