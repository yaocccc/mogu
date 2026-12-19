# 固定区

# 维护者的决定（与 AGENTS.md、CONTRIBUTING 冲突时以这里为准）
- 1.0 之前不考虑向后兼容：不保留旧数据格式、旧协议行为、旧客户端回退，不写迁移代码。
- 所有后端同级。后端抽象为一个标准接口：一组必选核心，加上由后端声明的可选能力。mogud 核心（internal/daemon 中 backend/ 以外的部分）、TUI、Web 只读能力声明，不出现针对特定后端或特定模型提供方的代码。特定的部分全部放在 internal/daemon/backend 这一层。
- 不写设计文档（TASK.md 是工作文档，不在此列）。用户文档只做两件事：删除描述已删行为的段落；同步到 tests/check-docs.py 通过。例外：每个阶段都要在 CHANGELOG 里记录本阶段的破坏性变更，以及用户升级时必须做的事；新增的命令或选项要在使用手册里有最小说明。
- 以下不属于兼容，不得删除：防止提示词重复发送的投递账本（回执与结算）；对 Pi、Codex 原生历史文件的读取；破坏性变更前的备份。

# 编排规则
- 按阶段 1 到 6 的顺序执行，从进度表里第一个未合并的阶段继续。
- 每个阶段：从最新的 main 新建分支 phase-N/<简短名字>，在独立的 git worktree 里工作，所有提交在分支上。
- 阶段 0 的合并条件：git diff --check 和 tests/check-docs.py 通过，固定区与维护者给出的原文一致。不要求其他测试。
- 阶段 1 至 6 的完整门槛：在待合并的最终提交上运行 make test、make test-race、tests/check-docs.py、npm --prefix web test、npm --prefix web run e2e。浏览器测试使用与 CI 相同的并发配置（MOGU_CPUS=2）。并入 main 的最新提交后要重跑。
- 门槛中出现失败用例时，先归因。在本分支和本阶段的分支起点上分别单独重跑该用例：Go 用例 -count=20，再加 -race 跑 20 次；浏览器用例按文件、单并发跑 5 次。归为三类：
  - 回归：起点全部通过，本分支出现失败。必须修复。
  - 基线不稳定：起点上也出现失败。记入 TASK.md 的"其他问题"，写明复现命令、失败率和错误摘要。
  - 无法复现：两边全部通过。同样记入"其他问题"。
  - 例外：失败用例所在的包，或它直接测试的代码，被本阶段修改过，而又无法证明起点上也会失败的，按回归处理。
- 合并条件：该阶段的验收项全部满足；最终提交上没有未修复的回归；每个失败过的用例都已归因并记录；最近一次完整门槛运行中，除了已归为基线不稳定或无法复现、并且在本分支单独重跑全部通过的用例以外，其余全部通过。
- 对基线不稳定和无法复现的用例：可以为归因而重跑和阅读代码，每个用例的排查不超过 30 分钟；不得在本任务内修复，不得跳过、禁用、删除，不得放宽断言或超时。有明确授权的除外。
- 合并提交标题写成"阶段 N：<内容>"。不要强推或改写 main 的历史。是否推送远端按 CONTRIBUTING；没有约定就不推送。
- 一个阶段合并之后才能开始下一个。合并条件不满足时停下并报告，不要带着失败进入下一阶段，也不要为了通过而删除或放宽测试。
- 下文的事实和数字来自对提交 2c3df0d 的只读审查，审查者没有编译或运行过代码。以当前 main 为准，不一致之处记进工作区。
- 范围只限这六个阶段，途中发现的其他问题记进工作区，不要顺手修。

# 必须停下来问我的三种情况
1. 阶段 3 中，某项直连 Pi 路径的功能无法抽象成标准事件或标准能力。不要自行删除功能，也不要在核心或客户端里加后端判断来绕过。
2. 任何阶段需要删除"不得删除"清单里的东西，或者不确定某段代码是否属于投递账本。
3. 出现以下任一情况：
   a. 同一个回归在修复后再次运行门槛仍然失败，连续两次。互不相关的基线不稳定或无法复现的失败不计入。
   b. 同一个用例在本阶段的完整门槛运行中第三次失败，不论归为哪一类。
   c. 本阶段的完整门槛已经运行 5 次，仍未满足合并条件。
