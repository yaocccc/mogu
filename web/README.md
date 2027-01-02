# Mogu Web

## 简体中文

[English](#english) · [文档](../README.md#文档) · [Android](#android-版) · [会话](#会话与交互) · [开发](#开发与验证)

### 启动与配对

- **同一台电脑：** [启动 `mogud`](../README.md#安装与运行)，打开它打印的 Web 地址。[演示](../README.md#demo)
- **手机或其他电脑：** 在主机配置[可达地址或 SSH 隧道](../docs/configuration.md#配对与远程访问)，再[配对](#配对浏览器)。手机的 `127.0.0.1` 不是电脑。
- **独立网页：** [开发服务或自托管 `dist/`](#开发与验证) 在本机也要配对。

> 内嵌 Web 默认对回环免配对，其他本机用户和端口转发者也能以服务账号操作。共享机器请设 `"localWebAutoConnect": false` 并重启。[私网 `trust@`](../docs/configuration.md#私网直连) 同样授权所有可达者。

#### 配对浏览器

1. 主机运行 `bin/mogud --pair`。内嵌 Web 可用手机相机扫码打开。
2. 手动配对或独立网页：点「添加 daemon」，扫码、粘贴链接或填地址、43 位 PIN 和设备名。
3. **核对目标地址及两端的 6 位校验码**，一致才在主机按 `y`。网页「移除」只忘记本机记录。丢失设备请在主机运行 `bin/mogud pair revoke ID`。

| 问题 | 处理 |
| --- | --- |
| 不能扫码 | 页内扫码需 HTTPS 或回环、相机权限和 `BarcodeDetector`。本机解码，读码或关闭即停。也可用系统相机或粘贴链接 |
| 选择协议 | [Noise](../docs/protocol.md#传输加密) 不保护 HTTP 页面。不可信网络用 HTTPS + `wss://`。HTTPS 仅允许回环走 `ws://`；HTTP 仅限可信局域网或[本机隧道](../docs/configuration.md#ssh-隧道) |
| 换地址或连接失败 | 凭据按地址存 `localStorage`，受阻时警告并退至本标签 `sessionStorage`。换地址重配；连接失败不删凭据。`4401` 只提示被拒，`/healthz` 只查可达性 |

连接前清除配对参数与片段，不发送主 token。CSP 禁内联脚本、远程图片和字体。

<a id="构建-android-apk"></a>

#### Android 版

从 [Releases](https://github.com/yaocccc/mogu/releases/latest) 单独下载 APK。试验版只含 Web 客户端，需 Android 8+ 和新版 Android System WebView。附件名为 `mogu-android.apk` 时可直接下载：

```sh
curl -fLO https://github.com/yaocccc/mogu/releases/latest/download/mogu-android.apk
```

- **连接：** 按[配对步骤](#配对浏览器)离线扫码（需相机权限）、粘贴链接或输入地址与 PIN。凭据按服务留在本机。`ws://` 只支持回环和私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`），仍经 Noise 加密。
- **使用：** 可离线启动，适配全面屏和软键盘。返回键先关浮层和抽屉，再最小化，不中止任务。回前台检查连接，无后台保活或推送。
- **更新：**「设置 → 连接 → 检查 Web 更新」，核对已配对的主机和版本，再点「下载并重载」。**新代码可访问所有已存配对，只从自己控制的主机下载。** 通过已有加密连接手动更新；旧版或无 Web 的服务不支持。
- **恢复：** 首次启动失败会回到内置版。连接设置或断线页也可「恢复内置 Web」，保留配对。首次启用更新功能或变更原生能力需换 APK。

### 会话与交互

手机左右滑动开合侧栏，轻触顶栏标题开菜单，长按列表项看操作。桌面用右键或 `Shift+F10`。宽屏拖分隔线或聚焦后按 `←`/`→` 调宽，双击或 `Enter` 重置。

| 任务 | Web 入口 |
| --- | --- |
| 切主机 | 左上角、顶栏「切换服务…」或 `/daemon [name]`。刷新重连上次有效服务。[启动时关注](../docs/configuration.md#启动时关注)默认关，需持久配对，与终端独立 |
| 发图 | 粘贴、拖放或附加 PNG/JPEG/GIF/WebP，合计 ≤ 8 MiB，仅存内存 |
| 读历史 | 上翻或点「加载更早的消息」，「最新」回底部，失败点「重新同步」。截断内容和 [Worker](../docs/tool-views.md#worker-与内置模板) 卡片点开看详情，`Esc` 或返回退出 |
| 交接、子任务 | 顶栏菜单「交接到其他后端…」；父会话「摘要 → 子任务」按首次派发排序 |
| 恢复归档 | `/resume` →「已归档」点击恢复并打开，**⋯** 仅恢复 |
| 设置 | `/setting` 的「外观」只改本浏览器，「连接」显示工作区。[共享设置](../docs/configuration.md#改哪里何时生效)和 `/reload` 作用于**当前对话主机** |

**「清空」会永久删除所有项目符合条件的归档项，包括筛选之外的会话。** 删父会话也删直属子会话和列出的独占工作树。父工作树默认保留；被删工作树的未提交改动和未跟踪文件会丢失。[核对范围](../docs/guide.md#归档和删除)

- **后台任务：** 自动订阅最多 8 个，其余点开前只显示摘要。空闲 5 分钟或名额紧张时释放订阅，不停任务。冷读不启动写者，重启按 `logicalId` 退避重连。
- **Git 行数：** 合计已暂存和未暂存的文本差异。在线且页面可见时，运行中或有改动每 5 秒刷新。任务结束立即刷新，2 秒缓存过期后再查；切回或聚焦也刷新。

#### 预览助手回复中的文件

当前会话已订阅、就绪且非只读时，助手回复的 Markdown 链接、图片、行内代码和简单路径旁有预览按钮。用户消息、思考、工具输出、代码块和外链除外。

点击才调用 `fs.preview`。已认证订阅者可读**任意目录**中服务账号可读的文件，支持绝对路径、相对工作目录路径、`../` 和隐藏目录；不支持符号链接或多硬链接。[预览限制](../docs/protocol.md#助手回复中的文件预览)：

- PNG/JPEG/GIF/WebP ≤ 8 MiB。
- SVG 和 HTML（`.htm`/`.html`）≤ 1 MiB。SVG 仅作图片。HTML 净化后在静态沙箱显示，无脚本、网络或相邻文件访问，样式与图片须内联。

#### 与终端客户端的差异

- **命令：** 见[使用指南](../docs/guide.md#斜杠命令)。Web 另有 `/daemon [name]`、`/setting delegates`，无 `/worktree`、`/summary`、`/quit`。浏览器占用的 `Ctrl` 快捷键改用按钮或 `/help` 查命令。
- **输入：** `Enter` 默认电脑发送、触屏手机（含横屏）换行。「设置 → 外观 → 回车行为」可改，不影响发送按钮。`Shift+Enter`/`Ctrl+J` 换行，输入法组字不提交。空框 `↑`/`↓` 回看已发消息。
- **中止：** `Esc` 优先关浮层、补全、抽屉或详情，再在输入框中中止。送达不明先[查回执和历史](../docs/configuration.md#故障恢复)，[恢复草稿](../docs/guide.md#发送消息)会覆盖原标签新输入。
- **设置：** 点分组或 `Tab` / `Shift+Tab` 切组，`Enter` 进入面板，`Tab` 切字段。子会话名称中 `Enter` 转到描述，描述中换行。「保存」才写入。点当前组、返回或 `Esc` 回列表，丢弃修改前会确认。
- **复制与跳转：** 浏览器原生选区、剪贴板和滚动条；外链开新标签，文件[页内预览](#预览助手回复中的文件)。无 OSC 52 或 `$EDITOR`。

### 开发与验证

Vue 3 + Tailwind CSS v4 + TypeScript + Vite。仅经[公开协议](../docs/protocol.md)连接，不直接读主机文件或启动后端。准备 [Node.js 和 npm](../docs/testing.md#web-测试与-e2e)，在 `web/` 运行：

```sh
npm ci
npm run dev                  # 127.0.0.1:5174，需配对
npm run build                # 类型检查与构建；npm run preview 预览
npm test                     # Vitest；npm run typecheck 只查类型
MOGU_E2E_SHOTS=0 npm run e2e # 可加 -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes # 双后端路由；MOGU_E2E_JOBS=1 串行
```

- 静态部署只托管 `dist/`，可与服务分机或分端口，升级同步重建。`go install`（含 `@main`）用已提交的 `web/prebuilt/`，`make mogud` 嵌入本地 `dist/`。根目录用 `make web && go test -tags web ./web` 验证。
- 内嵌哈希 JS/CSS 只存 `.gz`，支持 gzip 时直发，否则首次按需解压复用。哈希资源 `immutable` 一年，首页 `no-cache`，设 `X-Frame-Options: DENY` 和 `X-Content-Type-Options: nosniff`。独立版保留原文件。
- 根目录 `make test` 或用隔离假后端跑 [E2E](scripts/e2e.sh) 和[分片](scripts/e2e-schedule.sh)。功能目录独立，输出先净化。协议改动按[贡献指南](../CONTRIBUTING.md#架构与边界)生成类型并更新[映射](src/protocol/types.ts)。

#### 构建 APK

另需 JDK 21（`JAVA_HOME`）、Android SDK（`ANDROID_HOME`，Platform 35、Build Tools 35.0.0）。在仓库根目录：

```sh
make apk
adb install -r bin/mogu-android.apk
```

Vite 写入 `web/android/app/src/main/assets/public/`，不改 `web/dist/`。Gradle 直接打包 Capacitor，无需 `cap sync`。禁用备份（`allowBackup="false"`）、应用和 WebView 调试。本机调试密钥签名，仅限个人侧载，升级保留密钥。

#### 设计令牌

用 [`theme.css`](src/styles/theme.css) 的语义类，不硬编码颜色或按主题 ID 分支。[`palettes.ts`](src/styles/palettes.ts) 定义色板；`data-theme` 存偏好，`data-palette` 决定实际配色与控件样式（含跟随系统和预览）。

| 用途 | 示例 |
| --- | --- |
| 背景与文字 | `bg-bg`、`bg-panel`、`bg-surface`、`bg-elevated`、`border-line`、`text-fg`、`text-muted` |
| 链接、主按钮、选中行 | `text-accent`、`bg-accent` + `text-on-accent`、`bg-selected` + `text-selected-fg` |
| 消息、代码、状态 | `bg-user`、`bg-code` + `font-mono`、`text-danger`、`text-warning`、`text-success`、`text-task-check` |
| 控件 | `rounded-button`、`rounded-control`、`rounded-card`、`border-frame`、`bg-tile` |

---

## English

[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Android](#android-apk) · [Sessions](#sessions-and-controls) · [Develop](#develop)

### Use

- **Same computer:** [Start `mogud`](../README.en.md#install-and-run) and open the Web URL it prints. [Demo](../README.en.md#demo)
- **Phone or another computer:** Set up a [listener or SSH tunnel](../docs/configuration.md#pairing-and-remote-access), then [pair](#pair-a-browser). Your phone's `127.0.0.1` isn't your computer.
- **Standalone Web:** [Dev servers and self-hosted `dist/`](#develop) require pairing even locally.

> Embedded Web skips pairing on loopback by default. Other local users and port forwards can act as the service account. On shared hosts, set `"localWebAutoConnect": false` and restart. [Private `trust@` listeners](../docs/configuration.md#private-network) likewise trust anyone who can connect.

#### Pair a browser

1. Run `bin/mogud --pair` on the host. For embedded Web, scan the QR code with your phone camera.
2. For manual or standalone pairing, choose **Add daemon**. Scan, paste the link, or enter the address, 43-character PIN, and device name.
3. **Check the address and compare both 6-digit codes** before pressing `y` on the host. **Remove** forgets only this browser. For lost devices, run `bin/mogud pair revoke ID` on the host.

| Issue | What to check |
| --- | --- |
| Can't scan | In-page scanning needs HTTPS or loopback, camera access, and `BarcodeDetector`. Decoding is local and stops on scan or close. Try the system camera or paste a link |
| Transport | [Noise](../docs/protocol.md#transport-encryption) doesn't protect HTTP pages. Use HTTPS + `wss://` on untrusted networks. HTTPS allows `ws://` only on loopback. Reserve HTTP for trusted LANs or [local tunnels](../docs/configuration.md#ssh-tunnel) |
| Address change or failure | Credentials bind to addresses in `localStorage`, falling back to tab-only `sessionStorage` with a warning. Re-pair at new addresses. Failures never delete credentials. `4401` only suggests rejection; `/healthz` only checks reachability |

The client strips pairing parameters and fragments before connecting and never sends the master token. CSP blocks inline scripts, remote images, and remote fonts.

#### Android APK

Download the experimental APK separately from [Releases](https://github.com/yaocccc/mogu/releases/latest). It includes only the Web client and requires Android 8+ with a recent Android System WebView. For releases with an asset named `mogu-android.apk`:

```sh
curl -fLO https://github.com/yaocccc/mogu/releases/latest/download/mogu-android.apk
```

- **Connect:** [Pair](#pair-a-browser) by offline QR scan (camera permission), link, or address and PIN. Credentials stay on-device per service. `ws://` requires loopback or literal private IPv4 (`10/8`, `172.16/12`, `192.168/16`) and still uses Noise.
- **Use:** Supports offline startup, edge-to-edge display, and keyboard insets. Back dismisses overlays and drawers before minimizing without stopping work. The app checks connectivity on return. No background service or push.
- **Update:** Choose **Settings → Connection → Check for Web updates**. Verify the paired host and build before **Download and reload**. **New code can read all saved pairings. Only trust hosts you control.** Updates are manual over the existing encrypted connection. Older services or builds without Web can't supply them.
- **Recover:** A failed first launch restores the built-in version. **Restore built-in Web** in Connection settings or on the disconnected screen keeps pairings. First enabling updates or changing native features requires a new APK.

### Sessions and controls

Swipe to toggle the sidebar, tap the header title for its menu, or long-press a row for actions (desktop: right-click or `Shift+F10`). On wide screens drag a divider or focus it and press `←`/`→`. Double-click or press `Enter` to reset.

| Task | Web controls |
| --- | --- |
| Switch hosts | Top left, **Switch daemon…**, or `/daemon [name]`. Reload resumes the last valid service. [Follow on startup](../docs/configuration.md#follow-on-startup) is off by default, requires persistent pairing, and is separate from the terminal |
| Send images | Paste, drop, or attach PNG/JPEG/GIF/WebP up to 8 MiB total, held in memory |
| Read history | Scroll up or **Load earlier messages**. **Latest** jumps down; **Retry sync** recovers failed sync. Open truncated calls or [Worker](../docs/tool-views.md#worker-and-built-in-templates) cards for details, then `Esc` or Back |
| Handoff and subtasks | Header → **Handoff to backend…**. Parent → **Summary → Subtasks** in first-dispatch order |
| Restore | `/resume` → **Archived**. Click to restore and open, **⋯** to restore only |
| Settings | `/setting` → **Appearance** is local. **Connection** shows the workspace. [Shared settings](../docs/configuration.md#where-and-when-settings-apply) and `/reload` affect the **current chat host** |

**Clear permanently deletes eligible archives across all projects, including filtered-out sessions.** Deleting a parent also removes direct children and listed exclusive worktrees. The parent's worktree stays by default. Removed worktrees lose uncommitted changes and untracked files. [Check scope](../docs/guide.md#archiving-and-deletion)

- **Background:** Up to 8 tasks auto-subscribe; others show summaries until opened. Subscriptions release after 5 idle minutes or under pressure without stopping tasks. Cold reads don't start writers. Restarts reconnect by `logicalId` with backoff.
- **Git counts:** Staged and unstaged text changes combined. While visible and online, refresh every 5 seconds during runs or with changes, on completion and again after the 2-second cache expires, and on return or focus.

#### Preview files in assistant replies

An active, subscribed, ready, writable session shows preview buttons for Markdown links, images, inline code, and bare paths in assistant replies. Excludes user messages, thinking, tool output, code blocks, and external links.

Only a click calls `fs.preview`. Authenticated subscribers can read files accessible to the service account **in any directory**. Paths may be absolute or relative to the session, including `../` and hidden directories. No symlinks or files with multiple hard links. [Limits](../docs/protocol.md#assistant-file-previews):

- PNG/JPEG/GIF/WebP: 8 MiB.
- SVG and HTML (`.htm`/`.html`): 1 MiB. SVG is image-only. Sanitized HTML runs in a static sandbox without scripts, networking, or sibling files. Inline styles and images.

#### Differences from the terminal client

- **Commands:** See the [user guide](../docs/guide.md#slash-commands). Web adds `/daemon [name]` and `/setting delegates` but omits `/worktree`, `/summary`, and `/quit`. Use buttons or `/help` for browser-reserved `Ctrl` shortcuts.
- **Input:** `Enter` sends on desktop and adds a line on touch phones, even in landscape. Change **Settings → Appearance → Enter key** without affecting Send. `Shift+Enter`/`Ctrl+J` adds a line; IME composition doesn't submit. Empty `↑`/`↓` recalls sent messages.
- **Stop:** `Esc` closes overlays, completion, drawers, or details first, then stops the run from the editor. For uncertain delivery [check receipts and history](../docs/configuration.md#recovery). [Draft recovery](../docs/guide.md#sending-messages) overwrites new input in the original tab.
- **Settings:** Click or use `Tab` / `Shift+Tab` on the group bar, `Enter` to open, `Tab` between fields. For subagents, `Enter` moves from Name to Description or adds a line. Only Save writes. Click the current group, Back, or `Esc` to return. Discarding changes requires confirmation.
- **Copy and links:** Native selection, clipboard, and scrolling. External links open in new tabs, files [in-page](#preview-files-in-assistant-replies). No OSC 52 or `$EDITOR`.

### Develop

Vue 3 + Tailwind CSS v4 + TypeScript + Vite. Use only the [public protocol](../docs/protocol.md#english); never read host files directly or start backends. Install [Node.js and npm](../docs/testing.md#web-tests-and-e2e), then run in `web/`:

```sh
npm ci
npm run dev                  # 127.0.0.1:5174, pairing required
npm run build                # Check types and build; npm run preview to preview
npm test                     # Vitest; npm run typecheck for types only
MOGU_E2E_SHOTS=0 npm run e2e # Optionally add -- e2e/smoke.spec.mjs
bash scripts/e2e.sh --routes # Multi-backend routing; MOGU_E2E_JOBS=1 for serial
```

- Serve only `dist/`, optionally on a separate host or port. Rebuild on upgrades. `go install` (even `@main`) uses committed `web/prebuilt/`; `make mogud` embeds local `dist/`. Verify from the root with `make web && go test -tags web ./web`.
- Embedded hashed JS/CSS ship only as `.gz`, served directly or inflated once on demand. Hashed assets are `immutable` for a year; the index uses `no-cache`. Headers include `X-Frame-Options: DENY` and `X-Content-Type-Options: nosniff`. Standalone builds keep originals.
- Run `make test` at the root or isolated [E2E](scripts/e2e.sh) and [shards](scripts/e2e-schedule.sh) with fake backends. Keep features independent and sanitize output. Follow [contributing](../CONTRIBUTING.md#architecture-and-boundaries) for type generation and [protocol maps](src/protocol/types.ts).

#### Build the APK

Also install JDK 21 (`JAVA_HOME`) and the Android SDK (`ANDROID_HOME`, Platform 35, Build Tools 35.0.0). From the repo root:

```sh
make apk
adb install -r bin/mogu-android.apk
```

Vite writes to `web/android/app/src/main/assets/public/`, not `web/dist/`. Gradle bundles Capacitor without `cap sync`. Backup (`allowBackup="false"`), app debugging, and WebView debugging are disabled. The local debug key is for personal sideloading only; keep it for upgrades.

#### Design tokens

Use [`theme.css`](src/styles/theme.css) utilities, not hard-coded colors or theme ID branches. [`palettes.ts`](src/styles/palettes.ts) supplies palettes. `data-theme` stores preference; `data-palette` sets active colors and controls, including System and previews.

| Use | Examples |
| --- | --- |
| Layers and text | `bg-bg`, `bg-panel`, `bg-surface`, `bg-elevated`, `border-line`, `text-fg`, `text-muted` |
| Links, buttons, selection | `text-accent`, `bg-accent` + `text-on-accent`, `bg-selected` + `text-selected-fg` |
| Messages, code, status | `bg-user`, `bg-code` + `font-mono`, `text-danger`, `text-warning`, `text-success`, `text-task-check` |
| Controls | `rounded-button`, `rounded-control`, `rounded-card`, `border-frame`, `bg-tile` |
