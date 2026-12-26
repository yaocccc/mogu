# Mogu Agent 开发上下文

Mogu 是轻量的 Go agent 编排工具：`mogud` 管理原生编程 agent 与会话状态，TUI（`mogu`）、Web（`web/`）及第三方客户端均通过公开 WebSocket JSON 协议（RPC v10）连接。核心保持小而清晰，详细信息按需查阅对应权威文档。

## 按任务查阅

| 改动领域 | 权威文档 | 关键代码入口 |
| --- | --- | --- |
| 系统架构、依赖边界与会话账本 | [架构设计](docs/architecture.zh-CN.md)、[会话状态机](docs/design/session-state-machine.zh-CN.md) | `internal/archtest/`、`internal/daemon/`（`execution/`、`catalog/`、`handoff/`） |
| 后端维护与新增原生后端 | [后端接入指南](docs/backends.zh-CN.md) | `internal/daemon/driver/`、`internal/daemon/backend/`（含共享的 `activity/`、`fsutil/`、`procutil/`）、`backend/factory.go` |
| 公开协议、加密传输与 Web 类型 | [协议指南](docs/protocol.zh-CN.md)（含[协议索引](docs/protocol.zh-CN.md#协议索引)） | `internal/proto/`、`internal/view/`、`internal/secure/`、`web/src/protocol/` |
| 本机 MCP 服务（`ask_question`） | [本机 MCP 服务](docs/architecture.zh-CN.md#本机-mcp-服务ask_question) | `internal/daemon/mcp/`、`internal/daemon/backend/questionnaire/` |
| Lua 插件、工具视图、Worker 与通知 | [Lua 插件](docs/plugins.zh-CN.md)、[工具视图与 Worker](docs/tool-views.zh-CN.md)、[通知](docs/notifications.zh-CN.md)、[插件 UI 设计](docs/design/plugin-ui.zh-CN.md)、[工具视图设计](docs/design/tool-views.zh-CN.md) | `internal/daemon/plugin/`、`internal/daemon/toolview/`、`internal/daemon/backend/tooldefs/`、`examples/plugins/` |
| 配置、配对、套餐额度与运维 | [配置与运维](docs/configuration.zh-CN.md) | `cmd/mogud/`、`cmd/mogu/`、`internal/daemon/file_config.go`、`internal/daemon/usage.go` |
| 终端与 Web 客户端 | [使用指南](docs/guide.zh-CN.md)、[Web 开发指南](web/README.md#开发与验证) | `internal/tui/`、`web/src/`、`web/tests/` |
| 测试沙箱、验证策略与发布 | [测试指南](docs/testing.zh-CN.md)、[贡献指南](CONTRIBUTING.zh-CN.md) | `Makefile`、`tests/`（含 `tests/internal/goimpact/`）、`web/scripts/e2e.sh`、`.github/workflows/ci.yml` |

## 架构与模块边界

- **纯客户端与单 daemon：** `mogud` 独立手动启动，每个状态目录由 `daemon.lock` 保证单实例。TUI 和 Web 都是公开协议客户端，不得直接读 daemon 主机文件、启动后端或使用私有通道；标签、草稿、选模/速度偏好、滚动与展示设置属于客户端。
- **同级后端与零泄露守卫：** Pi、原生 Codex App Server 与 Antigravity CLI（`agy acp`）同级，Fake 仅用于测试。后端和模型提供方特有逻辑只放在 `internal/daemon/backend/`，核心 daemon 与客户端只按能力声明和接口判断。
  - 新增包或跨包引用须核对 `internal/archtest/`（`deps_test.go`、`backend_test.go`、`backend_boundary_test.go`）。
  - `backend/<kind>.go` 的文件名决定自动扫描出的后端标识；在 `internal/daemon/backend/` 之外的生产 Go 代码及全部 Web 生产源码中，禁止出现后端标识及模型提供方字面量（由 `backend_boundary_test.go` 与 `web/tests/backend-boundary.test.ts` 强制检查）。
  - 依赖隔离与叶子守卫：`modernc.org/sqlite` 直接导入仅限 `internal/daemon/catalog` 与只读的 `internal/daemon/backend/agy/store`（传递依赖受 `deps_test.go` 守卫）；`gopher-lua` 仅限 `internal/daemon/plugin/...`（仅 `internal/daemon` 桥接）；`github.com/modelcontextprotocol/go-sdk` 仅限 `internal/daemon/mcp/...`。`internal/endpoint` 仅依赖 `proto`/`view`/`statefile`；`backend/activity`、`backend/fsutil`、`backend/procutil`、`mcp/...`、`plugin/...`、`handoff` 与 `examples/**` 为零模块依赖叶子包。
- **1.0 前演进策略：** 不保留旧数据格式、旧协议回退或数据迁移代码。始终保留读取 Pi、Codex 与 Antigravity CLI 原生历史的能力、防止重复投递的投递账本，以及破坏性变更前的一致备份。
- **协议同步契约：** 改公开协议以 `internal/proto` 和 `internal/view` 为准，同一次改动中同步更新 `docs/protocol.md`、`docs/protocol.zh-CN.md`（含协议索引）与 `web/src/protocol/types.ts`（`web/tests/contract.test.ts` 强制核对字段、类型与可选性）。不兼容变更提升 `proto.Version`，握手拒绝版本不符；同版本内忽略未知字段与事件。

## 会话、数据、MCP 与安全约束

- **会话所有权与索引：** 对话正文归创建它的原生后端实例；一个原生会话最多一个写者；冷读不得启动或恢复写者。只假定单 daemon，不加跨进程会话锁。`sessions/index.sqlite`（schema v13，WAL，仅 `sessions`、`operations`、`meta` 三表）不存正文、不拼接历史；拒绝损坏索引；可读旧版索引先原子备份，仅在确认完整时重建空库。
- **派发、交接与回收：** 改动前先查[会话状态机](docs/design/session-state-machine.zh-CN.md)。超时不等于未送达，提交结果未知时按原 `operationId` 查回执，严禁自动重发。每个逻辑会话永久归属单一后端实例，每次提交直接指定路由，跨实例普通提交会被拒绝；跨后端交接通过只读 `session.handoff` 按[交接摘要](docs/protocol.zh-CN.md#交接摘要)与 `handoff.maxBytes` 准备脱敏 Markdown 草稿，填入客户端「新会话」草稿（已有草稿时提醒确认取消或覆盖）由用户显式提交，不启动目标写者、不迁移队列也不修改源会话。退订不停止任务，订阅也不保活写者；按[空闲回收配置](docs/configuration.zh-CN.md#mogudjson)回收前必须核验原生空闲状态，无法确认时保留写者（fail-closed）。
- **问卷与本机 MCP（`ask_question`）：** Pi、Codex 与 Antigravity CLI 复用 `internal/daemon/backend/questionnaire` 的通用 `Form` 状态机；单一按需启动的 `127.0.0.1:0` `/mcp` 监听校验 `Host`、拒绝 `Origin`、每写者独立 Bearer Token 并在退出时撤销（Pi 与 Codex 保留本机 MCP 注入，Codex MCP 审批仅一次性授权、不透传持久化 `_meta`；Codex 同时支持原生 `item/tool/requestUserInput`，Antigravity CLI 使用原生 ACP `elicitation/create` 且不注入 Mogu MCP）。会话信任、目录信任与 `trustAll` 绝不代答任何后端的普通问卷。
- **数据边界与安全：** Mogu 自有数据仅放[状态目录](docs/configuration.zh-CN.md#状态目录与安全)（`0700`）；`daemon.json`、`token`、`paired-devices.json`（含可冒充 daemon 的验证哈希）、`plugins/config.json`、`daemon-tokens.json` 为 `0600`，所有凭据与哈希绝不进日志或错误。不自动安装扩展、改写 Pi/Codex/Antigravity CLI 设置、复制凭据、代用户登录、扩大权限或默认批准对话框。
- **传输与渲染净化：** 已认证客户端具备 daemon 宿主用户权限，默认仅监听回环地址（或显式私网 IPv4）。TCP 的 `/ws`（`mogu.noise.v1, mogu.rpc.v10`）与 `/pair`（`mogu.noise.v1`）必须走 `internal/secure`，禁止回退明文，禁止因未认证的 `4401` 删除凭据。所有后端与插件文本渲染前必须净化 ANSI 与控制字符。

## 扩展入口

- **新增后端：** 按[新增后端检查单](docs/backends.zh-CN.md#新增后端检查单)在 `internal/daemon/backend/<kind>/` 实现 `driver.Driver`/`Binding` 与能力，在 `backend/<kind>.go` 注册 `backend.Factory`，补齐 `backend/tooldefs/<kind>/tools.json` 与 `drivertest.RunContract` 一致性测试。
- **插件与工具视图：** Lua 插件在 `onLoad` 声明注册，受 100ms 预算与受限标准库约束；声明式工具视图在 `onLoad` 编译固定后由 Go 求值，渲染与读历史不回调 Lua。
- **文档更新：** 遵循单一权威来源，保持中英文双语镜像结构与行内技术标识一致，改动后必跑 `python3 tests/check-docs.py`。

## 验证与提交规范

- **严格沙箱隔离：** 测试只用隔离的 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME` 与假后端（通过 Make 入口或 `tests/e2e-env.sh`），禁止调用真实模型、读取个人会话/凭据或触碰正在运行的外部 daemon。
- **测试纪律：** 行为变化先用最小用例复现再修复；断言可观察结果（投递类需核对顺序、次数与副作用）；保留首次失败证据，禁止削弱断言或盲目重试掩盖问题。
- **按改动精准验证（详见[测试指南](docs/testing.zh-CN.md#验证策略)）：** 核心原则是「改动了什么，就验证什么」，取消逐级扩大与重复验证。
  - 日常开发与提交 PR：运行 `make test`（多笔提交用 `make test BASE=main`，`PLAN=1` 先预览计划与选择原因）。`tests/test-changed.sh` 调用 `tests/test-plan.py --format shell` 自动选择受影响的文档检查、设施自测、Go AST 影响分析（`tests/internal/goimpact`，支持声明级/RPC 路由聚焦、导出符号反向依赖裁剪、`backend/<kind>.go` 桥接隔离、精确 `archtest` 触发、按包 `-race`、安全纯包缓存及改动文件 `gofmt -l`，`NOCACHE=1` 绕过缓存）、单次启动 Web 增量测试（`web/scripts/vitest-changed.mjs` + `MOGU_BOUNDARY_FILES` 边界守卫 + 增量 `vue-tsc`），以及并发隔离的受影响 `e2e/*.spec.mjs`。
  - 定向调试与覆盖：用 `make test PKG=... RUN=...`（按需加 `RACE=1`、`JOBS=1`）定向跑 Go 用例，或用 `E2E=0` / `RACE=0|1` / `NOCACHE=1` 临时覆盖自动选择；压力与高频复跑用 `make test-stress`（`REPEAT=N`）。
  - 全量验证兜底：提交 PR 不强制本地全量验证（PR CI 共用同一套选择逻辑）。仅在改动测试基础设施、发布前、合并到 `main` 后或定时 CI 中运行三阶段零超订的全量 `make verify`（默认 `MOGU_CPU_PROFILE=verify`，按混合核性能排序分配约 3/4 CPU）。
- **AI Agent 日常测试执行规范（详见[测试指南](docs/testing.zh-CN.md#ai-agent-日常测试执行规范)）：**
  1. 默认采用最小充分验证范围（优先 `make test`、`make test PLAN=1` 或定向 `PKG`/`RUN`）。
  2. 已通过且后续改动未影响的检查绝不重复执行。
  3. 不要求每次改动、每个子任务或每笔提交都运行全量 `make verify`。
  4. 按改动风险分级选择单测、集成测试、`-race` 与 E2E。
  5. 多 agent 并行时避免并发执行重复的重型检查或大范围 E2E。
  6. 必要的全量回归（`make verify`）由负责汇总/协调的主 agent 在合适里程碑统一执行。
  7. 新增测试前先检查是否已有等价覆盖，优先扩展现有测试而非新建重复套件。
  8. 避免为显而易见或琐碎实现堆积低价值测试。
- 汇报时如实说明已通过、失败和未验证的范围。
