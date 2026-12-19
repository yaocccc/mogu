# 固定区

# 维护者的决定（与 AGENTS.md、CONTRIBUTING 冲突时以这里为准）
- 1.0 之前不考虑向后兼容：不保留旧数据格式、旧协议行为、旧客户端回退，不写迁移代码。
- 所有后端同级。后端抽象为一个标准接口：一组必选核心，加上由后端声明的可选能力。mogud 核心（internal/daemon 中 backend/ 以外的部分）、TUI、Web 只读能力声明，不出现针对特定后端或特定模型提供方的代码。特定的部分全部放在 internal/daemon/backend 这一层。
- 不写设计文档（TASK.md 是工作文档，不在此列）。用户文档只做两件事：删除描述已删行为的段落；同步到 tests/check-docs.py 通过。例外：每个阶段都要在 CHANGELOG 里记录本阶段的破坏性变更，以及用户升级时必须做的事；新增的命令或选项要在使用手册里有最小说明。
- 以下不属于兼容，不得删除：防止提示词重复发送的投递账本（回执与结算）；对 Pi、Codex 原生历史文件的读取；破坏性变更前的备份。

# 编排规则
- 按阶段 1 到 5 的顺序执行，从进度表里第一个未合并的阶段继续。
- 每个阶段：从最新的 main 新建分支 phase-N/<简短名字>，在独立的 git worktree 里工作，所有提交在分支上。
- 阶段 0 的合并条件：git diff --check 和 tests/check-docs.py 通过，固定区与维护者给出的原文一致。不要求其他测试。
- 阶段 1 至 5 的完整门槛：在待合并的最终提交上运行 make test、make test-race、tests/check-docs.py、npm --prefix web test、npm --prefix web run e2e。浏览器测试使用与 CI 相同的并发配置（MOGU_CPUS=2）。并入 main 的最新提交后要重跑。
- 已完整通过验收后，若 main 未变，且相对已验收提交的 git diff 确认除 TASK.md 外无变化、该文件仅在工作区追加验收记录，git diff --check 和 tests/check-docs.py 仍须通过，方可复用原验收。固定区、main 或其他内容有变化均不可复用。
- 门槛中出现失败用例时，先归因。代码差异和失败断言能明确证明是本次回归的，直接记录为回归，修复并定向回验，无需双侧重跑；最终候选仍须完整验证。所有失败仍按原规则计数和停下。
- 其余失败（包括所有拟豁免用例）必须在本分支和本阶段的分支起点上分别单独重跑：Go 用例 -count=20，再加 -race 跑 20 次；浏览器用例按文件、单并发跑 5 次。归为三类：
  - 回归：起点全部通过，本分支出现失败。必须修复。
  - 基线不稳定：起点上也出现失败。记入 TASK.md 的"其他问题"，写明复现命令、失败率和错误摘要。
  - 无法复现：两边全部通过。同样记入"其他问题"。
  - 例外：失败用例所在的包，或它直接测试的代码，被本阶段修改过，而又无法证明起点上也会失败的，按回归处理。
- 合并条件：该阶段的验收项全部满足；最终提交上没有未修复的回归；每个失败过的用例都已归因并记录；最近一次完整门槛运行中，除了已归为基线不稳定或无法复现、并且在本分支单独重跑全部通过的用例以外，其余全部通过。
- 对基线不稳定和无法复现的用例：可以为归因而重跑和阅读代码，每个用例的排查不超过 30 分钟；不得在本任务内修复，不得跳过、禁用、删除，不得放宽断言或超时。有明确授权的除外。
- 每个阶段在 main 上是一条英文提交，标题概括该阶段的结果。合并前把未折叠的阶段分支推送到 origin 的 review/phase-N 供复核，再折叠为一条提交、快进合并并推送 origin/main；维护者确认复核完成后才删除 review/phase-N。完整门槛在折叠后的最终提交上运行，或在文件树与之完全相同的提交上运行并记录两者的 tree 哈希。不要强推或改写 main 上已有的提交。
- 一个阶段合并之后才能开始下一个。合并条件不满足时停下并报告，不要带着失败进入下一阶段，也不要为了通过而删除或放宽测试。
- 下文的事实和数字来自对提交 2c3df0d 的只读审查，审查者没有编译或运行过代码。以当前 main 为准，不一致之处记进工作区。
- 范围只限这五个阶段，途中发现的其他问题记进工作区，不要顺手修。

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

# 报告
每个阶段合并后给一段简报：做了什么、验收数字、实际运行的验证命令和结果、合并提交、与审查说法不一致的地方。全部完成或停下时给总报告：各阶段的合并提交、停下的原因（如有）、剩余风险、TASK.md 工作区的最终内容。

# 工作区

## 进度表

| 阶段 | 状态 | 分支 | 合并提交 |
| --- | --- | --- | --- |
| 1 | 已合并 | phase-1/data | 57f8ee2（含阶段 0，原 44955bd） |
| 2 | 已合并 | phase-2/protocol | 3d62a0b |
| 3 | 第 2 项实现可供复核；完整验收未通过 | phase-3/parity | — |
| 4 | 未开始 | phase-4/controller | — |
| 5 | 未开始 | phase-5/boundaries | — |

## 当前阶段

### 第 2 项标准事件：仅供复核，完整验收未通过（2026-12-19，UTC）

- 15:10:30 恢复授权仅限提交交接测试修正和工作区记录，将未折叠历史快进发布到 `origin/review/phase-3`。受限修正已通过定向验证：普通与竞态各 20/20，身份发布延迟 75 ms 时 3/3 通过，错误来源及错误正文均被检出。
- 已完成的三轮完整门槛及各用例失败次数全部保留，不重置计数，未运行第四轮。Web 末行跟随故障和此前的连接/订阅计数异常分开记录，均未解决、未豁免。阶段 3 未验收通过，未合并；发布后停止，进一步实施、验收均须另行授权。
- 清单仍有 58 行 / 214 处差异。明确保留归于第 2 项的 12 行 / 42 处：创建与身份绑定 5 行 / 33 处，followUp 准入及关联审批 6 行 / 8 处，原生诊断保护 1 行 / 1 处。本次未改动差异表。

#### 第 2 项实施范围与起点

- 第 1 项已发布 f1eb661，编排者核验后授权从该点继续第 2 项及第 6 项相关清单维护，不合并/变基 main，不实施第 3–5 项；仅允许正常快进推送 review/phase-3。未解决项保留原值与分类并列证据。基准 128 行/442 处，其中第 2 项 82 行/259 处。
- 11:30:07 恢复，主会话输入/输出/缓存读 2356295/268379/94263481。保守扣除首段全部墙钟 49 分 36 秒（10:31:43–11:21:19），剩余 5:10:24，本段无新增等待时最迟 16:40:31 停。沙箱日志 /tmp/mogu-event.FPo3GE5b；main 与远端 main 为 3e3f19a，远端 review/phase-3 为 f1eb661。
- 先由两名 Deep Planner 分析已有事件链、实时投影与状态/元数据依赖。实时正确性须在历史刷新前断言，双方同时退化也要拦截；禁止改动投递账本、操作能力、AckID 或速度契约来消差。

#### 实施与验证记录

