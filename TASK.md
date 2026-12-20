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

## 从这里恢复｜阶段 4（2026-12-20 UTC，以下为最新授权）

实施 4.1–4.5、隔离验证、必要的 main 整合、阶段提交、独立复审、快进发布 review/phase-4、准备单条英文候选并完整验收。另授权小范围浏览器稳定性优化、阶段分支整合 PR #1 并统一验收（14:41 记录）。不合并或推送 main、不强推、不删引用、工作树或旧证据、不部署、不开阶段 5。持续尝试与归因规则见下；后文阶段 3 快照保留供查证，不代表当前状态。

- 08:18 起｜4.1，phase-4/controller 独立 .worktrees/phase-4；本地、跟踪与远端 main = 4e667ddcd56acc70006d1d54504776919b4b3cdf，和 phase-3/parity、远端 review/phase-3 = 62a3c7749b678274e1e2ae325785bba9ad2d03fd 同树 40c8d5b33719417f3265fe7a2001addf6921d467。阶段 3 已合并，第八轮五项无例外，三批修正获认可。原工作树干净。首批只读调查切换、actor 与测试映射。累计全量 0、失败 0。
- 口径：git ls-files 仅 internal/daemon 直属 *.go 排除 *_test.go，wc -l 合计 19739；handle.go、route_send.go 的 struct 花括号内非空非整行注释物理行分别 68、53。证据根 /tmp/mogu-phase4.udlCZkJ0（除另注外均为该目录下 .log/.exit，沙箱与假后端）。清单 27 条均为表现差异；先从未改代码重验 TestPiParity、首实例创建、恢复与冷开。

- 08:34｜baseline（PATH 缺 go，沙箱断言退出 88，未执行测试；统一加 /usr/local/go/bin 后恢复）、baseline1（go test -race -v -count=1 ./internal/daemon -run 含 TestPiParity、创建/预览/选路/恢复/冷开/别名/变更 7 例，0）：原版 15/30 全过，27 行仅表现差异。只读调查确认需把文件别名和执行选择解耦。用隔离 Config 的未导出函数槽（仅 _test.go 安装直连），在 actor 内查真实 client / routes.writer、新建、冷读与续写；普通夹具不注入。保持原比较器、TSV 及所有断言。

- 08:35｜reference 编译误用 require.Equal（非行为红灯），改用 require.That；reference1 同筛选 race 通过，双路均断言真实 writer。4.2 先用未注入的第一实例创建、冷重开、文件别名和续写做反证。

- 08:36｜4.2：switch-red 断言首 writer 实测 direct；改新建及 openLogical 执行选择，原生主文件别名继续作为公开身份而非 writer 选择。switch1（定向 race）TestFirstPiController 和 15 双路通过；失败：PiDraft 四组设置（无 setter，漂移未拒），UnconfirmedExit 两分支停机异常，ColdOpenMutation... 冷读未达标。非路径未切换。下一步整包诊断聚类，再按首个偏离事件分解，先查 Open 设置、退出身份确认、冷读 span 和句柄别名。

- 08:39｜4.2 / phase-4/controller，HEAD 3f0c3b2 / c0c9ed58ff15bbd8281fadcd9d5090c6dcbaf226，远端 main 仍 4e667dd，累计约 21 分，完整 0 轮。switch-pkg1（MOGU_CPUS=8 make test PKG=./internal/daemon，退出 2）72 个顶层失败，逐例、行号和断言见日志；新旧 writer 和无注入探针已排除误选路。复盘：初始设置缺 setter/校验 → OpenRequest 明确带创建设置，仅延续首实例原行为；fork 缺 ParentFile → 同步父别名。其他故障按模型目录缺字段、启动未载入既有记录、退出/回收、流及队列、旧假设分组，不能视为基线或改弱断言。批次 2：下沉创建设置，调查其余组；已有 4 个切换源文件、首实例测试及任务记录，另改 driver.OpenRequest。

- 09:04｜约 46 分，批 2 eb0c2866（部分完成）已收齐；/tmp/mogu-pi-initial.vAH5Sagw/{before,after,adapter,final} 定向 race：初始设置 5 红变 2 红，适配器 10 绿。复盘：非 setter 缺失，空草稿在额外身份读取时超出预期调用序列，设置失败后的空文件未处置；恢复首次统计，已证明为空时不为展示二次读状态，失败时只允许确认退出、身份一致、无对话的草稿清理。只读调查另定位目录遗漏、既有历史未投影、退出未区分回收与非零退出、选中文件替换防护旁路、无关联原生运行缺展示、对话框和队列确认缺口；优先修原生选择和启动，计划按各组逐项验证，不沿用全绿假设。

- 09:14｜4.2，约 56 分，批次 2/完整 0。directory（定向 race，除 EventFlood 均过）证实补齐当前模型/目录而不扩大可选路由，startup 定向 race 15 过/9 败，部分头、拒绝设置清理、替换文件、首实例探针及双路通过。剩余：首实例 fork 应只返回原 File/ParentFile；设置确认 4 次读取而非 2 次（实为预填历史再读，非空白草稿）；退出未退休、列表、转移预留、统计及噪声仍失败。改用确认时的显式叶再校验磁盘、修 fork，补状态/组件/通知/编辑器以及非审批表单。扩大检查 switch-pkg2 按实际断言分组。

- 09:17｜4.2 约 59 分，main 4e667dd，3f0c3b2 上未提交切换及配套修复，完整 0。switch-pkg2 同包普通 2，45 项顶层失败（前轮 72，逐例见两份日志）。目录、设置/重试、父子 alias、UI 显示、半头已获改善；新增 unsaved：所选游标未落盘应保留私有而非创建失败，仅以磁盘复核归属。下一批 3 依次独立核异常退出清理、未关联原生活动展示、提交前无副作用重查、插件授权、跨实例目标在崩溃时的归属、冷读列表。严禁用展示状态作回执，禁止已尝试写入的请求自动重发；主协调先定只读 CheckNext 边界。

- 09:35｜批 3 91ddb52a 全收，累计 1:17，4.2，HEAD/主线未变，41 跟踪文件和 3 新文件，完整 0。退出 /tmp/mogu-phase4-pi-exit.bS2M2OdW/、刷新 /tmp/mogu-pi-next.{FrjO9ReP,1hb9PmNA}、原生活动 /tmp/mogu-native-run.NJOEOX86、预览 /tmp/mogu-p4-focused.{Hakep3BM,2y5D6kUn,h9eGzBix} 的定向 race，前两组绿，后两组部分通过；交接及插件未保留 worker 日志，须主会话复验。复盘：Activity 增加源自迟到的 HistoryStable，交接前只读重证一次；原生展示不能替代结算；压缩/订阅修订竞跑、列表/创建公开时机未清。下轮 switch-pkg3 核同一工作树整包竞态及逐例差异。

- 09:42｜switch-pkg3（MOGU_CPUS=8 make test-race PKG=./internal/daemon，2）余 21 顶层。复盘：多组经整包复验通过，仍有二次尝试失败项；按日志逐例保留。绑定拒绝未清本地 active 导致新 ControllerPiDisplayACK；其他分别聚类：首实例校验（来源漂移、工作者原有拒绝原因）、并发批准（同原生 ID 不应撤销无关令牌）、异常帧及助手失败提示、Git 刷新、旧闲置探针（原探针只查 piSettlement）、原生改名、流时序和读回。先分别恢复显式校验、精确令牌撤销及标准事件提示，探针改查 controller 当前代 settle 对象的实际重试，不查显示或派生状态。随后做 diagnostics 定向 race 和依赖清理，绝不提前删直连。

- 09:46｜diagnostics race 1：来源拒绝、工作者权限、Git、助手失败/跳帧、结算探针改查实际对象等通过；仍 3 红。复盘：同时覆盖两个不同既有审批约束，首实例碰撞只撤同一 ID，其他实例原来撤所有，统一收窄会导致 RevokedReuse/controller/interleaved 丢保护。新读前置同样不能改后续实例，DisplayACK 的 rejected 后无 settled 却有新请求，后续实例应保持原检验。仅在组装时区分原有主文件实例，仍只有一种 writer。Flood 先追踪具体失败位置。

- 09:48｜diag2（overlay 仅打印创建前后的错误类型，1）审批两种约束及原控制器 rejected 后 next 已绿。Flood 唯一余项，floodReads（1）实测设置 3/3 读均被超越，模型匹配且每次距截止仍 >1.98 秒；排除超时与 setter，本例仅首个 get_state 前 3000 个事件，排队未排空被误算为后续读期间的新事件。按 stdout 已入队数量在启动应答前排空对应前缀，不放宽重试，不忽略有效帧。

- 09:51｜累计 1:33，完整 0，批次 3，仍 4.2。floodFix（定向 race，0）同时回验超量事件、分叉不可读来源、真实申请与超越设置、次实例拒绝再提交、对话框、诊断及压缩。第 4 批前定 LiveRenamer（LiveRename 上限、当前 writer 确认、写前核变更资格），处理启动中改名、队列中止、身份漂移、流式夹具时序及 rich journey 的已知展示 ID 差异；初始 72、二次 45、第三次 race 21 和每个分组失败保留原日志。

- 10:08｜4.2 累计 1:50，批 4 9f552735 已收，完整 0，3f0c3b2 上未提交。三组定向通过：中止保留队列及空闲状态、身份漂移失败回收、真实 ACK 后增量流及加入者全量比对；原有 pre-ACK 拒绝测试仍保留。在线改名两项余红：fs.files 走只读拒绝，手工注入实例未声明 LiveRename，修其授权和测试声明；rich journey 按已知差异用实际编号断言 eN，并保留冷重开精确逐项检查。下一步主会话整包复验。

- 10:10｜switch-pkg4（整包 race，2）主会话复核后余 3：能力上限测试缺新声明，空草稿首轮转录误查未公开成员，rich journey 把所有热 ID 当原生。journeyTrace 观察到持久化 user 用 eN，assistant 用轮次内 live-M（含工具偏移），冷读逐项仍为 eN。修正三处且保留准确断言。

- 10:11｜switch-last（定向 race ×3，0）。首实例新建/文件及逻辑别名/重开/续写实查，双路仅 TestPiParity 注入，标准默认路径无回退。完整轮 1 即将对独立切换提交执行 MOGU_CPUS=12 make verify，脚本浏览器 2，内容哈希及结果以 switch-verify1.log、.exit 为准。远端 main 仍 4e667dd，未发布。

- 10:16｜完整 1：ad254a9d5b0cf7759c1273db2574841b26f291be / e0aa7f75449f178e01339ac0b5dd973905ce450d，main 4e667dd，MOGU_CPUS=12 make verify 退出 2，/tmp/mogu-verify-85wzcuoq（docs/web 0、Go 普通/race 2、E2E 1）。Go 各 1 次：TestCodexBurstBeforeReceipt EOF、TestCodexCompactHandoffTarget writer busy。浏览器各 1 次：sidebar/FORKED_CHILD、journey/Journey source、summary/update_plan、codex-live/progress 1099 超时。复盘：切换前置读、事件顺序、原生标题/工具行与真实负载待区分，非双路漂移证据。先固定起点和本提交，逐 Go 用例两侧 20+20、逐浏览器文件两侧单并发 5；独立只读查触发机制。4.2 不删代码。

- 10:34｜完整 1 归因：固定 git archive 两侧（current ad254a9、base 4e667dd），round1-{current,base}-*.{log,exit}。两个 Go 用例逐个 go test -run ^Test…$ -v -count=20 -timeout=600s 加/不加 -race，独立沙箱 GOMAXPROCS=4，共 160 次均 0 失败；属改动包，未证实基线前按回归处理（已有 Burst 历史，需负载对照）。浏览器逐文件 MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/<name>.spec.mjs：sidebar、journey、summary 在 current 各 5/5 失败，base 各 0/5，判回归。codex-live 两侧 0/5，暂按未证实回归。批 5 ccf6bb45 只读已收，累计 2:16：确认 controller 少了结算刷新发现，plan 假后端等 UI 放行才 ACK（保留拒绝前不显示保护），改名无 set_session_name，怀疑显示先于结算。另查出发送前未关联事件和排队重试退出顺序两处风险，先注入证明并修复。

- 10:57｜4.2，批 6 cae14b76 收齐，累计 2:39；维护者认可 4.2 验收后交新会话，停在删直连之前。两项竞态已先红（无关结算错误完成；关闭先回错误使队首失败）、再绿，queued 头退出顺序和无关回执新增测试。sidebar 5 轮均通过，Journey 仍 4/5 失败，观察到 rename 在 accepted 时到达，无原生改名；接收最后一段文字后须等界面退出工作态再操作。保留所有原断言，不重试、不改变生产授权。summary 假后端单次 ACK 移至等待计划卡片之前。下一步定向 race 与 3 个文件独立复验；暂不做 4.3–4.5。

- 11:00｜browser-fix（MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0，journey/sidebar/summary 1+16+3，0）、after-receipt（定向 go test -race -count=3，0，含双路、首实例、两处竞态）。已保存批 6 原始复现摘要 batch6.json。30 分复盘：codex-live 隔离 5+5 无复现且普通构建前端和 keyed 流算法未改，仍须排除资源竞争；用基线同预算并发实例作补充归因，不作为完整验收。

- 11:02｜4.2，累计 2:44、6 批，完整 1 轮后额外基线证据见“其他问题”。定向修正准备提交；本轮前检查远端 main 未变，git diff --check 通过。第 2 轮在同一提交运行 MOGU_CPUS=8 make verify，浏览器 2，证据 switch-verify2.log/.exit。仍未删除参照、未发布。

- 11:07｜完整 2：8413d56c6ed4de7efd30e4e600ff862b7fd8baab / 6e319f6c70fe2dbd5ea46f0fcbc41833b1f7c546，main 4e667dd，/tmp/mogu-verify-yf2j0gu9，docs、Web 单测、Go 全量及 race 均 0，浏览器 1，make 2。第一轮 3 处浏览器回归都过；只剩 codex-live/long output 同一 progress 1099 超时（完整累计 2，已证基线同断言）。复盘：不是前 3 例传递错误，未改时间和并发；独立两侧单文件各 5 次回验，与完整执行共核条件对照，探查高负载竞争而非重复赌绿。

- 11:09｜round2-{current2,base}-codex-live-*：8413d56 与 4e667dd 单文件单并发各 0/5。复盘：两轮均将 Go 全量与浏览器并行且浏览器使用后两核；下一轮用验证脚本内置 MOGU_CPUS=2 串行运行各门槛，浏览器两核及用例并发仍同 CI；不改测试、不延时、不跳项。本轮只有 TASK 工作区追加，代码与第二轮相同。若仍失败以实测为准，不能以单跑替代完整。

- 11:22｜完整 3：88f924ee842288727255bb0238a6988259e81fd3 / 4c6666483625e688123315b8c4203f16fb27eaaa，main 4e667dd，MOGU_CPUS=2 make verify 2，/tmp/mogu-verify-hprrqw37。docs、web、浏览器 0（含 codex-live），Go 普通/race 均 2。普通首次：ColdOpenMutationAndMethodsWithoutSessionLocks:431 改名 busy、PiDialogOverlapIdleWire/controller:169 结算后 close busy；race 首次：MultiBackendLogicalPiSourceAndProject:371 漂移误报 handoff_required、runtime.TestCloseReclaimsDescendants:115 退出身份未证实。复盘：浏览器分时成功不等于全绿；四例分别排查晚到状态、成员校验顺序、回收证据。只读批 7 查同因与回收；逐项对照 20+20。

- 11:28｜round3-{current3,base}-*，同轮 1 逐例指令：4 例两侧普通及 race 20 次，其中仅基线 runtime 普通在 115 行同错 2/20。批 7 已收。其余三项按回归：后台扫描标记 cwd_changed 导致走通用 handoff，明确同步等扫描；Pi 的异步 HistoryStable 先前已确认过的相同叶不产生新活动，但重置了 idle 证据。先用已门控的假 writer 注入重复和不同叶，保持真正变化时必须拒绝。

- 11:29｜r3-red 两处断言均红（已扫描错误 handoff_required、相同叶错误拒绝 idle），不同叶如期拒绝。只对同一 writer 的非空同游标 Pi HistoryStable 不推进活动代次，仍处理历史/草稿，其他事件和写前后身份检查保持；成员目录明确漂移时返回 cwd_changed，原有核验不删，测试在两种时机都尝试写。r3green 定向 race ×20 通过，r3normal 同范围普通。

- 11:30｜普通 r3normal ×20 通过。完整 4 前：累计 3:12 / 7 批，main 本地和远端 4e667dd，4.2 纠正重复证据与漂移原因，未进入删除步骤。MOGU_CPUS=6 make verify：Go 与浏览器分配独立核，浏览器仍为 2，见 switch-verify4.log/.exit。

- 11:35｜完整 4 f2e15122bd2aa574b5bd1960be46434ee1a72934 / 7dbe6666108239d10d4fb077484b1102462230a3，/tmp/mogu-verify-5ocdjzgz，make 2。race、Web、docs 0，Go 普通 2（MultiBackendLogicalPiSourceAndProject 完整累计 2、这次提前在 :367 逻辑打开未拒绝），E2E 1（composer.spec.mjs :61，/compact 缺失，完整首次）。复盘：仅修 submit 漂移原因不足，须人工控制扫描先完成并查打开路径。检查 /compact 是否先于确认。按规定归因。

- 11:38｜round4-{base,current4}-*：Go 两侧普通和竞态各 0/20，改动包按回归，扫描确认后再校验同一逻辑打开；composer 单文件 current4 3/5、base 0/5，按回归。检查同一“收到最后一个文本不等于空闲”的时序。

- 11:38｜driftOpenRed 同一逻辑打开在显式观察 cwd_changed 后错误成功；主文件身份漂移在缓存重开之前拒绝，保持其它实例只读打开规则，driftOpenGreen 20 次 race 通过。composer 初始文字/菜单不证明压缩已获授权，保留完整选项断言和键盘操作，在它们之前验证工作态退出和 /compact 实际出现。按原命令单文件五次。

