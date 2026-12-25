# Antigravity CLI backend implementation and acceptance plan

[简体中文](agy-implementation.zh-CN.md) · [Design, evidence and capability matrix](agy-backend.md) · [Integration checklist](../backends.md#adding-a-new-backend) · [Verification strategy](../testing.md#verification-strategy)

> **Status (v1 implemented):** Phases P0–P3 are implemented and linked via `internal/daemon/backend/agy.go` (covering auto-discovery, read-only SQLite history, cold titles, and opt-in `PreToolUse` tool switches; see [Backends](../backends.md) and [Configuration](../configuration.md#choosing-backends)). Gate M (Mogu MCP `ask_question` injection) remains disabled and open native checks are tracked under [Open issues and acceptance criteria](../testing.md#open-issues-and-acceptance-criteria). The text below is preserved as the original pre-implementation plan and acceptance specification.

**Status: proposal, not authorization to implement.** The current deliverable is documentation only. The next step is to answer three questions: how to read history cold, how to select a model before creation, and how to prove that an input was accepted and its turn ended. Even a complete chat demonstration with a fake process cannot justify enabling the real driver. The phases below follow their dependencies; optional features need not all be finished first.

## Release boundaries

The first release should let users **explicitly configure** an independent instance alongside existing Pi and Codex instances. Both TUI and Web should support model selection, session creation, sequential text prompts, streaming updates and history, stopping, reconnecting, and reopening a cold session to continue writing. Both clients share one writer. After an exit, packet loss or unverifiable delivery, users can look up the original operation and see the uncertainty without triggering a second send. Native rejections and unsupported permission requests have explicit outcomes; nothing is silently approved.

| Gate | Required evidence | Current verdict and behavior if unmet |
| --- | --- | --- |
| A: Identity and cold reads | Within a known scope, read the branch, stable record IDs and content, verify prefixes and prove absence, all read-only. Results must agree when cold, while a writer is active and after restart, or explicitly report unavailability | **Blocked**. E3 replay requires resuming a writer. Do not fabricate history, activate a writer or reconstruct content from summaries without evidence |
| B: Routing | Obtain trustworthy, selectable models before creation; establish the actual model and requested thinking level before writing. Catalog failure creates no sessions | **Blocked**. E1 in-session configuration works but does not suffice for `models.preview`. Do not preload offline examples |
| C: Delivery and lifecycle | Establish attributable outcomes or conservative fences for ordinary turns, long tasks, interruptions, failures after execution and stream loss. Prove readiness for the next normal turn, safe reclamation and stable history. Never resend on restart | **Blocked**. E2 and E4 do not establish early acceptance, turn attribution or independent idle evidence. A wait timeout or synthetic ACK alone cannot authorize progress |
| D: Security and clients | No automatic authorization or credential injection. Client displays match actual capabilities. Both clients, isolation across three backends and regression checks pass | **Pending verification**. Until A–C pass, use fixtures only; do not register a production factory |
| M: Question service | No synthetic header values in native storage, WAL, forks, backups or logs. Isolated tests equivalent to the real service boundary pass | **Independently disabled**. The E6 counterexample stands. It does not block a release without injection, but local MCP questions must remain disabled |

Consider the base release only after A–D pass. M is not a prerequisite. Missing enhancements do not block the base release, but each must be disabled on the server, not just hidden by clients. Report unavailable native discovery explicitly rather than publishing an empty scan. If safe reconciliation after restart is unavailable, retain fences on unknown operations and tell users which sessions cannot continue. A release requiring automatic recovery needs separate proof. If the basic path frequently hits fences that cannot be resolved, calling it conservative does not make it acceptable.

## Implementation sequence and deliverables

### P0: Establish evidence and decide whether to proceed

1. Recheck E0–E6 in the design, the current CLI version, the [driver](../../internal/daemon/driver/driver.go), the [session state machine](session-state-machine.zh-CN.md) and architecture guards. Provide de-identified request sequences, expected states, sources, environments, known differences and failure examples. Exclude native files, user logs, tokens and personal paths. Use separate columns for official claims, handshake advertisements, offline observations, fixture assumptions and unverified items.
2. For A, first investigate a product-supported read-only export or reader that requires no writer process, imports or new files and handles active writes and version differences. Verify restarts, aliases of the same store, identical IDs in different stores, corruption, insufficient permissions and absence. One unchanged hash is insufficient. For B, verify the sources of the catalog, default route and options without `session/new`. If no source exists, record the gap rather than creating a hidden session first.
3. For C, record separate evidence for dispatch, write completion, the first attributable event, reverse requests, terminal state, stable history, readiness for another turn and safe reclamation. First look for reliable native receipts, deduplication keys or an independent idle query. For real-model behavior or side effects that cannot be proven offline, list the sanitized material maintainers must supply. Do not access real accounts to fill gaps.
4. Mark each gate passed, blocked or unverified, with specific counterexamples and minimum conditions for unblocking. Authorized P1 work may proceed independently. If any required semantics are missing, stop dependent production work. Do not mask the gap with a generic capability switch.

### P1: Isolated protocol prototype

- In a subsequent task explicitly authorizing implementation, start with package tests in `internal/daemon/backend/agy/` driven by `tests/fake_agy_acp.py` or an equivalent existing process fixture. Tests must specify the fake executable path and fail if it is missing, never falling back to a system command. Use controllable barriers rather than sleeps to induce reordering, stalls and interruptions. Label E-series reproductions separately from simulated future capabilities.
- Limit implementation to bounded frame I/O, bidirectional requests, negotiation, error classification and exit management. Reproduce a minimal failure before implementing. Follow existing backend patterns for process cleanup and testing without borrowing their protocol, native identity or delivery assumptions. Cover interleaved responses, duplicate IDs, unknown notifications, cancellation during reverse requests, short writes, oversized frames, non-JSON input, blocked stderr and early EOF.
- **Exit criteria:** At most one result per request; no hangs, lingering child processes or sensitive output. Explicitly reject unsupported reverse requests. No production registration, implicit probing, writes to user configuration or new public RPCs. If any of A–C remains unmet, stop here and list the blockers.

### P2: Implement the driver within the package as evidence permits

Connect the prototype to the contract only after A–C pass. The table suggests responsibilities, not a mandatory file per item. Follow repository patterns and implement interfaces only where supported by evidence.

| Location | Work and rationale |
| --- | --- |
| `backend/agy/driver.go`, `history.go` | Implement `Namespace`, `Models`, `Discover`, `ReadHistory` and `Open` for `driver.Driver`. Keep `NativeKey` and storage scope stable. Distinguish unavailability, authentication failure and proven absence. Separate cold reads from writers so paging history cannot start a process |
| `backend/agy/client.go`, `binding.go` | Implement `driver.Binding`, `WriteBarrier` and, as needed, `ExecutionPolicyProvider`. One session, one writer, one prompt in flight. Wait separately for the write barrier, native receipt, settlement and process release. Retain the fence if cleanup fails |
| `backend/agy/models.go` | Implement `Driver.Models` and optional `LiveCatalog` only with evidence. Freeze the route selection, apply the model before thinking and verify again. Test paths requiring `RequireVerifiedSettings` and `Input.ConfirmSettings`. Do not carry over old levels, quotas or capabilities after switching |
| `backend/agy/events.go`, `dialog.go` | Convert updates to attributable `driver.Event` values, distinguishing deltas, snapshots and replay. Validate tools, terminal states and reverse requests. Implement `Responder` only for reliably correlated interactions that can be represented without loss. Reject or cancel the rest |
| `backend/agy/contract_test.go` | Run the unchanged [drivertest.RunContract](../../internal/daemon/driver/drivertest/contract.go) against an independently seeded store. Add failure, concurrency, cancellation, readback and evidence-loss tests. Cover cold reads of seeded data, exact resume, acceptance and stop, independent creation, repeated close, no writes after close and proven absence |

On `Open`, negotiate first, then choose exactly one of creation and resumption based on `OpenRequest.Resume`. Once creation returns an identity, apply `InitialModel` and `InitialThinking` before publishing the writer. On settings failure, do not send a prompt or report a created session as never created. On resume, verify the native identity and refresh options; do not reuse confirmations from the previous generation. Declare `ExecutionPolicyProvider` on the driver. Gather evidence for `CheckNext`, `ConfirmIdle` and, where needed, `BackgroundIdle` on the binding.

**The only candidate change to shared internal interfaces** is the neutral extension in the design for cases where only a terminal request result exists. First provide a failing case showing why existing paths cannot work and a proposal for interface review. Specify the optional result type in `driver`, observer lifetime in `execution`, the submission return point in `route_send.go`, ledger write order in `route_receipt.go` and `route_settle.go`, request correlation in `interaction.go` and restart behavior. The proposal must be testable with a second neutral fake driver and preserve existing drivers’ default behavior. Without approval, stop at design. Add no ledger states, database migrations or new public protocol. Renaming interfaces cannot supply missing acceptance or idle evidence.

**Exit criteria:** Pass the contract and the driver-level cases in the fault matrix below, and document the authorization implications of every optional interface. Run ledger and multi-client integration cases in P3. Verify the driver within the package at this stage; do not register it early in `backend/agy.go`.

### P3: Integration, clients and release review

1. Cover D with fake drivers and processes in isolation. Once the foundational evidence and contract are confirmed, add `internal/daemon/backend/agy.go` and `internal/daemon/backend/tooldefs/agy/tools.json` in a separately reviewable change. Register only an explicit factory. Set neither `Implicit` nor `Detect`. Limit `Check`, the argument allowlist and `storage` to authorized local checks. Grant only verified permissions through `IndexPolicy`. Exclude unproven tools from `Tools` and leave `CustomNames` unset. An empty tool display declaration does not imply that tools can be disabled.
2. Verify `backends` in `mogud.json`, `--backend-bin`, `--backend-root`, `--backend-arg`, `mogud doctor` and cases involving missing executables, wrong versions, unauthenticated use and incompatible configuration. Explicitly reject overrides without a safe root mapping; do not change the real HOME. Factories sort by identifier, so a new entry may shift positions in `cmd/mogud/init.go`. Check `TestInitInteractive` and `TestFactoryFiles`. Preserve existing defaults and selectable combinations rather than special-casing names to fix numbering.
3. Prefer adding only generic end-to-end tests. Check empty intents, read-only behavior, instance switching and disconnects in `internal/tui/operations.go`, `owner_actions.go`, `web/src/features/composer/actions.ts` and `web/src/stores/sessions.ts`. Change shared presentation logic only if clients misuse existing capability fields. RPC v8 needs no change. Propose any newly discovered public semantics separately; do not implement them here.
4. First enablement requires version-specific acceptance evidence supplied by maintainers and obtained with permission. Cover at least real ordinary turns, long tasks, refusal to answer, cancellation, permission pauses, errors, reopening and history consistency. Automated tests use fixtures only. After acceptance, update bilingual integration, configuration, usage and limitations documentation, listing verified versions and unavailable capabilities. Recheck evidence after installing a new version, before use. Unchanged Pi and Codex configurations should produce unchanged behavior.

**Exit criteria:** Reviewable pass records for A–D. On any regression, first halt new creation and delivery. Do not forcibly kill writers in unknown states or delete native stores, indexes or delivery fences. If real sessions already exist, retain a version that can read their identities and ledgers. Removing the factory or reverting to a binary that cannot recognize the new identities is not a lossless rollback.

### P4: Accept optional capabilities in batches

| Batch | Independent release conditions |
| --- | --- |
| Approvals, forms and MCP | Match native one-time options exactly. Revocation and competing answers yield only one outcome. Disallow persistent options and forms that cannot be represented. Question injection also requires M. Test loopback Host, Origin, writer isolation, revocation on startup failure and rejection after close |
| Rich content and tools | Keep text and public thinking streams separate. Verify consistency across media types, sizes, model capabilities and history readback. Verify tool arguments, results, diffs and parent-child links. Display unproven subtasks without controls. Disabling tools requires proof of native enforcement |
| Usage and commands | Verify sources separately for context, per-turn statistics, costs, account quotas and Dashboard. Never reuse them across instances. Review command side effects individually. Compaction requires distinct start and end evidence and history verification; disk maintenance commands are no substitute |
| Advanced sessions | Separately verify steering attribution to the current turn, fork points and independent cold opens, native rename events and deletion authorization. For cross-instance handoff, separately verify public source records, target budget, redaction, `handoff.maxBytes` and no resend on failure |

## Fault matrix and verification commands

Observe **call order, counts, ledger entries, presentation and native side effects**. Asserting only that the client received success is insufficient. “Zero” below refers to actual protocol call counts, not process exit codes.

| Injection point | Required observations |
| --- | --- |
| Cold preview, scans, history paging and title reads; busy database, corrupt pages, wrong scope | Zero creates or resumes and zero storage changes. Distinguish absence from unavailability. Partial failures do not clear the index. Never splice history across branch or fingerprint drift |
| Concurrent requests with the same `creationId`; lost reply after writing a creation request; settings failure after creation | At most one creation. Look up the receipt by the original ID. Retain `create_unknown` if identity is unclear. Report `ErrCreateNotWritten` only with proof that creation was never attempted |
| Model switch resets thinking, updates arrive out of order, settings confirmation fails, unsupported media or commands | Zero prompts before confirmation. A version change must not falsely confirm a new selection. Apply and confirm the frozen settings before writing the prompt |
| Double submission with the same `operationId`; short write, timeout, EOF; ledger failure after acceptance | At most one prompt. Use `NotWritten` for proven non-write, `Rejected` for explicit rejection, and `Unknown` with `ErrDeliveryUnknown` for possible delivery. With acceptance evidence, retry only the ledger write, never delivery |
| End before receipt, end without start, stale epoch events, native execution failure, tasks longer than two minutes | Never mix turns or treat execution failure as non-acceptance. Settle once only with evidence; otherwise keep later queued work blocked. Long turns must not rely on indefinitely extending the submission timeout |
| Stop before or after the write barrier, cancellation pending approval, late stale cancellation, background work still busy, cleanup failure | Cancellation neither overtakes the prompt write nor hits the next turn. Pending requests do not hang. Do not reclaim under uncertainty. Retain `cleanupFenced` until exit is confirmed; no second writer |
| Process or daemon exits at each persistence boundary; both clients query and acknowledge after restart | Check three cases: `interrupted_unsent`, `unknown`, and `accepted` with `terminal_unknown`. Zero automatic resends. Even manual acknowledgment cannot clear the tail fence (`operations.tail_fenced`) without independent proof |
| Two instances sharing a store, identical IDs in different stores; switching among Pi, Codex and the third instance; simultaneous client actions | Allow only one writer for the same native session in the same store and invalidate stale epochs. The next selection does not change the active owner. Subscriptions do not keep writers alive, unsubscribing does not stop tasks, and competing answers take effect exactly once. Zero target creations without cross-instance authorization |
| Inject control characters, large results, duplicate blocks, sensitive markers and forged actions | Bound rendering, prevent garbled output and control effects, and expose no raw secrets or duplicate cards. The server also rejects unsupported actions. Zero `IssueMCP` calls in the base release |

Follow the [testing guide](../testing.md). These are options **for future implementation**, not results from this task. Run only applicable checks; do not repeat passing checks without relevant changes. Once the new package exists, use targeted debugging. Before submitting, check that the automatic plan covers affected packages, concurrency, boundaries, clients and browser cases.

```sh
make test PLAN=1
make test PKG=./internal/daemon/backend/agy/... RACE=1
make test
```

For multiple commits, use `make test BASE=main`. A new factory requires coverage by `internal/archtest` and `web/tests/backend-boundary.test.ts`. Check Web types and `web/tests/contract.test.ts`. Run `make verify` only in repository-specified situations such as test infrastructure changes or releases. For documentation changes, run `python3 tests/check-docs.py`. The acceptance report should list the baseline, changes, evidence and test names per gate, first failures and fixes, commands and exit results, untested scope, release decision and rollback measures.

## Handoff prompts

Give the following English prompts to the implementer and independent reviewer respectively. They do not replace user authorization. If only investigation is authorized, the implementer provides only an evidence report.

### Implementer

```text
You are the implementation agent in the Mogu repository. Your objective is a peer Google Antigravity CLI backend through agy acp, not an ACP framework. This prompt is a work specification, not permission. Follow current user scope, permissions and repository instructions. Do not touch paused, unapproved or blocked work, another executor's scope, or unrelated user changes. Without explicit implementation authority, report the evidence and stop before editing.

Read AGENTS.md, docs/design/agy-backend.md (including E0–E6), docs/design/agy-implementation.md, docs/backends.md, docs/design/session-state-machine.zh-CN.md, docs/protocol.md and docs/testing.md. Inspect the current diff, driver interfaces, factory/architecture guards, execution controller, route handlers, catalog recovery, dialogs, handoff and both clients. Recheck assumptions against the current revision. Use the plan's A–D and M criteria, phases and fault matrix as acceptance tests. Distinguish upstream claims, capabilities advertised, isolated observations, simulated behaviors and unknowns.

Start with P0. Use only isolated HOME, MOGU_STATE_DIR, PI_CODING_AGENT_DIR, CODEX_HOME, temporary workspaces and fake backends for tests. No personal sessions, configuration, credentials, external daemons, real models, login, installation, global changes or network-dependent acceptance tests. Do not run a native diagnostic unless separately authorized and fully isolated as described in the design. Never collect raw private logs. Request sanitized evidence from maintainers where necessary. Do not send Mogu MCP tokens to this backend; marker bytes persisted in storage and forks. Never auto-approve or widen permissions.

Work autonomously through authorized, unblocked phases in order. For P1 first reproduce a minimal failure, then build a bounded bidirectional stdio fixture and transport tests, with no linked factory. Record the first failure. If any of A–C lacks proof, finish only authorized independent fixture work and report the exact missing contract, counterexample and smallest next evidence; do not ship a simulated driver. Do not read vendor SQLite through catalog, start a writer to read history, create hidden model sessions, fake turn IDs or acceptance, patch around tests, or automatically resend. If only terminal prompt results exist, submit the neutral interface proposal for separate approval before changing shared contracts.

When gates pass, implement P2 within internal/daemon/backend/agy/ and run the unchanged drivertest.RunContract. Keep one writer per verified native identity and one ordinary prompt at a time. Keep cold history separate, validate model then thinking and confirm settings before the prompt, correlate source/epoch/sequence and release the write barrier before waiting. Preserve creation and operation fences, unknown delivery and independent idle/release evidence. Close idempotently and fail closed on uncertain cleanup. Default unsupported actions off, including by omission of optional interfaces. Never enable steering, cross-instance handoff, native mutation or question injection merely because a method exists.

For P3 prove client behavior with fixtures, then register only an explicit factory in internal/daemon/backend/agy.go and supply internal/daemon/backend/tooldefs/agy/tools.json when eligible. Preserve defaults, Pi and Codex histories and behavior, RPC v8, and capability-driven TUI/Web. No backend/provider literals outside the adapter boundary. No public protocol change or P4 feature without separate scope and evidence. Verify fault ordering, counts, side effects, client reconnects and three-backend isolation. Use the repository's targeted make test workflow, race and boundary checks, and bilingual documentation validation. Never weaken assertions or replace a failed run with a silent retry.

Report changed files, evidence and remaining gaps per gate, first failures, exact tests and outcomes, untested scenarios, release decision and safe rollback. Do not claim live support from fixtures. Do not commit, deploy or enable anything without explicit authorization.
```

### Independent reviewer

```text
Review the authorized Mogu changes against the requested baseline, AGENTS.md, docs/design/agy-backend.md and docs/design/agy-implementation.md. Read the entire diff including new files. Review only: do not modify the workspace or Git state, start a real CLI or daemon, access credentials or personal data, or use a real model. Use existing evidence; any permitted reproduction must use a disposable isolated copy and fake backends. Clean up after it.

Trace each A–D gate and M separately from native evidence through driver, actor, ledger, projection and both clients. Challenge the distinction between claims, probes and fake fixtures. Look for implicit writer creation, false history or model defaults, ID aliasing, lost or duplicate delivery, stale epoch/stop races, premature idle, leaked secrets or approval scope, unsafe commands, accidental optional interfaces, backend literals, changes to Pi/Codex and tests that only assert success. Check the failure matrix, counts and side effects, architecture guards, bilingual docs and the scope of actual verification. A blocked but correctly disabled optional feature is not a defect.

Lead with actionable findings in severity order: file and line, triggering sequence, impact, evidence, and smallest fix or missing test. Distinguish pre-existing limitations from regressions. State any unreviewed or untested scope and give a release verdict per gate. If there are no findings, say so without turning missing evidence into approval.
```
