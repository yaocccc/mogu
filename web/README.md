# Mogu Web

[简体中文](#简体中文) · [Documentation](../docs/README.md) · [Use](#use) · [Sessions](#routed-sessions) · [Develop](#develop)

A browser client for [Mogu](../README.md), built with Vue 3, Tailwind CSS v4,
TypeScript and Vite. Like the terminal client it is just another client of the
public protocol: it connects to a running `mogud` over its WebSocket
([docs/protocol.md](../docs/protocol.md)), with no private channel, never reads
daemon files and never starts backend processes.

[▶ Watch the Mogu demo](../README.md#demo) · 15 seconds · Simulated session

Start with [pairing](#pair-a-browser) to connect this browser. Before switching backend instances, review [what the new session receives](#routed-sessions).

## Use

Run the commands below in `web/` with Node.js 20.19+ and npm. Start [`mogud`](../README.md#build-and-run) separately. The Vite development server stays in the foreground.

```sh
npm ci
npm run dev        # http://127.0.0.1:5174
```

For a static deployment, run `npm run build` in `web/` to type-check the app and generate `dist/`. Serve **only** that directory on a separate port. For a local preview, use `npm run preview`.

### Pair a browser

On the daemon host, `mogud --pair` opens a short pairing window and shows a seven-digit PIN,
a link and a QR code. In the page, "Add daemon" asks for the address (or the
link, which also fills in the PIN), the PIN and a name for this device. The page uses the PIN on its own short
encrypted WebSocket (`…/pair`, CPace key exchange, so the PIN cannot be
guessed offline from the traffic), then both the page and `mogud --pair` show the same
six-digit check code; only after the host approves that code does the page
get its own device credential (`mogu_dev_…`). The credential is saved in this
browser and the page goes straight into the paired daemon's workspace: no
"Connect" step and no detour through the list. Drafts of the daemon you leave
are kept and its runs continue. `localhost` is only the default address: this
computer's daemon is paired the same way. Any number of daemons can be
saved; one is the workspace, and sessions from others used on this page
stay in ACTIVE (see "Several daemons" below).

On a phone, scan the QR code with the camera app: a Web UI link
(`https://…/#daemon=<address>&pin=<PIN>`) opens the page with the form filled
in, and the fragment is removed from the address at once. "Scan QR code" in
the form reads the code with the back camera through the browser's
`BarcodeDetector`, on the device only (no image leaves the page; the camera
stops as soon as a code is read, on Cancel and when the form closes); where
that is not available it says so and the link can be pasted instead. Pasted
`wss://host/ws#pin=…` (or `?pin=…`) links work too; the query and fragment
are never sent. A link only fills in the form: check that the address shown
is your own daemon before pressing "Pair". Old `#url=…&token=…` links are
removed from the address and ignored, and tokens saved by earlier versions
are deleted unread: those daemons show "Not paired" until paired again.

Which addresses the page uses depends only on the page itself. A page
opened over `https://` uses `wss://` (and `ws://` to this computer:
`localhost`, `127.0.0.1`, `::1`, e.g. through an SSH tunnel); the browser
blocks any other `ws://` from it as mixed content, so the page says "An
https:// page needs wss://" — use `wss://`, or open Mogu Web over
`http://`. A page opened over `http://` may use `ws://` or `wss://` to any
host, e.g. a daemon started with `mogud --listen 192.168.31.141:8765`. An
address never carries a user name, query or fragment. Nothing has to be
configured at build time, and the daemon is usually on another port (or
host) than the page: the daemon serves WebSockets and `/healthz`, while any static web
server serves `dist/` on its own port. When the page is opened over
`http://` from another computer, the address field suggests
`ws://<that host>:8765/ws`. Both daemon WebSockets are encrypted even over
plain `ws://`, so the PIN, the device credential and sessions cannot be read
or altered on the network. The page itself, however, is only as trustworthy
as the way it was delivered: a page served over plain `http://` can be
altered on the network. Use that only on a trusted network (a home LAN, an
encrypted overlay such as EasyTier) and use HTTPS/`wss://` across the
internet; the pairing form shows this note for any `ws://` to another
computer. Scan
with the phone's camera app or paste the link on an `http://` page: the
in-page scanner needs HTTPS. Each client is a separate device and pairs on
its own.

**Security.** A paired browser can do everything the daemon user can. The
page never holds the daemon's master token. It offers only the subprotocol
`mogu.noise.v1` and proves its device credential inside the encrypted
channel ([Transport encryption](../docs/protocol.md#transport-encryption)),
never in a URL, header, subprotocol, query or log; it never falls back to
plaintext. Revoking the device on the daemon host ends its access. A refused
connection never deletes the saved credential. A remote daemon is reached over `wss://` (TLS at a
trusted reverse proxy), through an SSH tunnel to this computer
(`ssh -L 8765:127.0.0.1:8765 host`, then `ws://127.0.0.1:8765/ws`), or —
from an `http://` page on a trusted network — over plain `ws://` (the
WebSocket is encrypted, the page is not protected, see above). An `https://` page refuses plain `ws://` to another
computer and never sends a PIN or credential there.
Every new pairing or re-pairing keeps its credential in this origin's
`localStorage`, bound to the daemon address; pair only from a browser and
device you trust, and revoke the device on the daemon host (then remove the
daemon here) when that no longer holds. If persistent storage is unavailable,
Web warns you and uses `sessionStorage` for this tab only. If neither is
available, allow browser storage and pair again. A tab-only credential saved by an
older version (`sessionStorage`) is not moved to `localStorage`; it lasts for
that tab, and an older one without an address requires pairing again. Upgrading to encrypted transport
keeps saved credentials (same page origin and daemon address), but this page
and the daemon must be upgraded together: old and new versions do not connect. The saved
list of daemons holds no secret. The page has a strict Content Security Policy
(scripts from its own origin only, no inline scripts, no remote images or
fonts) and makes no network requests other than loading itself, the daemon
WebSockets (the connection and the pairing socket) and, after a failed
connection only, the daemon's unauthenticated `/healthz` (no credential, no
cookies, answer unread) to check HTTP reachability. A response does not mean
the pairing was refused. Only WebSocket close code `4401` suggests the
credential was not accepted; the browser keeps it either way.

## What it does

- **Several daemons**: a list of saved daemons in the switcher at the bottom
  left of the sidebar (click it): name, `host:port`, online or why not
  (offline, pairing no longer valid, incompatible, not paired, needs
  `wss://` — `ws://` to another computer from an `https://` page),
  sessions running there (`?` = waiting for an answer); the
  current one also shows mogud's version, protocol, host and uptime. Add
  (pairing), pair again, edit (name, address: a new address must be paired
  again) and remove (forgets the pairing here). Revoke access separately on the
  daemon host. Switching saves this daemon's drafts and opens the other
  daemon's workspace; besides pairing, only this switcher changes the workspace
(opening a session from ACTIVE does not). Runs continue
  on the daemon you leave. Sessions from every daemon used on this page stay in
  ACTIVE. Choosing one opens it on its own daemon (sending, answering and
  stopping go there) while the workspace, project and RECENTS stay put; closing
  one only removes it from this page without stopping its task. Saved daemons
  you have not used are not kept connected. A reload does not restore the
  previous ACTIVE list; to watch a daemon from the start, edit it and turn on
  **Follow active sessions on startup** (optional, off by default; needs a
  pairing saved in this browser, not an older tab-only credential). On the next page load, after the workspace
  connects, the browser fetches that daemon's running and waiting sessions in
  the background without switching the workspace. Removing the daemon turns
  this off; disconnecting stops the background
  connections until the next load. The TUI is unaffected.
  Saved daemons are probed with a short separate
  connection (`daemon.info`, `sessions.live`, closed again) when the
  switcher opens and every ~10 s while it stays open and the page is
  visible. A reload returns to the last successfully connected daemon if its credential is still available; pairing, probes and failed switches do not replace it. `/daemon [name]`.
- **Connection and recovery.** The app reconnects with backoff. After a restart
  it reopens the viewed session by `logicalId`, with a file fallback for
  compatible Pi sessions. A session that never acquired a persistent identity
  can disappear. Its unsent text moves to New session. An unresolved creation
  or submit is checked separately by its original ID. Nothing is resent.
- **RECENTS** shows the current project's history. Select a row to open it.
  Reading cold history leaves the writer stopped. **New session** keeps one draft
  per project until the first send. A draft's images live only in page memory.
- **ACTIVE** shows `project/session` on one line, prefixed with the host (the
  custom daemon name if set) when the rows span several daemons. Hosts appear
  in first-use order. Viewing or creating a session adds it here. Visible
  running and waiting sessions across projects also appear here, including
  other clients’ sessions, without changing your selection.
  Closing a row keeps it out for the rest of that run on this page.
  The current session is highlighted in ACTIVE.
  A spinner follows a running title, `?` marks a pending question and a green
  dot marks a run that finished while you were away. Viewing it clears the dot.
  Both section headings fold their lists and remember the choice.
- **Closing a view.** Hover and click × to unsubscribe. The task keeps
  running and the history and draft remain. Closing the viewed entry opens
  the next or previous entry on that daemon, or a new draft in the selected
  workspace if none remain. Only the current conversation’s daemon keeps
  subscriptions for active work, dialogs and unsaved sessions.
  Idle background subscriptions are released after five minutes or sooner
  when more than eight views are loaded in the background. The least recently
  viewed idle entry goes first. Reopen a released view from ACTIVE.
- **Reloading.** The browser reopens the session you were viewing by its
  Mogu session ID on this daemon, including file-backed Pi sessions. Without a
  saved session ID it starts on New session. Other idle sessions stay out of
  ACTIVE; their drafts are kept for when you reopen them from history.
- **Projects and sessions**: project picker (add with directory completion,
  pin, rename, delete; most recently used first), RECENTS of the current
  project only, with fork threads and live state (a working title has a
  normal-to-dim sweep, a session waiting for an answer shows `?`; no dots),
  ten rows until "Show more" (running and waiting ones stay in sight), ACTIVE below, resume, rename, delete, the plugin sidebar footer (e.g. weekly plan usage from the planUsage plugin, with other windows and credit balances only in its hover/tap detail; hidden without one). The
  sidebar sits left or right, can be hidden on wide screens and is a drawer on
  phones. Switching projects keeps the drawer open. The sidebar and the details pane can be resized by dragging their
  edge (a double click, or Enter on the focused edge, puts the default width
  back; ←/→ resize from the keyboard). When a plugin such as planTodos turns
  the plan on, todos always show below the messages, right above the working
  line.
- **Top bar**: the sidebar toggle, the viewed session's title and working
  directory (`~` for home; a long path loses its start, the full path is in
  the hover hint), its run state, the daemon connection (the dot says what it
  means on hover and opens the daemon switcher; on phones the daemon's name
  sits beside it, marked when the viewed session runs on another daemon than
  the workspace), a New session button on phones, and a ⋯ menu with existing
  actions: rename, fork from a turn, copy the directory or the session file
  path, close, delete.
  Deletion uses the session file when present. Without a file, a session can be
  permanently deleted when the daemon identifies the native histories to remove.
  For Codex and legacy mixed sessions one confirmation covers all native members and
  all Codex-spawned descendant threads. This cannot be undone. If an older Codex
  lacks this operation, the browser asks separately before hiding. After a partial
  deletion, review the remaining members before confirming again. If the result is
  unknown, check native history before retrying. Hiding closes the
  tab but keeps its draft by `logicalId`; restoring and reopening it brings the draft back.
  Permanent deletion clears the draft. Only file-based deletion can offer Force delete.
- **Conversation**: streaming Markdown with highlighted code and Copy, thinking
  blocks, tool calls grouped per reply with cards for bash, read, edit, write,
  codemode and a generic one, Worker batches, ask_question, update_plan and the
  web tools, Codex collaboration calls and agent states, compaction summaries, images, per-turn statistics and the running
  state; follows the end until you scroll up ("Latest" brings you back). The
  run state ("Working… 3s", or the last run's statistics) sits right above
  the input and does not scroll with the messages; the messages and the input
  share one column, so their edges line up. The column's text is at most
  900px wide by default; "Content width" in the settings (760, 900 or
  1200) changes it for every daemon, and it narrows with the window.
  Markdown is set for reading (15px, line height 1.7): long paths and URLs
  wrap, code blocks and wide tables scroll inside themselves, `- [ ]` task
  items show a box. The "Thinking process" setting (`/setting`) hides the model's thinking in every
  transcript, Worker recordings included; it is a global preference, shown by
  default. While hidden, tool calls that only thinking separated (in one run,
  with no visible text, error, user message or summary between them) form one
  group and keep your folding choices. Set the model’s thinking level in `/model`.
- **Input**: one draft per session and per project's New session (kept across
  reloads), `/` commands (Mogu's and
  the session's), fuzzy `@` file completion in the project directory
  (also for drafts, file names ranked ahead of paths), busy-turn steering or queueing, queued messages with "take back", Stop,
  images (paste, drop or attach; PNG, JPEG, GIF, WebP, 8 MiB in total), a
  footer with context use, Git branch and model, and a model / thinking /
  Fastmode panel (staged until the first send for drafts and cold sessions).
- **Extension dialogs**: select, confirm, input, editor and the ask-question
  questionnaire appear as cards at the end of their session's transcript, not
  as pop-ups: you can leave one unanswered, scroll, switch to another session
  and come back; what you chose or typed is kept. A countdown shows time
  limits; the first answer from any client wins; while disconnected the
  cards are disabled. Other sessions waiting for an answer are listed above
  the transcript.
  Notices are shown in the client's language when the daemon sends a known
  code; statuses and widgets are plain text.
- **Details pane**: "View ↗" on a tool card opens its details; a Worker task
  row opens that task's conversation read-only (updated live, with a brief
  page when it cannot be read); tool cards inside it open nested pages, and
  Back or Esc returns.
- **Fork**: use "Fork from here" on your messages or `/fork` to open a new
  session under its source, leaving the original and its draft untouched.
  A compatible file session from the first Pi instance includes the selected
  reply. Codex keeps the entire selected completed turn and requires native
  `thread/fork` support with `lastTurnId`.
- **Dashboard** on New session and sessions without messages: activity
  heatmap, today, worktree, models and
  tokens over 7 days, project and weekly activity, plugin meters (e.g. plan
  usage from the planUsage plugin; hidden without one), shortcuts;
  widgets can be hidden and reordered.
- **Settings** (`/setting`): choose **Appearance**, **Dashboard**, **Plugins**
  or **Connection** on the left (at the top on phones). Open a group directly
  with `/setting appearance`, `/setting dashboard`, `/setting plugins` or
  `/setting connection`. Appearance controls language, sidebar side, content
  width, thinking and theme. Dashboard controls layout and welcome text. In **Plugins**
  (`/setting plugins`), hide a plugin's Dashboard meters in this browser
  without changing the sidebar or other clients. The Dashboard's **Plugin
  meters** switch still controls the whole group. The local `planUsage`
  switch works even offline or with an older daemon.
  On daemons with `pluginSettingsV1`, you can refresh the list and enable
  or disable plugins for all clients. Usage plugins such as `planUsage`
  also have one switch per item the instances actually reported (e.g. `pi-codex`,
  `pi-claude`, `pi-fable`, `codex-codex`; never prefilled per provider), saved
  by the daemon and applied at once to that plugin's sidebar footer and
  Dashboard meters for every client, without affecting other plugins. The
  page never fetches usage itself; the list fills once an enabled subscriber
  has data, and items whose polling stopped stay listed so they can be turned
  back on. Each choice applies and is saved the
  moment it is made; there is no Cancel or Done, and closing the dialog (×,
  Esc or the backdrop) keeps everything. `/reload` reloads the plugins and
  hot settings of the chat's mogud for every client. `/help` lists the keys and commands
  of this client. Changing the language only affects the interface. Messages,
  tool output, paths and commands stay in their original language.

### Routed sessions

The transcript starts with up to 64 KiB of recent items. Scrolling within two screens of the top prefetches up to 256 KiB and 256 older items. Large deferred messages load about one screen ahead, one read at a time. Placeholders are replaced in place; only a failed read shows a retry link.

When the daemon advertises `nativeHandoff`, choosing a model changes only this view. A send to the same backend instance continues the current native session. A send to another instance creates an independent session, even on a return trip. The daemon copies public conversation text into the first ordinary user message. The target may receive code and other sensitive information from the conversation. Earlier images, tool output and private reasoning are excluded. The original session stays in Recents and can be continued or deleted separately.

Only the sending view follows its operation to the new session. If a native approval is needed before acceptance, the view subscribes early to display that dialog. A definite pre-delivery failure returns the input and any in-memory attachments. While the source runs, a changed route queues the input for the next turn. Cancelling it before dispatch prevents the handoff.

The browser negotiates `modelRoutesV1` on each connection when available.

- **Model.** Open the model menu to choose a backend and model for the next turn.
  With several backends, Tab / Shift+Tab cycles filters without changing
  the selection. Use ↑↓ and Enter to select a model. A new draft uses the
  staged choice or the daemon’s available default. If neither is available,
  choose a model explicitly.
- **Thinking.** Use ←→ to adjust the level. On model changes and fresh drafts,
  the browser restores the last manual choice for this daemon, backend and model.
  Otherwise it tries `high`, `medium`, then `xhigh`, leaving the level unset
  if none is supported.
- **Speed.** Pi Fastmode shows extension multipliers. For native Codex,
  the `/model` panel uses the model's advertised speeds.
  The browser remembers the choice per daemon, backend instance, provider
  and model. It applies only to `next` when the route still offers that speed.
  Choose `auto` to clear the preference and inherit backend settings.
- **Codex approvals.** **Trust (directory)** persists for all Codex sessions
  with the exact working directory shown, not its subdirectories. It does not
  restrict what an action can affect. Questions still require answers.
  See [configuration and revocation](../docs/guide.md#mogudjson).
- **While running.** Enter uses the advertised intents. Without them it steers
  only a matching pure Pi file session without a queued next turn. Otherwise
  it requests **Next**. On a matching route the Steer button requests steering
  explicitly. Cancel withdraws only an unsent entry.
- **Lost reply.** Use **Check receipt**. If there is no receipt, **Retrieve
  input without sending** puts the local copy into the draft. Check native
  history before sending again.

The browser keeps unsent text by daemon and native session (or project draft before creation). It tracks which browser tab chose the route and submitted each pending request. Attachments stay in page memory only. On startup the app requests deletion of the legacy `mogu-input-images` IndexedDB database without waiting for it. An ambiguous submit keeps its input separate from editable drafts until its ID is checked. Acknowledging uncertainty ends waiting, not the daemon’s history check: only the daemon decides whether a new input may be written. An unresolved creation can be reviewed separately while starting a new blank session. A cancelled or interrupted unsent queue entry can return its text; its in-memory image bytes cannot be recovered after the page is lost. Browser storage is local to this browser profile and subject to its quota. Native approval dialogs display the requested action; declining does not grant permission.

When the active and next selections differ, the controls show both configurations. Route status also shows switch progress when the daemon reports it. The pending list follows the latest daemon metadata. A receipt lookup for an earlier input does not delay a new explicit submit on a bound session; an unresolved creation is checked without starting another session. A definite refusal before dispatch restores the text and any attachments still in memory. A lookup miss, turn failure or interruption **after delivery** is not proof of non-delivery. Nothing is resent automatically. If transcript sync fails, **Retry sync** reloads only the subscription. The history lists show backend scan progress and availability. Archived sessions stay out of Recents and Active. In the search dialog, choose **Archived** to browse them across projects. With two or more backend instances, groups after **Archived** list unarchived sessions per instance across projects, by the backend each session came from rather than the selected model; `Tab`/`Shift+Tab` switch groups and keep the filter. Older daemons show neither. Select a row to restore and open it, or use its **⋯** menu (`Shift+F10`) to restore without opening. The same menu offers **Archive** on unarchived rows, **Rename**, and **Delete** where supported. The open list refreshes without clearing the title filter or changing groups. **Clear** in **Archived** permanently deletes archived sessions across all projects after confirmation, even if they do not match the current filter. It requires a daemon that supports `archivedId` and skips sessions that have been restored.

### Differences from the terminal client

- No tabs: the terminal client keeps open tabs; here you choose which
  session to view, ACTIVE entries with a session ID can reopen without a file, and
  subscriptions are managed for you (see **RECENTS** and **ACTIVE** above).
- Keys follow the browser: Enter sends (steers or queues while busy), Shift+Enter or Ctrl+J adds a line.
  On touch phones (portrait or landscape) Enter adds a line and the Send button sends; the layout
  follows the on-screen keyboard so the input and Send stay visible.
  Esc stops a run (or closes the top
  layer), Alt+↑ takes queued messages back. In an empty input ↑ recalls this
  session's sent messages (newest first, no repeats) and ↓ walks back to the
  empty input; after you edit a recalled message the arrows move the caret
  again, and an open completion list keeps them. Terminal keys that browsers keep
  for themselves are not bound.
- Copying uses the browser (`navigator.clipboard` and ordinary text
  selection), not OSC 52. Links in Markdown open in a new browser tab; file
  paths are not opened in `$EDITOR`.
- Scrolling and text selection are the browser's own (native scrollbars,
  select and copy as on any page); there is no terminal-style overlay.
- There is no embedded terminal.

## Develop

Run these commands in `web/` after `npm ci`. See [Contributing](../CONTRIBUTING.md#web-client) for prerequisites and CI checks.

```sh
npm test
npm run typecheck
npm run build
npm run e2e                       # All specs, up to six at a time by default
MOGU_E2E_SHOTS=0 npm run e2e      # Same tests without PNG screenshots
npm run e2e -- e2e/smoke.spec.mjs # Only selected files, serially
MOGU_E2E_JOBS=1 npm run e2e       # Run all specs serially
bash scripts/e2e.sh --routes  # Run only the Pi and Codex browser tests
```

The full browser suite builds once. Each spec has its own sandbox and daemon; parallel runs can schedule the independent sidebar Todo cases separately. On Linux with `taskset`, E2E uses half the allowed CPUs at lower priority by default. Concurrency defaults to three quarters of this budget, rounded up and capped at six. Standalone `npm test` limits Vitest workers to half the available CPUs by default. Use `MOGU_CPUS=4` or `MOGU_CPUS=all` to override either budget. Set `MOGU_E2E_JOBS` (1–8) to override it. Browser tests use a local Chromium installation and simulated Pi and Codex processes. Set `MOGU_CHROMIUM` to the browser executable if Chromium is missing from the Playwright cache. Screenshots go to `shots/` in the temporary directory printed by the script. These tests do not exercise real models, logins, Worker extensions, plan quotas or remote `wss://` connections.

When adding a feature, keep feature folders independent. Use the shared components and translation helpers, and sanitize agent content before rendering. Update the Web types alongside any [public protocol](../docs/protocol.md) changes.

---

## 简体中文

[文档导航](../docs/README.zh-CN.md) · [后端与隐私](../docs/guide.zh-CN.md#选择后端) · [协议](../docs/protocol.zh-CN.md) · [开发与验证](#开发与验证)

Mogu Web 是 Vue 3、Tailwind CSS v4、TypeScript 和 Vite 构建的浏览器客户端。它通过公开协议连接已运行的 `mogud`，不读取 daemon 的文件，也不启动后端。

[▶ 观看 Mogu 英文演示](../README.zh-CN.md#demo) · 15 秒 · 模拟会话

### 启动与配对

1. 按[构建与运行](../README.zh-CN.md#构建与运行)单独启动 daemon。另开终端进入 `web/`，使用 Node.js 20.19+ 和 npm 执行 `npm ci`、`npm run dev`，打开 Vite 显示的地址（通常是 `http://127.0.0.1:5174/`）。部署时运行 `npm run build`，在单独端口只提供 `dist/` 内的静态文件。
2. 在 daemon 主机执行 `mogud --pair`。在页面选择「添加 daemon」，粘贴链接或填写地址、7 位 PIN 和设备名。即使浏览器在本机也要配对。核对双方的 6 位校验码后，在主机输入该码批准。批准后凭据保存在此浏览器，页面直接进入该 daemon 的工作区，无需再点「连接」或回到列表；离开的 daemon 保留草稿，任务继续运行。
3. 手机可用系统相机扫描带 Web 地址的二维码，也可在浏览器支持 `BarcodeDetector` 的安全页面内扫码。识别在本机进行，链接只预填地址与 PIN，请核对地址后再提交。页面会清除配对片段，忽略旧 token 链接。
4. 左下角或 `/daemon [名称]` 可以切换 daemon。可以保存多个地址，一次使用一个前台工作区，旧主机上的任务继续运行。除配对成功外，只有在这里选择才会切换工作区（从「活跃」打开会话不会切换）。本页用过的各台 daemon 的会话都留在「活跃」中；点击会话即在所属 daemon 上打开（发送、作答和停止都发往那里），工作区、项目和「最近」不变；关闭只从本页移除，不停止任务。未使用的已保存地址不会保持连接。刷新页面不恢复之前的「活跃」列表；如需打开页面即关注某台 daemon，在编辑中开启「启动时关注活跃会话」（可选，默认关闭；需要保存在此浏览器中的配对，旧版仅存于标签页的凭据不行）。下次打开页面、工作区连接成功后，浏览器在后台取回该机运行中和待答的会话，不切换工作区。移除该 daemon 会关闭此项；断开连接只停止本次的后台连接，直到下次打开页面。TUI 不受影响。切换面板可见时，会定期短连已配对的 daemon 来检查状态。刷新页面优先连接上次成功连接且凭据仍可用的地址。更改地址需要重新配对。

**访问与凭据。** 配对设备能以 daemon 用户的权限运行工具。私有 token 不进入网页；页面只提供子协议 `mogu.noise.v1`，在加密通道内证明设备凭据（见[传输加密](../docs/protocol.zh-CN.md#传输加密)），不会回退到明文，连接被拒也不会删除已保存的凭据。每次新配对或重新配对的凭据都按 daemon 地址写入当前页面来源的 `localStorage`，因此只在可信的浏览器和设备上配对；不再信任时在主机撤销设备，并在此处移除该 daemon。如果浏览器无法持久保存，Web 会提示并改用仅当前标签页有效的 `sessionStorage`。若两者均不可用，请允许浏览器存储后重新配对。旧版仅存于 `sessionStorage` 的标签页凭据不会转存到 `localStorage`，只在该标签页内有效；其中未绑定地址的需要重新配对。升级到加密传输会沿用已保存的凭据（同一页面来源和 daemon 地址），但页面与 daemon 须同时升级，新旧版本无法互连。移除本地记录后，仍可在主机执行 `mogud pair revoke ID` 撤销设备。连接失败时，页面可能请求不带凭据的 `/healthz`，仅检查 HTTP 是否可达。只有收到 WebSocket 关闭码 `4401` 时才提示凭据未被接受。页面使用内容安全策略，禁止远程图片、字体与内联脚本。

HTTPS 页面连接非回环地址需要 `wss://`。HTTP 页面可以使用 `ws://`：PIN、凭据和会话内容经 WebSocket 加密传输，但通过明文 `http://` 加载的页面本身可能被篡改。只在可信私网内使用 `http://` 页面。远程部署方式见[配对、私网与隧道](../docs/guide.zh-CN.md#配对)。

### 会话与输入

- **最近**列出当前项目历史，默认显示十条，当前、运行中和待答的会话保持可见。运行中的标题有暗带扫过，等待回答时显示 `?`。手机上切换项目后侧栏抽屉保持展开。手机顶栏在连接圆点旁显示 daemon 名称（查看的会话不在工作区所在 daemon 时另有标记），并提供新会话按钮。
- **活跃**按本页首次连接主机的顺序列出会话，每行显示 `项目名/会话名`，列出的会话来自多台 daemon 时前面加主机名（优先使用你给 daemon 起的名字）。查看或创建的会话会加入列表。各个项目中运行中或待答的可见会话都会自动加入，包括其他客户端的会话，不会切换当前视图。在本页关闭某行后，同一轮任务不会让它重新出现。当前会话仅在「活跃」高亮，运行时标题后显示旋转图标，待答显示 `?`，离开后完成显示绿点，查看后清除。两个列表都能折叠。
- **关闭与恢复。** 点击 × 仅退订，任务继续执行，保留历史和草稿。关闭当前行会切换到同一主机的下一条或上一条会话，如果都没有则回到所选工作区新建草稿。只有当前对话所在主机上运行中、待答或尚无持久标识的会话保持订阅。后台空闲会话通常保留五分钟，后台加载超过八个时优先释放最久未看的空闲订阅。再次查看会重新订阅。
- **刷新页面。** 按 daemon 和 `logicalId` 恢复刷新前查看的会话，包括有文件的 Pi 会话。没有保存的 Mogu 会话 ID 时从新会话开始。其他空闲会话不自动加入「活跃」，从历史记录重新打开时仍可继续编辑草稿。
- **草稿与发送。** 每个会话和每个项目的新会话都有独立草稿，首次发送才创建会话。输入 `/` 查命令，`@` 模糊补全项目文件，文件名优先。粘贴、拖放或选择图片可附加 PNG、JPEG、GIF、WebP，合计最多 8 MiB。图片只留在当前页面内存。按 Enter 发送，忙时按能力插话或排队，Shift+Enter 或 Ctrl+J 换行；触屏手机（竖屏或横屏）按 Enter 换行、点「发送」发送，布局跟随软键盘，输入框和发送按钮保持可见。Esc 关闭浮层或中止，Alt+↑ 取回队列消息。输入框为空时按 ↑ 回溯本会话已发送的消息（由新到旧，不重复），按 ↓ 逐条返回直到恢复空白；编辑回溯的内容后方向键恢复移动光标，补全列表打开时方向键仍用于选择。
- **模型与速度。** `/model` 中用 Tab 或 Shift+Tab 切换后端筛选，↑↓ 与 Enter 选模，←→ 调整思考档位。原生 Codex 的速度同样在 `/model` 中选择。浏览器按 daemon、后端实例、提供方和模型记住思考档位与速度。速度仅在路由仍支持该档位时对 `next` 生效。选择 `auto` 清除速度偏好，沿用后端设置。Pi Fastmode 由扩展提供。
- **Codex 审批。** 「信任(目录名)」会记住界面显示的完整路径，自动批准工作目录完全相同的所有 Codex 会话的受支持请求，不包含子目录。操作本身不受目录限制。普通提问仍需回答。撤销方式见 [mogud.json](../docs/guide.zh-CN.md#mogudjson)。
- **跨实例发送。** 支持 `nativeHandoff` 时，选模只影响本视图。同实例继续原会话，跨实例或切回时新建会话，只有发起视图跟随。目标首条消息包含公开对话节选与本次请求，可能包含代码和敏感内容。历史图片、工具输出和内部推理不复制。运行中切换目标后输入会排队，派发前可撤销。审批与停止针对实际目标。
- **结果不明。** 按原操作 ID 查询回执。查不到时可「取回输入，不发送」，先核对原生历史。确认知悉仅结束等待。同步失败可点「重新同步」。参见[恢复步骤](../docs/guide.zh-CN.md#消息结束后仍提示写入被阻止怎么办)。
- **隐藏与删除。** 隐藏会保留原生历史与草稿，从恢复列表的「已隐藏」可还原。永久删除会清除草稿，删除 Codex 或旧版混合会话时一次确认涵盖全部原生成员和 Codex 派生子线程。只有按文件删除才提供强制删除。

### 阅读与设置

- 空白会话显示 Dashboard。项目支持添加、置顶、改名和删除。启用 planUsage 等提供侧栏底栏或 Dashboard 仪表的插件后，侧栏底部显示每周套餐额度，其他窗口和点数余额只在悬停或点按详情中逐项显示，Dashboard 的「插件仪表」显示与底栏相同的指标；planTodos 等插件启用计划后，todos 固定显示在消息区底部、紧贴工作状态行上方。侧栏和详情面板可以拖动调整宽度，双击边缘恢复。
- 对话支持流式 Markdown、代码高亮、图片、工具分组、Codex 协作状态与每轮统计。向上滚动会自动加载更早的历史。工具卡片可打开详情，Worker 任务可查看只读子会话。用 `/fork` 或「从此轮分叉」在新标签打开分支，原会话和草稿保持不变。首个 Pi 实例的兼容文件会话保留到所选回复结束；Codex 保留所选的完整已完成轮次，需要原生 `thread/fork` 支持 `lastTurnId`。
- 对话框和问卷显示在会话末尾，可暂时切换会话并保留输入，断线期间禁用。多个客户端先答先得。
- `/setting` 打开设置，在左侧（手机上为顶部）切换「外观」「首页」「插件」「连接」，也可用 `/setting appearance`、`/setting dashboard`、`/setting plugins`、`/setting connection` 直达。修改立即保存。外观组可调整语言、侧栏、内容宽度、思考过程和主题；首页组可调整组件布局和欢迎语。
- `/setting plugins` 可单独隐藏某个插件的 Dashboard 仪表，只影响本浏览器，不影响侧栏或其他客户端；Dashboard 中的「插件仪表」仍是总开关。离线或连接旧版 daemon 时，也可设置 `planUsage` 仪表的显隐。
- 在支持 `pluginSettingsV1` 的 daemon 上，可在插件设置中刷新列表、为所有客户端启停插件，还可逐条启停 `planUsage` 等插件的额度来源：条目以各实例实际上报的为准（如 `pi-codex`、`pi-claude`、`pi-fable`、`codex-codex`，不按供应商预填），由 daemon 保存，立即对所有客户端中该插件的侧栏底栏和 Dashboard 仪表生效，不影响其他插件；设置页不主动采集，需已启用的订阅者拿到数据后才有条目，停止采集的条目仍保留以便恢复。内容宽度可选 760、900 或 1200px，默认 900px。思考档位在 `/model` 中调整。`/reload` 重载当前对话所在 mogud 的插件和可热更新配置，对所有客户端生效。
- 切换语言只影响界面。消息、工具输出、路径和命令保留原文。
- 浏览器使用原生滚动、选区与剪贴板，Markdown 链接在新标签页打开。文件路径不会调用本机编辑器。没有内嵌终端。

### 开发与验证

在 `web/` 中运行 `npm ci` 后，用 `npm test`、`npm run typecheck` 和 `npm run build` 检查并构建。环境要求与 CI 检查见[贡献指南](../CONTRIBUTING.zh-CN.md#web-客户端)。

`npm run e2e` 构建一次，每个测试文件使用独立沙箱和 daemon，并行时可单独调度侧栏的 Todo 用例。在有 `taskset` 的 Linux 上，E2E 默认低优先级使用一半可用 CPU。独立运行 `npm test` 时 Vitest 默认也按可用 CPU 的一半限制 worker 数。两者均可用 `MOGU_CPUS=4` 或 `MOGU_CPUS=all` 更改预算。E2E 默认并发数为预算的四分之三（向上取整，最多 6 个），用 `MOGU_E2E_JOBS`（1–8）覆盖，设为 1 可串行运行。用 `MOGU_E2E_SHOTS=0` 关闭截图而保留全部测试。用 `npm run e2e -- e2e/smoke.spec.mjs` 只跑指定文件（多个文件串行），或用 `bash scripts/e2e.sh --routes` 只测试 Pi 和 Codex 双后端。脚本使用本机 Chromium、临时 daemon 与模拟后端。若 Playwright 缓存中没有 Chromium，可将 `MOGU_CHROMIUM` 设为浏览器可执行文件路径。截图保存在脚本输出的临时目录下的 `shots/`。这些测试不覆盖真实模型、登录、Worker 扩展、套餐额度或远程 `wss://` 连接。

新增功能时保持各功能目录独立，复用公共组件和翻译工具，渲染前净化 agent 输出。修改[公开协议](../docs/protocol.zh-CN.md)时同步更新 Web 类型定义。