- 11:40｜composer-fix-{1..5} 各 9/9 全过，保留原断言。4.2 累计约 3:22，完整 4 轮，批次 7。即将第 5 轮 MOGU_CPUS=6 make verify（同一 CI 浏览器并发）。前四轮失败未清零，当前处理过的回归均有定向证据，仍须通过同一提交五项检查。

### 4.2 删除前验收记录（2026-12-20 11:46 UTC，下一会话从 4.3 接手）

**4.1、4.2 已完成。第 5 轮完整门槛全部通过，无例外。** 维护者同意本会话在此交接。当前工作树 `.worktrees/phase-4`，分支 `phase-4/controller`。第一条 3f0c3b2 固定双路证据，独立切换 ad254a9，其后是修正和验收记录，保持未折叠。验收提交 **71e7e8a1f4cb37ce3c4d09b92f1ade4859a889e5**，tree **f27744a50ed841fbde87078d87718ec64c5eb3a6**；起点与最新 main（本地、跟踪、远端）仍为 4e667ddcd56acc70006d1d54504776919b4b3cdf。此后仅本工作区追加验收记录，不是最终阶段候选或合并授权。

- 完整第 5 轮 `MOGU_CPUS=6 make verify`，约 309 秒；/tmp/mogu-verify-cx2ti8u7/{docs,web,e2e,test,test-race}.{log,exit} 均为 0；E2E 占 2 核同 CI。/tmp/mogu-phase4.udlCZkJ0/switch-verify5.{log,exit} 为完整命令证据。同目录 switch-proof.{log,exit} 是第 5 轮同提交上额外的独立沙箱 `go test -v -race -count=1 ./internal/daemon -run '^Test(FirstPiController|PiParity|PiSubmitResumeProof|MultiBackendPiCreationReplayWire|PiNextRetryClosedReceipt|PiNextIgnoresTurnDuringPreflight|PiDuplicateHistoryIdle|MultiBackendLogicalPiSourceAndProject)$'`，8 项全部通过。Go 路径 /usr/local/go/bin，PLAYWRIGHT_BROWSERS_PATH=/home/chenyc/.cache/ms-playwright。勿删除这些证据。
- 总计约 3:28，7 批 Worker 均已收齐，无在写范围；本阶段完整门槛累计 **5** 轮，计数不重置。第 5 轮复盘：实际与期望一致，前四轮回归均有修正和回验；第 1–4 轮中 Codex long output、逻辑项目漂移用例各失败 2 轮，其他完整失败各 1 轮；各轮具体断言、基线归因、定向失败和日志见上及“其他问题”。浏览器不可用最后一段文字代替结算或可用操作；不得放宽超时、撤掉身份检测、把未知交付当未写入。完整验收不是后续删改的豁免。
- 路由证据：首实例无注入实际 writer 是 execution.Session，直连 client 为空；冷读不启动 writer，续写和 File/LogicalID 别名同一目标。仅 TestPiParity 通过 phase4_export_test.go 注入旧 writer，并在 actor 上查真实执行路径。15 场景 30 路全部通过，原比较器及 testdata/pi_parity.tsv 相对 main 未改，27 条仅展示差异。普通双实例测试的旧子例名 direct/controller 不是路径证据。
- **边界**：未删参照、未删生产直连、未发 review、未准备候选，未合并或推送 main。原授权内下一步为下文 4.3，先迁移 15 场景及共享夹具并实证故障反证，再移除差分框架、清单和临时 referenceCreate。4.4 删除直连和专属状态时要区分首文件别名与 writer 选择，保留既有首/次实例权限、回执结算与未明清理隔离。4.5 再做独立复审、CHANGELOG、同口径度量、完整门槛和阶段出口。不得从头重建工作树、覆盖现场，或进入阶段 5；主协调者先核 main 是否移动、工作树和授权，再继续。

### 4.3–4.5 续作（2026-12-20 UTC）

- 11:48｜沿用上列授权和禁令，分支、起点同上；接管 3947ba7 / b145e297c6a75f1071b4bedab2e487e22d559f1c 干净，本地、跟踪、远端 main 仍 4e667dd，远端无 review/phase-4。只读核验已通过，71e7e8a 后仅 TASK.md，保留第五轮五项和真实差分退出码 0。续作证据根 /tmp/mogu-phase4-cont.9RvVNHtA（除注明外均为 .log/.exit；PATH 加 /usr/local/go/bin，隔离四目录、假后端）。累计约 3:30、7 批、完整 5 轮，失败及归因继承上表，余额仅 27 条展示差异。批 8 先增常规双实例防线，不动差分，核故障检出后再删；只读核对后续删除边界，不提前实施。

- 12:10｜批 8 收齐，累计约 3:52，分支/树/完整轮次同上；仅 TASK.md 和新 controller_scenarios_test.go。执行者因临时沙箱权限疑义停在静态检查，不计绿；主会话 scenario1（go test -v -race -count=1 ./internal/daemon -run '^TestPiControllerScenarios$'）15/30 全过。单故障 go test -overlay：ack 两侧完成错指目标，旧 NewSend 比较漏检、新双侧实红；delta 丢第二段、parent 错父文件、alias 次实例恢复后失原生删除提示均实红。settle 0 非反证：把 completed 翻为 failed 未触发，非漏检，脚本明确等 clear_queue 后 failed/dequeued；改为将该失败伪报完成核同一脚本。Planner 核实退出待答及索引重跑仍有 controller 消费者，队首退避不可随直接探测删。

- 12:11｜settle2 把已出队 followUp 伪报 completed，命中原生队列结算断言（1）；scenario2 去 overlay 定向 race 五组双实例全过（0）。保留上列 5 个 overlay 源和映射，仅在私有目录。迁移映射：TestPiParity 的 NewSend→创建/原生一次，Stream→增量与重放，Workers→子转录，Dialogs→两次待答/移除，Queues→原生插话/跟进出队结算，Abort→中止及暂停，Compact→压缩始末，Fork→前缀/父身份，Commands→无写，Model→选择版本，Speed→实际设置，Reopen→冷读与复用，Idle→退订及回收，Failure→失败终态，History→分页；均为 TestPiControllerScenarios 同名 first/secondary，复用同脚本、独立观察者、原生记录和断言，另核回执及 writer 次数。不再需两路相对差异及 27 行展示清单。准备退役比较器、清单、测试注入。

- 12:13｜4.3 完成，e8df2c5 / f5958fec610ec6b454c6a30701f18cbe12902087 后删除差分与 TSV、referenceCreate 和直连选路，重用夹具改为 piScenario*；父别名仍由 verifyForkEntry 严格核对，历史等待核原生游标，重叠对话保留两种顺序。retire 定向 go test -race -v -count=1 ./internal/daemon（15 场景、首实例、对话、速度、分叉、恢复等 12 顶层）0；git diff --check 通过，差分余额 0。累计约 3:55、8 批、完整仍 5 轮，未再跑全量。4.4 准备按 actor/选路/回收与测试边界隔离删除；保留队列退避、Pi 退出暂存与索引后重跑。

- 12:14｜4.4 起点 5a53bec / 291616664f13f7f33c15e768cfe61b617c6fa914，main 仍 4e667dd，除记录外干净，累计 3:56，未新增失败、批次或轮次。先在同一 4.3 提交以 life-before 定向 race 锁退出/关闭、旧代次、队列、索引、工具、插件、会话大帧与场景；再移除直连，按原断言迁移手造 client 测试。

- 12:16｜life-before 除 TestPluginSessionSecondaryPiWire（见其他问题，基线复现）均通过。批 9 以 5a53bec 为同一前置并行按文件切开，接口统一为原 controller 分支、移除 client/logicalOnly/usesController 和原始 apply，保留 route writer/epoch、队首 retry 和持有时重跑；只做范围内静态检查，收齐后主会话统一编译和隔离定向 race，禁止并行重型验证。

- 12:27｜批 9 已收齐：8 处路径均因 cwd 已是工作树而白名单又重复前缀被拒，核 git diff --stat 仅 TASK 8 行，无生产/测试改动。已查清调度配置错误，批 10 同一授权文件改以任务 cwd 相对路径，明确仅静态核验，绝不绕开写入保护。累计 4:09。

- 12:57｜批 10（5ea8c869）收齐，7 个 deep 已完成、dispatch normal 因模型不可用未执行（无写入），主会话接管 dispatch、旧标志和整合。cut-compile1 仅 forceClosePi 死分支及 notify_test 旧 uiRequest 编译错误，删除死分支、改用真实假 Pi 通知和有序标记，cut-compile2 通过。life-after 103 顶层定向 race 通过；more-life 39 通过，唯已知 TestPluginSessionSecondaryPiWire:188。复盘：实得上下文暂不可用，预期拒发不改变分支｜排除本阶段引入，4e667dd 同签名 6/20｜是否移除另一路后恶化｜同命令 plugin-cut-current-{plain,race} 分别失败 0/20、7/20 与 5a53bec 一致，不动基线，未放宽门槛，保留全量观察。累计约 4:39、完整仍 5 轮；批 11 只读检查测试、生命周期、边界切点。

- 13:09｜批 11 b9f83807 已收齐。生命周期/送达静态审查无新缺陷；4.5 采用确切类型装配存储能力，避免嵌入包装器越权，保留离线读取与身份验证。测试复审 F1–F6 尚未关闭，先存 4.4 整合集成点。复盘：103+39 绿不能证明 ① 单独压缩是否隔离旧记录 ② 真实超帧警告是否穿过适配器 ③ 空/损坏的同次进度后新鲜无名报告是否能恢复 ④ 冷开回复中的删除权 ⑤ 排队收据的路由归属 ⑥ 新 writer 打开后旧查询回投｜排除只靠旧直连测试或预置 start、合成提示、nil writer 就能证明｜按上述独立入口补对照/行为红，保护同次明确来源与拒绝重用，失效证据不能放行。计 4:51，5 轮。

- 13:24｜4.4 c9c5e41 / 25a1ed828c3e2a27ebf391526eb03207cb1bc7ff 后批 12 d7079f53 已收齐。F1 独立 compaction_start/end 红（旧 recorded 仍可见、读未作废），由标准 StateUpdated 作废至验证；F2 超帧和旧统计回投先红（序号未变、未有回包标记），真实 272 MiB 超帧恢复，编号回复及后续读取/补丁作屏障；F3 同次调用缺项/坏 partial 后新鲜报告原正例在 controller 和 Pi 适配器均红；额外 aborted、wrongID、missing、untrusted-name、background、nullName/Flag 等负例先红。仅保留明确同次调用名，旧许可立刻撤销，恢复须新的报告、当前匹配行与代次，保持拒绝歧义。F4–6 独立 overlay coldReply（仅改回复删除权）、queuedOwner（仅 followUp 终态路由）、catalogLate（仅拒 nil writer）；c9c5e41 git archive 旧测试均漏检，新测试均实红，去覆盖后 review-recheck 隔离 go test -race -count=1（daemon、backend/pi 76 个顶层，包括首/次各 15、退出重开、账本状态、帧与子转录）0。未删原生历史/备份或改投递账本。保留 piExiting（仅优雅退出时有界暂存，回复后才执行；强停由 writer 清理栅栏隔离）、indexReading（单项异步，代次失效重查、重放重做准入），手驱 FIFO、慢退出/慢索引、旧代次、忙时保留和退订/空闲释放覆盖。累计约 5:06，完整仍 5 轮。

- 13:43｜4.5 / 1a5a66e，store-before 定向 race 其余绿，TestFilePreviewDeferred 六项均 :161 未投回，TestIndexedTitleChangeDoesNotProbeLiveHandles :70 未 reconcile。归因为本次测试回归：只绑 logicalID 未绑可读成员，membership 分支被误清空；原 discoveryChanged 只给 !usesController 的直连查别名，不能复活。按真实 catalog 成员、排队后实际失效和控制组重建，保留退订、断开、代次、目录、成员和背压 6 条；两类刷新都须每人恰一次通知、不得查 controller 别名，以真适配器探针作正控。批 13 5882edd0 收齐，3 个执行完成，1 个在授权范围内完成但缺 driver.go 集成，另 1 个只读协议调查。主会话在 backends.go 单点绑定确切原生实例，接上 driver.go 的 session.SingleLink。store-build daemon/... race 编译 0；store-after 同一筛选（daemon、backend/pi、backend/codex、archtest 所有权/预览/删除/变更/发现等 73 顶层）0。保留离线、指纹、单链接和授权顺序。main 与远端仍 4e667dd，累计约 5:25，5 轮。

- 13:45｜69adf61 / a68e786176d02ace46de1abe0c64add6003b6dc1 后协议清理：shutting_down 唯一来源是已删除的 direct 启动等待；模型 baseUrl 原为可选私有字段，控制器在展示前清空，移除解码槽、无效清空和 Web 两个声明，TUI/示例未使用。无新增请求要求、线上有效输出和握手不变，仍 RPC v3；同步双语协议、手册与 CHANGELOG。wire-before 中 Pi 测试局部 err 声明冲突已改；wire-red 仅 plugin_session_test.go:121 的原始输入再编码泄露哨兵，wire-after 同命令 go test -race -count=1 7 顶层绿，wire-docs 0。未撤销仍有有效来源的阶段、对话、错误、历史和投递证明。根包非测试仅 backends.go 组装导入具体包、仅 SessionAgentDir 为目录规范化，不含 RPC client。按起点同口径 handle 68→48，routeState 53→49，直属非测试 Go 19739→17583。待终审与门槛，累计约 5:27、完整 5。

- 13:46｜4.5 phase-4/controller e535e1f / d89c0b4a6b05ab9cd53008e3d8a7ae08af4945f8，main 4e667dd，仅此记录未提交。差分余额 0，未新增失败、完整仍 5，约 5:28。下一步批 14 独立只读终审，主会话隔离 MOGU_CPUS=6 make test-race PKG=./internal/daemon 锁整包与集成；未发布。

- 13:47｜daemon-integration 退出 2，仅 TestHandoffStatusWhileIdle:15 失败 1 次。实测初始空队列 blocked，期望无状态、无意图｜排除真实送达阻塞：测试只有手造逻辑 ID；route_state.go:79 从 usesController() && !ownerAvailable() 变为统一校验，夹具不再表示可用 owner｜本阶段迁移遗漏，原测试期望的是可用 owner 的待查展示｜显式指定可用，保留空、待查、暂停、等待及投递阻断断言并加不可用对照，定向 race。未触及账本。

- 13:50｜idle-check 27 顶层通过。核完整差分后发现仅旧直连使用的适配器入口残留。tail-before 定向 race（daemon、backend/pi、backend/pirpc，草稿/退出/身份/分支/子转录/场景等 71 顶层）0。去掉无调用的直接 writer 门面，原生读取仍是 liveBinding.ReadLiveHistory→readOwnedBranch 和 ReadHistory；录制仍由 liveBinding.ReadRecording 核对身份；关闭仍在 closeWriter 用原生键 FenceDraft，旧 HasConversation 仅在原直连退场清空文件时判断，控制器只允许经 DiscardEmptyDraft/checkDraft/draftHistory 验证文件、身份和各分支后清理，非删除历史或账本功能。TestFreshPiCreationResume 保留真实假进程重开、私有租约、原 inode 和原内容检查，用 runtime.Start 与实际状态验证替代孤立启动包装。

- 13:51｜tail-after 同 71 项通过，gofmt、git diff --check 通过；仅直连使用的 SessionFile 启动、退出、ReadOwnedBranch 大写入口、RecordingReader 工厂和命令谓词已去掉，StartFresh/原生读取与选中 inode 检查仍存。累计 5:33，完整 5 轮，无新增失败。待收批 14 固定 e535e1f 的独立复审，主会话核后续测试及适配器差分。

- 13:57｜4.5 phase-4/controller 467c0fe / aa42d89de15b7970189b8d93746dee2778f4101e，main 4e667dd，除本次记录外干净，git diff --check 0。批 14 4f6384de 4 个只读终审已收齐，固定 e535e1f 的 11 条静态线索中 idle 夹具、RecordingReader 孤立入口已在 467c0fe 解决。其余 9 条待实证：fs.files 草稿与归档准入 2、子转录 null 及连续缺帧 2、独立压缩证明失效与恢复 2、旧目录回投可能覆盖新发送和停机漏回 2、Compact 正文/ID 防线 1。先复现实证、按边界拦陈旧回调；不改投递记账语义、不重发，不以假设当结论。累计 5:39、14 批、完整 5 轮；未发布或合并。

- 14:06｜批 15 运行时人工中断，工具显示 cancelled，无完整结果。复核 phase-4/controller 467c0fe / aa42d89de15b7970189b8d93746dee2778f4101e，未提交 5 个 go 修改、2 个新增、TASK 记录。interrupted15 隔离定向 race 退出 1：两项 fs.files 现绿（待旧代码反证）；child_transcript_test.go:241/429/430 连续缺项拒绝恢复与显式 null 授权实红；route_catalog_lifecycle_test.go:122 旧回投误判新投递失败及 :167 两个未回包实红；plugin_context_test.go:431 初始条件未成立，不能算复现，先修夹具。对未完成的 3 组缩小范围继续，批 16 不覆盖已做修改。累计约 5:48，完整仍 5 轮，无新门槛。

