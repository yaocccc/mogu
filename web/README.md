# Mogu Web

[简体中文](#简体中文) · [Documentation](../README.md#documentation) · [Use](#use) · [Sessions](#sessions-and-controls) · [Develop](#develop)

Mogu Web is a Vue 3, Tailwind CSS v4, TypeScript, and Vite client. It talks to a running `mogud` over the [public protocol](../docs/protocol.md) and never reads daemon files or starts backend processes.

[▶ Watch the Mogu demo](../README.md#demo) · 15 seconds · Simulated session

## Use

From the repository root, `make build` embeds the page in [`mogud`](../README.md#build-and-run). Open the Web URL it prints. By default anyone with access to the loopback port (including other users and port forwards) can connect. Set `"localWebAutoConnect": false` in `mogud.json` and restart to require pairing on loopback. A private listener requires pairing unless marked `trust@`, which grants access to everyone who can reach it, including through port forwards. The pure-Go `go install` build has no embedded page.

For standalone development, with [Node.js and npm](../docs/testing.md#web-tests-and-e2e) installed, run from `web/`:

```sh
npm ci
npm run dev
```

Open the URL Vite prints (normally `http://127.0.0.1:5174/`). To deploy, run `npm run build` and serve only `dist/` on a separate port from the daemon (`npm run preview` previews locally). Rebuild the page when upgrading `mogud`; no daemon URL is needed at build time, and the page and daemon can run on different hosts.

### Pair a browser

1. For a remote device, enable a reachable listener and run `bin/mogud --pair` on the host. Open the link or scan its QR code to start pairing. For standalone Web (which always needs pairing), paste the native link or use the form below. Use `--url` to share a different address for this pairing only. See [pairing and remote access](../docs/configuration.md#pairing-and-remote-access).
2. If entering details manually, choose **Add daemon**, paste the link or enter the address, 43-character PIN, and device name, and verify the daemon address before submitting. Pairing query/fragment parameters are stripped before connecting.
3. Compare the 6-digit check code on both screens, press `y` on the daemon host only if they match, select or create a project, then open **New session**, pick a model with `/model`, and send your first prompt (first send creates the session and may incur charges).

- **Phone QR:** Scan the Web link QR with the system camera. The in-page scanner needs a secure context, camera permission, and `BarcodeDetector` (runs on-device and stops after scanning or closing); otherwise paste the link or enter the address and paste the PIN.
- **Transport:** Use HTTPS + `wss://` (via a trusted TLS proxy) across untrusted networks. HTTPS pages allow `ws://` only for `localhost`/loopback (e.g., an [SSH tunnel](../docs/configuration.md#ssh-tunnel)). HTTP pages can connect to remote `ws://` (WebSockets still use [Noise encryption](../docs/protocol.md#transport-encryption), but HTTP HTML/JS is unprotected), so use HTTP only on a trusted LAN or local tunnel.
- **Credentials & security:** Paired browsers run tools with the daemon user's privileges, never receive the master token, and never fall back to plaintext. Credentials bind to the daemon address in `localStorage` (falling back to tab-only `sessionStorage` with a warning if persistent storage is blocked). Changing the address requires re-pairing; removing locally forgets it, while `mogud pair revoke ID` on the host revokes access. Connection failures never delete credentials: close code `4401` is only a rejection hint, and unauthenticated `/healthz` only checks HTTP reachability. The page CSP blocks inline scripts, remote images, and remote fonts.

## Sessions and controls

- **Daemons and drafts.** Switch workspaces in the sidebar or with `/daemon [name]`. Reloading reconnects to the last daemon with a valid credential. **New session** opens that daemon’s [draft and worktree picker](../docs/guide.md#worktrees-for-new-sessions). The first send starts the backend session.
- **Sidebar.** Use the sliders to [group sessions by status or project](../docs/guide.md#sidebar). Long-press a session, project, or Todo item for its menu. Opening cold history does not start a writer.
- **Background work.** The browser automatically subscribes to up to 8 background tasks; others show live summaries until selected. Ordinary idle subscriptions are released after 5 minutes or sooner under pressure, without stopping the task. With multiple daemons, rows identify their host. Enable **Follow active sessions on startup** (off by default, needs persistent pairing, separate from TUI) to watch a saved daemon’s tasks on load. After a daemon restart, the browser reconnects with backoff and reopens the current chat by `logicalId`.
- **Writing and reading.** Type `/` for commands or `@` for project files. Paste, drop or attach PNG, JPEG, GIF or WebP images (8 MiB total). Attachments stay in memory. Scroll up to load older messages, select **Latest** to return, or **Retry sync** after a failed subscription. Use **Copy** on code blocks and open tool details for untruncated output.
- **Dialogs and plugins.** Answer [approvals and questions](../docs/guide.md#questionnaires-and-dialogs) at the bottom of the chat. **Trust this session** does not provide a sandbox. Open [Todo](../docs/plugins.md#shared-todo-list) in the sidebar or select a [Worker](../docs/tool-views.md#worker-and-built-in-templates) task to inspect it (`Esc` or Back to return).
- **Models and handoff.** In [the model picker](../docs/guide.md#model-picker), `Space` applies changes, `Enter` applies and closes, and `Esc` closes. To change backends, select **Handoff to backend…** in the header menu or run `/handoff`. Review the new draft before sending.
- **Archive and restore.** In `/resume` → **Archived**, click to restore and open, or use **⋯** (`Shift+F10`) to restore without opening. **Clear** permanently deletes supported archived sessions across all projects, including those outside the filter.
- **Deleting a parent session.** In the second dialog, **Delete all subagents** is checked by default. It removes direct subagents’ histories and the exclusive worktrees counted in the dialog. **Uncommitted changes and untracked files in those worktrees will be lost.** Uncheck it to keep both. The parent’s worktree has a [separate option](../docs/guide.md#subagents).
- **Layout.** On narrow screens, swipe to toggle the sidebar and tap the session title for its menu. Drag pane edges or use `←`/`→` to resize; double-click or press `Enter` to reset. The header shows context usage.
- **Settings (`/setting`).** [Client settings](../docs/guide.md#client-settings) distinguish local preferences from changes shared by every client on the daemon.
  - **Appearance** and **Sidebar** control language, theme, content width, thinking visibility, Enter key behavior and sidebar ordering in this browser.
  - **Plan quota**, **Backend tools** and **Plugins** manage shared sources, tool availability and plugin activation. Sidebar visibility is local.
  - **Subagents** (`/setting delegates`): edit a [profile](../docs/guide.md#subagents) and click **Save**. Changes take effect the next time a session process starts.
  - **Connection** shows the current daemon’s details.

**Built-in slash commands** (precedence: explicit `/plugin:<id>.<cmd>` runs the plugin directly; otherwise built-in Web commands win over plugin commands — qualify colliding or duplicate plugins as `/<id>.<cmd>` — which win over native backend commands):

| Category | Commands |
| --- | --- |
| Session | `/new`, `/resume`, `/name [name]`, `/fork`, `/handoff`, `/archive`, `/delete` |
| Run & model | `/model` (`Ctrl+L`), `/compact [instructions]`, `/abort` |
| Workspace & daemon | `/project`, `/daemon [name]`, `/reload` |
| Client | `/setting`, `/setting delegates`, `/help` |

### Preview files in assistant replies

Assistant replies in active, subscribed, ready, non-read-only sessions add preview buttons to Markdown links, image references, inline-code paths, and simple bare paths (user messages, thinking, tool output, and code blocks do not; external links behave normally).

Web calls `fs.preview` only on click and never reads the host directly. Use an absolute path or a path relative to the session working directory, including `../` and hidden directories. Authenticated clients with a session subscription can preview supported files the daemon user can read in **any directory**, including other projects. Symlinks and files with multiple hard links are not supported.

Limits: **8 MiB** for PNG/JPEG/GIF/WebP; **1 MiB** for SVG (rendered as an image) and HTML (`.htm`/`.html`, sandboxed static preview with no scripts, network, or sibling files — inline styles and embed images). See [protocol limits and errors](../docs/protocol.md#assistant-file-previews).

### Differences from the terminal client

| Task | Browser controls |
| --- | --- |
| Send or new line | **Settings → Appearance → Enter key** (defaults: Send on desktop, New line on touch phones including landscape; **Send** button unaffected). `Shift+Enter` or `Ctrl+J` adds a line; IME composition never submits. |
| Sending | **Send** clears the composer. [Draft restoration](../docs/guide.md#sending-messages) can overwrite new input in the original tab. If delivery is uncertain, [check the receipt and native history](../docs/configuration.md#recovery) before resending. |
| Stop or recall | `Esc` closes an open layer/completion or stops a run in the composer. In an empty composer, `↑`/`↓` recalls sent session messages (editing resumes normal caret movement). |
| Switch views | Select a sidebar row or **New session**. Switching preserves drafts and does not stop running tasks. |
| Copy & links | Native browser selection/clipboard and overlay scrollbars; external links open in a new tab and supported files [open in preview](#preview-files-in-assistant-replies). No OSC 52 or `$EDITOR`. |

## Develop

Check [Node.js and browser requirements](../docs/testing.md#web-tests-and-e2e), then run `npm ci` in `web/`:

```sh
npm test
npm run typecheck                  # Types only; skip if running build
npm run build                      # Type check and build
npm run e2e                        # All browser specs
MOGU_E2E_SHOTS=0 npm run e2e       # Same tests, no PNG screenshots
npm run e2e -- e2e/smoke.spec.mjs  # Selected files, serially
MOGU_E2E_JOBS=1 npm run e2e        # All specs, serially
bash scripts/e2e.sh --routes       # Only multi-backend browser tests
```

- **Embedded assets:** From the repository root, run `make web && go test -tags web ./web` to check the embedded responses. `mogud` embeds only the gzip versions of content-hashed JS and CSS and sends them directly to browsers that accept gzip. Other clients get the original bytes, decompressed once per requested file. Browsers can cache these URLs on disk for a year (`immutable`); the homepage must revalidate (`no-cache`) to discover new filenames. Standalone `dist/` retains the originals; its HTTP server controls compression and caching.
- **Sandboxed E2E & isolation:** [`scripts/e2e.sh`](scripts/e2e.sh) runs isolated daemons, browser profiles, and fake backends (no real models, logins, Worker extensions, quota accounts, or remote `wss://`). **Solo-only specs** (`codex-live.spec.mjs`, `multi-backend.spec.mjs` / `--routes`) must be run alone because each requires its own sandbox setup. When selecting multiple files, **auto-isolated specs** (`worker.spec.mjs`, `tools.spec.mjs`, `journey.spec.mjs`, `summary.spec.mjs`) trigger `scripts/e2e.sh` to build once and give each selected file its own serial sandbox.
- **Knobs & workflow:** Set `MOGU_CHROMIUM` if Playwright lacks cached Chromium, `MOGU_CPUS=4`/`all` for CPU budget, `MOGU_E2E_JOBS` (`1–8`) for parallel suites, `MOGU_E2E_SHOTS=0` to skip screenshots, `MOGU_KEEP_E2E=1` to keep passing sandboxes (failures always keep logs and `shots/`), and `MOGU_STRESS=1` for heavy history/archive runs. Iterate with targeted specs or `make test` from the repository root (`PLAN=1` to preview, `E2E=0` to skip browser specs); see [Web tests and E2E](../docs/testing.md#web-tests-and-e2e).
- **Boundaries & contracts:** Keep features independent, reuse shared UI/i18n helpers and sanitize agent output before rendering. Follow the [protocol update workflow](../CONTRIBUTING.md#architecture-and-boundaries) to regenerate wire types and update the [RPC and event maps](src/protocol/types.ts). See [contract and boundary tests](../docs/testing.md#web-tests-and-e2e).

### Android APK

The experimental Capacitor app packages the Web client, not `mogud`. Use the [Web toolchain](../docs/testing.md#web-tests-and-e2e), JDK 21 (`JAVA_HOME`) and Android SDK (`ANDROID_HOME`) with Platform 35 and Build Tools 35.0.0. From the repository root:

```sh
make apk
adb install -r bin/mogu-android.apk
```

The first build downloads Gradle and dependencies. The non-debuggable APK is signed with the local Android debug key for personal testing, not store distribution. Keep that key to update in place. Vite writes to `web/android/app/src/main/assets/public/` without touching `web/dist/`. Gradle packages the Capacitor runtime directly; no CLI or `cap sync` is needed. Rebuild after Web updates. Use Android 8+ with a current Android System WebView.

1. On the computer, configure a [reachable listener](../docs/configuration.md#private-network) and run `bin/mogud --pair`. Use `wss://` outside trusted networks. The APK accepts `ws://` only on loopback or private IPv4 literals (10/8, 172.16/12, 192.168/16); Noise still encrypts the connection. Phone loopback is **not** the computer.
2. Tap **Scan QR code** in Mogu (camera permission, local decoding), paste the link, or enter the address and PIN. Check the target, tap **Pair** and approve on the computer only if the six-digit codes match.
3. Pairings are stored per daemon on this device. Back dismisses the current panel or minimizes the app. Returning to the foreground checks the connection; this build has no background service or push notifications.

### Design tokens

Use the Tailwind semantic utilities in [`src/styles/theme.css`](src/styles/theme.css) instead of hard-coded colors: `bg-bg` (page), `bg-panel`/`bg-surface`/`bg-elevated` (layers), `border-line`/`text-fg`/`text-muted` (borders & text), `text-accent`/`bg-accent` + `text-on-accent` (links & primary actions), `bg-user` (user bubbles), `bg-selected` + `text-selected-fg` (selected rows), `text-danger`/`text-warning`/`text-success` (status), `text-task-check` (completed task checkbox), and `bg-code` + `font-mono` (code). [`src/styles/palettes.ts`](src/styles/palettes.ts) supplies per-theme values: `data-theme` stores the preference, and `data-palette` selects effective colors (including individual previews).

---

## 简体中文

[项目文档](../README.zh-CN.md#文档) · [启动与配对](#启动与配对) · [会话与交互](#会话与交互) · [开发与验证](#开发与验证)

Mogu Web 基于 Vue 3、Tailwind CSS v4、TypeScript 与 Vite，通过[公开协议](../docs/protocol.zh-CN.md)连接已运行的 `mogud`，不读取 daemon 文件，也不启动后端进程。

[▶ 观看 Mogu 英文演示](../README.zh-CN.md#demo) · 15 秒 · 模拟会话

### 启动与配对

在仓库根目录用 `make build` [构建并启动](../README.zh-CN.md#构建与运行)后，直接打开 `mogud` 打印的 Web 地址。默认任何能访问回环端口的人（含其他本机用户与端口转发使用者）都能连接。要让回环也必须配对，在 `mogud.json` 设置 `"localWebAutoConnect": false` 并重启。私网地址默认需要配对；加 `trust@` 后任何能访问该地址的人（包括端口转发使用者）都能免配对连接。纯 Go `go install` 版本不内嵌网页。

独立开发时，安装 [Node.js 和 npm](../docs/testing.zh-CN.md#web-测试与-e2e)，在 `web/` 执行 `npm ci` 与 `npm run dev` 打开 Vite 地址（默认 `http://127.0.0.1:5174/`）。独立部署时运行 `npm run build`，仅托管 `dist/`（本机可用 `npm run preview` 预览）。升级 `mogud` 时同步重建网页。

1. 其他设备请先配置可达的监听地址，在主机运行 `bin/mogud --pair`，打开链接或扫码发起配对。独立 Web 始终需要配对，可粘贴原生链接或手动填写。用 `--url` 临时指定本次配对的分享地址，见[配对与远程访问](../docs/configuration.zh-CN.md#配对与远程访问)。
2. 手动填写时，在网页点「添加 daemon」，粘贴链接或输入地址、43 个字符的 PIN 与设备名，提交前核对 daemon 地址（连接前会清除配对查询参数与片段）。对比两端 6 位校验码一致后再在主机按 `y` 批准，选择或创建项目，点「新会话」并用 `/model` 选模型后发送首条消息（首次发送才创建会话，可能计费）。

- **手机扫码：** 用系统相机扫描含 Web 链接的二维码。网页内扫码需安全上下文、相机权限与 `BarcodeDetector`（纯本机识别，读码或关闭即停）；不可用时可粘贴链接或手动填写。
- **连接安全：** 跨不可信网络用 HTTPS 页面配 `wss://`（经可信 TLS 代理）。HTTPS 页面仅对 `localhost`/回环 IP 允许 `ws://`（如 [SSH 隧道](../docs/configuration.zh-CN.md#ssh-隧道)）。HTTP 页面可连远程 `ws://`（WebSocket 仍走 [Noise 加密](../docs/protocol.zh-CN.md#传输加密)，但 HTTP 下发的 HTML/JS 不受保护），故仅限可信局域网或本机隧道。
- **凭据与权限：** 已配对浏览器拥有 daemon 用户的工具执行权限，绝不接收主 token，也不回退明文。凭据按 daemon 地址绑定并存于同源 `localStorage`（受阻时警告并回退至仅当前标签页的 `sessionStorage`）。改地址须重配；本地移除仅忘记条目，主机执行 `mogud pair revoke ID` 才真正撤销。连接失败不删凭据：关闭码 `4401` 仅提示拒绝，未认证的 `/healthz` 只查 HTTP 可达性。页面 CSP 禁止内联脚本、远程图片与远程字体。

### 会话与交互

- **切换 daemon 与草稿。** 用侧栏切换器或 `/daemon [名称]` 切换工作区。刷新后重连上次成功连接且凭据有效的 daemon。「新会话」打开该 daemon 的[草稿与工作树选择器](../docs/guide.zh-CN.md#新会话的工作树)，首次发送时才启动后端会话。
- **侧栏。** 点击滑杆按钮[按状态或项目分组](../docs/guide.zh-CN.md#侧栏)。长按会话、项目或待办可打开菜单。查看冷历史不会启动写者。
- **后台任务。** 浏览器自动订阅最多 8 个后台任务，其余任务先显示实时摘要，选中才订阅。普通空闲订阅在 5 分钟后释放，名额不足时可提前释放，不会停止任务。多台 daemon 的会话同时显示时，行内标明所属主机。可开启「启动时关注活跃会话」（默认关闭，需持久配对，与 TUI 独立），加载页面时关注已保存的 daemon 上的任务。daemon 重启后，浏览器退避重连并按 `logicalId` 重开当前对话。
- **输入与阅读。** 输入 `/` 查看命令、`@` 补全项目文件。可粘贴、拖放或附加 PNG、JPEG、GIF、WebP 图片（合计最多 8 MiB），图片仅保存在内存中。向上滚动加载历史，点「最新」回到底部，订阅失败时点「重新同步」。代码块可一键复制，工具预览截断时可打开详情查看全文。
- **对话框与插件。** 在对话底部处理[审批与提问](../docs/guide.zh-CN.md#问卷与对话框)。「信任此会话」不提供沙箱。可在侧栏打开[共享待办](../docs/plugins.zh-CN.md#共享待办-todo)，或点击 [Worker](../docs/tool-views.zh-CN.md#worker-与内置模板) 任务查看详情（`Esc` 或返回退出）。
- **模型与交接。** 在[模型面板](../docs/guide.zh-CN.md#模型面板)中，`Space` 应用，`Enter` 应用并关闭，`Esc` 关闭。跨后端时，在顶栏菜单选择「交接到其他后端…」或运行 `/handoff`，核对新草稿后再发送。
- **归档与恢复。** 在 `/resume` →「已归档」点击会话可恢复并打开，用 **⋯**（`Shift+F10`）可仅恢复。「清空」会永久删除所有项目中受支持的归档会话，包括筛选范围外的条目。
- **删除父会话。** 第二个弹窗默认勾选「删除所有子会话」，会删除直属子会话的历史及弹窗中计数的独占工作树。**这些工作树中未提交的修改和未跟踪文件会丢失。** 取消勾选可同时保留子会话和工作树。父会话的工作树由[另一选项](../docs/guide.zh-CN.md#子会话)控制。
- **布局。** 窄屏下左右滑动开合侧栏，轻触会话标题打开菜单。拖动面板边缘或用 `←`/`→` 调宽，双击或按 `Enter` 重置。顶栏显示上下文用量。
- **设置（`/setting`）。** [客户端设置](../docs/guide.zh-CN.md#客户端设置)区分浏览器本地偏好与同一 daemon 的共享配置。
  - **外观**和**侧栏**：调整本机语言、主题、内容宽度、思考过程显隐、回车行为和侧栏排序。
  - **套餐额度**、**后端工具**和**插件**：管理共享的额度来源、工具开关和插件启停。侧栏显隐仅保存在本机。
  - **子会话**（`/setting delegates`）：编辑[派发配置](../docs/guide.zh-CN.md#子会话)后点击**保存**，下次启动会话进程时生效。
  - **连接**：查看当前 daemon 的连接信息。

**内置斜杠命令**（优先级：显式 `/plugin:<id>.<cmd>` 直达插件；否则内置 Web 命令优先于插件命令——同名冲突请用 `/<id>.<cmd>`——插件命令优先于后端原生命令）：

| 分组 | 命令 |
| --- | --- |
| 会话 | `/new`、`/resume`、`/name [name]`、`/fork`、`/handoff`、`/archive`、`/delete` |
| 运行与模型 | `/model`（`Ctrl+L`）、`/compact [instructions]`、`/abort` |
| 工作区与 daemon | `/project`、`/daemon [name]`、`/reload` |
| 客户端 | `/setting`、`/setting delegates`、`/help` |

#### 预览助手回复中的文件

在当前已订阅、就绪且非只读的会话中，助手回复里的 Markdown 链接、图片引用、行内代码路径与简单纯文本路径会自动显示预览按钮（用户消息、思考、工具输出与代码块除外；外链行为不变）。

点击后 Web 才经 `fs.preview` 向 daemon 请求，浏览器不直接读取宿主文件。可以使用绝对路径或相对于会话工作目录的路径，支持 `../` 和隐藏目录。已认证且订阅了会话的客户端可预览**任意目录**中 daemon 运行用户能读取的受支持文件，包括其他项目中的文件。不支持符号链接或有多个硬链接的文件。

上限：PNG/JPEG/GIF/WebP **8 MiB**；SVG（按图片显示）与 HTML（`.htm`/`.html`，沙箱静态预览，禁脚本、联网与邻近文件，建议内联样式并嵌入图片）**1 MiB**。详见[协议限制与错误](../docs/protocol.zh-CN.md#助手回复中的文件预览)。

#### 与终端客户端的差异

| 操作 | 浏览器控制 |
| --- | --- |
| 发送或换行 | 在「设置 → 外观 → 回车行为」设定（默认电脑发送，手机触控含横屏换行；不影响发送按钮）。`Shift+Enter`/`Ctrl+J` 换行，输入法组字不提交。 |
| 发送 | 点击「发送」会清空输入框。[恢复草稿](../docs/guide.zh-CN.md#发送消息)可能覆盖原标签页中的新输入。送达不明时，先[核对回执和原生历史](../docs/configuration.zh-CN.md#故障恢复)，不要直接重发。 |
| 停止或回溯 | `Esc` 先关浮层/补全，在输入框无浮层时停止运行；空输入框 `↑`/`↓` 回溯本会话已发消息（编辑后恢复光标移动）。 |
| 切换视图 | 选择侧栏会话或「新会话」。切换会保留草稿，不会停止运行中的任务。 |
| 复制与链接 | 原生选区/剪贴板与浮动滚动条；外链新标签打开，支持的文件[页内预览](#预览助手回复中的文件)。无 OSC 52 或 `$EDITOR`。 |

### 开发与验证

先核对 [Node.js 和浏览器要求](../docs/testing.zh-CN.md#web-测试与-e2e)，在 `web/` 执行 `npm ci` 后运行：`npm test`（单测）、`npm run typecheck`（仅类型）、`npm run build`（类型检查并构建）、`npm run e2e`（全套 E2E）、`MOGU_E2E_SHOTS=0 npm run e2e`（关截图）、`npm run e2e -- e2e/smoke.spec.mjs`（串行跑指定文件）、`MOGU_E2E_JOBS=1 npm run e2e`（全套串行）、`bash scripts/e2e.sh --routes`（仅双后端）。

- **内嵌资源：** 在仓库根目录运行 `make web && go test -tags web ./web` 验证内嵌资源响应。带内容哈希的 JS 和 CSS 只以 gzip 格式内嵌，`mogud` 直接向支持 gzip 的浏览器发送压缩内容；其他客户端收到原文，服务端按需对每个文件解压一次。浏览器可将这些资源缓存在磁盘上一年（`immutable`）；首页每次使用前须重新验证（`no-cache`），以获取更新后的文件名。独立部署的 `dist/` 保留原文件，压缩和缓存策略由静态服务器控制。
- **沙箱与隔离规则：** [`scripts/e2e.sh`](scripts/e2e.sh) 使用独立 daemon、浏览器配置与假后端（不碰真实模型、登录、Worker 扩展、额度账号或远程 `wss://`）。**仅单跑用例**（`codex-live.spec.mjs`、`multi-backend.spec.mjs` / `--routes`）必须单独执行，各自需要专用沙箱配置。多文件运行包含**自动隔离用例**（`worker.spec.mjs`、`tools.spec.mjs`、`journey.spec.mjs`、`summary.spec.mjs`）时，`scripts/e2e.sh` 会构建一次并为每个所选文件分配独立串行沙箱。
- **常用环境变量与流程：** 无缓存 Chromium 时设 `MOGU_CHROMIUM`；`MOGU_CPUS=4`/`all` 调 CPU 预算；`MOGU_E2E_JOBS`（`1–8`）限并发；`MOGU_E2E_SHOTS=0` 关截图；`MOGU_KEEP_E2E=1` 保留成功沙箱（失败固定保留日志与 `shots/`）；按需加 `MOGU_STRESS=1`。日常用单文件或根目录 `make test`（`PLAN=1` 预览计划，`E2E=0` 跳过浏览器测试），详见 [Web 测试与 E2E](../docs/testing.zh-CN.md#web-测试与-e2e)。
- **边界与契约：** 各功能目录保持独立，复用公共 UI 与翻译工具，渲染前净化 agent 输出。按[协议同步流程](../CONTRIBUTING.zh-CN.md#架构与边界)重新生成协议类型，并更新 [RPC 和事件映射](src/protocol/types.ts)。参见[契约与边界测试](../docs/testing.zh-CN.md#web-测试与-e2e)。

#### 构建 Android APK

试验性 Capacitor 应用只打包 Web 客户端，不包含 `mogud`。准备好 [Web 工具链](../docs/testing.zh-CN.md#web-测试与-e2e)、JDK 21（`JAVA_HOME`）和 Android SDK（`ANDROID_HOME`），安装 Platform 35 与 Build Tools 35.0.0。在仓库根目录执行：

```sh
make apk
adb install -r bin/mogu-android.apk
```

首次构建会下载 Gradle 和依赖。APK 关闭调试，用本地 Android 调试密钥签名，适合个人测试，不用于商店发布。请保留该密钥以便覆盖升级。Vite 直接输出到 `web/android/app/src/main/assets/public/`，不覆盖 `web/dist/`。Gradle 直接打包 Capacitor 运行时，无需 CLI 或 `cap sync`。Web 更新后需重新打包。使用 Android 8 及以上系统，并更新 Android System WebView。

1. 在电脑配置[手机可达的监听地址](../docs/configuration.zh-CN.md#私网直连)，执行 `bin/mogud --pair`。不可信网络使用 `wss://`。APK 仅允许对回环和私网 IPv4 字面地址（10/8、172.16/12、192.168/16）使用 `ws://`，通信仍经 Noise 加密。手机的回环地址**不是**电脑。
2. 在 Mogu 点「扫码配对」（需要相机权限，在设备上解码），也可粘贴链接，或输入地址和 PIN。核对目标后点「配对」，仅在两端六位校验码一致时在电脑上批准。
3. 配对凭据按 daemon 保存在本机。返回键关闭当前面板或最小化应用。回到前台会检查连接，不含后台保活或系统推送。

#### 设计令牌

使用 [`src/styles/theme.css`](src/styles/theme.css) 的 Tailwind 语义工具类而非硬编码颜色：`bg-bg`（页底）、`bg-panel`/`bg-surface`/`bg-elevated`（层级）、`border-line`/`text-fg`/`text-muted`（边线与文字）、`text-accent`/`bg-accent` + `text-on-accent`（链接与主按钮）、`bg-user`（用户消息）、`bg-selected` + `text-selected-fg`（选中行）、`text-danger`/`text-warning`/`text-success`（状态）、`text-task-check`（已完成待办绿勾）以及 `bg-code` + `font-mono`（代码）。[`src/styles/palettes.ts`](src/styles/palettes.ts) 提供各主题色值：`data-theme` 存用户偏好，`data-palette` 决定实际生效色板（含单个预览）。
