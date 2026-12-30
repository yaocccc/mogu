# Backend integration guide

[Documentation](../README.en.md#documentation) · [Architecture](architecture.md) · [Testing](testing.md) · [简体中文](backends.zh-CN.md)

Just want to enable Pi, Codex, or Antigravity CLI? See [Choosing backends](configuration.md#choosing-backends). This guide covers developing and maintaining `mogud` backend adapters. Before changing dispatch, settlement, or idle release, read the [session model and delivery ledger](architecture.md#session-model-and-delivery-ledger).

| Goal | Section |
| --- | --- |
| Verify backend isolation and neutrality guards | [Peer backend model](#peer-backend-model) |
| Implement required interfaces and delivery/cleanup invariants | [Core interfaces](#core-interfaces) |
| Pick optional interfaces, storage roles, and `ExecutionPolicy` | [Optional capabilities](#optional-capabilities) |
| Register a `Factory`, auto-discovery, and tool switches | [Factory and discovery](#factory-and-discovery) |
| Compare Pi / Codex / Antigravity CLI and shared helpers | [Reference adapters (Pi, Codex, and Antigravity CLI)](#reference-adapters-pi-codex-and-antigravity-cli) |
| Follow the end-to-end checklist and run contract tests | [Adding a new backend](#adding-a-new-backend) · [Conformance testing](#conformance-testing) |

## Peer backend model

- **Equal peers under one tree.** Every production adapter (`pi`, `codex`, `agy`, and future backends) implements the same neutral contracts under `internal/daemon/backend/`. Fake drivers ([fake.go](../internal/daemon/driver/drivertest/fake.go), [fake_rpc.py](../tests/fake_rpc.py), [fake_codex_app_server.py](../tests/fake_codex_app_server.py), [fake_agy_acp.py](../tests/fake_agy_acp.py), [fake_daemon_blank.py](../tests/fake_daemon_blank.py)) are test-only and never registered in production.
- **No backend-name branching outside adapters.** Daemon core (`internal/daemon` outside `backend/`), the TUI, and Web branch only on `driver.Capabilities`, `Factory.Projection`, `Factory.Storage`, and optional interfaces — never on backend kind strings or model provider names.
- **Automated boundary guards.** Enforced by [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go), [backend_test.go](../internal/archtest/backend_test.go), and [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) (full rules in [Module boundaries](architecture.md#module-boundaries)).

## Core interfaces

Every adapter must implement two interfaces from [driver.go](../internal/daemon/driver/driver.go):

- **`driver.Driver`**: embeds `driver.HistoryReader` (`ReadHistory`) and adds `Namespace` (stable non-empty native storage scope), `Models` (cold `[]driver.RouteModel`), `Discover`, and `Open`.
- **`driver.Binding`**: owns one live writer generation and exposes `Source()` (`{Key, Epoch}` with `driver.NativeKey` and monotonic epoch), `Send(ctx, Input) (Receipt, error)`, `Stop(ctx)`, `Events() <-chan Event`, and `Close()`.

Every implementation must uphold six invariants:

1. **Cold reads never acquire writers.** `ReadHistory`, `Discover`, and `Models` are strictly read-only and must never start/resume writers, mutate native storage, or depend on a live binding.
2. **Accurate delivery evidence (`Receipt.State`, `Disposition`, `TurnID`).**
   - `Send` must distinguish `Accepted` / `Rejected` / `NotWritten` / `Unknown` plus `Disposition` `Started` / `Handled`.
   - On `Accepted` + `Started`, keyed backends (default `ExecutionPolicy{UnkeyedTurns: false}`) must return a non-empty `Receipt.TurnID` (passing `driver.ValidReceiptToken`: ≤ 1024 ASCII bytes of letters, digits, or `_:-./+@=`) matching `TurnEnded.TurnID`; only unkeyed backends declaring `UnkeyedTurns: true` and implementing `driver.IdleChecker` may omit `TurnID`. Missing or unrecordable correlation evidence is downgraded fail-closed to `Unknown` (`driver.ErrDeliveryUnknown`).
   - An unexpected queued prompt ACK means `Unknown` — never resend or match by text, and preserve existing ledger fences. Timeouts, cancellations, and transport errors never prove non-delivery: return `Unknown` (wrapping `driver.ErrDeliveryUnknown`), never `NotWritten` and never auto-replay. `Open` may return `driver.ErrCreateNotWritten` only with positive proof that no native creation was attempted.
3. **Verify settings without silent downgrade.** Verify model, provider, thinking, speed, and image capability before writing a prompt (calling `Input.ConfirmSettings` once verified); reject mismatches before writing with `NotWritten`. Pi persists a `-1` fence before native setters and certifies settings only after checked readback for the exact `driver.NativeKey`; on resume, re-verify native identity and settings drift rather than trusting client preferences.
4. **Idempotent `Close()` and cleanup fencing.** `Close()` must be safe to call repeatedly, unblock pending calls, and close `Events()`. If cleanup fails or exit cannot be confirmed, the daemon holds `cleanupFenced` ([binding_close.go](../internal/daemon/binding_close.go)) and blocks new sends or replacement writers.
5. **Attributed typed events and structured terminal outcomes.** Every `driver.Event` carries fixed `Source` (`{Key, Epoch}`) and monotonic `Seq`. `driver.TurnEnded` reports its verdict via `Event.Outcome` (`driver.TurnCompleted`, `driver.TurnFailed`, `driver.TurnInterrupted`, or `driver.NoTurnEvidence` when evidence is insufficient); `Event.Text` is display/diagnostic only, and missing evidence leaves the ledger at `accepted` / `terminal_unknown` instead of fabricating completion. `DisplayUpdate` contains only projected native-attributed fields — never raw frames, unattributed echoes, additive token deltas, or filesystem image paths (validated inline data only). `Live` and `State` frames are display snapshots, never receipts.
6. **Live capability intersection.** `execution.Session.Actions(driver.Capabilities)` ([controller.go](../internal/daemon/execution/controller.go)) intersects the factory `driver.Capabilities` ceiling ([registry.go](../internal/daemon/driver/registry.go)) with the interfaces actually implemented by the live `driver.Binding`; omitting either side disables the action. See [Routed submissions](protocol.md#routed-submissions) for per-backend mid-run steering behavior and why targeting a specific turn is not generally guaranteed.

## Optional capabilities

Small orthogonal interfaces are checked on demand by the daemon or execution controller.

### Routing, models, and speed

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.LiveCatalog` | `LiveModels` | [driver.go](../internal/daemon/driver/driver.go) | Live model catalog on an owned binding without spawning a process. When implemented, live checks use `LiveModels` exclusively and never fall back silently to cold `Driver.Models`; when omitted, live checks use cold `Driver.Models`. |

### Execution and lifecycle

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.ExecutionPolicyProvider` | `ExecutionPolicy` | [execution.go](../internal/daemon/driver/execution.go) | Declares stable writer semantics (`UnkeyedTurns`, `WaitForAbort`, `LateTurnReceipt`, `EOF`, `FenceCleanupFailure`, `RetireUnwatched`). |
| `driver.WriteBarrier` | `SendWritten` | [driver.go](../internal/daemon/driver/driver.go) | Closes `written` once the native write finishes or is ruled out, ordering subsequent writes before ACK. |
| `driver.RequestRunner` | `StartRequest` | [request.go](../internal/daemon/driver/request.go) | For request-terminal protocols (such as ACP `session/prompt`), separates prompt submission from long-turn observation without equating stdin writes to acceptance; if `Done` can overtake events, set `RequestOutcome.AfterEventSeq` to the last emitted `driver.Event.Seq` (not native frame numbers). |
| `driver.IdleChecker` / `driver.BackgroundIdleChecker` | `ConfirmIdle`, `BackgroundIdle` | [execution.go](../internal/daemon/driver/execution.go) | Live-binding idle checks; `ConfirmRelease` requires both before releasing an idle writer and keeps the writer on uncertainty. |
| `driver.NextChecker` | `CheckNext` | [execution.go](../internal/daemon/driver/execution.go) | Read-only preflight before starting a new turn; rejects busy state without retrying. |
| `driver.TargetedStopper` | `StopOperation` | [execution.go](../internal/daemon/driver/execution.go) | Scopes `StopChecked` to the admitted operation or native turn ID; `driver.ErrBusy` maps to `execution.ErrStaleOperation`. |
| `driver.InitialLeafProvider` / `driver.InitialStateProvider` | `InitialLeaf`, `InitialState` | [execution.go](../internal/daemon/driver/execution.go) | Exposes initial native leaf and immutable display snapshot captured during `Open` without extra I/O. |
| `driver.DraftStore` | `InspectDraft`, `InspectDraftLeaf`, `DiscardEmptyDraft` | [driver.go](../internal/daemon/driver/driver.go) | Authenticates draft file identity/leaf and discards empty drafts (Pi). |

When to set `driver.ExecutionPolicy` (the zero value enables no special handling; duplicate `HistoryStable` filtering and failure reset on healthy open are built-in):

- **Unkeyed turns / spontaneous runs:** Set `UnkeyedTurns: true` if native events lack stable receipt keys. If independent runs can also start on the same writer, set `SpontaneousRuns: true` and implement `driver.TurnWatermarker` (like Pi): leave `Receipt.TurnID` empty, record the latest primary write that could have triggered a run in `TurnStarted.Event.AfterPrompt` at frame ingress (excludes pre-write runs only; never proves acceptance), and publish each lifecycle edge's `Seq` before offering an idle sample so the actor settles in order. A competing run invalidates the outcome, not the receipt; display IDs do not establish ownership.
- **Late turn receipts:** Set `LateTurnReceipt: true` if an interrupted `Send` can still return a native turn ID (like Codex).
- **Stream EOF & cleanup:** Pick `EOF` among `driver.RetainOnEOF` (default: fail and keep slot), `driver.ReleaseOnEOF` (Codex: fail and release unless already closing), or `driver.FencedReleaseOnEOF` (Pi, Antigravity CLI: fold `driver.BindingExited` into EOF and fence through cleanup); pair with `FenceCleanupFailure: true` when failed cleanup must keep the slot fenced.
- **Unwatched retirement:** Enable `RetireUnwatched` only when native writer semantics specifically require it.

### History, titles, and reconciliation

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.LiveHistoryReader` | `ReadLiveHistory` | [driver.go](../internal/daemon/driver/driver.go) | Reads current history directly from an owned live binding. |
| `driver.TitleReader` / `driver.CachedTitleReader` | `ReadTitles`, `CachedTitle` | [titles.go](../internal/daemon/driver/titles.go) | Read-only display titles for catalog pages (never persisted in the logical index). |
| `driver.TurnEvidenceReader` | `ReadTurnEvidence` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | Cold observation of a persisted turn receipt without starting a writer (`driver.ReceiptEvidence`, Codex). |
| `driver.IdleProver` / `driver.IdleProof` | `AcquireIdle` / `Check`, `Close` | [turn_evidence.go](../internal/daemon/driver/turn_evidence.go) | Storage-backed idle proof spanning observation and commit (`driver.BranchEvidence` / `driver.ReceiptEvidence`). |
| `projectedReader` | `ReadProjectedSpan` | [route_history.go](../internal/daemon/route_history.go) | Rich display projection (tool output, reasoning, images) beyond disclosure-safe `Record.Text`. |
| `incrementalDriver`, `metadataProbe`, `identifiedRoot` | `NewMetadataWalk`, `ProbeMetadata`, `DiscoveryFingerprint` | [scanner.go](../internal/daemon/catalog/scanner.go) | Single-pass catalog scan, absent-entry probe, and storage-root fingerprint revalidation (namespace comes from `Driver.Namespace`). |

> **Recovery limitation without native reconciliation:** Minimal backends that omit `Factory.Index.IdleEvidence` (`driver.ReceiptEvidence` / `driver.BranchEvidence`) and the matching `driver.IdleProver` / `driver.TurnEvidenceReader` cannot automatically lift a delivery fence on cold open or exit once an operation enters `unknown` or `accepted` / `terminal_unknown`. `operations.acknowledge` ends client waiting while retaining `operations.tail_fenced`, so operations like `session.handoff` may still return `reconciliation_required`. The old receipt alone does not block new submissions; never resend automatically.

### Session actions and dialogs

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.Responder` | `Answer` | [dialog.go](../internal/daemon/driver/dialog.go) | Delivers replies to approvals, prompts, and questionnaires; must validate adapter-owned `Dialog.ID`, scope, and expiry, deny unsupported requests at source, and return `driver.ErrAnswerNotWritten` only when definitely unwritten and still pending. |
| `driver.Forker` | `Fork` | [fork.go](../internal/daemon/driver/fork.go) | Forks from a user turn cursor on the driver and/or live binding; a live binding without `Forker` never falls back to cold `Fork`. |
| `driver.Compactor` | `CompactWritten` | [actions.go](../internal/daemon/driver/actions.go) | Native context compaction closing `written` at the write boundary. |
| `driver.CommandSource` | `Commands` | [actions.go](../internal/daemon/driver/actions.go) | Lists live session slash commands, including directory extensions. |

### Handoff, quota, and trust

| Interface | Methods | Location | Responsibility |
| --- | --- | --- | --- |
| `driver.PublicHistory` | `PublicRecord` | [driver.go](../internal/daemon/driver/driver.go), [native_handoff.go](../internal/daemon/native_handoff.go) | Filters branch-authenticated text for read-only `session.handoff` drafts. |
| `driver.AccountProvider` / `driver.UsageProvider` | `Accounts`, `UsageProviders`, `UsageFor` | [usage.go](../internal/daemon/driver/usage.go) | Read-only account and plan-quota snapshots; never open sessions, take writers, or refresh tokens. |
| `scopedDirectoryTrustDriver` | `DirectoryTrustScope` | [directory_trust.go](../internal/daemon/directory_trust.go) | Pointer-equality guarded approval trust opt-in (Codex, Antigravity CLI): top-level `trustAll`/`trustedDirectories` highest, then `backendTrust.<kind>`, plus in-memory `trustSession`. |

### Storage roles

Storage write authority is **assembly-gated** through `Factory.Storage` ([factory.go](../internal/daemon/backend/factory.go)), matching only the concrete driver pointer (e.g. `*pi.Driver`, `*codex.Driver`) so wrapper structs cannot inherit write authority via promoted methods:

- **`Storage.Files` -> `nativeFileStore`** ([logical_alias.go](../internal/daemon/logical_alias.go)): granted only via `fileStore` in [backends.go](../internal/daemon/backends.go), giving Pi single-file history and file mutation authority.
- **`Storage.Deletion` -> `nativeDeleter`** ([logical_delete.go](../internal/daemon/logical_delete.go)): granted only via `deletionStore` in [backends.go](../internal/daemon/backends.go), allowing Codex thread/descendant deletion and Antigravity CLI full-ID cleanup.

## Factory and discovery

- **Filename convention (critical):** Every linked backend **must** live in `internal/daemon/backend/<kind>.go` and call `register(Factory{...})` in `init()`. [factory_test.go](../internal/daemon/backend/factory_test.go), [backend_boundary_test.go](../internal/archtest/backend_boundary_test.go), and [backend-boundary.test.ts](../web/tests/backend-boundary.test.ts) scan `internal/daemon/backend/*.go` (excluding `factory.go`, `index.go`, `*_test.go`) to discover kinds automatically.
- **Factory contract ([factory.go](../internal/daemon/backend/factory.go)):** Declares `Kind`, `Name`, `Implicit`, `Detect`, `Capabilities`, `Projection`, `Index`, `Tools`, `CustomNames`, `ToolHook`, `Check`, and unexported `args`/`configure`/`storage`. `configure` takes `backend.Options` and returns `backend.Result`, doing only local path checks and in-memory construction without probing remotes or starting writers. `backend.IndexFormat()` ([index.go](../internal/daemon/backend/index.go)) aggregates every `Factory.Index` (`driver.IndexPolicy` with `LocatorPolicy`, `NativeMutation`, `MissingDeletion`, `IdleEvidence` in [index.go](../internal/daemon/driver/index.go)) into `driver.IndexFormat`.
- **Projection flags (`Factory.Projection`):** Describe offline read and event shape; never authorize opening, writing, or settling:
  - `RecordedContext`: verifies context usage against a complete native branch (Pi).
  - `EventualHistory`: cold metadata reader can lag the writer's stable cursor (Codex, Antigravity CLI).
  - `LiveContext`: context usage comes only from live token observations (Codex, Antigravity CLI).
  - `TurnProgress`: derives working progress from keyed events rather than native frames (Codex, Antigravity CLI).
  - `FirstCallKnown`: set only when accepting a turn establishes its first model call (Codex); never count tools or usage updates.
- **Auto-discovery and overrides ([backends.go](../internal/daemon/backends.go)):** When [mogud.json](configuration.md#mogudjson) omits `backends`, the single `Implicit: true` factory (`pi`) is enabled plus any optional factory whose `Detect()` returns `true` while `--auto-backends` is on (default), skipping candidates that fail configuration, have `Health != driver.Ready`, or collide on canonical `Root`. Any explicit `backends` array (even `[]`) disables auto-discovery. `--backend-bin ID=BIN`, `--backend-root ID=ABS_DIR`, and `--backend-arg ID=VALUE` override only already-enabled instances and never discover one. `Factory.Check` powers `mogud doctor` read-only. Neither implicit enablement nor discovery selects a draft model; clients fall back in catalog order.
- **Per-instance tool disabling ([backend_tools.go](../internal/daemon/backend_tools.go)):** `Factory.Tools` backs `backend.tools` and `backend.setToolDisabled`, persisted per `(instanceId, kind)` in `backend-tools.json`. With `Factory.CustomNames`, `Tools` are suggestions and any valid name is accepted. Optional `Factory.ToolHook` manages native hooks (each shared file is read once per settings response; unready hooks move editable values into `pending` while top-level fields stay read-only; readiness is rechecked before launching the writer and exclusions are passed only when ready; only explicitly confirmed `backend.setToolHook` writes native files, with destination/template/backup/conflict checks owned by the adapter). Saved exclusions are snapshotted into `OpenRequest.DisabledTools` before opening a writer.

## Reference adapters (Pi, Codex, and Antigravity CLI)

| Aspect | Pi ([pi.go](../internal/daemon/backend/pi.go), `backend/pi/`) | Codex ([codex.go](../internal/daemon/backend/codex.go), `backend/codex/`) | Antigravity CLI ([agy.go](../internal/daemon/backend/agy.go), `backend/agy/`) |
| --- | --- | --- | --- |
| Storage & index | Single-file JSONL; `Storage.Files: true`; `driver.BranchEvidence`; `Projection{RecordedContext: true}` | App Server stdio JSON-RPC; `Storage.Deletion: true`; `driver.ReceiptEvidence`; `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true, FirstCallKnown: true}` | `Storage.Deletion: true` via `agy conversations clean` only; read-only SQLite + protobuf and `brain/<id>/.user_uploaded/` raster sidecars (`backend/agy/store/`, `antigravity-cli` only); `Detect` requires `agy` and existing CLI dir; `Projection{EventualHistory: true, LiveContext: true, TurnProgress: true}` |
| Process model | One supervised RPC process per writer; cold reads parse JSONL directly | Dedicated writer subprocess per session; short-lived 30s metadata subprocesses ([driver.go](../internal/daemon/backend/codex/driver.go)) for cold reads | Dedicated `agy acp` subprocess + `driver.RequestRunner`; cold `Models` runs `agy models`, cold history reads SQLite |
| Process cleanup | Linux child subreaper (`/proc/self/exe`, `argv[0] = "mogud-pi-reaper"`, `PR_SET_CHILD_SUBREAPER`) with stdio direct to `mogud` ([supervisor_linux.go](../internal/daemon/backend/pi/runtime/supervisor_linux.go)) | `Setpgid: true` + `procutil` `waitid(WNOWAIT)` / group `SIGKILL` ([procutil.go](../internal/daemon/backend/procutil/procutil.go), [proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go), [observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)); `BackgroundIdle` checks `thread/loaded/list` ([binding.go](../internal/daemon/backend/codex/binding.go)) | `Setpgid: true` + `procutil` ([client.go](../internal/daemon/backend/agy/client.go), [binding.go](../internal/daemon/backend/agy/binding.go)), `EOF: driver.FencedReleaseOnEOF`, `FenceCleanupFailure: true`, best-effort `session/close` checkpoint, SQLite `not_fully_idle` `BackgroundIdle` check |
| Tool switches & approvals | `CustomNames: true`; allowlisted `StartupArgs` merging `--exclude-tools` / `-xt` with `OpenRequest.DisabledTools` ([args.go](../internal/daemon/backend/pi/args.go)) | 5 native switches (`shell_tool`, `request_user_input`, `update_plan`, `view_image`, `web_search` in [capabilities.go](../internal/daemon/backend/codex/capabilities.go)); built-in `@host` collab card ([card-collab.json](../internal/daemon/backend/tooldefs/codex/card-collab.json)) | `CustomNames: true`; [optional tool hook](configuration.md#antigravity-cli-tool-switches) reads exact names from `MOGU_AGY_DISABLED_TOOLS`; allowlisted `StartupArgs` (`--disable-telemetry`, `--sandbox`, [args.go](../internal/daemon/backend/agy/args.go)); one-time dialogs only (`allow_once`/`reject_once`, strict `sessionId` and pre-filter `optionId` uniqueness, `CanApproveOnce: true` only for one unambiguous `allow_once` + `toolCallId` in an active turn, `DirectoryTrustScope` opt-in for tiered and session trust) |
| Questionnaires (`ask_question`) | Ephemeral `--extension` + `0600` `connection.json` to loopback MCP; temp dir deleted on exit ([mcp.go](../internal/daemon/backend/pi/mcp.go)) | Native `item/tool/requestUserInput` ([questions.go](../internal/daemon/backend/codex/questions.go)) + ephemeral `"mogu_<rand>"` stdio MCP config and approval fence ([mcp.go](../internal/daemon/backend/codex/mcp.go)); see [Backend questionnaire integration](architecture.md#backend-questionnaire-integration) | Native ACP `elicitation/create` (`mode: "form"`, keeps `mcpServers: []`, never calls `OpenRequest.IssueMCP`, [elicitation.go](../internal/daemon/backend/agy/elicitation.go)) |

Reusable lessons and subtle edge cases:

- **Isolate descendant reaping per writer.** On Linux, Pi assigns a subreaper per writer rather than making `mogud` a subreaper. Codex and Antigravity CLI use `procutil` with `waitid(WNOWAIT)` to detect leader exit without blocking on stdout-inheriting children, sending `SIGKILL` to the process group before reaping the leader (descendants that left the group are not reached). Use `procutil.RunGroup` for short commands; `WaitDelay` bounds pipe draining, not descendant lifetime.
- **Keep credentials off argv, env, and persistent config.** Pi writes a temporary `0600` `connection.json`; Codex passes the Bearer token only in private stdio `thread/start`/`thread/resume` config, keeps `CanApproveOnce: false` on MCP elicitation dialogs, and omits `_meta` on replies; Antigravity CLI uses native ACP questionnaires without injecting MCP credentials; trust rules never auto-answer ordinary questionnaires on any backend.
- **Handle eventual readback without retrying `Send`.** With `Projection{EventualHistory: true}`, use `driver.AwaitReadback` ([readback.go](../internal/daemon/driver/readback.go)) for read-only retries and never replay writes.
- **Antigravity CLI usage and cold titles.** In 1.6.4, `usage_update._meta.antigravity.turnUsage` and `session/prompt` `result.usage` report the same request totals: accept only snapshots with zero/absent `cachedWriteTokens` and `totalTokens = inputTokens + cachedReadTokens + outputTokens`, never double-count `thoughtTokens`, and keep `used`/`size` for context only (a second prompt has no atomic target-turn check). Startup lists read only the in-memory title cache; on a miss, a read-only background lookup verifies CLI identity and working directory, preferring native title -> first user input within the first 32 steps (≤ 64 KiB payload) -> native preview, yielding empty if identity is unverified or metadata exceeds 1 MiB, then emitting `sessions.changed` without opening writers or persisting titles.

### Shared adapter helpers

- **`internal/daemon/backend/activity`** ([reader.go](../internal/daemon/backend/activity/reader.go)): cancellable reader (`Cancellable`), bounded JSONL reader (`ReadLine`), inode-checked regular-file visitor (`VisitRegular`).
- **`internal/daemon/backend/fsutil`** ([root.go](../internal/daemon/backend/fsutil/root.go), [json.go](../internal/daemon/backend/fsutil/json.go), [trust_unix.go](../internal/daemon/backend/fsutil/trust_unix.go)): `os.OpenRoot` symlink-free bounded reads (`ReadRootFile`), canonical digests (`CanonicalJSONDigest`, `DigestStrings`), Unix trusted-root/ownership checks (`ResolveTrustedPath`, `CheckTrustedRoot`, `CheckDirOwned`, `CheckRegularOwned`).
- **`internal/daemon/backend/procutil`** ([procutil.go](../internal/daemon/backend/procutil/procutil.go), [proc_unix.go](../internal/daemon/backend/procutil/proc_unix.go), [observe_linux.go](../internal/daemon/backend/procutil/observe_linux.go)): process-group setup/cleanup (`SetGroup`, `KillGroup`, [`RunGroup`](../internal/daemon/backend/procutil/run.go)) and leader-exit observation (`ObserveExit`).
- **`internal/daemon/backend/questionnaire`** ([form.go](../internal/daemon/backend/questionnaire/form.go), [questions.go](../internal/daemon/backend/questionnaire/questions.go)): backend-agnostic multi-step questionnaire state machine (`Form`) and writer-serialized MCP pump (`Inbox`).
- **`internal/daemon/backend/tooldefs`** ([files.go](../internal/daemon/backend/tooldefs/files.go)): embedded data-only `*/tools.json` and `*/card-*.json` assets loaded by `internal/daemon/toolview` ([defaults.go](../internal/daemon/toolview/defaults.go)).

## Adding a new backend

1. **Implement the adapter package.** Create `internal/daemon/backend/<kind>/` implementing `driver.Driver`, `driver.Binding`, `driver.Capabilities`, `driver.ExecutionPolicy`, and only the optional interfaces cleanly supported natively; add compile-time assertions (`var _ driver.<Interface> = ...`) in `capabilities.go` and preserve cold-read, `Receipt.State`, `Input.ConfirmSettings`, and `Close()` invariants.
2. **Register the factory file.** Add `internal/daemon/backend/<kind>.go` calling `register(Factory{...})` in `init()`, setting `Kind`, `Name`, optional `Detect` (never `Implicit: true`), `Check`, `Index`, `Projection`, `Storage` (matching only the concrete driver pointer), and `Tools`/`CustomNames`.
3. **Add embedded tool definitions.** Create `internal/daemon/backend/tooldefs/<kind>/tools.json` (required for [tool views](tool-views.md) to accept `<kind>`; set `{"qualifiedNames":true}` for `server/tool` addressing) and optional `card-*.json` `@host` templates.
4. **Wire questionnaires (optional).** Map native prompt protocols onto `questionnaire.Form`; otherwise hook `OpenRequest.IssueMCP` ([mcp.go](../internal/daemon/mcp.go)) and `questionnaire.Inbox` onto `writerMCP`, revoking grants on launch failure/exit/`Close()` and honoring `OpenRequest.DisabledTools`.
5. **Verify configuration and diagnostics.** Reusing existing capabilities and `ExecutionPolicy` requires zero changes to neutral daemon core, TUI, or Web production code; verify `"driver": "<kind>"` in `mogud.json`, `--backend-bin`/`--backend-root`/`--backend-arg`, and `mogud doctor`.
6. **Add fake fixtures and run guards.** Add an isolated fake process under `tests/`, wire `drivertest.RunContract` under `internal/daemon/backend/<kind>/`, and run the verification commands below.

## Conformance testing

- **Adapter contract suite:** `drivertest.RunContract(t, fixture)` ([contract.go](../internal/daemon/driver/drivertest/contract.go)) runs five neutral scenarios against every adapter fixture (see [codex/contract_test.go](../internal/daemon/backend/codex/contract_test.go), [agy/contract_test.go](../internal/daemon/backend/agy/contract_test.go), [pi/driver_test.go](../internal/daemon/backend/pi/driver_test.go)):
  - `cold-open-send-stop`: verifies `Driver.Namespace` matches keys; cold `ReadHistory` returns seeded leaf, `Through`, `Fingerprint`; `Resume` `Open` preserves `{Key, Epoch}` and emits `IdentityReady` first; optional `driver.IdleChecker` / `driver.LiveHistoryReader` / `driver.LiveCatalog` work before send; `Send` / `driver.WriteBarrier.SendWritten` / `driver.RequestRunner.StartRequest` (closing `written`) resolves to `Accepted` with valid `Disposition` or terminal `Outcome` (for `Started`, keyed backends return non-empty `TurnID`, unkeyed backends implement `driver.IdleChecker`); `Stop` succeeds and `Close()` closes `Events()` before returning (valid attribution, strictly increasing `Seq`, valid `TurnEnded.Outcome`) and is idempotent.
  - `create-close`: fresh `Open` allocates a non-empty `Key.ID` in `Namespace` and emits `IdentityReady` first; `Close()` is idempotent and closes `Events()`; post-close sends fail with `NotWritten` / `RequestNotWritten` (closing `written`), and `Stop` plus optional `ConfirmIdle` / `ReadLiveHistory` / `LiveModels` reject calls.
  - `missing-cold-session`: cold `ReadHistory` on a well-formed absent key returns `driver.ErrNotFound`.
  - `cold-reads`: `Discover` pages the seeded session, `CWD`, and matching `Namespace`; `Models` returns unique non-empty model IDs; `ReadHistory` validates `Through`/`Fingerprint` (`driver.ErrHistory` on stale fingerprint or missing `Through`); canceled contexts return `context.Canceled`.
  - `write-barrier`: with optional `Fixture.HoldAck`, `drivertest.VerifyWriteBarrier` proves `written` closes before blocking on ACK/completion, `Stop` runs while blocked, and release resolves to `Accepted`.
- **Daemon wiring tests:** Use the in-memory fake driver ([fake.go](../internal/daemon/driver/drivertest/fake.go)) to test execution policies, receipts, idle release, and handoffs without spawning binaries.
- **Verification commands:** Run after adding or renaming a kind (see [Testing guide](testing.md) for isolated environments and tiered checks):

```sh
make test PKG=./internal/daemon/backend/...
make test PKG=./internal/archtest
(cd web && npm test)
```