停下前先把情况写进工作区的"待我决定"，再报告：停在哪个阶段、原因、你看到的选项和各自的代价。

# 阶段 1：改规则，删除旧数据路径和死状态
1. 先改规则并单独提交：把 AGENTS.md、CONTRIBUTING.md、CONTRIBUTING.zh-CN.md 里"协议只增不改""旧版混合历史保留可读"及其他要求保留旧行为的条款，改成上面的决定。
2. 删除旧版混合历史：旧式转移写入方；混合历史的读取与续写；分段、转移、turn_targets 相关的表、列和读写代码；时间线成员读取；只为它们存在的字段、谓词和错误原因。docs/design/compat-inventory.zh-CN.md 的 P1、P2 和第 3 节可作线索，以代码为准。
3. 索引 schema 只留一份当前基线的建表语句，删除所有升级步骤和旧 DDL。打开版本不符的索引时不迁移：先备份；能从原生历史重建索引就重建，否则拒绝启动并给出明确提示。
4. 删除旧磁盘格式和旧位置的支持（盘点文档 P7）。
5. 删除死状态：docs/design/session-state-machine.zh-CN.md 拆分方案里 A 步的不可达状态和 B 步的冗余标志，逐项核实后删。
6. 只验证已删行为的测试一并删除；仍在保护现行行为、只是借旧夹具造数据的测试要改写，并确认原先防住的故障仍有覆盖。
验收：索引里不再有上述三张表；记录 handle 和 routeState 字段行数、非测试 Go 代码中 "legacy" 次数的前后对比。

# 阶段 2：删除旧协议面，折叠能力开关
1. 提升协议版本，版本不符的连接在握手时直接拒绝。
2. 审查时协议有 14 个能力开关。让它们全部成为新版本的基线：删除服务端按是否协商分叉的代码，删除 TUI、Web、examples/client 里的回退分支。协商机制保留，列表清空。
3. 删除：未协商客户端的文件协议保护（P3）；TUI 和 Web 都不调用的旧 Pi 方法（P4，先列出两个客户端实际调用的方法再删）；无窗口全量订阅（P5）；协议残留字段（P6）；quota 与 planUsage 的迁移 ID；插件面板对旧客户端的文本回退；旧 Lua 接口的迁移错误提示。Web 侧边栏对旧设置里 'todo' 的迁移特判（web/src/features/sidebar/sections.ts）。
4. 盘点文档 P10 列出的"名叫 legacy 但属于现行行为"的标识符，改成准确的名字，只改名不改行为，单独提交。
5. 同步 examples/client 和 web/src/protocol/types.ts。
6. 索引的显式重置入口。阶段 1 之后，版本不符且含数据的索引会让 mogud 备份后拒绝启动，目前没有被支持的继续方式：手工删除索引也会因为'索引缺失但备份存在'再次被拒。增加一个由用户主动执行的重置入口（命令或选项的形式按现有命令行风格决定）：要求该状态目录上没有 mogud 在运行；先生成持久的一致备份，备份失败则不做任何改动；然后建立新的空索引，使 mogud 能正常启动并从原生历史重新发现会话。它不从旧索引导入任何数据，不是迁移。它绝不自动执行，需要用户明确确认，执行前列出会丢失的内容（逻辑会话 ID、仅存于索引的名称、归档状态、所选模型与思考级别、父子关系、未结算回执）。版本不符时的拒绝启动报错要指明这个入口。测试：非空的旧版本夹具先被拒绝启动，重置后可以启动，备份存在且与原索引一致；mogud 运行中执行重置被拒绝。
验收：非测试代码里不再有针对旧客户端或旧协议版本的回退，剩余的 "legacy"、"compat" 字样逐条说明；协议方法表与文档检查一致。

