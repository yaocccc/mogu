# P6 · TUI 路由与恢复

本记录只验收终端客户端。浏览器与 TUI 对同一会话的双向联动不在这批证据内。未修改 daemon、协议或 Web，也未提交、推送或调用模型。

## 操作与身份

- 每条连接（含重连）根据 `daemon.info.features` 协商，成功后才请求逻辑列表、重开和订阅。未广告新特性的旧端继续用 file/handle、原生 Pi picker 和 `session.prompt`。在已有的分 daemon 标签作用域内，以 `logicalId` 去重、分组和重开；空 file 不是草稿身份。原 `--session FILE` 仍由 daemon 检查 file 归属；`-c` 打开当前项目最新条目。
- `Ctrl+L`、`/model` 或点击输入框右下角打开原模型菜单。多实例显示实例与模型；选中同名模型发送的是不透明 `routeId`。本地草稿只暂存选择，首发按 `creationId + routeId` 创建目标，并在订阅后以创建回执里的版本提交。已有会话用 `selectRoute` CAS；过期时刷新并保留草稿，不改投。不能把旧 staged 模型或显示名唯一映射到可信实例时要求重选。仅因尚无选路而只读的会话可以先选择；不会把这一情况误当作外部 writer 竞争。
- `Enter` 提交，`Alt+Enter` 请求后续输入；沿用键位配置。已核对的单段 Pi 活动配置支持原 steer/followUp。改档位、改路由或已有 FIFO next 时，不让后发输入越过它。其他绑定未证明支持原生队列时用 `next`。`/cancel-next [ID]` 取消未发；点击提示或按 `Alt+R` 核对未决回执或显式继续未发送队列。查询不会触发发送。`/ack-operation ID` 有二次确认，既不重发，也不解除 daemon 持久围栏。现有 `/abort` 和原生审批保留。队列显示冻结的实例/模型和档位，当前与下轮不同时分开显示。
- `routes.go` 保存本地请求 ID 和未确认输入（含图片），连接中断只重协商、重开和查账。确定未发、拒绝、撤回和送达未知时可恢复输入；同一操作的迟到响应不会自行再发送。**草稿和附件只保存在当前 TUI 进程内**；退出 TUI 或客户端与 daemon 同时掉电不保证恢复本地正文。
- 分段来源、缺口和延迟块只在展示层添加，不更改快照或窗口游标。收到新绑定代次时废弃旧模型/档位、命令、补全、对话框及 Worker 读取；旧段的 Worker 只展示已经投影的记录。原生审批回复带不透明请求 ID 和该请求自己的 epoch（不可用标签名替代）。不能归属到当前绑定的旧 Editor 通知不覆盖输入框。

## 可复现验收

每个测试 shell 先 `. tests/e2e-env.sh` 并核对沙箱 `HOME`；Go 使用 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`。未读取个人 Agent 目录、凭据或连接现有 daemon。

| 检查 | 观察 |
| --- | --- |
| `bash tests/ptyshot/routes.sh` | 真实 `mogu` PTY（72×25）、真实 `mogud`、生产驱动 + 模拟 Codex/Pi stdio 子进程。选择 Codex 首发；命令审批在 ACK 前显示 `fixture action`，按 `y` 才批准。再选择 Pi、提交第二轮；真实重启后两个来源、两条答复和未发送的草稿仍在。独立夹具日志分别只有一次 Codex create/turn/start/批准、一次 Pi start/prompt；没有重复答复。另起 TUI 用 `-c` 冷开；另建纯 Pi 会话后用 `--session FILE` 重开，未混入前一个逻辑会话的消息。最终屏幕：`/tmp/mogu-e2e.pwvHMo/{screens,reopened,continue,pure,file}.txt`。 |
| `TestTUIRouteSelectionAndUncertainAttachment` | 两个同名模型、同名实例标签。检查实际 WS 参数的 routeId、期望版本、操作 ID、图片；拒绝过期选择，未知提交取回文本及图片，再次 Enter 不产生写请求。 |
| `TestTUIRouteReconnectQuery`、`TestTUILogicalIDsAndNegotiation` | 第二连接先协商，再按原 ID 查账、按逻辑 ID 重开。未创建、未 submit/prompt。两个同名空 file 条目父子分组、冷句柄重开、换 daemon 同 ID 均不串草稿。 |
| `TestTUIRouteEpochAndFrozenQueue`、`TestTUIRoutedIntentCannotOvertake` | 丢弃旧代次命令和不可信 Editor；显示冻结的路由/档位，取消带准确操作 ID；纯 Pi 原生队列可用，但改变 thinking 或已有 next 后不插队。缺段的展示不污染协议快照。 |
| `TestTUIRouteMouseStagesWithoutWrite`、`TestTUIUnboundReadOnlyCanSelect`、`TestDaemonSwitchRoundTrip` | 鼠标选择第二个同名目标而不启动/发送；未选路的可用冷会话可打开菜单，他人持锁仍禁止。既有 daemon 切换往返未回归。 |
| `go build -o "$MOGU_E2E/mogu" ./cmd/mogu`、`go vet ./cmd/mogu ./internal/tui/... ./internal/client`、同范围 `go test -count=1` 与 `go test -race -count=1` | 全部通过；上述八项 TUI 用例另以 `-race -count=10` 通过。最终 Go 沙箱 `/tmp/mogu-e2e.JjCyp7`。 |

早期回归发现路由命令挤掉旧端首屏的 `/new`，以及只读判定放开键盘菜单却漏了鼠标命中；修复实际命令表和两个命中路径，没有删测试或放宽断言。

## 历史来源与 Worker 代次复验

主会话历史项没有逐项模型字段，因此标题显示“助手”，保留已认证的分段来源，不再借用当前模型。Worker 详情打开时固定连接代次、句柄和 bindingEpoch；首次读取与增量轮询都携带原 epoch，处理成功或错误回执前再次核对，不向替代绑定追查旧记录。

隔离 HOME 中 `go test -race -count=1 ./internal/tui` 通过，包括来源与 Worker 跨代回执回归。`bash tests/multi-backend/cross-client.sh` 通过：`/tmp/mogu-e2e.fZAHet` 的 `03-reverse.pty.txt` 显示 `Source · cx` 下为 `◈ Assistant` 和 `fixture answer`，不再显示 Pi 模型。真实 PTY 和 Chromium，原生子进程为夹具，未调用真实模型。

## 边界

当前公共 `ModelRoute`（`internal/proto/routes.go`）没有逐路由 steer/followUp 标志、可信默认实例或逐项历史节选范围。TUI 不按显示名猜能力或默认实例：多实例无明确选择时要求选模；非 Pi 或混合绑定保守走 next；跨实例时提示下一次提交可能携带历史节选，不声称知道未公开的具体包含/省略条数。菜单是否可选不等于账号或模型实测。全矩阵、浏览器刷新与双端联动需另验。
