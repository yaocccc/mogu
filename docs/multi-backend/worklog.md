# 多后端实施记录

基线：`main@275d66936d6c9061dadbad20cabef32764d1cc14`。开始时唯一未跟踪文件是用户提供的任务书；不修改它。范围 P0–P7；P8/P9 不实施。下游阶段必须有实际测试，不能用原仓库绿灯代替。

## P0 — 基线与观测

- 结果与证据：见 [Go](go-baseline.md)、[Web](web-baseline.md)。隔离 HOME、状态目录、Agent 目录、XDG 与凭据；`internal/daemon/driver/drivertest` 用通道控制原生行为，独立计量执行创建、写入、接受轮、正文读取、同时持有的 writer；定向普通测试通过，Fake 的 race 20 次通过。
- 草稿：TUI 本地 tab / Web composer 暂存输入，首发线序 `session.new → session.subscribe → session.prompt`。`Server.open` 的 fresh 分支分配原生路径；`handle.ensureLive` 启动 Pi，`runtime.Start` 取得用户级写锁。中断应答不是未送达，不能重试。旧客户端以 file reopen，不以原 actor ID 重连。
- 冷历史：`session.open({file}) → Server.sessionPath → handle.preview → SnapshotPreparation.PrepareFile`，只读选中链，`ProbeSession` 查归属；首个写类操作才 `ensureLive`，锁内复核所选 inode、长度与 header。订阅先回复完整 Snapshot，此后才收到 Patch。
- Live：`handle.request → command` 排序提交，`h.ops` 等待响应后 post；`handle.apply` 消化批次，`publish` 比较投影发 revision / 文本 delta。启动及刷新回投校验 client/rev/seq。`confirmIdle` 需完整活动证据才能释放锁。Fork 在 daemon 取原生 entries，Git 以 cwd 合并请求；模型预览不启动 Pi。
- 合成 wire fixture：草稿 `session.new({cwd:"/sandbox/project"})`，收到运行期句柄 S 后 `session.subscribe({session:S})`，再 `session.prompt({session:S,text:"hello",behavior:"steer"})`。冷打开把第一步替换成 `session.open({file:"/sandbox/agent/sessions/demo/example.jsonl"})`。不包含 token 或真实聊天。字段以 proto 为准。
- 遗留：原始 Web E2E 有一个主题名称裁切（44/45）；性能机有并发负载，最终对比要复测。未运行模型。下一步 P1：Pi 边界与共享驱动接入；Fake 契约本身不是生产支持。

## 阶段状态

P0 已记录；P1 证据见 [p1-checks.md](p1-checks.md)；P2 进行中；P3、P4、P5、P6、P7 待执行。未通过第 6 节验收矩阵，不可作为多后端发版。

P2 本次增量：启动扫描前恢复未决创建，旧 Pi 文件入口尊重隔离；实际 WS 五引用三逻辑会话在重启后完整 ID 集不变。普通及 race 的 daemon 全包检查和遗留阻塞见 [p2-checks.md](p2-checks.md)。该次遗留是：仅分配了路径的 fresh 请求不能当作已有完整 nativeKey 的请求。

P2 跟进：已将按可信相对路径的创建预留接入实际 Pi `session.new`。租约 inode 用于隔离，不替代原生 `get_state`/盘头认证；创建与发现同目录并发、双草稿延迟落盘、改名或替换后的拒绝、恢复后不重复分派均有实测，见 [p2-checks.md 的 Pi fresh 一节](p2-checks.md)。未提交，未运行真实模型。该阻塞已修复；P2 总验收及后续路由工作仍由主任务判定。

P4 / A12：完成 13 个交接切点以及独立客户端创建 ID 的 SIGKILL → 重开 → 原 ID 重放。实际复现并修复目标已绑定但尚未取得发送许可时源段不能冷读的问题；没有清除未知发送围栏。原生副作用由独立模拟 Pi 进程记录，非真实模型。矩阵、计数、修复及验证命令见 [p4-crash.md](p4-crash.md)。此项不代表 P4–P7 整体通过。

P5 生产装配：[p5-integration.md](p5-integration.md) 记录同一真实沙箱 mogud 上生产适配器的双向 10+5+3、重启冷读、配置故障隔离、旧端与审批先于 ACK 的竞答。原生请求副作用来自两个模拟 stdio 子进程；真实 Codex 0.153.2 仅在无外网命名空间验证 schema、initialize/initialized。未调用真实模型。

P6：同一逻辑会话完成真实 PTY 与浏览器交叉选模、提交、审批与重连，见[双端记录](p6-cross-client.md)。P7：完成性能对照、沙箱回滚、全量 Go/Web 运行及 A03/A07/A08/A14–A17/A19 的组合补证。复现和发布限制汇总在[交付报告](delivery.zh-CN.md)，[矩阵](acceptance.md)保留各批次退出码和证据范围。该批未用长旅程替代对立即续写时序的复核。

最终签收 P7：[立即续写](p7-settlement.md)已修复并定向 race 复验；[补证后的整轮门禁](p7-final-rerun.md)及[夹具发布修复后的定向验收](p7-fixture-frame.md)通过。工作树未提交；真实模型、真实账号和独立原生客户端互斥均不在实测结论内。