- 11:39 Deep 研究结论：原生适配层仅累计正文和部分工具字段，单行更新不能表达多块、消息原序号及执行覆盖；执行通道已有来源代次和递增序号，无需改回执。采用后端内归并、对外发有序展示尾部与可选状态快照的契约，按当前绑定和获准的展示轮消费，不向核心交付原生记录解析。命名、用量、原生排队与实际命令准入分开。
- 11:45 独立红测 59467e3（red-stream-02、red-control-02），补强已有输入与检查点。Stream、Workers、Queues、Compact、Failure、Model 直连通过，controller 分别在实时用户行、父工具、插话展示、压缩、错误标记和实际设置断言失败；Abort 双侧通过，新增完整 prompt、原操作与后续 next 回执、待发预览、暂停和未误取消检查。b4d3de5 定义标准展示载荷（contract02 driver 通过）。上述各首次尝试缺 Go PATH，未启动用例，不作红绿证据。各组沙箱 go test -count=1 -timeout=600s，GOMAXPROCS=2，GORACE=atexit_sleep_ms=0，原始日志和 .exit 同名。已在本工作树离线准备 Web 依赖。

- 11:58 适配 6d3af6b、展示与历史 08f7602、审批 ee9b765、冷读 a537e0a。适配层用已有 session 投影归并，工作量按轮累计，审批仅白名单展示字段，原生 id、随机 occurrence 与公开句柄分开。冷读仅在完整分支恢复统计，未加一次读盘。定向 translate-race、actor-final、dialogs-regression、cold-race 退出 0。首次整合 integrate1 退出 1：29/30 路径独立断言通过，Model/controller 仍空；旧表 119 处未命中、13 处未列。9650e75 只删核实相等的 60 行/116 处（消息、工具、思考、索引、运行量、压缩、审批、冷读、插话、暂停、标题等）。在独立 git archive 9650e75 中，pre-9650e75 定向普通 259 项通过；pre-boundary 竞态 10 场景 ×6 每次均为相同 13 处未列，未当作通过。
- 已逐项追查表形变化。Failure.failure-reported 仍为第 2 项，controller 新增用户与带错误标志的部分正文，只差直连独有的原生诊断行。backend/pi/controller_test.go 的 TestControllerNativeErrorBodyNotPublic 明确禁止把可能含凭据的原生 errorMessage 经实时事件发出；保留此边界，独立检查了结算前快照和补丁，未过滤失败工具的合法结果正文。后续仍能抽象安全的用户诊断，但不能把未审查的任意字符串当作公开错误。
- 只读核验身份：直连 logical_create.go 的未确认草稿由 history.go 的 readOnlyDraft 限制非创建者；controller 在 route_wire.go 的 createRoute 中已验证原生租约、CommitCreate 后才返回，公开 source、availability 并非无依据的显示默认值。保留原第 2 项 5 行/33 处差异，不伪造未绑定、改变权限或延后目录提交。关联准入/创建策略须在后续能力及统一路径工作中核对。

- 12:15 第二轮：79f6e63 复用已认证启动状态、设置后实际回读、启动统计和异步刷新；566ec68 以控制事件单独验证原生队列、关联审批、名称与清名、压缩、思考级别，0d563e8 初步实现跨轮与历史交接。metadata-red1、identity-red* 先红，metadata-backend2、metadata-wire2、identity-race1、qcheck-race 通过；qcheck-red1–4 分别保留故障对照。integrate2 30 条路径独立断言通过但清单退出 1，integrate2-race 10 场景 ×6 仍有同组 10 处未列值。d7d7f44 核销模型、思考、统计 11 行/102 处。Stream.append 两侧均已带 meta，余 file/nativeDelete 与其他检查点表现一致，intents 同原第 3 项；Queues.native-dequeue 直连收到清空，controller 明确拒绝撤回，仍有插话（新增精确第 3 项），结算后另核对。未把准入拒绝视作缺事件，也不删除原第 2 项中因缺 followUp 准入而未产生的审批、答复、队列和等待状态。
- 12:26 独立复审：abort-G5ofVKYx-{old,new,restore} 对两侧注入同一暂停展示故障，旧测试未检出（0），新断言两侧均失败（1），还原通过（0）。rev-tail-wire01/02、rev-tail-probe01/02、rev-state-probe01–03、rev-state-{queue01,queue02,stats01,startup01} 为隔离副本复现（退出 1），发现早到展示被下一 ACK 借用、非终态错误误暂停、重试及历史重复、退出残留、滚动序号、全量刷新、启动和工具用量问题；不作豁免。未通过的研发红测及差分表失配不计作阶段完整门槛。

- 12:45 回验：gatefix-red、pausefix-red01 确认门禁、暂停红测；8252dca 在拒绝/失效后撤销未获准的显示开始信号，826d44c 把暂停预览与真实投递隔离。guards-all 竞态通过（含 TestControllerPiDisplayACK、TestPiRetryQueue）；后者同脚本两侧均完成重试和后续投递。b141bdf 保留遭压缩打断的全量刷新义务并独立核实队列代次，补启动名称、队列、压缩及模型窗口。statsfix01 竞态通过，含 startup/compact/newer 及不应答统计。
- 12:46 以 b141bdf 隔离副本复核 review-identity1，30 条独立路径通过；原表仍有 19 处未命中、6 处未列值，逐项比对后 3a5aa3b 更新。普通成功回答经完整块核对复用已发布的别名，恢复后也保留本写者首次回答别名；用户行保留分叉所需原生游标。Compact.compressing 的四行、索引、运行态已相同，差异从整表收窄为首条用户游标及新一轮两个块的唯一标识。Compact.compressed 和 History.newer/subscribe 复用后一回答的展示轮次限定别名。保留精确 ID 比较和失败、工具结果等未满足别名条件的原差异；不增加归一化。

- 13:00 statsfix-negative 以 826d44c 实现加 b141bdf 的测试，startup/compact/newer 三例均在目标断言失败。34c6cfe 修复私有窗口滚动和重试用量：滚动保留累计消息基数，真实新执行才重置工作量。fc84171 合并待确认片段和当前累计帧，展示预算 64 段、512 行、8 MiB 载荷（不是堆内存承诺），淘汰不推进稳定游标；区分历史明确覆盖与别名继承，处理较短重试终态、工具覆盖、退出和未闭合条目。tails2-red*、stop2-red4、window2-red* 留存反例，tails2-verified、window2-race01、stop2-green1 通过。joint03 定向竞态 47 项通过（含 TestPiParity 全场景一次）；移除停止测试中额外的直接清理调用后，joint04 仅经事件处理，29 项竞态通过。

- 13:29 87cef9d 按运行捕获已启用声明，创建与恢复走同一工具用量工厂。8360e93 由适配器将匹配真实顶层成功回执的版本通知转成限域详情更新，按绑定、调用、批次、版本与终态过滤；既不把历史回执当作新注册，也不往下一轮重复记账或取得转录权限。usage2-red、resusage-red01、bgsnapred、bgsnapreceiptred、bgsnapabortred 均留有红测，bgsnaprace 暴露重复解码问题，bgsnaprace2 与 bgsnapfinal 通过；joint05 定向竞态 50 项通过。复核 fc84171 的 rev3diff-bg01 为缺此行为的早期版本。
- 复核清单：第 2 项未消除 12 行/42 处（5 行/33 处创建绑定，6 行/8 处 followUp 准入及随附审批，1 行/1 处诊断边界）。第 3 项 14 行/25 处、第 5 项 2 行/2 处，表现形式差异 30 行/145 处，合计 58 行/214 处。保留第 3–5 项的原依赖，不推断 ACK、速度或权限已对等。rev3tail-current2、rev3tail-window1 在隔离副本暴露重试后中断及工具重复、活动消息越过窗口边界；rev3diff-delay01 说明只等待操作完成不能证明持久化，rev3diff-both01 暴露共有元数据故障漏检。均继续处理。

