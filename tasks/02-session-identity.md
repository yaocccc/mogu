# 02 · Simplify session identity and runtime indexes

[简体中文](02-session-identity.zh-CN.md) · **Pending** · Follows [#33](https://github.com/yaocccc/mogu/pull/33). Limit changes to identity and lookup paths.

## Goal and scope

Distinguish a durable session, its handle in the current daemon, and its on-demand writer. A `logicalId` maps to at most one native session and can lack a native reference during creation. Multiple instance aliases do not imply multiple native sessions.

- [ ] Trace index insertion and removal through cold open, draft creation, first binding, discovery, retirement and reopen. Identify the roles of `handles`, `byLogical` and `files`; separate lookup indexes from projections such as `live` and `listed`.
- [ ] Check callers of `CurrentMember` and `PageMembers` in the [catalog](../internal/daemon/catalog/store.go). Simplify repeated checks around an optional native reference without losing batched reads. Distinguish pending identity, a missing native file and an unavailable backend.
- [ ] Share equivalent identity checks across [open](../internal/daemon/logical.go) and [recovery](../internal/daemon/route_recovery.go). Preserve unpublished draft lookup through `recoveryHandle` without adding private drafts to public indexes.

Do not merge tables or change storage or wire formats. Paths locate candidates; writes and deletes still verify the owner and full `NativeKey`. Cross-instance handoff creates an independent session without moving the writer.

## Acceptance

- [ ] Concurrent file and logical-ID opens retain both subscribers. Cold reads start no writer; first writes create at most one. Releasing a writer preserves subscriptions.
- [ ] Only the creator sees an unbound draft. Binding introduces no duplicate lookup. Aliases cannot create a second writer; replacing a file at the same path cannot authorize deletion. Retiring an old handle cannot evict its replacement.
- [ ] Run `make test` with isolated fakes. Cover `TestLogicalDiscoveryKeepsBothSubscribers`, `TestColdViewGraceAndReopen`, `TestPageMembersMatchesOrderedLookups` and new counterexamples. List the duplicate lookups removed and the exceptions retained.

References: [Architecture](../docs/architecture.md) · [Session state machine](../docs/design/session-state-machine.zh-CN.md) · [Testing](../docs/testing.md)
