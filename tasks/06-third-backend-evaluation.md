# 06 · Reassess third-party backend integration

[简体中文](06-third-backend-evaluation.zh-CN.md) · **Antigravity CLI v1 implemented; Gate M & open native checks remain tracked** · See [Backends](../docs/backends.md) and [Open issues](../docs/testing.md#open-issues-and-acceptance-criteria).

> **Status:** Antigravity CLI (`agy acp`) v1 is now implemented as a peer backend (`internal/daemon/backend/agy.go`) behind `driver.Driver`. Gate M (`mcpServers: []`, never calling `IssueMCP`) remains disabled and remaining native checks are tracked under [Open issues and acceptance criteria](../docs/testing.md#open-issues-and-acceptance-criteria). The checklist below is preserved as the historical pre-implementation evaluation brief (for future third-party backend evaluations as well).

## Goal and scope

Evaluate whether the contract accommodates a candidate with different native execution semantics. Deliver an assessment, not an implementation. Agy remains paused. This task does not authorize resuming an old PR, native probes, login, real model calls or factory registration.

- [ ] Once assessment is authorized, check candidate versions and sources against the [backend guide](../docs/backends.md). Distinguish vendor claims, advertised capabilities, isolated observations, fixtures and unknowns. Old findings are not proof about a current release.
- [ ] For Agy reuse the [original evidence](../docs/design/agy-backend.md) and [acceptance gates](../docs/design/agy-implementation.md): A identity and cold reads, B pre-creation model routing, C delivery, idle, history stability and restart reconciliation, D permissions and clients.
- [ ] Identify adapter-only capabilities, optional capabilities to disable and actual gaps in core contracts. Report temporary sessions created during model discovery as side effects. A terminal response does not prove early acceptance or independent idle.

**Independent safety gate M:** Until native history is proven not to persist, restore or copy credentials on fork, keep `mcpServers: []` and never call `IssueMCP`. Basic integration does not automatically unlock M.

## Acceptance

- [ ] Produce an evidence table with version, prerequisites, verifiable sources, conclusion, unknowns, blockers and the smallest next check. Mark missing evidence as unverified.
- [ ] Recommend proceeding, narrowing scope or pausing, with a Pi and Codex regression matrix. Do not gain compatibility by secretly opening writers, resending automatically, relaxing permissions or copying conversation bodies.
- [ ] New experiments and implementation need separate authorization. Validate assessment documents per the [testing guide](../docs/testing.md) and run `python3 tests/check-docs.py`.