- 14:16｜批 16 934225dc 收齐，范围内完成：先修压缩夹具再红（plugin_context_test.go:446 静置未恢复、:459 旧叶证明恢复旧统计），两端换代、完成后单读者合并验证，不改结算。子转录在 :241/417/433/434 复现连续缺项、null/错误等；只保留已确认的同次名，显式空字段不授予。目录回调 :122/167 红后以 writer+epoch 隔离复用指针，actor 离开时外部请求仅回一次关闭错误。fs15red 用 467c0fe 的 logical_alias.go 覆盖，草稿创建人、隐藏、未应用选择、换归属均红；保留请求处活草稿身份验证。compact15 改已结算助手文字，旧断言漏过，新断言首/次均红。去覆盖后 inc16 隔离 go test -race -count=1（daemon、backend/pi 相关 120 顶层）0；gofmt、git diff --check 0。11 项复审核查均完成，不触及账本。首实例与其他实例共用 Controller，根包仅 backends.go 导入具体后端，无 RPC 客户端；handle 68→48，routeState 53→49，根包非测试 19739→17603。main 本地、跟踪和远端 4e667dd，远端 review/phase-4 不存在。约 5:58，16 批、完整 5 轮。
- 6 小时复盘点（门槛前提前核对）：预期场景、权限、代次和送达保护均有反证与定向回验，未以 4.2 第五轮替代最终验收｜已排除双 controller 自比、遗漏成员、旧回投和假的压缩稳定证据，原基线不稳仍有记录且未豁免｜剩余风险是全量调度、浏览器及交叉包回归｜先快进发布复核，单英文候选与未折叠头同树，MOGU_CPUS=6 make verify，E2E 固定 2；第 6 轮外层日志 /tmp/mogu-phase4-cont.9RvVNHtA/final6.{log,exit}，完整内层五项另存，结果后补。不合并或推送 main。

- 14:26｜完整 6（约 6:08）：已发布 88bcd331fdae72f4e26caa151184eb2a4e468d04，英文候选 phase-4/candidate-6 6e740adf79e3f7c18fd0dabe734c13bda8c96241，均 848293d934b88523970f5068d715aa664323c5ec，main 4e667dd。final6 退出 2，/tmp/mogu-verify-jzwrhxy4，docs、web、test、test-race 0，e2e 1；唯一 journey.spec.mjs:167 点击 JOURNEY_HELLO fork 被 transcript-column 拦截，非首轮改名失败。MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/journey.spec.mjs 双侧各五次，journey6-base{1..5} 0/5，journey6-current{1..5} 2/5（1、4 同行同因），按回归处理。
- 复盘（批 17 16102766 已收）：事件发生在发出 fork 前，按钮存在但悬浮区不接收点击；UserMessage.vue 依赖 hover，TranscriptView.vue 仅用户手势停止跟随，自动移入不能保证停留；ANSWER 可先于结算。尚不能仅凭日志证明是哪次渲染移动。先让脚本实际向上滚动并观察已脱离跟随，保留原鼠标动作、分叉与草稿全断言；不改产品和超时。

- 14:27｜forkfix-current{1..5} 按上条单并发实跑 5/5 通过；保留真实 hover、click，新增实际向上滚动与 latest 可见的前置验证。远端 main 未变，review 88bcd33。下一轮 7，MOGU_CPUS=6 make verify（E2E 2），final7.{log,exit}。

- 14:41｜最新授权：保留已有历史并小范围优化时序，不改验收；取 PR #1 最新内容，在阶段分支独立合入，含固定/折叠、草稿预览、插件、TUI、Web、示例等，集成归因后统一验收，机器允许用 MOGU_CPUS=8 make verify（E2E 2）。不合并或推送 main，不关闭 PR，不删引用、工作树和证据，不强推、不部署、不启动阶段 5。
- 完整 7：累计前七轮完整用时 42:21，阶段自 08:18 至今约 6:23。review 66fed3f7d38ab9c8ca91fece8d5c6e3dd920a104，候选 phase-4/candidate-7 ce9598902a814f4a58f745ce7c434e7bac472e09，树 cded915a196ee7fe709788d406e9718dd29c7485。final7 退出 2，/tmp/mogu-verify-9xnb13ba，docs/web/test/test-race 0，e2e 1，journey 已过，唯一 mobile-composer.spec.mjs:178 等待点击时 Stop 脱离 DOM。mobile7-{base,current}{1..5} 同前单文件单并发各 0/5 失败。补充起点 mobile7pair-base 首次冲突 Vite 项目锁（未计）、另一路通过；独立起点副本在两核上并行 dual/triple/quad 2/3/4 全过。直接测试本阶段改动的首 Pi 运行、steer 与停止，按回归，不豁免。
- 复盘（批 18 a22deb68 已收）：/tmp/mogu-e2e.ZQAlbd/wire.jsonl:99–162 真实 slow0 后 steer 在 slow1 前收到 queued，随后 slow39、SLOW_DONE、agent_settled，无 abort。排除引导卡到结算，未证明生产耗时问题；假后端 40×0.1 秒先于手机布局检查结束。/fixture-hold 和 /controller-hold 无文字增量且引导会发 queue_update。不改普通流，用显式中止驱动相同流式交互，检查真实增量、引导、abort、结算。PR #1 为 open，远端 main 4e667dd、review 66fed3f、refs/pull/1/head 与 fetch 均 61565d2e9ba72671c603ccf02ab54905410c8f53；无快照外改动，工作树干净。

- 14:53｜mobile-red 在新增测试命令尚无实现时 :117 确认 next≠steer；修复后 mobile-stream、mobile-stream2 开启截图各 6/6，/tmp/mogu-e2e.n6Pe2e 及 /tmp/mogu-e2e.uf4VIB 的 wire.jsonl 均 slow0→steer/queued→slow39→abort→aborted 结算，无 SLOW_DONE。stream-layout 三个同类定向均通过。仅五处在流中做布局检查且明确点停的用例改用 /mogu-stream-until-abort，保留普通 /mogu-slow 自然完成、完成标志与 SLOW_DONE 反证。批 19 35ff6dc5 两侧独立静态审查已收，未见 Controller 接口冲突；合入后核验 UI、冷读、摘要更新和旧结果。

- 15:02｜浏览器调整 1d035e5a36085615f2426ff67723576deb1f95c4，树 95d5805a310777eeb5d7d379bc96d0a8cb410dc7；复查 open、main/review/PR head 三引用及干净树后，独立 --no-ff 1f0357ad1746577e67430f03ea201200294558c7，树 a9dbec5919ddcaf1df1903234e5407a69e100ec2，第二父 61565d2（原四条提交全部保留）。59 个 PR 文件中 52 个合入时内容相同，另 7 个仅叠加阶段 4 的 CHANGELOG、双语协议/指南、Go/Web 字段删除。无冲突。批 20 1211b7a3 已收，未留活动写入。TUI 先红：左右栏宽屏 F7 焦点截短摘要、重订阅误显空占位；Web 订阅失败、重开、断连三项红。最小修正后 TUI 相关 race 通过，Web summary 19/19。保留草稿、有效空结果、Esc、独立折叠与隐藏语义。
- PR 原始 CI（pr-ci-public）：61565d2 上 50638404997 的 156252770648 和 50638406891 的 156252775891 均 Build and test in an isolated sandbox 失败；对应 156252770970、156252776151 均 Browser e2e 失败；两组 docs 成功。均早于本地整合且未含阶段 4，不是合入产生的失败。四项公开日志均 HTTP 403，公开注释仅退出 1，未读个人凭据，无法定位用例、区分 PR 自身与主线不稳；不认定基线，不作豁免。如需精确归因需由维护者提供脱敏日志。
- /tmp/mogu-phase4-cont.9RvVNHtA：61565d2 原始 archive 定向 pr1-plain/pr1-race 各 116 项顶层通过、pr1-browser 单并发截图 summary 3/3；整合后 prfocus 118 项 race 通过（摘要、工具和插件上下文、标题、历史、订阅等；archtest 无匹配，留完整轮）；prsummary 单并发截图 summary 3/3、mobile-composer 6/6。pr-cold 仅外置 Go overlay 验证真实示例元数据、假 Pi 写入计划→重启→冷开→读出三行→退订拒读，writer journal 不增，race 0。未重定 Worker 活动语义（展示最近工具快照，不作为运行权限），未增加键盘命令或跨 daemon 的未发送草稿持久化。复核时仍可关注历史 running 快照、切换 daemon 后未发送草稿面板偏好。
- 统一门槛 8 前：阶段约 6:44，前七轮共 42:21。对 main 4e667dd 累计 diff 核对、程序集入口仅 internal/daemon/backends.go，handle 68→48、routeState 53→49、根包非测试 19739→17603。统一验收 MOGU_CPUS=8 make verify（E2E 2），外层 final8.log/.exit，保留脚本输出的五项日志和退出码；最终头、同树候选和结果单独交接，避免回写后改变验收树。只供复核，不等于合并授权。

- 15:04｜维护者追加 PR #2，沿用阶段分支独立合入、同树统一验收，不操作 main 或关闭 PR。PR #1 修正 48c5166a47f19f38c51bc800eb8fa6f24e3a31f1 / 39e94427be855c9e2516a04d46a3b1ae1358d460，pr-beforegate 文档、Web 类型和架构 race 均通过。PR #2 open，远端与 fetch 均 aa868a1b6be85bc8365e589d2ac21a08c92f506c，父 main 4e667dd。清洁点 --no-ff 052121fac72b030b05815453435e3d1670d70362 / 159c8744696b9479738779c531a27c0b85f156ee，自动合并 model、tab、view 无冲突，第一父增量与原 PR stable patch-id 同为 14e5cb982bf845974c01ea9dd1baf9704c095855。仅 7 个 TUI 文件，逐标签保存当前草稿可视内容、重用换行测量、仅缓存最近一次原生队列预览，未改发送/撤回或路由。pr2-tui 定向 race 188 项通过，含长草稿分配、光标、滚动、替换，队列内容/按键/布局/主题变动，切换、宽屏 F7、摘要和订阅；pr2-ci-public 取证时 docs 已过，其余在跑。第八轮统一覆盖两项 PR 和阶段 4。

- 15:09｜完整 8：远端 review/phase-4 快进到 1bfd7be4a6b3ed3584459cd7db9e9256b17d4bd8，phase-4/candidate-8 2cc3dd78fea7465c35426f73786bffc4be777d83，树 78a082864c3d5a90809febbd5c89877c6b6ef874，唯一父 main 4e667dd。GOMAXPROCS=8 MOGU_CPUS=8 make verify，final8 退出 2，/tmp/mogu-verify-xk56o_w1（文档、Web、Go 全量及 race 0，E2E 1；260.6s，累计完整 46:42，阶段约 6:51）。唯一失败 codex-live.spec.mjs:94，long output 第一次等 progress 1099 可见超时 10000ms，同签名完整第 1、2、8 轮。复盘：发生在 steer、重载和 Stop 之前；原始 4e667dd 四独立副本共享两核 4/4 同签名（见其他问题），该测试和假 Codex 未改，不能据此推断唯一根因；按规定在 4e667dd 和此次同树上分别单文件单并发各 5 轮，区分独立可复现回归和并发争用。不调超时、断言和测试并发，不原样再跑门槛。

- 15:13｜第 8 轮复盘结束：浏览器共 112 项，111 过、1 败、0 跳过；Web 单测 1048/1048。下方“其他问题”记录阶段起点同断言证据及两侧五轮。本轮唯一失败符合固定区的基线不稳定例外；这是带例外的验收，不是 make verify 退出 0。未用第 5 轮代替最终验收，不重复跑到偶然全绿。8 轮累计 2801.6 秒，阶段约 6:55。PR #2 的两组独立 CI 50640875511、50640849396 截至复核时 docs 成功、Web 的 Browser e2e 失败，Go 仍在跑，Web job 日志公开接口 403（pr2-public-status）；不能推断与本次本地用例同因。
- 交接：请独立编排复核 origin/review/phase-4 的 1bfd7be 与本地单条英文 phase-4/candidate-8 的 2cc3dd7（完整哈希及同树值见上）。本地 phase-4/controller 在验收树后只追加本轮 TASK 工作区记录，单独留存，不改已发布和实测的文件树。复核时仍要确认 main 未移动。包括 PR #1、#2 的独立合入与修正；不单独合并或关闭 PR。未合入 main，未开启阶段 5；复核与实际合并授权分开。

- 15:39 UTC｜后续授权覆盖上次交接的 PR 限制：维护者确认按给定版本直接普通合入 GitHub main，不做合并前验证；随后将 main 合入阶段分支并在阶段分支验证，交编排者复核。仅针对 PR #1 和 #2 的主线合并，不授权把阶段 4 合入 main。PR #1 head 6034099b778cac4d2ddf2899dcc1681f5d571c90（新增 Worker 摘要排版和通知悬停复制），GitHub merge 875931b9c65a01d22a711c21895aab9b3122326b；PR #2 head aa868a1b6be85bc8365e589d2ac21a08c92f506c，merge 322117e3ad4ab4752e14daba6dced57cc7b9a74e。逐一按 head SHA 合并；本地 main 快进，父链与远端核对一致。
- phase-4/controller 由 faf30d3 合入新 main 322117e，合并提交 1c407283c6c72fe3bdba14feb495ac7cd981e085 / d03dcda8da55b0a6bcd98c70c098e665aa16238b。无冲突，第一父增量与 61565d2..6034099 的 stable patch-id 同为 123faae564bdcbb7dd04fac96f8f0d79e881c43c，17 文件；保留本阶段宽屏焦点与空占位修正。/tmp/mogu-phase4-cont.9RvVNHtA/main9-focus（Go race 定向 77 顶层）、main9-summary（浏览器单文件并发 1 截图 3/3）均退出 0，含长草稿、队列、摘要行宽和计时、通知位置/悬停、Worker 示例。未做额外测试或 TASK 精简。旧候选 8 不适用新主线。接下来第 9 轮在新 main 上折叠为一个英文候选，等树 GOMAXPROCS=8 MOGU_CPUS=8 make verify，浏览器 2，final9.{log,exit}，既往 8 轮 2801.6s 不清零。

- 15:44 UTC｜当前交接以本条为准。第 9 轮新主线上的五项完整门槛全部通过，无例外。远端未折叠 origin/review/phase-4 = 850920866c527aa578c04dddc96abd4a83ff41f2；本地单英文 phase-4/candidate-9 = d95cba960b2f6f412f97d8ef61f106a64dd40879，唯一父 322117e3ad4ab4752e14daba6dced57cc7b9a74e，与本地、跟踪和远端 main 一致。复核头及候选 tree 均 d3100e24d008346c19c7c975b84a12d5fa218d7a；等树 GOMAXPROCS=8 MOGU_CPUS=8 make verify 0，252.1s，/tmp/mogu-phase4-cont.9RvVNHtA/final9.{log,exit}，/tmp/mogu-verify-afmxtz_b/{docs,web,test,test-race,e2e}.{log,exit} 全部 0，Web 1048/1048，E2E 112/112、0 跳过，含此前 codex-live:94。累计 9 轮 3053.7s。两 PR 已确认 MERGED，阶段 4 未合入 main，未启动阶段 5。本地验收后仅追加本条记录。请编排者独立复核 8509208 和 d95cba9，后续合入阶段 4 需维护者另行授权。

- 16:02 UTC｜按维护者本轮授权，仅继续阶段 4 阻断项 F1。1306f63 上用公开 session.new 令首 Pi 在首条 get_state 后退出 7，未返回原生身份。createRoute 的新建准入键为空；启动失败且关闭仍报错，releaseRouteInstance 将空键 Session 和所属实例保留在 routeCleanup。blockedRouteWriter 原先跨实例比较两个空键相等，导致独立 Pi 和 Codex 也遭 cleanup_pending。仅修改 internal/daemon/route_writer.go：跨实例相同对象要求非空 ID 且完整原生键一致；同实例任一身份未知仍拦截。不删清理记录、不提前释放或重试、不改账本。
- 证据 /tmp/mogu-phase4-cont.9RvVNHtA/ 下各同名 .log/.exit：controller_pi_wire_test.go 的 TestPiStartupCleanupIsolation 修复前 f1-red 两实例均失败（另有夹具将预期关闭错误报错），改为显式验证关闭错误后 f1-red2 仅余两个错误拒绝；f1-green、补强后 f1-proof 通过。最终用例在原文件等哈希 overlay f1-original 仍于 :73 双拒绝。修后首 Pi 仅一次 get_state，首操作保持 create_unknown，同实例新请求仍 cleanup_pending，关闭仍返回错误；独立 Pi 与 Codex 各一次创建、一次发送并完成。pi_exit_test.go 的 TestKnownWriterCleanupIsolation 覆盖同键跨实例保护、同实例未知请求及不同命名空间；仅按实例保护的临时错误实现 f1-inject-prior 通过 5 个旧测试，f1-inject-control 在 :208 检出同键放行。隔离沙箱 f1-race（daemon、execution，-race -count=1）127 个顶层用例通过，含清理、创建、恢复、投递、删除、分叉、多实例、未确认释放与 15 个双 Pi 场景。main 仍为 322117e；保留既有 9 轮记录，候选 9 不再作为待合入版本。

<!-- phase4 -->

## 归档｜阶段 3 续作（2026-12-19，UTC）

**已获准阶段 3 至最终候选验收**：保留并提交原交接，更新本工作区，核实远端、整合 main、实现、隔离反证与定向验证、阶段提交、快进发布未折叠 review/phase-3、生成英文单提交候选、完整验收。持续按证据改进，遇复盘点不停、不清零；保护项或无法中立表达时先问。**不含合并或推送 main、阶段 4/5 实施、删除分支或部署。** 下方旧交接的待授权、停点、引用为当时快照；最新决定、任务拆分和验收要求继续有效。