# 阶段 3：抬高标准接口，让 controller 路径上的 Pi 与直连路径对等
背景：Pi 有两条执行路径。直连路径是首个 Pi 实例，由 handle 上的 Pi RPC 客户端直接驱动，原始事件由 session 包归并成视图。controller 路径是其他 Pi 实例，经 backend/pi 的 driver.Binding 和 execution.Controller，与 Codex 同一套代码。审查认为后者明显弱于前者：实时流只有正文增量和工具起止；没有命令列表、撤回排队、按条目分叉、子会话转录；回执用 AckID 前缀夹带状态，根包再识别这个前缀。
本阶段不切换首个 Pi 实例，默认用户行为不变。
1. 先立门槛。如果 main 上没有两条 Pi 路径的差分测试，先写：同一个假 Pi 脚本和同一组客户端操作，分别在直连路径和 controller 路径（配置第二个 Pi 实例）上执行，比较应答、快照和补丁，归一化掉必然不同的值。差异落成入库的已知差异清单，测试通过的条件是实测差异与清单完全一致。场景至少覆盖：新建并发送、正文流、思考、工具调用（参数流、结果、失败）、嵌套子代理、对话框与审批、插话与排队、撤回排队、中断、压缩、分叉、命令列表、模型与思考级别切换、速度档位、关闭后恢复、空闲回收、运行失败、历史分页。
2. 标准事件：补齐思考、工具参数流、工具父子关系、排队状态、压缩、命名等。由 Pi 后端把原始事件翻译成标准事件。
3. 声明式能力：分叉、带指令压缩、命令列表、撤回排队、子会话转录、速度档位、图片、思考级别。协议在会话或路由上把能力集合告诉客户端，TUI 和 Web 按能力开关界面，不按后端名，也不靠调用失败判断。Pi 后端补齐它缺的能力。
4. 给 driver.Receipt 加显式的处置字段，删除 AckID 前缀约定和根包对它的识别。
5. 速度统一到 ModelRoute.Speeds，Pi 后端内部映射到它的 fastmode 扩展；删除协议里 Pi 专用的 Fast 字段和 TUI 里按提供方名判断的逻辑。
6. 每补上一项，从已知差异清单删掉对应条目。
验收：已知差异清单里不再有功能缺失，剩下的只能是逐条说明过的表现形式差异；Codex 的全部测试通过。

# 阶段 4：首个 Pi 实例切到 controller 路径，删除直连路径
开始前确认差分测试在 main 上且已知差异清单里没有功能缺失。
1. 切换首个 Pi 实例，单独提交，切换后先跑全量测试。
2. 删除直连路径：handle 上的 Pi RPC 客户端字段及只为它存在的字段和谓词；直连专属的发送、结算、空闲回收逻辑；请求处理里只服务直连的分支；吃原始 Pi 事件的归并器。核心只留一个从标准事件到视图的归并器。
3. 此前为避免 actor 阻塞加过"Pi 退出期间暂存请求""索引读取后重跑请求"的机制。逐项判断 controller 路径是否仍需要，需要的留，不需要的删。
4. 参照物已不存在：删除差分测试和清单，把有价值的场景改写成 controller 路径的常规测试。
5. 同步删除因此不可达的状态、错误原因和协议字段。
验收：根包非测试代码不再持有 Pi 的 RPC 客户端，不再导入具体后端的包（组装驱动的入口除外，说明是哪个文件）。记录 handle、routeState 字段行数和根包非测试代码行数的前后对比。

# 阶段 5：包归位，立守护规则，状态机收尾
1. internal/daemon/session 拆成中立的视图状态（留核心）和 Pi 专属解析（进 backend/pi）；internal/daemon/runtime 搬进 backend/pi；quota/codex、quota/claude 这类针对具体提供方的包归到 backend 层之下。
2. 清掉剩余的特定代码。审查基线：根包后端名字面量 74 处；catalog、session、toolview 等核心包约 30 处；TUI 有 2 处按后端名判断；view 包有 codex.* 通知常量；TUI 和 Web 有按 openai-codex 写的逻辑和文案。全部改成读能力声明或读后端提供的数据。
3. daemon.Config 和命令行里 Pi 专用的字段，改成对所有后端一致的形式。
4. 在 internal/archtest 加三条规则，并验证故意违反时会失败：backend/ 之外不得导入具体后端的包（写明例外的入口文件）；backend/ 之外的非测试代码不得出现后端名和提供方名字面量；Web 端的等价检查，接入 npm test。
5. 在迁移后的代码上，把仍由多个布尔值和可空指针隐式表达的状态改成显式枚举，优先处理"绑定关闭阶段"（状态机文档 C 步，按现在的代码重新清点）。每改一组，确认谓词和不变量有测试守护。
验收：三条规则通过且验证过违反时失败；记录第 2 项各基线数字的前后对比；列出此时接入第三个后端在 backend/ 之外还要改的地方，不为零就说明剩下的是什么。

