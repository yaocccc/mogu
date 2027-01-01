# Mogu 开发指引

`mogud` 管理原生编程 agent 和会话。TUI（`mogu`）与 Web 都是公开 WebSocket 协议客户端。

模块速查：[internal/daemon/AGENTS.md](internal/daemon/AGENTS.md)（服务端核心）· [internal/tui/AGENTS.md](internal/tui/AGENTS.md)（终端客户端）。

## 改动前查阅

| 改动 | 先读 | 代码入口 |
| --- | --- | --- |
| 包依赖、后端边界 | [模块与依赖边界](docs/architecture.md#模块与依赖边界) | `internal/archtest/`、`web/tests/backend-boundary.test.ts` |
| 会话、派发、交接、回收 | [会话模型与投递账本](docs/architecture.md#会话模型与投递账本) | `internal/daemon/` 下的 `execution/`、`catalog/`、`handoff/` |
| 回执、迟到 ACK 与查账 | [路由提交](docs/protocol.md#路由提交) | [daemon 回执处理](internal/daemon/route_receipt.go) 与 [投影](internal/daemon/receipt_projection.go)；[TUI](internal/tui/operations.go)、[Web](web/src/stores/sessions.ts) |
| 文件预览、Git 工作树 | [文件预览](docs/protocol.md#助手回复中的文件预览)、[Git 工作树](docs/protocol.md#git-工作树) | [fs_preview.go](internal/daemon/fs_preview.go) → [preview/](internal/daemon/preview/)；[worktrees.go](internal/daemon/worktrees.go) → [worktree/](internal/daemon/worktree/) |
| 历史窗口与展示 | [订阅与历史](docs/protocol.md#3-订阅并跟随) | [窗口与补水](internal/daemon/history.go) → [展示规则](internal/daemon/transcript/)；[TUI](internal/tui/history_window.go)、[Web](web/src/features/transcript/) |
| 侧栏排序与分组 | [侧栏](docs/guide.md#侧栏) | [TUI 投影](internal/tui/sidebar_projection.go) → [纯规则](internal/tui/sidebar/)；[Web 投影](web/src/features/sidebar/projection.ts) |
| 后端适配 | [后端接入指南](docs/backends.md)、[新增后端检查单](docs/backends.md#新增后端检查单) | `internal/daemon/driver/`、`internal/daemon/backend/factory.go` |
| 协议、加密传输、Web 类型 | [协议索引](docs/protocol.md#协议索引)、[协议同步流程](CONTRIBUTING.md#架构与边界) | `internal/proto/`、`internal/view/`、`internal/secure/`、`web/src/protocol/` |
| MCP、问卷、子会话 | [本机 MCP](docs/architecture.md#本机-mcp-服务ask_question)、[子会话归属](docs/architecture.md#子会话归属) | `internal/daemon/` 下的 `mcp/`、`delegate_tools.go`、`backend/questionnaire/` |
| Lua、工具视图、Worker、通知 | [插件](docs/plugins.md)、[工具视图](docs/tool-views.md)、[通知](docs/notifications.md) | `internal/daemon/` 下的 `plugin/`、`toolview/`、`backend/tooldefs/`；[插件示例](examples/plugins/) |
| 配置、配对、额度 | [配置与运维](docs/configuration.md) | `cmd/mogud/`、`cmd/mogu/`、`internal/daemon/file_config.go`、`internal/daemon/pairing.go`、`internal/daemon/usage.go` |
| 终端与浏览器 | [使用指南](docs/guide.md)、[Web 开发](web/README.md#开发与验证) | `internal/tui/`、`web/src/`、`web/tests/` |
| 测试与发布 | [测试指南](docs/testing.md)、[贡献指南](CONTRIBUTING.md) | `Makefile`、`tests/`、`web/scripts/e2e.sh`、`.github/workflows/ci.yml` |

## 必须守住的边界

- **客户端**不启动 daemon 或后端，不直接读取 daemon 主机文件，不绕过公开协议。标签、草稿、选模偏好与展示状态留在客户端。
- **后端**和模型提供方特有逻辑只放在 `internal/daemon/backend/`。其他生产代码不硬编码后端或提供方名称，只按能力和接口判断。新增包或跨包依赖先核对架构守卫；新增后端须通过 `drivertest.RunContract`。
- **协议**以 `internal/proto` 和 `internal/view` 为准。改动时同步中英文协议与索引，运行 `go generate ./internal/proto`，按需更新 `web/src/protocol/types.ts` 的 RPC 和事件映射。不兼容变更提升 `proto.Version`，握手拒绝版本不符；同版本忽略未知字段和事件。
- **会话**由单一后端实例持有，原生会话最多一个写者。每个状态目录只运行一个 daemon，不加跨进程会话锁。正文归原生后端，索引不存正文、不拼接历史。冷读不启动写者；退订不停止任务，订阅不保活写者，无法确认原生空闲时不回收。
- **投递**超时不等于未送达。结果未知时按原 `operationId` 查回执，严禁自动重发。不得把现有会话改投其他实例。跨实例交接用只读 `session.handoff` 生成脱敏草稿，覆盖已有草稿前先确认，由用户显式提交。
- **子会话**用 `delegatedBy` 记录直属关系，与分叉来源 `parentLogicalId` 分开。只允许一层，不得脱离。服务端核验直属关系；子会话的派发工具仅限向父会话回报的 `send_message`，中断必须匹配当前派发的 `operationId`。
- **存储**遵循[状态目录与安全](docs/configuration.md#状态目录与安全)。拒绝损坏的索引。1.0 前不做旧格式迁移或协议回退；保留原生历史读取和防重投递账本，破坏性变更前先做一致备份。
- **授权**：不得自动安装扩展、改写后端设置、复制凭据、代登录、扩大权限或默认批准。信任设置不能代答问卷，工具审批不等于提交答案。
- **本机 MCP** 仅监听回环地址，校验 `Host`、拒绝 `Origin`，按写者授权并在退出时撤销。Codex 的 MCP 审批仅限一次；Antigravity CLI 在满足[验收条件](docs/testing.md#遗留问题与验收条件)前不得注入 MCP。
- **传输与渲染**：TCP 的 `/ws` 和 `/pair` 必须经 `internal/secure`，不回退明文，不因未认证的 `4401` 删除凭据。凭据和认证哈希不得进入日志或错误。渲染后端与插件文本前净化 ANSI 和控制字符。工具视图在 `onLoad` 编译，读历史与渲染不回调 Lua。

## 验证

- 通过 Make 入口或在独立 Bash 中加载 `tests/e2e-env.sh`，隔离 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME`。只用假后端，不调用真实模型、不读个人会话或凭据、不干扰外部 daemon。
- 行为变更先用最小用例复现。断言可观察结果，投递还要核对顺序、次数和副作用。保留首次失败证据，禁止削弱断言或盲目重试。
- 运行 `make test`（多笔提交用 `BASE=main`，`PLAN=1` 仅预览）。除根 README 外，每个双语主题用一份 Markdown，中文在前，页内切换语言；保持双语结构和技术标识一致，确保执行 `python3 tests/check-docs.py`。按[验证策略](docs/testing.md#验证策略)选择检查，不重复运行已通过且无相关变化的检查。如实报告通过、失败和未验证范围。