- 16:39:29 恢复；3.I 首次强制复盘，phase-3/parity，起点 4da8ae0 不变。核三轮原始日志与退出码：普通 Go 依次为依赖/两个插件、分叉身份、交接身份，race 首轮依赖/插件；身份两例应等待同一已确认快照，末次修正只定向。Web 前两轮 long output 连接 3≠2、large tools 订阅 2≠1、event burst 6≠2；第三轮 burst 末行跟随。三轮累计 2/2/3 败不重计为同一故障。独立修正 30/30、109/109 有日志；probe 只证明遗留忙碌会话会污染后两例，首例额外连接未解释，不豁免。若再现按连接代次、订阅目标、关闭/背压、清理顺序取证。原累计 4:18:37、完整 3 轮；工作日志根 /tmp/mogu-3coord.kAk1dqOc（私有，不改变测试 umask）。
- 独立只读批 1，主会话复核：58 行/214 处（功能 28/69，表现 30/145）。优先反证非法展示字段吞掉失败结算、无效工具回执授予转录、父工具子消息回放和跨轮用量，均为静态疑点；先补逐侧成功、历史交接、瞬时越权与 file/nativeDelete 操作权限证据，不以两边同时失败视为平齐。
- 16:41 远端 ls-remote 已核 main=771b130、review/phase-3=4b3f92b，原交接单独保存为 fbec3e4（TASK blob 84dccc9，原样）。c95e73b / tree f8d16b3 合入 771b130，f239a8d 与 f3cfe79 的 patch-id 同为 464c295。逐块解 examples/plugins/worker.lua、internal/daemon/tool_snapshot_test.go 冲突：保留 nonBlank 字段匹配及收集卡详情，转录只归原卡。下一步 3.I 沙箱定向 Go/竞态、Web 单测与浏览器；未跑第四轮。

- 16:44:11 3.I 整合定向绿，累计 4:23:19，三轮不变。c95e73b / f8d16b3，main 771b130。首批环境未入测试：PATH 缺 go，codex-live 要求单独运行；补 /usr/local/go/bin（Go 1.26.1），分离 E2E。私有日志根下 3i-{race,transcript-perms} Go 定向 -race 共 41+15 个顶层结果（含 Workers 差分、身份、投影/权限、两端相关 Go 组件），3i-{web,tools} 单测 41+86；3i-{codexlive,transcript,worker} 单文件浏览器 3+8+9 全过，无跳过。live/total=2/3、1/1、2/3，重置 1、0、1。初例额外连接未重现，不推定修复。命令环境、日志和退出码逐项见同名 .cmd/.log/.exit。下一批 2：3.R 三路最小反例与修复，差分清单不动；主协调者并行复核独立断言和后续契约。

- 16:57:24｜3.R 主责（bb2d3cd / 8ab72de，main 771b130），累计 4:36:32，批 2 进行中，完整 3 轮不变。未提交 parity_{wire,reopen}_test.go，差异仍为 58/214。日志根下 r0-*：逐项 -overlay -race，旧测试漏掉直连落盘助手正文不符（双侧注入时旧 controller 已检出，另做直连单侧）、成功分叉未落盘、只返回目录不查原生、冷重开拉起多余写者；新断言逐项命中。目录首次反证未检出，查明启动探测已调用 2 次，改核请求增量后 2→2 被检出。无故障 9 个双路场景定向绿，5 个相关双路 -race 三轮过（r0-green0/check1），未完整验收。controller 未支持入口暂核拒绝且无副作用，3.3 接入后改为两边必须成功。

- 17:07｜3.R 收齐批 2（bb2d3cd / 8ab72de，main 771b130），累计 4:46:08。R2、R3 复现并定向绿（r2-{red,green,final-checks,final-parity}，r3-red 命令无效不作红，r3-{red1,final,focused}）；原卡跨轮会给 B 多计 12/42，5 种无效结果可获转录，子消息会进入直连补丁及两路重读。R1 执行者因临时日志权限理解保守未写，主会话接手：r1-red、r1-follow-red 旧 controller 错结算 completed，原生输入实际出现第二条；r1-diagnostic-red 补核失败通知、父子归属；r1-green 定向过。未提交代码见本批 diff，尚须合并定向复核。只读查 3.2a：普通临时草稿的可公开历史与已获写者证明不同，须保留崩溃归属、创建意图、交接目标和既有绑定；不通过改字段假装未提交。功能余额、三轮历史及各例次数均不变。

- 17:08:11｜3.R 完成 3568b36、f03538e / ec88835，main 771b130，累计 4:47:19；仅工作区记录未提交。r-integrated -race 109 个顶层结果，含差分 15 场景、嵌套/回放、失败/通知、队列、转录与用量；extensions/subsession 此筛选无匹配，不计入。gofmt、diff --check 绿。批 2 收齐；下批独立复核及 3.E，优先查身份依据、空草稿崩溃归属与诊断泄露。其余历史、轮次和余额不变。

- 17:18:06｜3.E / phase-3/parity ebc6d57 / 611efd9，远端 main=771b130、review=4b3f92b 再核，累计 4:57:14。批 3 未收齐，工作树 3.2c 进行中，不动执行者文件。主责 3.2b 沙箱 -overlay -race 注入一次反转批准：q-before 与并行诊断半成品编译冲突，不作反证；冻结已提交版 q-before-isolated 旧检查漏检，初版 q-after-* 错计扩展探测；核实 prompt 里的 /pi-ui-rpc，q-ordered-flip 精确检出 confirmed:false、q-ordered-ok 绿；正式落地待收齐。draft-probe 同版沙箱最小实测：观察者可在 controller 空草稿写入且能跨重启重开，直连均不能，见待决。尚未动身份实现和账本；差异以已提交版 58/214 为准，历史归因与 3 轮不变。

- 21:08:13｜phase-3/parity ebc6d57 / 611efd9（远端 main 771b130、review 4b3f92b 未变），3.E，累计约 4:59（批准等待约 3:49 不计），原 3 轮不变。已收齐批 3：诊断反证 diag-red、parity-red；fixed、regress -race 5+29 项通过（含子项）；差分 parity-stale / parity-final 分别多出 3 / 2 个已相等的旧断言。主会话接手删除两处已一致的收尾 ID、要求重读不换 ID，落地前述队列独立验证，未提交，待定向复核。独立审查有 6 个待反证边界：迟到更新、历史 idle 证据、分叉、重试、跨轮回放、子消息用量。身份复核要求真实精确回执先于投递，不得只推迟提交；决策及证据见待我决定。未触动既有绑定或未知投递。

- 21:11:14｜3.2c、3.2b 前置，7a45f79 / f454caf，累计约 5:02，3 轮不变。e-diag-combined 19 个顶层 -race 含双路 15 场景；e-qflip-final 同故障确认只在直连捕获 confirmed:false。双路失败诊断均保留正文、工具、持久化及安全说明；56 行/211 处（功能 27/68、表现 29/143），收尾 ID 实测逐项相等，无归一化调整。3.2b 未开放原生跟进/撤回。批 4 拆身份目录、后端证据、迟到授权、嵌套与用量边界，主会话直接核失败重试和身份接入；仍不合并或推送 main。

- 21:30:38｜3.E，ab624ae / 71eb472，main 771b130，累计约 5:21。批 4 收齐（无活动范围），6 个复审问题均反证并修正。ch-red / ch-fork-red → ch-final、controls、daemon、pi；WG 执行者无法写临时日志，主会话冻结旧版 wg-old 再证非授权读取 2 次及下一轮误计 4，e-retry-red 直连明确重试成功后队列仍停。b4-review **94** 顶层 -race 通过，含 15 个双路，pirpc 无匹配不计。3.2a 未提交，dc-/db- 为目录和适配层红绿；e-draft-red 半成品编译错误不作反证，e-draft-red-base、e-draft-crash-red 在冻结 55969de 上证两路空草稿拒绝、别名权限、重连/清理与崩溃异同；e-desc-1 证直连正常 close 已删原文件却因同键扫描转 unknown，e-draft-scan-red 核缺口；e-draft-live-red 证未投影观察者权限。下一步集成精确身份、崩溃归属、同键与竞争扫描，未知投递不重发，保留 56/211、完整 3 轮和原归因。

- 21:35:54｜3.E，1161c2d、5836240 / 7ecd302，main 771b130，累计约 5:27。e-draft-first 找到半截 header 错分 binding_changed，已保留原始 EOF 分类；e-side -race 19 个顶层过，含未回执即崩溃两路各两刀、交接原全套断点和同设备认领。e-parity-stale 两侧 30 条均过，实际得到 49 个已相等身份/空壳删除提示；另有两项压缩拒绝分类变化，修正为按有效当期执行者判定，不改表遮掩。e-normalized 双路全 15 场景 -race 2 轮绿；无扩大归一化。现 50/162＝功能 22/35（3.2b 6/8、3.3 14/25、3.5 2/2）＋表现 28/127。待核未落盘但已接受的轮次、权限和清理，批 5 只读复审与能力边界核查；先跑 make test-race PKG=./internal/daemon/...（非完整门槛），原 3 轮和归因不变。

- 21:49:04｜3.E，5836240 / 7ecd302，累计约 5:40，main 771b130。e-daemon-race（make test-race PKG=./internal/daemon/...）退出 2，只有本阶段新增 TestRouteLiveRetryWire/error、interrupted 首个检查失败；完整门槛仍 3 轮。er-observe 证嵌套临时错误无诊断却多一行（3≠2），非时序；er-before 只回退两文件类型不兼容，不作反证；er-original-rule 单处回退旧触发条件，原检查绿。er-contract-red 区分无诊断的临时错误和同键终态，修正后 er-green 60 个顶层 -race 过，保留正文错误标记、原超时/计数和安全终态诊断。批 5 已收齐，静态复审提出停机确认、实时叶、独占创建、结构歧义、过期发现、漂移回收及观察者确认；接受后未落盘的收尾也需反证。下一步按真实授权与可核验证据逐项查，不以关键信息缺失为未投递/重发依据；差异 50/162、原归因不变。

- 22:03:52｜3.E/fd09ff7 / 0fcdb05，main 771b130，累计约 5:55。批 6 已收齐。独占创建（fresh-*）、候选扫描失效（scan-*）、歧义字段/选中分支（leaf-*）、观察者误确认（ack-*）先红再绿。主会话 e-exit-red 证未确认退出仍可删空壳/绑定尾部，e-leaf-red 证错误兄弟分支与仅内存用户可绑定，e-drift-red 证单个身份漂移误作清理失败。e-exit-green/e-active-leaf/e-drift-fixed 对应过。draft-receipt-red 证真实接受但无用户落盘时失去受保护结算入口；在精确回执、已派发收据与独立停机证明交集内恢复归属，复用原 ResolveTurn，draft-receipt-1 三刀过；不凭租约或未确认尝试发布。均未提交，拟合并定向竞态与复审。完整仍 3 轮，差异 50/162、原归因不变。

- 22:08:11｜3.E（含 3.2b 前置，不含尚未启用的能力）4cc4312 / 1639142，main 771b130，累计约 5:59。b6-verify 7 包定向 -race 132 顶层含 15 场景过。draft-ack-late-red→green 复现重启后确认未知提交仍无独立核尾入口；仅凭原生精确创建回执、同逻辑已实际派发且待结算、重新核验原文件及闲置证明恢复，不从人工确认推断送达，保留创建与投递独立围栏。dt-plain 过，单故障去掉已派发条件旧 dt-prior 漏检、dt-strengthened 命中 missing-dispatch；e-join 3 包 54 顶层 -race 过。未再跑完整 daemon 包或完整门槛。功能余额 22/35、表现 28/127，3 轮与原归因不变。6 批均已收齐；下一步 3.3a 能力与拒绝，-race 反证新边界，保持首实例和原投递机制。

- 22:09:46｜**阶段累计 6 小时强制复盘**（等待维护者约 3:49 扣除，实施约 6:00:02）。4cc4312 / 1639142，main 771b130；仅本记录未提交，6 批收齐，完整 3 轮不重计。实测与预期：原功能 28/69→22/35，目标 0；3.2a、3.2c 及独立复审问题均有证据，3.2b 仍随 3.3/3.4；最近 daemon 包竞态唯一失败已用单条件注入归因且原强断言回验。已排除：靠延长等待或吞错误不能解决误授权/重发，raw AckID、File、模型品牌或客户端试错都不是能力证明，首个 Web 额外连接仍无归因新证据。下一方案：分开模型路由（输入/思考/速度）、当前会话可执行操作与具体卡片授权；真实能力和绑定复验以外不放行；投递/结算、队列和速度分别闭合。最小验证：每个动作先公开协议逐侧正反断言，再核原生调用次数、身份、参数、权限变更及重连读回；未知操作先查回执不重发。拒绝裸猜测，无改口径/绕过；全量留给稳定候选。

- 22:37:00｜3.C/3.3a，phase-3/parity ed09745 / e975e0b、main 771b130，累计约 6:27。批 7 已收齐。ceiling-* -race 先红后绿，声明按适配与实际路径分开，未切首实例；action-target-red 五例陈旧指令都曾实际执行，含冷压缩新启写者及旧视图分叉，action-target-green 五例过。未提交：上述声明和可选动作目标检查。按协议与复核，显式 localRoute 不受他标签的共享选择 CAS 控制，仍要核目标、能力和执行态；已入账的投递不重新选。3.2a 独立复审核尾另有保护边界待反证：无会话原文的已接受/人工确认、未确认退出后回收、显式 leafId、冷草稿同设备重连。暂不改投递或发布语义，先取证。功能 22/35、表现 28/127，完整仍 3 轮、原归因不变。

- 22:43:54｜3.C/3.3a，1e8e5dd / f5dcfb4，main 771b130，累计 6:34。c0-check -race 18 顶层含 15 场景过，动作目标守卫已提交。批 8 进行中（明确选中分支、失败退出围栏、标签选择、核尾权限）。tail-probe 临时 overlay 在 direct/controller 各证：接受或人工确认后仅文件头即能被观察者 hide；另有观察者订阅时同设备重连不能确认，均 1 次启动且无重发。保留待定范围不改。action-auth-red 实例未声明时仍原生实调 5 次，action-auth-green 残余 import 编译错，action-auth-fixed 过；主会话正做声明拒绝关联检查。功能 22/35、表现 28/127，仍 3 轮，不改原归因。

- 22:51:33｜3.C，1e8e5dd / f5dcfb4，main 771b130，约 6:42。c-auth-suite 55 顶层 -race（15 双路）过。未提交新投影与调用边界：act-view-red→start 私有、选择变化、冷会话、部分能力实测；act-binding-red 注入声明而无接口，错误宣称可用。首次修复 act-binding-first 暴露 session.models 读完不发意图，act-dir-red 锁定缓存先到、目录后到，修复后 act-dir-green 快照与推送一致。批 8 未收尾；下一步接口与投影竞态，新增声明会令尚未开放的动作也反映在差分中，不先放宽/扩表。旧表 50/162，功能 22/35，原三轮不变。

- 22:52:33｜3.C 1e8e5dd / f5dcfb4，main 771b130，累计约 6:43。批 8 收齐（3 完成、退出围栏执行者遭运行时拦截、无改动无复派）。selproof-red 确证直连缺 leafId 错用展示回退，首次 green 受主会话 import 影响未编译，green2/cache/controls/evidence 通过。localcas-BnefEg 旧 7 项漏检、独立本地版本用例命中错误 CAS，恢复 8 项过。act-selection-regression 定向竞态 3 包 83 顶层过；未提交为上述修正、声明与新接口，未跑完整门槛。差异旧表 50/162，原 3 轮不变。派发后无原文的权限问题见待我决定，独立动作适配和确认退出守卫可继续。

- 12-20 01:09:47 UTC｜3.C，phase-3/parity 1e8e5dd / f5dcfb4，main 771b130，实施约 6:49（两次等答复共约 6:00 不计）。按新决定保留已派发且证据全的正常绑定与共享。主会话 c-exit-red 复现未确认退出后回收再确认丢失围栏、两个冷草稿重连阻塞；c-exit-first 过。c-tail-evidence-red 是已有拒绝，非红；c-tail-sibling 证展示可读、独立核尾不可读时仍绑定，现两路按原证据拒绝。c-exit-join 仅 TestDraftAdoptionReprojectsSubscribers、TestPiDraftObserverWire/direct 败（将订阅者投影误用到 starting/未设阶段）；只在 actor 冷且未决时标只读，c-exit-correct 17 项×2 含原失败、已派发共享重开、未确认退出、重连、声明、恢复。act-selection-regression 83 顶层。已收 8 批无活动范围。3.3a 接口及保护、3.2a 复核代码待提交，未授权任何发布权限折中，旧表未改、完整 3 轮。下一步逐项证明并开放动作、复核所有新增声明差异，协议和两端在 3.3c 统一接入。

- 01:43:14 UTC｜3.C，ef07c62 / 6ce9200、1d3a316 / 449138b，main 771b130，约 7:22。3.3a 共享接口锁定后 c-contract 缺声明的两个旧转录夹具败；首改 c-contract-recheck 错改测试共用来源致插件 7 项快照不一致，缩至授权夹具，c-contract-controls 44 顶层过。批 9 进行中：命令/压缩、分叉、实时报告、转录读取。主会话 owner-red 实证控制器无命令和选择实效凭证；输入测试纠正启动设置基数与原图标识后 owner-input 4 例过，2 个跨适配故障旧交接也能检测，限于 Pi 路径的 MIME 错误 owner-pi-mime 仅新增用例检出。proof-red 无证书，proof-verified 新 13 项过，owner-gates 声明未开放前回归过；fork-display-red、c-fork-positive-red 实证控制器未支持。fork-guard-cx-red 未核显示前缀即分叉，c-fork-cx-guard 仅两项明确未开的控制器动作仍红，51 顶层过；仍为开发中的反证，未放宽差分或完整门槛，旧表 50/162、3 轮不变。未提交：主会话动作接入、公共测试、选择与分叉证据及批 9。

- 02:03:31 UTC｜3.C，1d3a316 / 449138b、main 771b130，累计约 7:42。批 9 四项收齐：适配命令压缩、分叉完成（ownerapi-red/green，forkauth-* 故障为选区、终态、替换、前缀漂移、歧义历史，分别修复且 21 项定向过）；报告/转录两个执行者被临时写边界拦截，留测试，主会话接管。rec-event-red 全部实红，rec-classified、rec-event-classification 44 顶层过（首次 rec-event-start 漏无名的合法实时调用；按本轮真实名称修正）。owner-first-join 13 顶层，含两路命令、连续 16 次压缩顺序、冷重开设置偏离、双路分叉和图片实参均过。接口另补 web/src/protocol/types.ts 兼容字段；下一步接入转录权限和两端，复核原 3 轮、旧表 50/162，不将未闭合差异当豁免。

