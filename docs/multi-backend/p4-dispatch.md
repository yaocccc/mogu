# P4 步骤二：跨原生派发实测

本记录覆盖显式协商后的 daemon WebSocket 执行路径，不是产品发布、真实模型或 P4 全阶段的验收声明。没有开启新功能广告，也没有新增客户端方法或修改协议版本。

## 从选择到一次原生写入

- `route_send.go` 在提交时冻结 operation、目标、thinking、intent、附件；到队首才从 `catalog.CurrentMember` 取源。跨原生只接受 `next`。`transfer_dispatch.go` 在 actor 之外取得空闲和 live leaf 证据，回投时核对同一 writer、活动及未决状态。兼容 Pi 使用它已经持有的 RPC 客户端和租约读取 `get_entries`，不另开 Pi。冷源须先恢复**源**以认证，不能在停进程后拿盘尾冒充 seal。
- `transfer_plan.go` 批读已封段和固定源上界，校验归属、祖先与指纹。旧交接行必须先按其已核验位置和双 HMAC 剥离才可进入下一次提取。被压缩的目标不直接沿用旧覆盖。普通 Pi 导出只取当前分支 user/assistant 的原生 text block，不导出 thinking、工具、附件、审批或环境；先整条排除无需传递的助手日志和代码块。可能含敏感信息的非必要助手回复整条省略，保留序号并记录省略区间。必要记录无法安全导出时，只有已核验目标覆盖且未被压缩才可跳过。禁止把这些记录用于新建目标。用户记录按必要约束处理，装不下则失败。Pi 的窗口预估不是精确 token 计数：预留半窗并在写前复查原生 context usage。Pi 前缀携图目前明确拒绝，不能估算图片预算时不裸发文字。
- 只有确认旧 writer 已释放才取得目标 writer；清理不确定保留隔离。创建前登记 intent；新 Pi 先保留独立路径，按真实租约 inode 和盘头绑定。新目标要证明空根，旧目标要证明与上次封段相同的叶及前缀。在已持有空闲旧目标且证明它在固定尾后另有追加时，才可释放它、重新构建完整上下文、创建替代目标；不会借新建绕开锁、来源缺失或未知回执。重新核对固定源区间后，`BeginTransfer` 是唯一派发许可。只发一条带前缀的原生输入。
- 强关联 ACK 调用 `CommitHandoff`，同时封源段、开目标段和登记回执；明确拒绝或不确定分别调用 `FailTransfer`，不产生空目标段。Pi 的 ACK 是该原生 RPC 的请求 ID，不伪造 turn ID。绑定还须在同一代次、同一前置锚点之后，找到唯一直属的新增用户输入；不按相似正文搜索历史。`transfer_verify.go` 用读回的目标、位置、消息 ID、前缀长度和双 HMAC 核验；收到 ACK 不表示已核验，也不表示轮次完成。可读进度按原生消息检查点计数，不是 token 数或 UI revision。
- `timeline.go` 为同一 actor 安装有来源的时间线；已封前缀作为不可变展示缓存，后续稳定进度仅重建活动段。无从确认归属的流片段不直接发布；确认后的用户/助手项由原生历史投影。重开重新验证。未知或未核验尾部不允许继续派发；已确认失败的候选不是新段。恢复时只接受能独立重新关联原生回执的证据，不重发。普通 Pi 的 RPC 编号不是跨进程原生凭据，重开不单凭该编号解除围栏。

## 证据

