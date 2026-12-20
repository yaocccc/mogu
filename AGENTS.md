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
                    （runtime/、session/ 中部分文件移植自 pi-goui，保留源码注释中的来源说明）
internal/{secure,statefile,filematch,maputil,version,require}  共享工具包（加密传输、状态文件、@文件排序、map 辅助、版本号、测试断言），不依赖 daemon、client、tui
internal/client     WS 客户端库（发现、连接、请求/响应、事件），不含界面
internal/tui/**     Bubble Tea 界面、渲染、输入、主题、tui.json。只有 TUI 可以导入
internal/archtest   依赖方向测试（仅 _test.go）
examples/           只依赖协议的示例客户端（不导入本模块任何包）、后端配置和 Lua 插件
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
- 关闭标签 = `session.unsubscribe`：最后一个订阅者离开时，空闲会话确认后停止，忙碌会话后台继续、空闲超时后回收。断线不等于退订，只等空闲超时。`session.close` 为所有客户端停止 Pi。从未产生对话的会话文件在其 Pi 停止时删除。
- 订阅会话时，TUI 和 Web 请求有字节预算的最近条目（`Snapshot`），按需向前翻页。后续 `Patch` 的条目索引仍是绝对索引，`Revision` 必须连续；客户端发现缺口或收到窗口重置信号就重新订阅；断线重连后重新打开并订阅即可恢复，草稿保留在本地。
- 多个客户端可同时订阅同一运行中会话，看到的内容一致；对话框先答先得。

## 修改约束

- 协议不兼容时提升 `proto.Version`，握手时拒绝版本不符的连接。同版本内接收方忽略未知字段和事件。协议字段的权威定义是 [internal/proto/proto.go](internal/proto/proto.go)，不要在别处复制一份字段说明。
- 协议优先：协议是面向第三方客户端的公开契约，官方 TUI 只是其中一个客户端，不得为它开私有通道或依赖协议之外的 daemon 状态。改协议必须同步 [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md)、[docs/protocol.md](docs/protocol.md) 与使用手册中的索引。本次分阶段任务例外：不写设计文档（`TASK.md` 是工作文档）。用户文档只删除描述已删行为的段落，并做通过 `tests/check-docs.py` 所需的同步。
- `examples/minimal-client` 不得导入本模块任何包（由 `internal/archtest` 守护）。
- 不使用跨进程会话锁，也不检测其他进程的写入：只假定单 daemon，其他 daemon 或手动启动的 `pi`、`codex` 并发写入不在保障范围。不新增单实例限制；`daemon.lock` 仍只保护同一状态目录。旧版 `~/.config/mogu/locks` 中的文件忽略，不读写、不清理。不自动重发结果未知的操作。
- 模型选择留在当前标签。每个原生会话最多一个 writer。同实例继续当前会话。跨实例 next 到达队首且前序已结束时，仅读取当前有效分支的公开用户及助手文本，按容量脱敏裁剪，与本次请求合并为新会话的普通首条消息。禁止跨实例复用、同步、注入或额外推理。只有发起标签跟随操作收据中的目标，审批、停止、流式事件按目标句柄隔离。超时不证明未送达。连接代次与操作收据不可混用。
- 冷会话（`cold`）只读原生历史；首次写类操作才启动写者。
- 空闲回收只在确认无运行、无队列、无待答对话框、无订阅者且超过空闲时限后进行；活动状态未知（含后台活动桥的能力目录残缺）时保留。daemon 退出时回收自己启动的全部 Pi 进程组。
- daemon 的会话 actor 不同步等待 Pi 的 RPC 应答：查询放到 actor 之外，结果回投时按客户端代次与事件序号丢弃过期结果。
- 改名、删除前用句柄打开时记录的文件身份核对当前文件；Pi 报告的会话身份与打开的会话不符时停止接受命令。
- 后端文本不可信：渲染前净化 ANSI/控制字符。token 是访问凭据：不写日志、不进错误信息；状态目录 `0700`，`daemon.json` 与 `token` 为 `0600`。
- TCP 的 `/ws`、`/pair` 必须经 `internal/secure`（auth 2）。`/ws` 按序且仅提供 `mogu.noise.v1, mogu.rpc.v3`，`/pair` 只提供 `mogu.noise.v1`，均选中 `mogu.noise.v1`。线契约见 [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md#传输加密)；禁止新增明文、旧凭据头或自动回退，未认证的 4401 不得导致删除凭据。私有 Unix socket 的 `/ws` 只提供并选中 `mogu.rpc.v3`，不加密。`paired-devices.json` 的哈希兼作 daemon 认证密钥，按秘密处理。
- 认证用户能以 daemon 宿主权限运行 Pi 工具；默认只监听回环地址。本程序不是沙箱。
- 不自动安装扩展、不复制凭据、不改写 Pi 设置，不为 Codex 自动登录、扩大权限或默认批准服务端请求。
- 源码中“移植自 pi-goui”之类的来源注释是 MIT 归属说明，必须保留；`LICENSE` 不改。

## 从真实需求出发的测试

### 日常开发

1. **先定义行为。** 从用户需求、已确认的缺陷或公开契约出发，写清前置条件、触发动作、可观察结果和禁止发生的副作用。先找已有用例，能补强就复用。每条新断言都应能回答“哪种真实回归会让它失败？”
2. **按 TDD 先红、再绿、再重构。** 新功能或修复先写或补强最小行为测试，在改实现前运行，确认它因目标行为缺失或错误而失败。再做最小实现，重跑同一用例，通过后重构并检查相关回归。环境、编译或夹具错误不能证明复现成功。纯重构先锁定现有行为，纯文档改动做文档检查。无法先复现时记录原因和替代证据。
3. **在能观察到风险的最低层验证。** 纯逻辑用单测。会话、重连与队列通过公开协议和假后端核对请求顺序、身份、次数与最终副作用。TUI 用按键或鼠标事件验证屏幕结果。Web 的实际布局、焦点、滚动和剪贴板用浏览器验证。只在不同层保护不同风险时保留多层用例。
4. **让断言独立于实现。** 用已知输入和需求推导期望值。避免比较自己构造的常量、复制被测算法、只查 CSS 类名或在断言前调用会修复状态的函数。必需的元素和事件应先证明存在，不能用条件跳过或吞掉错误让测试通过。性能约束优先测读取字节数、请求次数等可重复指标。
5. **控制时序和隔离。** 用可控时钟、明确事件或有界等待验证异步行为。固定休眠不能证明操作已发生。清理定时器、订阅和共享状态。偶发失败要保留首次失败证据，单独复跑并检查顺序和并发影响，不能仅靠延长超时或反复重跑判定已修复。
6. **按风险取舍。** 合并或删除测试前说明原来防住的故障由哪条测试继续覆盖。不要以增加用例数、覆盖率或删减行数作为验收目标。遵守下方验证和沙箱要求，区分定向测试、全量测试与未验证范围。
7. **验证补强的测试能检出故障。** 对已有正确行为，用 `go test -overlay` 或临时 `git worktree` 一次注入一个故障，确认旧测试漏检、新测试因预期原因失败、恢复后通过。故障代码不入库。
8. **核对完整请求序列。** harness 的 `expect` 会跳过不匹配的帧。验证“没有发生”或“只发生一次”时，检查完整请求序列（如 `internal/tui/harness_test.go` 的 `queued`）。

## 验证

日常小改动先跑相关用例，例如 `make test PKG=./internal/daemon RUN=Compact`，并发相关改动直接用 `make test-race` 加相同筛选。无法定位用例时用 `make test-fast`（同名 Go 测试文件、相关 Web 单测，无法定位时扩大范围），并发相关改动加 `RACE=1`。不必先跑同范围普通测试。不要把筛选结果当成全量通过。

一轮检查先收齐失败，再批量修复，回验只跑相关项。Worker 只做自己范围内的定向检查；主会话核对命令和结果，确认相关代码和环境一致后，才可省去重复检查。长检查要私密、可靠地保存完整日志和实际退出码，不改变测试进程的 `umask`；先看摘要，按需查日志。

功能完成可用 `make test-changed` 或 `make test-changed RACE=1` 检查直接修改的整包；两个增量入口都不追踪反向依赖，不跑浏览器。候选版本稳定后，跨模块或发布前用 `make test` 和 `make test-race` 做 Go 全量回归；需要五项完整门槛时只跑一次 `make verify`（已包含上述两项、文档检查、Web 单测和浏览器 E2E）。它会打印临时日志目录，每项保留 `.log` 和 `.exit`。不要同时另开重型检查或每次编辑重复跑全量。优先使用带 CPU 预算和沙箱的 Make 入口；用户还有其他重负载时可加 `MOGU_CPUS=4`。排查测试顺序问题用 `JOBS=1` 关闭分片。

需要复现 CI 的完整检查时，在仓库根目录运行（同一个 shell）：

```sh
. tests/e2e-env.sh        # 隔离 HOME、MOGU_STATE_DIR、PI_CODING_AGENT_DIR、CODEX_HOME，保留 Go 缓存
[[ $HOME == /tmp/mogu-e2e.*/home ]] || exit 1
gofmt -l .
go build ./... && go vet ./...
go test -count=1 ./...
GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s
```

测试使用独立 `HOME`、`MOGU_STATE_DIR` 与 `PI_CODING_AGENT_DIR`，用假 Pi（`tests/fake_rpc.py`、`tests/fake_daemon_*.py` 或 Go 测试辅助进程）代替真实模型，不调用模型、不读写个人会话、Pi agent 目录或 `~/.config/mogu`。界面联调用 `tests/e2e-env.sh` 的沙箱 daemon 与 `tests/ptyshot`，不要结束或干扰用户自己运行的 mogud。如实报告实际运行的检查与未验证项。
