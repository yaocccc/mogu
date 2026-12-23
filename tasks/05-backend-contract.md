# 05 · Narrow the backend execution contract

[简体中文](05-backend-contract.zh-CN.md) · **Pending** · Start after [04 Delivery and settlement](04-delivery-settlement.md) defines the evidence needed.

## Goal and scope

Adapters interpret native behavior. The daemon uses that evidence to decide admission, dispatch, settlement and release. Reduce special cases and duplicated facts in core code, not the interface count at any cost.

- [ ] Trace [ExecutionPolicy](../internal/daemon/driver/execution.go) declarations, [controller](../internal/daemon/execution/controller.go) snapshots, consumers, counterexamples and tests. For `DeferNextSelection`, `UnkeyedTurns`, `PrimaryStopQueue`, `LateTurnReceipt`, `EOF`, `FenceCleanupFailure` and `RetireUnwatched`, justify keeping each rule, moving it into an adapter or making it universal.
- [ ] Compare Pi and Codex semantics. Move self-contained native interpretation into adapters; keep ordering across asynchronous boundaries in the daemon. Prove equivalent behavior against counterexamples before removing branches.
- [ ] Check `Source`, `Epoch`, `Seq` filtering, late receipts, idle proofs and failed release. Retain fences on missing evidence. Do not build a speculative framework or branch on backend names in core or clients.

**Known counterexample:** Selection timing can matter before opening a writer. It cannot be inferred solely from whether an open binding implements `CheckNext`. Non-deferred writers publish before open or catalog lookup. Deferred writers cannot publish on a busy preflight.

## Acceptance

- [ ] Both backends pass contract tests and architecture guards. Reject stale selection versions and preserve later explicit selections. Open failures, catalog failures and restart retain baseline selection behavior.
- [ ] Use isolated `make test` checks covering `TestExecutionPolicySnapshot`, [selection timing tests](../internal/daemon/route_selection_timing_test.go), `TestPiDuplicateHistoryIdle` and `TestIdleProbeObservesActivityGeneration`. Verify dispatch counts, order and side effects.
- [ ] Update the [backend guide](../docs/backends.md) and its Chinese mirror. Compare the core changes needed to add a backend before and after. If complexity does not decrease, keep the contract and document the counterexample.

References: [Architecture](../docs/architecture.md) · [Testing](../docs/testing.md)
