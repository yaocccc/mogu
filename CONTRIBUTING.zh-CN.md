# 参与 Mogu 开发

[文档](README.md#文档) · [测试指南](docs/testing.zh-CN.md) · [English](CONTRIBUTING.md)

欢迎提交 [Issue 和 PR](https://github.com/yaocccc/mogu)。涉及[路线图](README.md#路线图)等较大改动时，请先开 Issue 对齐方案；安全漏洞请按[安全政策](SECURITY.md)私下报告。

## 构建与免账号体验

在支持 pidfd 的 Linux 上准备 Go 1.26+（见 `go.mod`）、Bash、`make`、`git` 和 Python 3.9+（`python3`）。在仓库根目录免账号试跑，无需模型凭据或 Node.js：

```sh
make dev
```

它会在临时目录启动隔离的后台服务和模拟 Pi。发送 `hello` 后输入 `/quit` 退出并自动清理；非交互环境会在 `mogud doctor` 与 `mogu --check` 通过后直接退出。

如需生成 `bin/mogu` 和内嵌 Web 的 `bin/mogud`，另装 [Node.js 和 npm](docs/testing.zh-CN.md#web-测试与-e2e)，再运行 `make build`。

## 开发入口与验证

- **定位代码：** 按改动类型查阅 [AGENTS.md](AGENTS.md) 的代码入口表，详见[架构设计](docs/architecture.zh-CN.md)、[后端接入指南](docs/backends.zh-CN.md)与 [Web 开发](web/README.md#开发与验证)。
- **本地验证：** 在仓库根目录运行 `make test`（多笔提交用 `BASE=main`，加 `PLAN=1` 预览计划）；改动测试设施或发布前运行 `make verify`。所有测试都在隔离沙箱中运行假后端，用例筛选、压测、Web E2E、PTY 脚本与 CI 复现见[测试指南](docs/testing.zh-CN.md)。

## 架构与边界

分层与边界由 `internal/archtest/` 和 `web/tests/backend-boundary.test.ts` 强制守护，完整规则见 [AGENTS.md](AGENTS.md) 与[架构设计](docs/architecture.zh-CN.md)（纯客户端与后台服务隔离、后端与提供方逻辑仅放 `internal/daemon/backend/`、SQLite/Lua/MCP 依赖隔离，以及 1.0 前不做旧格式迁移或协议回退）。

改动公开协议时，必须在同一次提交中完成同步：

- 不兼容改动提升 `proto.Version`（握手拒绝版本不符）；同版本内忽略未知字段和事件。
- 同步更新 [docs/protocol.zh-CN.md](docs/protocol.zh-CN.md) 与 [docs/protocol.md](docs/protocol.md)（含协议索引）。
- 在仓库根目录运行 `go generate ./internal/proto` 重新生成 `web/src/protocol/types.generated.ts`，并按需更新 `web/src/protocol/types.ts` 的 RPC 与事件映射。

## 文档规范

每个主题只保留单一权威文档，其余位置通过链接引用，改动同步更新双语版本：

- `README.md`（中文默认）与 `README.en.md`（英文）
- `CONTRIBUTING.zh-CN.md` 与 `CONTRIBUTING.md`、`docs/*.zh-CN.md` 与 `docs/*.md`
- `web/README.md`（同页双语，中文在前）

新增文档须补充到[文档导航](README.md#文档)与英文首页。提交前在 Git 仓库运行 `python3 tests/check-docs.py`（需 Python 3.9+、`luac`、`sh`、Bash），校验仓内链接、锚点、示例语法、表格列宽、双语镜像，以及相对 `internal/proto/*.go` 的协议索引完整性。

## 源码发布检查单

用户可见改动记在 [CHANGELOG.md](CHANGELOG.md) 的 **Unreleased** 下，手动打语义化标签（`vMAJOR.MINOR.PATCH`）。`0.x` 破坏性变更提升次版本号并写明影响与备份步骤；`v2` 起遵循 Go `/v2` 模块路径规则。打标签或打包前逐项核对：

1. 在发布提交中将 [internal/version/version.go](internal/version/version.go)、[web/package.json](web/package.json) 与 [web/package-lock.json](web/package-lock.json) 根包版本改为去掉 `v` 的标签，并将 `CHANGELOG.md` 的 **Unreleased** 移入带日期条目。
2. 在该提交的干净副本中通过 `make verify`（见 [CI 与本地复现](docs/testing.zh-CN.md#ci-与本地复现)），并核对 `bin/mogud --version` 与 `bin/mogu --version`（`proto.Version` 仅在协议不兼容时变更）。
3. 发布说明写明支持的后端（Pi、原生 Codex App Server、Antigravity CLI）、测试平台（Linux）与[已知限制](docs/configuration.zh-CN.md#已知限制)，并区分模拟测试、离线握手与真实推理的验证范围。
4. 命令行二进制包只含 `bin/mogu` 和 `bin/mogud`（不含开发工具 `bin/ptyshot`）；源码包排除 `bin/`、沙箱、状态目录、凭据、缓存、会话文件及个人后端目录。
5. 若另发试验性 Android 包，递增 `web/android/app/build.gradle` 的 `versionCode`，运行 `make apk`，核对版本、签名有效性与签名者一致性后单独上传，切勿发布密钥库。
6. 确认 `git clone https://github.com/yaocccc/mogu.git` + `make build` 与 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` 在标签源码上可用；实际发布二进制前不写下载地址，并核对中英文文档一致。
