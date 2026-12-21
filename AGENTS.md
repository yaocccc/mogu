# Mogu 开发指南

本指南适用于整个仓库。使用说明见 [README](README.zh-CN.md)，开发与发布流程见 [CONTRIBUTING](CONTRIBUTING.zh-CN.md)。

Mogu（Go 模块 `github.com/yaocccc/mogu`，仓库 <https://github.com/yaocccc/mogu>）是独立的开源 Go 项目，目标是好用、轻量、灵活的 agent 编排：核心小而清晰，把定制权交给用户。生产驱动为 Pi 和原生 Codex App Server（独立 stdio 子进程）；Fake 只用于测试。新增设计应避免妨碍 [README 中的路线图](README.zh-CN.md#路线图)所列方向，客户端不得读取 daemon 主机文件。

1.0 前不保证向后兼容：不保留旧数据格式、旧协议行为或旧客户端回退，不写迁移代码。必须保留防止提示词重复发送的投递账本（回执与结算）、对 Pi 和 Codex 原生历史文件的读取，以及破坏性变更前的备份。

所有后端同级，共用必选核心接口，各自声明可选能力。mogud 核心（`internal/daemon` 中 `backend/` 以外的部分）、TUI 和 Web 只按能力声明判断支持的功能。后端或模型提供方特有的代码只放在 `internal/daemon/backend`。

默认状态目录为 `~/.config/mogu`（可用 `MOGU_STATE_DIR` 或 `--state-dir` 覆盖）。Mogu 自己的数据（发现记录、token、项目列表、缓存、客户端设置）都在此目录。索引只支持当前 schema。版本不符时先保存一致备份，能从原生历史重建才重建，否则拒绝启动并明确提示。拒绝损坏的索引，禁止直接删除索引来重建归属。

Pi agent 目录中的会话、设置、模型和登录信息，以及项目内的 `.pi/settings.json`，都归 Pi 后端所有，只按 Pi 的格式读写。Mogu 不读写 `~/.pi` 下其他前端的文件。

## 架构

```
cmd/mogud           daemon 入口（单独启动的前台进程，客户端不会自动拉起）
cmd/mogu            TUI 入口（纯客户端）
internal/proto      WebSocket 线协议契约：方法、事件、数据类型（纯数据）
internal/view       展示模型（Item/Stats/Model…），daemon 产出、客户端渲染（纯数据）
internal/endpoint   状态目录与发现记录 daemon.json 的读写
internal/daemon/**  driver 中立契约、backend/{pi,codex} 原生适配、execution 执行控制、catalog SQLite 原生索引和操作收据、状态投影、项目列表、模型预览、git 摘要、WS 服务。只有 daemon 可以导入
internal/{secure,statefile,filematch,maputil,version,require}  共享工具包（加密传输、状态文件、@文件排序、map 辅助、版本号、测试断言），不依赖 daemon、client、tui
internal/client     WS 客户端库（发现、连接、请求/响应、事件），不含界面
internal/tui/**     Bubble Tea 界面、渲染、输入、主题、tui.json。只有 TUI 可以导入
internal/archtest   依赖方向测试（仅 _test.go）
examples/           只依赖协议的示例客户端（不导入本模块任何包）、Lua 插件和 systemd 服务示例
web/                浏览器客户端（Vue 3 + Tailwind CSS，独立的 npm 工程；只通过公开协议连接 mogud，约定见 web/README.md）
tests/              假 Pi（fake_rpc.py、fake_daemon_*.py）、e2e-env.sh 沙箱、ptyshot PTY 截图工具
```

依赖方向（必须保持，由 `internal/archtest` 守护；新增包时同步更新其规则）：

- `view` 不导入模块内其他包；`proto` 只导入 `view`；`endpoint` 只导入 `proto`、`view`。
- `internal/daemon/**` 与 `cmd/mogud` 的依赖闭包不含 `client`、`tui` 与 Bubble Tea。
- `internal/client` 不含 `tui`、`daemon` 与 Bubble Tea；`internal/tui/**` 与 `cmd/mogu` 的依赖闭包不含 `internal/daemon`。
- `examples/**` 不导入本模块任何包：示例客户端只依赖协议。

## 状态归属