- 13:45 组合边界回验：a035570 为第二实例在滚动时保留活动消息和工具绑定；win3-negative 以旧 8360e93 加新测试复现 Active 和 ToolTail 失败，win3-first 竞态通过。94f82bb 修复重试后中断和历史前同工具重复，retry3-red1/2 先红，retry3-race1 通过。189c35e 加强持久化屏障与逐侧检查：parcheck3-red-delay01 给历史读取加 300 ms 后八场景失配；parcheck3-green-delayall01 同样延迟，15 场景均通过。两侧同时抹除实时元数据，parcheck3-red-both01 漏检，parcheck3-detect-both01 的 Stream 和 Failure 两侧均失败，正常 parcheck3-normal01 和竞态 parcheck3-race01 通过。未改差分算法、归一化、超时或请求序列。
- 另有 snapreview-repro 对 8360e93 的三个合成反例：已知工具省略名称时用量不更新、待确认的新发送遭拒后丢失旧工具的终态通知、绑定累计完成 512 次后新后台任务无法登记。均不属于待豁免的基线故障。

- 13:48 name4-red、pending4-red、retire4-red 先红，name4-green、pending4-race、retire4-regression 通过；联合验证 joint06 竞态 70 项通过（daemon、backend/pi、session，含 15 场景差分）。仅已知顶层调用可在省略名称时记用量，不据此增加卡片、回执或转录资格。旧调用通知独立更新已发布登记，遭拒只丢弃私有内容。在 512 个登记的预算内优先回收此前执行的已终态登记；全是活动或当次执行时不驱逐已有登记。
- 本轮候选仅复核第 2 项，不代表阶段 3 合并验收；不改原有回执处置、不预支第 3–5 项。待运行差分两种模式各 20 次、daemon 整包两种模式、相关模块和完整五项门槛；验证记录仅追加在工作区。

### 上次授权：第 1 项（已按要求停止并交接）

仅阶段 3 第 1 项：同脚本双路径差分门槛与已知差异，不改生产，不合并，不动 main；完成后推送 review/phase-3 即停。

### 差分门槛与复核（2026-12-19，UTC）

- 11:01 已建立门槛。空表实测失败，逐项核对后写入 128 行、展开 442 个（场景、检查点、表面、字段、直连值、controller 值）差异；有意重复的场景明确逐个列举，没有通配符。两侧相同的部分不抄成快照基准。实测新增、原条目消失、任一侧取值变化、观测缺失、重复或未知场景都失败。清单不是豁免；功能补齐时需删除相应项。
- 11:01:48–11:01:58 三次独立反证均因目标断言失败，退出码 1。按下方环境用 `go test -count=1 -timeout=600s -v ./internal/daemon -run '^TestPiParity$/^Speed$'`：删掉 Speed.fast/native → unexpected，实测 "fast"/"normal"；恢复后增加 Speed.fast/view.meta.nonexistent → missing，实测无此差异。恢复清单，用 `go test -overlay=… -count=1 -timeout=600s -v ./internal/daemon -run '^TestPiParity$/^Dialogs$'` 临时替换 backend/pi/dialog.go 的 dialogRequest，给 controller 标题加 INJECTED 前缀 → 确认和输入各在 view.meta.dialogs[0].title 与 patch 的 title 报 unexpected（4 处）。逐次恢复比对，临时 overlay 及源文件删除，无故障代码入库。
- 11:02:05 启动顺序验证：每次单独 `. tests/e2e-env.sh` 并检查沙箱 HOME，GOMAXPROCS=4，umask 0022。差分执行 `GORACE=atexit_sleep_ms=0 go test [-race] -count=20 -timeout=600s -v ./internal/daemon -run '^TestPiParity$'`；再执行 `go test -count=1 -timeout=600s -v ./internal/daemon`。不跑合并门槛。日志目录 `/tmp/mogu-parity.WVibsZ1t`。

- 11:04:12 普通差分完成，20/20 通过，300 对、600 次路径执行，包计时 127.120 秒，直连累计 54.564 秒、controller 72.376 秒。随后启动同一份代码的竞态差分。非 TASK 改动的 `git diff --binary 4da8ae0 -- . ':!TASK.md' | git hash-object --stdin` 为 e68989105579e39da25643e0fdf2854a2225a884。
- 11:07:07 竞态差分完成，20/20 通过，300 对、600 次路径执行，包计时 172.214 秒，直连累计 78.586 秒、controller 92.773 秒。普通和竞态两组均完整执行 15 个场景 × 2 条路径 × 20 轮，退出码 0，没有跳过或豁免。随后启动 daemon 整包普通测试。
- 11:13 确认首次整包命令中断：daemon.log 最后为 11:07:59 TestMultiBackendPiLateReceipt 的 RUN，无 FAIL、包结论和退出码，进程已不存在；未当作通过或该用例失败。保留日志，在独立沙箱对同一代码同步重跑整包，结果另记为 daemon-sync。11:13:03 开始的 daemon-sync 在执行工具收到取消时中断，日志止于 TestNativeDeleteByOwningPiRoot 的 RUN，没有 FAIL 或退出码，同样不作成功或失败结论。11:14 的 daemon-final 也因工具取消而中断（止于 TestPluginSessionReadsDuringCatalogWrite 的 RUN，未报告失败、无退出码）。11:17:55 恢复任务，保留三份中断记录，另以 daemon-complete 在同一测试代码上补验。
- 11:20:32 完成整包普通检查（daemon-complete.log、.exit）：515 个顶层用例全部通过，退出码 0，156.669 秒，无跳过或豁免；其中 TestPiParity 直连 2.411 秒、controller 3.333 秒。已核实普通/竞态两组各 600 次路径执行均通过，测试代码与清单在整包补验时未变。三次反证及旧用例对照结果见上述日志目录。文档检查 26 份、909 链接、115 示例、86 协议值；变更 Go 文件 gofmt -l 无输出、git diff --check 通过。
- 11:20:57 交接：f6d1620 为复核流程与阶段 2 回填，fc50868 取消原最后阶段，40bbef3 为第 1 项测试与清单。本次收尾只改 TASK.md 工作区。主会话截至此记录累计输入/输出/缓存读 2303653/265842/93657391，自 10:31:43 起增量 552228/59894/13053591 token（不含子代理，墙钟约 49 分钟，含等待）。当前只提交到 review/phase-3 供复核，不合并，未执行第 2–6 项或阶段 4、5。没有需要豁免的测试或待决定项。
- 对照补充（11:05:13）：4da8ae0 独立临时工作树无本清单或双路径检查，分别放入上述少一项和多一项的清单，旧 TestFastStartupDefaultAndSharedLevel、TestFastChosenWithoutWriterIsSavedByNextWriter 各次都通过；移走清单，使用相同标题故障 overlay，旧 TestMultiBackendNativeDialogsWire、TestMultiBackendHandoffDialogBeforeAck、TestPiHandoffDialogBeforeAck、TestPiDialogEOFAndTimeoutNeverApprove、TestPiStagedTurnRevokesDialogAndProbesHistory 均通过。只说明这些定向旧用例未拦截。对照使用隔离环境、GOMAXPROCS=2、-count=1，日志 old-{minus,plus,overlay}，临时文件和工作树已移除。

- 10:52 UTC：按维护者追加指令把总范围改为 1–5，删去原最后阶段正文和进度行，不涉及认证实现（fc50868）。已跑通 15 组、30 个独立路径子测试；测试建立期用空清单运行，实际差异导致失败（不是编译错误）。最初夹具曾误假设主实例新草稿已有 source、审批拒绝原因为 binding_changed、草稿能立刻发布 intents；改为记录原始答复、明确观察草稿与持久化状态。控制消息须与落盘 timestamp 相同，避免夹具造成重复条目。拟继续核查差分稳定性与逐项分类。

### 第 1 项实施记录

