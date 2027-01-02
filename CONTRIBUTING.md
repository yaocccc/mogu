# 参与 Mogu 开发 / Contributing to Mogu

## 简体中文

[English](#english) · [文档](README.md#文档) · [测试指南](docs/testing.md)

安装发布版看[快速开始](README.md#安装与运行)。较大改动（如[路线图](README.md#路线图)项目）先开 [Issue](https://github.com/yaocccc/mogu/issues)，漏洞请[私下报告](SECURITY.md)。

<a id="构建与免账号体验"></a>

### 本地开发

环境：支持 pidfd 的 Linux、Go 1.26+（`go.mod`）、Bash、`make`、`git`、Python 3.9+（`python3`）。

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
```

| 命令 | 用途 |
| --- | --- |
| `make dev` | 临时目录中启动隔离服务和模拟 Pi，无需账号或 Node.js。发 `hello`，`/quit` 退出并清理。非交互时通过 `mogud doctor` 和 `mogu --check` 后退出 |
| `make build` | 另装 [Node.js 和 npm](docs/testing.md#web-测试与-e2e)，构建 `bin/mogu` 和内嵌 Web 的 `bin/mogud` |

也可直接从最新标签源码构建：在 Bash 中运行 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest`。使用仓库预构建的 Web，不下载 Release 附件。仅需终端可在 `go install` 后加 `-tags noweb`。将 `$GOBIN`（默认 `$(go env GOPATH)/bin`）加入 `PATH`，运行命令时去掉 `bin/`。

### 开发入口与验证

[系统拓扑](docs/architecture.md#系统拓扑) · [会话与投递](docs/architecture.md#会话模型与投递账本) · [后端接入](docs/backends.md) · [Web](web/README.md#开发与验证)

运行 `make test`（多笔提交用 `BASE=main`，仅预览加 `PLAN=1`）。改测试设施或发布前运行 `make verify`。只在隔离沙箱中使用假后端。[筛选用例、压测与复现](docs/testing.md)

### 架构与边界

客户端与服务隔离。后端和提供方专有逻辑只放 `internal/daemon/backend/`。[依赖边界](docs/architecture.md#模块与依赖边界)由 `internal/archtest/` 和 `web/tests/backend-boundary.test.ts` 检查。[1.0 前](docs/architecture.md#10-前演进策略)不迁移旧格式，不回退协议。

改公开协议时，**同一次提交**完成：

1. 不兼容时提升 `proto.Version`，握手拒绝版本不符。同版本忽略未知字段和事件。
2. 更新中英文[协议](docs/protocol.md)与[索引](docs/protocol.md#协议索引)。
3. 运行 `go generate ./internal/proto` 生成 `web/src/protocol/types.generated.ts`。按需更新 `web/src/protocol/types.ts` 的 RPC 和事件映射。

### 文档规范

- 仅根 `README.md` 和 `README.en.md` 分开维护。其他主题参照 [Web](web/README.md#简体中文)，同页先 `## 简体中文` 后 `## English`，节首互链。同步层级、参数、接口名。跨页链接到相同语言，不重复写步骤。
- 新页加入两份[首页导航](README.md#文档)。在 Git 仓库运行 `python3 tests/check-docs.py`（Python 3.9+、`luac`、`sh`、Bash），检查链接、示例、表格、双语结构及协议索引与 `internal/proto/*.go` 的一致性。

### 源码发布检查单

用户可见变更记入 [CHANGELOG.md](CHANGELOG.md) 的 **Unreleased**。手动打 `vMAJOR.MINOR.PATCH` 标签。`0.x` 破坏性变更升次版本，说明影响和备份步骤；`v2` 起遵循 Go `/v2` 模块路径。

1. **版本：** [Go](internal/version/version.go)、[Web](web/package.json)、[锁文件](web/package-lock.json)根包用去掉 `v` 的标签。递增 `web/android/app/build.gradle` 的 `versionCode`，为 **Unreleased** 标日期。运行 `make release-web`，打标签前提交 `web/prebuilt/` 全部增删改。
2. **验证：** 在干净的 Linux x86_64 发布副本运行 `make check-release-web`、`make verify`。安装 [Android 构建工具](web/README.md#构建-apk)，运行 `make release`。检查 `bin/mogud --version`、`bin/mogu --version` 和 APK 版本、签名及签名者连续性。[复现 CI](docs/testing.md#ci-与本地复现)
3. **上传：** 用对应标签创建 Release 草稿，将 `tag` 设为该标签。用 GitHub CLI 逐个上传以下原名附件，**不压缩、不加版本后缀**：

```sh
gh release upload "$tag" bin/mogud bin/mogu bin/mogu-android.apk bin/SHA256SUMS
```

4. **核对：** 不上传整个 `bin/`、独立 Web 包或密钥库。源码包保留 `web/prebuilt/`，排除构建产物、沙箱、状态、凭据、缓存、会话和个人后端目录。
5. **说明：** 写明 Pi、原生 Codex App Server、Antigravity CLI、Linux 和[已知限制](docs/configuration.md#已知限制)。区分模拟、离线握手及真实推理。核对中英文说明一致。
6. **安装：** 发布后验证[下载命令](README.md#安装与运行)和 [APK](web/README.md#android-版)，在附件目录用 `sha256sum -c SHA256SUMS` 校验。另用标签源码验证 `make build` 和[上述 `go install` 命令](#本地开发)。

## English

<a id="contributing-to-mogu"></a>
[简体中文](#简体中文) · [Documentation](README.en.md#documentation) · [Testing](docs/testing.md#english)

For releases see [quick start](README.en.md#install-and-run). Open an [issue](https://github.com/yaocccc/mogu/issues) before major changes such as [roadmap](README.en.md#roadmap) work. [Report vulnerabilities privately](SECURITY.md#reporting-a-vulnerability).

<a id="requirements"></a>
<a id="build-and-try-without-an-account"></a>

### Local development

Use Linux with pidfd support, Go 1.26+ (`go.mod`), Bash, `make`, `git`, and Python 3.9+ (`python3`).

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
```

| Command | Purpose |
| --- | --- |
| `make dev` | Temporary, isolated service and simulated Pi. No account or Node.js. Send `hello` and use `/quit` to clean up. Noninteractive runs exit after `mogud doctor` and `mogu --check` pass |
| `make build` | Also requires [Node.js and npm](docs/testing.md#web-tests-and-e2e). Builds `bin/mogu` and `bin/mogud` with embedded Web |

To build from the latest tagged source instead, run `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` in Bash. This uses the repository's prebuilt Web files, not release assets. For terminal-only use, add `-tags noweb` after `go install`. Add `$GOBIN` (default `$(go env GOPATH)/bin`) to `PATH` and omit `bin/` when running commands.

<a id="repository-layout"></a>
<a id="verification"></a>

### Where to edit and verify

[Topology](docs/architecture.md#system-topology) · [Sessions and delivery](docs/architecture.md#session-model-and-delivery-ledger) · [Backends](docs/backends.md#english) · [Web](web/README.md#develop)

Run `make test` (`BASE=main` across commits, `PLAN=1` for preview only). Run `make verify` for test infrastructure changes or releases. Use only fake backends in isolated sandboxes. [Filters, stress, and reproduction](docs/testing.md#english)

### Architecture and boundaries

Separate clients from the service. Backend and provider specifics belong only in `internal/daemon/backend/`. `internal/archtest/` and `web/tests/backend-boundary.test.ts` enforce [boundaries](docs/architecture.md#module-boundaries). [Before 1.0](docs/architecture.md#pre-10-evolution-policy), no old-format migrations or protocol fallback.

For public protocol changes, **in one commit**:

1. Bump `proto.Version` on incompatibility. Reject version mismatches at handshake; ignore unknown fields and events within a version.
2. Update both languages of the [protocol](docs/protocol.md#english) and [index](docs/protocol.md#protocol-index).
3. Run `go generate ./internal/proto` to regenerate `web/src/protocol/types.generated.ts`. Update RPC and event maps in `web/src/protocol/types.ts` as needed.

### Documentation

- Only root `README.md` and `README.en.md` are separate. Follow [Web](web/README.md#english): one file per topic, `## 简体中文` before `## English`, switches at the top of each. Match heading levels, options, and API names. Link within the same language instead of repeating steps.
- Add pages to both [indexes](README.en.md#documentation). Run `python3 tests/check-docs.py` in a Git checkout (Python 3.9+, `luac`, `sh`, Bash) to check links, examples, tables, bilingual structure, and protocol indexes against `internal/proto/*.go`.

### Source release checklist

Record user-visible changes under **Unreleased** in [CHANGELOG.md](CHANGELOG.md#english). Tag `vMAJOR.MINOR.PATCH` manually. Breaking changes in `0.x` need a minor bump, impact, and backup steps. From `v2` use Go's `/v2` module path.

1. **Version:** Use the tag without `v` for [Go](internal/version/version.go), [Web](web/package.json), and the [lockfile](web/package-lock.json) root. Increment `versionCode` in `web/android/app/build.gradle`. Date **Unreleased**. Run `make release-web` and commit all `web/prebuilt/` changes before tagging.
2. **Verify:** Run `make check-release-web` and `make verify` in a clean Linux x86_64 release checkout. Install the [Android toolchain](web/README.md#build-the-apk) and run `make release`. Check `bin/mogud --version`, `bin/mogu --version`, APK version, signature, and signer continuity. [Reproduce CI](docs/testing.md#ci-and-local-reproduction)
3. **Upload:** Create a draft release and set `tag` to the Git tag. Use GitHub CLI to upload the following assets individually, **without compression or version suffixes**:

```sh
gh release upload "$tag" bin/mogud bin/mogu bin/mogu-android.apk bin/SHA256SUMS
```

4. **Check:** Don't upload all of `bin/`, a separate Web archive, or the keystore. Source archives keep `web/prebuilt/` but exclude build output, sandboxes, state, credentials, caches, sessions, and personal backend directories.
5. **Notes:** Cover Pi, native Codex App Server, Antigravity CLI, Linux, and [known limitations](docs/configuration.md#known-limitations). Distinguish simulation, offline handshakes, and real inference. Check both languages.
6. **Install:** After publication verify the [download commands](README.en.md#install-and-run) and [APK](web/README.md#android-apk). Run `sha256sum -c SHA256SUMS` beside all downloaded assets. Also verify `make build` on the tag and the [`go install` command above](#local-development).
