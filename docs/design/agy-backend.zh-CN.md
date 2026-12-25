# Google Antigravity CLI 作为 Mogu 第三个原生后端

[English](agy-backend.md) · [实施计划与移交提示词](agy-implementation.zh-CN.md) · [后端接入指南](../backends.zh-CN.md) · [会话状态机](session-state-machine.zh-CN.md)

> **状态（历史调研基线）：** Antigravity CLI（`agy acp`）首版已作为同级后端实现（详见[后端接入指南](../backends.zh-CN.md)与[配置与运维](../configuration.zh-CN.md#选择后端)）。关口 M（Mogu MCP `ask_question` 注入）仍保持关闭，其余待实机验收项持续追踪于[遗留问题与验收条件](../testing.zh-CN.md#遗留问题与验收条件)。下文保留实现前的原始调研基线（`485ca40c`、RPC v6、`agy` 1.6.2）。

**决策：选用独立的 Agy Adapter，首选 `agy acp`。可以开始隔离原型，暂不能作为可写后端发布。** 本机已经能通过标准输入输出完成会话操作，但还没有证明能在不恢复写者的情况下读正文、在建会话前提供真实模型路由，以及在长任务或崩溃后可靠结算投递。另有一个独立的安全限制：不能向该版本注入 Mogu 问答服务的 Bearer Token。

本文是技术调研和设计，不是已支持功能清单。基线：Mogu `485ca40c`，RPC v6，2026-12-23 UTC，Linux 本机 `agy` 和 `agentInfo.version` 均为 `1.6.2`。查阅时 Google [发布清单](https://antigravity.google/api/releases.json) 的 `latest.cli` 为 `1.5.30`（2026-12-12）。两者不一致，不推断渠道或向其他版本外推。所有结果均在隔离环境产生，**没有使用真实账户、个人会话、真实模型、用户配置或运行中的 daemon**。

## 证据和复核方式

**来源索引。** 下表中的 G 指 Google 对产品的说明，P 指 ACP 协议允许的交互。P 不代表该产品实现；初始化时宣告了能力也不代表行为已验证。

- G1：[CLI ACP](https://antigravity.google/docs/cli/acp.md)、[详细接入指南](https://antigravity.google/docs/ide/extensions/acp.md)（认证、模式、会话、Steering、Hooks、MCP）。
- G2：[命令与参数](https://antigravity.google/docs/cli/reference.md)、[会话管理](https://antigravity.google/docs/cli/conversations.md)、[无头模式](https://antigravity.google/docs/cli/headless.md)、[SDK 会话](https://antigravity.google/docs/sdk/sessions.md)。
- G3：[模型](https://antigravity.google/docs/models.md)、[模式](https://antigravity.google/docs/cli/modes.md)、[提示与交互](https://antigravity.google/docs/cli/prompting.md)、[权限](https://antigravity.google/docs/permissions.md)、[MCP](https://antigravity.google/docs/mcp.md)、[额度](https://antigravity.google/docs/cli/commands/usage.md)、[压缩](https://antigravity.google/docs/cli/commands/compact.md)。
- P1：[传输](https://agentclientprotocol.com/protocol/v1/transports.md)、[初始化](https://agentclientprotocol.com/protocol/v1/initialization.md)、[会话](https://agentclientprotocol.com/protocol/v1/session-setup.md)、[列表](https://agentclientprotocol.com/protocol/v1/session-list.md)、[配置](https://agentclientprotocol.com/protocol/v1/session-config-options.md)。
- P2：[提示轮次](https://agentclientprotocol.com/protocol/v1/prompt-turn.md)、[取消](https://agentclientprotocol.com/protocol/v1/cancellation.md)、[内容](https://agentclientprotocol.com/protocol/v1/content.md)、[工具与审批](https://agentclientprotocol.com/protocol/v1/tool-calls.md)、[表单](https://agentclientprotocol.com/protocol/v1/elicitation.md)、[子代理](https://agentclientprotocol.com/protocol/v1/subagents.md)、[命令](https://agentclientprotocol.com/protocol/v1/slash-commands.md)。

### 本机探测边界

使用 `bwrap --unshare-all --die-with-parent`，只读映射系统运行库、CLI 和临时测试脚本，清空环境，在临时文件系统里建立空 HOME、工作目录及独立的 `MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME`。网络隔离，仅在同一沙箱内启动合成回环 HTTP 服务。没有把仓库或用户目录映射进去；只检查夹具创建的文件、文件属性和合成标记。以下是可复核的最小启动环境（Linux，缺隔离条件就停止，不要改在真实 HOME 下运行）：

```sh
bwrap --unshare-all --die-with-parent --ro-bind /usr /usr \
  --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
  --ro-bind "$(command -v agy)" /agy --proc /proc --dev /dev --tmpfs /tmp \
  --dir /tmp/home --dir /tmp/work --clearenv --setenv PATH /usr/bin:/bin \
  --setenv HOME /tmp/home --setenv USER probe --setenv MOGU_STATE_DIR /tmp/mogu \
  --setenv PI_CODING_AGENT_DIR /tmp/pi --setenv CODEX_HOME /tmp/codex \
  --setenv LANG C.UTF-8 --chdir /tmp/work /agy acp --disable-telemetry
```

E0 为空环境，E1–E6 在上述断网沙箱内设置非凭据占位值 `GEMINI_API_KEY=offline-placeholder-not-a-credential`（在执行 `/agy` 前由夹具设置），发 `authenticate`。这是验证客户端和本地存储路径的手段，不是生产认证流程。每组重建沙箱；同组重启保留临时 HOME 并重新初始化。每帧一行。E0 跳过第 2 行，只执行初始化和两次无认证请求（第 3、4 行）。E1 以后逐个等待回复，用新建返回的会话 ID 替换 `S`。例外是取消测试：发第 6 行后，在提示仍待决时发第 7 行；通知本身无回复，等请求 6 的终态再关闭。以下是**精简重放序列**，不是一条原始日志：

```text
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{"terminal":false,"fs":{"readTextFile":false,"writeTextFile":false}},"clientInfo":{"name":"offline-check","version":"0"}}}
{"jsonrpc":"2.0","id":2,"method":"authenticate","params":{"methodId":"gemini-api-key"}}
{"jsonrpc":"2.0","id":3,"method":"session/list","params":{}}
{"jsonrpc":"2.0","id":4,"method":"session/new","params":{"cwd":"/tmp/work","mcpServers":[]}}
{"jsonrpc":"2.0","id":5,"method":"session/set_config_option","params":{"sessionId":"S","configId":"thought_level","value":"low"}}
{"jsonrpc":"2.0","id":6,"method":"session/prompt","params":{"sessionId":"S","prompt":[{"type":"text","text":"offline-probe-one"}]}}
{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"S"}}
{"jsonrpc":"2.0","id":7,"method":"session/close","params":{"sessionId":"S"}}
```

- **E0：握手与负例。** `initialize` 返回版本 1，数值和字符串请求 ID 均可；请求版本 999 也返回 1。无认证时 `session/list`、`session/new` 得 `-32000 Authentication required`。仅启动、握手及负例后也有配置和状态文件，不能把启动视为无副作用。
- **E1：新建、配置、命令。** 占位环境的认证返回 `{}`；新建返回 UUID、`models`、`modes`、`configOptions`。指定初始选项数组（计划、低思考）仍得到默认、高思考；另发设置请求才看到变化。本次握手未宣告 `sessionCapabilities.options`；按 P1，查询预设和新建时传选项仅属负例探测，生产客户端此时两者都不得发送。将普通文本换为 `/usage`，不发取消，收到 `agent_message_chunk` 和 `stopReason=end_turn`。换为 `/compact` 时 3 秒内未见结果，但列表已有该标题。
- **E2：顺序与中断。** 一次普通文本请求等 6 秒未收到终态，列表已有标题；另一组在此时杀掉进程，重启仍能回放用户输入。再一组连续两次各发不同文本，分别约 300 ms 后取消并等原请求回复，两次都是 `cancelled`，重启回放两条。**已取消不等于未投递，没收到回复也不等于没写入。**
- **E3：重开、发现、并存。** 新进程先列表，再分别用 `session/resume`、`session/load`、`session/fork`（传原 ID、绝对工作目录和服务器列表），检查回放、关闭和文件变化。单条记录时传无效 `cursor` 仍得到该记录，不证明分页稳定。另测同进程建两个会话，关一个后另一个可执行用量命令；还测到第一个进程尚未关闭已取消的会话，第二个进程仍能加载它。未并发写同一存储。
- **E4：重叠请求。** 同会话间隔约 20 ms 发两条文本，第二条约 50 ms 后发一个取消通知。第一条返回 `end_turn`、第二条 `cancelled`，重启只回放第一条。另一次放宽间隔也观察到这种组合。没有真实模型回复；不能推导第二条被独立接收、排队或丢弃。
- **E5：内容。** 文本加内联微型 PNG 和 `resource` 文本后取消，得到取消终态；回放见用户文本及 `resource_link`，未见图片块或原嵌入正文。不能据此判断模型消费或原始存储是否完整。
- **E6：MCP 标记。** 仅向沙箱内的模拟服务传合成 HTTP 请求头，见下文安全结论；同时测试默认进程和 `--process-per-session`。所有等待时间都是探针预算，不是协议时限。

### 能力矩阵

**实测**只覆盖 E0–E6 观察到的现象；**声明**注明来源；**未验/决策**列给出缺口和开放条件。没有观察到事件不等于实现一定不存在。表内“关闭”是拟议上线策略，不代表 Mogu 已接入。

| 范围 | 本机实测 | 官方声明或标准 | 未验 / 决策 |
| --- | --- | --- | --- |
| 进程与帧 | E0 单行 JSON-RPC 2.0；关闭 stdin 后样例退出码 0，未见 stderr 内容 | G1、P1：stdio 默认，换行分帧；可按会话开工作进程 | 单写者单进程；异常退出、背压、子进程清理需测 |
| 认证 | E0 `oauth-personal`、`gemini-api-key`、`agent-platform`；声明终端认证的样例还有 `terminal-login`。E1 同一临时 HOME 重启后可直接列会话 | G1：复用本地登录，支持交互登录和环境认证 | 真实登录、过期、企业策略未验；仅用已有原生认证，不代登录、退出或保存凭据 |
| 协商 | E0 `loadSession`，会话能力含 load、resume、list、fork、close、additionalDirectories；部分字段同时出现两种命名 | P1：客户端和 Agent 分别协商能力 | 只认支持的版本和明确字段，冲突保守降级；不提供客户端文件、终端、额外根 |
| 扩展 | E0 `_meta.antigravity` 公告 `tier`、`systemPrompt.append`、`autoReview`、`turnUsage` | P1 允许扩展 | 无请求或响应语义实证，不能映射为速度、权限、交接或计费能力 |
| 会话前模型 | E1 `session/options` 返回 `-32601`；E0 `models/list` 同样失败。占位环境中 `agy models` 要求登录 | P1 要求先宣告 options；G2 有模型命令 | 未取得可靠的会话前模型目录；这是建会话阻塞项 |
| 模型与思考 | E1 默认 `gemini-4-neon`、`high`；8 个基础模型，该模型有 4 档；旧字段把档位拼入模型 ID | G1、G3：账户及模型决定可选项 | 用基础模型和原生思考值分开建路由，不硬编码、不拆后缀；其他模型档位须独立验证 |
| 设置变更 | E1 设 `xhigh` 成功；切到 `gemini-3.1-pro` 后只剩 2 档，回到 `high`；再选前者或未知模型均 `-32602`。见 `config_option_update` | P1：`session/set_config_option` 返回选项集 | 重新取整组状态，未确认不发；E2 重开低档变回高档，不能假定持久化 |
| 执行模式 | E1 提供 `default`、`accept-edits`、`plan`；计划模式成功并见 `current_mode_update`。`auto` 不在该组选项中，强设因沙箱或开放条件被拒。旧式 `session/set_mode`、`session/set_model` 返回成功 | G1：另有条件开放的自动模式 | 模式改变授权，非思考等级；首版只接受符合安全策略的默认模式，不自动提升权限 |
| 创建与标题 | E1 新会话已有本地 DB，但 `session/list` 仍为空；E2 发送后列表有 ID、cwd、标题和更新时间，按工作目录过滤有效 | G1：自动更新标题，原生会话有产品边界 | 列表不证明创建失败；未验分页、空会话发布策略和多账号身份 |
| 扫描与冷读 | E0 `session/read`、`session/get_history` 均 `-32601`；E3 `agy conversations list --limit 0` 能列空会话但只有表格元数据 | G2 明示该列表只读；P1 的 load 是恢复并回放 | 未找到可靠只读正文接口，不能把负例当不存在其他路径的证明 |
| 恢复、回放 | E3 恢复同 ID，无用户回放；加载同 ID，在响应前收到 `user_message_chunk`，两者都出现 WAL/SHM；加载后可继续发提示 | G1：换目录会改变命令工作目录，旧扩展会话可能自动导入 | 仅供显式写者恢复；回放不是历史分页、分支证明或送达回执 |
| 关闭与不存在 | E3 `session/close` 返回 `{}`；合成的缺失 ID 的加载、分叉报 `-32002`，恢复报 `-32603`，关闭仍成功 | G1 仅列举部分缺失错误，其他产品会话也可能报未找到 | 不能用一次错误或关闭成功认定数据缺失、删除或空闲 |
| Fork、改名、删除 | E3 分叉得到新 ID；E0 `session/set_title`、`session/delete` 返回 `-32601` | G1：分叉后可直接发提示，也可按特定助手消息分叉 | 与 Mogu 按用户轮次、持久独立子会话且无活绑定的要求不同；先仅索引别名、隐藏 |
| 普通发送与 ACK | E2 只见状态、持久输入或最终结果，未见独立早期 ACK、稳定轮次 ID 或操作幂等键 | P2：`session/prompt` 的结果描述本轮停止原因 | 真实首块、失败及终态时序未验；写成功、标题、回显、用量都不是 ACK |
| 取消与空闲 | E2 无 ID 通知 `session/cancel`，原请求返回 `cancelled`；请求待决时 CLI 表格也曾显示 idle。E0 `session/status` 未找到 | P2 要处理尚未答复的审批并终止当前轮次 | 取消不是撤回输入，未证明后台工作停止或可释放存储；禁止用列表状态回收 |
| Steer | E4 有重叠结果；E0 `session/steer` 未找到 | G1：运行中再发提示是引导当前轮，不是独立方法 | 未验归属、顺序、取消范围、是否推进新轮；关闭 `Steer` |
| 普通输入 | 未观察到可靠锁定原生轮次的证据 | 重叠提示不能保证另起一轮 | `next` 由 daemon FIFO 调度 |
| 流式、思考、计划 | E1 用量命令有助手文本块；没有真实模型思考或计划流 | P2：`agent_message_chunk`、`agent_thought_chunk`、`plan` | 只投影实际收到且能归属的公开内容，不能由思考档位推断可见推理 |
| 工具、结果、Diff | 未取得真实工具调用或补丁样本 | G1 说明编辑以差异展示；P2：`tool_call`、`tool_call_update`、内容和位置 | 按工具 ID 累积、区分失败与完成；差异仅展示，不访问路径或应用补丁 |
| 图片、音频、资源 | E0 `promptCapabilities` 宣告 image、audio、embeddedContext；E5 仅验证请求与部分回放 | P2 定义内容块 | `Images` 待模型、大小、上下行与历史测试；不扩展音频/文件上传，不跟随 URI |
| 审批与信任 | 未触发真实审批 | G1、G3：本机规则先行；P2：`session/request_permission`，选项含一次性与持久化语义 | 只接受能准确表达的一次性授权，其他取消；不声明目录信任，不透传持久决定 |
| 问答 | 未触发真实问题 | G1：支持表单时原生表单，否则聊天；P2：`elicitation/create` | 不解析聊天猜问卷；先不宣告表单或 URL 能力，单独验收多题和取消 |
| MCP | E6 `mcpCapabilities.http=true`，可发现模拟工具，请求头标记却进入原生文件 | G1：stdio、Streamable HTTP、会话隔离，称不保存进历史或分叉 | 没有真实 `tools/call`；不调用 `IssueMCP`，不得把令牌放入参数、环境或原生配置绕行 |
| Worker 与工具开关 | E1 命令中见 `swarm`，没有子任务事件和禁用生效证据 | P2 有子代理规范，不保证产品支持 | 不伪造 Worker 批次、用量或可执行动作；不发布可禁用工具名 |
| 命令 | E1 `available_commands_update` 含 `usage`、`compact`、`plan` 等；用量命令可返回文本且空会话仍未列出 | G1：部分斜杠命令可用，用量查询不消耗模型轮次 | 发现不等于可安全执行；先关闭 `Commands`，避免普通输入绕过控制 |
| 上下文、费用、额度 | E1 `usage_update` 样例 `used=0,size=1048576`；用量文本说明 API key 方式无法查看账户额度；`agy usage --json` 占位环境要求登录 | G2、G3：独立额度命令，账户类型有差异 | 上下文快照不是本轮计费或套餐；未验调用数、缓存、价格、重置时间，缺失不填零 |
| Compact | E0 `session/compact` 未找到；E1 斜杠形式超出等待预算 | G3：上下文总结；G2 的磁盘压缩是另一种操作 | 无开始、结束、历史稳定证据；关闭 `Compact`、`CompactInstructions` |
| 多会话与多客户端 | E3 两种进程模式均能开两会话；第二进程能加载相同会话 | G1：默认单进程，可分会话工作进程 | 不假设原生互斥。TUI/Web 同时订阅、抢答、重连、手动外部写入的行为未验 |

### MCP 安全结论

E6 传入一个 `type=http` 的临时服务器，地址为沙箱内 `127.0.0.1` 随机端口的 `/mcp`，`headers` 中只有用于定位的 `Authorization: Bearer offline-marker`。记录匹配与否，不接收真实凭据。观察到 `server/discover`、`initialize`、`notifications/initialized`、`tools/list`、`notifications/roots/list_changed` 等消息，请求头与合成值匹配，Host 含正确端口、无 Origin。模拟服务只返回发现信息；这不等于通过了 Mogu 服务的实际鉴权、调用和撤销测试。

| 检查点 | 搜索完整合成头值的结果 |
| --- | --- |
| 刚完成新建；对照组不发普通提示或只执行用量命令 | 采样时在临时 HOME 中未检出 |
| 发普通提示并取消，关闭前 | 会话的 `.db-wal` 中检出 |
| 关闭并退出 | `.gemini/antigravity-cli/conversations/<id>.db` 中检出 |
| 重启，不再提供服务器，恢复、加载、分叉 | 原库仍有；分叉子库也有。两种进程模式均复现 |

这证明**字节持久化及复制**，不证明用户可见消息包含请求头、服务会被重新连接或真实凭据已泄漏。G1 的会话隔离说明不能替代“不落盘”的安全要求。短期令牌和退出撤销只能缩小风险，不能消除记录。首版传 `mcpServers: []`；这也不会禁用用户原有 MCP、插件或工作区与全局 Hooks。未来先取得修复或独立审计过的不传秘密方案，再复测成功、失败、取消、崩溃、日志、备份和分叉。不能为了问答降低本机服务的 Host、Origin 或每写者授权要求。

## 架构决策

```text
TUI / Web / third-party  <------ Mogu RPC v8 ------>  mogud
  session actor / route_* / catalog / execution.Controller
                        | driver.Driver + driver.Binding
         +--------------+----------------+-----------------+
         |                               |                 |
       Pi RPC                   Codex App Server       Agy Adapter
                                                         |-- cold reader (blocked)
                                                         `-- stdio JSON-RPC -> agy acp
```

选择官方 ACP，原因是会话身份、双向请求、配置及取消在同一协议中。无头 `stream-json` 有独立事件和用量格式，不是 ACP，也没有证明能补上冷读和回执；不作失败后的第二发送路径。不解析交互终端、不借道 Pi 或 Codex，不先抽公共 ACP 后端。将来出现第二个实现且语义相同，再考虑提取纯帧编解码。

### 与两个既有适配器的差异

| 合同 | Pi | Codex | Agy 方案 |
| --- | --- | --- | --- |
| 存储与身份 | 原生会话文件、分支、文件身份与草稿证明 | 原生线程和 rollout 历史 | 原生会话 ID 与已核实的存储命名空间；不能把标题或列表当正文 |
| 发送与结算 | 原生命令回执、无键开始/结束、独立空闲检查 | 原生轮次 ID、可处理迟到轮次回执 | 目前只有请求级终态样本；不能复制任何一方的证明策略 |
| 操作能力 | 顺序输入、命令、压缩等 | 引导、分叉、压缩等 | 首期目标只有顺序文本和中断，其余逐项取证 |
| 交互与展示 | 原生扩展对话、可选 Worker 插件 | 原生审批、协作展示、按写者接入问答 | 反向请求需准确关联；通用工具展示优先，暂不注入问答服务 |

对照源码：[Pi 策略](../../internal/daemon/backend/pi/capabilities.go)、[Codex 策略](../../internal/daemon/backend/codex/capabilities.go)、[执行控制器](../../internal/daemon/execution/controller.go)、[驱动契约](../../internal/daemon/driver/driver.go)。平级指遵守相同的所有权、生命周期和错误语义，不指公开同一组按钮。

### 模块、进程和所有权

- **装配。** 将来只在 `internal/daemon/backend/agy.go` 注册 `backend.Factory`；实现放 `internal/daemon/backend/agy/`，描述文件放 `internal/daemon/backend/tooldefs/agy/tools.json`。未通过基础门槛前不链接生产工厂。显式配置实例，不设隐式默认和自动探测。配置阶段只校验本地路径和受限参数，不启动、不登录、不改设置。避免危险免审批选项、内部工作模式、重定向存储或日志的任意参数。保持原有默认实例，检查工厂排序对初始化菜单的影响。
- **进程。** 一个 `Binding` 持有一个 `agy acp` 子进程和一个会话；先用默认进程模式，无需另建共享进程池。独立的读泵、串行写入、请求表、反向请求分发和有界事件队列；限制帧和累积大小，不能假设默认扫描器足以容纳媒体。区分方法、通知、结果和错误，两个方向的 ID 空间独立；同一响应最多消费一次。未知通知忽略，未知请求明确拒绝，畸形数据、缺失路由、事件溢出不能当成功。持续排空 stderr，只输出脱敏的错误分类。
- **生命周期。** `Open` 校验绝对工作目录、版本、认证和必要能力。创建只发一次新建；续写按精确身份及原目录恢复。需要回放时从请求发出前就收集，直到加载响应，单独处理，不重播通知、工具、问答或记账。所有事件绑定 `Source{Key,Epoch}` 和单调 `Seq`，旧代不污染新写者。`Close` 幂等，取消待处理请求、按序关闭会话和标准输入、等待并回收进程树，关闭事件流；在 `ExecutionPolicy` 中先保留 `RetainOnEOF` 并设 `FenceCleanupFailure`；超时或 EOF 不证明可再次发送。退订不停止执行，订阅不保活，空闲证据不足保留写者。
- **边界。** 代理自带权限、Hooks 和已有服务器可能执行工作区代码。启动是有副作用的操作，后台目录扫描、预览、历史和健康检查不能偷偷创建会话。生产只支持用户自行配置并明确启用的本地环境；不自动安装、迁移、放宽权限或代答。协议细节、模型提供方和版本兼容只在适配器内。

### 历史、发现和交接

[索引策略](../../internal/daemon/driver/index.go)默认只认精确键。拟以 `NativeKey{Kind,Namespace,ID,Discriminator}` 表示已核验的原生存储和会话，ID 按不透明值处理。先验证固定数据根、别名、不同账户及不同安装是否指同一存储；不能用实例显示名、工作目录、进程或临时连接代替命名空间。统一通过 `Driver.Namespace` 提供稳定作用域，不能判定时返回空值并在写路径拒绝。单 daemon 内按原生键排他，不加跨进程锁，不承诺和外部 CLI 同写安全。

1. **发现不等于读取。** `Discover` 只交元数据和翻页游标；验证作用域、cwd、稳定分页、去重和部分失败。`session/list` 可能需要认证，且启动有副作用。必须证明扫描安全后才可选用；否则 `ErrUnavailable`，不能给成功空页。扫描器并不只扫描就绪实例。仅确定同一存储的对象确实缺失才可报 `ErrNotFound`。
2. **冷读是准入条件。** `ReadHistory` 需要真实父链、稳定记录 ID、`Span` 的 `(After, Through]`、前缀 `Fingerprint` 及压缩状态。优先寻求官方只读导出或独立读取接口；SDK 的 Conversation API 面向自己的保存目录，未证明能无副作用读 CLI 历史。夹具中观察到 SQLite 的 `steps`、`trajectory_meta` 等表，只说明存储形态。没有公开兼容保证，且当前架构把 SQLite 依赖限制在索引及装配边界，不能直接在后端导入、借 catalog 读原生库或调用外部 SQL 命令规避限制。若未来仅能读私有格式，须另审依赖边界、版本与 WAL 一致性，不能在本方案内先做。
3. **不能降格为假历史。** 禁止冷读启动或恢复写者，也不能把复制库后启动写者、把回放存进 Mogu、按文本拼接、空历史或列表标题当替代。`openLogical` 冷开失败会进入 `history_unavailable` 并影响订阅、历史和续写；新会话能暂时提交不说明能重开。仅实时、不可恢复模式需要单独的产品和通用生命周期设计，本方案不引入。
4. **创建和变更。** 复用 `BeginClientCreate`、`CommitCreate` 和精确身份校验。仅确定未尝试创建才报 `ErrCreateNotWritten`；新建已发而 ID 丢失或确认设置失败时，保留可用身份证据和创建围栏，查原 `creationId`，不按时间、标题或目录猜绑定。没有可靠草稿契约不实现 `DraftStore`；不声明文件定位、原生变更、删除、批量删除、实时改名或 `Forker`。
5. **显式交接只准备独立草稿。** [交接入口](../../internal/daemon/native_handoff.go)按接口存在性授权。源端需 `PublicHistory`、可信冷历史或空闲写者的 `ReadLiveHistory`，只选分支认证后的公开人类与助手文本；`session.handoff` 严格只读，绝不启动目标写者或提交提示词。核验通过前保持源端导出关闭，不能加空实现。以后复用[交接摘要](../protocol.zh-CN.md#交接摘要)的脱敏规则与 `handoff.maxBytes`。绝不复制思考、凭据、原生工具状态、写者或完整历史。

### 模型路由和发送前检查

[路由目录](../../internal/daemon/route_catalog.go)统一由冷态 `Driver.Models`（返回 `[]driver.RouteModel`）与可选 `LiveCatalog` 两层入口驱动，按实例、作用域、提供方、模型生成不透明路由；实现 `LiveCatalog` 后查询失败绝不静默回退冷目录。冷态优先验证官方可机器读取的模型来源；若只有文本命令则需先证明格式、权限、默认值和版本边界，失败不可返回猜测结果。不能为选择器暗建会话，也不把离线样例或缓存当授权。没有可信冷目录时不发布可选路由；已创建写者的动态目录无法解决首建问题。

在同一写者串行应用模型、重新取可用档位、设置思考并验证实际值；必要时再次检查模式。以返回的 `configOptions` 整组替换状态，处理配置推送与回复竞态；缺字段、静默回退或变化时停止本次输入，不能用默认值悄悄继续。核验后才调用 `Input.ConfirmSettings`（若提供），保持这条输入已冻结的路由不变。未证实的速度分级和模式不映射到通用选项。`Capabilities` 是实例上限，仍需与实际模型、当前写者接口、所有者及会话动作求交集。

### 投递、停止和恢复

[派发](../../internal/daemon/route_send.go)、[回执](../../internal/daemon/route_receipt.go)、[事件](../../internal/daemon/route_writer.go)和[结算](../../internal/daemon/route_settle.go)必须作为一个整体验证。每个写者至多一个未完成的普通提示。`operationId` 是 Mogu 的幂等键；JSON-RPC ID 只在当前连接关联请求；会话 ID、工具 ID、原生轮次 ID 和历史游标各有不同作用。

| 观察 | 适配器应报告或保留的状态 |
| --- | --- |
| 校验失败、已关闭、能证明提示一个字节都未写 | `NotWritten`；设置本身若已改变也要作废旧确认 |
| 原生明确拒绝且证明未接收该提示 | `Rejected`；不是把全部 JSON-RPC 错误一概当拒绝 |
| 部分写、写完无证据、超时、断流、取消后不明 | `Unknown` 和 `ErrDeliveryUnknown`；不重发，不猜测成功，保留围栏 |
| 有明确原生接收且有可验证的轮次生命周期 | 才允许 `Accepted` 和 `Started`；`Handled` 只表示确实无轮次的同步完成 |
| 只有请求级停止结果 | 不能直接套用上述三种分派；见下方备选方案。`end_turn` 不是所有操作都成功的证明；`cancelled`、`refusal`、`max_tokens`、`max_turn_requests` 分别保留中断、拒答和限额语义，未知原因不报正常完成 |

**现有路径优先。** 先查明是否存在原生 ACK、稳定轮次标识和结束事件。无键路径 `UnkeyedTurns` 要求同代已准入的 `TurnStarted`、`TurnEnded` 和独立 `ConfirmIdle`，结束可以早于回执；终态结算统一依据结构化 `Event.Outcome`（`TurnCompleted`、`TurnFailed`、`TurnInterrupted`，或证据不足时 `NoTurnEvidence` 落为 `accepted` / `terminal_unknown`），不依赖事件 `Text`。`LateTurnReceipt` 依赖真实非空原生 ID。不得用本地写入伪造开始、用请求 ID 伪造轮次、用空闲定时器、最后一个块或终态替代独立证明。

**若只存在请求终态。** 现有 `SendAdmitted` 在派发处有两分钟预算；等整轮可能拖住提交、压住未确认展示或错过长任务。不能简单延时，也不能拿 `Handled` 当普通轮次。若有上游保证和实测能把最终响应唯一关联到一个已执行的提示，另审一个很小的中性扩展：可选的请求终态接口，按写者代际和操作号返回一次结构化结果，分开记录“确已受理”和“执行结果”。派发等待与长轮次观察分离；未有证据前账本保持 `send_attempting`，允许客户端按原 ID 查询，不能在提交超时时撤销观察者。终态经现有单写者校验和账本 CAS，先持久化接受再结算；崩溃在两次落账之间仍按接受后终态不明处理。迟到、重复或跨代结果不得解除其他操作的围栏。若要展示接受前的进度或问答，必须有独立的当次请求关联，不能把展示当 ACK。**这是待评审设计，不是已有接口。** 没有足够证据则阻塞，不引入备用发送通道。

**停止和回收。** 用 `WriteBarrier.SendWritten` 在写尝试完成或确认未写时释放写屏障，再等待回复。`StopChecked` 校验当前目标与代际；取消仅针对该会话的当前提示，同时取消待决审批。停止请求成功不结算；禁止旧取消穿透至下一轮。分别证明前台可接下一轮、没有后台工作而可 `ConfirmRelease`、历史已稳定和重启后可对账。若原生可能有后台工作，必须在绑定上实现 `BackgroundIdle` 并在未知时返回否，否则控制器会把前台空闲当成可释放。没有这些证明就不放行相应动作，尤其不能让 `CheckNext` 缺省通过来绕开未知状态。

**重启。** `RecoverOperations` 将已登记或排队但未派发的操作记为 `interrupted_unsent`，`send_attempting` 转 `unknown`，已接受未结算保留 `accepted` 和 `terminal_unknown`。客户端查 `operations.get`，人工确认不等于原生空闲。[原生对账](../../internal/daemon/turn_reconcile.go)需要 `IdleProver` 及可信的 `BranchEvidence` 或 `ReceiptEvidence`；后者还需要落账的原生轮次 ID 和 `TurnEvidenceReader`；没有就保持尾部栅栏（`operations.tail_fenced`），不按文本、时间或“列表 idle”消账。账本和会话索引不存对话正文。

### 展示、交互和客户端

- **流与工具。** 将 `session/update` 的文本增量按消息与块次序汇成有界 `LiveFrame`，或发有原生归属的 `DisplayUpdate`；不把增量当累计值、不把快照累加。按稳定工具 ID 合并局部状态、参数、结果、位置和差异，未知工具保留安全摘要；子任务用 `ParentToolID` 隔离，无证据不生成 Worker 卡。用现有 `StateUpdate` 投影工作状态、模型和上下文快照，原生标题变化走 `NameUpdated`，不覆盖人工别名。`HistoryStable` 仅凭权威读回。过滤敏感字段、ANSI 和控制字符，限制图片和大结果，工具模板只消费投影字段，不转发原生信封、隐藏思考或原始路径内容。
- **审批。** 读泵不能等待用户回答。反向请求按来源、代际、请求、工具和当前轮次保存一次性映射，经 `ApprovalRequested`、`Responder`、`ApprovalEnded` 和 `route_dialog.go` 处理。只回传当次明确提供的选项 ID，不凭标签猜授权；不开放永久允许或永久拒绝。当前 `interaction.go` 会拒绝缺 `TurnID` 的请求，`CanApproveOnce` 又可能触发可信目录代答。无可靠轮次关联时先明确取消；如需中性请求关联，与终态扩展一起评审，不能捏造原生轮次。取消、超时、失联与双客户端抢答只产生一次有效响应。
- **问答与命令。** 原生表单、聊天问题与本机 `ask_question` 是三条不同路径。表单能力须能无损表达必填、选择、自由文本和拒绝，再复用问卷泵；不可打开外部 URL。未通过 E6 安全门槛时禁用本机注入。命令是动态目录，还需权限和副作用分类；先拦截未验证的命令形输入，尤其是可能被原生解释为命令的普通文本、粘贴和交接内容，不在聊天流偷偷执行控制操作。
- **多端。** [公开协议](../protocol.zh-CN.md)保持 v8。TUI 与 Web 从同一 actor 订阅快照和增量，不各起进程，不读主机文件。以所有者的 `availability`、`readOnly`、`actions`、`intents` 和实际模型能力控制界面，切换待选实例不改变历史所有者。全零能力并不关闭基本 `next` 和 Stop；TUI 对缺失意图还有回退，服务端必须拒绝不合法请求。断线重连先恢复订阅和查询原操作，不能自动再发。没有新公共字段需求；将来确需通用模式或临时会话语义，先单独设计，同步 Go、双语协议索引和 Web 类型，不兼容才升版本。
