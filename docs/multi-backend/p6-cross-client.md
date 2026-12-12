# P6 · 同一会话的 PTY / Chromium 双向联动

**结果：双向联动测试通过。** 使用同一沙箱里从当前工作树构建的 `mogud`、`mogu` 和 Web 生产 bundle。终端输入来自 102×38 PTY，浏览器通过真实配对页面接入；选择模型、发送、批准、取消和中止均操作客户端 UI，没有代发这些动作的测试 WebSocket。原生侧是 Pi 和 Codex App Server 的独立 stdio 夹具，不是实际模型服务。

从仓库根目录运行 `bash tests/multi-backend/cross-client.sh`。需要现有 Go 模块缓存、`web/node_modules`、Python 3 和本地 Chromium（可用 `MOGU_CHROMIUM` 指定），不下载浏览器。脚本先加载 `tests/e2e-env.sh` 并核对临时 HOME/CODEX_HOME，再创建私有配置和启动 loopback daemon；只停止本次沙箱子进程。测试不混入普通 Pi-only 浏览器矩阵。

| 动作 | 可观察的证据 |
|---|---|
| Web 在 Pi 创建 `cross-seed`；TUI 从侧栏打开它，然后在原模型菜单选择 Codex | Web 模型控件随即显示 `codex-fixture`；原生计数仍为 Pi=1、Codex=0。Web 输入 `cross-browser` 才发生第一次 `turn/start`，提交使用选择版本 2。 |
| 原生扣住 ACK，在 Web 提交期间向两端展示同一 `fixture action` 命令 | 浏览器对话框和 PTY 同时显示动作；在 TUI 按 `y` 后原生侧恰有一次批准，Web 收到输入项，TUI 显示 `fixture answer`。 |
| Web 选择 Pi，TUI 输入 `cross-terminal` | 浏览器可见第三条用户消息；同一 logicalId 下 TUI 提交的目标为 Web 所选路由，版本等于此次 CAS 的预期版本 + 1，即 3。两端依次显示 `cross-seed → cross-browser → cross-terminal`，分段来源为 `pi → cx → pi`。版本来自浏览器出站帧与只读索引对照，不是 UI 上的数字标签。 |
| 再选 Codex，留一轮活动，Web 排 `Next` 后改选 Pi | 两端仍显示 `Queued · cx · codex-fixture`。从 Web 取消排队并中止活动轮，TUI 排队提示消失；同一索引中队列项保留版本 4、状态 `cancelled`。 |
| 浏览器重载，终端断开并以新客户端重新连接 | 浏览器按 logicalId 打开，无新 `session.submit`；两端均恢复 `cross-terminal`。独立原生日志在断开前后均为 Codex `turn/start` 2 次、Pi `settings_at_prompt` 2 次、命令批准 1 次。 |

最终运行目录：`/tmp/mogu-e2e.dbOush/`，logicalId `7H7PO7W5NIP5PKRTCY4IRMW2AU`。原样证据（仅沙箱保留，不上传配对配置）：

- `shots/{02-approval,03-reverse,04-queue,05-reopen}.png`：真实浏览器截图。
- `{01-shared,02-approval,03-reverse,04-queue,05-reopen}.pty.txt`：同一场景对应的终端屏幕记录。
- `codex/fixture-counts.jsonl`、`wire.jsonl`：独立子进程日志；`evidence.json` 仅包含逻辑 ID、提交路由/版本/状态以及原生计数。

完整行为用例在三个全新沙箱连续通过（`k6l6wB`、`jtW249`、`U7Bd6E`），最后调整测试浏览器启动失败时的清理后又通过一次。`go vet ./tests/multi-backend/terminal` 通过。搭建时遇到的失败是测试侧控制套接字名称不符、向本地 TUI 继承了 Web 宿主环境变量，以及未处理初次项目设置弹窗；已修正测试，不改生产代码。

**界限与另一个显示问题：** 分段来源通过，不应由此推断每条助手消息标出的模型一定正确。`03-reverse.pty.txt` 中，`Source · cx` 段的 `fixture answer` 上方渲染的是 `◈ fixture-model`（Pi 的模型标签），而该轮冻结的目标是 `cx · codex-fixture`。建议核查助手项缺模型元数据时，TUI 是否使用了当前会话的模型作回退；无法证明时只显示已知来源。这个范围外的显示问题没有在本测试任务中修复。此次连接重建没有重启 daemon 或注入崩溃，亦不替代 P7 全矩阵。
