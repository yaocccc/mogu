# Mogu Architecture

[Documentation](../README.en.md#documentation) · [Backends](backends.md) · [Protocol](protocol.md) · [简体中文](architecture.zh-CN.md)

The service (`mogud`) manages backend processes, sessions, and delivery. The terminal and Web clients use the [public protocol](protocol.md) to act on sessions and maintain their own interface state. Use this table to find the constraints and code for your change.

| Looking for | Section | Code entry points |
| --- | --- | --- |
| Process topology, transports, and client boundaries | [System topology](#system-topology) | `cmd/mogud/`, `cmd/mogu/`, `web/` |
| Package dependency direction, single-home deps, backend isolation | [Module boundaries](#module-boundaries) | `internal/archtest/`, [`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts) |
| Session lifecycles, catalog, delivery ledger, handoff, idle release | [Session model and delivery ledger](#session-model-and-delivery-ledger) | `internal/daemon/` (`catalog/`, `execution/`, `handoff/`) |
| Local MCP, subagent ownership, per-backend questionnaires | [Local MCP server (ask_question)](#local-mcp-server-ask_question) | `internal/daemon/mcp/`, `internal/daemon/backend/questionnaire/` |
| Lua plugin host, declarative tool views, Worker split | [Plugins, tool views, and Worker](#plugins-tool-views-and-worker) | `internal/daemon/plugin/`, `internal/daemon/toolview/` |

## System topology

Each state directory runs a single `mogud` daemon started explicitly by an operator or systemd and guarded by `daemon.lock`; clients never spawn or manage the daemon.

```text
+--------------------+   +--------------------+   +--------------------+
|  mogu (Go TUI)     |   |  web/ (Web SPA)    |   |  3rd-party client  |
+---------+----------+   +---------+----------+   +---------+----------+
          | Unix socket (0600)     | TCP /ws (Noise NNpsk0) |
          | daemon.sock            | + /pair (device auth)  |
          | mogu.rpc.v16           | mogu.noise.v1,         |
          |                        | mogu.rpc.v16           |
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

- **Protocol-only clients.** The terminal client (`mogu`, TUI), Web (`web/`), and third-party clients talk to `mogud` exclusively over the public WebSocket JSON RPC v16 protocol (`internal/proto`). Clients never read daemon host files, spawn backends, or use private channels.
- **Host security and process hygiene.** State directory is `0700`; `daemon.json`, `token`, and `paired-devices.json` are `0600`; credentials and auth hashes never enter logs or errors. On Linux, each Pi writer runs under its own child subreaper launched via `/proc/self/exe` so detached tool descendants are reaped before writer handoff; sessionless probes run directly.
- **Peer backends.** Pi, native Codex App Server, and Antigravity CLI (`agy acp`) are equal peers under `internal/daemon/backend`; Fake backends are test-only. Daemon core and clients branch on declared capabilities, never on backend or model-provider identity.

### Transports and state ownership

| Transport | Endpoint & subprotocol | Auth & invariants |
| --- | --- | --- |
| Local Unix socket | `daemon.sock` (`0600`), `mogu.rpc.v16` | Local TUI authenticates with the master token; no pairing required. |
| Remote / browser TCP | `/ws` (`mogu.noise.v1`, `mogu.rpc.v16`) | Noise `NNpsk0` + paired device credentials (`AuthVersion = 3`, via `/pair`). No plaintext fallback; never delete credentials on an unauthenticated `4401` close. See [Transport encryption](protocol.md#transport-encryption). |

| Owner | State and responsibilities |
| --- | --- |
| `mogud` | Native agent processes, registered projects, SQLite catalog (`sessions/index.sqlite`), operation receipts and tail fences, Lua plugins and state, backend tool disables, plan quota toggles, shared history snapshots. |
| Clients (`mogu`, `web/`) | Open tabs, drafts, scroll and fold positions, themes, model/thinking/speed preferences, active view caches, and Sidebar/Inspector layout. |

## Module boundaries

Dependency direction and backend neutrality are enforced automatically by `internal/archtest/` ([`deps_test.go`](../internal/archtest/deps_test.go), [`backend_test.go`](../internal/archtest/backend_test.go), [`backend_boundary_test.go`](../internal/archtest/backend_boundary_test.go)) and [`web/tests/backend-boundary.test.ts`](../web/tests/backend-boundary.test.ts): checking full-module `go list -deps` transitive closures, Go source ASTs (including untracked files and non-matching build tags), and all uncompiled production Web assets and TS/JS ASTs. Update `internal/archtest` whenever adding a package.

| Layer / rule | Enforced contract |
| --- | --- |
| Shared contracts | `internal/view` has zero module dependencies; `internal/proto` imports only `internal/view`; `internal/secure/...` imports only `internal/proto` and `internal/view`; `internal/endpoint` imports only `internal/proto`, `internal/view`, and `internal/statefile`. |
| Utility leaves | `internal/filematch`, `internal/maputil`, `internal/statefile`, `internal/version`, `internal/require`, `internal/tui/threads`, `internal/daemon/handoff`, `internal/daemon/plugin/...`, `internal/daemon/mcp/...`, `internal/daemon/backend/activity`, `internal/daemon/backend/fsutil`, `internal/daemon/backend/procutil`, `internal/daemon/backend/tooldefs`, `internal/daemon/driver/contextdata`, and `examples/...` have zero module dependencies. Allowlist exceptions: `internal/daemon/quota` -> `internal/statefile`; `internal/daemon/toolview` -> `internal/view`, `internal/daemon/backend/tooldefs`; `internal/daemon/backend/pi/native` -> `internal/daemon/driver/contextdata`; `internal/daemon/backend/stdiorpc` -> `internal/daemon/backend/procutil`. |
| Daemon / client isolation | `cmd/mogud` and `internal/daemon/...` never import `internal/client`, `internal/tui`, or Bubble Tea; `cmd/mogu`, `internal/tui/...`, and `internal/client` never import `internal/daemon`; `internal/client` also excludes `internal/tui` and Bubble Tea so non-Go clients can mirror it. |
| Single-home dependencies | Direct imports of `modernc.org/sqlite` are limited to `internal/daemon/catalog` and the read-only `internal/daemon/backend/agy/store` (which itself cannot depend on `catalog`, `execution`, `backend/pi`, `backend/codex`, or `plugin`; transitive closure limited to `internal/daemon/catalog/...`, `internal/daemon/backend/agy/...`, `internal/daemon/backend`, `internal/daemon`, and `cmd/mogud`). `gopher-lua` is limited to `internal/daemon/plugin/...`, and only `internal/daemon` may bridge it. Direct imports of `github.com/modelcontextprotocol/go-sdk` are limited to `internal/daemon/mcp/...`. Production packages cannot import `internal/require` or `internal/secure/securetest`. |
| Neutral daemon core | `internal/daemon/driver`, `internal/daemon/execution`, and `internal/daemon/catalog` cannot import `backend` or `session` (even transitively); an AST check forbids raw `"type"` map wire envelopes in neutral packages. |
| Backend & provider isolation | Go files outside the backend tree cannot import `internal/daemon/backend/<subpkg>` (except `tooldefs` and `fixtureImports` test allowlists in `backend_boundary_test.go`). Production Go outside the backend tree and all production Web sources must not hardcode backend kinds or model provider names (kinds are derived from `internal/daemon/backend/*.go` filenames). |

### Pre-1.0 evolution policy

- No legacy storage formats, protocol fallbacks, or in-place migration code are kept; incompatible protocol changes bump `proto.Version` and reject mismatches at handshake, while receivers ignore unknown fields and events within a version.
- Three invariants never break: reading native Pi, Codex, and Antigravity CLI histories; preserving the delivery ledger; taking a consistent atomic backup before any destructive catalog rebuild.

## Session model and delivery ledger

### Lifecycles: logical session, handle, and writer

- **Logical session (`logicalId`).** Persistent identity in the catalog across restarts and reconnects. Each `sessions` row binds at most one optional native reference (`catalog.NativeRef`, enforced by `CHECK` and `UNIQUE(native_key)`); unpublished drafts may lack one, and multiple instance aliases never create multiple native sessions.
- **Handle (`session`).** Temporary client-facing RPC/subscription binding that can outlive a writer and reattach on the next write. Runtime lookup indexes (`handles`, `byLogical`, `files` in [`handle_registry.go`](../internal/daemon/handle_registry.go)) stay separate from display projections (`live`, `listed`); unpublished private drafts stay out of `byLogical` and remain reachable only via `recoveryHandle` or `files` for recovery and conflict guards.
- **Native writer (`execution.Session`).** Live backend process with a monotonically increasing `bindingEpoch`. At most one writer per native session inside a single daemon; cold reads never start or revive a writer, and no cross-process session lock is held.

Execution and settlement are independent: a finished turn need not have a written receipt, and a written receipt does not prove writer idleness. Backend queries run outside the session actor and discard stale results by checking client generation and event sequence; late receipts belong only to the original operation.

### Storage ownership and catalog

Native backends own transcripts; `mogud` never stores transcript bodies or splices histories together:

- `sessions/index.sqlite` (schema v14, `application_id = 0x4d4f4755`, WAL, 1 writer + up to 4 read-only connections) holds three tables: `sessions` (logical identity, sole native binding, settings certificate), `operations` (delivery/creation ledger, dispatch time, tail fence, active creation intent), and `meta` (digest key, list generation, discovery root pins). Aliases are not persisted: any enabled instance of the same kind on the same native store can cold-read, while writes go only to the recorded owner.
- Damaged indexes, mismatched application IDs, and unsupported versions are rejected. Older v1–v13 indexes are backed up consistently and integrity-checked before rebuilding an empty v14 index, then sessions are rediscovered from native history without migrating old ledgers. See [Backup and restore](configuration.md#backup-and-restore).

### Delivery ledger and crash recovery

A timeout or writer crash never proves user input was not delivered:

- Before dispatch, `RegisterOperation` records an idempotency entry keyed by an HMAC-SHA256 `request_digest`.
- If the writer exits or times out after entering `send_attempting`, the receipt settles to `unknown` (or `accepted` with `terminal_unknown`); `mogud` never auto-resends.
- Lifting a tail fence requires cold history reconciliation (`driver.BranchEvidence` for Pi, `driver.ReceiptEvidence` for Codex) or explicit user acknowledgement paired with native idle proof.

### Direct submission and native injection

`session.submit` is the sole send entry point; the daemon keeps no waiting queue, and `session.abort` never stages input for later:

- Idle sessions start a turn with the requested `routeId`, optional `thinking`, and optional `speed`; active runs allow only native injection matching `activeRoute` and `activeThinking` (no `speed`, no settings change), rejecting mismatches before writing. See [Routed submissions](protocol.md#routed-submissions) for per-backend steering behavior and why targeting a specific turn is not generally guaranteed.
- New submissions are blocked during stop checks; the daemon rechecks writer and target before stopping, and attempt identity and stop state before writing. After `send_attempting`, a stop never proves non-delivery. `pendingOperations` tracks receipts only, never scheduling.
- Control operations (`session.compact`, cold `session.commands` opening, `session.fork`) do not queue: manual compaction runs immediately only on a live, idle, published writer (cold sessions and unpublished drafts fail with `unavailable` without starting a writer), at most one compaction may be active per session, and conflicting concurrent requests fail immediately with `busy` (except `session.fork`, which keeps `unavailable` / `fork_changed` so callers re-select the turn).

### Cross-instance handoff

A logical session permanently belongs to one instance; `session.submit` cannot redirect it. `internal/daemon/handoff` and `internal/daemon/native_handoff.go` use read-only `session.handoff` to read a verified, consistent source snapshot and produce a bounded (default `32 KiB`, configurable via `handoff.maxBytes`), redacted Markdown draft (replacing ambiguous messages with `[redacted]`) for the client's New session composer and explicit user submission. It never starts a target writer, sends a prompt, or mutates the source session. See [Handoff disclosure](protocol.md#handoff-disclosure).

### Idle writer release

Writer lifetime is decoupled from subscriptions: unsubscribing never cancels a run, and staying subscribed never keeps a writer alive.

- Writers become eligible after a `2h` default idle timeout, or earlier via FIFO eviction when more than `20` idle writers are open (respecting `minIdleDuration = 1h`).
- Fail-closed: before shutting down a writer, `mogud` rechecks pending dialogs, unsettled receipts, and native idle state (`ConfirmIdle`, plus `BackgroundIdle` on Codex and Antigravity CLI), retaining the writer whenever idle cannot be confirmed.

## Local MCP server (ask_question)

All three native backends share the questionnaire state machine in `internal/daemon/backend/questionnaire/form.go`; `mogud` serves `ask_question` and subagent tools to Pi and Codex via the [local MCP server](../internal/daemon/mcp/service.go) using [per-writer grants](../internal/daemon/mcp.go).

### Transport and security

- **On-demand loopback listener.** One HTTP listener binds `127.0.0.1:0` at `/mcp`, starts on the first writer grant, and shuts down when the last grant is revoked.
- **Streamable HTTP MCP.** Built on `github.com/modelcontextprotocol/go-sdk/mcp`, supporting stateful `2025-06-18` and `2025-11-25` plus stateless `2026-07-28`.
- **Validation and cancellation.** `Host` must exactly match the bound listener and `Origin` is forbidden. Each writer gets an opaque session ID and a 32-byte random Bearer token checked via constant-time SHA-256 comparison. Disconnects or writer exit/close revoke the grant and cancel in-flight calls immediately.

### Subagent ownership

- **Single-level ownership.** Creation stores direct ownership (`delegatedBy`) separately from fork ancestry (`parentLogicalId`). The daemon identifies callers from writer grants and verifies role and target against durable ownership rather than tool arguments; only one level is permitted, with no detachment. Dispatch and replies reuse sessions, routes, and the delivery ledger (no new public RPC or task queue); keyed digests match summaries against native history without persisting reply text in the index.
- **Listing, aggregation, and group deletion.** Ordinary `sessions.list` queries exclude direct children before pagination (except legacy records whose parent is permanently deleted; archiving or page omission does not qualify). Clients aggregate child activity on the parent row via `sessions.live`, paging published entries and known dispatch outcomes by `delegatedBy` without opening children or reading native history. Pending creations still count for ownership and deletion preflight; permanent parent deletion requires group preflight and confirmation under the [deletion protocol](protocol.md#renaming-deleting-and-hiding-sessions).
- **Replay filtering and evidence.** Filtering affects presentation only, never delivery or native history. Hiding internal reports on replay requires a verified native user cursor: Pi pairs the prompt or acknowledged steering slot with a completed echo and a unique native timestamp in the verified interval (including retries), never inferring from text, counts, or position; a writer's exact tool grant applies only to its own output; `meta` stores native identifiers per logical session without bodies, and cold reads query only projected IDs. Stop recovery and handoff drafts skip identified internal reports; forks propagate markers only to verified copied native user entries; missing or conflicting evidence leaves originals visible.
- **Configuration snapshot.** [Subagent settings](protocol.md#subagent-settings) manage only `delegates`. After a file write, the daemon publishes a new snapshot; each writer captures one at startup for both the `create_subagent` schema and subsequent calls, so later edits or deletions never redirect running writers.

### Question contract and pump

Shared `questionnaire.Form` handles answering, navigation, validation, and confirmation; the MCP tool [`ask_question`](../internal/daemon/mcp/question.go) opens a form via [`Inbox`](../internal/daemon/backend/questionnaire/questions.go). Native backends may add option descriptions, disallow free text, or allow skipping; those [questionnaire snapshot](protocol.md#5-answer-dialogs) fields are not MCP inputs.

| Aspect | Contract |
| --- | --- |
| MCP questions | `questions` holds 1–16 items; each accepts only required `question` (≤ 4 KiB) and optional `label` (≤ 128 B), `options` (1–16 entries, ≤ 1 KiB each), `multiSelect`. Options are suggestions and free text is always allowed; single-select returns a string, multi-select returns 1–64 strings. |
| Size & concurrency | Each cleaned answer ≤ 8 KiB; normalized compact JSON UTF-8 bytes: full input ≤ 16 KiB, cleaned response ≤ 64 KiB. Concurrent `ask_question` calls on the same session are rejected. |
| Timeout & keepalive | MCP questionnaires have no built-in answer timeout and emit `notifications/progress` every 20s when `progressToken` is supplied; native Codex requests retain the 5-minute timeout and `serverRequest/resolved` withdrawal. |
| Confirmation & privacy | Single-question forms submit directly (re-prompting inline with `problem` on validation failure); multi-question forms end with an internal `"Review answers"` step. Answers never go to notification plugins; session trust, directory trust, and `trustAll` never auto-answer ordinary questionnaires. |

### Backend questionnaire integration

| Backend | Code entry points | Channel and key constraints |
| --- | --- | --- |
| Pi | `internal/daemon/backend/pi/` (`mcp.go`, `mcp.mjs`) | Injects an ephemeral `mogu.js` extension and `0600` `connection.json` via `--extension` (filtered per tool, e.g. `mcp__mogu__ask_question`; skipped if none remain or `--no-mcp` is set). Registers hidden server `"mogu"` exposing granted tools directly; `ask_question` opens via `questionnaire.Inbox` + `questionnaire.Form` with no extra approval prompt. |
| Codex | `internal/daemon/backend/codex/` (`questions.go`, `dialogs.go`, `mcp.go`, `mcp_approval.go`) | **Native:** unless `request_user_input` is disabled, enables `features.default_mode_request_user_input = true` via writer-level `config` on `thread/start`/`thread/resume`, maps `item/tool/requestUserInput` (1–16 questions, rejects `isSecret: true`) onto `questionnaire.Form`, and encodes `answers` by original question ID.<br>**Local MCP:** injects ephemeral random server `"mogu_<rand>"` via `config.mcp_servers` (`tool_timeout_sec: 86400`), correlates `mcpCall` via `_meta` (`threadId`, `turn_id`, `callId`) and deep-matched arguments, and maps `mcpServer/elicitation/request` to a one-time 5-minute confirm dialog (`CanApproveOnce: false`; reply omits `_meta` so permanent approval is never persisted). |
| Antigravity CLI | `internal/daemon/backend/agy/elicitation.go` | Always sends `mcpServers: []` and never calls `OpenRequest.IssueMCP` (see [MCP acceptance criteria](testing.md#open-issues-and-acceptance-criteria)). ACP `initialize` advertises only `clientCapabilities.elicitation.form: {}` (no `url`), maps `elicitation/create` (`mode: "form"`, single/multi-select, text, boolean, optional/defaults) via `questionnaire.Form`, and returns typed `accept` / `decline` / `cancel`; URL mode, password fields, or complex nested schemas return `-32602`. |

## Plugins, tool views, and Worker

Bounded evaluation stays in `mogud` while TUI and Web remain purely declarative. For authoring and setup, see [Plugins](plugins.md), [Tool views](tool-views.md), and [Notifications](notifications.md).

- **Sandboxed Lua host.** Plugins run in `mogud`'s Lua 5.1 (`gopher-lua`) sandbox with explicit opt-in in `mogud.json`, a restricted standard library, a 100ms per-operation budget, and `0600` config/state files. Plugins emit semantic blocks (Inspector/command pages, sidebar cards, summaries); clients own layout, focus, and keyboard navigation.
- **Compiled declarative tool views.** `internal/daemon/toolview` compiles declarations once during `onLoad` into static match/projection rules and evaluates both live turns and cold history purely in Go, never calling Lua during read or render. Provider selection precedes condition matching (an enabled plugin declaring the same backend and tool overrides built-in `@host` cards even if its condition misses), and clients always keep raw argument/output inspection.
- **Worker split.** Native Codex collaboration uses the sole built-in `@host` template ([`card-collab.json`](../internal/daemon/backend/tooldefs/codex/card-collab.json)). Pi Worker has no built-in view; enabling [`examples/plugins/worker.lua`](../examples/plugins/worker.lua) adds batch cards, on-demand task inspector pages, and usage projection.
