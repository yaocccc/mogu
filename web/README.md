# Mogu Web

[简体中文](#简体中文) · [Documentation](../README.md#documentation) · [Use](#use) · [Sessions](#sessions-and-controls) · [Develop](#develop)

Mogu Web is a Vue 3, Tailwind CSS v4, TypeScript, and Vite client. It talks to a running `mogud` over the [public protocol](../docs/protocol.md) and never reads daemon files or starts backend processes.

[▶ Watch the Mogu demo](../README.md#demo) · 15 seconds · Simulated session

## Use

Start [`mogud`](../README.md#build-and-run) separately using a matching checkout. With [Node.js and npm](../docs/testing.md#web-tests-and-e2e) installed, run from `web/`:

```sh
npm ci
npm run dev
```

Open the URL Vite prints (normally `http://127.0.0.1:5174/`). To deploy, run `npm run build` and serve only `dist/` on a separate port from the daemon (`npm run preview` previews locally). Rebuild the page when upgrading `mogud`; no daemon URL is needed at build time, and the page and daemon can run on different hosts.

### Pair a browser

1. On the daemon host, run `bin/mogud --pair` from the repository root (not `web/`), or `mogud --pair` if on `PATH`. Even a local browser must pair. Pass `--web-url` so the link and QR open Mogu Web directly; see [pairing and remote access](../docs/configuration.md#pairing-and-remote-access).
2. Choose **Add daemon**, paste the link or enter the address, 7-digit PIN, and device name, and verify the daemon address before submitting. Pairing query/fragment parameters are stripped before connecting.
3. Compare the 6-digit check code on both screens, approve on the daemon host only if they match, select or create a project, then open **New session**, pick a model with `/model`, and send your first prompt (first send creates the session and may incur charges).

- **Phone QR:** Scan the Web link QR with the system camera. The in-page scanner needs a secure context, camera permission, and `BarcodeDetector` (runs on-device and stops after scanning or closing); otherwise paste the link or type the address and PIN.
- **Transport:** Use HTTPS + `wss://` (via a trusted TLS proxy) across untrusted networks. HTTPS pages allow `ws://` only for `localhost`/loopback (e.g., an [SSH tunnel](../docs/configuration.md#ssh-tunnel)). HTTP pages can connect to remote `ws://` (WebSockets still use [Noise encryption](../docs/protocol.md#transport-encryption), but HTTP HTML/JS is unprotected), so use HTTP only on a trusted LAN or local tunnel.
- **Credentials & security:** Paired browsers run tools with the daemon user's privileges, never receive the master token, and never fall back to plaintext. Credentials bind to the daemon address in `localStorage` (falling back to tab-only `sessionStorage` with a warning if persistent storage is blocked). Changing the address requires re-pairing; removing locally forgets it, while `mogud pair revoke ID` on the host revokes access. Connection failures never delete credentials: close code `4401` is only a rejection hint, and unauthenticated `/healthz` only checks HTTP reachability. The page CSP blocks inline scripts, remote images, and remote fonts.

## Sessions and controls

- **Daemons & Home:** Switch workspaces via the sidebar switcher or `/daemon [name]` (probes saved daemons every ~10s while open; reload returns to the last connected daemon with a valid credential). A fresh page opens **Home** (Dashboard, no composer); **+ New session** focuses the single new-session draft for this daemon (a dot marks unsent text/images; click the project name in a draft to switch or add a project), and closing the last conversation returns to Home.
- **RECENTS:** Lists the selected project's history, forks, and live state in an independently scrolling list matching either recorded project or actual working directory (5 rows by default; **Load more** reveals the rest of page 1 then fetches +20 per click; **Show less** returns to 5). Cold sessions open read-only without starting a writer. The project picker supports path completion, pinning, renaming, and deleting; long-press a recent session, project, or sidebar task for actions.
- **ACTIVE:** Groups running/waiting sessions and validated local entries by daemon (labeled by host/daemon name when multiple). `localStorage` caches up to 200 Mogu session IDs and timestamps per daemon URL (never sent to the daemon; does not cap live work). **×** hides a row from ACTIVE and cache without stopping tasks or deleting drafts/history. Up to 8 background subscriptions stay live (newer tasks show summaries until opened) and idle ones release after 5 minutes (or sooner above 8). Enable **Follow active sessions on startup** (off by default, needs persistent pairing, separate from TUI) to watch a saved daemon's active tasks on load. Reload restores Home, draft, or viewed session by Mogu session ID; daemon restarts reconnect with backoff via `logicalId`.
- **Drafts & reading:** **New session** input follows project and worktree changes. Switching projects resets the worktree selection. Each open session keeps its own draft; type `/` for commands or `@` for project files (filenames rank before paths) and paste/drop/attach PNG, JPEG, GIF, or WebP up to 8 MiB total (text persists across reload; attachments stay in memory). History loads up to 64 KiB initially and prefetches up to 256 KiB or 256 older items near the top (**Latest** jumps back; **Retry sync** reloads a failed subscription). Code blocks highlight syntax with a sticky **Copy** button; collapsed tool cards truncate preview lines past 8,192 UTF-16 units (full text in details); Codex `fileChange` cards show per-file diffs (**View** for full diff) and unknown items stay visible safely.
- **Dialogs, fork, Todo & Worker:** Answer approvals and questions at the bottom (partial answers survive session switches; first client wins; disabled while disconnected; **Trust this session** auto-approves eligible requests in that logical session in memory until the daemon restarts and does not sandbox — configure persistent global or per-backend rules in [`mogud.json`](../docs/configuration.md#mogudjson)). Use `/fork` or **Fork from here** to branch a turn without changing the source. Shared Todo renders interactive rows on the Dashboard and sidebar drawer ([Shared Todo list](../docs/plugins.md#shared-todo-list)). With Worker, clicking a task row opens its Inspector on demand while keeping original tool details accessible (`Esc`/Back exits; [Worker and built-in templates](../docs/tool-views.md#worker-and-built-in-templates)).
- **Model panel & routing:** When multiple backends exist, the model button shows backend, speed (`⚡` Fast / `⚡⚡` Ultrafast), model, and thinking level. In a new draft, `/model` (or `Ctrl+L`) cycles backend groups (`Tab`/`Shift+Tab`, `←`/`→`); in an existing session, `/model` stays on the owning backend instance. Adjust Thinking and Fastmode (`Space` applies, `Enter` applies & closes, `Esc` closes), save thinking and speed locally per daemon/instance/provider/model (defaulting `high` → `medium` → `xhigh`), and apply Codex speed to `next` (`auto` clears).
- **Explicit handoff & receipt recovery:** Each logical session stays on one backend instance; cross-instance ordinary sends are rejected. To continue on another backend, run `/handoff` (or **Handoff to backend…** in the header menu) to prepare a read-only sanitized Markdown draft (no prior images, tool output, or private reasoning) in the New session draft (prompting before overwriting existing text) without starting a destination writer or modifying the source session ([Choosing backends](../docs/configuration.md#choosing-backends), [User guide](../docs/guide.md)). For unknown submit outcomes, use **Check receipt** and, if unfound, **Retrieve input without sending** after checking native history (only confirmed pre-delivery failures auto-restore; [Recovery](../docs/configuration.md#recovery)).
- **Archive, restore & delete:** `/resume` → **Archived** lists archived sessions across all projects grouped by original backend (`Tab`/`Shift+Tab` keeps filter). Click restores and opens; **⋯** (`Shift+F10`) restores without opening or archives/renames/deletes. Archiving keeps native history and drafts; permanent Delete removes both across pages for that daemon (Codex confirms all members and descendant threads; offers archive fallback if unsupported). **Clear** permanently deletes all supported archived sessions across projects, including outside the search filter (restored rows are skipped).
- **Responsive layout & header:** Below `48rem` (768px), the sidebar becomes a swipeable drawer (swipe from screen middle to open/close; tap session title + chevron for menu) and the composer locks to two rows (editor above attachment/model/action buttons even when unfocused; during runs shows metrics + Stop/Send). Below `64rem`, details overlay the conversation. Drag or use `←`/`→` on pane edges to resize (double-click/`Enter` resets). Click header context usage to open **Context** (runs `header.ctx_stat` or falls back to token counts; see [Command panels](../docs/plugins.md#command-panels-and-snapshots)) beside the Git branch and `+`/`−` counts (≥`48rem` also shows directory).
- **Settings (`/setting`):** All 7 sections save immediately (plugins can add sections too):
  - **Appearance** (local): language (UI only), theme, content width (`760`/`900`/`1200`px), show thinking, Enter key.
  - **Sidebar** (local): drag/`↑`/`↓` ordering and movable top/bottom divider (remembered even while a module is unavailable).
  - **Dashboard** (local): reorder/hide Home-only activity, Git, usage, and plugin widgets; edit welcome text.
  - **Plan quota** (daemon-wide toggle & sources; local Dashboard hide): enables built-in quota (off by default); the sidebar footer and Dashboard `QUOTA` card show remaining percentages without direct browser polling (see [Plan usage and accounts](../docs/configuration.md#plan-usage-and-accounts)).
  - **Backend tools** (daemon-wide): disable or re-enable per-instance backend tools (including custom exact tool names when supported); applies when a session process starts, not to running processes (see [Backend tool settings](../docs/protocol.md#backend-tool-settings)).
  - **Plugins** (daemon-wide enable/disable & single-plugin reload with running vs file versions; local Dashboard/sidebar visibility toggles).
  - **Connection**: active daemon connection details.

**Built-in slash commands** (precedence: explicit `/plugin:<id>.<cmd>` runs the plugin directly; otherwise built-in Web commands win over plugin commands — qualify colliding or duplicate plugins as `/<id>.<cmd>` — which win over native backend commands):

| Category | Commands |
| --- | --- |
| Session | `/new`, `/resume`, `/name [name]`, `/fork`, `/handoff`, `/archive`, `/delete` |
| Run & model | `/model` (`Ctrl+L`), `/compact [instructions]`, `/abort` |
| Workspace & daemon | `/project`, `/daemon [name]`, `/reload` |
| Client | `/setting`, `/help` |

### Preview files in assistant replies

Assistant replies in active, subscribed, ready, non-read-only sessions add preview buttons to Markdown links, image references, inline-code paths, and simple bare paths (user messages, thinking, tool output, and code blocks do not; external links behave normally).

Files are fetched only on click via `fs.preview` (never direct host reads) and must live under the session working directory without `..`, hidden segments, or symlinks. Limits: **8 MiB** for PNG/JPEG/GIF/WebP; **1 MiB** for SVG (rendered as an image) and HTML (`.htm`/`.html`, sandboxed static preview with no scripts, network, or sibling files — inline styles and embed images). See [protocol limits and errors](../docs/protocol.md#assistant-file-previews).

### Differences from the terminal client

| Task | Browser controls |
| --- | --- |
| Send or new line | **Settings → Appearance → Enter key** (defaults: Send on desktop, New line on touch phones including landscape; **Send** button unaffected). `Shift+Enter` or `Ctrl+J` adds a line; IME composition never submits. |
| Sending | `Enter` and Send always request `next`. `Alt+Enter` requests `steer` only when offered and route and thinking match the active request; otherwise nothing is sent. Use the buttons to cancel pending input or resume the local queue. |
| Stop or recall | `Esc` closes an open layer/completion or stops a run in the composer. In an empty composer, `↑`/`↓` recalls sent session messages (editing resumes normal caret movement). |
| Switch views | Pick an ACTIVE row instead of a terminal tab; closing unsubscribes without stopping the task. |
| Copy & links | Native browser selection/clipboard and overlay scrollbars; external links open in a new tab and supported files [open in preview](#preview-files-in-assistant-replies). No OSC 52 or `$EDITOR`. |

## Develop

Check [Node.js and browser requirements](../docs/testing.md#web-tests-and-e2e), then run `npm ci` in `web/`:

```sh
npm test
npm run typecheck                  # Incremental vue-tsc (--noEmit, tsBuildInfoFile cached)
npm run build                      # Type check and build
npm run e2e                        # All browser specs (pooled Chromium, parallel sandboxes)
MOGU_E2E_SHOTS=0 npm run e2e       # Same tests, no PNG screenshots
npm run e2e -- e2e/smoke.spec.mjs  # Single or selected specs (multi-spec runs concurrently)
MOGU_E2E_JOBS=1 npm run e2e        # All specs, serially
bash scripts/e2e.sh --routes       # Only multi-backend browser tests
```

- **Sandboxed E2E, pooling & isolation:** [`scripts/e2e.sh`](scripts/e2e.sh) builds `mogud`, Vite output, and (when needed) the RPC fixture once — or reuses prebuilt `MOGU_PREBUILT_*` artifacts — launches up to 2 pooled headless Chromium servers ([`e2e/browser-server.mjs`](e2e/browser-server.mjs), or reuses `MOGU_BROWSER_WS`), and runs each suite in an isolated sandbox daemon with fake backends (no real models, logins, Worker extensions, quota accounts, or remote `wss://`). All specs — including `codex-live.spec.mjs`, `multi-backend.spec.mjs` (`--routes`), `context.spec.mjs`, `sidebar.spec.mjs`, `worker.spec.mjs`, `tools.spec.mjs`, `journey.spec.mjs`, `summary.spec.mjs`, and `plugin-actions.spec.mjs` — can be combined freely on the command line: `scripts/e2e.sh` automatically isolates each selected file into its own sandbox and runs them concurrently up to `MOGU_E2E_JOBS` (no solo barrier). Single self-seeding specs (`archive.spec.mjs`, `file-preview.spec.mjs`) skip starting an unused primary `mogud`.
- **Knobs & workflow:** Set `MOGU_CHROMIUM` if Playwright lacks cached Chromium, `MOGU_CPUS=4`/`all` for CPU budget, `MOGU_E2E_JOBS` (`1–8`, auto max `6`) for parallel suites, `MOGU_E2E_SHOTS=0` to skip screenshots, `MOGU_KEEP_E2E=1` to keep passing sandboxes (failures always keep logs and `shots/`), and `MOGU_STRESS=1` for heavy history/archive runs. Iterate with targeted specs or `make test` from the repository root (single-boot [`scripts/vitest-changed.mjs`](scripts/vitest-changed.mjs), scoped `MOGU_BOUNDARY_FILES`, `PLAN=1` to preview, `E2E=0` to skip browser specs); see [Web tests and E2E](../docs/testing.md#web-tests-and-e2e).
- **Boundaries & contracts:** Keep feature directories independent, reuse shared UI/i18n helpers, and sanitize agent output before rendering. Update [`src/protocol/types.ts`](src/protocol/types.ts) alongside [public protocol](../docs/protocol.md) changes and keep [`tests/backend-boundary.test.ts`](tests/backend-boundary.test.ts) and [`tests/contract.test.ts`](tests/contract.test.ts) green.

### Design tokens

Use the Tailwind semantic utilities in [`src/styles/theme.css`](src/styles/theme.css) instead of hard-coded colors: `bg-bg` (page), `bg-panel`/`bg-surface`/`bg-elevated` (layers), `border-line`/`text-fg`/`text-muted` (borders & text), `text-accent`/`bg-accent` + `text-on-accent` (links & primary actions), `bg-user` (user bubbles), `bg-selected` + `text-selected-fg` (selected rows), `text-danger`/`text-warning`/`text-success` (status), `text-task-check` (completed task checkbox), and `bg-code` + `font-mono` (code). [`src/styles/palettes.ts`](src/styles/palettes.ts) supplies per-theme values: `data-theme` stores the preference, and `data-palette` selects effective colors (including individual previews).

---

## 简体中文

[项目文档](../README.zh-CN.md#文档) · [启动与配对](#启动与配对) · [会话与交互](#会话与交互) · [开发与验证](#开发与验证)

Mogu Web 基于 Vue 3、Tailwind CSS v4、TypeScript 与 Vite，通过[公开协议](../docs/protocol.zh-CN.md)连接已运行的 `mogud`，不读取 daemon 文件，也不启动后端进程。

[▶ 观看 Mogu 英文演示](../README.zh-CN.md#demo) · 15 秒 · 模拟会话

### 启动与配对

1. 按[构建与运行](../README.zh-CN.md#构建与运行)单独启动版本一致的 `mogud`。安装 [Node.js 和 npm](../docs/testing.zh-CN.md#web-测试与-e2e) 后，在 `web/` 执行 `npm ci` 与 `npm run dev` 打开 Vite 地址（默认 `http://127.0.0.1:5174/`）。部署时运行 `npm run build`，在与 daemon 不同的端口**仅提供 `dist/`**（本机可用 `npm run preview` 预览）。升级 `mogud` 时同步重建网页；构建时无须指定 daemon 地址，网页与 daemon 可分机运行。
2. 在 daemon 主机从仓库根目录（非 `web/`）运行 `bin/mogud --pair`（若已在 `PATH` 则运行 `mogud --pair`）；本机浏览器也须配对。可用 `--web-url` 让链接与二维码直接打开 Web 页面，见[配对与远程访问](../docs/configuration.zh-CN.md#配对与远程访问)。
3. 在网页点「添加 daemon」，粘贴链接或输入地址、7 位 PIN 与设备名，提交前核对 daemon 地址（连接前会清除配对查询参数与片段）。对比两端 6 位校验码一致后再在主机批准，选择或创建项目，点「新会话」并用 `/model` 选模型后发送首条消息（首次发送才创建会话，可能计费）。

- **手机扫码：** 用系统相机扫描含 Web 链接的二维码。网页内扫码需安全上下文、相机权限与 `BarcodeDetector`（纯本机识别，读码或关闭即停）；不可用时可粘贴链接或手动填写。
- **连接安全：** 跨不可信网络用 HTTPS 页面配 `wss://`（经可信 TLS 代理）。HTTPS 页面仅对 `localhost`/回环 IP 允许 `ws://`（如 [SSH 隧道](../docs/configuration.zh-CN.md#ssh-隧道)）。HTTP 页面可连远程 `ws://`（WebSocket 仍走 [Noise 加密](../docs/protocol.zh-CN.md#传输加密)，但 HTTP 下发的 HTML/JS 不受保护），故仅限可信局域网或本机隧道。
- **凭据与权限：** 已配对浏览器拥有 daemon 用户的工具执行权限，绝不接收主 token，也不回退明文。凭据按 daemon 地址绑定并存于同源 `localStorage`（受阻时警告并回退至仅当前标签页的 `sessionStorage`）。改地址须重配；本地移除仅忘记条目，主机执行 `mogud pair revoke ID` 才真正撤销。连接失败不删凭据：关闭码 `4401` 仅提示拒绝，未认证的 `/healthz` 只查 HTTP 可达性。页面 CSP 禁止内联脚本、远程图片与远程字体。

### 会话与交互

- **Daemon 切换与首页：** 用侧栏切换器或 `/daemon [名称]` 切工作区（面板打开期间约每 10 秒探测已保存 daemon；刷新回到上次成功连接且凭据有效的条目）。新页面打开**首页**（Dashboard，无输入框）；**＋ 新会话**聚焦该 daemon 唯一的新会话草稿（旁侧圆点提示未发送文字/图片；点击草稿中项目名可切换或新增项目），关闭最后一个会话后回到首页。
- **最近（RECENTS）：** 按记录的项目或实际工作目录匹配，独立滚动列出当前项目历史、分叉与运行状态（默认 5 条；「加载更多」先展开首页其余条目，随后每次追加 20 条；「收起」回到 5 条）。冷会话只读，不启动写者。项目选择器支持路径补全、置顶、改名与删除；长按最近会话、项目或侧栏待办可开操作菜单。
- **活跃（ACTIVE）：** 按 daemon 分组展示运行/待答会话与经校验的本地条目（多 daemon 时标主机/名称）。`localStorage` 按 daemon URL 最多缓存 200 条 Mogu 会话 ID 与活动时间（不写入 daemon，也不限制实时任务）。点 **×** 从列表与缓存移除，不停止任务也不删历史或草稿。后台最多保持 8 个活跃订阅（超出部分先显实时摘要，打开才订阅），空闲 5 分钟后释放（超过 8 个可提前释放）。可在编辑中开启「启动时关注活跃会话」（默认关闭，需持久配对，与 TUI 独立）。刷新按 Mogu 会话 ID 恢复视图；daemon 重启后退避重连并按 `logicalId` 重开。
- **草稿与阅读：** 「新会话」输入随项目和工作树切换，切换项目时重置工作树选择。已有会话各有独立草稿；`/` 触发命令、`@` 补全项目文件（文件名优先），可粘贴/拖放/附加 PNG/JPEG/GIF/WebP 合计最多 8 MiB（文字刷新可保留，图片仅在内存）。历史首屏加载最多 64 KiB，近顶预取最多 256 KiB 或 256 条旧项（「最新」回到底部，「重新同步」重载失败订阅）。代码块带语法高亮与吸顶「复制」按钮；收起的工具卡片仅在预览中截断超 8,192 UTF-16 码元的单行（详情看全文）；Codex `fileChange` 卡片按文件展示差异（点「查看」看完整 diff），未知条目安全保留。
- **对话框、分叉、Todo 与 Worker：** 审批与提问位于对话末尾（切换会话保留已填内容，多端先答先得，断线禁用；**信任此会话**在内存中对该逻辑会话自动批准受支持请求直至 daemon 重启且不提供沙箱——持久化的全局或按后端规则请在 [`mogud.json`](../docs/configuration.zh-CN.md#mogudjson) 中配置）。用 `/fork` 或「从此轮分叉」开启分支且不改原会话。共享待办在首页与侧栏抽屉提供交互行（[共享待办 Todo](../docs/plugins.zh-CN.md#共享待办-todo)）。启用 Worker 后，点击任务行按需加载 Inspector，同时保留原始工具详情（`Esc`/返回退出，[Worker 与内置模板](../docs/tool-views.zh-CN.md#worker-与内置模板)）。
- **模型面板与路由：** 多后端时模型按钮依次展示后端名、速度（`⚡` fast / `⚡⚡` ultrafast）、模型与思考档位。新草稿优先选中此浏览器在该 daemon 上次手动选择的模型；未记录或不可用时选列表中第一个可用模型，不覆盖记录。多后端草稿中 `/model`（或 `Ctrl+L`）每次打开都显示「全部」，可用 `Tab`/`Shift+Tab` 或 `←`/`→` 切后端组；已有会话的 `/model` 仅显示所属后端实例的模型。可调 Thinking 滑条与 Fastmode（`Space` 应用、`Enter` 应用并关闭、`Esc` 关闭），按 daemon/实例/提供方/模型在本地记住思考档位和速度（默认尝试 `high` → `medium` → `xhigh`），Codex 速度仅作用于 `next`（`auto` 清除）。
- **显式交接与回执恢复：** 每个逻辑会话永久归属单一后端实例，跨实例普通提交会被拒绝。需要切到其他后端继续时，运行 `/handoff`（或在顶栏菜单选「交接到其他后端…」），由 daemon 只读导出脱敏 Markdown 上下文并填入「新会话」草稿（已有草稿时先确认取消或覆盖；不含旧图、工具输出或内部推理；不启动目标写者也不改动源会话，核对后手动发送；见[选择后端](../docs/configuration.zh-CN.md#选择后端)、[使用指南](../docs/guide.zh-CN.md)）。提交结果不明时，先「查询回执」，查无结果再结合原生历史「取回输入，不发送」（仅确认送达前失败才自动恢复；[故障恢复](../docs/configuration.zh-CN.md#故障恢复)）。
- **归档、恢复与删除：** `/resume` →「已归档」跨项目按原始后端分组查看（`Tab`/`Shift+Tab` 保留筛选）；点击恢复并打开，**⋯**（`Shift+F10`）仅恢复或归档/改名/删除。归档保留原生历史与草稿；永久删除清除该 daemon 在各页面的历史与草稿（Codex 确认涵盖原生成员及派生子线程，不支持时询问改为归档）。「清空」确认后永久删除所有项目中受支持的归档会话（含筛选外条目，跳过已恢复项）。
- **响应式布局与顶栏：** 小于 `48rem`（768px）时，侧栏转为可滑动抽屉（屏幕中部左右滑开合，点会话标题下拉箭头开菜单），输入框固定两排（失焦也保持输入区在按钮上方；运行时显示统计与停止/发送）。小于 `64rem` 时详情面板覆盖对话区。拖动或用 `←`/`→` 调侧栏/详情宽度（双击/`Enter` 重置）。点击顶栏上下文用量打开「上下文」（执行 `header.ctx_stat` 或回退 token 统计；见[命令面板与快照](../docs/plugins.zh-CN.md#命令面板与快照)），其旁显示 Git 分支与 `+`/`−` 行数（≥`48rem` 另显目录）。
- **设置（`/setting`）：** 全部 7 个分区即时保存（插件可追加分区）：
  - **外观**（本机）：界面语言、主题、内容宽度（`760`/`900`/`1200`px）、是否显示思考过程、回车行为。
  - **侧栏**（本机）：拖动/`↑`/`↓` 排序及可移动上下分隔线（模块暂不可用时仍记住位置）。
  - **首页**（本机）：排序或隐藏仅首页显示的活动、Git、用量与插件组件，编辑欢迎语。
  - **套餐额度**（daemon 全局开关与来源；首页隐藏仅本机）：启用内置额度（默认关闭），侧栏底栏与首页 `QUOTA` 卡片展示剩余百分比，浏览器不直接采集（见[套餐额度与账号](../docs/configuration.zh-CN.md#套餐额度与账号)）。
  - **后端工具**（daemon 全局）：按后端实例禁用/恢复工具（支持时可填自定义完整工具名），下次启动会话进程生效，不影响运行中进程（见[后端工具设置](../docs/protocol.zh-CN.md#后端工具设置)）。
  - **插件**（daemon 全局启停、对照运行/文件版本并单独重载；首页/侧栏显隐仅本机）。
  - **连接**：当前 daemon 连接信息。

**内置斜杠命令**（优先级：显式 `/plugin:<id>.<cmd>` 直达插件；否则内置 Web 命令优先于插件命令——同名冲突请用 `/<id>.<cmd>`——插件命令优先于后端原生命令）：

| 分组 | 命令 |
| --- | --- |
| 会话 | `/new`、`/resume`、`/name [name]`、`/fork`、`/handoff`、`/archive`、`/delete` |
| 运行与模型 | `/model`（`Ctrl+L`）、`/compact [instructions]`、`/abort` |
| 工作区与 daemon | `/project`、`/daemon [name]`、`/reload` |
| 客户端 | `/setting`、`/help` |

#### 预览助手回复中的文件

在当前已订阅、就绪且非只读的会话中，助手回复里的 Markdown 链接、图片引用、行内代码路径与简单纯文本路径会自动显示预览按钮（用户消息、思考、工具输出与代码块除外；外链行为不变）。

点击后才经 `fs.preview` 向 daemon 请求（浏览器不直读宿主文件），文件须位于会话工作目录内且不含 `..`、隐藏段或符号链接。上限：PNG/JPEG/GIF/WebP **8 MiB**；SVG（按图片显示）与 HTML（`.htm`/`.html`，沙箱静态预览，禁脚本、联网与邻近文件，建议内联样式并嵌入图片）**1 MiB**。详见[协议限制与错误](../docs/protocol.zh-CN.md#助手回复中的文件预览)。

#### 与终端客户端的差异

| 操作 | 浏览器控制 |
| --- | --- |
| 发送或换行 | 在「设置 → 外观 → 回车行为」设定（默认电脑发送，手机触控含横屏换行；不影响发送按钮）。`Shift+Enter`/`Ctrl+J` 换行，输入法组字不提交。 |
| 发送 | `Enter` 和发送按钮始终请求 `next`。`Alt+Enter` 仅在提供 `steer` 且路由和思考档位匹配当前请求时显式插话，否则不发送。使用按钮取消待派发输入或恢复本地队列。 |
| 停止或回溯 | `Esc` 先关浮层/补全，在输入框无浮层时停止运行；空输入框 `↑`/`↓` 回溯本会话已发消息（编辑后恢复光标移动）。 |
| 切换视图 | 用「活跃」行替代终端标签页；关闭仅退订，不停止任务。 |
| 复制与链接 | 原生选区/剪贴板与浮动滚动条；外链新标签打开，支持的文件[页内预览](#预览助手回复中的文件)。无 OSC 52 或 `$EDITOR`。 |

### 开发与验证

先核对 [Node.js 和浏览器要求](../docs/testing.zh-CN.md#web-测试与-e2e)，在 `web/` 执行 `npm ci` 后运行：`npm test`（单测）、`npm run typecheck`（增量 `vue-tsc`，复用 `tsBuildInfoFile` 缓存）、`npm run build`（类型检查并构建）、`npm run e2e`（全套并发 E2E）、`MOGU_E2E_SHOTS=0 npm run e2e`（关截图）、`npm run e2e -- e2e/smoke.spec.mjs`（单文件或多文件并发隔离）、`MOGU_E2E_JOBS=1 npm run e2e`（全套串行）、`bash scripts/e2e.sh --routes`（仅双后端）。

- **沙箱、浏览器池与隔离规则：** [`scripts/e2e.sh`](scripts/e2e.sh) 只构建一次 `mogud`、Vite 产物与（按需）RPC 夹具——或复用 `MOGU_PREBUILT_*` 预构建产物——并行启动最多 2 个共享无头 Chromium 服务（[`e2e/browser-server.mjs`](e2e/browser-server.mjs)，也可复用 `MOGU_BROWSER_WS`），每个套件均在独立沙箱 daemon 与假后端下运行（不碰真实模型、登录、Worker 扩展、额度账号或远程 `wss://`）。所有套件——包括 `codex-live.spec.mjs`、`multi-backend.spec.mjs`（`--routes`）、`context.spec.mjs`、`sidebar.spec.mjs`、`worker.spec.mjs`、`tools.spec.mjs`、`journey.spec.mjs`、`summary.spec.mjs` 与 `plugin-actions.spec.mjs`——均可自由组合传入：`scripts/e2e.sh` 自动将每个所选文件隔离至独立沙箱，按最多 `MOGU_E2E_JOBS` 并发执行（无独占路障）。自建环境的单文件套件（`archive.spec.mjs`、`file-preview.spec.mjs`）会跳过未使用的主 `mogud` 启动。
- **常用环境变量与流程：** 无缓存 Chromium 时设 `MOGU_CHROMIUM`；`MOGU_CPUS=4`/`all` 调 CPU 预算；`MOGU_E2E_JOBS`（`1–8`，自动上限 `6`）限并发；`MOGU_E2E_SHOTS=0` 关截图；`MOGU_KEEP_E2E=1` 保留成功沙箱（失败固定保留日志与 `shots/`）；按需加 `MOGU_STRESS=1`。日常用单文件或根目录 `make test`（单次启动 [`scripts/vitest-changed.mjs`](scripts/vitest-changed.mjs)、按 `MOGU_BOUNDARY_FILES` 缩小边界扫描、`PLAN=1` 预览计划、`E2E=0` 跳过浏览器测试），详见 [Web 测试与 E2E](../docs/testing.zh-CN.md#web-测试与-e2e)。
- **边界与契约：** 各功能目录保持独立，复用公共 UI 与翻译工具，渲染前净化 agent 输出。改[公开协议](../docs/protocol.zh-CN.md)时同步更新 [`src/protocol/types.ts`](src/protocol/types.ts)，并确保 [`tests/backend-boundary.test.ts`](tests/backend-boundary.test.ts) 与 [`tests/contract.test.ts`](tests/contract.test.ts) 通过。

#### 设计令牌

使用 [`src/styles/theme.css`](src/styles/theme.css) 的 Tailwind 语义工具类而非硬编码颜色：`bg-bg`（页底）、`bg-panel`/`bg-surface`/`bg-elevated`（层级）、`border-line`/`text-fg`/`text-muted`（边线与文字）、`text-accent`/`bg-accent` + `text-on-accent`（链接与主按钮）、`bg-user`（用户消息）、`bg-selected` + `text-selected-fg`（选中行）、`text-danger`/`text-warning`/`text-success`（状态）、`text-task-check`（已完成待办绿勾）以及 `bg-code` + `font-mono`（代码）。[`src/styles/palettes.ts`](src/styles/palettes.ts) 提供各主题色值：`data-theme` 存用户偏好，`data-palette` 决定实际生效色板（含单个预览）。
