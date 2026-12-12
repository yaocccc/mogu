# P7 · 交接摘要与人工确认（F6/F7）

来源分隔回答三个问题：这是该原生身份在本逻辑会话中的首次使用还是复用？本次实际传递和省略了哪些记录？当前证据能否核验？`internal/daemon/timeline.go` 在读回目标原生记录、检查位置并用双摘要剥离交接包装后，才从同一条已验证转交账本生成 `details.handoff`。新增实现见 `timeline_disclosure.go`、`internal/view/handoff.go`；不新增 RPC、不改变协议版本或消息条数。工具的原生 `details` 不是证据。源首段、旧 daemon 或窗口起于段中时，不能从字段缺失推测完整性。

- 只传枚举、记录总数和从 1 开始的闭区间，每组最多三个区间及额外区间数。没有正文、文件路径、原生键、哈希或操作 ID。`complete` 只描述**本次增量**没有省略，不证明整个转录进入模型上下文。ACK 本身不足以显示复用或区间；摘要不符、不可读时只提示待核验。
- TUI 和浏览器在实际来源分隔显示摘要；未新增一条假的消息。中英文语义、客户端索引见双语 `docs/{protocol,guide}*.md`。
- 浏览器只对已知业务状态为 `unknown`、`create_unknown` 或 `accepted/terminal_unknown` 的操作提供人工确认。第一次点击展示具体操作及后果，可返回继续等待。第二次确认只调用 `operations.acknowledge`；保留草稿、允许继续查回执，不代用户发送或恢复队列。选择绑定到当前连接、标签和操作 ID；迟到的查询不能撤回已确认状态。daemon 仍是写入围栏的权威。

## 实测

每个测试 shell 均先 `. tests/e2e-env.sh` 并核对 `[[ $HOME == /tmp/mogu-e2e.*/home ]]`。执行使用沙箱 daemon、模拟 Pi/Codex stdio 子进程；真实浏览器为本机 Chromium，终端为 PTY。未调用真实模型或访问个人会话。

|检查|观测|
|---|---|
|`go vet ./internal/view ./internal/proto ./internal/tui ./internal/daemon`；`go test -count=1 ./internal/view ./internal/proto ./internal/daemon ./internal/tui ./internal/archtest`|通过。|
|`go test -race -count=10 -run 'Test(HandoffDisclosure\|MultiBackend(SegmentTimelineWire\|Acknowledg))' ./internal/tui ./internal/daemon`（正则中 `\|` 表示表格转义的 `|`）|两个新摘要测试、既有分段窗口、确认后 writer 保持及重启后围栏测试各通过十轮。`/tmp/mogu-e2e.1Vvk57/go-race.log`。仅有 ACK 或读回不匹配时不声称目标/覆盖。|
|`cd web && npm run typecheck && npm test`；Vite 生产构建|最终 47 个测试文件、374 项全过，类型检查与构建通过。初次协议契约测试指出 TS 类型名称及单行声明不匹配；修正 TS 声明后原断言全部通过，未放宽契约。|
|`cd web && bash scripts/e2e.sh --routes`|四项全部通过。在真实 Chromium 中看到完整增量 `Included 2 (#1–2)`、省略工具 `Omitted 1 (#2)`、复用目标，以及输入回读不匹配时只显示待核验。丢回执并重载后先取消（0 ACK）、再确认一次（1 ACK、0 submit、0 resume、0 create），草稿仍在且原生发送数未增加。最终沙箱 `/tmp/mogu-e2e.o8OiLc`。|
|`bash tests/multi-backend/cross-client.sh`|实际双端互选和重连通过。`/tmp/mogu-e2e.c3JEnn/03-reverse.pty.txt` 可核对首次目标 `Included 2 (#1–2)` 与切回 `Target reused · Included 2 (#3, 5) · Omitted 1 (#4)`；`05-reopen.pty.txt` 保留同一摘要。|

本记录只覆盖 F6/F7，不是 P7 全矩阵或发布签收。区间的计数单位是记录而非轮次；正文、从未登记的范围以及原生模型仍记得什么都不在摘要承诺内。