# 阶段 6：认证改用每设备静态密钥
技术依据见 docs/design/device-auth.zh-CN.md，以代码为准。
背景：现在用 Noise NNpsk0，服务端保存设备凭据的 SHA-256 并派生 PSK，握手后客户端再把凭据原文发进信道。paired-devices.json 外流加主动中间人就能冒充 daemon 并收走凭据。
1. 握手改成带静态密钥的 Noise 模式（按评估文档选 XK 或 IK，说明理由）。daemon 首次启动生成静态密钥并以 0600 保存。服务端只存设备公钥，握手后不再传输凭据原文。
2. PIN 配对在口令认证完成后交换双方公钥。保留现有的次数限制、单次窗口和主机侧确认。
3. 不做过渡：提升认证版本，旧握手直接拒绝；旧配对记录备份后清除并提示重新配对。
4. TUI 客户端和 Web 端同步修改。浏览器私钥的存放按评估文档的建议做，记录它能防住什么、防不住什么。
5. CPace 依赖按评估文档的建议处理；替换代价明显超出本阶段就保留并说明。
6. 测试：Go 与 TypeScript 实现的互通测试；一条泄露情形的测试，证明只凭 paired-devices.json 的内容既不能冒充 daemon，也拿不到能冒充设备的东西。
验收：上述测试通过；代码里不再有把凭据原文发进信道的路径。

# 报告
每个阶段合并后给一段简报：做了什么、验收数字、实际运行的验证命令和结果、合并提交、与审查说法不一致的地方。全部完成或停下时给总报告：各阶段的合并提交、停下的原因（如有）、剩余风险、TASK.md 工作区的最终内容。

# 工作区

## 进度表

| 阶段 | 状态 | 分支 | 合并提交 |
| --- | --- | --- | --- |
| 1 | 已合并 | phase-1/data | 44955bd |
| 2 | 进行中 | phase-2/protocol | — |
| 3 | 未开始 | phase-3/parity | — |
| 4 | 未开始 | phase-4/controller | — |
| 5 | 未开始 | phase-5/boundaries | — |
| 6 | 未开始 | phase-6/device-keys | — |

## 当前阶段

