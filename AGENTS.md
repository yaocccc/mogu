# Mogu 开发指南

Mogu 是轻量的 Go agent 编排工具，核心保持小而清晰。按任务查阅[使用手册](docs/guide.zh-CN.md)、[目录和依赖方向](CONTRIBUTING.zh-CN.md#目录与依赖规则)或 [Web 开发指南](web/README.md#开发与验证)。

## 项目边界

- `mogud` 独立启动。TUI 和 Web 都是公开协议的客户端，不能直接访问 daemon 主机文件、启动后端或依赖私有通道。标签、草稿、选模和展示偏好属于客户端。
- Pi 和原生 Codex 同级，Fake 只用于测试。后端和模型提供方特有的逻辑只放在 `internal/daemon/backend`，核心和客户端按能力判断。新增包时核对 `internal/archtest`。
- 1.0 前不保留旧格式、旧协议回退或迁移代码。仍须读取 Pi 和 Codex 原生历史，保留投递账本，破坏性变更前先备份。
- 改[公开协议](docs/protocol.zh-CN.md)时，以 `internal/proto` 为准，同步中英文协议、[手册索引](docs/guide.zh-CN.md#协议概览)和 Web 类型。不兼容时提升 `proto.Version`，握手拒绝版本不符；同版本忽略未知字段和事件。

## 会话与数据安全

- 会话正文归创建它的原生实例。一个原生会话最多一个写者，冷读不得启动或恢复写者。只假定单 daemon，不加跨进程会话锁。索引不存正文，不拼接历史。拒绝损坏的索引；版本不符时先做一致备份，只在能从原生历史重建时重建。
- 改派发或回收前查[会话状态机](docs/design/session-state-machine.zh-CN.md)。超时不等于未送达，结果未知时查原操作回执，不自动重发。跨实例发送按[交接规则](docs/protocol.zh-CN.md#交接摘要)新建独立会话，不复用写者或同步历史。退订不停止任务，订阅也不保活写者。按[空闲回收配置](docs/guide.zh-CN.md#mogudjson)回收前复查原生空闲状态，无法确认时保留写者。
- Mogu 自有数据只放在[状态目录](docs/guide.zh-CN.md#状态目录与安全)。Pi 原生文件仅由 Pi 后端按原生格式处理，不读写其他前端的文件。不自动安装扩展、改写 Pi 设置、复制凭据、代用户登录、扩大权限或默认批准请求。
- 已认证用户可以用 daemon 宿主权限运行工具，默认只监听回环地址。渲染前净化后端文本中的 ANSI 和控制字符。
- 状态目录 `0700`，`daemon.json` 和 `token` 为 `0600`。凭据和 `paired-devices.json` 的认证哈希都是秘密，不进日志或错误。TCP 的 `/ws` 和 `/pair` 必须经 `internal/secure`，遵守[传输契约](docs/protocol.zh-CN.md#传输加密)，不回退明文，不因未认证的 4401 删除凭据。

## 验证

- 测试只用隔离的 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR`、`CODEX_HOME` 和假后端。用仓库的 Make 入口或 `tests/e2e-env.sh`，不调用真实模型、不碰个人会话、配置或正在运行的 daemon。
- 行为变化先用最小用例复现，再修复。断言可观察的结果；涉及投递时核对请求顺序、次数和副作用。保留首次失败证据，不用重复跑通代替排查。
- 按[改动风险](CONTRIBUTING.zh-CN.md#隔离测试)选检查：先定向测试，完成后 `make test-changed` 并补查消费者；并发改动加 `RACE=1`，测试设施改动加 `make test-infra`。纯文档用 `python3 tests/check-docs.py`。说明实际通过、失败和未验证的范围。