- 10:45 UTC 核验：main 只有分路径测试，未找到以同一录制和清单双向比较的门槛。配置两个同驱动、同假脚本不同根目录的实例，依 models.preview 的实例 ID 与模型选路；每个场景两侧独立状态，使用真实公开 WS 请求、独立持续订阅者和按事件推进的假进程。拟先以空清单跑红，核对实际结果再分类；不以背景预判填表。

- 2026-12-19 10:31:43 UTC 开始，主会话累计输入/输出/缓存读 1751425/205948/80603800（不含子代理）。最长 6 小时，无等待时截至 16:31:43 UTC。
- git fetch origin 后 main、origin/main 同为 4da8ae0，工作区干净。按本次“当前就视为最新”指令，从 3d62a0b 后的验证流程提交 4da8ae0 建独立工作树 .worktrees/phase-3。已原样推送 backup/pre-squash-phase2-121ac0c 为 origin/review/phase-2 并核对 121ac0c5294297e8300b4a5c9bfc93c37f530425。

### 复核入口：TestPiParity

两边均用已有 testdata/handoff_pi.py → tests/fake_rpc.py；在两份隔离沙箱分别按 models.preview 返回的实例 ID 取首实例或第二实例的路由。模型目录、假程序、命令与事件脚本相同。NewSend 另查假进程 --session 是否位于所选根目录、仅发送一次。每条检查点同时校验持续订阅者按 revision、绝对下标及 ID 应用推送后与请求方的独立快照一致；对外比较使用原始 JSON，未发布草稿单独记录非创建者视角。只按可见协议事件和有限轮询推进，不以固定睡眠判断发生过某件事。各场景的普通/竞态耗时以 path= 日志为准，包含各自环境建立及清理。

| 场景（TestPiParity/…） | 比较点与实测结论 | 展开数 |
| --- | --- | ---: |
| NewSend | 新建、草稿、首次发送、结算；两边都收到正文，身份发布时机和草稿权限不同 | 20 |
| Stream | 正文两次追加、思考、未闭合 write 参数到完整调用、工具进度、写成功与读失败；controller 有增量及结果/错误标记，缺实时思考、参数和结果正文，持久化后可见 | 88 |
| Workers | 嵌套 read 不能成为顶层孤项；controller 缺实时任务详情，终态保留任务，子转录为 read_only，直连有子工具输出 | 37 |
| Dialogs | confirm、input 及原生答复 true/Ada；均能答，controller 另发一次性句柄、无增强 raw 数据 | 42 |
| Queues | steer 均接收，followUp 对端 unsupported_intent，关联审批/收据缺失；原生 dequeue 直连返回两队并以 dequeued 结算，对端 read_only、插话随运行完成。单独验证 daemon next 与 cancelPending | 48 |
| Abort | 运行中排 next 后中断；均能中断，运行失败、待发保留暂停；实时投影有差异 | 21 |
| Compact | 两种草稿压缩均核对实参，直连成功、对端 read_only；发送后两边分别以 logical_session_required、read_only 拒绝；另注入压缩起止检查状态推送 | 38 |
| Fork | 用各自首条用户条目 ID 分叉；直连返回新分支及父路径，对端 unsupported_fork | 13 |
| Commands | 直连返回 pi-ui-rpc，另一侧 read_only | 5 |
| Model | 切换至 fixture-second/low 并发送，双方真实假进程均生效，controller 的当前模型和思考级别未回显 | 12 |
| Speed | fast.get/set/get 均见 normal→fast，直连发送实际 fast、另一路 normal 且未回显 | 14 |
| Reopen | 关闭、双退订、按 logicalId 取不同句柄、核对旧轮再发送；对端冷读统计缺失 | 33 |
| Idle | 持有观察连接，两订阅连接断开后不早于空闲时限收到移出事件，再查实时列表为空 | 14 |
| Failure | 部分输出与错误后结算；对端实时诊断和暂停提示滞后，双方最终均失败、保留错误 | 25 |
| History | 两轮长消息、小窗口订阅、按相同 revision 前翻和完整拼接；顺序和内容一致，编号、元信息不同 | 32 |

完整清单是 `internal/daemon/testdata/pi_parity.tsv`。逗号分隔明确的“场景.检查点”，不省略同值的其他检查点；#2/#3 表示同方法的第几次调用。reply 是应答，snapshot 是草稿，view 是独立快照与补丁重放共同核验的视图（thought/preview/progress/result 另列具体可见内容），patch 是单独的正文追加原帧或按序发生的对话、压缩元数据变化，native 是发送瞬间的假进程记录。— 表示字段不存在，区别于 JSON 的 null、空串、空数组和 false。比较全部对应字段；推送按检查点重放，不以不确定的合帧次数作为行为。功能缺失 96 行/284 处：第 2 项标准事件 82/259、第 3 项声明式能力 12/23、第 5 项速度 2/2；表现形式差异 32/158，包含编号、原生路径与删除提示、已拒绝的压缩原因差别。无仅凭公开差异归为第 4 项的条目，不能据此认为内部 AckID 已统一。这些是重复观察的字段数，不是独立缺陷数。

归一化仅改已出现的值（parity_diff_test.go 同步说明）：

- session 是进程分配的句柄（重开另标），logicalId 与 nativeId 是各自索引及原生随机身份，分叉另标。cwd 是各自临时根目录，file、parentFile 为实际分配的原生路径，空路径仍为空。
- source 为选中实例，selectedRoute、activeRoute、routeId 为实例生成的不透明键；分别保留两个模型的引用及切换。只替换已知分配值，不为缺失字段补默认值。
- modified、workingStartedAt、working.started、working.ended、dialogs[].created 是各进程独立时钟，保留零值；dialogs[].id 仅将随机一次性句柄逐一映射，固定的原生 ID 不变。
- 快照、补丁、历史页的 revision 是本次订阅序号，先逐侧验证连续性与分页匹配；子转录 revision 由进程级 transcriptRevisions 分配，重复运行仍递增，正序号才替换。条目和工具 ID、操作 ID、seq、bindingEpoch、selectionVersion、拒绝原因、内容、顺序及能力不归一。

本项文件（只增加测试和清单，另改共享假脚本与本文）：`internal/daemon/parity_wire_test.go`（双实例、应答、重放、基础操作）、`internal/daemon/parity_diff_test.go`（归一与双向清单校验）、`internal/daemon/parity_stream_test.go`（流、工具、子代理）、`internal/daemon/parity_control_test.go`（审批、排队、中断、失败）、`internal/daemon/parity_reopen_test.go`（恢复、回收、分页）、`internal/daemon/testdata/pi_parity.tsv`（已知差异数据）、`tests/fake_rpc.py`（仅开关启用时同步实时/原生消息时间戳、模拟速度并记录发送时档位）、`TASK.md`。未改生产或既有测试的断言、跳过条件、超时。

与背景审查不同：controller 不仅支持工具起止；backend/pi/binding.go 已处理 tool_execution_update、失败标记及部分结果详情。现有逐路径测试并非双向门槛。测试建立期 10:52:43 的空清单探测用 -race -count=3 -timeout=120s，未设仓库惯用的 GORACE=atexit_sleep_ms=0，假子进程退出额外约 1 秒/侧；第 3 次 History/direct 时总命令超时（前两次已按空表报差异），不算通过。核对 transcriptRevisions 为 1、2、3 后限定序号归一，并按 tests/go-test.sh 的竞态环境重新验证；无单例等待或既有测试超时改动。

### 阶段 2 交接（历史记录）