本次仅做阶段 2，不部署、不开始阶段 3；保留本文。09:08 UTC 维护者另行明确授权本次提交后整理历史，覆盖之前不推送、禁止改写 main 和中文标题的约定（固定区原文不动）：以 e5a9a2e 的父提交 2c3df0d 为底，含中间合并，整理为 MCP、阶段 0+1、阶段 2 三条英文提交。保留本地备份，核对最终文件树一致，以 44955bd 的完整 ID 作显式 --force-with-lease 更新 origin/main，远端前进即停。6 小时未达标或触发停问时写入“待我决定”并报告后结束。只动必要测试，逐文件列出。
阶段 0 f64e818（文档），阶段 1 44955bd（移除旧数据路径和死状态），已合并并推送，历史详见相应提交。阶段 1：handle 67→63 行，routeState 62→48 行，非测试 Go legacy 354→274（含同期 MCP 后 277）。索引仅支持 v10；回执、结算、原生历史和备份保留。
阶段 2：2026-12-19 07:30:01 UTC，主会话累计输入/输出/缓存读 737742/69287/21988849 token（不含子代理），截止 13:30:01 UTC，main 与 origin/main 起点均为 44955bd。维护者于 2026-12-19 07:29 UTC 本次指令仅授权固定区三处追加：文档例外、阶段 2 第 6 条显式重置、第 3 条 Web todo。首提交 30e992e 仅补记阶段 1 CHANGELOG；git diff --check、文档检查通过。
- 正在核对实际方法、能力和 P10 标识符，安装工作树 Web 锁定依赖。实际示例目录 examples/minimal-client。
- P4 删除前已查 cmd/mogu、internal/client、internal/tui、web/src 生产调用（剔除测试与协议声明）。两端均有 session.selectRoute、session.submit、operations.get、operations.acknowledge、session.cancelPending、session.resumePending、client.enableFeatures、sessions.hide、sessions.restore、plugins.run、plugins.act、plugins.list、plugins.reload、plugins.setEnabled、plugins.setUsageSource、daemon.info、daemon.reload、sessions.live、sessions.list、sessions.dirs、sessions.rename、sessions.delete、projects.list、projects.add、projects.use、projects.rename、projects.pin、projects.delete、models.preview、usage.settings、usage.setEnabled、usage.setSource、dashboard.subscribe、dashboard.unsubscribe、fast.get、fast.set、fs.dirs、fs.files、fs.preview、fs.git、session.new、session.open、session.subscribe、session.history、session.itemChunk、session.unsubscribe、session.prompt、session.abort、session.dequeue、session.compact、session.models、session.setModel、session.thinkingLevels、session.setThinking、session.commands、session.dialog、session.toolView、session.workerTranscript、session.fork；TUI 另有 session.close。session.prompt/setModel/setThinking/thinkingLevels 仅在旧模式可达（含 Web ModelPanel 与 TUI !routes 路径），成为路由基线后删除；保留 session.models、dequeue 等仍有调用的方法，session.new 仍需路由 thinking。盘点实际 13 个 Feature 常量而非 14，逐项核实其他开关。P10 先做首个 Pi 的纯改名；不动 pi_applied、写入控制与结算。
- 74e8463 独立 P10 纯改名（主 Pi 实例、路径、驱动配置、原因码及两端引用），改名前后 NativeHandoffIndependentHistory、PiRouteSetsSameThinkingAfterModelSwitch、NativeHandoffStreamReopen 通过。接下来分区做 v2 握手、两端基线、额度/Lua 和离线重置，定向沙箱验证。RPC 升级请求携带 mogu.rpc.v2，TCP 同时严格要求原 Noise 子协议，配对与传输认证不变。确认重置才允许显式舍弃索引，先持久备份，保留投递账本实现。
- 08:02 UTC 第一批：重置与 Go 握手定向先红后绿，旧版启动拒绝、WAL、运行锁均有用例。主会话正核验集成。Web/TUI 大范围工作未完成（客户端辅助任务达输出上限）；首次定向 TUI 75 项、Web 99 项和类型检查未过，多为旧夹具、能力/方法和新版 Go 字段未同步。分区修正，仍保留现行断言。旧插件专用 plugins.setUsageSource 仅旧额度分支调用，来源设置改用 usage.setSource，原生 quota 不依赖旧 ID。
- 重置 b2e3c2c 与 Go 握手 d953c36：主会话沙箱 `go test -race` 定向 cmd/mogud、catalog、client、minimal-client、plugin、daemon 通过。重置须持 daemon.lock，stdin 输入 RESET；独立临时副本恢复 WAL 后先同步备份和目录，再原子替换。继续做 P3/P4、P5、客户端夹具和插件基线。
- 08:26 UTC：协议方法常量和 DTO 清理，Web 实现与测试同步后，typecheck 与契约单测通过；TUI 唯一剩余的会话切换测试需核验启动时 sessions.list/dirs，定向已过。daemon 生产实现不再按协商分支，窗口默认有限，保留模型选择证明、直接命令准入、原生变更互斥、投递和结算。正按实际操作改写旧 Go 线夹具并复测，不改超时或弱化现行断言；接着核对残留字段、旧字样、文档与后续门槛。
- 08:37 UTC：完成首轮 Go 线测试、辅助脚本与双语协议/手册适配，接下来按实际编译和包测试核对；这些是集成定向检查，不计完整门槛。
- 集成包测首轮暴露：context 插件用伪造路径和 nil 窗口、历史和 Codex burst 仍读全量、原有旧端 rename 拒绝断言、review 夹具带失效选择阻止命令。改为真实索引和有界订阅，按 revision 取回完整进度、逐字节核验原条目；跨端仍核对原生变更，review 使用首次导入历史。定向重验后跑 daemon 普通包测。
- 08:46 UTC：上述失败定向通过。后续包测另见 5 项：模型预览增加路由并需要已发现的文件；归档删除与原生出队不再拒绝未协商端；创建含设置后统计采样基准变化；旧 worker 立即关闭与结算竞跑。改用冷开、异端验证、相对启动查询计数、等待真实完成回执，5 项定向通过。复测 daemon、TUI 与命令行包。
- 定向：daemon 普通整包 514 项通过；TUI、pirpc、proto 与 multi-backend 包通过；cmd/mogu Unix mock 补 RPC 版本、doctor 按普通插件 ID 核查原迁移名后，对应两项通过；Web 61 文件 976/976、typecheck、协议字段检查通过。文档 26 份/917 链接/115 示例/86 协议值。下一步审计剩余旧协议面、核验测试没有弱化、更新 E2E 必需夹具和 CHANGELOG。
- 核对发现：协议原有 --session 显式指定文件仍是受支持的首次打开，不是旧 daemon 重开回退；不能改成只收 ID。旧 fs.files 子串降级、daemon_watch 零版本、TUI 仪表盘旧设置、旧分段及旧卡片动作 DTO 继续核实。识别仍用于真实原生格式、权限、备份和配对安全的路径，不按单词批删。
- 08:58 UTC 复核 e566e8b：恢复示例只读边界、--session 首次显式文件打开和普通直连命令的保护断言；修复 Web/TUI 分叉首次打开失败处理，补测打开前不可误发。自定义状态目录拒启指引需注明原目录。下一步按 P6 核对并去掉已无生产者的分段展示和旧动作字段；真实原生历史不受影响。
- 复核阶段 2 首批 E2E：按新版路由及有限窗口改写真实客户端夹具后，sidebar.spec.mjs:600 搜索中清空归档后按钮仍可用；其他定向文件通过。保持该断言，按新版服务端搜索处理空归档状态。分叉首次打开保护、示例只读、重置目录提示与命令准入补强已完成。
- 09:09 UTC 按维护者要求精简验证：先批量静态核对，红测后只验证对应失败；各处不再重复跑整包或整文件，代码与主线稳定后一次性执行完整门槛。没有取消或降低任何规定门槛。