- 02:27:30 UTC｜3.C，f58a912 / 56f918c、main 771b130，累计约 8:06，完整 3 轮旧归因不变。c-joint 174 个顶层 -race，pirpc/archtest 无匹配不计。批 10 进行中（TUI、Web、原生操作审查、3.4 只读）。主会话接转录：c-grant-red、c-workers-red 实红观察者权限、历史模板、controller 无授权；c-grant-1 未用 weak 编译错，c-grant-2 通过，c-workers-2 两路独立成功，仅已同的旧行不匹配。未改动 worker 负责的客户端；下一步汇合全部 15 场景的结构证据，只删实测相等项，旧表 50/162。

- 02:41:26 UTC｜3.C，phase-3/parity f58a912 / 56f918c、main 771b130，累计约 8:20，批 10 未收尾。c-actions-observe 竞态 203 顶层过，失败 TestWireTranscriptWindow（初始能力后发破坏分页版本）、TestMultiBackendWorkerLateRead（先删缓存遮蔽拒绝原因）、TestPiParity（旧清单及压缩额外状态）。c-hist-cause 80ms 反证、c-actions-edge 锁定未收到 start 就提示压缩、c-compact-fix 17 过；c-fork-firstparent 证明直连首开缺父关系、c-fork-firstverified 36 过。c-parity-forknames 发现第二轮结束时证书加载可晚于结算；c-ops-sample 150ms 证明两路短暂未就绪后均授权（探针误将首轮 older 也预期就绪，两个探针断言败，不是真实首轮预期）；只有已证实设置的第二轮及以后须等正向就绪，不延时。c-confirm-slow、c-eligibility-delay、c-initial-owner、c14-postconfirm 通过（后者双路 14 场景，不含 Queues）。recording-admit-red 同调用重复更新错误换授权，leak-provisional 故障旧测漏检、新测查到早授权，c-occurrence-fixed 22 项过。未提交：实时授权、核尾与初始能力修正，TSV 49/160（功能 18/30、表现 31/130）；增加四处可核父子定位差别，不伪造次实例路径，删除已相同项。仍须 3.4 消去 Queues 的撤回声明新差异（未扩功能豁免）。完整验收仍 3 轮。

- **12-20 02:59:06 UTC 维护者补充（不扩大授权）**：阶段 3 只修可证实的错误、安全问题和必需的双路差异，优先交付。证据不足则保守拒绝、保留现场和回执，未知不重发；不为透明恢复堆新状态、重构临时直连或加第三层协调。既有功能、已确认恢复、权限、数据、单写者、回收、账本、备份与验收不变。阶段 4 再删直连和重复代码，5 再按实际存续路径整合状态并验扩展；非必要资源/恢复体验优化留后。涉及改变既定行为或保护项则停问。
- 02:59:18｜3.C，phase-3/parity b2700dc / 0e2f3e8，main 771b130，累计约 8:38。批 10 收齐，TUI/Web 修改未提交，tuiact-* 红绿、webact-* 定向 256+74；复核指出设置凭证失效、压缩时序与超时、冷命令开写者、隐藏归属、末轮与简写分叉疑点，先证后修。3.4 只读规划者事件流超上限（退出 143），不重派，协调者直接核现有账本。仍 3 轮，49/160，功能 18/30 及待接入撤回声明。暂不优化既有冷热读路径、缓存资源和通用生命周期。

- 03:07:04 UTC｜3.C，b2700dc / 0e2f3e8、main 771b130，累计约 8:46，完整 3 轮不变。批 11：只修已证设置与分叉问题、只读客户端实效复核；主会话 c-order-red 分别证预检中中断被误报成功且原生 Stop=1、无界 compact、冷命令未打开写者却登记 queued。复用已有写屏障并采用直连相同的 2 分钟上限，c-compact-stop 37 个顶层竞态过；开写者期间新 submit 将明确拒绝，待对应文件释放后接入，不另设恢复分支。下一步 TUI 包竞态和 Web 类型检查，未提交客户入口仍待确认成功撤回时先收到空队列更新。未触及 main 或发布。

- 03:26 UTC｜续作 3.C/3.4，phase-3/parity 530f20f / 7cc6136，main 771b130 已合入，累计约 9:05；此前完整 3 轮、失败次数和归因不变，差异暂 49/160（功能 18/30）。只读接管核 59+6 处、远端 review=4b3f92b，旧设置执行者结束后接入 submit 准入。新私有证据 `/tmp/mogu-3resume.gJ85wJr3/` 各 .cmd/.log/.exit，沿用 e2e-env.sh 四目录校验，command-red 首次环境守卫 91 未跑，command-red2 证实伪 queued；admission-race 61 顶层通过，分叉/设置/准入分别 3dfc4ea、375b312、530f20f。批 12 两端撤回回包归属与回执审查中，客户改动未提交；receipt-red 证原生 ID 被加前缀，类型化处置未提交，首轮 receipt-green 检出 reserved_pi.py 漏报 thinkingLevel，补真实设置后复验，不放宽原生证明。尚未跑完整门槛或推送。

- 03:36 UTC｜3.3c/3.4a 至 0ed96bc / 81f90fe（phase-3/parity，核远端仍 main 771b130、review 4b3f92b），累计约 9:15。批 12 收齐，Web 执行者只交红，主会话补入场授权与结果归属分离，web-red→web-green、client-ts、client-web 9 文件 494 项、client-tui 全包 race 过，0326f5e/0ed96bc。409a260 保留账本、AckID 原值与显式处置；receipt-recheck、delivery-race 五包 69 顶层（迟到/重启/未知等）过。完整仍 3 轮、各失败及归因不变，差异暂 49/160，未推。批 13 队列适配与速度只读研究；未提交 3.4b 测试：queue-red 编译错误不作复现，queue-red2 controller 缺能力、拒绝 followUp，idle-follow-red 另证 Pi 已空闲仍可写 followUp。下步两路验拒绝/未知与结算竞跑；私有日志同上。

- 03:46 UTC｜3.4b / 3.2b，2b63a68→12c7278 / 4973897，main 771b130，累计约 9:25，完整仍 3 轮、历史失败及归因不变。批 13 收齐：adapter-red、-red-pi、-red-text→-final；clear-red 夹具误计扩展探测、重入挂起，改核过滤后的完整用户输入序列和原生指令，clear-red2 直连残缺回包伪成功、重入二次原生请求；拒绝不变。queue-integrate 双路通过、差异表过时，queue-observe 另检出旧授权假设，按新声明验证两种意图，原拒绝/无登记断言在移除能力和已结束运行继续覆盖。queue-proof 66 顶层 -race 含 15 双路场景、实际审批/撤回顺序次数、拒绝与结果不明、延迟回包禁止重入/中断和 next 隔离，queue-final 22 顶层 -race 过（pirpc 无匹配，解析由适配层实测）。现 35 行/135 处，功能仅速度 2/2；新增 2 行/3 处为已答复且第二次必拒的审批令牌。下一步按声明统一共享速度与单轮档，保留共享设定/持久化、原生 Codex 和当前实际值，不变更首实例路径。

- 03:49 UTC｜压缩后再核 HEAD 12c7278，除本文外工作树及暂存区干净。批 13 已收，旧 PID 3734450 不在。git ls-remote 核 review=4b3f92b 未变，main 771b130→f5e4f63（会话摘要和 TUI 布局），涉及协议、动作与客户端共享文件，在阶段分支整合后再统一速度并复验。

- 04:01 UTC｜3.5，2c8a037 / c3ccc1f（已整合 main f5e4f63，review 4b3f92b），累计约 9:40，完整仍 3 轮、原失败不变。merge-f5 -race 70 顶层仅新摘要场景 Native/Reload 两例缺 session.commands；新契约禁止用文件/活跃状态猜授权，复用 focusCommands 授权夹具，保留既有渲染和请求断言，merge-f5-tui 44 顶层通过。speed-version-red 旧协议 2 的 health 和 TCP 错接旧报价→-green 30 项通过，auth 2、Noise v1 不变；speed-wire-red 旧实现叠加测试用类型两路均无 speed.list。speed-docs 26 文档、88 线值过。未提交协议 v3、共享速度偏好与 writer 接入、两路新用例、手册/CHANGELOG。批 14 运行中（TUI/Web/仅 Pi speed{,_test}.go），不同范围已分开；清单仍保留速度 2/2 等两路实测。下一步收齐后用 SpeedRoutesWire 验按实例切档、选模、单轮不持久和重开时的原生设置及实际接收序列。

- 04:11 UTC｜3.5/3.6，2c8a037，main f5e4f63，累计约 9:50，完整 3 轮、逐例计数不变。批 14 三项因日志目录超写入边界均未改未测；主责改为自管沙箱并实现 Pi 速度策略，s-tui-red、s-web-red 两端均实证把共享 fast 误当单轮 auto；批 15 限客户端改动与静态检查，已收齐，主责 s-tui-green -race 50 顶层、s-web-green 6 文件 418 和 s-web-ts 通过。speed-codex -race 174 顶层（Codex 全包、driver、execution、协议、Go 客户端与示例）。speed-integrate controller 冷却仍回显 ultrafast→仅 live 投影；speed-parity-observe 首次仅精确少两条速度差异，核销后 33 行/133 处均为表现，speed-cold 双路绿。paired-owner.json 外部 overlay 实证两路 busy 逻辑删除均拒（含 force，文件字节和回执不变）、终结冷却后同操作均删除原文件且不能重开，均 1 写者/1 输入。speed-routes -race 358 顶层过（含 15 场景，非最终版）；speed-limit-red 现场原生列表缺档仍接受、读档期间退休还会保存；speed-proof-red 原生回错档时 controller 错标 not_accepted。均先失败，修正隔离后 speed-limit-green 16 顶层过。未提交速度和协议同步（仅 fastmode 扩展适配随之归 Pi），下一步核普通/竞态、独立复审及浏览器，未发布。

- 04:14 UTC｜3.6 复审，354ff15 / fde7b58→6588442 / 90da598，main f5e4f63、review 4b3f92b 远端实核，累计约 9:53，完整仍 3 轮、既有失败不变。s-normal 24、s-race 22 顶层均过，含 15 场景、两路独立原生与推送重放及 paired-owner 反查；s-arch 6 过。清单 33/133 全为逐行解释的表现。浏览器 s-browser 两文件 11/12：安全与速度过，composer:594 合成队列只塞正文、没授予撤回，故缺按钮；保留原断言及超时，只给 live 同步模拟授权，新增两次操作目标和请求数检查，s-browser-queue 9/9；独立 s-browser-worker 9/9。批 16 四项只读独立复核中，未发布，下一步逐条核可证问题再决定候选。

- 04:23 UTC｜3.6 强制复盘，6588442 / 90da598，main f5e4f63；累计约 10:02，批 16 独立四审收齐，完整仍 3 轮。实测与预期：表内 33/133 精确但不足以判定功能对等。排除：paired-owner 只证 logicalId，不能代表两端实际请求；probe16（私有 proof16.go/.json，-overlay -race）实证直连文件强删、未订阅或复用审批 ID 有权限差异，已写待决；运行中 steer /mogu-ui 返回 handled 后中止，直连误判 failed/turn_failed，controller 独立 completed。其余静态风险不当实证。下步分别反证旧队列残留指纹、重复回包字段、跨运行早到结算、速度延迟/回收、TUI 已失权命令与帮助；按原始范围核父逻辑 ID、批准移除推送和 abort 原生命令数。权限决定前不动对应语义，候选未达标，不发布。

- 04:46 UTC｜3.6，6588442 / 90da598，main f5e4f63，累计约 10:24（扣维护者等待），批 17 收齐，未提交复审修正，完整仍 3 轮，历史计数不变。已按 04:25 两项决定落实，具体测试见 p16-*。commands-receipt-red 实证失权命令变 prompt、帮助越权、重复外层证据和 disposition 被接受；queue-red 两路重复文本二次撤回误记已消费操作、直连 handled 及其 ACK 重试未独立完成。speed-red/close-red 证实保存事件、迟到/不明、误重试、读档中变更、两路保存中可关闭；speed-view 适配层绿，daemon 与分工中间文件撞编译，不作通过。integration：原 probe16 三组均过；帮助键表残留 /fork、已移除审批差异清单及 blank 实际启轮却报 handled 的夹具失败。保留审批消失前置推送与原生 abort 次数，删实证相同 6 行/7 处，新增三个推送检查点的 6 处 file/nativeDelete，现 27/132 仅表现；全局归一化恢复原名单，分叉回复父 ID 直接对已核实的来源比较。TUI 帮助和撤回 -race 111 过；sidebar 单测 322、typecheck 过。family 唯一错为无启轮夹具仍期望 accepted，改核 completed，double-draft 4 顶层绿；web-live 合跑 dialogs/sidebar 共用沙箱，17/18，sidebar:460 多 1 行；按完整门槛逐文件独立沙箱 p16-web-sidebar 16/16，未改计数、超时或生产逻辑，不据此豁免。跨轮 overlap-red 发现第二次标记会被刷新覆盖，固定夹具后 -red2 两路 ACK 早晚各证：直连把上轮误判失败、controller 把下轮误判成功；用已有 settlement 记边界和确证 Started 后归属。overlap-verify 21 项过；old-abort-red 直连旧目标能中止下轮，cross-grant controller 未放行新轮，按各操作的终结证据核准后 cross-green 含 15 场景两路绿。下一步最终差异普通/竞态和复核、候选门槛。

- 04:50 UTC｜3.6，1aaf13c / 9d9d970，main f5e4f63、review 4b3f92b 再核；累计约 10:28，完整仍 3 轮，原失败及归因不变。已分别提交歧义 ACK 2b0407a、命令 71659b0、删除 bf2696a、速度 9ea9e78、跨轮 5e3d4c0、审批 1aaf13c。批 18 独立复核中。p16-affected 八包完整 race、p16-docs、p16-vet 退出 0。p16-abort-old/-new 注入两路错误中止答复，旧断言漏检、新断言两路均红；未注入的 final-pair-normal 与 final-pair-race 各 18 顶层，含各 15 场景、30 路、真实删除授权、worker 授权与跨轮检查，均 0。sidebar 混跑复盘：p16-sidebar-cause 反序（先 sidebar）20 条，-order 原顺序稳定 21 条，多的确为前例 `PRECOMPACTION_USER_MARKER`（-order.log:49），不是分页多取；dialogs 的超时问题不能伪造已答复。独立文件 16/16 不作混跑豁免。完整门槛按既有每文件独立沙箱，未改脚本。

- 04:54 UTC｜3.6，phase-3/parity 9f402af / 4fe44bc，远端 main f5e4f63、review 4b3f92b 再核，累计约 10:32；批 18 收齐，无活跃写入者。复核确认原 15 场景、审批单次性、删除权限、队列、速度和原副作用证据；另提未答审批越过终结、仅带 epoch 的中止误选旧轮。p18-red 直连 abort/settle 两项等待消失超时、controller abort 命中 stale_operation 且原生 0 次；改为派发中止前及终结时撤销直接审批，按未终结操作选取目标。p18-final-normal/-race 各 26 个顶层均过（各完整 15 场景、30 路；另验旧令牌 0 次、同 ID 新令牌 1 次、跨轮旧目标 0 次及只带代次准确中止 1 次）。27 行/132 处只涉及路径/逻辑身份表示、原生删除提示和显示游标，按表逐行核对。首实例仍直连。git diff --check 及 gofmt -l 无异常。此前完整 3 轮和逐例失败数不变，无豁免。本次只授权发布未折叠链、在本地生成单提交候选及第 4 轮同树 make verify，所有实际结果另追加；不合并、不推 main、不删复核分支。

- 04:59 UTC｜3 出口第 4 轮，累计约 10:37（历史轮次、单例计数保留）。已快进 origin/review/phase-3=phase-3/parity=69218cac098b57136049c6d8aed9343e16360c4c，候选 candidate/phase-3-r4=4d31441211556af0d2d49038d989136a4d31a0c6，父及最新 main f5e4f63e9b66acb0eaf51b09e800bfda5e4dab00，工作树干净时核同树 2e90c93111e8831253c9461eb2f70a3c5ae4a101，在前者沙箱 make verify（round4.cmd/log/exit，/tmp/mogu-verify-silmwxp7）退出 2。docs 0、普通/race 2/2、Web 单测 1（1034/1035）、浏览器 1（111/112）。清单 27/132；未合并。批 18 已收，无写入者。
- 第 4 轮逐例复盘（以下均首次在完整轮出现，旧 Codex 三例本轮未败，不据此豁免）：
  - TestReviewSecondPiMutation、TestPiRejectsDirectoryTrust 各普通及 race 各败一次｜第二 Pi 分叉实际成功，/ask 返回 completed(8)；并非原生拒绝或误授目录权限｜新增分叉能力及 handled 直接结算使旧断言过时，属本阶段测试回归｜核子文件隔离、原生父身份、未授权分叉仍拒绝；核两次非法信任答复无效、一次普通答复、终态及原生次数。
  - Web sessions.test.ts:459 Codex 无文本速度恢复得到 “typed while waiting”｜仅本阶段新增撤回用例写此串；非速度值错误｜前套件未隔离 250ms 持久化定时器，旧页污染新页｜按相邻套件隔离计时并清理，原断言不变，定向验证整文件。
  - summary.spec.mjs:220 等待 transcript 的 Read the fixture files 超时，Summary 标题和 1/3 已出现｜非无结果或插件整体未加载｜检查工具卡投影和展示选择，保留 /tmp/mogu-e2e.TTjQib；起点 4da8ae0 无该文件（2c62b5f 新增），未归因先查源代码与实际帧，必要时用包含该例的未改主线做补充对照，不代替起点、不豁免。

