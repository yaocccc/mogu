# P0 · Web 原仓库基线

基线提交 `275d66936d6c9061dadbad20cabef32764d1cc14`。使用 `git archive HEAD` 导出到本机临时目录，在导出副本的 `web/` 依次执行下表命令，不包含未跟踪的任务书或其他并行修改。Node v22.19.0，npm 10.9.3，Linux，浏览器使用本机已有 Playwright Chromium revision 1248。

| 命令 | 退出码 | 证据 |
| --- | ---: | --- |
| `npm ci` | 0 | 按锁文件安装 165 个包，未借用工作树 `node_modules`。npm 提示两项 engine 警告（abbrev、nopt）及 5 项 moderate audit 告警，未执行自动修复。 |
| `npm test` | 0 | 43 个文件、355 项测试全部通过。 |
| `npm run typecheck` | 0 | 类型检查正常退出。 |
| `npm run build` | 0 | 生产构建完成，产物在临时副本内。 |
| `npm run e2e` | 1 | 45 项中 44 通过、1 失败、0 跳过。`web/e2e/themes.spec.mjs:93` 断言主题名称未裁切，实测一个条目 `cut:6`，其余为 0。不是 daemon 启动或 socket 错误。 |

隔离方式：`umask 077` 新建临时根；测试从 `env -i` 启动，HOME、TMPDIR、全部 XDG 目录、Mogu/Pi/Codex/Claude 状态和 GOPATH 指向沙箱，无用户凭据、代理或已有 daemon 连接变量。PATH 仅提供 Node/npm、Go 和系统工具，并用拒绝执行的占位命令遮蔽 pi/codex/claude。沿用 Go 构建与模块缓存，`GOPROXY=off`。浏览器不下载。E2E 使用导出版本自己的 `scripts/e2e.sh`、独立 `MOGU_E2E`、fake Pi 和 `--no-plan-usage`。

证据位置（本机临时目录，可能被系统回收）：`/tmp/mogu-web.G70QGS/` 下按命令命名的 `.log` 文件，截图位于 `e2e/shots/`。这是一轮未修改 HEAD 的原始结果，不判定裁切的根因，也不验证多后端功能。
