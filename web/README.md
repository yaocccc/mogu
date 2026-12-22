# Mogu Web

[简体中文](#简体中文) · [Documentation](../README.md#documentation) · [Use](#use) · [Sessions](#routed-sessions) · [Develop](#develop)

Mogu Web is a Vue 3, Tailwind CSS v4, TypeScript and Vite client. It connects to an already-running `mogud` over the [public protocol](../docs/protocol.md). It does not read daemon files or start backend processes.

[▶ Watch the Mogu demo](../README.md#demo) · 15 seconds · Simulated session

## Use

Start [`mogud`](../README.md#build-and-run) separately. Use a checkout matching its version. With [Node.js and npm](../CONTRIBUTING.md#web-client) installed, run these commands from `web/`:

```sh
npm ci
npm run dev
```

Open the URL Vite prints (normally `http://127.0.0.1:5174/`). To deploy, run `npm run build` and serve only `dist/` on a separate port from the daemon. Use `npm run preview` to preview the build locally. When upgrading, rebuild the page alongside the daemon and migrate older Lua scripts using the [current examples](../examples/plugins). The page and the daemon can run on different hosts; no daemon address is needed at build time.

### Pair a browser

1. Open another terminal on the daemon host. Run `bin/mogud --pair` from the repository root (not `web/`), or `mogud --pair` from any directory if installed on `PATH`. Even a browser on that host needs its own pairing. Use `--web-url` to make the generated link and QR code open the Web page instead of pointing directly to the daemon. See [pairing options](../docs/guide.md#pairing).
2. In Mogu Web, choose **Add daemon**. Paste the link or enter the daemon address and seven-digit PIN, then name this device. A pairing link only fills the form; verify the daemon address before submitting. The browser removes the pairing fragment from the page URL and ignores old token links.
3. Compare the six-digit check code on the page and the daemon host. Approve that code on the host only if they match. The page saves its device credential and goes straight to the paired workspace. The browser strips any pairing query or fragment before connecting to the daemon.
4. In **Set up a project**, check the path on the daemon host and the project name, then choose **Create project**. If projects already exist, select one in the sidebar.
5. Choose **New session**, select a model with `/model`, and send “Reply with hello without using tools.” The first send creates the session and may incur charges.

On a phone, scan a QR code containing the Web page link with the system camera. The in-page scanner requires a secure context, camera access and `BarcodeDetector`; it processes video on-device and stops after reading a code or closing. If unavailable, paste the link or enter the address and PIN manually.

**Choose a safe connection.** Use HTTPS for the page and `wss://` to a trusted TLS proxy across untrusted networks. An HTTPS page accepts `ws://` only for `localhost` or a literal loopback IP, for example through an [SSH tunnel](../docs/guide.md#ssh-tunnel). An HTTP page can also connect to remote `ws://`. The daemon WebSockets use [Noise encryption](../docs/protocol.md#transport-encryption) even without TLS, but that does not protect the HTML or scripts received over `http://`. Use an HTTP page only on a trusted network or via a local tunnel.

**Manage access.** A paired browser can run tools with the daemon user's privileges. Pair only on a trusted browser and device. The browser never receives the master token and does not fall back to plaintext transport. New device credentials are bound to the daemon address and saved in `localStorage` for the page's origin. If persistent storage is blocked, the page warns you and falls back to tab-only `sessionStorage` if available. If both are blocked, allow browser storage and pair again. Legacy tab-only credentials are not promoted, and older credentials without an address require re-pairing. Upgrading from the old transport requires upgrading the page and daemon together; saved credentials can still be used on the same origin and address.

Changing the address requires pairing again. Removing a daemon from the switcher forgets its local pairing; `mogud pair revoke ID` on the daemon host revokes access. A failed connection never removes the saved credential. Close code `4401` is a hint of credential rejection, not a reason to forget it; the unauthenticated `/healthz` check after a failed connection only tests HTTP reachability. The page's Content Security Policy blocks inline scripts, remote images and fonts.

## What it does

### Switch daemons and find sessions

- Use the daemon switcher in the sidebar or `/daemon [name]` to change the workspace. The switcher shows connection status and running or waiting sessions, and briefly probes saved daemons when open (about every ten seconds while visible). You can edit, re-pair or remove a saved daemon. Reload returns to the last successfully connected daemon whose credential is still available.
- **RECENTS** shows the selected project's history, with forks and live status. It shows five rows by default and scrolls independently of the rest of the sidebar. Click **Load more** to reveal the rest of the first page, then fetch 20 at a time. After expanding, choose **Show less** on the right to return to five rows. On the last page it replaces **Load more** on the left. Running and waiting sessions stay in view even if the daemon exposes no file path. For a saved session, the header menu copies its public file path when available, otherwise its logical session ID. Open a cold session to read it without starting a writer. The project picker supports directory completion, pinning, renaming and deletion. In narrow windows it is in the sidebar drawer, which stays open when you switch projects. Long-press a recent session, project or sidebar task to open its actions.
- **ACTIVE** groups sessions by daemon. On startup, each followed daemon's visible running (including starting) and waiting sessions are merged with validated local entries across projects, newest activity first. After that, newly opened, created or discovered sessions go to the top of their group. Activity does not move existing rows. If several daemons are represented, rows are labeled with the host or daemon name. Viewing a row from another daemon keeps the current workspace, expanded RECENTS pages and scroll position when the history is unchanged. Sending, answering and stopping always go to that session's daemon. A spinner, `?` or green check to the right of the title indicates a running, waiting or finished-away session. Viewing a completed session clears its check. Both lists can be folded.
- The ACTIVE cache in this browser's localStorage keeps only Mogu session IDs and activity times, up to 200 per daemon URL. It is never written to the daemon. Deleted, archived or hidden sessions are removed; if validation fails, unverified entries stay cached but are not shown. The cache limit does not limit live work.
- Click **×** to remove a row from ACTIVE and its cache without stopping the task or deleting drafts or history. On this page, a new question or approval can bring back a summary without taking focus. Reloading shows tasks still running or waiting again. Beyond eight background subscriptions, newly discovered tasks use live summaries until opened. When closing the viewed session, the app chooses a neighbor on that daemon or returns to a new draft in the workspace. Idle background subscriptions are released after five minutes or sooner when more than eight background views are loaded; select the row to subscribe again.
- A fresh page starts on **Home**, the selected project's dashboard without a composer. Changing projects keeps Home open. Use the two rows below the project picker (in the drawer on phones): **+ New session** focuses the project draft, and **Home** returns without discarding drafts or stopping tasks. A dot beside **New session** marks unsent text or images in the selected project’s draft. Click the project name in a draft to choose or add a project in a centered dialog, even on phones. Selecting a project focuses its draft without sending anything. Escape cancels the picker. Closing the last conversation returns to Home.
- Reload restores Home, the project draft or the viewed session by Mogu session ID when available. Other cached idle sessions load only when selected. After a daemon restart the app reconnects with backoff and reopens sessions by `logicalId`. If an unbound session disappears, unsent text goes to New session; unresolved operations are checked separately and are never resent. To see a saved daemon's running and waiting sessions after loading the page, enable **Follow active sessions on startup**. This is off by default and needs a persistent pairing. The background lookup does not switch workspaces; Disconnect ends background connections until the next load. It does not affect the TUI.

### Write, read and answer

- Select a row marked `?` in Active to open a conversation awaiting input or approval.
- In **Settings → Plugins**, compare running and file versions and reload one enabled plugin when supported.
- Codex `fileChange` cards show per-file changes and the outcome. Choose **View** for the complete diff. Unknown Codex history items remain visible with a safe type tag and position.
- With the [shared Todo example](../docs/guide.md#shared-todo-list), enter `/todo Write tests` and tap the row on the Dashboard or in the sidebar drawer. Completed tasks stay in place with dimmed text, a blue check in the sidebar, and a green checkbox with struck-through text on the Dashboard. Tap again to reopen. To delete one task, hover or focus the row and click **×**. In narrow windows long-press a task in the drawer and choose **Delete task** or **×** on the Dashboard. The `TODO` header shows the completed count out of the total. `/todo_clear done` removes checked tasks. `/todo_clear` immediately clears the entire list for all clients of that daemon.
- **New session** keeps a draft per project; the first send creates the session. Each existing session also has its own draft. Type `/` for commands or `@` for project-file completion (file names rank before paths). Paste, drop or attach PNG, JPEG, GIF or WebP images, up to 8 MiB total. Unsent text survives a reload subject to browser storage limits. Attachments stay in page memory only. On startup the page requests deletion of the old `mogu-input-images` IndexedDB database.
- Scroll up to load earlier history or choose **Latest** to follow the conversation again. History starts with up to 64 KiB of recent items; the browser prefetches up to 256 KiB or 256 older items near the top and loads deferred large items individually. The header stays quiet during routine resubscriptions. Choose **Retry sync** to reload a failed subscription without sending input. Markdown code blocks have syntax highlighting and a **Copy** button that stays visible at the top right as you scroll horizontally. Collapsed tool cards shorten lines longer than 8,192 UTF-16 code units in text previews only. Open the details to read the full text. With [worker.lua](../examples/plugins/worker.lua), select a task row to load its Inspector with up to five recent activities. The original tool details remain accessible. Esc or Back leaves details. The current or last run's statistics sit above the composer.
- Answer approvals and questions at the end of the conversation. You can switch sessions and return to a partially filled answer; time limits still apply. The first answer from any client wins. Cards are disabled while disconnected. Codex **Trust (directory)** applies to supported approvals for the exact working directory shown, not its subdirectories; it does not sandbox the action or answer ordinary questions. See [how to revoke trust](../docs/guide.md#mogudjson).
- Use `/fork` or **Fork from here** on a message to open a branch without changing the source or its draft. Compatible sessions from the first Pi instance keep history through the selected reply. Codex keeps the complete selected turn and requires native `thread/fork` with `lastTurnId`.

### Preview files in assistant replies

Ask the assistant to use a Markdown link such as `[label](screens/output.html)`, an image reference such as `![chart](screens/chart.png)`, or a path alone in inline code. Simple bare paths also work. Only assistant replies in the active, subscribed, ready, non-read-only session get preview buttons. User messages, thinking, tool output and code blocks do not. External links work as before. The TUI is unchanged.

Only a click requests the file from the daemon; the browser never reads the host filesystem directly. Use a file under the session working directory, without `..`, hidden components or symlinks. PNG, JPEG, GIF and WebP can be up to 8 MiB each; SVG and HTML (`.htm` or `.html`) up to 1 MiB each. SVG displays as an image. For an isolated, static HTML preview, inline styles and embed images: scripts cannot run and neither network resources nor neighboring files load. See [protocol limits and errors](../docs/protocol.md#assistant-file-previews).

### Archive, restore or delete

Open `/resume` and choose **Archived** to find archived sessions across all projects. On supported daemons, separate backend groups list sessions by their original backend, not their current model choice. Tab / Shift+Tab switches groups without clearing the filter. Select an archived row to restore and open it, or use **⋯** (Shift+F10) to restore without opening. The menu also offers Archive, Rename and Delete where supported.

Archiving retains native history and the draft. Permanent deletion clears native history and the saved draft for that daemon, including one saved by another page in the same browser. For Codex sessions a confirmation covers all native members and Codex-created descendant threads. If the backend cannot delete natively, the app separately asks before archiving instead. After a partial or unknown result, check remaining members and native history before retrying. **Clear** in Archived permanently deletes supported archived sessions across all projects after confirmation, including rows outside the search filter; restored sessions are skipped.

### Adjust the page

- Open `/setting`, then choose **Appearance**, **Sidebar**, **Dashboard**, **Plugins** or **Connection**. Changes save immediately. Language changes the interface, not messages, tool output, paths or commands. Appearance also controls the theme, content width (760, 900 or 1200 pixels) and whether thinking appears in transcripts. Hiding thinking does not change the model's thinking level.
- **Settings → Sidebar** controls the side and order of sections. Drag a grip or use the up and down keys. Sections above the movable divider align to the top; those below it align to the bottom. New modules appear last, below the divider. This browser remembers each position even while a module is unavailable.
- Resize the sidebar or details pane by dragging the edge or using Left / Right on its handle. Double-click or press Enter on the handle to reset it. Layout follows the window width, not the device. On desktop the editor moves above the controls when text wraps or space runs short. Below 48rem the editor stays above the attachment, model and action buttons, even when it loses focus. Longer drafts grow upward, then scroll inside the editor. Long backend and model names wrap inside the model button. While a task runs, the phone shows its metrics and keeps Stop and Send; Send steers the current turn when available, without a separate Next turn button. Below 48rem (normally 768px), the sidebar becomes a drawer. Swipe from the middle of the screen to open the drawer: right for a left sidebar, left for a right sidebar. Swipe the other way to close it. Tap the session title and chevron to open the menu, including **New session**. Click or tap the context usage on the right to open **Context**. The daemon selects the [command bound to this control](../docs/guide.md#command-panels-and-snapshots) (`header.ctx_stat`). If no command is bound or it fails, you see the session’s token counts. Your draft stays intact. The Git branch and available added/deleted line counts follow the context usage on both phones and desktops. At 48rem and above, the menu trigger also shows the directory. Below 64rem, details open over the conversation instead of beside it.
- The Dashboard appears only on Home, not in drafts or empty conversations. Use the sidebar gear for settings on Home. Reorder or hide its activity, Git, usage and plugin widgets, or edit the welcome text. Plugins can keep summaries on the Dashboard and in the sidebar. Meters are content blocks, not separate Dashboard entries. In **Settings → Plugins** → **Todo**, choose **Show on Dashboard** and **Show in sidebar** independently. The Dashboard switch is shared between the two pages. These choices only affect this browser. Enabling plugins affects all clients of that daemon.
- In **Settings → Plan quota**, enable built-in quota (off by default) and choose sources for all clients of this daemon. The daemon discovers sources from reports and keeps disabled entries available to re-enable. The browser never polls providers directly. The sidebar footer and Dashboard `QUOTA` card show weekly percentages remaining, with other windows and balances in the details. Hiding the card affects only this browser.
- `/reload` reloads plugins and hot settings on the viewed conversation's daemon; `/help` lists this client's commands and keys.

### Routed sessions

When the catalog lists several backends, the model button shows the selected one at the far left; a single backend is not named. Then come the speed indicator, model and thinking level. One lightning bolt means Fast and two mean Ultrafast. Hover for full names and any difference between the current and next turn. Click to edit. In `/model` (or Ctrl+L if the browser allows it), use Tab / Shift+Tab or, in the model list, Left / Right to cycle backend groups; the group is remembered and never changes the model. Up / Down also reach the Thinking and Fastmode rows, where Left / Right adjust only that row. Thinking is a stepped slider you can click or drag; click a Fastmode option. Space applies and keeps the panel open, Enter applies and closes, Esc only closes. The panel shows the active and next selections separately when they differ. Thinking preferences are restored for each daemon, backend instance, provider and model; without a preference the browser tries `high`, `medium`, then `xhigh` if supported. When the active route offers native Codex speeds, the saved choice applies only to `next`; `auto` clears it.

The model choice is local to this view. Sending on the same instance continues the current session; sending on another creates a new native session, even on a return trip. Only the sending view follows. The target's first ordinary user message can contain an excerpt of public conversation text, including sensitive code or other material. Earlier images, tool output and private reasoning are excluded. The original stays in RECENTS. Codex may ask for approval in the new session before it acknowledges the first message. A changed route during a run queues the turn; cancelling before dispatch prevents the handoff. See [backend choice and privacy](../docs/guide.md#choosing-backends).

If another browser page has saved a new project draft while session creation was pending, Mogu keeps the recovered text separately. In the same project, choose **New session** and then **Review earlier creation** to find it.

Use **Check receipt** if a submit or session creation has an unknown outcome. If no receipt turns up, **Retrieve input without sending** returns the local copy to the draft. Check native history before retrying. Only definite pre-delivery failure restores text and any available attachment bytes automatically; a failed or interrupted turn after delivery does not prove that the input went unsent. Acknowledging uncertainty ends waiting, not the daemon's history check. Creation can be reviewed separately from a blank draft, and a previous receipt lookup does not delay a new explicit submit on an already-bound session. See [recovery steps](../docs/guide.md#the-message-ended-but-writes-are-still-blocked).

### Differences from the terminal client

| Task | Browser controls |
| --- | --- |
| Send or add a line | In **Settings → Appearance**, set **Enter key** to **Send** or **New line** for this browser. Defaults: send on desktop, new line on a touch phone (including landscape). This preference does not affect the **Send** button. Shift+Enter or Ctrl+J adds a line. Enter does not send during IME composition. |
| Send during a run | If you change the route or thinking level, Send requests the next turn. Otherwise it uses the first option the daemon offers in this order: `steer`, `next`, `followUp`. If none is available, your draft stays unsent. Alt+Enter requests `next` only, which the daemon must offer if your settings are unchanged. Cancel or Alt+Up takes back unsent queue entries only. |
| Stop or recall | Esc dismisses an open layer or completion list; in the composer it stops a run when there is nothing to dismiss. In an empty composer, Up recalls sent messages for this session; Down walks forward to the empty input. An open completion list takes precedence; editing a recalled item returns the arrows to normal caret movement. |
| Change views | Choose an ACTIVE row instead of a terminal tab. Closing a view unsubscribes; it does not stop its task. |
| Copy and open links | Browser text selection and clipboard; thin scroll indicators overlay the content without taking up space. Session search keeps its indicator visible, while the sidebar and transcript hide theirs three seconds after scrolling stops; external Markdown links open in a new browser tab. Supported project files [open in a preview](#preview-files-in-assistant-replies). No OSC 52, `$EDITOR` integration or embedded terminal. |

## Develop

Check the [Node.js and browser requirements](../CONTRIBUTING.md#web-client), then run `npm ci` in `web/`. Use the same directory for the commands below.

```sh
npm test
npm run typecheck                 # Types only; skip if running build
npm run build                     # Type check and build
npm run e2e                       # All browser specs
MOGU_E2E_SHOTS=0 npm run e2e       # Same tests, no PNG screenshots
npm run e2e -- e2e/smoke.spec.mjs  # Selected files, serially
MOGU_E2E_JOBS=1 npm run e2e        # All specs, serially
bash scripts/e2e.sh --routes      # Only multi-backend browser tests
```

The [E2E runner](scripts/e2e.sh) uses isolated daemons, browser profiles and fake backends. When selecting files, run `context.spec.mjs`, `codex-live.spec.mjs` and the multi-backend suite separately. Each needs its own sandbox. Tests do not use real models, logins, Worker extensions, quota accounts or remote `wss://` connections.

- If Playwright has no cached Chromium, set `MOGU_CHROMIUM` to a local executable.
- Set `MOGU_CPUS=4` or `MOGU_CPUS=all` for Vitest or E2E. Use `MOGU_E2E_JOBS` (1–8) to limit concurrent suites.
- During iteration, run only affected specs (`npm run e2e -- e2e/<name>.spec.mjs`) or `make test-changed E2E=1` from the repository root; reserve full `npm run e2e` for merge candidates. Set `MOGU_STRESS=1` for heavy history/archive runs and `MOGU_BENCH=1` for `transcript-bench`.
- Failed suites keep diagnostics and screenshots (`shots/`) under the printed path. Use `MOGU_KEEP_E2E=1 npm run e2e` to keep successful sandboxes too.

Keep feature directories independent, reuse shared UI and translation helpers, and sanitize agent content before rendering. Update Web types alongside [public protocol](../docs/protocol.md) changes.

### Design tokens

Use the Tailwind utilities defined in [`src/styles/theme.css`](src/styles/theme.css), not hard-coded colors. Use `bg-bg` for the page and `bg-panel`, `bg-surface` or `bg-elevated` for layered UI. Pair these with `border-line`, `text-fg` and `text-muted` for borders, content and secondary text. Use `text-accent` for links and `bg-accent` with `text-on-accent` for primary actions; use `bg-user` for user messages and `bg-selected` with `text-selected-fg` for selected rows. Use semantic status colors (`text-danger`, `text-warning`, `text-success`) and `text-task-check` for the green checkbox on completed tasks. Use `bg-code` and `font-mono` for code. [`palettes.ts`](src/styles/palettes.ts) supplies color values per theme; `data-theme` is the preference, and `data-palette` selects the effective colors, including for individual previews.

---

## 简体中文

[项目文档](../README.zh-CN.md#文档) · [启动与配对](#启动与配对) · [会话与输入](#会话与输入) · [开发与验证](#开发与验证)

Mogu Web 使用 Vue 3、Tailwind CSS v4、TypeScript 和 Vite，通过[公开协议](../docs/protocol.zh-CN.md)连接已运行的 `mogud`，不读取 daemon 文件，也不启动后端。

[▶ 观看 Mogu 英文演示](../README.zh-CN.md#demo) · 15 秒 · 模拟会话

### 启动与配对

1. 按[构建与运行](../README.zh-CN.md#构建与运行)启动 `mogud`，使用与其版本一致的源码。安装 [Node.js 和 npm](../CONTRIBUTING.zh-CN.md#web-客户端)，在 `web/` 中执行 `npm ci`、`npm run dev`，打开 Vite 显示的地址（通常是 `http://127.0.0.1:5174/`）。部署时执行 `npm run build`，在与 daemon 不同的端口只提供 `dist/`；本机可用 `npm run preview` 预览。升级 daemon 时同步重新构建网页，并对照[当前示例](../examples/plugins)迁移旧 Lua 脚本。构建时无须指定 daemon 地址。
2. 在 daemon 主机另开终端，从仓库根目录（不是 `web/`）运行 `bin/mogud --pair`。若 `mogud` 已在 `PATH` 中，可在任意目录运行 `mogud --pair`。本机浏览器也需要独立配对。用 `--web-url` 可让链接和二维码打开 Web 页面，而不是直接指向 daemon。见[配对选项](../docs/guide.zh-CN.md#配对)。
3. 在网页选择「添加 daemon」，粘贴链接或填写地址与 7 位 PIN，再输入设备名。链接只预填表单；提交前核对 daemon 地址。页面会清除地址栏中的配对片段，不接受旧 token 链接。
4. 对比网页与主机显示的 6 位校验码，一致时在主机输入该码批准。页面保存设备凭据后直接进入该工作区。连接时不会把链接中的配对查询参数或片段发给 daemon。
5. 在「设置项目」中核对 daemon 主机上的路径和项目名，点击「创建项目」。已有项目时，直接在侧栏选择。
6. 点击「新会话」，用 `/model` 选择模型，发送「只回复你好，不要使用工具」。首次发送才创建会话，请求可能计费。

手机可用系统相机扫描带 Web 页面链接的二维码。网页内扫码需要安全上下文、相机权限及 `BarcodeDetector`，识别只在本机进行，读到码或关闭后停止摄像头。不支持时可粘贴链接，或手动填写地址与 PIN。

**连接与权限。** 跨不可信网络请用 HTTPS 提供页面，并以 `wss://` 连接可信 TLS 代理。HTTPS 页面仅可对 `localhost` 或回环 IP 使用 `ws://`，例如经 [SSH 隧道](../docs/guide.zh-CN.md#ssh-隧道)。HTTP 页面可连接远程 `ws://`；WebSocket 即使不走 TLS 也有 [Noise 加密](../docs/protocol.zh-CN.md#传输加密)，但经 `http://` 加载的 HTML 和脚本不受保护。只在可信网络内或经本机隧道使用 HTTP 页面。配对浏览器能以 daemon 用户的权限运行工具，只在可信设备上配对；网页不会收到主 token，也不会回退到明文传输。

**凭据管理。** 新凭据按 daemon 地址绑定，保存在当前页面来源的 `localStorage`；无法持久保存时会提示，若允许则改用仅当前标签页有效的 `sessionStorage`。两种存储均不可用时，请允许浏览器存储并重新配对。旧版标签页凭据不会转存，未绑定地址的需要重新配对。旧传输升级要同时更新页面与 daemon；同一来源与地址可沿用已保存凭据。更改地址要重新配对，移除本地条目不等于撤销，须在主机执行 `mogud pair revoke ID` 才能收回权限。连接失败不会删除凭据；`4401` 只是凭据可能未被接受的提示，无凭据的 `/healthz` 只检查 HTTP 是否可达。页面的内容安全策略禁止内联脚本、远程图片及字体。

### 会话与输入

#### 切换 daemon 和找会话

- 用侧栏下方的切换器或 `/daemon [名称]` 切换工作区。面板显示状态、运行和待答会话，打开后可见期间约每十秒短连检查。可以改名、重新配对或移除条目。刷新后优先连接凭据仍可用的上次成功连接地址。
- **最近**列出当前项目的历史、分支和运行状态，默认显示 5 条，列表独立滚动，不带动侧栏其他区域。点击「加载更多」先显示第一页的其余会话，之后每次追加 20 条。展开后可随时点击右侧「收起」回到 5 条；全部加载后，只在左侧显示带上箭头的「收起」。运行中及待答会话保持可见。打开冷会话只读历史，不启动写者。项目选择器支持路径补全、置顶、改名和删除；窄窗口下切换项目后，侧栏抽屉仍会展开。长按最近会话、项目或侧栏待办项可打开操作菜单。
- **活跃**按 daemon 分组。启动时，每台关注的 daemon 上跨项目可见的运行中（含启动中）、待答或待审批会话与校验通过的本地缓存合并，按最近活动时间从新到旧排列。之后新打开、新建或新发现的会话插到组内顶部，已有会话不随活动重排。跨 daemon 时显示主机名。查看其他 daemon 的会话时保留当前工作区。历史没有变化时，「最近」会保留已展开的页面和滚动位置。发送、作答和停止始终发往会话所属的 daemon。标题右侧的转圈、`?` 和绿色勾分别表示运行、待答及离开后完成，查看会话会清除绿色勾。两个列表都可折叠。
- 「活跃」缓存只在当前浏览器的 localStorage 中保存 Mogu 会话 ID 与活动时间，按 daemon URL 分开，每台最多 200 条，不写入 daemon。已删除、归档或隐藏的会话会移除；校验失败时保留缓存但不显示未校验的行。缓存上限不限制运行中或待答的会话数量。
- 点击 **×** 从列表和缓存移除该项，不停止任务，也不删除历史或草稿。本页内，任务出现新的问题或审批请求时会以摘要提醒，不抢焦点。刷新后仍在运行或待答的任务会再次出现。后台已有八个订阅时，新发现的任务先显示实时摘要，打开后才加载会话。关闭当前视图时切换到同一 daemon 的相邻会话，没有则回到工作区的新草稿。后台空闲订阅五分钟后释放，后台加载超过八个时可提前释放。再次查看时重新订阅。
- 首次进入显示当前项目的**首页**，没有输入框，切换项目仍在首页。项目选择器下方有两行入口（手机上在侧栏抽屉中）：**＋ 新会话**打开当前项目的草稿并聚焦输入框，**首页**返回仪表盘，不丢弃草稿或停止任务。「新会话」旁的小圆点表示当前项目有未发送的文字或图片。点击草稿中的项目名，在居中弹窗中选择或添加项目，手机上也不必打开抽屉。选择后聚焦对应草稿，不发送内容。按 Esc 取消选择。关闭最后一个会话后返回首页。
- 刷新时尽量恢复首页、项目草稿或按 Mogu 会话 ID 重新打开上次查看的会话，缓存中的其他空闲会话只在选中后加载。daemon 重启后会退避重连，按 `logicalId` 重开会话。未绑定会话消失后，未发送文字回到新草稿；未决操作单独核对，不自动重发。若要在加载页面后关注某台 daemon 的运行和待答会话，在编辑中开启「启动时关注活跃会话」。它默认关闭，依赖持久配对，不切换工作区；断开后本次页面停止后台连接，TUI 不受影响。

#### 写消息与选择模型

| 操作 | 浏览器按键 |
| --- | --- |
| 发送或换行 | 在「设置 → 外观 → 回车行为」选择发送或换行，保存在当前浏览器。默认电脑端发送，手机触控键盘换行（含横屏）。此设置不影响「发送」按钮。Shift+Enter 或 Ctrl+J 换行。输入法组字时不提交。 |
| 运行中发送 | 更改路由或思考级别后，发送会请求下一轮。否则按 `steer`、`next`、`followUp` 的顺序选择 daemon 允许的第一项；均不可用时保留草稿，不发送。Alt+Enter 只请求 `next`；未更改上述设置时，须由 daemon 明确允许。取消或 Alt+↑ 仅取回尚未发送的队列输入。 |
| 停止或回溯 | Esc 可关闭浮层或补全列表；在输入框中，无内容需要关闭时可停止运行。空输入框按 ↑ 回溯该会话的发送记录，↓ 返回直至空白；补全优先使用方向键，编辑回溯内容后恢复光标移动。 |

每个项目的新会话和已有会话各有草稿，首次发送才创建新会话。输入 `/` 找命令，`@` 补全项目文件（文件名优先）。可粘贴、拖放或附加 PNG、JPEG、GIF、WebP，合计最多 8 MiB。浏览器存储空间足够时，刷新页面可保留未发送的文字。图片只留在页面内存中，刷新后无法找回。页面启动时会请求删除旧版 IndexedDB 图片库 `mogu-input-images`。

模型目录包含多个后端时，模型按钮最左侧显示所选后端名；只有一个后端时不显示。后面依次是速度标记、模型和思考档位。单闪电表示 fast，双闪电表示 ultrafast。悬停可查看完整名称和当前轮与下轮的差异，点击即可调整。在 `/model`（浏览器放行时也可按 Ctrl+L）中，用 Tab / Shift+Tab 或在模型列表按 ←→ 循环切换后端分组；分组会被记住，不改变模型。↑↓ 也可移到 Thinking 与 Fastmode 行，在行上 ←→ 只调整该行。Thinking 为分档滑条，可点击或拖动；Fastmode 点选。Space 应用并留在面板，Enter 应用并关闭，Esc 只关闭。当前与下轮选项不同时分别显示。思考档位按 daemon、实例、提供方和模型恢复；没有偏好时依次尝试支持的 `high`、`medium`、`xhigh`。原生 Codex 速度仅对仍支持该档位的 `next` 生效，`auto` 清除偏好。

模型选择只影响此视图。同实例继续原会话，跨实例或切回时创建独立会话，只有发起视图跟随。目标收到的第一条普通用户消息可能包含公开对话节选及敏感代码，不复制旧图片、工具输出或内部推理。原会话仍在「最近」。Codex 可能在确认收到首条消息前，先在新会话中请求审批。运行中切换路由会把输入排到下一轮，派发前撤销可阻止交接。见[后端与隐私](../docs/guide.zh-CN.md#选择后端)。

等待创建会话期间，若其他页面保存了同项目的新草稿，恢复的原稿会单独保留。进入该项目的「新会话」，点「核对之前的创建请求」即可查看。

创建或发送结果不明时，按原操作 ID 查询回执。未找到时可「取回输入，不发送」，先查原生历史。只有确认写入前失效才自动恢复文本与仍在内存中的附件；送达后的失败或中断不代表未送达。确认知悉仅结束等待，不会结束 daemon 的历史检查。未决创建可独立查询，不必阻止编辑新草稿；已绑定会话不会因上一笔回执查询而延迟新的明确提交。见[恢复步骤](../docs/guide.zh-CN.md#消息结束后仍提示写入被阻止怎么办)。

#### 预览助手回复中的文件

可让助手使用 Markdown 链接 `[label](screens/output.html)`、图片引用 `![chart](screens/chart.png)`，或在行内代码中单独写路径。简单的纯文本路径也能识别。只有当前已订阅、就绪且非只读的会话中，助手回复里的这些引用才会显示预览按钮。用户消息、思考过程、工具输出和代码块不提供预览。外部链接行为不变。TUI 不变。

点击后才向 daemon 请求文件，浏览器不直接读取 daemon 主机文件系统。请使用会话工作目录内的文件，路径中不要包含 `..`、隐藏文件或目录、符号链接。PNG、JPEG、GIF、WebP 每个最多 8 MiB，SVG 和 HTML（`.htm` 或 `.html`）每个最多 1 MiB。SVG 按图片显示。HTML 在隔离环境中静态展示，不执行脚本、不联网、不加载关联的本地文件，建议内联样式并嵌入图片。详见[协议限制与错误](../docs/protocol.zh-CN.md#助手回复中的文件预览)。

#### 归档、恢复或删除

用 `/resume` 打开恢复列表，在「已归档」中跨项目查看。支持按实例分组时，以会话创建时的后端为准，不看当前模型；Tab / Shift+Tab 切换分组时保留搜索。选择归档行会恢复并打开，或用 **⋯**（Shift+F10）仅恢复。菜单还可归档、改名或删除（取决于后端能力）。

归档保留原生历史和草稿。永久删除会清除原生历史和该 daemon 对应的草稿，包括同一浏览器内其他页面已保存的草稿。删除 Codex 会话的确认涵盖全部原生成员和 Codex 派生子线程。不支持永久删除时，浏览器会另外询问是否改为归档。部分删除或结果不明时，先核对剩余成员和历史。「已归档」中的「清空」会在确认后永久删除所有项目中受支持的归档会话，包括搜索未匹配的会话；已恢复的会话会跳过。

### 阅读与设置

- 点击「活跃」中标有 `?` 的会话，即可查看等待输入或审批的请求。
- 支持单独重载的 daemon 可在「设置 → 插件」核对运行版本和文件版本并重载一个已启用的插件。
- Codex `fileChange` 卡片按文件显示变更与执行结果，打开详情可查看完整差异。未知历史条目逐条保留，附带可安全显示的类型和位置。
- 在 daemon 上启用[共享待办 Todo](../docs/guide.zh-CN.md#共享待办-todo) 后，输入 `/todo 补充测试`，点击首页或侧栏抽屉里的任务行即可完成。已完成项留在原位，文字变暗；侧栏显示蓝色勾号，首页显示绿色复选框和删除线。再点一次可恢复为未完成。悬停或聚焦后点击行尾的 **×** 可删除单项。窄窗口下长按抽屉里的任务并选择 **删除任务**，首页仍用 **×**。分组标题旁显示已完成数和总数。`/todo_clear done` 只清理已完成项，`/todo_clear` 立即清空该 daemon 所有客户端共享的清单。
- 向上滚动加载早期历史，点「最新」回到末尾。首屏历史最多 64 KiB；靠近顶端时预取最多 256 KiB 或 256 条旧条目，大条目按需逐条加载。后台重新订阅时顶栏不显示同步动画。同步失败时可点「重新同步」，不会重发输入。流式 Markdown 代码块支持语法高亮，右上角的「复制」按钮始终可见，横向滚动时也能点击。收起的工具卡片只在文本预览中截短超过 8192 个 UTF-16 码元的单行。打开详情可查看全文。使用 [worker.lua](../examples/plugins/worker.lua) 时，点任务行按需加载 Inspector，查看最近最多五条活动。原始工具详情仍可查看。Esc 或「返回」离开详情。当前或上轮统计在输入区上方。
- 输入和审批对话框在对话末尾，可切换会话再返回继续填写，时限仍有效；多个客户端先答先得，断线时禁用。Codex 的目录信任只影响相同工作目录（不含子目录）的受支持审批，不限制操作能影响的路径，也不代答普通问题。见[信任设置与撤销](../docs/guide.zh-CN.md#mogudjson)。
- 用 `/fork` 或「从此轮分叉」打开新分支，不改原会话与草稿。首个 Pi 实例的兼容文件会话保留到所选回复结束；Codex 保留所选完整轮次，需要原生 `thread/fork` 支持 `lastTurnId`。
- 用 `/setting` 打开设置，再选择「外观」「侧栏」「首页」「插件」或「连接」。更改立即保存。语言仅影响界面，不改消息、工具输出、路径和命令。外观可调主题、内容宽度（760、900 或 1200 像素）及是否显示思考过程，不改变模型的思考档位。拖动侧栏或详情的边缘，或聚焦边缘后用 ←→ 调宽，双击或 Enter 恢复默认宽度。
- 在「设置 → 侧栏」选择左右位置，拖动手柄或使用上下方向键调整模块顺序。分隔线也能移动，线上方的模块靠顶，线下方的模块靠底。首次注册的模块排在分隔线下方的末尾。本浏览器会记住各模块的位置，暂时不可用的模块重新出现时恢复原位。
- 布局按窗口宽度切换，不区分设备。电脑端在文字换行或空间不足时展开输入栏。小于 48rem 时，输入栏固定分为上下两排。上排输入文字，下排放置附件、模型和操作按钮，失焦后仍保持两排。长草稿向上扩展，达到高度上限后可在输入区内滚动。较长的后端名和模型名在按钮内换行。运行时由输入栏上方的统计行显示状态，保留停止和发送按钮；支持插话时，发送直接插入当前轮次，不另设「下一轮」按钮。小于 48rem（默认 768px）时，侧栏变为抽屉。从屏幕中间起滑：侧栏在左时向右滑打开，在右时向左滑打开，反向滑动收起。两侧边缘留给系统手势。点击左上角会话名和下拉箭头可打开菜单，包含「新会话」。右上角显示上下文用量、Git 分支和可用的增删行数（绿色 `+`、红色 `−`）。手机和电脑上都可点击上下文用量打开「上下文」窗口。daemon 选择[绑定到此入口的命令](../docs/guide.zh-CN.md#命令面板与快照)（`header.ctx_stat`）。未绑定或执行失败时显示会话的 token 用量。草稿不受影响。达到 48rem 后，左侧还显示目录。小于 64rem 时，详情面板会覆盖对话区，不再并排显示。
- Dashboard 只在首页显示，草稿和空会话不显示。首页可通过侧栏齿轮打开设置，可排序或隐藏活动、Git、用量和插件组件，也可编辑欢迎语。插件摘要可常驻首页和侧栏。仪表是内容块，不是独立的首页设置项。在「设置 → 插件」 → **Todo** 中可分别勾选「在首页显示」「在侧栏显示」。两页共用首页显隐设置，只影响本浏览器。插件启停会影响该 daemon 的所有客户端。
- 在「设置 → 套餐额度」启用内置额度并选择来源，设置对该 daemon 的所有客户端生效。额度默认关闭。daemon 按实际报告列出来源，已停用的条目仍可重新启用。浏览器不直接采集额度。侧栏底栏和首页 `QUOTA` 卡片显示每周剩余百分比，详情中可查看其他周期和余额。隐藏首页卡片只影响本浏览器。
- `/reload` 重载当前对话所属 daemon 的插件与热配置，`/help` 查看命令和按键。
- 浏览器使用原生选区和剪贴板；滚动条浮在内容上，不占空间。会话搜索列表可滚动时常显，侧栏和消息区停滚 3 秒后隐藏，其他区域只短暂显示；Markdown 外链在新标签页打开，支持的项目文件可[在页面内预览](#预览助手回复中的文件)，不会调用本机编辑器。没有终端式标签页、OSC 52 或内嵌终端。

### 开发与验证

先核对 [Node.js 和浏览器要求](../CONTRIBUTING.zh-CN.md#web-客户端)，再在 `web/` 下执行 `npm ci`。用 `npm test` 跑单测，`npm run build` 做类型检查并构建。只查类型时用 `npm run typecheck`。

[E2E 脚本](scripts/e2e.sh)使用独立 daemon、浏览器配置和假后端，不连接真实模型、登录、Worker 扩展、额度账号或远程 `wss://`。用 `npm run e2e` 跑全套，`npm run e2e -- e2e/smoke.spec.mjs` 串行运行指定文件，`bash scripts/e2e.sh --routes` 只跑双后端。指定文件时，`context.spec.mjs`、`codex-live.spec.mjs` 和双后端套件各需独立沙箱，不能与其他文件一起运行。

- 若 Playwright 缓存没有 Chromium，将 `MOGU_CHROMIUM` 指向本机可执行文件。
- 用 `MOGU_CPUS=4` 或 `MOGU_CPUS=all` 调整 Vitest 或 E2E 的 CPU 预算。`MOGU_E2E_JOBS`（1–8）限制并发套件数，设为 1 串行运行全套。
- 日常迭代只跑受影响的用例（`npm run e2e -- e2e/<name>.spec.mjs`）或在仓库根目录跑 `make test-changed E2E=1`，合并前再跑全套 `npm run e2e`。大历史/全量点击归档按需加 `MOGU_STRESS=1`，`transcript-bench` 性能采样按需加 `MOGU_BENCH=1`。
- 失败时在输出路径保留诊断文件和截图（`shots/`）。用 `MOGU_E2E_SHOTS=0` 关闭截图，`MOGU_KEEP_E2E=1 npm run e2e` 也保留成功的沙箱。

保持各功能目录独立，复用公共组件和翻译工具，渲染前净化 agent 输出。修改[公开协议](../docs/protocol.zh-CN.md)时同步更新 Web 类型。

#### 设计令牌

用 [`src/styles/theme.css`](src/styles/theme.css) 中定义的 Tailwind 语义工具类，不写死颜色。`bg-bg` 用于页面底色，`bg-panel`、`bg-surface` 和 `bg-elevated` 用于不同层次；`border-line`、`text-fg` 和 `text-muted` 用于边线、正文和次要文字。链接用 `text-accent`，主按钮用 `bg-accent` 搭配 `text-on-accent`，用户消息用 `bg-user`，选中行用 `bg-selected` 搭配 `text-selected-fg`。状态提示用 `text-danger`、`text-warning` 或 `text-success`，已完成任务的绿色复选框用 `text-task-check`，代码用 `bg-code` 和 `font-mono`。[`palettes.ts`](src/styles/palettes.ts) 提供各主题颜色；`data-theme` 记录偏好，`data-palette` 决定实际颜色，也可用于单个预览区域。