- 05:04 UTC｜3 出口，12e9192 / a6b1613，main f5e4f63、review 69218ca 未变，仅 TASK.md 未提交，累计约 10:42，完整仍 4 轮。r4-go-normal/-race 各 9 顶层、r4-web-sessions 238/238（均 0）；未申明分叉仍由 TestUndeclaredActions 两条路径保护，新增重复 native ID 分叉两根文件数及父身份、/ask 唯一原生答复和终态，撤回套件清理自己的计时器。只读批 19 已收。summary 定向归因见“其他问题”，超出基线修复权限，下一候选未发，不开第 5 轮。

- 05:06 UTC｜3 出口，phase-3/parity ce1ecf4 / d930452，远端 main=f5e4f63、review=69218ca 已复核，累计约 10:44，完整 4 轮，批 19 已收，无活跃写入者。获准仅修同步后：r4-handshake-red 在 8 秒运行中计划行超时（1），补假 Pi 受控结果后 r4-handshake-green 退出 0；增加有界未释放报错后 r4-summary-verify5 独立 5 文件次，15/15（0）。原断言、超时、折叠行为、生产代码无变化，未豁免。git diff --check、gofmt -l 通过。清单 27 行/132 处均有说明。先快进发布再本地生成英文单提交并核父和同树，准备第 5 轮 make verify；不合并，不推 main；第 4 轮和此前逐例失败保留。

- 05:11 UTC｜第 5 轮强制复盘，累计约 10:49，批 19 已收。干净的 phase-3/parity=origin/review/phase-3=7b23cd2a973419bbe337c55d65fa72d3e7a1de2f，candidate/phase-3-r5=8fe93800b56a1726a489325feb4b0a5f1ba63884，父及最新 main f5e4f63，同树 8d32a271d512a7bd144a6bbd45d5204e78ad6faf。round5.cmd/log/exit，/tmp/mogu-verify-uz12zr3o，make verify 2，docs/test/test-race/web 0（1035/1035），浏览器 1（111/112），原四轮各例本轮均未败；不清零，不以局部通过收口。唯一新失败 composer.spec.mjs:42（首次）：两页依次断开再重载，读到空串而非首个页面草稿｜非上一轮 Vitest 定时器、非该文件末尾 queue/速度夹具（首例正文与阶段起点未变），但触达被改动的 Composer 和 sessions，必须按回归风险处理｜待区分写入遗漏、第二页覆盖和重连过早读取｜先在候选及起点 4da8ae0 分别单文件单并发 5 次并核退出码，独立研判生命周期，必要时观察脱敏存储/页面加载信号；不擅修基线、不放宽断言，不推 main。

- 05:14 UTC｜第 5 轮复盘补证，phase-3/parity 7b23cd2，仅 TASK.md 修改，累计约 10:52，批 20 独立 Planner 已收。原样归因 r5-composer-{current,origin}-{1..5}：候选及阶段起点各五次单并发各 45/45，原始失败原因不能从该轮日志直接证明。由于被测代码有改动，不据此豁免。r5-delay-{current,origin} 仅暂扣重载时原始 projects.list 回包，首/次断开后的本地草稿 exact=true；pairedInto 已返但 cwdVisible=false、saved=true、输入空，放行未经修改的回包后 cwdMatches=true、saved=true、输入与首稿完全一致，两版都由原立即读断言失败。确认两版存在相同就绪窗口，未发现真实覆盖，不把受控试验当原样运行。待专项授权，不擅改其他基线，不空跑。

- 05:16 UTC｜3 出口第 5 轮复盘完成，phase-3/parity 7b23cd2 / 8d32a27，远端 review=7b23cd2、main=f5e4f63 再核，累计约 10:53，轮次/单例失败记录保留，批 20 已收。获准后仅在 composer.spec.mjs 首例用相同 15 秒就绪限时确认正确项目头部目录；不等文本，仍严格读取一次。r5-delay-green 退出 0；r5-loss-red 沙箱第二页实际覆盖已保存首稿后严格失败（'wrong page' ≠ 原文，退出 1），未注入的 r5-composer-fixed 9/9。未改生产代码、权限、连接、超时或其他用例，未用归因结果豁免。git diff --check 通过。核同树并准备第 6 轮完整验收，不合并、不推 main。

- 05:20 UTC｜第 6 轮复盘，累计约 10:57，批 20 已收，无写者。远端 review=phase-3/parity=ac0b3186f8ebffb3c8fe6e7e01eb12b27c5de185、candidate/phase-3-r6=173b9c75569eaa42a0052e1be26e3754bae49fd5，父及远端 main=f5e4f63e9b66acb0eaf51b09e800bfda5e4dab00，干净同树 30797a92f684e0cbf0cd3b87c9ffcf2aa3e6f0dc。round6.cmd/log/exit，/tmp/mogu-verify-5sz2ib5y，make verify 2，普通 Go、docs、Web 1035/1035、浏览器 112/112 均 0，race 2。此前失败均未复发，清单 27/132 不变。首次完整失败 TestMultiBackendIndexShutdownDuringObservation（仅 race，logical_shutdown_test.go:55），取消观察并 Close 后立即重开得到 unsafe logical index path｜非 race 检测报告，不是 Web 或 Pi 交互；测试及 catalog/store.go、files.go 与起点相同，但包内有其他改动｜查路径文件状态和 Close 边界，先按规定候选与阶段起点分别普通 20、race 20；不改数据、账本或安全检查，不擅修基线，不先行豁免。

- 05:23 UTC｜第 6 轮验收结论（阶段 3，约 11:00，批 21 独立复核已收，无活跃 Worker）。原始退出码按 test / test-race / docs / web / e2e 为 0 / 2 / 0 / 0 / 0。仅索引重开一项在起点相同断言复现、当前单例普通与竞态各 20/20，依固定区“基线不稳定”计入例外，详见“其他问题”；不是整轮命令全绿。Codex 三个历史 Web 用例本轮均通过，历史额外连接仍不宣称已定位，无额外豁免。双路 15 场景、30 个路径子例，功能差异零；27 行/132 处逐行说明（文件别名 6/56、原生删除提示 5/40、父子定位 4/4、条目显示 ID 12/32）。第一实例仍直连；未改保护约束、未使用真实模型或个人状态。
- 验收记录收尾：完整五项及基线证据分别在 `/tmp/mogu-verify-5sz2ib5y/`、`/tmp/mogu-3resume.gJ85wJr3/`（`round6` 和 `r6-*`）。严格限制为相对上述 ac0b318 / 173b9c7 仅 TASK.md 工作区追加验收记录；须核远端 main 不变、无其他差异、`git diff --check`、`python3 tests/check-docs.py`（`r6-record-check`）通过，方按固定区复用第 6 轮。保留完整复核链 origin/review/phase-3，英文单提交以本地 candidate/phase-3-final 标识，哈希随交付附上。到此交维护者复核，未合并、未推 main，未进入阶段 4/5。

- 05:59 UTC｜编排者复核续作 3.6，授权五项调查、定向修正、隔离测试、提交、快进发布复核链和新英文候选、完整验收。仅阶段 3，不推 main、不合并。重新核对本树 AGENTS.md/TASK.md、远端 review=本地 phase-3/parity=ce3a381、既有 7255815 同树 2d957fc，main=f5e4f63，原证据、决定、累计 6 轮及例外不变；约 11:11，批 22 三位只读 Planner 收齐。/tmp/mogu-3resume.gJ85wJr3/r7-* 为本次证据。r7-probe（Go -overlay -race）两路各一次隐藏前待答，直连拒绝已订阅有效答复（原生 0）/controller 写回 1；空闲仍保有写者时 archivedId 删除直连拒绝且文件仍在，controller 退出并删除。r7-rename-probe：相同状态改名直连拒绝，controller 停机写入新的 session_info。r7-probe-actions 先用第二次输入证明已应用设置，隐藏前及恢复后两路命令和压缩各实发 1；隐藏后均拒绝且实发 0，controller 仍误报授权；转录同样误报；next 与中止两路未因此失效。r7-web-red：有文件样本通过，无文件但已保存的第 2 页空闲行误抢首屏。沙箱双 Pi 真实 Chromium r7-real-web 首用历史标题不符夹具，修正对 PRECOMPACTION_USER_MARKER 取样后 r7-real-web2 两路 2/2，草稿重载、按逻辑 ID 重开/改名、归档、恢复、确认后物理删除、复制目录均成功，复制文件路径仅首实例。r7-probe 的 TestPiForkOwnerEdges/idle-aborted 两路均核实空闲末轮分叉子文件。仅 sidebar 测试及本文未提交。

- 06:21 UTC｜3.6 复盘，phase-3/parity 未提交修正，HEAD / 远端 review ce3a381，main f5e4f63；约 11:33，完整仍 6 轮，原失败与归因不变。批 23 三位 Executor、批 24 独立高风险审查均已收齐。批准边界见待决区已决条目。`r7-*`：hidden-red 初次命令计数包含启动目录探测，改按原生请求窗口实录后 hidden-red2 仅直连删除/改名和次实例错误授权红，hidden-green 通过；restore-probe / restore-red 又证隐藏期 next 后恢复两路均能实调但无授权，排除仅界面缓存。恢复时使旧设置证据失效；restore-green 实调与授权已一致但计数误含独立 next 的扩展目录查询，cmd-journal 核实该批读取均在恢复前（两路分别 +1/+2），保留隐藏拒绝期间全部计数，独立核 next 的完整输入序列，恢复前再计命令，restore-green2 过。批 24 指出未选模型也有写者代次、原生漂移、退出时同 inode 缩短及关机回调越过 actor；unselected-probe / identity-red 直连漏代次也答、错身份仍删，exit-red 两路截短到合法前缀仍删。补绑定代次、正面空闲前后核原生身份、保留停机前文件身份和长度、关机丢失回投只等 actor 完成，identity-green 通过。live-dialog-red 同令牌换原生身份直连错误实答一次、controller 为零，再补异步身份核验并复核订阅及令牌。定向 race 进行中。

- Web / 分叉：sidebar 侧栏首屏、分页与无名行改名目标红后修正，保留有路径与未发布预留 ID 反例，Worker 定向 87/87。copy-red 无 ID 按钮，copy-green 5/5 含真实剪贴板，real-web3 2/2 核两个 Pi 的定位和原生副作用。末轮不改实现；补充空闲中止、错误、无答、未决工具整支复制及后续输入前拒绝。错误提示是展示行而非原生消息，初始计数失败后分别核实。仅注入拒绝无回复整支复制的 -overlay，fork-old 漏检、fork-new 仅两路 idle-no-assistant 失败，正常回验均过，保留原游标断言。差异表和归一化未动。

- 06:27 UTC｜3.6 定向收口：约 11:39，完整仍 6 轮、先前失败全保留。`148c3bd` 隐藏审批、操作授权与安全停机改名删除，`7e7e7d7` Web，`e812251` 末轮分叉证明与双语契约。批 25 两位独立复审收齐，无活跃 Executor。`r7-affected-race` 45 个顶层、`r7-paired-normal` 17 个顶层均过（各含 TestPiParity 全 15 场景、30 路）。`r7-cold-restore` 证隐藏冷开不授命令/压缩、不启写者，恢复再调成功；`r7-shutdown` 阻塞原生身份查询后关闭 daemon，race 过，进程回收，文件不变。静态复审提醒隐藏提交和 actor 发布有窗口；`r7-hide-race-red` 以 -overlay 让两者分离，漂移写者仍实收一次；`r7-open-red` 旧 open 把已归档直接刷回可见、重授分叉和转录；不是单纯 UI 问题。归档答复须索引和 actor 都已隐藏才走验证例外，重开使用预留内再次核实的可见性。相同受控时序 -green：原生 0，重开与最新订阅均保持隐藏、无授权。`r7-last-go` 17 顶层 race、15 场景 30 路、`r7-last-vet`、`r7-web-unit` 325、`r7-last-sidebar` 88（含原仅文件样本）、`r7-last-tsc`、`r7-docs`、格式与 diff 检查均过。

- 复核余表未改 `pi_parity.tsv`、比较或归一化。27 行/132 处逐行实数：公开文件别名或私有路径不外显 6/56（按维护者决定，Web 首实例复制公开路径、无路径已保存会话复制逻辑 ID）；`nativeDelete` 提示 5/40（实际授权另核，忙碌、已归档及未确认身份不能凭提示绕过）；分叉返回父子定位 4/4（检查两侧原生内容、父子、截止点、冷开）；展示 ID/游标 12/32（按各自 ID 做翻页、定位及防旧令牌）。本次五项调查确认的功能缺口已修，不新增表项。原候选和复核链及第 6 轮例外不动，不用其代替本轮。下步核最新 main=f5e4f63、远端 review=ce3a381，快进复核链并从同一 tree 作本地单英文提交，独立全跑第 7 轮（外层 `round7`，浏览器 `MOGU_CPUS=2`）。只交复核，未经另行授权不合并。

- 06:32 UTC｜3.6 第 7 轮完整验收。快进复核链 `origin/review/phase-3` 至 4604b0ae034229ce697a0bfe61de689a7f3e9012，本地单英文提交 `candidate/phase-3-r7` 19e1c3708e1bc397a856fe8d4da187b46df64159，唯一父及本地/远端 main f5e4f63e9b66acb0eaf51b09e800bfda5e4dab00。测试前确认干净、无差别、两者 tree 同为 d75416735fb99fb57836c3fd25f8b86418bf43bf。沙箱 `make verify` 原始退出 **0**（236.4 秒），普通 Go / race / docs / Web / 浏览器依次 **0 / 0 / 0 / 0 / 0**；Web 62 文件 1039/1039，浏览器 MOGU_CPUS=2、112/112、零跳过，文档 26/913 链接/117 示例/88 协议值。本轮没有失败或例外，旧轮次失败和归因保留，不据此宣称旧基线问题已修复。日志 `/tmp/mogu-verify-rcq10nxc/`、`/tmp/mogu-3resume.gJ85wJr3/round7.{cmd,log,exit}`。
- 修正后功能缺口零，表现差异仍 27 行/132 处；原生差分表及正规化未变。约 11:44、累计完整 7 轮、批 25 全收齐。只在上述已验收版本的 TASK.md 工作区追加本验收记录，按固定区复用第 7 轮前核实 main 未动、无其他修改、固定区不变、文档和差异检查通过（`r7-record-check` / `r7-final-refs`）。保留原候选和完整审查链，交付用本地 `candidate/phase-3-r7-final`，仅供独立编排者复核，未合并或推送 main，未进入后续阶段。

- 07:35 UTC｜3.6 第三批限定复核。phase-3/parity 本地及 origin/review/phase-3=ecf0ee8，上一候选 31a2b95，tree 同为 87c81ce，main=f5e4f63；累计约 12:20，完整仍 7 轮，旧证据、计数与归因全保留。批 26 只读、27 测试、28 审批已收，29 独立复审中，无活跃写者。只修本批实证，不切首实例、不改 Web/分叉/比较规则。/tmp/mogu-3r8.5BbIYzCh/ 下各前缀均保留 .cmd/.log/.exit，定向 Go 均在 tests/e2e-env.sh 沙箱假 Pi，非完整门槛。
- `owners-dialogs-red`：生产修改前 -race 实红，直连可见 file / logicalId 遇漂移仍各发一次 set_session_name 或直接删除；次实例两项原即拒绝。三种寻址同 inode 缩短均可改删，退出时截短仍可删、次实例还能改名，共 14 个失败；两路正常、活动桥忙拒绝对照通过。`earlier-red` 去掉首次忙拒绝仍 6/6 红。`cleanup-red` 模拟原有未回收写者，冷开前两路改删均成功。直连沿用原生变更栅栏及空闲前后身份检查；保留写者已核实长度和选中时的文件下界到退出之后，未回收写者沿用既有阻断。直连成功仍由原进程改名，次实例不外显路径。批 27 末次定向另见一次新用例 direct-logical/rename/control 已改名后清场 exit 255、Pi cleanup was forced；未认定根因，保留原关闭错误断言，正对照另核推送和读回排空再退出，`rename-drain` 普通和 race 各 20/20；起点没有此新增用例，不当成基线例外。
- 审批同一原生 ID 重叠：同文/改文、两次/三次，直连 4 项、controller 第三次 2 项实收错误答复各 1 次；controller 双次原已拒绝，两路依次正常复用均通过。撤下歧义令牌，隔离到确认结束；不重发、不复用原令牌。隐藏/恢复 `disconnect-red` 首次测试误取不存在的摘要字段，修夹具后 `disconnect-red2` 用 -overlay 在 Hide 成功后等 RPC 发起端断线，两路均索引已变、存活订阅者等不到对应发布（4 项）。提交后在预留内由 daemon 等 actor 发布，不再经旧客户端重读可见性，改名不回写隐藏状态。`disconnect-green` 同时序验证两个原订阅者的补丁、live、权限、重开均过。首次合测 `focused-green1` 编译遗漏旧变量，`focused-green2` / `earlier-green` 发现直连私有草稿零长凭据被过早刷新，改在确认创建后维护下界，`focused-green3` / `earlier-green2` 均过。以上未提交。下一步核定向反证、27 行 / 132 处与复审，再制备第 8 轮候选。