维护约定：开始或恢复、切换清单项、大块删除前、范围不明或偏离、合并前、上下文压缩后，重读固定区“维护者的决定”和本阶段；核对合并历史。完成一项、做选择、核实事实、遇阻或长命令前即时更新本区，随阶段分支提交，不改固定区。合并后在下一分支核填提交、压缩结果，最后随总报告附本区并删除文件。

## 待我决定

无。

## 其他问题

- 阶段 2 静态复核发现起点已有的潜在问题（未复现）：直接 Pi fork 若带有类型错误的无关 SessionRef 字段，通用解码可能失败而未走尾检查，随后仍解析 fork 专用参数。见起点 server.go:877–891、fork.go。未改投递账本或在本阶段另行修复。

- 门槛 4：`MOGU_CPUS=6 make test-race JOBS=3` 唯一失败 TestPluginOpenContextLimits（plugin_context_test.go:343，plugin interrupted or timed out）。两端沙箱 `GOMAXPROCS=6 go test [-race] ./internal/daemon -run '^TestPluginOpenContextLimits$' -count=20`，各普通、竞态均 0/20。起点 f64e818 额外 8 个独立沙箱共享一核，各 `MOGU_CPUS=1 bash tests/local-cpu.sh bash -c '. tests/e2e-env.sh; GOMAXPROCS=2 go test -race ./internal/daemon -run ^TestPluginOpenContextLimits$ -count=4'`，同一断言 :348 超时 9/32；属于基线不稳定，未改它。
- 门槛 3：`MOGU_CPUS=6 make test-race` 出现 TestCodexLiveSteerAfterLongOutput（EOF）与 TestWorkerExampleModeHeader、TestWorkerExampleDeferredRunningCard（Lua 注册超时）；沙箱 `GOMAXPROCS=6 go test [-race] ./internal/daemon -run '^用例名$' -count=20` 逐项分别在 f64e818 和 9f9d5a9 普通、竞态均 0/20。起点另做并发归因：5 个独立沙箱限在同一核（每个 `MOGU_CPUS=1 bash tests/local-cpu.sh bash -c '. tests/e2e-env.sh; GOMAXPROCS=2 go test -race ./internal/daemon -run ^用例名$ -count=次数'`，Codex 一份 8 次，两个 Worker 各两份 100 次）；依次复现相同 EOF 2/8、插件超时 12/200、5/200，均归基线不稳定，不改代码、用例或超时。codex-live.spec.mjs 按下列单文件命令重验：event burst:82 两端各 1/5 未跟随 progress 2199，另两例各 0/5。
- 阶段 1 门槛 1：沙箱 `GOMAXPROCS=6 go test [-race] ./internal/daemon -run '^TestCodexToPiTransferWire$' -count=20`：分支普通 1/20、竞态 3/20 失败，起点均 0/20，`source changed before ACK`。回归：临时诊断见 MessageCount=0、MessageIndex=[0,0]，正文不变但随后更新为 2、[1,2]。在相同 5 秒内要求源历史已确认索引后再采样，保留双端 DeepEqual；修复后两组均 0/20。
- 阶段 1 门槛 1：`MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/codex-live.spec.mjs` 各 5 轮，两端 long output、large tools 都失败 0/5，event burst 各失败 1/5（:82 最后进度行不可见/未跟随，基线不稳定）。全量首轮三例分别在 :102 连接 3≠2、:100 订阅 2≠1、:100 订阅 6≠2。前两项归无法复现：直接核对的浏览器连接/订阅代码、web/e2e、web/src、WS 发送队列与写循环均未改；daemon 移除混合投影分支，不涉及这些单一原生会话的订阅逻辑。起点额外以 2 核整套浏览器验证两次均未见三例计数失败；系统 Chrome 另复现阶段 0 手机抽屉超时。未改这些用例或连接逻辑，不以重跑代替完整门槛。
- web/e2e/mobile-nav.spec.mjs:241：系统 Chrome 149，`MOGU_CPUS=6 MOGU_E2E_JOBS=3 MOGU_E2E_SHOTS=0 npm --prefix web run e2e` 全量 1/1 次等待 aside[aria-hidden] 超时（/tmp/mogu-e2e.Q4RB1H）。锁定 Chromium，`MOGU_E2E_JOBS=1 npm --prefix web run e2e -- e2e/mobile-nav.spec.mjs` 单文件 3 项通过，维护者记录单并发 3 次通过。只记录，不修复。
- internal/daemon/catalog：`MOGU_CPUS=6 make test` 两轮中 TestMultiBackendCancelledIndexRead 第一轮过、第二轮失败（1/2），阶段 1 在 f64e818 原代码上以 `. tests/e2e-env.sh` 沙箱执行 `GOMAXPROCS=1 go test ./internal/daemon/catalog -run '^TestMultiBackendCancelledIndexRead$' -count=100 -v`，普通失败 99/100，加 -race 失败 60/100；改为 GOMAXPROCS=6 分别失败 0/100、0/100。均为 sqlite_test.go:30 `cancelled read reported <nil>`。database/sql 的 Rows.awaitDone 异步发布取消；WAL 下 a.Get 走 a.rd，不必等 a.db 归还连接，因而原测试可能过早读 Rows.Err，且未验证原池连接回收。
- 维护者提供：TestCodexBurstBeforeReceipt/steer_and_interrupt 曾在全量读帧遇 EOF 1 次（总轮次未知），沙箱内 `go test ./internal/daemon -run '^TestCodexBurstBeforeReceipt$/^steer_and_interrupt$' -count=20` 单跑失败 0/20。只记录，不修复。
