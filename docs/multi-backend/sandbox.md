# E2E 沙箱启停验证

- `bash tests/e2e-env-test.sh`（需先构建 `bin/mogud`）：通过。空参数与文档中的 `--no-plan-usage` 均可启动；agent 目录、监听地址、替换 Pi、透传参数均在创建进程前拒绝。模拟 preflight 不可用时没有子 PID 或发现记录。沙箱同目录的另一子进程未收到信号；对真测试 daemon 提供错误父 PID 也被拒绝。两次正常启停成功。
- `cd web && bash scripts/e2e.sh e2e/journey.spec.mjs`：1/1 通过，包含真实浏览器断线、重启及重连。截图在 `/tmp/mogu-e2e.24VJfA/shots`。结束后该沙箱没有 `state/daemon.json`。spec 相对路径以 `web` 为工作目录。
- `bash -n tests/e2e-env.sh`、`bash -n web/scripts/e2e.sh`、`node --check web/e2e/journey.spec.mjs`：通过。

每次使用独立临时 HOME、状态目录、运行目录和沙箱专属 mogud 可执行文件，Pi 固定为仓库 fake。清理使用本次启动记录的 PID，不从发现文件提取 PID；先打开 pidfd，再核对 `/proc` 中的可执行文件和 cwd 的设备/inode，直接子进程还核对 PPid，然后才通过同一 pidfd 发 TERM 并等待退出。要求 Linux procfs 和 Python pidfd 支持；缺失时拒绝启动，不降级到 `kill(pid)`。这不是防御同 UID 恶意程序的隔离机制。未运行真实模型或全仓回归。
