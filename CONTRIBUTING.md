# 参与 Mogu 开发 / Contributing to Mogu

## 简体中文

[English](#english) · [文档](README.md#文档) · [测试指南](docs/testing.md)

欢迎提交 [Issue 和 PR](https://github.com/yaocccc/mogu)。涉及[路线图](README.md#路线图)等较大改动时，请先开 Issue 对齐方案；安全漏洞请按[安全政策](SECURITY.md)私下报告。

### 构建与免账号体验

在支持 pidfd 的 Linux 上准备 Go 1.26+（见 `go.mod`）、Bash、`make`、`git` 和 Python 3.9+（`python3`）。在仓库根目录免账号试跑，无需模型凭据或 Node.js：

```sh
make dev
```

它会在临时目录启动隔离的后台服务和模拟 Pi。发送 `hello` 后输入 `/quit` 退出并自动清理；非交互环境会在 `mogud doctor` 与 `mogu --check` 通过后直接退出。

如需生成 `bin/mogu` 和内嵌 Web 的 `bin/mogud`，另装 [Node.js 和 npm](docs/testing.md#web-测试与-e2e)，再运行 `make build`。

### 开发入口与验证

- **定位代码：** [系统拓扑](docs/architecture.md#系统拓扑) · [会话与投递](docs/architecture.md#会话模型与投递账本) · [后端接入](docs/backends.md) · [Web 开发](web/README.md#开发与验证)
- **本地验证：** 在仓库根目录运行 `make test`（多笔提交用 `BASE=main`，加 `PLAN=1` 预览计划）；改动测试设施或发布前运行 `make verify`。所有测试都在隔离沙箱中运行假后端，用例筛选、压测、Web E2E、PTY 脚本与 CI 复现见[测试指南](docs/testing.md)。

### 架构与边界

客户端与后台服务隔离。后端和提供方专有逻辑只放在 `internal/daemon/backend/`。`internal/archtest/` 和 `web/tests/backend-boundary.test.ts` 检查[模块与依赖边界](docs/architecture.md#模块与依赖边界)。[1.0 前](docs/architecture.md#10-前演进策略)不做旧格式迁移或协议回退。

改动公开协议时，必须在同一次提交中完成同步：

- 不兼容改动提升 `proto.Version`（握手拒绝版本不符）；同版本内忽略未知字段和事件。
- 同步更新[协议说明](docs/protocol.md)和[协议索引](docs/protocol.md#协议索引)的中英文两部分。
- 在仓库根目录运行 `go generate ./internal/proto` 重新生成 `web/src/protocol/types.generated.ts`，并按需更新 `web/src/protocol/types.ts` 的 RPC 与事件映射。

### 文档规范

仅根目录的 `README.md`（中文默认）和 `README.en.md`（英文）分开维护。其他主题各用一个 Markdown 文件，跨页引用用链接，不重复写步骤。

按 [Web 文档](web/README.md#简体中文)的格式，先写 `## 简体中文`，再写 `## English`。两节开头放互跳链接，跨页链接指向同一语言的章节。同步更新两种语言的标题层级、参数和接口名。

新增文档请更新两份首页的[文档导航](README.md#文档)。在 Git 仓库运行 `python3 tests/check-docs.py`（需 Python 3.9+、`luac`、`sh` 和 Bash），检查链接、锚点、示例语法、表格列数和双语结构，并对照 `internal/proto/*.go` 检查两份协议索引。

### 源码发布检查单

用户可见改动记在 [CHANGELOG.md](CHANGELOG.md) 的 **Unreleased** 下，手动打语义化标签（`vMAJOR.MINOR.PATCH`）。`0.x` 破坏性变更提升次版本号并写明影响与备份步骤；`v2` 起遵循 Go `/v2` 模块路径规则。打标签或打包前逐项核对：

1. 在发布提交中将 [internal/version/version.go](internal/version/version.go)、[web/package.json](web/package.json) 与 [web/package-lock.json](web/package-lock.json) 根包版本改为去掉 `v` 的标签，并将 `CHANGELOG.md` 的 **Unreleased** 移入带日期条目。更新版本后运行 `make release-web`，将 `web/prebuilt/` 的新增、修改和删除一并提交，再打标签。`go install` 读取标签源码，不下载 GitHub Release 附件。
2. 在该提交的干净副本中通过 `make check-release-web` 和 `make verify`（见 [CI 与本地复现](docs/testing.md#ci-与本地复现)），并核对 `bin/mogud --version` 与 `bin/mogu --version`（`proto.Version` 仅在协议不兼容时变更）。
3. 发布说明写明支持的后端（Pi、原生 Codex App Server、Antigravity CLI）、测试平台（Linux）与[已知限制](docs/configuration.md#已知限制)，并区分模拟测试、离线握手与真实推理的验证范围。
4. 用 `make build` 构建 Release，二进制包只含 `bin/mogu` 和已内嵌 Web 的 `bin/mogud`。不要打包 `bin/ptyshot`，也不要生成或上传单独的 Web `dist.zip`。源码包保留 `web/prebuilt/`，排除 `bin/`、沙箱、状态目录、凭据、缓存、会话文件及个人后端目录。
5. 若另发试验性 Android 包，递增 `web/android/app/build.gradle` 的 `versionCode`，运行 `make apk`，核对版本、签名有效性与签名者一致性后单独上传，切勿发布密钥库。
6. 确认 `git clone https://github.com/yaocccc/mogu.git` + `make build` 与 `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` 在标签源码上可用；实际发布二进制前不写下载地址，并核对中英文文档一致。

## English

<a id="contributing-to-mogu"></a>
[简体中文](#简体中文) · [Documentation](README.en.md#documentation) · [Testing](docs/testing.md#english)

We welcome [issues and pull requests](https://github.com/yaocccc/mogu). For larger changes, especially [roadmap](README.en.md#roadmap) work, open an issue to align first. Report vulnerabilities privately under the [security policy](SECURITY.md#reporting-a-vulnerability).

<a id="requirements"></a>

### Build and try without an account

On Linux with pidfd support, install Go 1.26+ (see `go.mod`), Bash, `make`, `git`, and Python 3.9+ (`python3`). Try Mogu from the repository root with no model account or Node.js:

```sh
make dev
```

This starts an isolated service and simulated Pi in a temporary directory. Send `hello`, then exit with `/quit` to clean up automatically. Without a terminal, the demo exits after `mogud doctor` and `mogu --check` pass.

To build `bin/mogu` and `bin/mogud` with embedded Web, also install [Node.js and npm](docs/testing.md#web-tests-and-e2e), then run `make build`.

<a id="repository-layout"></a>
<a id="verification"></a>

### Where to edit and verify

- **Locate code:** [System topology](docs/architecture.md#system-topology) · [Sessions and delivery](docs/architecture.md#session-model-and-delivery-ledger) · [Backend integration](docs/backends.md#english) · [Web development](web/README.md#develop)
- **Verify locally:** Run `make test` from the repository root (`BASE=main` across branch commits, `PLAN=1` to preview), or `make verify` for test-infra changes and releases. All tests run fake backends in isolated sandboxes; see the [testing guide](docs/testing.md#english) for case filters, stress runs, Web E2E, PTY scripts, and CI reproduction.

### Architecture and boundaries

Keep clients separate from the daemon. Put backend- and provider-specific logic only in `internal/daemon/backend/`. `internal/archtest/` and `web/tests/backend-boundary.test.ts` enforce [module boundaries](docs/architecture.md#module-boundaries). [Before 1.0](docs/architecture.md#pre-10-evolution-policy), don't add old-format migrations or protocol fallback.

When changing the public protocol, synchronize everything in the same commit:

- Bump `proto.Version` for incompatible changes (rejecting mismatches at handshake); ignore unknown fields and events within a version.
- Update both languages of the [protocol guide](docs/protocol.md#english) and its [index](docs/protocol.md#protocol-index).
- Run `go generate ./internal/proto` at the repository root to regenerate `web/src/protocol/types.generated.ts`, and update RPC/event maps in `web/src/protocol/types.ts` as needed.

### Documentation

Only the root README has separate files: `README.md` (Chinese by default) and `README.en.md` (English). For every other topic, keep both languages in one Markdown file and link to it instead of duplicating instructions.

Follow the [Web guide](web/README.md#english): `## 简体中文` first, then `## English`. Open each section with a link to the other. Cross-page links should land in the same language. Keep heading levels, flags, and API names in sync.

Add new pages to the [index](README.en.md#documentation) in both READMEs. Run `python3 tests/check-docs.py` in a Git checkout (Python 3.9+, `luac`, `sh`, and Bash). It checks links, anchors, example syntax, table widths, and bilingual structure, and compares both protocol indexes against `internal/proto/*.go`.

### Source release checklist

Record user-visible changes under **Unreleased** in [CHANGELOG.md](CHANGELOG.md#english) and tag releases manually with SemVer (`vMAJOR.MINOR.PATCH`). During `0.x`, bump the minor version for breaking changes and document impact and backup steps; from `v2` onward, follow Go `/v2` module path rules. Before tagging or publishing a source archive:

1. In the release commit, set [internal/version/version.go](internal/version/version.go), [web/package.json](web/package.json), and the root version in [web/package-lock.json](web/package-lock.json) to the tag without `v`, and move **Unreleased** into a dated section in `CHANGELOG.md`. After updating the version, run `make release-web` and commit all changes under `web/prebuilt/`, including deletions, before tagging. `go install` reads tagged source, not GitHub Release attachments.
2. Run `make check-release-web` and `make verify` in a clean checkout of that commit (see [CI and local reproduction](docs/testing.md#ci-and-local-reproduction)), and check `bin/mogud --version` and `bin/mogu --version` (`proto.Version` changes only on incompatible protocol changes).
3. In release notes, list supported backends (Pi, native Codex App Server, Antigravity CLI), tested platform (Linux), and [known limitations](docs/configuration.md#known-limitations), separating simulated tests, offline handshakes, and any real inference checks.
4. Build the release with `make build`. Ship only `bin/mogu` and `bin/mogud` with Web embedded in the latter. Do not package `bin/ptyshot` or create or upload a separate Web `dist.zip`. Keep `web/prebuilt/` in source archives and exclude `bin/`, sandboxes, state directories, credentials, caches, session files, and personal backend directories.
5. For an experimental Android release, increment `versionCode` in `web/android/app/build.gradle`, run `make apk`, and verify version, signature validity, and signer continuity before attaching it separately; never publish the keystore.
6. Confirm `git clone https://github.com/yaocccc/mogu.git` + `make build` and `go install github.com/yaocccc/mogu/cmd/{mogu,mogud}@latest` work on the tagged source, omit unshipped binary download links, and confirm Chinese and English docs match.