- 阶段 2 于 09:49 UTC 合并且推送，main、origin/main 与远端 refs/heads/main 核实为 3d62a0b7dae12ed912d1a910da152d46ab1c6677。仅此阶段完成，不部署，不启动真实服务，不开始阶段 3。阶段 2 2026-12-19 07:30:01 至 09:49:39 UTC（约 2 小时 20 分）。截至交接整理，主会话累计输入/输出/缓存读 1485512/180799/77389719 token，阶段增量 747770/111512/55400870（不含子代理）。
- 3d62a0b 最终门槛：MOGU_CPUS=6 make test JOBS=3、MOGU_CPUS=6 make test-race JOBS=3 均 50 个执行单元通过；python3 tests/check-docs.py 检查 26 份文档、909 个链接、115 个示例和 86 个协议值通过；npm --prefix web test 为 61 个文件、984/984；MOGU_E2E_SHOTS=0 MOGU_CPUS=2 npm --prefix web run e2e 为 108/108，无跳过、取消或豁免。Go 与浏览器分别限于 0–5 与 6–7 核。Go 初次运行受下述环境问题影响，恢复继承的默认掩码后在同一干净提交补验两项，未改代码、测试、超时或断言。git diff --check、变更 Go 文件 gofmt -l、Web 类型检查通过。

09:08 UTC 维护者另行明确授权本次提交后整理历史，覆盖之前不推送、禁止改写 main 和中文标题的约定（固定区原文不动）：以 e5a9a2e 的父提交 2c3df0d 为底，含中间合并，整理为 MCP、阶段 0+1、阶段 2 三条英文提交。保留本地备份，核对最终文件树一致，以 44955bd 的完整 ID 作显式 --force-with-lease 更新 origin/main，远端前进即停。6 小时未达标或触发停问时写入“待我决定”并报告后结束。只动必要测试，逐文件列出。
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
- 121ac0c：只读查询示例、分叉与导入、重置提示、旧仪表盘偏好处理、E2E 夹具收尾。清空按钮仅在整批已确认且无历史变化时记为空，不以单一过滤页无结果为据。无旧分段/旧插件卡片动作的生产者，下一步删除其空协议字段和两端消费逻辑并保留现行行为；只跑必要的小范围行为检查。
- 09:17 UTC 维护者调整顺序：暂停余下开发，先合并原提交并更新远端。先备份 main 44955bd 和阶段 2 121ac0c；当前远端仍为 44955bd，未提交修改留在原工作树。只将已验收的 MCP、阶段 0+1 推上 main；阶段 2 在分支内合成英文提交，继续完成后按同一三条提交约定收尾。
- 09:18 UTC 已先行整理：MCP 6d90363 与原 4dbb515 仅差 TASK.md；阶段 0+1 57f8ee2 与原 main 44955bd 树相同；阶段 2 分支暂为 4492efb，与原 121ac0c 树相同，未提交 diff 哈希 4325f7c5 未变。backup/pre-squash-main-44955bd、backup/pre-squash-phase2-121ac0c 保留。精确租约推送后已核对远端 main=57f8ee21644fda980f7ef5bcf2727ba2635fc8db；仅阶段 2 验收后允许再快进。试验意图：补齐真实 v2 intents 及卡片原始报文检查；TCP 401 发生在设备认证前，不能导致误报设备凭据被拒，保留 Unix 401、认证 4401、无泄露检查。
- 红测确认 TCP 401 被误报，修正后 client、TUI 相关用例及 Web 类型检查通过。P6 另确认卡片 checklist 没有生产者（现行进度由列表行计算），检查原始事件，不额外订阅：初版测试给未订阅的连接新增订阅而触发原有隔离断言，已改回原事件流。发现旧 daemon.json 仅有展示 URL 时被用于配对监听地址，补反例并改用当前 urls 的回环夹具，保留回环、私网与显式地址验证。
- 09:24 UTC 分支收口：原始 sidebar/dashboard 帧证实无卡片级 actions、checklist，行级动作有效；端点及配对夹具现用 urls 列表，首轮暴露仅 url 的假端点，补齐后定向全过。原 sidebar 第 600 行浏览器失败直接按名称复跑 1/1 通过（6 秒），另有零搜索结果仍可清空非空归档的单测。Web typecheck 与历史、补全、watcher、剪贴板、插件、Pi/Codex rich trace、独立会话定向已过。git fetch 后 main、origin/main、分支父均为 57f8ee2。协议 Go 共 60 个 Method、16 个 Event；静态核对 13 个历史能力常量归零，协商方法仍在，移除 session.prompt / setModel / setThinking / thinkingLevels、plugins.setUsageSource。以下为不区分大小写的非测试源码 legacy/compat 逐行核对（按同一原因合列，路径相对 internal/daemon，T=internal/tui，W=web/src，均非 RPC 旧端回退）：
  - cmd/mogud/main.go:90、catalog/files.go:131、catalog/schema.go:53,143,153 指索引不兼容或可恢复备份；internal/client/client.go:49、internal/proto/proto.go:49 定义不兼容的错误和版本规则。
  - backend/codex/native/history.go:85 是 Codex 自身 historyMode；backend/codex/questions.go:85 禁止从原生旧请求推断授权。backend/pi/live_history.go:203 是现有进程；backend/pi/storage.go:38 是文件句柄 inode 核验；backend/pirpc/events.go:166 是扩展 UI 格式；fast.go:64 属原生 Pi 设置。
  - catalog/pi_applied.go:13,16,17、logical_alias.go:204 核实原生配置和写入凭证，不是按版本选择接口。driver/spans.go:12 为原生 reader 可选批读；mcp/httpmcp/service.go:36,99,148 是独立 MCP 传输。subsession.go:44 是 UUID 缓存键，toolview/revision.go:11 是原生读取器收据。
  - session/activity.go:54,209,215,216,225,227,228、activity_ledger.go:58,59,140,143、dashboard_stats.go:139,140,145,161 是无 ID 原生历史去重。session/files.go:142 为原生 get_entries 形状；fork.go:101 判断可用分叉；preview_metadata.go:23、projection.go:127、state.go:109,408 为原生字符串记录和 messages/entries。
  - T/config/themes.go:12 主题拼写；T/input/editor.go:408,581 是 Bubbles 键位和高度；T/render/dashboard.go:373、T/render/dashboard_widgets.go:111、internal/view/dashboard.go:91 为活动统计范围和 pi-goui 缓存说明；T/render/tool_display.go:653 为标题宽度。T/daemon_watch.go:25,93,177、T/popup_daemon.go:140,141,172,173、T/sidebar.go:477 拒绝或显示不兼容。
  - W/features/composer/images.ts:11,13、W/main.ts:12,14 清理废弃私有图片库（不读取）；W/features/sidebar/holdMenu.ts:48 防浏览器触摸重复点击；W/lib/pairing.ts:68,70,80、W/features/daemons/DaemonPair.vue:223、W/shell/App.vue:27,28 拒绝旧配对链接且不使用旧令牌。
  - W/protocol/client.ts:323,328、W/protocol/errors.ts:8、W/stores/daemons.ts:65,559,605,650 显示协议不兼容；后者 32,35,44,56,98,135,163,265,281,282,303,368,653 属浏览器已有地址/凭据的标记、重配与存储范围（不变更认证版本或扩展信任，不能接通 RPC v1）。本地凭据存储不在本阶段转换。