- **会话归属原生后端**。Pi JSONL 文件和 Codex 线程各自独立，首次创建的实例永久拥有该会话。daemon 按工作目录聚合发现结果。`<state-dir>/sessions/index.sqlite` 保存一对一身份引用、别名、隐藏状态、创建意图和操作收据，不保存正文。不读写旧版混合历史，禁止写分段、覆盖区间或拼接历史。协议、客户端和 driver 不得引入 SQLite。冷读可用 Codex 元数据进程，但不能取得 writer、start 或 resume。临时句柄回收后按 daemon + `logicalId` 重开。
- **Dashboard** 的历史统计由 daemon 按连接订阅、单次扫描供所有订阅者复用；不要把它绑到会话 actor、让 TUI 扫描文件，或广播给未订阅的连接。工作区 Git 仍按 cwd 隔离。热力图按 daemon 的日历日解释，偏好保存在客户端。缓存或测试不得写进其他程序的目录或真实 agent 目录。
- **套餐额度**属于 daemon 主机的登录，不属于会话；`usage.plans` / `usage.changed` 只传展示数据。OAuth 凭据不进协议和日志；额度测试用假 transport、临时凭据和缓存，不访问真实服务。
- **项目列表**由 daemon 读写状态目录中的 `projects.json`（flock `projects.json.lock`、原子替换）；选中哪个项目是客户端状态。
- **客户端拥有展示状态与自己的标签**：打开了哪些会话、新会话草稿（首次发送才 `session.new`）、滚动、折叠、主题、侧栏位置（`tui.json`）。客户端不读会话文件、不启动 Pi、不访问 daemon 主机的文件系统；需要的数据一律走协议方法（例如 `sessions.list`、`fs.dirs`、`models.preview`）。TUI 可能与 daemon 不在同一台机器上。
- 关闭标签 = `session.unsubscribe`，不停止正在执行的任务。订阅、退订、断线和查看历史都不改变写者的空闲计时。`session.close` 为所有客户端停止写者。从未产生对话的会话文件在其 Pi 停止时删除。
- 订阅会话时，TUI 和 Web 请求有字节预算的最近条目（`Snapshot`），按需向前翻页。后续 `Patch` 的条目索引仍是绝对索引，`Revision` 必须连续；客户端发现缺口或收到窗口重置信号就重新订阅；断线重连后重新打开并订阅即可恢复，草稿保留在本地。
- 多个客户端可同时订阅同一运行中会话，看到的内容一致；对话框先答先得。

## 修改约束

- 协议不兼容时提升 `proto.Version`，握手时拒绝版本不符的连接。同版本内接收方忽略未知字段和事件。协议字段的权威定义是 [internal/proto/proto.go](internal/proto/proto.go)，不要在别处复制一份字段说明。
- 协议优先：协议是面向第三方客户端的公开契约，官方 TUI 只是其中一个客户端，不得为它开私有通道或依赖协议之外的 daemon 状态。改协议必须同步 [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md)、[docs/protocol.md](docs/protocol.md) 与使用手册中的索引。
- `examples/minimal-client` 不得导入本模块任何包（由 `internal/archtest` 守护）。
- 不使用跨进程会话锁，也不检测其他进程的写入：只假定单 daemon，其他 daemon 或手动启动的 `pi`、`codex` 并发写入不在保障范围。不新增单实例限制；`daemon.lock` 仍只保护同一状态目录。旧版 `~/.config/mogu/locks` 中的文件忽略，不读写、不清理。不自动重发结果未知的操作。
- 模型选择留在当前标签。每个原生会话最多一个 writer。同实例继续当前会话。跨实例 next 到达队首且前序已结束时，仅读取当前有效分支的公开用户及助手文本，按容量脱敏裁剪，与本次请求合并为新会话的普通首条消息。禁止跨实例复用、同步、注入或额外推理。只有发起标签跟随操作收据中的目标，审批、停止、流式事件按目标句柄隔离。超时不证明未送达。连接代次与操作收据不可混用。
- 冷会话（`cold`）只读原生历史；首次写类操作才启动写者。
- 空闲回收与订阅人数无关。写者无运行、无队列、无待答对话框和未结算操作，前台持续空闲满 `idleTimeout`（默认 `2h`），或全局空闲写者超过 `maxIdleInstances`（默认 `20`）且已空闲满 `minIdleDuration`（默认 `1h`）时才尝试回收。超额时先回收最早空闲的写者，释放前复查超额和原生空闲状态。`--idle-timeout` 覆盖 `idleTimeout`，`0` 禁用全部自动回收；前台活动状态未知时保留。已订阅的已保存会话转为 `cold`，下次写入再启动写者。daemon 退出时回收自己启动的全部 Pi 进程组。
  - 回收判断不解析工具返回的后台任务数据。未反映在前台状态中的任务不会阻止回收，可能被中断。
