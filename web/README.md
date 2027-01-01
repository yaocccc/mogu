# Mogu Web

## 简体中文

[English](#english) · [文档](../README.md#文档) · [会话与交互](#会话与交互) · [Android](#构建-android-apk) · [开发与验证](#开发与验证)

### 启动与配对

用浏览器或手机连接电脑上运行的后台服务（`mogud`），无需另装后端（[演示](../README.md#demo)）。

- **同机浏览器：** 按[快速开始](../README.md#构建与运行)启动 `mogud` 并打开打印的 Web 地址。
- **手机或其他电脑：** 先在主机配置[可达监听地址](../docs/configuration.md#配对与远程访问)，再[配对浏览器](#配对浏览器)（手机的 `127.0.0.1` 不是电脑）。
- **独立网页：** [启动开发服务或托管 `dist/`](#开发与验证)，本机也须配对。

**免配对范围：** 内嵌 Web 默认对回环免配对，同机其他用户或端口转发者也可操作；共享机器请设 `"localWebAutoConnect": false` 并重启。私网 `trust@` 同样授予所有可达者服务账号权限（[私网直连](../docs/configuration.md#私网直连)）。

#### 配对浏览器

在主机运行 `bin/mogud --pair`（监听、隧道与撤销见[配对与远程访问](../docs/configuration.md#配对与远程访问)）。内嵌 Web 用手机相机扫二维码即可打开；独立网页或手动添加时点「添加 daemon」，扫码、粘贴链接或填地址、43 位 PIN 与设备名，**核对目标地址**后再在主机按 `y` 确认 6 位校验码。网页内「移除」只忘本机记录，丢失设备须在主机执行 `mogud pair revoke ID`。

- **页内扫码：** 需 HTTPS 或回环、相机权限及 `BarcodeDetector`（本机解码，读码或关闭即停）；不可用时用系统相机或粘贴链接。
- **来源与传输：** [Noise 加密](../docs/protocol.md#传输加密)不保护 HTTP 网页；跨不可信网络须用 HTTPS 配 `wss://`，HTTPS 仅对回环允许 `ws://`（如 [SSH 隧道](../docs/configuration.md#ssh-隧道)），HTTP 仅限可信局域网或本机隧道。
- **凭据与安全：** 连接前剥离配对参数与片段，绝不接收主 token。凭据按地址存 `localStorage`（受阻时警告并退回当前标签页 `sessionStorage`），改地址须重配。连接失败不删凭据（`4401` 仅提示被拒，`/healthz` 只查可达性）；CSP 禁内联脚本、远程图片与字体。

#### 构建 Android APK

试验性 Android 应用只打包 Web 客户端（不含 `mogud`），需 Android 8+ 与更新版 Android System WebView。

- **连接与行为：** 按上方[配对](#配对浏览器)，在 App 内选「扫码配对」（离线解码，需相机权限）、粘贴链接或填地址与 PIN；凭据按服务存本机。仅回环或私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`）可用 `ws://`（仍经 Noise 加密）。返回键先关浮层或抽屉再最小化，不中止任务；支持全面屏与键盘避让，切回前台查连接，无后台保活或推送。
- **手动更新：** 在「设置 → 连接」点「检查 Web 更新」，核对当前配对的 `mogud` 地址与 Web 版本。**新代码能访问本机保存的所有配对**，只信任自己控制的主机。点「下载并重载」后才通过现有加密连接下载并在本机运行。不自动检查，旧版或不含 Web 的服务不可用。
- **离线与恢复：** 启动不依赖联网。更新首次启动失败会回到内置版；也可在「连接」设置或未连接页面点「恢复内置 Web」，保留配对。首次启用此功能或变更原生能力仍需更新 APK。
- **构建与安全：** 准备 [Web 工具链](../docs/testing.md#web-测试与-e2e)、JDK 21（`JAVA_HOME`）和 Android SDK（`ANDROID_HOME`，Platform 35 与 Build Tools 35.0.0），在仓库根目录执行：

```sh
make apk
adb install -r bin/mogu-android.apk
```

Vite 输出到 `web/android/app/src/main/assets/public/`（不改 `web/dist/`），Gradle 直接打包 Capacitor（无需 `cap sync`）。应用关闭备份（`allowBackup="false"`）与 WebView 调试；非调试 APK 用本机调试密钥签名，仅用于个人侧载，保留密钥可覆盖升级。

### 会话与交互

**手机左右滑动开合侧栏，轻触顶栏标题开菜单。** 长按列表项（桌面右键或 `Shift+F10`）开操作菜单；宽屏拖面板边缘或聚焦分隔线按 `←`/`→` 调宽（双击/`Enter` 重置）。通用会话、工作树与问卷见[使用指南](../docs/guide.md)。

| Web 特有入口 | 位置与行为 |
| --- | --- |
| 主机与关注 | 侧栏左上角、顶栏「切换服务…」或 `/daemon [name]`，刷新重连上次有效服务；编辑服务可开[启动时关注](../docs/configuration.md#启动时关注)（默认关，需持久配对，与终端独立） |
| 图片与阅读 | 粘贴/拖放/附加 PNG、JPEG、GIF、WebP，合计上限 8 MiB（仅存内存）；上翻自动补载，也可点「加载更早的消息」；点「最新」回到底部，失败点「重新同步」，截断工具点详情 |
| 归档与面板 | `/resume` →「已归档」点击恢复并打开，**⋯** 仅恢复；顶栏菜单含「交接到其他后端…」；点 [Worker](../docs/tool-views.md#worker-与内置模板) 卡片看详情（`Esc`/「返回」退出） |
| 子任务 | 在父会话顶栏打开「摘要」→「子任务」。列表按首次派发时间从早到晚排列，状态变化和后续消息不会改变顺序 |
| 设置与命令 | `/setting` 中「外观」仅限本浏览器，「连接」显示工作区信息，[共享设置](../docs/configuration.md#改哪里何时生效)和 `/reload` 操作**当前对话主机**。斜杠命令同[使用指南](../docs/guide.md#斜杠命令)，另增 `/daemon [name]`、`/setting delegates`（无 `/worktree`、`/summary`、`/quit`） |

**清空与删除风险：** 「清空」会永久删除**所有项目**中支持批量删除的归档会话（含筛选外条目）。删父会话会一并删直属子会话与确认框列出的独占工作树，父会话「删除工作树」默认不勾选；被删工作树中的未提交修改和未跟踪文件无法恢复（[删除规则](../docs/guide.md#归档和删除)）。

**后台订阅：** 最多自动订阅 8 个后台任务，其余先显摘要、选中时订阅；空闲订阅 5 分钟后或名额紧张时释放，不停止任务，冷读不启写者，重启后按 `logicalId` 退避重连。

#### 预览助手回复中的文件

已订阅、就绪且非只读会话的助手回复中，Markdown 链接、图片引用、行内代码与简单纯文本路径会自动带预览按钮（用户消息、思考、工具输出与代码块除外；外链不变）。

点击时才经 `fs.preview` 向 `mogud` 请求，支持绝对路径或相对工作目录路径（含 `../` 和隐藏目录）。已认证订阅者可预览**任意目录**中 `mogud` 运行用户可读的文件，不支持符号链接或多硬链接。上限：PNG/JPEG/GIF/WebP **8 MiB**；SVG（仅按图片解码）与 HTML（`.htm`/`.html`，净化后在无脚本、无联网、无邻近文件的沙箱中静态预览，须内联样式与图片）**1 MiB**（[协议限制](../docs/protocol.md#助手回复中的文件预览)）。

#### 与终端客户端的差异

| 操作 | Web 行为 |
| --- | --- |
| 发送与换行 | 「设置 → 外观 → 回车行为」设定 `Enter`（默认电脑发送、触屏手机含横屏换行，不影响「发送」按钮）；`Shift+Enter`/`Ctrl+J` 换行，输入法组字不提交。送达不明先[核对回执与历史](../docs/configuration.md#故障恢复)（[草稿恢复](../docs/guide.md#发送消息)会覆盖原标签新输入） |
| 设置导航 | 点击分组，或在分组栏按 `Tab` / `Shift+Tab` 切换、`Enter` 进入面板。表单中 `Tab` 移到下一项。编辑子会话配置时，在名称中按 `Enter` 进入描述，在描述中按 `Enter` 换行；点「保存」才写入。点当前分组、返回按钮或按 `Esc` 回到列表，放弃修改前会先询问 |
| 停止与按键 | `Esc` 先关浮层、补全、抽屉或详情面板，在输入框无浮层时中止运行；空输入框 `↑`/`↓` 回溯已发消息。浏览器保留部分 `Ctrl` 快捷键，对应操作用界面按钮或斜杠命令（`/help`） |
| 复制与链接 | 浏览器原生选区、剪贴板与滚动条；外链新标签打开，受支持文件[页内预览](#预览助手回复中的文件)，无 OSC 52 或 `$EDITOR` |

### 开发与验证

Vue 3 + Tailwind CSS v4 + TypeScript + Vite，仅经[公开协议](../docs/protocol.md)连 `mogud`，不读主机文件、不启后端。安装 [Node.js 与 npm](../docs/testing.md#web-测试与-e2e) 后，在 `web/` 运行：

```sh
npm ci
npm run dev                  # 独立开发（默认 127.0.0.1:5174，需配对）
npm run build                # 类型检查并构建 dist/（npm run preview 预览）
npm test                     # Vitest 单测（npm run typecheck 仅类型检查）
MOGU_E2E_SHOTS=0 npm run e2e # 全套 E2E（指定用例加 -- e2e/smoke.spec.mjs）
bash scripts/e2e.sh --routes # 双后端路由用例（MOGU_E2E_JOBS=1 串行）
```

静态部署只托管 `dist/`，构建期不绑定服务地址，可与 `mogud` 分端口或分机运行；升级服务时同步重建。

- **内嵌资源：** `go install` 使用最近一次随源码提交的 `web/prebuilt/` 快照，即使指定 `@main` 也不重新构建网页。开发时用 `make mogud` 嵌入本地 `dist/`，在根目录运行 `make web && go test -tags web ./web` 验证。`mogud` 只内嵌哈希 JS/CSS 的 `.gz`（支持 gzip 直发，其余按需首次解压复用）；哈希资源 `immutable` 缓存一年，首页 `no-cache`，设 `X-Frame-Options: DENY` 与 `X-Content-Type-Options: nosniff`。独立 `dist/` 保留原文件。
- **E2E 与边界：** 日常用根目录 `make test` 或定向用例，[e2e.sh](scripts/e2e.sh) 与 [e2e-schedule.sh](scripts/e2e-schedule.sh) 在隔离沙箱中仅用假后端（[Web 测试与 E2E](../docs/testing.md#web-测试与-e2e)）。功能目录独立、渲染前净化输出；协议变更按[架构与边界](../CONTRIBUTING.md#架构与边界)运行 `go generate ./internal/proto` 并更新 [RPC 与事件映射](src/protocol/types.ts)。

#### 设计令牌

使用 [`src/styles/theme.css`](src/styles/theme.css) 的语义类而非硬编码颜色：`bg-bg`（页底）、`bg-panel`/`bg-surface`/`bg-elevated`（层级）、`border-line`/`text-fg`/`text-muted`（边线与文字）、`text-accent`/`bg-accent` + `text-on-accent`（链接与主按钮）、`bg-user`（用户消息）、`bg-selected` + `text-selected-fg`（选中行）、`text-danger`/`text-warning`/`text-success`（状态）、`text-task-check`（待办绿勾）、`bg-code` + `font-mono`（代码）。[`src/styles/palettes.ts`](src/styles/palettes.ts) 提供各主题色值：`data-theme` 存偏好，`data-palette` 选生效色板（含预览）。

`theme.css` 按 `data-palette` 为主题分配控件风格，跟随系统时也随实际色板切换。组件用 `rounded-button`、`rounded-control`、`rounded-card`、`border-frame` 和 `bg-tile` 等语义类，不按主题 ID 分支。

---

## English

[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Sessions](#sessions-and-controls) · [Android](#android-apk) · [Develop](#develop)

### Use

Connect a browser or phone to a running `mogud` on your computer without installing another backend ([demo](../README.en.md#demo)).

- **Same computer:** [Build and start `mogud`](../README.en.md#build-and-run), then open the printed Web URL.
- **Phone or another computer:** [Configure a reachable listener](../docs/configuration.md#pairing-and-remote-access) on the host, then [pair the browser](#pair-a-browser) (your phone's `127.0.0.1` is not your computer).
- **Standalone page:** [Run dev or host `dist/`](#develop); pairing is required even locally.

**Pairing-free scope:** Embedded Web skips pairing on loopback by default, allowing other local users and port forwards; on shared machines, set `"localWebAutoConnect": false` and restart. Private `trust@` listeners likewise grant service-user tool access to anyone who can reach them ([Private network](../docs/configuration.md#private-network)).

#### Pair a browser

Run `bin/mogud --pair` on the host (see [Pairing and remote access](../docs/configuration.md#pairing-and-remote-access) for listeners, tunnels, and revocation). With embedded Web, scan the QR code with your phone camera; for standalone Web or manual setup, choose **Add daemon**, scan or paste the link, or enter the address, 43-character PIN, and device name—**verify the target address**, then press `y` on the host only if both 6-digit codes match. Local **Remove** forgets only this browser; revoke lost devices on the host with `mogud pair revoke ID`.

- **In-page QR:** Needs HTTPS or loopback, camera permission, and `BarcodeDetector` (on-device decoding, stops on scan or close); otherwise use the system camera or paste a link.
- **Origin & transport:** [Noise encryption](../docs/protocol.md#transport-encryption) does not protect HTTP pages; use HTTPS + `wss://` across untrusted networks. HTTPS allows `ws://` only for loopback (e.g. an [SSH tunnel](../docs/configuration.md#ssh-tunnel)); HTTP belongs only on trusted LANs or local tunnels.
- **Credentials & security:** Pairing params and fragments are stripped before connecting, and the master token is never sent. Credentials bind per address in `localStorage` (warning + tab-only `sessionStorage` fallback); changing addresses requires re-pairing. Failed connections never delete credentials (`4401` only hints rejection; `/healthz` only checks reachability). CSP blocks inline scripts, remote images, and remote fonts.

#### Android APK

The experimental Android app bundles only the Web client (not `mogud`) and requires Android 8+ with a current Android System WebView.

- **Connect & behavior:** Follow [Pair a browser](#pair-a-browser), then tap **Scan QR code** (offline decoding, camera permission), paste a link, or enter address and PIN; credentials stay on-device per service. `ws://` works only on loopback or literal private IPv4 (`10/8`, `172.16/12`, `192.168/16`), still Noise-encrypted. Back dismisses overlays/drawer before minimizing without interrupting runs; handles edge-to-edge and keyboard insets, checks connectivity on return, and has no background service or push.
- **Manual updates:** In **Settings → Connection**, tap **Check for Web updates** and verify the paired `mogud` address and Web build. **The new code can access all saved pairings on this device.** Only trust hosts you control. Tap **Download and reload** to download over the existing encrypted connection and run locally. There are no automatic checks. Older daemons and builds without Web cannot supply updates.
- **Offline and recovery:** Startup works offline. A failed first launch falls back to the built-in version. You can also select **Restore built-in Web** in Connection settings or on the disconnected screen without losing pairings. Enabling this feature for the first time or changing native capabilities still requires an APK update.
- **Build & security:** Install the [Web toolchain](../docs/testing.md#web-tests-and-e2e), JDK 21 (`JAVA_HOME`), and Android SDK (`ANDROID_HOME`, Platform 35 and Build Tools 35.0.0), then run from the repo root:

```sh
make apk
adb install -r bin/mogu-android.apk
```

Vite writes to `web/android/app/src/main/assets/public/` (leaving `web/dist/` untouched), and Gradle bundles Capacitor directly (no `cap sync`). System backup (`allowBackup="false"`) and WebView debugging are disabled; the non-debuggable APK uses your local debug key for personal sideloading only (keep the key for upgrades).

### Sessions and controls

**On phones, swipe sideways to toggle the sidebar and tap the header title for its menu.** Long-press list items (right-click or `Shift+F10` on desktop) for actions; on wide screens, drag pane edges or focus the separator with `←`/`→` (double-click or `Enter` resets). Shared sessions, worktrees, and questionnaires live in the [User Guide](../docs/guide.md#english).

| Web entry point | Where and how it works |
| --- | --- |
| Hosts & follow | Top-left switcher, header **Switch daemon…**, or `/daemon [name]`; reload reconnects to the last valid service. Edit a service to enable [Follow on startup](../docs/configuration.md#follow-on-startup) (off by default, needs persistent pairing, separate from TUI) |
| Images & reading | Paste, drop, or attach PNG/JPEG/GIF/WebP up to 8 MiB total (memory only); scroll up to load history automatically or tap **Load earlier messages**. **Latest** jumps to the bottom, **Retry sync** retries failed sync. Open details for truncated tool previews |
| Archive & views | `/resume` → **Archived** clicks to restore & open (**⋯** restores only); header menu has **Handoff to backend…**; select a [Worker](../docs/tool-views.md#worker-and-built-in-templates) card for details (`Esc` / **Back** exits) |
| Subtasks | Open **Summary** → **Subtasks** in the parent session’s header. Tasks appear in order of first delegation, earliest first. Status changes and follow-up messages don’t reorder them |
| Settings & commands | In `/setting`, **Appearance** stays local. **Connection** shows the workspace. [Shared settings](../docs/configuration.md#where-and-when-settings-apply) and `/reload` target the **current chat host**. Slash commands match the [User Guide](../docs/guide.md#slash-commands), adding `/daemon [name]` and `/setting delegates` (no `/worktree`, `/summary`, `/quit`) |

**Clear and deletion risks:** **Clear** permanently deletes eligible archived sessions across **all projects** (even outside your filter). Deleting a parent also removes direct children and exclusive worktrees listed in the confirmation, while the parent's **Delete worktree** checkbox defaults to off; uncommitted changes and untracked files in removed worktrees are lost ([deletion rules](../docs/guide.md#archiving-and-deletion)).

**Background subscriptions:** Up to 8 background tasks auto-subscribe (others show summaries until selected); idle subscriptions release after 5 minutes or under pressure without stopping tasks, cold reads never start a writer, and restarts reconnect with backoff by `logicalId`.

#### Preview files in assistant replies

Assistant replies in active, subscribed, ready, non-read-only sessions add preview buttons to Markdown links, image references, inline code, and simple bare paths (user messages, thinking, tool output, and code blocks do not; external links behave normally).

Web calls `fs.preview` only on click, supporting absolute paths and paths relative to the session working directory (including `../` and hidden directories). Authenticated subscribers can preview files readable by the `mogud` user in **any directory**, excluding symlinks and multi-hard-link files. Limits: **8 MiB** for PNG/JPEG/GIF/WebP; **1 MiB** for SVG (decoded only as an image) and HTML (`.htm`/`.html`, sanitized static sandboxed preview with no scripts, network, or sibling files—inline styles and images) ([protocol limits](../docs/protocol.md#assistant-file-previews)).

#### Differences from the terminal client

| Task | Web behavior |
| --- | --- |
| Send & new line | **Settings → Appearance → Enter key** sets `Enter` (defaults: Send on desktop, New line on touch phones including landscape; **Send** unaffected); `Shift+Enter`/`Ctrl+J` adds a line, IME never submits. If delivery is uncertain, [check receipts and history](../docs/configuration.md#recovery) ([draft restoration](../docs/guide.md#sending-messages) overwrites new input in the original tab) |
| Settings navigation | Click a group or use `Tab` / `Shift+Tab` on the group bar. Press `Enter` to enter the panel, where `Tab` moves between controls. In a subagent profile, `Enter` moves from **Name** to **Description** or starts a new line in the description. Only **Save** writes changes. Click the active group or back button, or press `Esc`, to return to the list. You’ll be asked before discarding changes. |
| Stop & keys | `Esc` closes overlays, completions, the drawer, or the details pane first, or stops a run in the composer; empty-composer `↑`/`↓` recalls sent messages. Browsers reserve some `Ctrl` shortcuts, so UI buttons or slash commands replace them (`/help`) |
| Copy & links | Native browser selection, clipboard, and scrollbars; external links open in a new tab, supported files [preview in-page](#preview-files-in-assistant-replies); no OSC 52 or `$EDITOR` |

### Develop

Vue 3 + Tailwind CSS v4 + TypeScript + Vite; talks to `mogud` only over the [public protocol](../docs/protocol.md#english) and never reads host files or starts backends. With [Node.js and npm](../docs/testing.md#web-tests-and-e2e) installed, run in `web/`:

```sh
npm ci
npm run dev                  # Standalone dev (default 127.0.0.1:5174, needs pairing)
npm run build                # Type check & build dist/ (npm run preview previews)
npm test                     # Vitest unit tests (npm run typecheck for types only)
MOGU_E2E_SHOTS=0 npm run e2e # All E2E specs (add -- e2e/smoke.spec.mjs to filter)
bash scripts/e2e.sh --routes # Multi-backend spec only (MOGU_E2E_JOBS=1 for serial)
```

For static hosting, serve only `dist/`; no service URL is baked in at build time, so Web and `mogud` can run on separate ports or hosts (rebuild when upgrading `mogud`).

- **Embedded assets:** `go install` uses the last committed `web/prebuilt/` snapshot, even with `@main`. For development, `make mogud` embeds the local `dist/`; verify it with `make web && go test -tags web ./web` from the repo root. `mogud` embeds only `.gz` files for hashed JS/CSS (streamed directly when gzip is accepted, else inflated once on demand); hashed assets cache for a year (`immutable`), `/` returns `no-cache`, with `X-Frame-Options: DENY` and `X-Content-Type-Options: nosniff`. Standalone `dist/` keeps originals.
- **E2E & boundaries:** Run `make test` at the repo root or targeted specs; [e2e.sh](scripts/e2e.sh) and [e2e-schedule.sh](scripts/e2e-schedule.sh) run isolated sandboxes with fake backends only ([Web tests and E2E](../docs/testing.md#web-tests-and-e2e)). Keep feature directories independent and sanitize agent output; for protocol changes, follow [Architecture and boundaries](../CONTRIBUTING.md#architecture-and-boundaries) to run `go generate ./internal/proto` and update [RPC and event maps](src/protocol/types.ts).

#### Design tokens

Use semantic utilities in [`src/styles/theme.css`](src/styles/theme.css) instead of hard-coded colors: `bg-bg` (page), `bg-panel`/`bg-surface`/`bg-elevated` (layers), `border-line`/`text-fg`/`text-muted` (borders & text), `text-accent`/`bg-accent` + `text-on-accent` (links & primary actions), `bg-user` (user bubbles), `bg-selected` + `text-selected-fg` (selected rows), `text-danger`/`text-warning`/`text-success` (status), `text-task-check` (completed task check), `bg-code` + `font-mono` (code). [`src/styles/palettes.ts`](src/styles/palettes.ts) supplies per-theme values: `data-theme` stores preference, `data-palette` sets active colors (including previews).

`theme.css` also uses `data-palette` to style controls, so System follows the resolved palette. Use semantic utilities such as `rounded-button`, `rounded-control`, `rounded-card`, `border-frame` and `bg-tile` rather than branching on theme IDs in components.
