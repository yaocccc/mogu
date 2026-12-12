# P4 步骤一：按原生边界重建只读时间线

已接通 `logicalSessionsV1` 的 `session.open → session.subscribe → session.history / session.itemChunk`。冷开、另一个连接按逻辑 ID 重开和显式重载使用同一组装器。没有多段证据的混合成员仍返回 `segments_unavailable`；单 Pi 不走分段组装，保留原生块 ID 和 fork 语义。未增加能力广告。

## 边界与接线

- `Server.timelineEvidence` 读取有序 `Store.Segments` 和 `Store.Transfers`；`Server.loadTimeline` 按完整 `NativeKey` 批读，读前台账不持有跨 I/O 的事务。组装完成后再比对分段、交接和成员。`handle.installTimeline` 只在未发布的句柄或 actor 上安装新的 items 切片和消息计数；重载后由既有 `publish` 生成 revision 和补丁。后续热切应在归属、代次和空闲均已核实的绑定过渡点复用这个安装入口，不能把候选绑定的部分数据直接写入正在发布的状态。
- 已封段只读取 `(after, through]`，校验原生前缀指纹。当前段从自己的 `after` 起读；若已有 checkpoint，也要求当前叶延续被认证的 checkpoint。复用旧原生资源必须能验证它之前的封段。Pi 的 `session.TimelinePreparation()` 可在一次受身份保护的文件扫描内逐区间返回错误；默认 Pi 读及交接证据读仍是全成功或失败。无法取得一致视图的原生资源不回退到盘尾。
- 块携带 `source`、`segmentId`，块与工具 ID 以持久段 ID 和原生局部 ID 分域，不泄露存储路径。同段多块仍共享适当的 `messageIndex`。跨段使用逻辑顺序，缺口不冒充用户或助手消息，也不增加消息计数。没有可读原生区间时发布 `history_unavailable`。列表标为可打开并不保证每一段正文仍可读。
- 后继段必须有 `verified` 映射，核对目标身份、段、起点、分支、原生 user ID 和直接父节点，再用 `handoff.Strip` 核对精确前缀长度及两份 HMAC。只从已核验的原生用户记录构造新的展示块，可保留用户图片。未获映射、实际字节不符或不能定位时，以 `handoff_unverified` 占位代替整段，既不返回原包装，也不按标记外观删除普通输入。
- 订阅和窗口分页共用同一份已核验的内存投影，不为每页重新读盘。分段完整订阅超过 8 MiB 条目预算会返回 `unavailable/history_too_large`，不发送伪装为完整历史的最近一页；窗口读者可继续按 revision 读取，超大单块沿用延迟块协议。

## 实测

各测试 shell 均先 `. tests/e2e-env.sh` 并确认 `[[ $HOME == /tmp/mogu-e2e.* ]]`。未访问个人会话、凭据、运行中的 daemon 或模型。

| 用例 / 命令 | 观察 |
|---|---|
| `TestMultiBackendSegmentTimelineWire/verified` | 预置转交账本，真实 WebSocket + 生产 Pi 文件读端 + 可编程 Fake。A 的 10 轮、B 的 5 轮、复用 A 的 3 轮得到 18 对用户/助手原生消息（36 个块，包括工具）；没有另加交接轮。验证跨段重用同一个工具 ID 仍与自己的参数对应，末段新输入的图片保留。首次打开只对 A、B 各读一次；订阅、窗口及逐页还原不增加读取次数。Pi 和 Fake 的 writer open 都为零。另一连接未经协商不能订阅，协商重开后块和 ID 相同。 |
| 同用例 `/accepted_only`、`/digest_mismatch` | 仅 ACK 或虽有已核验映射但实际用户输入摘要不符时，末段只展示一个待核对块，序列化快照不含测试前缀；前两段仍可见。 |
| 缺段、检查点与 revision | 外部换掉 B 的原生历史，重开后只在 B 的位置显示缺口，A 的两段不重复；旧 revision 不能读新窗口。恢复 B 再截去同一 Pi 文件的末段 checkpoint，另一轮单次 Pi 扫描仍保留 A 的首段和 B 的中段，不用盘尾替代丢失的边界。 |
| `TestMultiBackendTimelineBudget` | JSON 转义后的块超出完整帧条目预算时，完整订阅失败；已有完整订阅遇超限重载收到 `session.closed` 而非巨大 patch，窗口订阅仍收到 reset，可按索引读取带来源的延迟块。 |
| `go build ./... && go vet ./... && go test -count=1 ./... && GORACE=atexit_sleep_ms=0 go test -race -count=1 ./... -timeout=600s` | 隔离沙箱 `/tmp/mogu-e2e.iJF5I6`，全套通过。随后仅扩展测试的第二连接断言；该版本在 `/tmp/mogu-e2e.fLIRUa` 定向 race 各 10 轮通过，包含上述两项、逻辑列表、Pi 边界、窗口，以及任务书 P4 点名的五个原有用例。 |
| `cd web && npm run typecheck && npm test -- tests/contract.test.ts tests/protocol-routes.test.ts` | 通过，两个文件共 6 项；不是浏览器 E2E。 |

**范围与限制：** 这些是预置账本的读路径证据，不是生产跨原生发送、热切或崩溃恢复的证据。显式重开会重新检查原生历史，窗口按需传输但当前首次打开仍需准备内存投影，不是数据库中的正文缓存。没有逐区间读能力的后端如果整批失败，只能把该原生资源所涉区间标为缺口。当前举证不足时不推断缺失段的消息数，也不把人工作答视作核验；后续派发不得用这些占位作为交接材料。