- 准备最终候选。完整门槛第 1 轮：make test、make test-race（均 JOBS=3、MOGU_CPUS=6）、python3 tests/check-docs.py、npm --prefix web test、MOGU_CPUS=2 npm --prefix web run e2e，依次执行，禁截图。未调整超时或跳过用例。
- 09:30 UTC 完整门槛 1（a01c427，父 57f8ee2）：普通失败 TestCodexToPiSystemSettingsWire、TestPluginSessionPiHistoryEvents；race 失败 TestPluginSessionPiHistoryEvents。文档 26/909 链接/115 示例/86 协议值、Web 61 文件 984/984 通过，E2E 107/108，secure.spec.mjs 的两条大帧结果预期协议 1、实际 2。按规定启动本分支与原起点 44955bd 的隔离归因：两个 Go 用例分别普通、race 各 20，以及 E2E 单文件单并发各 5；不重跑无关包。
- 09:33 UTC 修复后只回验受影响处：GOMAXPROCS=4 go test -race -count=10 ./internal/daemon -run '^TestPluginSessionPi(HistoryEvents|Stream)$' 与 secure.spec.mjs（3/3）均过。原起点跨后端同断言失败保留原样。fetch 再核实远端与候选父均为 57f8ee2，准备对更新后的候选完整门槛第 2 轮，同 1 轮五项、浏览器并发与 CPU 配置。
- 第 2 轮改进调度：在本机 16 核的默认半机预算内分开 CPU；Go 普通→race 限 0–5，浏览器限 6–7，使用独立沙箱；文档和 Web 单测在浏览器开始前跑完。全量测试范围及浏览器配置不变。
- 09:40 UTC 第 2 轮 7fa3146，五项全过，无豁免。Go 普通与 race 各 50 个执行单元成功；文档 26 份、909 链接、115 示例、86 协议值；Web 61 文件 984/984。浏览器首次结果未被工具留存，未算通过；同一干净提交仅补跑 E2E，退出码 0，108/108、跳过 0。测试使用沙箱，不接真实模型、不动真实服务。
- 09:41 UTC 收尾：阶段 2 相对 57f8ee2，除本文外 388 个文件 +6174/−7983；测试、探针和共享夹具 201 个（新增 3，未删测试文件），清单随交接附件。未模拟真实断电。主会话截至收尾前输入/输出/缓存读累计 1472404/173676/75772790，本阶段增量 734662/104389/53783941 token。阶段 2 最后一次折叠仅写本文的验收记录；按“待合并的最终提交”要求在该提交核对五项门槛，结果、最终提交号与推送状态另附，禁止再改代码或启动下一阶段。

维护约定：开始或恢复、切换清单项、大块删除前、范围不明或偏离、合并前、上下文压缩后，重读固定区“维护者的决定”和本阶段；核对合并历史。完成一项、做选择、核实事实、遇阻或长命令前即时更新本区，随阶段分支提交，不改固定区。合并后在下一分支核填提交、压缩结果，最后随总报告附本区并删除文件。

## 待我决定

**2026-12-19 14:46:58 UTC，阶段 3 第 2 项，触发固定区停止条件 3.b。** `web/e2e/codex-live.spec.mjs` 的 `Codex stays live after event burst` 在三个完整门槛均失败。头两次是 :100 订阅 6 对 2，第三次是 :82 未跟随 progress 2199。断言不同，但用例相同；即使起点也复现过末行问题，仍须停止。不继续归因、修复、运行门槛或发布。未合并，未推送。待复核本地 phase-3/parity，HEAD 5419ee7dc7fa34ff4b8d32d28fcf8e99353d4e72，tree 4c10c720b1badfbe6ec394fde61b6dd467f1d692，远端复核分支仍为 f1eb661，main 未移动。

- 最终候选差分：14:38:32–14:43:22，在独立 tests/e2e-env.sh 沙箱 GOMAXPROCS=4、GORACE=atexit_sleep_ms=0 下执行 `go test [-race] -count=20 -timeout=600s -v ./internal/daemon -run '^TestPiParity$'`。final3-normal 普通 20/20（113.190 s，直连 47.672、对端 65.407），final3-race 竞态 20/20（176.270 s，直连 78.093、对端 97.420）；每种各 300 对、600 次路径执行，均退出 0。格式与候选 diff 检查通过。
- 完整门槛 3：14:43:27–14:46:58，`MOGU_CPUS=8 make verify` 退出 2，/tmp/mogu-verify-zl1navl8，外层 gates3 及差分日志在 /tmp/mogu-event.FPo3GE5b。文档 26/909/115/86、Web 61 文件 984/984、Go 竞态 50 执行单元通过。浏览器 MOGU_CPUS=2，107/108，退出 1；long output、large tools 此轮通过。Go 普通退出 2，唯一失败 TestCodexToPiSystemSettingsWire（transfer_pi_wire_test.go:26，目标会话属性和两条交接内容的组合断言，日志仅打印条目），新故障尚未归因，未豁免。上轮 TestRoutedPiFork 已通过。未改 Web 或 Codex 测试。
- 决策选项：① 保持暂停，在本地先复核候选和失败日志，不耗剩余实施预算但不交付复核分支。② 明确授权越过本次 3.b 停止点，限于上述两例先诊断再决定修复和重新验收；有额外耗时和触及第 2 项以外代码的风险，不改变断言、超时或其他门槛，未通过不发布。③ 分开处理基线滚动问题和本分支转接失败，需明确后续责任和恢复条件，当前仍不发布。
- 14:47:09 UTC 停下记录时，本段约 3:17:02，计入第一段后约 4:06:38，六小时预算剩约 1:53:22（不计后续确认等待）；主会话输入/输出/缓存读 3163739/328847/116006608，本段增加 807444/60468/21743127，不含 Worker。

### 受限恢复：仅修正交接用例，完成后继续暂停（2026-12-19 UTC）

- 维护者先授权 14:50:43–14:58:15 只诊断两例，后于 15:03:40 恢复时仅授权修正 `TestCodexToPiSystemSettingsWire` 和定向验证。上方停点记录及三轮完整门槛的原始结果、失败次数不变；未运行第四轮，Web 未豁免，复核分支未发布。下一次完整门槛及发布均须另行授权。
- 第三轮普通 Go 故障：5419ee7 与阶段起点 4da8ae0 原用例在普通/竞态各 20 次均通过；隔离副本在已结算草稿查询完成至投回 actor 之间暂扣 75 ms，两版各 3/3 复现。只有首次快照的 Source 条件为假，稍后同一目标变为 available、Source=pi，正文和权限未变。原门槛仅打印条目，未记录当时 Source。诊断证据见 /tmp/mogu-event.FPo3GE5b/diag3-transfer-*。
- completed 不保证首次快照已经发布身份。仅修改 internal/daemon/transfer_pi_wire_test.go 中该测试：在原 3 秒内等 available 和至少两条消息，随后对同一快照核对目标 LogicalID、Source、ReadOnly、恰好两条、角色和内容。后续提交使用该快照的 SelectionVersion。保留原目标约束、重启后四条及内容、两次输入各一次检查。用具体不匹配项和非敏感元数据代替输出整份回执或正文。未改生产、投递、历史、超时或重试。
- 定向验证：每次独立 `. tests/e2e-env.sh` 并校验沙箱 HOME，GOPROXY=off、GOMAXPROCS=4、GORACE=atexit_sleep_ms=0，`go test [-race] -count=N -timeout=600s -v ./internal/daemon -run '^TestCodexToPiSystemSettingsWire$'`。15:04:11–15:06:07，日志 /tmp/mogu-phase3-transfer.hQWW0V1A/，各前缀含 .cmd、.log、.exit、.start、.end。下表为 Go 包耗时及命令墙钟（秒），负控仅在临时 git archive 中执行，未入库。

| 前缀 | N | 结果 | 退出码 | 包 / 墙钟 |
| --- | ---: | --- | ---: | ---: |
| delay-before | 3 | 旧测试，同一 75 ms 延迟，3 次均在原 :26 失败 | 1 | 0.851 / 4.913 |
| delay-after | 3 | 新测试，同一延迟，3/3 通过 | 0 | 1.266 / 5.023 |
| wrong-source | 1 | 单独篡改已确认快照来源为 wrong-instance，命中来源断言 | 1 | 0.234 / 4.441 |
| wrong-body | 1 | 单独篡改已确认快照助手正文，命中正文断言 | 1 | 0.234 / 4.000 |
| normal | 20 | 无注入，20/20 | 0 | 7.007 / 8.551 |
| race | 20 | 无注入，-race 20/20 | 0 | 10.615 / 13.791 |

