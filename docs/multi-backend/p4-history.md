# P4：按原生区间读取 Pi 历史

本批提供读端和空闲证据，不改变 daemon actor。一个进程的身份、一个已持久化的叶节点和一份空闲证明是三件事；任一项不能替代另外两项。

## 接线接口

- `driver.ReadSpans(ctx, reader, key, spans) ([]driver.History, error)`：按请求顺序返回同一 `NativeKey` 的 `(After, Through]`。`driver.SpanReader` 的可选方法签名为 `ReadSpans(context.Context, driver.NativeKey, []driver.Span) ([]driver.History, error)`。Pi 和 Fake 均一次读取原生资源；单段旧驱动逐项调用 `ReadHistory`，不承诺一次物理读取或跨请求快照。调用者按 key 分组，必要时要求批量能力。全成功或返回错误，无替代范围。
- 空 `After` 表示根；空 `Through` 表示当前叶，**不能**用于已封段。封段读回须传入之前保存的非空 `Span.Through` 与 `Span.Fingerprint`。Pi 校验命名空间、路径、inode、header ID、读取前后的文件版本；前缀指纹覆盖 header ID、CWD 和从根至 `Through` 的完整原生记录摘要。之后的分支或追加不会扩展固定范围。未知父节点、环、重复 ID、非祖先的下界或指纹不符均拒绝。文件不存在与历史不可信是不同错误。新的 Pi 指纹包含 header 身份，不应当作旧版未带 header 的摘要使用。
- `(*pi.Driver).ReadProjectedSpans(ctx, key, spans, prep) ([]session.ProjectedSpan, error)`：同一次受身份保护的读取同时给出 `History`（交接只读用户/助手文本）、`Items`、`ItemEntries []string`（逐块对应原生记录 ID）及 `MessageCount`。工具调用与结果在范围内合并，多 block 可共享一个 owner；幂等或反查不能只用正文、屏幕下标或工具名称。每个区间独立构造 extension projector，能恢复截止点之前已存在的压缩指标。纯冷读传 `session.SnapshotPreparation{}`；保留已确认的 fork/display alias 时传**同一原生会话**的 `state.SnapshotPreparation()`。不会把实时工具、对话框或 live 消息注入已封段。
- `prep.PrepareFileSpans(ctx, path, spans) (session.Header, []session.ProjectedSpan, error)` 用于已可信的本地路径、无扩展的投影。具有原生身份的 daemon 调用应走上述 Pi 方法，而非绕过其 rooted open。底层 `prep.PrepareSpans(ctx, header, path, body, spans, session.SpanOptions)` 从 header 后扫描一次，构造共用条目索引，复用 RPC 快照的父链校验。`SpanOptions.Rich` 请求展示块，`NewProjection` 为每段构造独立展示实例，`Verify` 可按条目核对即时 RPC 证据。
- `(*session.State).Leaf() string` 是最近加载的原生叶节点。`ItemsAfter(entry string) ([]session.Item, int, error)` 在 owner goroutine 上返回活动段的展示后缀和局部消息数，包括尚未落盘的流式块；不能把那些块用于封段。边界可为不可见的元数据条目，不能为 display alias。只读取当前内存状态，不访问磁盘。包外仍须验证 binding epoch / revision 再发布。
- Pi 的已认证绑定提供 `ReadLiveHistory(context.Context, after string) (driver.History, error)` 和 `ConfirmIdle(context.Context) (bool, error)`。前者固定 `get_entries.leafId` 并与磁盘核对；后者核对绑定身份、调用既有 Pi 活动证明、再核对身份；能力缺失与能力返回畸形数据不等价。只有 `true, nil` 是当时空闲的证据。调用者必须串行化后续发送、检查自己的队列和未决交互，不能依靠此方法原子释放 writer。
- Pi 在首条消息前以及切换模型或思考档位时可以写入 `model_change`、`thinking_level_change`。目标交接只允许这两种连续设置出现在已核验边界与首条用户消息之间。`History.Settings` 记录区间起点、起点指纹和连续设置末项，保留原生父节点和完整指纹。提交前检查设置区间，回读时核对同一祖先和消息，重开与后续交接也按同一边界剥离前缀。含工具结果、压缩或自定义条目的区间即使没有可导出正文，也不能视为纯设置。源写者释放后仍严格核对固定源尾。
- Fake 绑定也提供这两个方法。在发送的任一阶段、活动轮、待答审批或原生写出结果未知时不给空闲证明。`fake.AppendAssistant(key, turnID, itemID, text) error` 为仍活动的 native turn 追加助手记录，不代发 `TurnEnded`。`fake.HistoryReads(key) int` 与全局 `fake.Counts().HistoryReads` 可断言实际读取次数。

## 验证

每个测试 shell 先 `. tests/e2e-env.sh` 并检查 `[[ $HOME == /tmp/mogu-e2e.* ]]`；离线 Go 缓存，未读取个人 Agent 配置或调用模型。基于工作树 `3c1007f` 加并行改动：`go vet ./internal/daemon/...`、`go test -count=1 ./internal/daemon/... ./internal/archtest`、同范围 `go test -race -count=1` 通过。下列八个定向用例另运行 `-race -count=10`：

| 用例 | 可观察结果 |
|---|---|
| `TestMultiBackendPiProjectionSpans` | 同一 JSONL 的八个条目各扫描一次，三个区间保留重复用户文本各自的身份、同一 fork alias、图片、多个助手块、工具结果/参数及压缩摘要；交接记录不含工具输出、图片或思考块。热后缀保留 live 项，不允许 sibling 或 display ID 作游标。 |
| `TestMultiBackendPiBatchSpans`、`TestMultiBackendPiBoundedFileIntegrity` | 固定分支可读，兄弟分支改写不影响封段；改写祖先、CWD、非文本块、缺父、环和重复 ID 均拒绝，不返回改投盘尾的结果。 |
| `TestMultiBackendPiBoundedCompactionMetrics` | 两个固定上界前后的同一压缩记录，只有包含随后指标条目的区间显示原生压缩指标。 |
| `TestMultiBackendPiIdleEvidence`、`TestMultiBackendPiSealUsesLiveLeaf` | 模拟 Pi 子进程：无桥的完整状态、有效桥、后台活动、畸形证书、桥明确不可用分别处理；live 封段用 RPC 指定叶而非 JSONL 最后一行。 |
| `TestMultiBackendFakeNativeEvidence`、`TestMultiBackendSpanFallback` | 原生接收与助手落盘可分开控制；轮次结束不等于审批结束，未知写后不报告空闲。读取两个范围只增加目标 key 的一次读取；单段后端回退检测指纹，拒绝部分成功。 |

未验证跨段 actor 发布、客户端再连接、真实 Pi 或 Codex 模型调用。文件扫描会读完整 JSONL；批量能力不是磁盘全文常驻缓存、也不代替上层订阅预算、按版本失效和缺口展示。