| 用例 | 可观察结果 |
|---|---|
| `TestMultiBackendPiDispatchHandoffWire` | 真实 WS `new / selectRoute / submit / open / subscribe`，从空 Pi 开始 10 次提交，切换到测试后端 5 次，再恢复原 Pi 3 次；18 个用户输入按顺序投影为 36 项。Pi 只启动两次（新建、恢复），原生文件只有一条带真实返回输入的包装。|
| `TestMultiBackendDispatchFreshPiWire` | 反向从空测试后端开始，经受信路径创建新的空 Pi，再回原绑定；同样 10+5+3、36 项，测试后端 13 次发送/只创建一次，Pi 进程只启动一次。`internal/daemon/testdata/handoff_pi.py` 是模拟原生子进程：只为沙箱测试启动空分支，随后使用既有 `tests/fake_rpc.py` 的实际 stdio 协议。|
| `TestMultiBackendDispatchHandoffWire` | 两个独立测试驱动共享 writer 峰值观察器，复用及外部尾部追加两种情况均只有一个并发 writer、18 次原生发送。复用只补中间差量；替代目标得到完整逻辑分支，不含外部追加。索引关闭重开后为 3 段，检查点 20/30/36（每轮各一条用户及助手消息），两次交接均 verified；另一 daemon 冷开无 writer，所有块与热视图一致。16 个未标明归属的活动流片段不出现在 WS 事件中，观察到活动段结算时封存的另一原生资源读取数不增加。|
| `TestMultiBackendDispatchFailClosed` | 排队后重新选择不改投，来源含排队后才落盘的助手答复。源损坏、预算不足时不创建目标且保留源 writer；原生拒绝不产生接受；原生已接受但 ACK 丢失保持 unknown。对已 ACK 但不能核验的段，热流、重开及重启只显示缺口。查询/重放不增加发送数；源仍可读；继续派发被拒。|
| `TestMultiBackendPiHandoffDisclosure` | 检查普通用户约束、助手文本、工具角色、凭据标记及日志块的不同处理。此测试不说明能识别任意自然语言里的秘密。|

所有构建和测试 shell 均先 `. tests/e2e-env.sh` 并核对 `[[ $HOME == /tmp/mogu-e2e.* ]]`，离线使用已有 Go 缓存。`go build ./...`、`go vet ./internal/daemon/...`、`go test -count=1 ./internal/daemon/... ./internal/archtest` 和同范围 `go test -race -count=1` 通过。上表五项及任务书列出的 `TestMixedDeltaTailAndTruncation`、`TestPreviewDescriptorRejectsConcurrentChanges`、`TestForkLiveAndCold`、`TestIdentityDriftStopsWriter`、`TestUnsubscribeStopsIdleKeepsBusy` 另经定向 race 各十轮；新增封段读取计数断言后对应 A→B→A 用例又经 race 十轮。原有时间线的 accepted-only 测试保留：仅依据库中的 ACK 和一个可读 ID 不允许把 Pi 段改成 verified。

**普通 Pi 回归中观察到的波动。** 最终复验中，daemon 子树全量 race 有一轮在 `TestFixtureBigToolResult` 失败；保持同一源码重跑全量 race 通过。单跑 `go test -race -count=20 -run '^TestFixtureBigToolResult$' ./internal/daemon` 亦出现一次失败：`/mogu-big` 的普通 `session.prompt` ACK 后立即订阅时，bash 项仍是 `Running:true, HasResult:false`。这个用例不协商路由、不调用交接，HEAD 上也有同一个立即取快照的断言；应答和事件通过两条队列送达。这里**没有**在本任务开始前的相同工作树上做对照复现，因此不作“已证明基线缺陷”的归因。未改用例、未把普通 prompt ACK 强行改成终态屏障。新增失败分支的段数和重启断言另经 race 十轮通过。全套 race 不能据此宣称稳定全绿。

## 边界

- 未调用真实 Pi/Codex 或模型，也未验证官方 TUI/WebUI、全部进程硬退出注入点或 P7 性能。上述重启是关闭后重开相同 state-dir，不能代替 SIGKILL 矩阵。
- 不能确认空根、剩余空间、原生空闲、必需文本可披露、回执归属或同一固定分支时会拒绝或保持待核对。这是安全失败，不是无损迁移承诺。文本筛查不是自由文本的通用保密分类器。Pi 的未归属增量目前延迟到可认证历史再展示；不以未核验的实时回显换取更快的首屏。
