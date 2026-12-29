# Mogu Architecture

[简体中文](architecture.zh-CN.md) · [Documentation](../README.md#documentation) · [Contributing](../CONTRIBUTING.md) · [Backends](backends.md) · [Protocol](protocol.md)

This document describes Mogu's runtime topology, enforced dependency boundaries, session and delivery invariants, local MCP service, and plugin/tool-view split. It captures architectural contracts and subtle failure modes rather than repeating implementation code.

## System topology

`mogud` runs as a single long-lived process per state directory, enforced by `daemon.lock`. Operators or systemd start `mogud` explicitly; clients never spawn or manage the daemon process.

```text
+--------------------+   +--------------------+   +--------------------+
|  mogu (Go TUI)     |   |  web/ (Vue 3 SPA)  |   |  3rd-party client  |
+---------+----------+   +---------+----------+   +---------+----------+
          | Unix socket (0600)     | TCP /ws (Noise NNpsk0) |
          | daemon.sock            | + /pair (device auth)  |
          | mogu.rpc.v14           | mogu.noise.v1,         |
          |                        | mogu.rpc.v14           |
          +------------------------+------------------------+
                                   v
+----------------------------------------------------------------------+
| mogud (single daemon per state directory via daemon.lock)            |
|  - Execution coordinator & delivery ledger (index.sqlite, WAL)       |
|  - Peer backend adapters: Pi RPC | Codex App Server | AGY ACP        |
|  - Lua 5.1 plugin host + Go declarative toolview evaluator           |
|  - Loopback MCP (127.0.0.1:0 /mcp): ask_question and subagent tools  |
+---------------+-------------------------+----------------------------+
                | native RPC / JSONL      | stdio / JSONL (Codex, AGY)
                v                         v
        +---------------+         +-------------------------------+
        | Pi processes  |         | Codex / Antigravity CLI procs |
        +---------------+         +-------------------------------+
```

- **Protocol-only clients.** `mogu` (Bubble Tea TUI), `web/` (Vue 3 SPA), and third-party clients interact with `mogud` exclusively over the public WebSocket JSON RPC v14 protocol (`internal/proto`). Clients never read daemon host files directly, spawn backends, or use private side channels.
- **Host security and process hygiene.** The state directory is `0700`; `daemon.json`, `token`, and `paired-devices.json` are `0600`, and credentials or auth hashes never enter logs or errors. On Linux, each Pi session writer runs under its own child subreaper launched via `/proc/self/exe` so detached tool descendants are reaped before writer handoff; sessionless probes run directly.
- **Peer backends.** Pi, native Codex App Server, and Antigravity CLI (`agy acp`) are first-class peers under `internal/daemon/backend`; Fake backends exist only for tests. Daemon core and clients inspect declared capabilities rather than branching on backend or model-provider identity.

### Transports and state ownership

| Transport | Endpoint & subprotocol | Authentication & invariants |
| --- | --- | --- |
| Local Unix socket | `daemon.sock` (`0600`), `mogu.rpc.v14` | Master token for local TUI; no pairing required. |
| Remote / browser TCP | `/ws` (`mogu.noise.v1`, `mogu.rpc.v14`) | Noise `NNpsk0` encryption with paired device credentials (`AuthVersion = 2`, provisioned via `/pair`). Never falls back to plaintext; clients never delete credentials on an unauthenticated `4401` close. See [Transport encryption](protocol.md#transport-encryption). |

| Owner | State and responsibilities |
| --- | --- |
| `mogud` | Native agent processes, registered projects, SQLite session catalog (`sessions/index.sqlite`), operation receipts and tail fences, Lua plugins and plugin state, backend tool disables, plan quota toggles, and shared history snapshots. |
| Clients (`mogu`, `web/`) | Open tabs, unsent drafts, scroll and fold positions, themes, model/thinking/speed preferences, active view caches, and local layout for the Sidebar and Inspector. |

## Module boundaries

Dependency direction and backend neutrality are verified automatically by `internal/archtest/` ([`deps_test.go`](../internal/archtest/deps_test.go), [`backend_test.go`](../internal/archtest/backend_test.go), [`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go)) and [`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts).

| Layer / rule | Enforced contract |
| --- | --- |
| Shared contracts | `internal/view` has zero module dependencies. `internal/proto` imports only `internal/view`. `internal/secure/...` imports only `internal/proto` and `internal/view`. `internal/endpoint` imports only `internal/proto`, `internal/view`, and `internal/statefile`. |
| Utility leaves | `internal/filematch`, `internal/maputil`, `internal/statefile`, `internal/version`, `internal/require`, `internal/tui/threads`, `internal/daemon/handoff`, `internal/daemon/plugin/...`, `internal/daemon/mcp/...`, `internal/daemon/backend/activity`, `internal/daemon/backend/fsutil`, `internal/daemon/backend/procutil`, `internal/daemon/backend/tooldefs`, `internal/daemon/driver/contextdata`, and `examples/...` have zero module dependencies. Narrow allowlist exceptions: `internal/daemon/quota` -> `internal/statefile`; `internal/daemon/toolview` -> `internal/view`, `internal/daemon/backend/tooldefs`; `internal/daemon/backend/pi/native` -> `internal/daemon/driver/contextdata`; `internal/daemon/backend/stdiorpc` -> `internal/daemon/backend/procutil`. |
| Daemon / client isolation | `cmd/mogud` and `internal/daemon/...` never import `internal/client`, `internal/tui`, or Bubble Tea. `cmd/mogu`, `internal/tui/...`, and `internal/client` never import `internal/daemon`; `internal/client` also excludes `internal/tui` and Bubble Tea so non-Go clients can mirror it. |
| Single-home dependencies | Direct imports of `modernc.org/sqlite` are confined to `internal/daemon/catalog` and the read-only `internal/daemon/backend/agy/store` adapter package (which itself cannot depend on `catalog`, `execution`, `backend/pi`, `backend/codex`, or `plugin`; transitive closure limited to `internal/daemon/catalog/...`, `internal/daemon/backend/agy/...`, `internal/daemon/backend`, `internal/daemon`, and `cmd/mogud`; sibling backends, `driver`, `execution`, `handoff`, `plugin`, and clients remain forbidden). `gopher-lua` is confined to `internal/daemon/plugin/...`, and only `internal/daemon` may import `internal/daemon/plugin/...`. Direct imports of `github.com/modelcontextprotocol/go-sdk` are confined to `internal/daemon/mcp/...`. Test helpers (`internal/require`, `internal/secure/securetest`) are forbidden in production packages. |
| Neutral daemon core | `internal/daemon/driver`, `internal/daemon/execution`, and `internal/daemon/catalog` cannot import `backend` or `session` (even transitively), and an AST check forbids constructing raw `"type"` map wire envelopes in neutral packages. |
| Backend & provider isolation | Go files outside the backend tree cannot import `internal/daemon/backend/<subpkg>` except `tooldefs` and the specific test imports in `fixtureImports` in `backend_boundary_test.go`. Production Go outside the backend tree and all production Web sources must not hardcode backend kinds or model provider names. The guards derive kinds from registration filenames in `internal/daemon/backend/*.go`. |

How the guards work:

- `deps_test.go` walks transitive `go list -deps` closures across the entire module.
- `backend_test.go` and `backend_boundary_test.go` parse Go source ASTs directly (covering untracked files and non-matching build tags).
- `backend-boundary.test.ts` parses uncompiled Vue SFCs, HTML, SVG, CSS, JSON, and TypeScript/JavaScript ASTs across production Web sources.

Update `internal/archtest` whenever introducing a new package.

### Pre-1.0 evolution policy

Before 1.0, Mogu does not keep legacy storage formats, protocol compatibility fallbacks, or in-place migration code:

- Incompatible protocol changes bump `proto.Version` and reject mismatched connections at handshake; within a version, receivers ignore unknown fields and events.
- Three invariants are never broken across changes: reading native Pi, Codex, and Antigravity CLI history files, preserving the delivery ledger, and taking an atomic backup before any destructive catalog rebuild.

## Session model and delivery ledger

### Lifecycles: logical session, handle, and writer

Mogu separates three concepts that have different lifetimes:

- **Logical session (`logicalId`).** Persistent identity in the catalog representing a conversation lineage across restarts and reconnects. Each logical session holds at most one optional native reference (`catalog.NativeRef`, stored on the same `sessions` row and enforced by its `CHECK` and `UNIQUE(native_key)` constraints); an unpublished draft may temporarily have none, and multiple configured instance aliases never create multiple native sessions.
- **Handle (`session`).** Temporary client-facing binding that routes RPCs and event subscriptions; handles can outlive a writer and reattach on the next write. Runtime lookup indexes (`handles`, `byLogical`, and `files` managed in [`handle_registry.go`](../internal/daemon/handle_registry.go)) are kept separate from display projections (`live`, `listed`); unpublished private drafts stay out of `byLogical` and remain reachable only through `recoveryHandle` or `files` for recovery and conflict guards.
- **Native writer (`execution.Session`).** Live backend process attached with a monotonically increasing `bindingEpoch`. Within `mogud`, each native session permits at most one writer, and cold reads never start or revive a writer. Mogu assumes a single daemon per state directory and holds no cross-process session lock.

Execution and settlement are independent. A finished turn may still have a pending receipt, and a recorded receipt need not prove that the writer is idle. Run backend queries outside the session actor and discard stale results by checking the client generation and event sequence. Late receipts belong only to the original operation.

### Storage ownership and catalog

Native backends own conversation transcripts; `mogud` never writes transcript bodies into its own database or splices histories together.

- `sessions/index.sqlite` (schema v14, `application_id = 0x4d4f4755`, WAL mode, 1 writer connection plus up to 4 read-only connections) stores only session identities, metadata, operation receipts, and tail fences in three tables: `sessions` (logical session, its sole native binding and settings certificate), `operations` (delivery and creation ledger, including dispatch time, tail fence and active creation intent), and `meta` (digest key, list generation, and discovery root pins). Aliases are not persisted: any enabled instance of the same kind on the same native store can read a session, while writes still go to the recorded owner.
- The daemon rejects damaged indexes, mismatched application IDs and unsupported versions. For older indexes (v1–v13), it takes a consistent backup and checks integrity before creating an empty v14 index. It then rediscovers sessions from native history without migrating the old ledger. See [Backup and restore](configuration.md#backup-and-restore).

### Delivery ledger and crash recovery

A timeout or writer crash never proves that user input was not delivered:

- Before dispatching, `RegisterOperation` records an idempotency entry keyed by an HMAC-SHA256 `request_digest`.
- If the writer exits or times out after entering `send_attempting`, the receipt settles to `unknown` (or `accepted` paired with `terminal_unknown`).
- Releasing the tail fence requires either cold history reconciliation (`driver.BranchEvidence` for Pi, `driver.ReceiptEvidence` for Codex) or explicit user acknowledgement combined with native idle proof. `mogud` never auto-resends ambiguous prompts.

### Direct submission and native injection

`session.submit` is the only send action. The daemon has no waiting input queue, and `session.abort` never saves input for later dispatch.

- An idle session starts a turn with the requested `routeId`, optional `thinking` and optional `speed`. During a run, only native injection matching `activeRoute` and `activeThinking` is allowed, without speed or settings changes. Reject mismatches and non-injectable busy states before writing.
- Codex uses `turn/steer` with `expectedTurnId`. Pi uses `streamingBehavior: 'steer'`; its native `queued` acknowledgement means backend acceptance, not a Mogu queue. agy sends a second `session/prompt` in the same session, with an independent result for each RPC. There is no general guarantee of targeting a particular turn.
- Block new submissions while checking a stop request. Recheck the writer and target before stopping, and the attempt identity and stop state before writing. After `send_attempting`, a stop does not prove non-delivery.
- `pendingOperations` tracks receipts, not scheduling. On uncertain delivery, look up the original `operationId`; never resend automatically.
- Control operations (such as `session.compact`, cold `session.commands` opening, and `session.fork`) do not form waiting pipelines: manual compaction runs only on an existing live, idle, published writer (rejecting cold sessions and unpublished drafts as `unavailable` without starting a writer), a session allows at most one active compaction, and duplicate or incompatible concurrent control requests fail immediately with `busy` (except `session.fork`, which preserves its `unavailable` / `fork_changed` error contract so callers re-select the turn after compaction or writer opening).

### Cross-instance handoff

A logical session permanently belongs to one backend instance. `session.submit` cannot redirect it to another instance. `internal/daemon/handoff` and `internal/daemon/native_handoff.go` prepare a draft through read-only `session.handoff`:

- Preparing a handoff only reads a verified, consistent snapshot of the source history and returns a bounded, sanitized Markdown draft (default `32 KiB`, configured via `handoff.maxBytes`) to the client, which fills the New session draft (prompting before overwriting existing unsent input) for explicit user review and submission.
- `session.handoff` never starts a destination writer, sends a prompt, or mutates the source session. Credentials are redacted, and ambiguous messages are replaced with `[redacted]`. See [Handoff disclosure](protocol.md#handoff-disclosure).

### Idle writer release

Writer lifetime is completely decoupled from client subscriptions: unsubscribing never cancels an active turn, and holding a subscription never keeps an idle writer alive.

- Writers become eligible for release after a `2h` default idle timeout, or earlier under FIFO pressure eviction when more than `20` idle writers are open (respecting `minIdleDuration = 1h`).
- Release is fail-closed: before shutting down a writer, `mogud` re-verifies pending dialogs, unsettled receipts, and native idle state (`ConfirmIdle`, plus `BackgroundIdle` on Codex and Antigravity CLI). If native idle cannot be confirmed, the writer is retained.

## Local MCP server (ask_question)

All three native backends share the questionnaire state machine in `internal/daemon/backend/questionnaire/form.go`. The daemon's [local MCP server](../internal/daemon/mcp/service.go) provides `ask_question` and subagent tools to Pi and Codex through [per-writer grants](../internal/daemon/mcp.go).

### Transport and security

- **Lazy loopback lifecycle.** A single HTTP listener binds `127.0.0.1:0` serving `/mcp`. It starts on the first writer grant and shuts down as soon as the last grant is revoked.
- **Streamable HTTP MCP.** Built on `github.com/modelcontextprotocol/go-sdk/mcp`, supporting stateful `2025-06-18` and `2025-11-25` sessions as well as stateless `2026-07-28`.
- **Strict request validation.** Every request must carry a `Host` matching the bound listener address and no `Origin` header. Each writer grant gets a unique opaque session ID and a 32-byte random Bearer token checked via SHA-256 constant-time comparison.
- **Immediate cancellation.** In-flight tool calls cancel immediately if the HTTP connection drops or the writer grant is revoked when the writer exits or closes.

### Subagent ownership

Creation records the direct owner (`delegatedBy`) separately from fork ancestry (`parentLogicalId`). The daemon identifies the caller from the writer grant and checks role and target against durable ownership, not identity claims in tool arguments. Only one level is allowed, with no detachment. Dispatch and replies reuse sessions, routes and the delivery ledger, with no new public RPC or task queue. The ledger distinguishes parent dispatches from user input; a keyed digest matches summaries against native history without storing reply text in the index.

Regular `sessions.list` queries exclude direct children before pagination unless the catalog records the parent as permanently deleted. Archiving the parent or omitting it from a page does not qualify. Clients use `sessions.live` to show child activity on the parent row. The summary pages through published catalog entries and known dispatch outcomes by `delegatedBy`, without opening children or reading native history. Pending creations still count for ownership checks and deletion preflight. Permanently deleting a parent requires group confirmation and preflight under the [deletion protocol](protocol.md#renaming-deleting-and-hiding-sessions).

Filtering changes presentation, not delivery or native history. A private submission identifies a report; hiding it on replay also requires a verified native user cursor. For Pi, pair the prompt or acknowledged steering slot with a completed echo and a unique native timestamp in the verified history interval, including retries. Never infer ownership from text, row counts or position. The writer’s exact tool grant applies only to its own output. `meta` stores native identifiers per logical session, not message bodies. Cold reads look up only projected IDs.

Stop omits identified reports from recovered input, and handoff skips them in the draft. A fork carries a marker only for a verified copy of that native user entry. Missing or conflicting evidence leaves the original visible.

[Subagent settings](protocol.md#subagent-settings) manage only `delegates`. After a successful file write the daemon publishes a new snapshot. Each writer captures one snapshot at startup for both the `create_subagent` schema and subsequent calls. Editing or deleting a profile cannot redirect an existing writer’s dispatch.

### Question contract and pump

The shared `questionnaire.Form` handles answers, navigation, validation and confirmation. The MCP tool [`ask_question`](../internal/daemon/mcp/question.go) opens a form through the [`Inbox`](../internal/daemon/backend/questionnaire/questions.go). Native backends can supply option descriptions, restrict free text or allow skipping a question. Those [questionnaire snapshot](protocol.md#5-answer-dialogs) fields are not MCP tool inputs.

| Aspect | Contract |
| --- | --- |
| MCP questions | `questions` contains 1–16 entries. Each accepts only the required `question` (≤ 4 KiB) and optional `label` (≤ 128 B), `options` (1–16 entries, ≤ 1 KiB each) and `multiSelect`. Options are suggestions; free text is always allowed. Each answer is a string, or an array of 1–64 strings for multi-select. |
| MCP size & concurrency | Each cleaned answer is ≤ 8 KiB. The full input is ≤ 16 KiB and the full cleaned response ≤ 64 KiB, measured in UTF-8 bytes of normalized compact JSON. The same session rejects concurrent `ask_question` calls. |
| Timeout & progress | MCP questionnaires have no built-in human answer timeout and emit `notifications/progress` every 20s whenever the caller supplies a `progressToken`; native Codex requests preserve the 5-minute TTL and `serverRequest/resolved` withdrawal. |
| Confirmation & privacy | Single-question forms submit directly on answer (re-prompting inline with `problem` on validation failure); multi-question forms end with an internal `"Review answers"` confirmation step; questionnaire answers are never sent to notification plugins, and session trust, directory trust, and `trustAll` never auto-answer ordinary questionnaires. |

### Backend questionnaire integration

- **Pi** (`internal/daemon/backend/pi/mcp.go`, `internal/daemon/backend/pi/mcp.mjs`):
  - Injects an ephemeral `mogu.js` extension and a `0600` `connection.json` via `--extension` (filters tools individually, e.g. `mcp__mogu__ask_question`; skipped if no tools remain or `--no-mcp` is set).
  - Registers a hidden server `"mogu"` exposing allowed tools directly. Calling `ask_question` opens the questionnaire through `questionnaire.Inbox` and `questionnaire.Form` without an extra approval prompt.
- **Codex** (`internal/daemon/backend/codex/questions.go`, `internal/daemon/backend/codex/dialogs.go`, `internal/daemon/backend/codex/mcp.go`, `internal/daemon/backend/codex/mcp_approval.go`):
  - **Native questionnaires:** Whenever `request_user_input` is not disabled in Backend Tools for that instance, enables `features.default_mode_request_user_input = true` via writer-level `config` on `thread/start` and `thread/resume`, translates native `item/tool/requestUserInput` (1–16 questions, blocking or non-blocking, option descriptions and free text; strictly rejecting `isSecret: true`) into the shared `questionnaire.Form`, and maps answers back by original question ID into the native `answers` payload.
  - **Local MCP injection:** Retains per-writer injection of an ephemeral random server name `"mogu_<rand>"` via `config.mcp_servers` (`tool_timeout_sec: 86400`), correlates `_meta` (`threadId`, `turn_id`, `callId`) and deep-matched arguments against the active `mcpCall`, and translates `mcpServer/elicitation/request` into a one-time 5-minute confirmation dialog (`CanApproveOnce: false` so approval trust never auto-approves it, omitting `_meta` so Codex never persists permanent approval).
- **Antigravity CLI** (`internal/daemon/backend/agy/elicitation.go`):
  - Keeps `mcpServers: []` and never calls `OpenRequest.IssueMCP`. See the [MCP acceptance criteria](testing.md#open-issues-and-acceptance-criteria).
  - Advertises `clientCapabilities.elicitation.form: {}` (no `url`) during ACP `initialize`, translates native `elicitation/create` (`mode: "form"`, supporting single-select, multi-select, text, boolean, optional fields, and defaults) via the shared `questionnaire.Form`, and encodes typed `accept` / `decline` / `cancel` replies; unsupported URL mode, password fields, or complex nested schemas return `-32602`.

## Plugins, tool views, and Worker

Extensibility keeps evaluation deterministic and bounded inside `mogud` while keeping TUI and Web purely declarative. See [Plugins](plugins.md), [Tool views](tool-views.md), and [Notifications](notifications.md).

- **Sandboxed Lua host.** Plugins run on Lua 5.1 (`gopher-lua`) inside `mogud` with explicit opt-in in `mogud.json`, a restricted standard library, a 100ms per-operation CPU budget, and strict `0600` ownership on config and state files. Plugins return semantic content blocks (Inspector/command pages, sidebar entries, summaries); clients own layout, focus, and keyboard navigation.
- **Compiled declarative tool views.** `internal/daemon/toolview` compiles tool-view declarations once at `onLoad` into static match and projection rules, then evaluates them purely in Go for both live turns and cold history reads — never executing Lua during read or render. Provider selection precedes condition matching (an enabled plugin declaring the same backend and tool overrides any built-in `@host` card even when its condition misses), and clients can always inspect raw tool arguments and output independently.
- **Worker split.** Native Codex collaboration uses the sole built-in `@host` template ([`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)). Pi Worker has no built-in view; enabling the opt-in declarative plugin [`examples/plugins/worker.lua`](../examples/plugins/worker.lua) adds batch cards, on-demand task inspector pages, and usage projection.
