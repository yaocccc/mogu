# P7 补验：同一条轨迹的回放与切换时的本地状态

基点 `3c1007f6909d1282aabcb80583b850d4bcc48abf` 加共享工作树。以下只补 A08、A15、A16 的组合证据；没有改生产代码、现有断言或全局验收清单。

| 条目 | 测试与可观察结果 |
|---|---|
| A08：富历史双向切回 | `TestMultiBackendRichJourneyTrace/{pi,cx}` 各从一个已有原生用户轮次出发，经实际 WS 再提交 17 次。两方向均为原实例 10 轮、另一实例 5 轮、回原实例 3 轮：每轮等到 `completed` **且**有序用户历史、助手回答已可读，再继续。Pi 起步时独立日志为 Pi 12 次 prompt、Codex 5 次 turn/start；反向为 5、12。每个方向只有一个 Pi 文件和一个 Codex 线程。保留种子用户原图；首段和中段各有一个 `bash`，工具 ID、来源、参数、结果分开。种子含真实格式的压缩记录（Pi 指标 8000→1234 或 Codex `contextCompaction`）。重开 daemon 后按原 logicalId 冷读，三段全部条目与热视图相同，结果中无交接包装，不新增发送或 writer。没有声称模型实际执行了压缩。 |
| A15：同字节回放 | `TestMultiBackendClientTrace` 使用真实 WS、Pi/Codex 生产适配器、两个 stdio 夹具。独立订阅者在混合会话的 Codex 命令审批期间取得快照，旁观审批、工具完成和切回 Pi；最后独立重订阅。Go `Snapshot.Apply` 逐帧回放，与最后快照的**全部 JSON 字段**比较。`tests/multi-backend/trace/mixed.json` 是其中一份固定的脱敏订阅结果/patch payload，不是从期望快照倒推的 diff。其 23→35 共 12 个连续 revision，含 3 个带 delta 的帧、3 个替换条目帧，bindingEpoch 2→3。`TestMultiBackendRecordedClientTrace`、`TestMultiBackendTUIClientTrace`、`web/tests/client-trace.test.ts` 都读取此文件。另有一次从头采集 → 同 shell Web 直接读新文件的实测。Go 与 Web 的最终快照都等于那次 WS 重订阅，不把两份独立合成的数据当同轨迹。 |
| A15：丢中间帧 | 固定轨迹另一路故意丢 revision 30。Go 拒绝 31 并保持原快照不变；TUI 和 Web 各只发 **1 次额外** `session.subscribe`。让其余帧在修复应答前到达，之后两端恢复到 35 和新 epoch。迟到的旧命令目录（TUI）及无代次 Editor 不替换当前命令或编辑正文；Web 不调用 submit。此实验只破坏测试接收流，不改 daemon 发包顺序。 |
| A16：同一切换中的阅读与草稿 | `TestMultiBackendTUIClientTrace` 用 TUI 的实际订阅、事件分发、渲染与 WS 请求路径，在首个长消息处停止跟随，留下正文和图片。连续回放与丢帧重订阅两条分支都核对同一标签、logicalId、可见块相对行、offset、跟随状态、未发文本与附件字节。`tests/multi-backend/trace/retention.sh` 另启真实 Chromium 和 PTY，在同一沙箱 daemon 上先 Pi→Codex；浏览器手动向上滚动、放入未保存的本地 PNG 和草稿。PTY 选择 Pi 并发送，浏览器看到第三段和目标复用。断言原活动标签 DOM 节点未替换、长消息块 ID 与视口相对坐标/scrollTop 未变、原图字节和草稿仍在，浏览器未替该草稿提交。最终屏幕证据 `/tmp/mogu-e2e.rnUKpz/{shots/retained-draft-anchor.png,retention-peer.pty.txt}`。参见[原双端旅程](p6-cross-client.md)。 |

## 复现

从仓库根目录运行；`web/node_modules` 已按锁文件安装。各测试 shell 隔离 HOME、Agent 目录与凭据；浏览器脚本还会自行建立一个新沙箱。

```bash
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]] || exit 1
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local npm_config_offline=true
# 重新采集：导出路径固定为当前沙箱，不覆盖仓库样本。
export MOGU_EXPORT_CLIENT_TRACE=1
go test -count=1 -run '^TestMultiBackendClientTrace$' ./internal/daemon
(cd web && npm test -- tests/client-trace.test.ts)
unset MOGU_EXPORT_CLIENT_TRACE
# 固定样本和两方向富历史，包含 socket/真实子进程而不运行模型。
go test -race -count=10 -run '^TestMultiBackend(ClientTrace|RecordedClientTrace|TUIClientTrace|RichJourneyTrace)$' ./internal/daemon ./internal/tui
(cd web && npm run typecheck && npm test)
bash tests/multi-backend/trace/retention.sh
```

脱敏只作用于导出副本：记录顺序、revision、epoch、索引、文本、工具内容与 ID 的相等关系保留，主机路径、原生/逻辑标识和墙钟时间替换。先对原始收包回放，再对导出副本回放；不记录认证帧。固定样本的回放是确定的，重新运行 native 进程不要求有完全相同的调度和时间戳。

**实测与边界。** 同份新文件两端回放退出 0（`/tmp/mogu-e2e.V8QZeW`）；定向 Go race ×10 退出 0（`/tmp/mogu-e2e.A4tAYi/trace.log`）。TUI 加入实际修复订阅计数后又通过 ×10。两包 vet、普通 daemon/TUI/archtest、Web typecheck、Web 全部 48 文件 376 测试均退出 0。浏览器/PTY 在两个独立沙箱通过；首次试跑只改 `scrollTop` 而未产生滚轮意图，另一次未关闭 TUI 模型菜单，均未经过目标动作；最终使用真实滚轮并等待已发布的选择后退出菜单，未改变产品或几何断言。

早期富历史试验仅等终态就开始下一轮。在 race ×10 的 Pi 起步方向观察到两次 `rich-18` 未投递（`failed/binding_changed`），另一次 `rich-12` 未在期限内到达 `completed`。这不证明重复发送，也不能证明仅凭终态就立即可安全写入。最终 A08 测试增加了逐轮可读历史断言，不重试提交，且只在终态后更新下一轮的原生夹具配置；它不签收“只等终态便高速连续发”的时序。若要消除这一限制，需要单独检查活动段检查点、异步投影回投和原生终态的先后关系。真实模型、机器掉电、客户端进程退出后未持久化的附件，不属本次验证。