- 07:54 UTC｜批 29 两位只读复审已收，批 30 仅审批的执行与定向已收，无活跃写者。累计约 12:39，仍 7 轮，未提交。审查增量：`/tmp/mogu-pi-overlap.BHjflyrm/{red,green,regression,parity}.{log,exit}`，执行者在沙箱内另设 umask 077（非验收），-race 两路拒绝 abort 后重复、controller A/B/A/B 共 3 种原误答、两路撤下后误准空闲关闭共 5 项先红后绿。明确撤销未决原生 ID 不等于已应答，确认中止只清对应代次，未决时保持非空闲；测试用普通关闭验证共用判断，非墙钟超时。主会话将用未改 umask 的沙箱独立覆盖。
- 同一 /tmp/mogu-3r8.5BbIYzCh/：`mutation-debt{,-baseline}` 在本批和 ecf0ee8 生产文件覆盖下均验证未结算 accepted、隐藏前后逻辑 ID、直连文件和 archivedId，改名/强制删除都被拒，原写者、文件、输入及最终结算不变，不支持广义 force / 账本绕过。`dormant-red` 查实退出截短后 controller 重试两项成功、直连两项原已拒绝，保留监看冷却后隐藏再截短两路误改删。夹具首个审批替换命中其他同文位置不作证；`approval-shrink-red` 暖机后截为头和用户记录，直连隐藏审批仍送达、controller 拒绝。`failed-cleanup-red` 真实 Close 返回处叠加清理错误，留观、退订后都能再改删；`retry-red` 再用原生假进程提前退出并确认句柄回收复现。另有 `dormant-reopen`（重开再截短，次实例）、`dormant-rename`（仅丢改名条目，两路）、`failed-missing-red`（提前退出又缺文件）实红。保留已验证历史下界到停机和已打开的冷句柄，更新改名后的下界，隐藏审批最终复查，未确认清理沿用原生身份隔离；不把同长改写、缩后再增长或无任何先前证据的历史声称为可识别。对应 `retry-green`、`failed-cleanup-green`、`dormant-{reopen,rename}-green`、`failed-missing-green`、`visibility-after-review` 均通过。下一步主会话合测及差分核账。

- 07:57 UTC｜3e2007d，累计约 12:42。主会话合测 `review-normal` 17 个顶层，`review-race` daemon / backend/pi / session / catalog 83 个，`parity` -race 9 个（含 TestPiParity 15 场景 30 路径、授权实发、分叉原生副作用和冷交接），均零失败零跳过。差分比较及归一化与 ecf0ee8 完全相同；逐条分类复计仍 27 行/132 处：公开文件别名/私有路径 6/56、nativeDelete 展示提示 5/40、分叉父子定位 4/4、展示 ID/游标 12/32。未把字段差异当成功授权；另核成功、拒绝、真实日志/文件、订阅补丁和操作终态。上述实证功能缺口已修；保留 controller 遇歧义的原有绑定错误边界，未让路径互相冒充。未变更协议、Web、TUI、分叉策略和账本。远端及本地 main=f5e4f63，origin/review/phase-3=ecf0ee8；git diff --check、gofmt 过。下项在同树英文单提交 candidate/phase-3-r8 制备后，从干净复核树启动第 8 轮沙箱 make verify（浏览器固定 MOGU_CPUS=2）；完整 7 轮不清零，不预认通过。日志 `/tmp/mogu-3r8.5BbIYzCh/{code-commit,prepare8,round8}.{cmd,log,exit}`。

- 08:02 UTC｜3.6 第 8 轮完整验收。干净复核提交 `fe4e7b816485863bbafbd1aa20a51e6e8326cb22` 与本地英文单提交 `candidate/phase-3-r8` f1df48e1ec71ca618c507512773106575862055f 的 tree 均为 `2802ab58e891ee79f90622051956f655d3c4129e`，候选唯一父及本地和远端 main 均为 f5e4f63e9b66acb0eaf51b09e800bfda5e4dab00。沙箱 `make verify` 退出 **0**（246.4 秒），普通 Go、race（均含 Codex）、文档、Web、浏览器退出 **0 / 0 / 0 / 0 / 0**。文档 26 份、913 链接、117 示例、88 协议值；Web 62 文件 1039/1039，浏览器 MOGU_CPUS=2、24 组 112/112、零跳过。本轮无失败或例外，前七轮及其失败归因保留。原始日志和退出码：`/tmp/mogu-verify-qm0pfis0/`，`/tmp/mogu-3r8.5BbIYzCh/{round8,r8-evidence}.{cmd,log,exit}`。
- 累计约 12:47，完整 8 轮、批 30 已收齐。本批实证问题已修，余表 27 行/132 处均为原展示差异。只在 TASK.md 工作区追加本验收记录；须核 main 未动、固定区无改、无其他变化、git diff --check 及 tests/check-docs.py 通过方复用第 8 轮。交付本地 `candidate/phase-3-r8-final` 与从 ecf0ee8 正常快进的未折叠 `origin/review/phase-3`，同树及引用见同目录 `r8-record-check`、`r8-publish`、`r8-final-refs`。只交独立复核，不合并或推送 main，不进入下一阶段。

## 原交接｜Persistent 主协调者

**阶段 3 第 2 项尚未验收，等待执行授权。本次只更新交接文档。** 新主会话先读本工作树 `AGENTS.md`、上方固定区、本节维护者决定和“待我决定”。阶段 3 合并前以 `.worktrees/phase-3` 的 `phase-3/parity` 和这里的记录为准，不从 main 覆盖本文。每阶段合并后按最新 main 核对事实、更新交接和下一阶段拆分，确认授权范围再继续。

### 维护者最新决定：持续尝试，按证据改进

**适用于阶段 3–5，以下调整优先于固定区对应旧条款，其余约束不变。** 获准执行后，在授权范围内持续解决问题，直到满足阶段验收条件。取消排查和阶段时长上限、完整验收轮数上限、同例失败次数硬停。未达标就留在本阶段继续改进，不合并、不进入下一阶段，也不因达到原上限反复请示。

- **强制复盘，不清零。** 原固定区 3.a–c（同一回归修复后连续两轮仍失败、同例第三次失败、五轮仍未达标）、单例排查满 30 分钟、阶段累计实施满 6 小时，均改为复盘点。之后同一问题再失败或持续无进展，重新复盘。累计记录耗时、每轮候选与逐例结果，保留首次失败和失败尝试，不因换人、换会话或整合 main 清零。
- **复盘后继续。** 先收齐本轮失败，逐例按固定区归因。记录 `实测与预期｜已排除的解释｜下一假设或替代方案｜能区分结果的最小验证`，再动手。若原方案无效，缩小复现、补观测或换实现；仍无新证据时，由独立 Planner 或 Reviewer 从失败现场重新判断，再据此分派。同阶段已获授权且不依赖此结果的工作可继续。
- **不靠重跑碰绿。** 修复前证明能检出故障，修复后重跑同一用例并核相关回归；候选稳定才跑完整门槛。除规定的归因、稳定性验证和有证据的环境恢复外，不原样重跑。不得放宽断言或超时、隐藏失败、扩大豁免或擅自修复基线问题。取消的是工作量上限，不是测试超时、沙箱或 Worker 运行限制；持续尝试更不允许重发投递结果未知的操作。
- **仍须停问。** 固定区“必须停下来问我的三种情况”中的第 1、2 项继续生效。涉及数据安全、无法保留既有功能、需要改变验收标准或超出授权时，停止受影响的操作，写入“待我决定”，说明证据、可选方案和代价。没有安全且获准的下一步时交接，不空转、不擅自扩大范围。

## 进度表

| 阶段 | 状态 | 分支 | 合并提交 |
| --- | --- | --- | --- |
| 1 | 已合并 | phase-1/data | 57f8ee2（含阶段 0，原 44955bd） |
| 2 | 已合并 | phase-2/protocol | 3d62a0b |
| 3 | 已合并，八轮、最终五项通过 | phase-3/parity | 4e667dd |
| 4 | 进行中，最新记录见工作区顶部 | phase-4/controller | — |
| 5 | 未开始 | phase-5/boundaries | — |

## 阶段 3 原停点（历史）

- 交接快照：3.1 为 `f1eb661`；HEAD 与 `origin/review/phase-3` 同为 `4b3f92b3a7f369d683ee42355669b9addaa70f2b`，tree `fd3d5aa77d8d4627d0ada705edb99b1cf81f5d82`。最后提交修正 `TestCodexToPiSystemSettingsWire` 过早采样，普通和竞态定向各 20/20，不是全量通过。此前诊断、修测试、发布授权均已用完。
- `main` / `origin/main` 已到 `771b1305ba707b78dfe9789aaeac0ac60a0cee18`，未并入。独立 Web 修正 `b926123`（窗口跟随、阅读位置与过期回调）、`771b130`（中断失败用例遗留的挂起轮次）在 Web 分支 codex-live 30/30、浏览器 109/109；不证明整合结果，原额外连接 3 对 2 仍原因不明，未豁免。
- 阶段 3 已跑完整门槛 **3 轮**，累计实施 **4:18:37**（不计等批准时间）。`codex-live.spec.mjs` 的 event burst 同一用例三败（前两轮 :100 订阅 6 次而非 2 次，第三轮 :82 末行未进入视口）；long output、large tools 各两败。原 3.b 已触发，现转为恢复后的首次强制复盘，不是豁免。

## 待我决定

- **维护者本轮已决**：①隐藏不撤销有效审批，两路都只允许当前订阅者凭有效令牌答复。②隐藏单一 Pi 的删除和改名均可先证明空闲，再安全停机处理；必须保留身份及账本复核。④保留首实例复制公开路径，给无路径的已保存会话提供明确的“复制会话 ID”，认可不同定位方式，不公开次实例路径。⑤保留空闲整支复制（包括中止、错误、无回复和未完工具），仅澄清契约与文档并补证。
- **05:59 UTC｜3.6 编排者复核后的边界确认（已决，见上）**。复现证据见上述 r7-*。①建议隐藏不撤销已经订阅且当前有效的一次性审批，严格校验所有者、绑定与令牌；另可统一恢复后才能答。②建议对隐藏且保有原写者的单一 Pi，删除与改名都仅经正面空闲证明、原生身份和账本复核、安全停机后进行；另可统一先显式关闭。③更正错误授权不扩大调用权限。④已保存无 file 侧栏分页需修。复制额外实例宿主路径不应伪造或泄露；建议保留首实例公开文件路径操作并给无路径会话可复制的逻辑 ID，须确认是否接受该边界。⑤8371952 起允许整条已空闲分支复制，即使末轮被中止；仅切在下条用户输入之前须完整答复。建议保留并澄清双语协议、手册及 proto 注释；统一拒绝会撤销既有恢复能力。确认前不改这些边界。

- **2026-12-20 05:15 UTC 已决**：维护者明确授权“等正确的项目目录显示后只读一次，保留严格断言和超时，继续完整验收”。仅限该草稿用例，不扩展到其他用例、存储或生产行为。
- **2026-12-20 05:14 UTC｜第 5 轮草稿重载检查**。普通归因两侧均绿，受控项目回复证实起点也会在恢复项目之前读到空串。建议只在该浏览器用例读取前等待头部显示草稿所属的实际项目目录，保留两页操作与严格的首次取值断言，不等待草稿本身、更不重试、不延长超时，再用同一延迟及真正覆盖反证；不改生产存储或连接。上一项仅授权 Summary，本项不直接套用。替代是保留现场并停在本阶段等待处理，不做豁免。

- **2026-12-20 05:05 UTC 已决**：维护者授权“仅同步假 Pi 和浏览器：先验证运行中列表可见，再放行结果；继续候选验收”。不改生产行为，不改其他基线、不放宽断言或超时。
- **2026-12-20 05:04 UTC｜新主线的 Summary 浏览器用例**。两边单文件各 1/5 失败，阶段起点没有此例，不能自动豁免或擅修。建议仅改测试夹具：让该用例的假 Pi 在发出计划调用后等待浏览器确实显示运行中列表，再显式放行真实结果与 started 回执；保留现有断言、超时、生产行为，做定向反证和完整验证。代价是增加测试同步点。另一选择为留在当前候选前，等上游修复后整合再验；不按碰绿或已通过处理。

- **2026-12-20 04:25 UTC 维护者明确批准以下两项收紧**：两路删除都必须证明空闲，强制停止需单独确认后再删除；两路审批都要求当前订阅，每次审批只认本次令牌，原生 ID 仅用于回写。保留原反证和具体决定，不扩到其他权限或 main。

- **2026-12-20 04:23 UTC｜3.6 真实客户端删除和审批权限（已决，见上）**。在 6588442 的隔离假 Pi，用 /tmp/mogu-3resume.gJ85wJr3/probe16.{cmd,log,exit}。已结算后让活动桥报告非空闲，按照 TUI sessions.go 和 Web sidebar/actions.ts 的实际寻址：两路普通删除均 busy；force=true 时，首 Pi 按 file 删除成功、原文件消失且写者退出；第二 Pi 按 logicalId 仍 busy，文件不变、写者仍在。旧的 logicalId 对照未覆盖此分支。建议两路均须先证明空闲，不允许文件 force 绕过；代价是失去一步强删，用户可明确先强制关闭再正常删除。另一选择为维持权限并暂停验收，不扩大逻辑删除权限。
- 同一脚本中，订阅后退订的连接仍可答直连审批（原生响应 1 次），controller 拒绝且 0 次。前次已答、同一绑定复用 native ID 后，旧答复在直连再次获准（共 2 次），controller 拒绝（共 1 次）。建议仅对当前有效订阅者和对应发生次序的一次性公开令牌放行，保留原生 ID 用于回写；代价是第三方不能直接当作原生 ID 或退订后答复。否则继续停验。这两项涉及既有权限/行为，均未改动。

- **2026-12-20 01:03:36 UTC 已决定 3.2a**：维护者确认“首发后按已派发处理：确认停机、精确原生身份和独立核尾后正常绑定并共享，保留现有冷重开”。接受后中断与人工确认后仍须核原有派发记录、独立证据和各自账本条件，人工确认不构成送达、不重发；原未派发、未核实以及身份漂移者不公开。与前次决定配套，已等答复约 2:11，不计实施时间。
- **2026-12-19 22:52:33 UTC｜3.2a 派发后无落盘对话的权限边界（已决，见上）**。此前决定覆盖普通 Pi 首发前，未定“已派发、停机证明有效、文件仍仅有头部”。1e8e5dd 上 `tail-probe` 私有 -overlay -race，两路各一次原生输入且文件字节未变：已接受→强停→failed/interrupted，或 unknown→人工确认→acknowledged，均 bound 后另一连接能 sessions.hide；观察者仍订阅、创建者断线重连时则原请求 create_unknown、人工确认 identity_pending。人工作答不代表送达，不能删账本或凭租约认领。可保留已派发且经独立证据核尾后正常 bound/共享，区分未提交的空壳；或改为确有对话才共享，分离已核实归属、核尾与可见性，需要给此类新草稿增加可持续验证的设备+原创建请求证明（本机 socket 共用本机身份）；不在缺证明时自动推定创建者。已有绑定、已落盘对话、交接、Codex、投递次数与核尾强度不改。确认前未实施有歧义的访问决策。

- **2026-12-19 21:07:13 已决定 3.2a**：维护者选择“统一为直连语义：只允许创建者写；只在确认无对话、无待定投递且仍为原文件时处置新空壳；保留可核验的持久创建证据、崩溃隔离”。普通 Pi 新草稿首发前生效，不改已绑定历史、已写入或结果未知的投递、交接目标和 Codex，不会仅凭租约认领。等待批准不计累计实施时间。
- 2026-12-19 17:18｜**3.2a 空草稿的归属与权限（已决，见上）**：仅该项停在决定前，其余独立项继续。ebc6d57 的 draft-probe.log 两个隔离假后端，首轮前直连为 creating，非创建者只读、写入 identity_pending 且 0 条，正常停机后 discarded_empty；controller 为 bound，非创建者写入 accepted 且原生实收 1 条，另一未写草稿停机后同创建号可重开原身份。不是展示差异。统一为直连语义会改变 controller 空壳的可恢复性；必须保护实写后的归属，不能把持久回执降为仅租约。替代是保留持久归属并把空草稿的访问与公开独立设限，仍须说明两路空壳重开差异，不可伪装未绑定。未获权前不改此边界，不动真实数据、交接、既有已绑定历史或 Codex。

- **待确认的是执行范围，不是重试次数。** 新 Persistent 主会话需确认获准的阶段、整合最新 main、实施、定向验证与完整验收范围，以及提交、发布复核分支、折叠、合并和推送权限。仅授权核查就只核查；未明确的动作不做。
- **获准恢复后的第一步**：先复盘前三轮，分别核对 Go 身份采样、Web 跟随、残留会话污染与首例额外连接的证据和未决点。再按 **3.I** 复核、整合和定向验证，不能把下一轮 `make verify` 当成起手诊断。

## 其他问题

### 阶段 4 整合验收（第 8 轮）

- codex-live.spec.mjs:94 long output 在 progress 1099 超时，原始 /tmp/mogu-verify-xk56o_w1/e2e.log:450–466。复核 /tmp/mogu-phase4.udlCZkJ0/base*-cxfour.log，未改起点四个独立副本共享两核时 4/4 在 :94 同样超时。第 8 轮后 `MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/codex-live.spec.mjs`，4e667dd 与 1bfd7be（仅 TASK 工作区追加）交替独立沙箱各 5 次，均 0/5 失败，合计 30/30 子例通过。/tmp/mogu-phase4-cont.9RvVNHtA/cx8-{base,current}{1..5}.{log,exit}。判为基线不稳定，未证明唯一根因，未改该用例、负载或超时。第 6、7 轮的 journey、mobile-composer 和两项 PR 的整合用例本轮通过。

### 阶段 4 退役前定向检查

- 12:14–12:16｜life-before（5a53bec）唯 TestPluginSessionSecondaryPiWire:188，/reject-steer 后期望原记录，实得 Session context unavailable. Retry /context. 私有续作目录 PluginSessionSecondaryPiWire.{base,before}-{plain,race}.{log,exit}，分别 git archive 4e667dd 与 5a53bec，沙箱 go test -v [-race] -count=20 -run '^TestPluginSessionSecondaryPiWire$' ./internal/daemon，普通均 0/20 失败，race 6/20、7/20 失败，同断言；基线不稳定，非移除直连引入，保留用例和断言、不修不豁免。完整仍 5 轮。

### 阶段 4 切换验收

- 第 3 轮 runtime.TestCloseReclaimsDescendants 在 -race 运行时返回进程身份未确认（非数据竞态报告）。round3-{base,current3}-TestCloseReclaimsDescendants-{normal,race}.log：按同一命令仅包改为 ./internal/daemon/runtime，基线普通 2/20 失败，同一 process_linux_test.go:115 同错；基线 race 及 88f924e 两种各 0/20；补充独立复现见 batch7.json。未修改后代回收及身份检查。

