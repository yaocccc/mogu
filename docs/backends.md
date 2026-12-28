# Backend integration guide

[简体中文](backends.zh-CN.md) · [Documentation](../README.md#documentation) · [Architecture](architecture.md) · [Contributing](../CONTRIBUTING.md) · [Testing](testing.md)

This guide covers the contracts, registration hooks, subtle pitfalls, and boundary rules for maintaining the Pi, Codex, and Antigravity CLI adapters or implementing a new native backend (such as Claude Code or a custom agent) inside `mogud`. Before changing dispatch, settlement, or idle release behavior, also review the [session model and delivery ledger](architecture.md#session-model-and-delivery-ledger).

## Peer backend model

- **Equal peers under one tree.** Every production adapter (`pi`, `codex`, `agy`, and any future backend) lives under `internal/daemon/backend/` and implements the same neutral contracts. Fake drivers ([fake.go](../internal/daemon/driver/drivertest/fake.go), [fake_rpc.py](../tests/fake_rpc.py), [fake_codex_app_server.py](../tests/fake_codex_app_server.py), [fake_agy_acp.py](../tests/fake_agy_acp.py), [fake_daemon_blank.py](../tests/fake_daemon_blank.py)) exist only for tests and are never registered in production.
- **No backend-name branching outside adapters.** Core daemon code (`internal/daemon` outside `backend/`), the TUI, and the Web client branch only on declared `driver.Capabilities`, `Factory.Projection`, `Factory.Storage`, and optional interface checks — never on backend kind strings or model provider names.
- **Automated boundary guards.** [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go) blocks non-adapter Go imports of `internal/daemon/backend/<kind>` (except `tooldefs` and three explicit test assembly files) and rejects backend or provider string literals in production Go code. [backend_test.go](../internal/archtest/backend_test.go) keeps native wire envelopes out of `driver`, `execution`, and `catalog`. [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) enforces the same literal ban across Web sources.

## Core interfaces

All adapters implement two required interfaces defined in [driver.go](../internal/daemon/driver/driver.go):

- **`driver.Driver`**: embeds `driver.HistoryReader` (`ReadHistory`) and adds `Namespace` (returning the stable non-empty native storage scope), `Models` (returning cold `[]driver.RouteModel` directly), `Discover`, and `Open`.
- **`driver.Binding`**: owns one live native writer generation and exposes `Source()` (`{Key, Epoch}` carrying `driver.NativeKey` and the monotonic binding epoch), `Send(ctx, Input) (Receipt, error)`, `Stop(ctx)`, `Events() <-chan Event`, and `Close()`.

Every implementation must uphold six behavioral invariants:

1. **Cold reads never acquire writers.** `ReadHistory`, `Discover`, and `Models` are strictly read-only cold reads. They must never start or resume a writer process, mutate native storage, or depend on an active binding.
2. **Accurate delivery evidence (`Receipt.State`, `Disposition`, and `TurnID`).** `Send` must accurately distinguish `Accepted`, `Rejected`, `NotWritten`, and `Unknown` in `Receipt.State`, plus `Started` and `Handled` in `Disposition`. When `Receipt.State` is `Accepted` and `Disposition` is `Started`, keyed backends (the default `ExecutionPolicy{UnkeyedTurns: false}`, including minimal backends) must return a non-empty `Receipt.TurnID` matching `TurnEnded.TurnID`; only unkeyed backends declaring `UnkeyedTurns: true` and implementing `driver.IdleChecker` may omit `TurnID` (pairing start/end edges with independent idle proof). Any supplied `TurnID` must pass `driver.ValidReceiptToken` (up to 1024 ASCII bytes: letters, digits or `_:-./+@=`). An `Accepted` receipt lacking valid correlation evidence or carrying an unrecordable key is downgraded fail-closed to `Unknown` (`driver.ErrDeliveryUnknown`) rather than wedging the session. An unexpected queued prompt ACK means `Unknown`; never resend or match by text. Preserve delivery fences for older ledger entries. A timeout, context cancellation, or transport failure never proves a prompt was not written: whenever write outcome is uncertain, return `Unknown` (wrapping `driver.ErrDeliveryUnknown`) — never `NotWritten`, and never auto-replay. Similarly, `Open` may return `driver.ErrCreateNotWritten` only with positive proof that no native creation was attempted. The daemon records uncertain writes in the delivery ledger and reconciles via receipts instead.
3. **No silent downgrade on settings.** Verify requested model, provider, thinking level, speed tier, and images before writing a prompt (invoking `Input.ConfirmSettings` once verified). Never silently fall back to another model or drop unsupported thinking or compaction instructions; reject before writing and return `NotWritten`. Pi persists a `-1` fence before native setters and certifies settings only after checked readback for the exact `driver.NativeKey`. On resume verify that same native identity and check for settings drift; client preferences prove neither.
4. **Idempotent `Close()` and cleanup fencing.** `Close()` must be safe to call more than once, interrupt pending calls, and close `Events()`. If cleanup fails or writer exit cannot be confirmed, the daemon keeps the writer slot fenced (`cleanupFenced` in [binding_close.go](../internal/daemon/binding_close.go)) and blocks new sends or replacement writers until cleanup succeeds.
5. **Typed, attributed events and structured terminal outcomes.** Every `driver.Event` carries fixed `Source` (`{Key, Epoch}`) and monotonic `Seq`. `driver.TurnEnded` must report its verdict via structured `Event.Outcome` (`driver.TurnCompleted`, `driver.TurnFailed`, `driver.TurnInterrupted`, or `driver.NoTurnEvidence` when terminal evidence is insufficient); `Event.Text` is display/diagnostic metadata only and never decides success or failure, and missing evidence leaves the ledger at `accepted` / `terminal_unknown` instead of fabricating completion. `DisplayUpdate` must contain only projected, native-attributed fields — never raw native envelopes, unattributed echoes, additive token deltas (tokens are native snapshots), or filesystem paths for images (inline validated data only). `Live` and `State` frames are display snapshots, never delivery receipts.
6. **Live capability intersection.** `execution.Session.Actions(driver.Capabilities)` in [controller.go](../internal/daemon/execution/controller.go) intersects the instance's declared `driver.Capabilities` ceiling ([registry.go](../internal/daemon/driver/registry.go)) with the interfaces actually implemented by the live `driver.Binding`. Declaring a flag without implementing the binding interface disables the action, and implementing an interface without declaring the ceiling does not grant it. Codex uses `turn/steer` with `expectedTurnId`. Pi uses `streamingBehavior: 'steer'`; its native `queued` acknowledgement means backend acceptance, not a Mogu queue. agy sends a second `session/prompt` in the same session, with an independent result for each RPC. There is no general guarantee of targeting a particular turn.

## Optional capabilities

Adapters opt into richer behavior through small, orthogonal interfaces checked by the daemon or execution controller.

### Routing, models, and speed

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.LiveCatalog` | `LiveModels` | [driver.go](../internal/daemon/driver/driver.go) | Optional live model catalog on an already-owned binding without starting a process. When implemented, live checks use `LiveModels` exclusively and never silently fall back to cold `Driver.Models` on failure; when omitted, live checks use cold `Driver.Models`. |

### Execution and lifecycle

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.ExecutionPolicyProvider` | `ExecutionPolicy` | [execution.go](../internal/daemon/driver/execution.go) | Stable native writer semantics (`UnkeyedTurns`, `WaitForAbort`, `LateTurnReceipt`, `EOF`, `FenceCleanupFailure`, `RetireUnwatched`). |
| `driver.WriteBarrier` | `SendWritten` | [driver.go](../internal/daemon/driver/driver.go) | Closes `written` once the native write attempt finishes or is ruled out, ordering subsequent writes before ACK. |
| `driver.RequestRunner` | `StartRequest` | [request.go](../internal/daemon/driver/request.go) | Separates prompt write submission from long-turn terminal observation for request-terminal native protocols (such as ACP `session/prompt`) without equating stdin writes to native acceptance. If `Done` can overtake the event stream, set `RequestOutcome.AfterEventSeq` to the last successfully emitted `driver.Event.Seq`, not the native frame number. |
| `driver.IdleChecker` / `driver.BackgroundIdleChecker` | `ConfirmIdle`, `BackgroundIdle` | [execution.go](../internal/daemon/driver/execution.go) | Live-binding idle checks; `ConfirmRelease` requires both before releasing an idle writer and keeps the writer if idle state cannot be confirmed. |
| `driver.NextChecker` | `CheckNext` | [execution.go](../internal/daemon/driver/execution.go) | Read-only preflight before starting a new turn. Reject busy requests without automatic retry. |
| `driver.TargetedStopper` | `StopOperation` | [execution.go](../internal/daemon/driver/execution.go) | Scopes `StopChecked` to the admitted operation or native turn ID; returning `driver.ErrBusy` maps to `execution.ErrStaleOperation`. |
| `driver.InitialLeafProvider` / `driver.InitialStateProvider` | `InitialLeaf`, `InitialState` | [execution.go](../internal/daemon/driver/execution.go) | Exposes the initial native leaf and immutable display snapshot captured during `Open` without extra backend I/O. |
| `driver.DraftStore` | `InspectDraft`, `InspectDraftLeaf`, `DiscardEmptyDraft` | [driver.go](../internal/daemon/driver/driver.go) | Authenticates and discards unpopulated draft files (Pi). |

Key `driver.ExecutionPolicy` choices for new adapters:

- **Turn correlation:** Set `UnkeyedTurns: true` if native events lack stable receipt keys. If independent runs can also start on the same writer, set `SpontaneousRuns: true` and implement `driver.TurnWatermarker` as Pi does. Omit `Receipt.TurnID` even when events have display IDs. Set `Event.AfterPrompt` on `TurnStarted` from the last primary write that could have caused it, sampled at native frame ingress. This excludes runs observed before the write; it never authorizes acceptance. Publish each lifecycle edge’s `Seq` before offering an idle sample. Settlement waits for the actor to observe that sequence; a competing run invalidates the outcome, not the receipt. Display IDs do not establish ownership. Set `LateTurnReceipt: true` if an interrupted `Send` can still return a native turn ID (like Codex).
- **Stream EOF & cleanup:** Choose `EOF` among `driver.RetainOnEOF` (default: fail and keep slot), `driver.ReleaseOnEOF` (Codex: fail and release unless already closing), and `driver.FencedReleaseOnEOF` (Pi and Antigravity CLI: fold `driver.BindingExited` into EOF and fence through cleanup). Pair with `FenceCleanupFailure: true` when failed cleanup must keep the slot fenced.
- **Preflight & retirement:** Use `RetireUnwatched` only when native writer semantics specifically require it (the zero `driver.ExecutionPolicy` opts into no special handling). Duplicate `HistoryStable` filtering and failure reset on healthy open are built-in daemon rules.

### History, titles, and reconciliation

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.LiveHistoryReader` | `ReadLiveHistory` | [driver.go](../internal/daemon/driver/driver.go) | Reads current history directly from an owned live binding. |
| `driver.TitleReader` / `driver.CachedTitleReader` | `ReadTitles`, `CachedTitle` | [titles.go](../internal/daemon/driver/titles.go) | Optional read-only display titles for catalog pages (never persisted in the logical session index). |
| `driver.TurnEvidenceReader` | `ReadTurnEvidence` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | Cold observation of a persisted turn receipt without opening a writer (`driver.ReceiptEvidence`, Codex). |
| `driver.IdleProver` / `driver.IdleProof` | `AcquireIdle` / `Check`, `Close` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | Storage-backed idle proof spanning observation and commit (`driver.BranchEvidence` / `driver.ReceiptEvidence`). |
| `projectedReader` | `ReadProjectedSpan` | [route_history.go](../internal/daemon/route_history.go) | Rich display projection (tool output, reasoning, images) beyond disclosure-safe `Record.Text`. |
| `incrementalDriver`, `metadataProbe`, `identifiedRoot` | `NewMetadataWalk`, `ProbeMetadata`, `DiscoveryFingerprint` | [scanner.go](../internal/daemon/catalog/scanner.go) | Single-pass catalog scanning, absent-entry probes, and storage-root fingerprint revalidation (storage namespace comes from `Driver.Namespace`). |

> **Recovery limitation without native reconciliation:** Minimal backends that omit `Factory.Index.IdleEvidence` (`driver.ReceiptEvidence` / `driver.BranchEvidence`) and the matching `driver.IdleProver` / `driver.TurnEvidenceReader` implementations cannot automatically clear a delivery fence on cold open or writer exit once an operation enters `unknown` or `accepted` / `terminal_unknown`. Calling `operations.acknowledge` ends client waiting while retaining the tail fence (`operations.tail_fenced`), so operations such as `session.handoff` can still return `reconciliation_required`. The old receipt alone does not block a new submission. Never resend automatically.

### Session actions and dialogs

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.Responder` | `Answer` | [dialog.go](../internal/daemon/driver/dialog.go) | Delivers user replies to pending approvals, prompts, and questionnaires; must validate adapter-owned `Dialog.ID`, scope, and expiry, deny unsupported requests at source, and return `driver.ErrAnswerNotWritten` only when definitely unwritten and still pending. |
| `driver.Forker` | `Fork` | [fork.go](../internal/daemon/driver/fork.go) | Forks from a user turn cursor on the driver and/or live binding; a live binding lacking `Forker` never falls back to cold `Fork`. |
| `driver.Compactor` | `CompactWritten` | [actions.go](../internal/daemon/driver/actions.go) | Native context compaction that closes `written` at the write boundary. |
| `driver.CommandSource` | `Commands` | [actions.go](../internal/daemon/driver/actions.go) | Lists live session slash commands, including directory-specific extensions. |

### Handoff, quota, and trust

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.PublicHistory` | `PublicRecord` | [driver.go](../internal/daemon/driver/driver.go), [native_handoff.go](../internal/daemon/native_handoff.go) | Authorizes branch-authenticated text for read-only explicit handoff drafts (`session.handoff`). |
| `driver.AccountProvider` & `driver.UsageProvider` | `Accounts`, `UsageProviders`, `UsageFor` | [usage.go](../internal/daemon/driver/usage.go) | Read-only account and plan-quota snapshots; must never open sessions, take a writer, or refresh tokens. |
| `scopedDirectoryTrustDriver` | `DirectoryTrustScope` | [directory_trust.go](../internal/daemon/directory_trust.go) | Pointer-equality guarded opt-in for Mogu approval trust (Codex and Antigravity CLI): global top-level `trustAll`/`trustedDirectories` highest, then `backendTrust.<kind>`, plus in-memory per-session trust (`trustSession`). |

### Storage roles

Storage authority is **assembly-gated** through `Factory.Storage` ([factory.go](../internal/daemon/backend/factory.go)), never inferred from bare type assertions:

- **`Storage.Files` -> `nativeFileStore`** ([logical_alias.go](../internal/daemon/logical_alias.go)): granted only via `fileStore` in [backends.go](../internal/daemon/backends.go), giving Pi single-file history access and file mutation authority.
- **`Storage.Deletion` -> `nativeDeleter`** ([logical_delete.go](../internal/daemon/logical_delete.go)): granted only via `deletionStore` in [backends.go](../internal/daemon/backends.go), allowing Codex thread and descendant deletion or Antigravity CLI cleanup by full conversation ID, including any subagents the CLI removes.

Each factory's `storage` callback checks the exact concrete driver pointer (e.g., `*pi.Driver`, `*codex.Driver`), preventing wrapper structs with promoted methods from claiming native storage authority.

## Factory and discovery

- **Factory contract ([factory.go](../internal/daemon/backend/factory.go)):** Each adapter registers a `backend.Factory` defining `Kind`, `Name`, `Implicit`, `Detect`, `Capabilities`, `Projection`, `Index`, `Tools`, `CustomNames`, `Check`, and unexported `args`/`configure`/`storage` hooks. `configure` receives `backend.Options` and returns `backend.Result`; it must only validate local paths and construct in-memory values without probing remote services or starting writers.
- **Projection flags:** `Factory.Projection` describes read and event shape even while an instance is offline, and never authorizes opening, writing, or settling a turn:
  - `RecordedContext`: verifies context usage against a complete native branch (Pi).
  - `EventualHistory`: cold metadata reader can lag the writer's stable cursor (Codex and Antigravity CLI).
  - `LiveContext`: context usage is available only from live token observations (Codex and Antigravity CLI).
  - `TurnProgress`: derives working progress from keyed events rather than native frames (Codex and Antigravity CLI).
  - `FirstCallKnown`: only set when accepting a turn establishes its first model call (Codex). Never count tools or usage updates as calls.
- **Index policy ([index.go](../internal/daemon/backend/index.go)):** `backend.IndexFormat()` assembles `driver.IndexFormat` from every registered `Factory.Index` (`driver.IndexPolicy` with `LocatorPolicy`, `NativeMutation`, `MissingDeletion`, and `IdleEvidence` in [index.go](../internal/daemon/driver/index.go)).
- **Filename convention (critical):** Every linked backend **must** live in `internal/daemon/backend/<kind>.go` and call `register(Factory{...})` inside `init()`. [factory_test.go](../internal/daemon/backend/factory_test.go), [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go), and [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) all scan `internal/daemon/backend/*.go` (excluding `factory.go`, `index.go`, and `*_test.go`) to discover backend kinds automatically without importing adapter packages.
- **Auto-discovery and CLI overrides ([backends.go](../internal/daemon/backends.go)):** When [mogud.json](configuration.md#mogudjson) omits `backends`, the single `Implicit: true` factory (`pi`) is enabled along with any optional factory whose `Detect()` returns `true` while `--auto-backends` is enabled (the default). Auto-detected candidates are skipped if configuration fails, `Health != driver.Ready`, or their canonical `Root` collides with an already-assigned native store. Supplying an explicit `backends` array in `mogud.json` (even `[]`) disables auto-discovery completely. Runtime flags `--backend-bin ID=BIN`, `--backend-root ID=ABS_DIR`, and `--backend-arg ID=VALUE` override only already-enabled instances and never create or discover one. `Factory.Check` powers `mogud doctor` without spawning the backend or opening the catalog. Neither implicit enablement nor discovery selects a draft model. Clients use catalog order for fallback among available models, not native default-model markers.

```json
{
  "backends": [
    {"id": "pi", "driver": "pi", "enabled": true},
    {"id": "codex", "driver": "codex", "enabled": true, "bin": "/usr/local/bin/codex", "root": "/home/user/.codex"}
  ]
}
```
- **Per-instance tool disabling ([backend_tools.go](../internal/daemon/backend_tools.go)):** `Factory.Tools` exposes disableable tool names to `backend.tools` and `backend.setToolDisabled`, persisted per `(instanceId, kind)` in `backend-tools.json` under the state directory. `Factory.ToolsEnabled` can gate listing, changes, and writer snapshots per instance without invalidating saved preferences. Setting `Factory.CustomNames` treats `Tools` as suggestions and allows any valid custom tool name. Before opening a writer, the daemon snapshots the saved list into `OpenRequest.DisabledTools` so concurrent edits never mutate an in-flight open.

## Reference adapters (Pi, Codex, and Antigravity CLI)

The three built-in adapters illustrate contrasting native designs and reusable patterns:

| Aspect | Pi ([pi.go](../internal/daemon/backend/pi.go), `backend/pi/`) | Codex ([codex.go](../internal/daemon/backend/codex.go), `backend/codex/`) | Antigravity CLI ([agy.go](../internal/daemon/backend/agy.go), `backend/agy/`) |
| --- | --- | --- | --- |
| Storage & index | Single-file JSONL sessions; `Storage.Files: true`; `driver.BranchEvidence`; `Projection{RecordedContext: true}` | App Server stdio JSON-RPC; `Storage.Deletion: true`; `driver.ReceiptEvidence`; `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}` | `Storage.Deletion: true` via `agy conversations clean` only; strict read-only SQLite + protobuf history and `brain/<id>/.user_uploaded/` raster image sidecars (`backend/agy/store/`, CLI `antigravity-cli` only); `Detect` requires `agy` and an existing CLI directory; `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}` |
| Process model | One supervised RPC process per open writer; cold reads parse JSONL directly | One dedicated writer subprocess per open session; short-lived 30s metadata subprocesses ([driver.go](../internal/daemon/backend/codex/driver.go)) for cold reads | One dedicated `agy acp` subprocess per open session using `driver.RequestRunner`; cold `Models` invokes `agy models` and cold history reads SQLite directly |
| Process cleanup | Linux child subreaper via `/proc/self/exe` (`argv[0] = "mogud-pi-reaper"`, `PR_SET_CHILD_SUBREAPER`) passing stdio directly to `mogud` while reaping detached tool descendants before writer handoff ([supervisor_linux.go](../internal/daemon/backend/pi/runtime/supervisor_linux.go)) | Process group (`Setpgid: true`) with Linux `waitid(WNOWAIT)` leader-exit detection and process-group `SIGKILL` via shared `procutil` ([procutil.go](../internal/daemon/backend/procutil/procutil.go), [proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go), [observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)); `BackgroundIdle` checks `thread/loaded/list` before release ([binding.go](../internal/daemon/backend/codex/binding.go)) | Process group (`Setpgid: true`) with `waitid(WNOWAIT)` / `SIGKILL` cleanup via shared `procutil` ([client.go](../internal/daemon/backend/agy/client.go), [binding.go](../internal/daemon/backend/agy/binding.go)), `EOF: driver.FencedReleaseOnEOF`, `FenceCleanupFailure: true`, best-effort `session/close` WAL checkpoint, and SQLite `not_fully_idle` `BackgroundIdle` check |
| Tool switches | `CustomNames: true`; allowlisted `StartupArgs` merging repeated `--exclude-tools` / `-xt` with `OpenRequest.DisabledTools` ([args.go](../internal/daemon/backend/pi/args.go)) | 5 fixed native switches (`shell_tool`, `request_user_input`, `update_plan`, `view_image`, `web_search` in [capabilities.go](../internal/daemon/backend/codex/capabilities.go)) | [Optional tool hook](configuration.md#antigravity-cli-tool-switches) receives exact names via the writer’s `MOGU_AGY_DISABLED_TOOLS` environment variable; allowlisted `StartupArgs` (`--disable-telemetry`, `--sandbox` in [args.go](../internal/daemon/backend/agy/args.go)); one-time permission dialogs only (`allow_once` / `reject_once`, strict `sessionId` and pre-filter `optionId` uniqueness checks, `CanApproveOnce: true` only for a single unambiguous `allow_once` option with `toolCallId`, active prompt lifecycle gating, and `DirectoryTrustScope` opt-in for tiered global/`backendTrust.agy` and in-memory session trust) |
| Questionnaires (`ask_question`) | Ephemeral `--extension` script + `0600` `connection.json` (no token in argv/env) talking to loopback MCP; temp dir removed on exit ([mcp.go](../internal/daemon/backend/pi/mcp.go)) | Native `item/tool/requestUserInput` (1–16 questions via shared `questionnaire.Form`, writer-level `features.default_mode_request_user_input` enabled unless `request_user_input` is disabled; see [questions.go](../internal/daemon/backend/codex/questions.go)) plus ephemeral `"mogu_<rand>"` MCP config over stdio (`tool_timeout_sec: 86400`) and strict `mcpServer/elicitation/request` approval fence ([mcp.go](../internal/daemon/backend/codex/mcp.go)); built-in `@host` collab card ([card-collab.json](../internal/daemon/backend/tooldefs/codex/card-collab.json)) | Native ACP `elicitation/create` (`mode: "form"` via shared `questionnaire.Form`; keeps `mcpServers: []` and never calls `OpenRequest.IssueMCP`; see [elicitation.go](../internal/daemon/backend/agy/elicitation.go)) |

**Antigravity CLI usage.** In 1.6.4, `usage_update._meta.antigravity.turnUsage` and the `session/prompt` reply's `result.usage` report the same request totals. Accept only snapshots with zero or absent `cachedWriteTokens` and `totalTokens = inputTokens + cachedReadTokens + outputTokens`. Do not add `thoughtTokens` to output. Keep `used` and `size` for context only. A second prompt has no atomic target-turn check.

**Cold Antigravity CLI titles.** Startup lists consult only the in-memory title cache. On a miss, a read-only background lookup verifies the local CLI conversation and working directory. As when opening a session, it prefers a usable native title, then the first user input. The lookup checks only the first such input within the first 32 steps (payload up to 64 KiB). If no usable input is available, it falls back to the native preview, which can change as the conversation progresses. Unverified identity or a metadata field over 1 MiB yields no title. Clients refresh on `sessions.changed` without opening sessions, starting writers, or persisting titles in the index.

Subtle adapter lessons worth carrying into new backends:

- **Isolate descendant reaping per writer.** On Linux, Pi gives each writer its own subreaper rather than making `mogud` itself a subreaper. Codex and Antigravity CLI use `procutil` and `waitid(WNOWAIT)` to observe leader exit even when a helper inherits stdout. Signal the group with `SIGKILL` before reaping the leader; this cannot reach descendants that left the group. Use `procutil.RunGroup` for short-lived commands. `WaitDelay` limits pipe draining, not descendant lifetime.
- **Keep credentials off argv, env, and persistent config.** Pi writes a temporary `0600` `connection.json`; Codex sends the Bearer token only over the private stdio `thread/start` / `thread/resume` config payload, keeps `CanApproveOnce: false` on MCP elicitation dialogs so approval trust never auto-approves `ask_question`, and omits `_meta` on replies so Codex never saves permanent approval; Antigravity CLI uses its native ACP questionnaire protocol without injecting Mogu MCP credentials, and session trust, directory trust, and `trustAll` never auto-answer ordinary questionnaires on any backend.
- **Handle eventual readback without retrying `Send`.** When native metadata can lag ACK (`Projection{EventualHistory: true}`), use `driver.AwaitReadback` ([readback.go](../internal/daemon/driver/readback.go)) for read-only retries while never replaying the write.

### Shared adapter helpers

- **`internal/daemon/backend/activity`** ([reader.go](../internal/daemon/backend/activity/reader.go)): cancellable reader (`Cancellable`), JSONL line reader with a caller-supplied limit (`ReadLine`), and inode-checked regular-file visitor (`VisitRegular`).
- **`internal/daemon/backend/fsutil`** ([root.go](../internal/daemon/backend/fsutil/root.go), [json.go](../internal/daemon/backend/fsutil/json.go), [trust_unix.go](../internal/daemon/backend/fsutil/trust_unix.go)): `os.OpenRoot`-based symlink-free bounded file reads (`ReadRootFile`), canonical JSON/string digests (`CanonicalJSONDigest`, `DigestStrings`), and Unix trusted-root/ownership walks (`ResolveTrustedPath`, `CheckTrustedRoot`, `CheckDirOwned`, `CheckRegularOwned`).
- **`internal/daemon/backend/procutil`** ([procutil.go](../internal/daemon/backend/procutil/procutil.go), [proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go), [observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)): shared subprocess process-group setup, cancellation, and cleanup (`SetGroup`, `KillGroup`, [`RunGroup`](../internal/daemon/backend/procutil/run.go)) plus platform leader-exit observation (`ObserveExit`).
- **`internal/daemon/backend/questionnaire`** ([form.go](../internal/daemon/backend/questionnaire/form.go), [questions.go](../internal/daemon/backend/questionnaire/questions.go)): backend-agnostic multi-step questionnaire state machine (`Form`) and the MCP questionnaire pump (`Inbox`) serialized with writer lifecycle events.
- **`internal/daemon/backend/tooldefs`** ([files.go](../internal/daemon/backend/tooldefs/files.go)): embedded data-only `*/tools.json` and `*/card-*.json` assets consumed by `internal/daemon/toolview` ([defaults.go](../internal/daemon/toolview/defaults.go)).

## Adding a new backend

1. **Implement the adapter package.** Create `internal/daemon/backend/<kind>/` implementing `driver.Driver`, `driver.Binding`, `driver.Capabilities`, `driver.ExecutionPolicy`, and only the optional interfaces supported cleanly by your native protocol. Add compile-time interface assertions (`var _ driver.<Interface> = ...`) in `capabilities.go`, keep cold reads side-effect-free, and obey the `Receipt.State`, `Input.ConfirmSettings`, and `Close()` invariants.
2. **Register the factory file.** Add `internal/daemon/backend/<kind>.go` calling `register(Factory{...})` in `init()`. Set `Kind`, `Name`, optional `Detect` (do not set `Implicit: true`; only one factory can be implicit), `Check`, `Index`, `Projection`, `Storage` (matching only your concrete driver pointer), and `Tools` / `CustomNames`.
3. **Add embedded tool definitions.** Create `internal/daemon/backend/tooldefs/<kind>/tools.json` (required for [declarative tool views](tool-views.md) to accept `<kind>` as a target; set `{"qualifiedNames":true}` if tools use `server/tool` addressing) and optional `card-*.json` `@host` templates.
4. **Wire interactive questionnaires (optional).** If your backend exposes a native prompt protocol, map it onto `Form` in `internal/daemon/backend/questionnaire`; otherwise, pass a host handler to `OpenRequest.IssueMCP` (backed by daemon `writerMCP` in [mcp.go](../internal/daemon/mcp.go)) with `questionnaire.Inbox`, revoke the grant on launch failure, exit, and `Close()`, and honor `OpenRequest.DisabledTools` (plus any CLI exclusion flags).
5. **Verify configuration and diagnostics.** When reusing existing capabilities and `driver.ExecutionPolicy` semantics, adding a backend requires zero changes to neutral core daemon (`internal/daemon` outside `backend/`), TUI, or Web production files; confirm `mogud.json` `backends` (`"driver": "<kind>"`), CLI overrides (`--backend-bin`, `--backend-root`, `--backend-arg`), and `mogud doctor` work end-to-end.
6. **Add fixtures and run guards.** Add an isolated fake process fixture under `tests/` and unit/contract tests under `internal/daemon/backend/<kind>/`. Verify backend tests, architecture guards, and Web boundary tests all pass.

## Conformance testing

- **Adapter contract suite:** `drivertest.RunContract(t, fixture)` in [contract.go](../internal/daemon/driver/drivertest/contract.go) exercises five neutral scenarios against every adapter fixture — wired in [contract_test.go](../internal/daemon/backend/codex/contract_test.go), [contract_test.go](../internal/daemon/backend/agy/contract_test.go), and [driver_test.go](../internal/daemon/backend/pi/driver_test.go):
  - `cold-open-send-stop`: verifies `Driver.Namespace` is non-empty and matches `Key` / `Missing`; cold `ReadHistory` returns the seeded leaf, `Through`, and `Fingerprint`; `Open` with `Resume` preserves `{Key, Epoch}` and emits `IdentityReady` first; optional `driver.IdleChecker` / `driver.LiveHistoryReader` / `driver.LiveCatalog` succeed before sending; `Send`, `driver.WriteBarrier.SendWritten`, or `driver.RequestRunner.StartRequest` (closing `written`) resolves to `Accepted` with a valid `Disposition` or terminal `Outcome` (for `Started`, keyed backends must return a non-empty `TurnID` and unkeyed backends must implement `driver.IdleChecker`); `Stop` succeeds, and `Close()` ends `Events()` before returning (preserving attribution, strictly increasing `Seq`, and valid `TurnEnded.Outcome` values) and is idempotent on a second call.
  - `create-close`: fresh `Open` allocates a distinct non-empty `Key.ID` in the driver's `Namespace` and emits `IdentityReady` first; `Close()` is idempotent and ends `Events()` before returning; subsequent `Send` / `SendWritten` / `StartRequest` return an error with `NotWritten` / `RequestNotWritten` (still closing `written`), and `Stop` plus optional `ConfirmIdle` / `ReadLiveHistory` / `LiveModels` reject calls after close.
  - `missing-cold-session`: cold `ReadHistory` on a well-formed absent key returns `driver.ErrNotFound`.
  - `cold-reads`: `Discover` pagination finds the seeded session, `CWD`, and matching `Namespace`, `Models` returns `[]driver.RouteModel` with non-empty unique model IDs, `ReadHistory` validates fixed `Through`/`Fingerprint` bounds (returning `driver.ErrHistory` on stale fingerprints or a fingerprint without `Through`), and `ReadHistory`, `Discover`, and `Models` return `context.Canceled` on a canceled context.
  - `write-barrier`: when the fixture supplies the optional `Fixture.HoldAck` gate, `drivertest.VerifyWriteBarrier` holds the native ACK or request completion and proves `driver.WriteBarrier.SendWritten` or `driver.RequestRunner.StartRequest` closes `written` before waiting, `Stop` can run while blocked, and releasing resolves to `Accepted`.
- **Daemon wiring tests:** Use the programmable in-memory driver in [fake.go](../internal/daemon/driver/drivertest/fake.go) to test execution policies, delivery receipts, idle release, and handoffs without spawning real binaries.
- **Boundary and broader verification:** Run `internal/archtest` alongside the Web boundary test whenever adding or renaming a backend kind. See the [testing guide](testing.md) for isolated test environments and tiered verification commands.

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```
