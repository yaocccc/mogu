# 03 · Unify ordinary message queueing

[简体中文](03-message-queue.zh-CN.md) · **Pending** · Implement separately, preferably after [02 Session identity](02-session-identity.md).

## Goal and scope

Use the daemon's [InputQueue](../internal/daemon/input_queue.go) for ordinary next-turn messages. Dispatch `next` immediately only when eligible with no backlog; otherwise preserve per-session FIFO order. Distinguish waiting input from input already accepted by the native backend.

- [ ] Compare ordinary send and explicit follow-up in the [TUI](../internal/tui/operations.go), [Web](../web/src/features/composer/actions.ts) and [dispatcher](../internal/daemon/route_send.go) when idle, busy or switching models. Capture differences in tests before consolidating equivalent paths.
- [ ] Freeze route, thinking, speed, attachments and operation identity at enqueue time. Track ordering and memory across enqueue, cancellation, preflight requeue, cross-instance handoff and release. Keep bodies in memory, not in another history store.
- [ ] Separate [native withdrawal](../internal/daemon/route_dequeue.go) from local cancellation. Native `steer` must affect the current turn; never simulate it by aborting and resending. Native queues can also contain accepted interventions.

**Decision:** Aligning shortcuts, changing pause/resume after Stop, or retiring `followUp` or `session.dequeue` requires prior product and protocol agreement. Until then, preserve RPC v6 behavior and never silently map native follow-ups to `next`.

## Acceptance

- [ ] Two clients agree on order across interleaved submissions, pauses, resumes and cancellations. A cancelled local input has zero native sends. Dispatched inputs never return to the local queue. Reconnection only queries receipts.
- [ ] Check limits of 8 inputs or 16 MiB per session and 64 MiB globally, including rollback on failure. Later inputs never pass a busy queue head. Handoff dispatches once on the destination only.
- [ ] Run `make test` with isolated fakes. Cover `TestInputQueueLimits`, `TestMultiBackendQueueStopEdges`, `TestPiControllerNativeQueueWire` and `TestNativeHandoffQueue`. Include shortcut and browser results for client changes.

References: [Protocol](../docs/protocol.md) · [Session state machine](../docs/design/session-state-machine.zh-CN.md) · [Testing](../docs/testing.md)
