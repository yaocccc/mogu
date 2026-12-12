# P7：Codex 测试夹具的配置发布与通知错误

原分页测试失败时没有捕获触发帧，不能唯一归因。已确认的窗口是：父进程写出 `initialized` 就能返回，此时子进程可能仍在读取 `fixture.json`；原地截断并写回会让读者看到半份 JSON。旧夹具在处理通知抛错时会输出 `id:null`，这不是有效关联回执。

`rpc/client_test.go` 的 `peer.config` 和 `driver_test.go` 的 `rig.config` 均改为在各自私有目录写完、关闭 0600 临时文件后 rename。每个 rig/peer 独占目录且只有一个配置写者。Python 测试对端只向有 ID 的请求返回拒绝。生产解析器、派发和 unknown 语义没有修改。

- `TestFixtureConfigReaderKeepsPublishedVersion` 在读者打开第一版之后精确插入一次发布，验证旧描述符仍读取完整旧版。原地覆盖不能通过。
- `TestFixtureNotificationFailureIsSilent` 强制配置解析失败，同一 stdio 先发通知，再发 ID 7 的请求；输出必须恰为该请求的一份拒绝，不允许额外错误帧。
- `go test -race -count=50 ./internal/daemon/backend/codex/rpc` 退出 0（最终代码 46.107s），包含原有非法帧及丢回执不重发用例。`go test -race -count=1 ./internal/daemon/backend/codex/...` 三包通过；`bash tests/multi-backend-e2e.sh` 退出 0，两方向各一轮导入加 17 次派发，重开均恢复 18 轮且 writer 计数不变。后两项运行后仅新增旧描述符测试；无行为改动。E2E 日志 `/tmp/mogu-e2e.51VYcN/journey.log`。各测试 shell 均加载 `tests/e2e-env.sh` 并核对 HOME/CODEX_HOME；未调用真实模型。

后续已修复另外四个动态写者：`internal/daemon/models_preview_test.go:writeJSON`、`cmd/mogud/testdata/native-wire.go:save`、`tests/multi-backend/cross-client.test.mjs` 和 `web/e2e/multi-backend.spec.mjs`。发布 `fixture.json` 时均在目标目录独占创建 0600 临时文件，写完并成功关闭后才 rename。已打开的读者继续读旧 inode，新打开的读者看到完整版本。其他文件（包括测试证据、Pi 历史和设置）保持原写法。这里保证并发读者看不到半份配置，不承诺掉电持久性。

复验：隔离并核对 HOME/CODEX_HOME 后，`go test -race -count=1 ./internal/daemon`、`bash cmd/mogud/testdata/native-wire.sh`、`bash tests/multi-backend-e2e.sh`、`(cd web && bash scripts/e2e.sh e2e/multi-backend.spec.mjs)` 均退出 0，浏览器专项 4/4 通过。日志在 `/tmp/mogu-e2e.5voWJF/{go,wire,root,web}.log`。
