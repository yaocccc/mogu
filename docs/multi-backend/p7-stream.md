# P7 · F1/F3：原生富历史和终态前的增量

本次验证范围是 daemon 的 WebSocket 订阅。使用生产 `backend/codex`、独立 stdio 模拟 App Server 及真实 WS，不使用模型、账号或个人运行目录。

**F1 — 展示与交接文本分开。** 原先 Codex 单成员冷开和热端历史确认都以 `driver.Record.Text` 重建视图。该字段用于披露筛选，不能还原工具输出、附件或推理摘要。现在 `logical.go` 和 `route_history.go` 共用富区间读取器；不提供富投影的适配器才使用原来的文本投影。原生可读后用原生块 ID、消息序号、工具终态、图片和公开推理摘要安装确认历史，未落盘的临时输出不转成历史。

**F3 — 写入许可、应答、显示和落盘仍是不同的证据。** `backend/codex/events.go` 仅从当前线程和轮次的已知类型通知生成 `driver.DisplayUpdate`。助手/工具 delta 必须匹配本轮已启动且未完成的对应类型 item；不会把 `userMessage` 或未知 envelope 转成助手消息。`stream_display.go` 再核对 writer、epoch 和对应 turn 的已接受操作。多段会话还须有已通过前缀位置与字节验证的活动段；缺少证据时保留缺口。投影仍复用原有的 Patch/Snapshot 协议，不创建第二条订阅流。在相同的 ID 上显示工具进展、最后一次上下文 token 数及上下文窗口；有效的 `model/rerouted` 更新实际模型，不把下一轮的选择当作实际模型。显示增量不读原生文件，不触碰历史序号、不发请求、不解除围栏。认证后的原生回读替换暂态显示。

## 可复现的断言

`internal/daemon/codex_stream_wire_test.go` 的 `TestMultiBackendCodexStreamWire` 使用两个顺序出现的原生请求作为同步屏障。第一个答复后原生端发送增量；在第二个答复前既不结束轮次，也不会从 `thread/read` 提供相应的助手文本或工具输出。因此轮次结束后才重读或只检查最终列表不能通过此测试。

| 场景 | 实际断言 |
|---|---|
| `single` | 仅 Codex 实例。操作仍是 `accepted` 时，订阅补丁出现助手内容、正在运行的 bash（命令和输出）、321/8192 上下文用量及实际重定向模型。终态工具 ID 不变，回读后有原生输出、原图片与公开 reasoning summary；未保存的临时助手块消失。逐 revision `Snapshot.Apply` 的序列化 items 与重新订阅、daemon 重启后冷开一致。原生 create/resume/send 计数冷开不增加。 |
| `mixed` | 通过真实提交从可计数的测试源转交到生产 Codex 适配器。活动块带目标来源和段 ID；两次审批之间观察到原生增量，封段源的读计数不增加。重启重建与热投影一致。 |
| `unverified` | 目标有真实 turn 回执，但 `thread/read` 中的首条输入与派发字节不匹配。即使真实助手/工具、用量及模型通知已到达、审批已回答、轮次已结束，仍显示 `handoff_unverified`，不发布该段的增量或用户包装。 |

夹具还发送错 thread、错 turn 以及借用用户 item ID 的助手 delta；测试检查 WS 事件，不只检查最终快照，确认错误归属哨兵、原生交接包装和非公开推理哨兵均未出现。

最终检查在 `/tmp/mogu-e2e.UXEzza`，shell 先 `. tests/e2e-env.sh` 并核对 `HOME`/`CODEX_HOME`，Go 模块离线，临时文件、Python 字节码位于沙箱：

- `python3 -m py_compile tests/fake_codex_app_server.py`、`go build ./internal/daemon/...`、`go vet ./internal/daemon/...`；
- `go test -count=1 ./internal/daemon/... ./internal/archtest` 及同范围 `go test -race -count=1`；
- `go test -race -count=10 -run '^Test(MultiBackend(CodexStreamWire|DispatchFailClosed|SegmentTimelineWire)|NativeDriverContract|StreamSharedSnapshotAndDialog)$' ./internal/daemon ./internal/daemon/backend/codex`。以上均通过。

**边界：** 此处不估算无来源证据的模型或用量，不向混合会话转发不能定位到轮次/条目的旧式文本 delta。隐藏推理不是可显示的 reasoning summary；不传输隐藏推理。混合会话显式重开仍会重新认证封段，本测试断言的是消费流式事件不会重读封段。未运行真实模型或客户端 UI，不代表整个 P7 已验收。