第 1 轮的三项基线不稳定，均在第 1 轮后隔离单跑无失败；不据此声称完整命令通过。未改单例断言、超时或相应 Codex 逻辑。对照档案均来自 4e667dd（base）和 ad254a9（current），证据根与命令前缀见本页顶部。

- TestCodexBurstBeforeReceipt/steer_and_interrupt 普通：两侧普通及 race 各 0/20。未改起点另用 4 个独立沙箱并发，GOMAXPROCS=4 taskset -c 0，单子例 -test.count=10：同一行 :297 读帧头 EOF 2/40，另有 1 次读 payload EOF 和 1 次 :301 reset。怀疑无节流突发时订阅队列饱和，未确定具体取消分支。
- TestCodexCompactHandoffTarget 竞态：两侧普通及 race 各 0/20。未改起点另用 5 个独立沙箱共享 CPU 的 -race 测试二进制，复现批 2/325 同一 :89 session.close: busy: writer busy；可能是 compact 完成与稍后的异步事件处理竞争。以上两项复现命令、退出码、Worker 原始报告见 batch6.json；只读调查临时副本/单独压测原始日志已按约清理。
- codex-live.spec.mjs 的 long output 等不到 progress 1099：两侧各 0/5；补查同预算争用，首次同目录第二个 Vite 因锁未构建（非用例失败），改为独立副本，2/3 个副本同时运行均无失败；4 个未改起点副本同时共享两核，各 MOGU_CPUS=2 MOGU_E2E_JOBS=1 MOGU_E2E_SHOTS=0 npm --prefix web run e2e -- e2e/codex-live.spec.mjs，4/4 复现相同超时（base*-cxfour.log）。仅证明起点在争用下同样能失败，不能判定唯一原因。

### 阶段 3 历史记录

- **第 6 轮，基线不稳定**：`TestMultiBackendIndexShutdownDuringObservation`。`/tmp/mogu-verify-5sz2ib5y/test-race.log:66–67`，第 55 行重新打开索引时报 `unsafe logical index path: require owned private directories and regular files, no links`，不是检测器的 data race 报告。`/tmp/mogu-3resume.gJ85wJr3/` 的 `r6-{current,origin}-{normal,race}.{cmd,log,exit}`：用新 Bash、Go 1.26.1、`tests/e2e-env.sh`，执行 `go test -v -count=20 ./internal/daemon -run '^TestMultiBackendIndexShutdownDuringObservation$'`，再加 `-race`。当前 ac0b318（仅工作区验收记录另有追加）两种各 0/20 失败、退出 0；阶段起点 `4da8ae01bb78267855c9efd4552827e623c92303`（r5-base-export，r5-b3 私有副本）两种各 1/20 失败、退出 1，均为同一行、同一错误。测试、私有根夹具、`catalog/{store,files}.go` 及 Go 依赖未改。按固定区仅该例满足基线例外，不代表整轮 race 命令为绿；原因未查定，不改安全检查、账本或停机路径。

- **第 5 轮双页面草稿** `web/e2e/composer.spec.mjs:42`。`MOGU_CPUS=2 MOGU_E2E_JOBS=1 npm --prefix web run e2e -- e2e/composer.spec.mjs`，7b23cd2 和 4da8ae0 分别独立新沙箱 5 次各 0/5 失败（未注入无法复现）；两边仅延后重载期间项目目录回包，原来的读值各 1/1 失败。精确存储核验和延迟反证见上方第 5 轮复盘。阶段内改过被测组件，不作自动放行。

- 2026-12-20 05:04 UTC｜第 4 轮新增主线用例 `summary.spec.mjs:220`，在未改主线亦不稳定。阶段起点 4da8ae0 不含文件、插件或 Summary API，无法在该点运行，不报通过或豁免。分支 69218ca 和集成进来的原生 main f5e4f63（私有 git archive）均独立运行 `MOGU_CPUS=2 MOGU_E2E_JOBS=1 npm --prefix web run e2e --` 后接 5 个 `e2e/summary.spec.mjs`，每次单文件独立沙箱；分别第 1 和第 4 次失败（各 1/5，8s 等待 transcript 行）。日志 r4-summary-5、r4-summary-main-fresh；r4-summary-main-5 因同 shell 二次隔离保护未运行，不计。批 19 提出终态先到；r4-passive 退出 1，首个 plan-1 补丁已结束（rev14 running=false、updatePlan expanded=true、rows=3），页面卡 open=false；r4-passive-main 退出 0，rev11 running=true、12/13 false，卡 open=true。扩展显示数据未丢，autofold.ts 仅对运行中卡自动展开，假后端连续发送调用和结果，存在被合并的窗口。不得改变既有折叠策略或减弱断言。

- Web 首例 long output 的额外连接单独跟踪。故障注入只证明前例未停止时会污染后两例，不解释首例；不得放宽连接或订阅计数。修复分支原始记录在 `/tmp/mogu-follow.dv5ZqGTu/`（临时日志，可能过期），前三轮逐例归因见下方历史档案。

## 主协调者操作单（每次恢复或压缩后重读）

1. 核对授权、交接点、累计记录和可用 Worker 批次；只读查 cwd、工作树、分支、暂存/未暂存/未跟踪、日志、共同祖先及本地与远端跟踪引用，获准联网后再核实远端。上面是快照，不假设 HEAD 不变。查清新增提交与本地改动，分歧不明即停，不覆盖、不强推。切项、大删或合并前重读对应固定条款。
2. 主会话直管 Worker：先核有效配置（当前每会话 64 批、同时仅一批未结束、超时上限 60 分钟），预留复审和收尾。独立只读或写入范围和验证环境互不干扰的任务可同批并行；接口先定，共享文件串行。主会话不写活跃 Executor 的范围。默认 `new` 提供自足上下文，仅确需继承上下文用 `fork`，不继承授权。疑点交 Planner 只读举证，按下列 ID 和归属拆 Executor 小改及定向验证，另派独立 Reviewer 查反例与越界。
3. Worker 不自动读入 AGENTS。逐份用英文写明 cwd、基线、单一目标、前置、适用规则、允许/禁止路径、检查及限时、退出证据和停报条件；禁止递归派工、提交或推送。每批只收取一次，不盲目重派。超时或中断不算通过，先核现场和部分改动，再缩小任务或换方案。关闭或切换会话不能恢复运行中任务，达到工具限制前收齐、留存交接点。
4. 验证各用独立 `. tests/e2e-env.sh`，确认临时 HOME、MOGU_STATE_DIR、PI_CODING_AGENT_DIR、CODEX_HOME；只用假后端和沙箱 daemon，不碰真实模型、服务、用户 mogud、个人状态或凭据。行为先红后绿，重构先锁行为，竞态跑定向 `-race`。主会话独自决策、核完整 diff、请求序列、日志及退出码，负责获准的 Git 操作和完整门槛。
5. 每项结束、长命令前及停点在工作区留一条：`时间/授权范围｜ID、分支、commit/tree、main、未提交改动｜实跑命令/环境/结果/日志、未跑项｜差异余额、归因及逐例失败数、完整轮次｜累计耗时、批次｜复盘结论、下一验证或待决选项与代价`。阻塞先更新“待我决定”再报告，不依赖会话记忆。

## 阶段 3 剩余任务（不切首实例）

**3.I 复核与整合。** 先由独立 Reviewer 对照 `f1eb661..4b3f92b` 查第 2 项的实时投影、事件顺序、身份与权限、故障反证和未决差异，区分原有问题与整合引入的问题。主协调者在阶段分支整合获准的最新 main，保留已发布历史，不整文件选边。`f239a8d` 与分支 `f3cfe79` 补丁等价，勿重复；兼保 `3b66761` 按任务字段呈现角色/模式和 `c36bd6d` 收集卡任务行、结果详情。后台更新回到原工具卡，**转录绑定只归原工具，不归收集卡**。隔离复跑 Workers 差分、投影与转录权限、两端卡片、交接身份、Web 窗口/旧回调和 codex-live 三例（核连接、订阅、清理）；查清冲突与新增失败再往下。归因起点始终是 `4da8ae0`，不换成整合点。

**3.1 / 3.6 差分负责人贯穿各项。** 先复核 `TestPiParity` 与 `internal/daemon/testdata/pi_parity.tsv`：当前 58 行/214 处＝3.2 的 12/42＋3.3 的 14/25＋3.5 的 2/2＋表现 30/145。其中功能缺失合计 **28 行/69 处**。15 个场景用同一假脚本、同一组公开操作跑首实例直连和第二实例 controller，逐侧先证实时状态、应答、独立快照、补丁重放、原生副作用与持久化，再双向精确比表；两边一起坏也须失败。只核销已证相等的观察，不扩归一化、不放松断言或超时、不把缺失改列表现。

**3.2 标准事件余项。** 整合后按以下三组保留责任，跨项依赖未闭合不报完成。

- **3.2a 身份（5/33）**：创建与目录负责人沿 `logical_create.go`、`route_wire.go`、`history.go` 核草稿、租约、CommitCreate 到身份发布。分别验证创建者和非创建者的可见性、只读与写入拒绝、首次发送及重开；按真实绑定统一 source、availability 与权限，不伪造身份、不拖延提交消差。
- **3.2b 队列（6/8）**：Pi 事件与审批负责人先锁定原生 followUp、关联审批出现/答复/撤销、waiting 与队列清空的快照和推送；依赖 3.3、3.4 安全准入后回验，拒绝时不得伪造事件。
- **3.2c 诊断（1/1）**：后端与投影负责人核 `Failure.failure-reported`，两路均给安全可用的失败说明，保留部分正文、合法工具结果和失败结算；用含敏感标记的原生错误反证快照、补丁和日志不泄露原文或凭据。

**3.3 声明式能力（14/25）。** 先定义再接入；跨项只先落契约与拒绝保护，不提前开放。3.3a 定稿后，3.3b 可按能力分批，3.3c 客户端等协议定稿后分派。每批都要能回答“哪些路由支持、此刻为何可用或不可用、原生请求实际发生几次”。

1. **3.3a driver/daemon**：区分路由支持与当前会话可执行，结合绑定、权限、运行态和选择版本动态更新；服务端复验，过期、只读或不支持时拒绝且无副作用。定义撤回、followUp 和速度边界，分别待 3.4、3.5 证实才开放对应新路径。
2. **3.3b Pi 适配**：逐项以公开请求核按条目分叉及父子归属、普通与带指令压缩实参、命令列表、子会话转录权限、图片投递、思考级别实际生效；每项都测支持和拒绝，冷读不取写者。
3. **3.3c 协议→两端**：`internal/proto` 在会话/路由发布声明与变化，同步 Go、Web 类型和 `examples/minimal-client`；TUI、Web 分派验证切换、重连、快照/补丁后入口与动作一致，不猜名称、不试错探测。此后凡不兼容变更均升 `proto.Version`，握手拒绝不匹配，同步两端及线测，不留旧回退。

**3.4 回执与启用。** 没有单列差异不等于完成。

1. **3.4a driver→execution→账本**：把是否送达与送达后的处置分开。`driver.Receipt` 显式区分已开始、原生已排队、已就地处理，`AckID` 只作关联。核所有驱动及 `route_receipt.go`、`route_settle.go`、`plugin_session.go`，去掉前缀编码与识别。保留回执与结算；以迟到/重复 ACK、超时、断线、换绑定与重启验证操作归属、只结算一次、未知结果绝不重发。
2. **3.4b 队列负责人**：处置明确后先证原生撤回返回 steer、followUp 两队内容，逐操作核 `dequeued`、序号和终态，与 daemon next、cancelPending、暂停恢复隔离；竞跑完成、中断、拒绝或未知不误撤、不误结算。安全后才开放 controller 撤回与 followUp，联测插件、两端、Queues 和 3.2b，核真实投递次数与审批关联。

**3.5 速度（2/2）。** 路由及两端负责人复用现有 `ModelRoute.Speeds`，仅 Pi 内映射 fastmode；清查 `fast.get` / `fast.set`、事件及专用字段的全部消费者，删除协议专用 Fast 和提供方判断。依 3.3c 同步破坏性变更，双路核切档、切模型、重开、回显和发送瞬间实际档位，拒绝不支持值。

**3.6 收口。** 独立复审全部场景普通/竞态及残表，功能缺失必须为零；逐条说明表现差异，尤其 `file` / `nativeDelete` 须实证不改变可用操作、删除权限或归属。Codex 全绿后按下方阶段出口办理。

## 阶段 4（仅阶段 3 合并后）

1. **4.1 主协调者**：从最新 main 核门槛在库、功能差异为零；记录 handle、routeState 字段行数及根包非测试行数口径。留存最后一次真实双路对照与逐场景证据，锁定首实例选择、创建、恢复行为。先确保切换后的全量测试仍能对照真实旧路径（仅测试可选，不留生产回退），不能靠改名或清空差异表过关。
2. **4.2 切换负责人**：只切首实例到 controller，单独提交；证明实际走新路径，先全量测试通过再删直连。切换后两个 controller 互比不算对等证据。
3. **4.3 测试负责人**：先把有价值场景和共用辅助迁成常规 controller 测试，逐条映射原防线，含首/次实例、实时流、队列结算、分叉、恢复与冷读；证明能检出退化后再删差分及清单，不误删共享夹具。
4. **4.4 核心负责人**：删 handle 直连 RPC、专属谓词、发送/结算/回收、请求分支和原始归并器，只留标准投影。逐项核退出暂存、索引后重跑是否仍需；以慢响应、旧代次回投、关闭竞跑验证 actor 不阻塞、单写者、忙时保留、空闲及退出释放，账本不动。
5. **4.5 复审**：清不可达状态、错误与协议字段并同步消费者；查根包无 Pi RPC、无具体后端导入（注明组装入口文件），同口径报三组前后值，走阶段出口。

## 阶段 5（仅阶段 4 合并后）

**维护者追加硬验收，严于固定区末句。** Pi、Codex、未来后端完全同级，各自自足、不得跨后端依赖；核心中立，仅配 Codex 无需 Pi。沿用现有契约接入新后端，只准在 `internal/daemon/backend` 下新增该后端自有文件，**全仓既有文件零修改**。注册表、构建文件、生成胶水、配置模式、测试、依赖、文档均不得成为必改项；只另许隔离的运行配置与数据。非零即失败，解释例外不算通过。Go 不会自动链接未引用包，不能只凭目录或 `init` 推断可发现；不预定架构。

1. **5.1 盘点**：从最新 main 重数固定区第 2 项各组，列导入、字面量、配置、注册及隐式状态的文件与归属，先锁行为和扩展验收条件。
2. **5.2 Pi 负责人**：把 `backend/pirpc` 收进 `backend/pi`，不留同级桥；迁 `runtime` 与 `session` 原生解析，核心只留中立视图。核原生历史、冷开、实时/回放一致及来源注释。
3. **5.3 提供方负责人**：将 `quota/codex`、`quota/claude` 等实现归后端层；假传输验证额度、缓存、错误脱敏，凭据不出边界。
4. **5.4 配置与组装**：统一 `daemon.Config`、CLI、实例发现和注册，核多实例并存、仅 Codex 无 Pi 可启动并发送、无互相导入；先证明普通构建可接入新增后端。
5. **5.5 核心与客户端**：逐组清根包、catalog、session、toolview、view 通知、TUI/Web 提供方逻辑与文案，改读声明或数据；复测跨实例选择、展示和拒绝，回填前后计数。
6. **5.6 生命周期**：按迁后代码先梳理绑定关闭，再逐组将布尔/空指针组合改显式状态；每组用合法/非法转移、迟到事件和竞态测试锁谓词与不变量。
7. **5.7 守护**：`internal/archtest` 查层外具体后端导入（明列组装入口）及层外非测试 Go 后端/提供方字面量；Web 等价检查接 `npm test`。三条各隔离注入一次违规，确认目标失败、恢复通过。
8. **5.8 独立接入实验**：在一次性候选副本记录源码树全文件清单和哈希（含生成、未跟踪文件；构建产物和运行数据置于树外），仅按硬条件新增探针后端。用普通构建的 mogud，经公开协议验证发现、模型选路、创建、首发、流、回执和重开；声明的能力实际生效，未声明的能力不可选、直调也拒绝且无原生副作用。复查 Pi/Codex 同级行为。禁止注入实例、手改注册或旁路。留存新增文件清单、构建命令、脱敏请求与结果；核对增量仅探针文件，移除实验复比清单和哈希，原候选不变。
9. **5.9 主协调者**：复核盘点差值、依赖边界、三组反证和零修改实验，按阶段出口验收及总报。原阶段 6 已取消，阶段 3 第 6 项保留。

## 各阶段出口（主协调者，逐项获准才执行）

- 子任务只定向，不逐项耗完整轮次。核保护项、CHANGELOG、必要文档和最新 main；候选稳定后按固定区先发未折叠 `review/phase-N` 供复核，再折叠为一条英文提交。在最终提交或完全同树的提交上跑 `make verify`（五项，浏览器 `MOGU_CPUS=2`），记双提交与 tree、完整日志和退出码。整合新 main 必须重跑；仅追加验收记录的复用严格按固定区。
- 失败按上方“维护者最新决定”归因、复盘并继续；满足固定区的合并条件前不得放行，不能用定向绿替全量。达标且获准才 `--ff-only` 合入并推送 main，核对引用、回填简报；复核确认后才可删复核分支。未合并不得开下一阶段。

---

## 历史档案｜以下至文件末尾均为当时记录，不是当前指令或授权

保留原进度、当时计划、授权、停点与证据；其中“当前”“下一步”、旧引用及余额仅指记录时。恢复以本工作区顶部为准。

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

### 历史待决与停点（原“待我决定”）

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

### 其他问题（历史证据，状态截至各记录时）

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
