# Antigravity CLI 后端实施与验收计划

[English](agy-implementation.md) · [设计、证据和能力矩阵](agy-backend.zh-CN.md) · [接入检查单](../backends.zh-CN.md#新增后端检查单) · [验证策略](../testing.zh-CN.md#验证策略)

> **状态（首版已实现）：** 阶段 P0–P3 已完成并通过 `internal/daemon/backend/agy.go` 注册（含自动发现、只读 SQLite 历史、冷标题与可选 `PreToolUse` 工具开关；详见[后端接入指南](../backends.zh-CN.md)与[配置与运维](../configuration.zh-CN.md#选择后端)）。关口 M（Mogu MCP `ask_question` 注入）仍保持关闭，待实机验收项追踪于[遗留问题与验收条件](../testing.zh-CN.md#遗留问题与验收条件)。下文保留原始实施与验收规范。

**状态：提案，不是实施授权。** 当前交付只有文档。下一项有价值的工作是回答三个问题：如何冷读、如何在新建前选择模型、如何证明一次输入的接收和结束。即使假进程能完整演示聊天，也不能据此启用真实驱动。以下阶段按依赖推进，不要求先把所有可选功能做完。

## 发布边界

首版目标是在原有 Pi、Codex 实例旁**显式配置**一个独立实例；TUI 和 Web 能选模型、创建、顺序发送文本、查看增量与历史、停止、重连和冷开续写。两端复用同一个写者。退出、丢包或无法验证投递时，用户能查原操作并看到不确定状态，不会触发第二次发送。原生拒绝和未支持的权限请求有明确结果，不静默放行。

| 关口 | 要交付的证据 | 当前结论与未通过时的行为 |
| --- | --- | --- |
| A：身份与冷读 | 在已知作用域，能只读取得分支、稳定记录 ID、正文、前缀校验与缺失证明；冷态、写者活跃时及重启后均一致，或明确报告不可用 | **阻塞**。E3 回放要恢复写者。无依据不得实现虚假历史、启用写者或从摘要重建 |
| B：路由 | 在创建前取得可信、可选择的模型；写入前能确定实际模型与请求的思考档位；目录失败不创建任何会话 | **阻塞**。E1 会话内配置可用，不足以支持 `models.preview`。不预置离线样例 |
| C：投递与生命周期 | 对常规、长任务、中断、执行后失败、断流各有可归属的结果或保守围栏；能证明正常下一轮、回收与历史稳定；重启不重发 | **阻塞**。E2、E4 不证明早期接收、轮次归属或独立空闲。不能仅用等待超时或假 ACK 放行 |
| D：安全与客户端 | 无自动授权、无凭据注入；真实可用能力和客户端展示一致；双客户端、三后端隔离及回归通过 | **待验**。在 A–C 通过之前只作夹具测试，不注册生产工厂 |
| M：问答服务 | 原生存储、WAL、分叉、备份和日志均无合成头值；真实服务边界等价的隔离测试通过 | **独立关闭**。E6 反例仍在；不影响无注入版本，但禁止启用本机 MCP 问答 |

通过 A–D 才考虑发布基础版本；M 不是前置依赖。未实现的增强能力不算基础阻塞，但每项必须在服务端关闭，不能只靠客户端隐藏。原生发现不可用时显式报告，不发布空扫描。若没有安全的重启对账能力，必须保留未知操作围栏，明确告知用户哪些会话无法继续；要求自动恢复的版本还需独立证明。基础路径若经常进入不可解的围栏，不能以“保守”为由通过验收。

## 实施顺序与交付物

### P0：建立证据，决定能否继续

1. 复核设计中的 E0–E6、当前 CLI 版本、[驱动](../../internal/daemon/driver/driver.go)、[会话状态机](session-state-machine.zh-CN.md)和架构守卫。提交去标识化的请求顺序、预期状态、来源、环境、已知差异和失败样例，不提交原生文件、用户日志、令牌或个人路径。官方声明、握手宣告、离线实测、夹具假设、未验证分栏。
2. 对 A，先求证产品支持的只读导出/读取器：无进程写者、无导入与新增文件，能处理活跃写入和版本差异；验证跨重启、同库别名、同 ID 异库、损坏、权限不足和不存在。不能仅证明一次哈希没变。对 B，核对无需 `session/new` 的目录、默认路由和选项来源。没有来源则记录缺口，不能先创建一个隐藏会话。
3. 对 C，按发出、写完、首次可归属事件、反向请求、终态、历史稳定、可接下一轮、可回收分别记录证据。先查是否存在可信原生回执、去重键或独立空闲查询。离线无法证明真实模型或副作用的部分，列出需由维护者提供的脱敏材料；不接触真实账号补证。
4. 形成每个关口的通过、阻塞或未验结论，附具体反例和最小解阻条件。可以独立推进获准的 P1。任一必需语义缺失时，不推进依赖它的生产路径，不以添加通用能力开关掩盖问题。

### P1：隔离的协议原型

- 在后续明确允许实现的任务中，先以 `tests/fake_agy_acp.py` 或现有等价进程夹具驱动 `internal/daemon/backend/agy/` 的包内测试；测试必须指定假程序路径，找不到即失败，不回退到系统命令。用可控屏障而非睡眠制造乱序、卡住和中断。分开标记 E 系列复现和模拟的未来能力。
- 只做有界帧收发、双向请求、协商、错误分类和退出管理。先让最小失败用例重现，再实现；参考已有后端的进程清理和测试模式，不复用其协议、原生身份或投递假设。覆盖响应交错、ID 重复、未知通知、逆向请求期间取消、短写、超大帧、非 JSON、stderr 堵塞和提前 EOF。
- **出口：** 每个请求最多一个结果；无卡死、残留子进程和敏感输出；不支持的反向请求收到明确拒绝。没有生产注册、隐式探测、用户配置写入或新公共 RPC。若 A–C 未齐，交付到这里并列明阻塞项。

### P2：在包内实现受证据约束的驱动

通过 A–C 后才把原型连接到契约。下表是文件职责建议，不要求一项一个文件。沿用仓库现有模式，接口只按证据实现。

| 落点 | 实施内容及原因 |
| --- | --- |
| `backend/agy/driver.go`、`history.go` | `driver.Driver` 的 `Namespace`、`Models`、`Discover`、`ReadHistory`、`Open`；稳定 `NativeKey` 和存储作用域，严格区分不可用、鉴权失败和确实缺失。冷读与写者分别实现，防止历史页创建进程 |
| `backend/agy/client.go`、`binding.go` | `driver.Binding`、`WriteBarrier`、按需 `ExecutionPolicyProvider`；每个会话一个写者，按 RPC ID 区分重叠提示。分开等待写屏障、原生回执、结算及进程释放，清理失败保留围栏 |
| `backend/agy/models.go` | 仅在有依据时实现 `Driver.Models` 与可选 `LiveCatalog`。冻结选路，先模型后思考并二次验证；要求 `RequireVerifiedSettings` 和 `Input.ConfirmSettings` 的路径有测试。切换后不沿用旧档位、额度或能力 |
| `backend/agy/events.go`、`dialog.go` | 把更新变成有归属的 `driver.Event`，区分增量、快照、回放；验证工具、终态和反向请求。只有可靠关联、可无损表达的交互才实现 `Responder`；其余拒绝或取消 |
| `backend/agy/contract_test.go` | 用独立种子存储运行未修改的 [drivertest.RunContract](../../internal/daemon/driver/drivertest/contract.go)，补充失败、并发、取消、读回和证据丢失测试。必须覆盖冷读种子、精确恢复、接收和停止、独立新建、重复关闭、关闭后未写、确实不存在 |

`Open` 先协商，再根据 `OpenRequest.Resume` 选择新建或恢复，只做其一。新建拿到身份后，在发布写者前落实 `InitialModel` 与 `InitialThinking`；设置失败不发提示，也不把已创建误报为未创建。恢复时核验原生身份，重取可选项，不沿用旧代确认。`ExecutionPolicyProvider` 在驱动上声明；`CheckNext`、`ConfirmIdle` 和必要的 `BackgroundIdle` 在绑定上取证。

**涉及公共内部接口的唯一候选改动**是设计中“只存在请求终态”时的中性扩展。先给出不能复用已有路径的失败用例和接口评审稿，列明 `driver` 的可选结果类型、`execution` 的观察者寿命、`route_send.go` 的提交返回点、`route_receipt.go` 和 `route_settle.go` 的落账顺序、`interaction.go` 的请求关联与重启行为。需能用第二个中性假驱动验证，保持旧驱动默认行为不变。没有批准就停在设计，不增设新账本状态、数据库迁移或新公开协议。缺乏受理或空闲证据的问题不能靠改变接口名称解决。

**出口：** 通过契约和下文故障矩阵中适用于包内驱动的用例，明确每个可选接口的授权后果。账本与多端集成用例留到 P3。此时验证包内驱动，不提前在 `backend/agy.go` 注册。

### P3：装配、客户端和上线审查

1. 在隔离环境中用假驱动和假进程覆盖 D。确认基础证据和契约后，以独立可审查的变更新增 `internal/daemon/backend/agy.go` 和 `internal/daemon/backend/tooldefs/agy/tools.json`。只注册显式工厂，不设 `Implicit` 或 `Detect`；`Check`、参数白名单和 `storage` 只做授权范围内的本地检查，`IndexPolicy` 仅开放已验证权限。未证明的工具不放进 `Tools`，不置 `CustomNames`。空工具展示声明不等于可禁用工具。
2. 验证 `mogud.json` 的 `backends`、`--backend-bin`、`--backend-root`、`--backend-arg`、`mogud doctor` 及缺程序、错误版本、未认证和不兼容配置。无安全根目录映射时明确拒绝覆盖，不改真实 HOME。工厂按标识排序，新项可能改变 `cmd/mogud/init.go` 中的位置；检查 `TestInitInteractive` 和 `TestFactoryFiles`，保留既有默认值与可选组合，不用名称特判修复序号。
3. 优先只增加通用端到端测试。核对 `internal/tui/operations.go`、`owner_actions.go`、`web/src/features/composer/actions.ts` 和 `web/src/stores/sessions.ts` 的直接发送、只读、切换实例和断线行为。只有现有能力字段被客户端误用时才改共享展示逻辑。无需改变 RPC v11；若发现新公共语义，另提方案，不附带实施。
4. 首次启用须有维护者提供的、经允许取得的版本化验收证据，至少涵盖真实普通轮次、长任务、拒答、取消、权限暂停、错误、重开及历史一致性。自动测试只用夹具。通过后更新双语接入、配置、使用与限制文档，列出已验证版本和不可用能力；安装新版本后先复核证据。已有 Pi、Codex 配置不变的运行结果应不变。

**出口：** A–D 有可复核的通过记录。任一回归先停止新建和新投递，不强杀未知写者，不删除原生库、索引或投递围栏。若已有真实会话，保留可读取其身份和账本的版本，不把移除工厂或回滚到不认识新身份的二进制当成无损回退。

### P4：可选能力分批验收

| 批次 | 独立放行条件 |
| --- | --- |
| 审批、表单、MCP | 原生一次性选项可精确匹配，撤销与抢答只有一次结果，持久选项和无法表达的表单不放行；问答注入还需 M。测试回环 Host、Origin、写者隔离、启动失败撤销、关闭后拒绝 |
| 富内容和工具 | 文本与公开思考不串流；媒体类型、大小、模型能力和历史读回一致；工具参数、结果、Diff、父子关联可验证。未证明的子任务只展示、不提供控制；工具禁用需原生生效证据 |
| 用量和命令 | 分别验证上下文、单轮统计、费用、账户额度和 Dashboard 来源；不可跨实例复用。命令逐个审查副作用。压缩须有独立开始/结束和历史校验，不能拿磁盘维护命令替代 |
| 高级会话 | 逐项验证重叠提示的独立 RPC 结果、分叉点及独立冷开、原生改名事件和删除授权。跨实例交接分别验证来源公开记录、目标预算、脱敏、`handoff.maxBytes` 与失败不重发 |

## 故障矩阵与验证命令

观测**调用顺序、次数、账本、展示和原生副作用**。只断言客户端收到成功不合格。下面的“零次”指协议层实际调用次数，不是进程退出码。

| 注入点 | 必须看到的结果 |
| --- | --- |
| 冷态预览、扫描、历史翻页、标题读取；数据库忙、坏页、作用域错误 | 零次新建或恢复、零次存储变更；缺失与不可用分开，部分失败不清除索引，分支或指纹漂移不拼接 |
| 已写新建但回复丢失；新建后设置失败 | 身份不明时保留 `create_unknown` 与创建围栏，不猜绑定；只有确定从未尝试创建才报 `ErrCreateNotWritten` |
| 切模型重置思考、更新乱序、设置确认失败、未支持媒体或命令 | 未确认前零次提示；版本变化不误确认新选择。用冻结的选项完成设置和确认之后才写入提示 |
| 同 `operationId` 双提交；短写、超时、EOF；接收后落账失败 | 最多一次提示。确未写 `NotWritten`，明确拒收 `Rejected`，可能送达则 `Unknown` 和 `ErrDeliveryUnknown`；有接收证据只重试落账，不重新投递 |
| 结束早于回执、无开始的结束、旧代事件、原生运行失败、超过两分钟的任务 | 不串轮，不把运行失败当未接收；有证据才结算一次，缺证据不放行后续写入。长轮次不依赖无限延长提交超时 |
| 写屏障前后停止、待审批时取消、旧取消晚到、后台仍忙、清理失败 | 取消不抢先于提示写入，不命中下一轮；待决请求不挂死。不确定不回收，未确认退出时保留 `cleanupFenced`，不出现第二写者 |
| 进程/daemon 在各持久化边界退出，重启后两端查询和确认 | 核对 `interrupted_unsent`、`unknown`、`accepted` 加 `terminal_unknown` 三类，零自动重发。无独立证明时人工确认也不能清除尾部栅栏（`operations.tail_fenced`） |
| 两实例同库、不同库同 ID；Pi、Codex、第三实例切换；两个客户端同时操作 | 同一存储中的同一原生会话仅有一个写者，旧代无效。活动所有者不随下次选择改变；订阅不保活、退订不停任务、抢答恰一次。跨实例未经授权时零次目标创建 |
| 注入控制字符、大结果、重复块、敏感标记、伪造动作 | 展示有界、无乱码控制效果，无原始秘密或重复卡片；不支持的动作服务端也拒绝。基础版本 `IssueMCP` 调用零次 |

遵循 [测试指南](../testing.zh-CN.md)。以下是**将来实现时**的选择，不是本次已运行的结果。只运行适用项；已通过且无相关变更的检查不重复。新包存在后可定向调试，提交前检查自动计划是否覆盖受影响包、并发、边界、客户端及浏览器用例。

```sh
make test PLAN=1
make test PKG=./internal/daemon/backend/agy/... RACE=1
make test
```

多笔提交用 `make test BASE=main`。新工厂必须覆盖 `internal/archtest` 和 `web/tests/backend-boundary.test.ts`；核对 Web 类型和 `web/tests/contract.test.ts`。仅在改测试基础设施、发布等仓库规定场景运行 `make verify`。文档变更运行 `python3 tests/check-docs.py`。验收报告列出基线、变更清单、每关证据和测试名、首次失败与修复、命令及退出结果、未测范围、上线决定和撤回措施。

## 可移交提示词

下列英文提示词可分别交给实施者和独立审查者。它们不代替用户授权；若只获准调研，实施者只输出证据报告。

### 实施者

```text
You are the implementation agent in the Mogu repository. Your objective is a peer Google Antigravity CLI backend through agy acp, not an ACP framework. This prompt is a work specification, not permission. Follow current user scope, permissions and repository instructions. Do not touch paused, unapproved or blocked work, another executor's scope, or unrelated user changes. Without explicit implementation authority, report the evidence and stop before editing.

Read AGENTS.md, docs/design/agy-backend.md (including E0–E6), docs/design/agy-implementation.md, docs/backends.md, docs/design/session-state-machine.zh-CN.md, docs/protocol.md and docs/testing.md. Inspect the current diff, driver interfaces, factory/architecture guards, execution controller, route handlers, catalog recovery, dialogs, handoff and both clients. Recheck assumptions against the current revision. Use the plan's A–D and M criteria, phases and fault matrix as acceptance tests. Distinguish upstream claims, capabilities advertised, isolated observations, simulated behaviors and unknowns.

Start with P0. Use only isolated HOME, MOGU_STATE_DIR, PI_CODING_AGENT_DIR, CODEX_HOME, temporary workspaces and fake backends for tests. No personal sessions, configuration, credentials, external daemons, real models, login, installation, global changes or network-dependent acceptance tests. Do not run a native diagnostic unless separately authorized and fully isolated as described in the design. Never collect raw private logs. Request sanitized evidence from maintainers where necessary. Do not send Mogu MCP tokens to this backend; marker bytes persisted in storage and forks. Never auto-approve or widen permissions.

Work autonomously through authorized, unblocked phases in order. For P1 first reproduce a minimal failure, then build a bounded bidirectional stdio fixture and transport tests, with no linked factory. Record the first failure. If any of A–C lacks proof, finish only authorized independent fixture work and report the exact missing contract, counterexample and smallest next evidence; do not ship a simulated driver. Do not read vendor SQLite through catalog, start a writer to read history, create hidden model sessions, fake turn IDs or acceptance, patch around tests, or automatically resend. If only terminal prompt results exist, submit the neutral interface proposal for separate approval before changing shared contracts.

When gates pass, implement P2 within internal/daemon/backend/agy/ and run the unchanged drivertest.RunContract. Keep one writer per verified native identity and correlate overlapping prompts independently. Keep cold history separate, validate model then thinking before starting a turn, avoid settings changes during injection, correlate source/epoch/sequence and release the write barrier before waiting. Preserve creation and operation fences, unknown delivery and independent idle/release evidence. Close idempotently and fail closed on uncertain cleanup. Default unsupported actions off, including by omission of optional interfaces. Never enable cross-instance handoff, native mutation or question injection merely because a method exists.

For P3 prove client behavior with fixtures, then register only an explicit factory in internal/daemon/backend/agy.go and supply internal/daemon/backend/tooldefs/agy/tools.json when eligible. Preserve defaults, Pi and Codex histories and behavior, RPC v11, and capability-driven TUI/Web. No backend/provider literals outside the adapter boundary. No public protocol change or P4 feature without separate scope and evidence. Verify fault ordering, counts, side effects, client reconnects and three-backend isolation. Use the repository's targeted make test workflow, race and boundary checks, and bilingual documentation validation. Never weaken assertions or replace a failed run with a silent retry.

Report changed files, evidence and remaining gaps per gate, first failures, exact tests and outcomes, untested scenarios, release decision and safe rollback. Do not claim live support from fixtures. Do not commit, deploy or enable anything without explicit authorization.
```

### 独立审查者

```text
Review the authorized Mogu changes against the requested baseline, AGENTS.md, docs/design/agy-backend.md and docs/design/agy-implementation.md. Read the entire diff including new files. Review only: do not modify the workspace or Git state, start a real CLI or daemon, access credentials or personal data, or use a real model. Use existing evidence; any permitted reproduction must use a disposable isolated copy and fake backends. Clean up after it.

Trace each A–D gate and M separately from native evidence through driver, actor, ledger, projection and both clients. Challenge the distinction between claims, probes and fake fixtures. Look for implicit writer creation, false history or model defaults, ID aliasing, lost or duplicate delivery, stale epoch/stop races, premature idle, leaked secrets or approval scope, unsafe commands, accidental optional interfaces, backend literals, changes to Pi/Codex and tests that only assert success. Check the failure matrix, counts and side effects, architecture guards, bilingual docs and the scope of actual verification. A blocked but correctly disabled optional feature is not a defect.

Lead with actionable findings in severity order: file and line, triggering sequence, impact, evidence, and smallest fix or missing test. Distinguish pre-existing limitations from regressions. State any unreviewed or untested scope and give a release verdict per gate. If there are no findings, say so without turning missing evidence into approval.
```