15:07:05 UTC，gofmt、git diff --check、固定区逐字核对及 `python3 tests/check-docs.py` 通过（docs.exit=0）。按前次 4:06:38 加诊断 0:07:32、本次 0:03:25，累计 4:17:35，剩约 1:42:25，不计确认等待。主会话输入/输出/缓存读 3206183/343062/119852506（不含 Worker）。

## 其他问题

- **Web 独立问题：重连后失去末行跟随（未解决、未豁免）。** 第三轮 `codex-live.spec.mjs:82` 的 event burst 未跟随 progress 2199。诊断时使用 `MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/codex-live.spec.mjs`，4da8ae0 与 5419ee7 各 5 轮均在第 5 轮失败（各 1/5），另两例均 0/5。证据 /tmp/mogu-event.FPo3GE5b/diag3-browser-*。临时副本只读观测另跑各 4 次，起点 0/4、候选 1/4；diag3-scroll-5419ee7-4.log:253–318 显示重连替换快照时距底 28px，不满足 TranscriptView.vue:422 的 <24px，following 由 true 变为 false。末行已渲染，最终 top 约 2055px，视口底部 802px。未确定临时高度差的具体来源。交由独立任务处理，未修改 Web 或夹具。
- **另案：连接和订阅计数异常。** 第一、二轮的 :102、:100 是计数断言，不是上述视口检查；双侧单文件复测未重现相同计数，详细结果见下。无证据证明与滚动问题同源，未解决、未豁免。

- 第 2 项候选 7652095：final2 普通 20/20（115.755 s）、竞态 20/20（176.212 s）。完整门槛 2，14:28:53–14:32:26，`MOGU_CPUS=8 make verify` 退出 2，/tmp/mogu-verify-rlolrrx7；竞态 50 个执行单元、文档、Web 单测通过。上轮 Go 故障全部通过，普通测试本轮仅 TestRoutedPiFork :148 报 identity_pending，浏览器 105/108。
  - fork2-*：7652095 与 4da8ae0 各单跑 `go test [-race] -count=20 -timeout=600s -v ./internal/daemon -run '^TestRoutedPiFork$'`，两端两组均失败 0/20。按回归处理。操作完成和出现用户消息并不证明分叉所需身份已确认。隔离副本将首次提示后的 get_entries 应答异步暂扣 500 ms，forkfix2-red2 复现 identity_pending，原 8 秒预算内追加公开 availability=available 前提后 forkfix2-green2 通过；未改协议、生产、超时或重试，两个 fork 测试普通/竞态回验通过。
  - codex-live 同样三项计数在完整门槛中第二次失败。browser2-* 按下方相同单文件命令各 5 轮，7652095 三项均失败 0/5，4da8ae0 前两例 0/5、burst 1/5（:82 末行未跟随，非 :100 计数）。计数故障单跑仍无法复现；末行问题属于基线不稳。首例额外连接后在 stop 之前失败，同一 spec 的后两例可能还会自动订阅此前未停止的忙碌会话。计数符合这一解释，但没有逐帧身份和断连原因证据，不作定论；不改 Web、Codex、并发、断言、超时或停止规则。

- 第 2 项候选 bf8ea00：d32c3ba 修正采样后 final1 普通 20/20（115.951 s）、竞态 20/20（176.744 s）。完整门槛 1，14:05:14–14:08:58，`MOGU_CPUS=8 make verify` 退出 2，/tmp/mogu-verify-3_iyn0gx；文档及 Web 单测通过，Go 两种模式退出 2、浏览器退出 1。下列为全部失败及归因。
  - TestDependencyDirection 普通和竞态失败，明确回归：新 driver 通过展示契约让原生回放间接依赖 view。archfix1-red、archfix2-red→archfix2-targeted。478ea78 将上下文契约和过滤函数原样移至 driver/contextdata；收紧 native 白名单至此叶包，该包不准依赖任何模块内包，未放宽原隔离。
  - TestPluginSessionSecondaryPiWire 两种模式、TestPluginSessionRoutedPiWire 普通失败。g1-版本-场景-模式：两例单独 `go test [-race] -count=20 -timeout=600s -v ./internal/daemon -run '^TestPluginSession场景PiWire$'`，4da8ae0 均失败 0/20；bf8ea00 前例两种均 20/20 失败，后例均失败 0/20。两例按回归处理。前例依赖尚未显示的用户行，后例首次观察到插件前后日志从 [1 51] 到 [1 53]；plugfix1-gated-red3 证明在插件执行前后台 get_session_stats 的请求和应答就可占用这两行。b52f020 以专用静默夹具保留原无实时块场景，读取前同步后台刷新和历史证明，不放宽原计数、日志等值、隐私、冷热与上下文断言。受控回验 plugfix1-{gated,history-gated,stats-gated}-green 通过，普通及竞态各 20 轮通过。
  - codex-live.spec.mjs：long output :102 连接 3≠2、large tools :100 订阅 2≠1、event burst :100 订阅 6≠2。两端各 `MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/codex-live.spec.mjs` 单文件串行五次（browser1-*），三例在 4da8ae0 和 bf8ea00 都失败 0/5。计数断言归无法复现：三项数值与阶段 1 记录完全一致；直接核查的 Web 连接/补丁/订阅、WS 发送、Codex 事件生产和脚本未改，共用分发仍对没有 Live/State 的 Codex Display 走原路径，没有窗口重置或数据内容断言失败，不能据此断言时序原因。未改产品或测试。另在起点绑核 6,7 单跑三次及全套一次，分别 1/3、1/1 复现的是 burst :82 没跟随末行，非上述计数；单核三次和两目录共享两核六次均通过。同目录并发尝试有三次 Vite 锁冲突未进测试，不计用例。原始证据 pinned1、browser-suite、onecpu1、pair1、shared1。

- 阶段 3 第 2 项差分预检（非完整门槛）：ed0418e 普通 20/20（128.754 s），竞态 18/20（202.689 s）；accept-race 的 Queues 两次在 run 完成而 steer 尚未结算时读到 accepted/5，预期 completed/8。沙箱 GOMAXPROCS=4、GORACE=atexit_sleep_ms=0，独立 git archive 的 f1eb661 与 ed0418e 各跑 `go test [-race] -count=20 -timeout=600s -v ./internal/daemon -run '^TestPiParity$/^Queues$'` 均失败 0/20（sample-版本-模式）。按本次修改范围内的回归处理，未豁免。逐操作结算没有跨 ID 原子性，查询又直接读索引。隔离 overlay 在两笔终态之间等首次查询再放行，qterminal-red-{f1eb661,ed0418e} 均失败 1/1（8 对 5），确认原采样缺陷也存在于第 1 项。只在测试用原 5 秒等待已接收输入终态，保留原正式查询、完整差分与顺序；qterminal-green-ed0418e 同时序先读 accepted/5 后读 completed/8（退出 0），篡改最终 seq=99、持续 accepted、未知状态的三组反证均退出 1。未改生产行为、账本或清单。

- 2026-12-19 11:06 UTC 阶段 3 第 1 项验证期间，另一路工作将 refactor/worker-leaves 合入 main（reflog 11:06:06，3e3f19add67e45a0b2d101712ebeaaf8ee8b54f6），origin/main 于 11:06:14 更新；已对照 git ls-remote。相对起点 4da8ae0 另改 11 个文件，涉及 Worker 投影，与本项 8 个改动路径无重合。不能说 main 自开工以来没变。本工作只保留获准起点上的 review 分支，未更新、回退或合并 main；验证仅属于该分支，不代表新主线或合并结果。后续整合最新主线时应重测，尤其检查 Workers 场景，不沿用此处结果。

