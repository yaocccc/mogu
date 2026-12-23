# 04 · Simplify delivery and settlement

[简体中文](04-delivery-settlement.zh-CN.md) · **Pending** · Start from the dispatch boundary agreed in [03 Message queue](03-message-queue.md).

## Goal and scope

Give each delivery one traceable transition path. The session actor schedules work, the durable ledger prevents duplicates and supports recovery, native events supply evidence, and client projections never drive dispatch.

- [ ] Trace [send](../internal/daemon/route_send.go), [receipt](../internal/daemon/route_receipt.go), [settlement](../internal/daemon/route_settle.go) and [recovery](../internal/daemon/catalog/operations.go). For each transition record prerequisites, ledger timing, permitted side effects and the next step on failure.
- [ ] Consolidate equivalent checks across normal receipts, late events, ledger failures, Stop and process exit. Keep cancellable waiting, possible writes, acceptance, termination, native idle, stable history and cleanup distinct rather than using one busy flag.
- [ ] Preserve `operationId`, `creationId` and pre-write `send_attempting`. Resolve timeouts and uncertain commits by querying the original identifiers. Re-read evidence but never resend inputs automatically. Rendering must not advance the queue.

Do not change queue product semantics, replace storage or redesign backend interfaces. Update affected transitions in the [session state machine](../docs/design/session-state-machine.zh-CN.md).

## Acceptance

- [ ] Interleave receipts, terminal events, Stop, disconnect and writer replacement using controlled fakes. Stale events cannot settle a new turn. Unconfirmed settlement or cleanup must block the next write.
- [ ] Simulate restart after registration, attempted write and acceptance. Verify `interrupted_unsent`, `unknown` and `accepted` with `terminal_unknown` against the evidence. Compare ledger, displayed state and native call counts.
- [ ] Run isolated `make test` checks covering `TestQueueDispatchWriteFailure`, `TestCodexReceiptAfterWriterExit`, `TestPiExitRecoveryUnknown` and `TestNativeHandoffCrashReplay`. Identify redundant states removed and fences retained.

References: [Protocol](../docs/protocol.md) · [Testing](../docs/testing.md)