- daemon 的会话 actor 不同步等待 Pi 的 RPC 应答：查询放到 actor 之外，结果回投时按客户端代次与事件序号丢弃过期结果。
- 改名、删除前用句柄打开时记录的文件身份核对当前文件；Pi 报告的会话身份与打开的会话不符时停止接受命令。
- 后端文本不可信：渲染前净化 ANSI/控制字符。token 是访问凭据：不写日志、不进错误信息；状态目录 `0700`，`daemon.json` 与 `token` 为 `0600`。
- TCP 的 `/ws`、`/pair` 必须经 `internal/secure`（auth 2）。`/ws` 按序且仅提供 `mogu.noise.v1, mogu.rpc.v4`，`/pair` 只提供 `mogu.noise.v1`，均选中 `mogu.noise.v1`。线契约见 [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md#传输加密)；禁止新增明文、旧凭据头或自动回退，未认证的 4401 不得导致删除凭据。私有 Unix socket 的 `/ws` 只提供并选中 `mogu.rpc.v4`，不加密。`paired-devices.json` 的哈希兼作 daemon 认证密钥，按秘密处理。
- 认证用户能以 daemon 宿主权限运行 Pi 工具；默认只监听回环地址。本程序不是沙箱。
- 不自动安装扩展、不复制凭据、不改写 Pi 设置，不为 Codex 自动登录、扩大权限或默认批准服务端请求。

## 从真实需求出发的测试

- **先问漏掉什么。** 没有这条测试，哪种有实际影响的回归会漏过？优先复用已有保护。常量、字段名、静态文案、直接映射和无逻辑的转发通常不单测；外部契约在边界集中验证。仅复述实现或已失去意义的测试可直接删，有独立价值的行为合并时说明由哪里继续保护。不以用例数、覆盖率或删减行数为目标。
- **有行为要保护时先红后绿。** 从需求、缺陷或公开契约写最小用例，确认因目标行为失败后再改实现。环境、编译或夹具错误不算复现。纯重构先确认已有行为，纯文档跑文档检查。补强容易虚假通过的断言时，用临时 worktree 或 Go overlay 一次注入一个故障，验证旧测漏检、新测检出、恢复后通过，不提交故障。无法复现时说明原因与替代证据。
- **在能看到风险的最低层验证。** 纯逻辑用单测；会话、重连、队列用公开协议和假后端核对身份、请求顺序、次数与最终副作用（TUI harness 的 `expect` 会跳帧，查完整 `queued`）。TUI 用按键或鼠标验证屏幕；Web 布局、焦点、滚动和剪贴板用浏览器。不同层只保护不同风险。
- **判据独立、时序可控。** 从输入与需求推导期望，不复制算法、只查 CSS 类名或在断言前修复状态。必需事件和元素不能条件跳过。用事件、可控时钟和有界等待代替猜测性休眠，性能优先看读取量、请求数等。清理定时器、订阅和共享状态。保留首次失败证据，单独复跑并检查顺序与并发影响；不以放宽超时或重复重跑判定修复。

## 验证

- 编辑后先跑定向测试或 `make test-fast`；功能完成跑 `make test-changed`，补查消费者与浏览器。并发改动直接用 `make test-race` 或给增量入口加 `RACE=1`。改测试设施时跑 `make test-infra`。
- 跨模块或发布前跑 Go 普通与竞态全量。需要五项门槛时只跑一次 `make verify`，不另开重型检查。它不等于完整 CI。各级范围、例外、预算和复现命令见[贡献指南](CONTRIBUTING.zh-CN.md#隔离测试)。

先收齐失败再修复，回验只跑相关项。Worker 只做定向检查；主会话核对命令、结果、代码和环境一致后才可省去重复检查。长检查私密保存完整日志和实际退出码，不改变测试进程的 `umask`，先看摘要再查日志。

测试使用独立 `HOME`、`MOGU_STATE_DIR` 与 `PI_CODING_AGENT_DIR`，用假 Pi（`tests/fake_rpc.py`、`tests/fake_daemon_*.py` 或 Go 测试辅助进程）代替真实模型，不调用模型、不读写个人会话、Pi agent 目录或 `~/.config/mogu`。界面联调用 `tests/e2e-env.sh` 的沙箱 daemon 与 `tests/ptyshot`，不要结束或干扰用户自己运行的 mogud。如实报告实际运行的检查与未验证项。