- 阶段 2 最终提交环境归因：为保护临时日志而设置的 umask 077 误传给测试，TestPluginStateUnsafe/perms（internal/daemon/plugin/state_test.go:139 “perms”）和 TestDevicesFileFailsClosed（internal/daemon/pairing_test.go:544 “public daemon started”）预设公开 0644 的夹具实际变成 0600，普通、race 均失败。按两侧对照归入基线可复现的环境问题，不是生产回归。分支 3d62a0b 与起点 44955bd 均在 tests/e2e-env.sh 沙箱，执行 umask 077 或默认 0022，然后 GOMAXPROCS=2 go test [-race] -count=20 -timeout=600s ./internal/daemon/plugin -run '^TestPluginStateUnsafe$' 和 ./internal/daemon -run '^TestDevicesFileFailsClosed$'。077 下每一项每一侧普通和 race 都失败 20/20，0022 下都失败 0/20。只恢复测试进程原有环境，不修改凭据或文件权限规则。

- 阶段 2 门槛 1 a01c427 对原起点 44955bd，Go 均在 tests/e2e-env.sh 内单独执行 `GOMAXPROCS=2 go test [-race] -count=20 -timeout=600s ./internal/daemon -run '^用例名$'`，以下为失败次数（普通、race）。
  - TestCodexToPiSystemSettingsWire：第 26 行暂态快照断言（两条内容已出现，live-1/0、live-2/0）；分支 0/20、0/20，起点 1/20、0/20，同一断言。已证实基线不稳定，不改、不跳。
  - TestPluginSessionPiHistoryEvents：本轮普通和 race 均在 plugin_context_test.go:205 得到 227 字节而非 unavailable。两端均 0/20、0/20，但修改过包与夹具，按回归。真实索引让 publish 异步检查路由，测试向第一个 actor 任务后插入事件时可能先收到该检查而非快照任务；按现有 stream_display_test 做法隔离该旁路，不更改生产逻辑或原事件断言。
  - `MOGU_CPUS=2 MOGU_E2E_JOBS=1 npm --prefix web run e2e -- e2e/secure.spec.mjs` 分支 5/5、起点 0/5；大帧两条 daemon.info 回复版本预期 1、实际 2。按回归同步为 2，保留大帧、顺序、撤销、4401。

- 阶段 2 静态复核发现起点已有的潜在问题（未复现）：直接 Pi fork 若带有类型错误的无关 SessionRef 字段，通用解码可能失败而未走尾检查，随后仍解析 fork 专用参数。见起点 server.go:877–891、fork.go。未改投递账本或在本阶段另行修复。

- 门槛 4：`MOGU_CPUS=6 make test-race JOBS=3` 唯一失败 TestPluginOpenContextLimits（plugin_context_test.go:343，plugin interrupted or timed out）。两端沙箱 `GOMAXPROCS=6 go test [-race] ./internal/daemon -run '^TestPluginOpenContextLimits$' -count=20`，各普通、竞态均 0/20。起点 f64e818 额外 8 个独立沙箱共享一核，各 `MOGU_CPUS=1 bash tests/local-cpu.sh bash -c '. tests/e2e-env.sh; GOMAXPROCS=2 go test -race ./internal/daemon -run ^TestPluginOpenContextLimits$ -count=4'`，同一断言 :348 超时 9/32；属于基线不稳定，未改它。
- 门槛 3：`MOGU_CPUS=6 make test-race` 出现 TestCodexLiveSteerAfterLongOutput（EOF）与 TestWorkerExampleModeHeader、TestWorkerExampleDeferredRunningCard（Lua 注册超时）；沙箱 `GOMAXPROCS=6 go test [-race] ./internal/daemon -run '^用例名$' -count=20` 逐项分别在 f64e818 和 9f9d5a9 普通、竞态均 0/20。起点另做并发归因：5 个独立沙箱限在同一核（每个 `MOGU_CPUS=1 bash tests/local-cpu.sh bash -c '. tests/e2e-env.sh; GOMAXPROCS=2 go test -race ./internal/daemon -run ^用例名$ -count=次数'`，Codex 一份 8 次，两个 Worker 各两份 100 次）；依次复现相同 EOF 2/8、插件超时 12/200、5/200，均归基线不稳定，不改代码、用例或超时。codex-live.spec.mjs 按下列单文件命令重验：event burst:82 两端各 1/5 未跟随 progress 2199，另两例各 0/5。
- 阶段 1 门槛 1：沙箱 `GOMAXPROCS=6 go test [-race] ./internal/daemon -run '^TestCodexToPiTransferWire$' -count=20`：分支普通 1/20、竞态 3/20 失败，起点均 0/20，`source changed before ACK`。回归：临时诊断见 MessageCount=0、MessageIndex=[0,0]，正文不变但随后更新为 2、[1,2]。在相同 5 秒内要求源历史已确认索引后再采样，保留双端 DeepEqual；修复后两组均 0/20。
- 阶段 1 门槛 1：`MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/codex-live.spec.mjs` 各 5 轮，两端 long output、large tools 都失败 0/5，event burst 各失败 1/5（:82 最后进度行不可见/未跟随，基线不稳定）。全量首轮三例分别在 :102 连接 3≠2、:100 订阅 2≠1、:100 订阅 6≠2。前两项归无法复现：直接核对的浏览器连接/订阅代码、web/e2e、web/src、WS 发送队列与写循环均未改；daemon 移除混合投影分支，不涉及这些单一原生会话的订阅逻辑。起点额外以 2 核整套浏览器验证两次均未见三例计数失败；系统 Chrome 另复现阶段 0 手机抽屉超时。未改这些用例或连接逻辑，不以重跑代替完整门槛。
- web/e2e/mobile-nav.spec.mjs:241：系统 Chrome 149，`MOGU_CPUS=6 MOGU_E2E_JOBS=3 MOGU_E2E_SHOTS=0 npm --prefix web run e2e` 全量 1/1 次等待 aside[aria-hidden] 超时（/tmp/mogu-e2e.Q4RB1H）。锁定 Chromium，`MOGU_E2E_JOBS=1 npm --prefix web run e2e -- e2e/mobile-nav.spec.mjs` 单文件 3 项通过，维护者记录单并发 3 次通过。只记录，不修复。
- internal/daemon/catalog：`MOGU_CPUS=6 make test` 两轮中 TestMultiBackendCancelledIndexRead 第一轮过、第二轮失败（1/2），阶段 1 在 f64e818 原代码上以 `. tests/e2e-env.sh` 沙箱执行 `GOMAXPROCS=1 go test ./internal/daemon/catalog -run '^TestMultiBackendCancelledIndexRead$' -count=100 -v`，普通失败 99/100，加 -race 失败 60/100；改为 GOMAXPROCS=6 分别失败 0/100、0/100。均为 sqlite_test.go:30 `cancelled read reported <nil>`。database/sql 的 Rows.awaitDone 异步发布取消；WAL 下 a.Get 走 a.rd，不必等 a.db 归还连接，因而原测试可能过早读 Rows.Err，且未验证原池连接回收。
- 维护者提供：TestCodexBurstBeforeReceipt/steer_and_interrupt 曾在全量读帧遇 EOF 1 次（总轮次未知），沙箱内 `go test ./internal/daemon -run '^TestCodexBurstBeforeReceipt$/^steer_and_interrupt$' -count=20` 单跑失败 0/20。只记录，不修复。
