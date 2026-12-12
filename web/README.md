# Mogu Web

[简体中文说明见下文](#简体中文)

A browser client for [Mogu](../README.md), built with Vue 3, Tailwind CSS v4,
TypeScript and Vite. Like the terminal client it is just another client of the
public protocol: it connects to a running `mogud` over its WebSocket
([docs/protocol.md](../docs/protocol.md)), with no private channel, never reads
daemon files and never starts Pi.

Chromium and terminal tests exercise the same sandbox daemon with simulated Pi and Codex App Server subprocesses. They do not use real models or logins. In the model menu choose the backend instance for the next input. After a lost reply, check the original operation. Reloading only queries the receipt and reopens the session. Changing backends can disclose a history excerpt to the target. See [setup, privacy and rollback](../docs/guide.md#choosing-backends). Real Worker extensions, real plan usage, real-model Fastmode and remote `wss://` are not verified by these tests.

## Use

```sh
npm ci
npm run dev        # http://127.0.0.1:5174
npm run build      # type check, then a static site in dist/ (serve it from anywhere)
```

Start `mogud` separately, then pair this browser with it. On the daemon
host, `mogud --pair` opens a short pairing window and shows a seven-digit PIN,
a link and a QR code. In the page, "Add daemon" asks for the address (or the
link, which also fills in the PIN), the PIN, a name for this device and
whether to remember the pairing. The page sends the PIN on its own short
WebSocket (`…/pair`), then both the page and `mogud --pair` show the same
six-digit check code; only after the host approves that code does the page
get its own device credential (`mogu_dev_…`). The daemon is then saved in the
list; pairing never switches the daemon you are using (when none is
connected, "Connect" does). `localhost` is only the default address: this
computer's daemon is paired the same way. Any number of daemons can be
saved; one is connected at a time (see "Several daemons" below).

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
host) than the page: the daemon serves only WebSockets, while any static web
server serves `dist/` on its own port. When the page is opened over
`http://` from another computer, the address field suggests
`ws://<that host>:8765/ws`. Plain `ws://` is not encrypted: the PIN, the
device credential and every session can be read (and altered) by anyone on
the networks in between, so use it only on a trusted network (a home LAN, an
encrypted overlay such as EasyTier) and use `wss://` across the internet;
the pairing form shows this note for any `ws://` to another computer. Scan
with the phone's camera app or paste the link on an `http://` page: the
in-page scanner needs HTTPS. Each client is a separate device and pairs on
its own.

**Security.** A paired browser can do everything the daemon user can. The
page never holds the daemon's master token: it presents only its device
credential, as the WebSocket subprotocol `mogu.auth.<credential>` next to
`mogu.v1`, never in a URL, query or log; revoking the device on the daemon
host ends its access. A remote daemon is reached over `wss://` (TLS at a
trusted reverse proxy), through an SSH tunnel to this computer
(`ssh -L 8765:127.0.0.1:8765 host`, then `ws://127.0.0.1:8765/ws`), or —
from an `http://` page on a trusted network — over plain `ws://` (not
encrypted, see above). An `https://` page refuses plain `ws://` to another
computer and never sends a PIN or credential there.
By default the credential is kept only for the browser tab
(`sessionStorage`); tick "Remember" to keep it in `localStorage`. The saved
list of daemons holds no secret. The page has a strict Content Security Policy
(scripts from its own origin only, no inline scripts, no remote images or
fonts) and makes no network requests other than loading itself, the daemon
WebSockets (the connection and the pairing socket) and, after a failed
connection only, the daemon's unauthenticated `/healthz` (no credential, no
cookies, answer unread) to tell a refused pairing from a daemon that cannot
be reached.

## What it does

- **Several daemons**: a list of saved daemons in the switcher at the bottom
  left of the sidebar (click it): name, `host:port`, online or why not
  (offline, pairing no longer valid, incompatible, not paired, needs
  `wss://` — `ws://` to another computer from an `https://` page),
  sessions running there (`?` = waiting for an answer); the
  current one also shows mogud's version, protocol, host and uptime. Add
  (pairing), pair again, edit (name, address: a new address must be paired
  again) and remove (forgets the pairing here; revoke the device on the
  daemon host). Switching saves
  this daemon's drafts, resets everything that belongs to it (the Active list
  included) and starts the other on its New session with its own drafts and
  project; runs go on on the daemon you leave. Other daemons are probed with a short separate
  connection (`daemon.info`, `sessions.live`, closed again) when the
  switcher opens and every ~10 s while it stays open and the page is
  visible. A reload returns to the last successfully connected daemon if its credential is still available; pairing, probes and failed switches do not replace it. `/daemon [name]`.
- **Connection**: connect screen and pairing links (`#daemon=…&pin=…`); reconnects with
  backoff (a banner shows while it does); after a daemon restart the viewed
  session is reloaded from its file, and a session that was never saved is
  gone (its unsent text moves to New session). A request whose outcome is
  unknown is never retried.
- **RECENTS and ACTIVE**: click a session in RECENTS to view it (a saved one
  loads read-only, without starting Pi, until you send); New session is one
  draft per project that keeps its text, attachments and staged model until
  its first send. ACTIVE, below RECENTS, lists every session viewed in this
  page or created from a New session (with its first send), once each, in
  the order they joined, with the project name on every row. On page load or a daemon
  switch, all live sessions (including idle and other clients' sessions)
  join ACTIVE in the background once, leaving New session in view.
  Reconnecting does not add back closed rows. Both lists scroll together.
  A live session is subscribed immediately: while subscribed, an idle Pi
  is not reclaimed. Only its row is
  highlighted for the viewed session (RECENTS never is). Its marks are
  temporary: `?` while a session waits for an answer, and a green dot once a
  run ended while you looked elsewhere, until you view it; a running session
  only sweeps its title. Both section headings fold their list (a chevron
  shows on hover; the choice is remembered).
  Hovering a row shows ×: it closes at once, without asking, and only
  unsubscribes (never `session.close`), so a running task goes on and the
  daemon stops an idle Pi by itself; the session is not deleted, stays in
  RECENTS and keeps its draft. Closing the viewed one shows the next on the
  list, else the previous, else the New session. Subscriptions are also
  handled behind the scenes: after you look elsewhere, a session stays
  subscribed while it runs, waits for an answer or has no file yet, and an
  idle one for `IDLE_KEEP_MS` (5 minutes); at most `MAX_BACKGROUND` (8) loaded
  sessions stay subscribed besides the viewed one (the idle one left longest
  ago goes first). Both constants are in `src/stores/sessions.ts`. A session
  released this way stays on ACTIVE; viewing it again reloads it by file, with
  its draft, folds and unanswered dialog input still there. Drafts are kept
  per daemon by session file and by project.
- **Projects and sessions**: project picker (add with directory completion,
  pin, rename, delete; most recently used first), RECENTS of the current
  project only, with fork threads and live state (a working title has a
  normal-to-dim sweep, a session waiting for an answer shows `?`; no dots),
  ten rows until "Show more" (running and waiting ones stay in sight), ACTIVE below, resume, rename, delete, Todo of the
  current plan, plan usage (only plans with a known remaining share). The
  sidebar sits left or right, can be hidden on wide screens and is a drawer on
  phones; the sidebar and the details pane can be resized by dragging their
  edge (a double click, or Enter on the focused edge, puts the default width
  back; ←/→ resize from the keyboard).
- **Top bar**: the sidebar toggle, the viewed session's title and working
  directory (`~` for home; a long path loses its start, the full path is in
  the hover hint), its run state, the daemon connection (the dot says what it
  means on hover and opens the daemon switcher) and a ⋯ menu with existing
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
  web tools; compaction summaries, images, per-turn statistics and the running
  state; follows the end until you scroll up ("Latest" brings you back). The
  run state ("Working… 3s", or the last run's statistics) sits right above
  the input and does not scroll with the messages; the messages and the input
  share one column, so their edges line up. The column's text is at most
  900px wide by default; `/width 760|900|1200` (or "Content width" in the
  settings) changes it for every daemon, and it narrows with the window.
  Markdown is set for reading (15px, line height 1.7): long paths and URLs
  wrap, code blocks and wide tables scroll inside themselves, `- [ ]` task
  items show a box. `/thoughts [on|off]` (or the
  "Thinking process" setting) hides the model's thinking in every
  transcript, Worker recordings included; it is a global preference, shown by
  default. While hidden, tool calls that only thinking separated (in one run,
  with no visible text, error, user message or summary between them) form one
  group; the group keeps the key of its first call, so folding choices
  survive. It is not `/thinking`, which sets the model's thinking level.
- **Input**: one draft per session and per project's New session (kept across
  reloads), `/` commands (Mogu's and
  the session's), `@` files (also in a draft, by its directory), busy-turn steering or queueing, queued messages with "take back", Stop,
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
- **Fork**: "Fork from here" on your messages and `/fork` copy the
  conversation up to that turn's reply into a new session, which is then
  viewed (listed under its source); the source session and its draft are
  untouched.
- **Dashboard** on New session and sessions without messages: activity
  heatmap, today, worktree, models and
  tokens over 7 days, project and weekly activity, plan usage, shortcuts;
  widgets can be hidden and reordered.
- **Settings** (`/setting`): language (English, 简体中文), sidebar side,
  thinking process, theme (System or one of the named themes), dashboard
  layout and welcome text, connection. Each choice applies and is saved the
  moment it is made; there is no Cancel or Done, and closing the dialog (×,
  Esc or the backdrop) keeps everything. `/help` lists the keys and commands
  of this client.

### Routed sessions

The transcript starts with up to 64 KiB of recent items. Scrolling within two screens of the top prefetches up to 256 KiB and 256 older items. Large deferred messages load about one screen ahead, one read at a time. Placeholders are replaced in place; only a failed read shows a retry link.

When the daemon advertises `nativeHandoff`, choosing a model changes only this view. A send to the same backend instance continues the current native session. A send to another instance creates an independent session, even on a return trip. The daemon copies public conversation text into the first ordinary user message. The target may receive code and other sensitive information from the conversation. Earlier images, tool output and private reasoning are excluded. The original session stays in Recents and can be continued or deleted separately.

Only the sending view follows its operation to the new session. If a native approval is needed before acceptance, the view subscribes early to display that dialog. A definite pre-delivery failure returns the input and any in-memory attachments. While the source runs, a changed route queues the input for the next turn. Cancelling it before dispatch prevents the handoff.

On a daemon offering `modelRoutesV1`, the browser negotiates features on each connection. The composer’s model menu selects a backend/model **for the next turn**; opening the menu does not start a writer. With several backends the menu opens on the selected backend (or All if none is selected). Tab / Shift+Tab cycles filters without changing the selection; ↑↓ and Enter choose a model, ←→ adjusts thinking. Switching models or starting a fresh draft restores the last manual thinking level saved in this browser for that daemon, backend and model. If it is missing or unsupported, the browser tries `high`, `medium`, then `xhigh` and leaves the level unset if none is available. Pi Fastmode levels show their multipliers. For native Codex the model panel and `/fast` or `/ultrafast` use the model’s advertised service tiers. New drafts use the staged choice or the daemon’s available default route. If neither is available, explicitly select a backend and model. During a run on a matching route, Enter uses advertised intents. Without them it steers only a matching pure Pi file session without a queued next turn. Otherwise it requests **Next**. On a matching route the Steer button requests steering explicitly. Queued inputs and their Cancel buttons appear in the transcript. Cancel withdraws only an unsent entry. A lost reply is not permission to send again: use **Check receipt**. If no receipt is found, **Retrieve input without sending** puts the local copy into the draft. Check native history before sending again. Images survive only on the current page. Reload queries operations and reopens by `logicalId`, never by an empty file or by replaying a prompt.

The browser keeps unsent text by daemon and native session (or project draft before creation). It tracks which browser tab chose the route and submitted each pending request. Attachments stay in page memory only. On startup the app requests deletion of the legacy `mogu-input-images` IndexedDB database without waiting for it. An ambiguous submit keeps its input separate from editable drafts until its ID is checked. Acknowledging uncertainty ends waiting, not the daemon’s history check: only the daemon decides whether a new input may be written. An unresolved creation can be reviewed separately while starting a new blank session. A cancelled or interrupted unsent queue entry can return its text; its in-memory image bytes cannot be recovered after the page is lost. Browser storage is local to this browser profile and subject to its quota. Native approval dialogs display the requested action; declining does not grant permission.

When the active and next selections differ, the controls show both configurations. Route status also shows switch progress when the daemon reports it. The pending list follows the latest daemon metadata. A receipt lookup for an earlier input does not delay a new explicit submit on a bound session; an unresolved creation is checked without starting another session. A definite refusal before dispatch restores the text and any attachments still in memory. A lookup miss, turn failure or interruption **after delivery** is not proof of non-delivery. Nothing is resent automatically. If transcript sync fails, **Retry sync** reloads only the subscription. The history lists show backend scan progress and availability. Hidden live sessions stay out of Recents and Active; choose **Hidden sessions** in Resume to restore one. An open picker refreshes its current scope without clearing the title filter when another client hides or restores a session.

### Differences from the terminal client

- No tabs: the terminal client keeps open tabs; here you choose which
  session to view, ACTIVE entries with a session ID can reopen without a file, and
  subscriptions are managed for you (see **RECENTS and ACTIVE** above).
- Keys follow the browser: Enter sends (steers or queues while busy), Shift+Enter or Ctrl+J adds a line,
  Esc stops a run (or closes the top
  layer), Alt+↑ takes queued messages back. Terminal keys that browsers keep
  for themselves are not bound.
- Copying uses the browser (`navigator.clipboard` and ordinary text
  selection), not OSC 52. Links in Markdown open in a new browser tab; file
  paths are not opened in `$EDITOR`.
- Scrolling and text selection are the browser's own (native scrollbars,
  select and copy as on any page); there is no terminal-style overlay.
- There is no embedded terminal.

## Develop

```sh
npm test           # vitest: every tests/**/*.test.ts and src/**/*.test.ts
npx vue-tsc --noEmit
npm run e2e        # real Chromium + sandboxed mogud + synthetic stdio backends
bash scripts/e2e.sh --routes  # only the separately configured Pi/Codex browser suite
```

`scripts/e2e.sh` sources `../tests/e2e-env.sh` (an isolated `HOME`, state
and agent directory under `/tmp/mogu-e2e.*`), builds `mogud` into that
sandbox, starts it with the fake Pi and its Worker bridge
(`MOGU_TEST_BRIDGE=worker`), builds the app and runs `e2e/*.spec.mjs` with
`node --test` and `playwright-core`. Pass files to run only some specs. It
never downloads a browser: it uses the local Playwright cache
(`PLAYWRIGHT_BROWSERS_PATH`, default `~/.cache/ms-playwright`) or
`MOGU_CHROMIUM`. Screenshots are written to `$MOGU_E2E/shots`. Pages opened
with `e2e/helpers.mjs` use the `en-US` locale (pass `{ locale }` to change
it), pair through the real form (`pairPage`, `pairForm`: a PIN from the
daemon's private socket, the check code read from the page and approved there;
`pairCredential` pairs a Node-side client) and fail on page errors, on the
master token or a device credential in the console and on any request
other than the app, the daemon WebSockets and their `/healthz` (pass
`{ daemons: [url] }` for more daemons). `startDaemon(name)` in
`e2e/helpers.mjs` starts another sandbox mogud with its own directories and
private socket; `e2e/daemons.spec.mjs` uses it to switch between two daemons. `e2e/journey.spec.mjs` walks
through every feature at desktop, tablet and phone sizes in both themes,
with a second page on the same session and a daemon restart.

`tests/contract.test.ts` reads `../internal/proto/proto.go` and
`../internal/view/*.go` and fails when a method, event, error code, reason or
JSON field exists there but not in `src/protocol/types.ts`. Update the types
whenever the Go side changes. `tests/security.test.ts` fails when `v-html`
is bound to anything but the sanitizing renderers (listed in the test), or
when code writes HTML into the DOM or makes network requests of its own.

## Layout

```
src/
  protocol/   types.ts (wire types, MethodParams/MethodResults), client.ts,
              apply.ts (patch semantics of internal/proto/apply.go), errors.ts
  stores/     connection, daemons (saved daemons, switching), daemon,
              workspace, sessions (views), ui, prefs
  ext/        extension points (registries)
  ui/         Button, Icon, Modal, Popover, ListBox, Tooltip, Spinner,
              Region, Markdown (+ markdownView.ts)
  lib/        i18n (t), format, markdown, highlight, quota, clipboard,
              storage, media, id, daemonurl, pairing (links, the pairing exchange)
  styles/     theme.css (design tokens), main.css
  shell/      App, ConnectScreen, AppShell, MainHeader, PaneResizer, Logo
  features/   one folder per feature, installed automatically
tests/        vitest unit, contract and security tests
e2e/          browser tests (node --test + playwright-core)
scripts/      e2e.sh
```

Each `src/features/<name>/index.ts` exports `install()`;
`src/features/index.ts` imports every folder with `import.meta.glob` and calls
it. A feature only uses `src/ext`, `src/stores`, `src/ui`, `src/lib` and
`src/protocol`, **never another feature's files**. Shared helpers belong in
`src/lib` (pure) or `src/ui` (components).

| Folder | Provides | Commands |
| --- | --- | --- |
| `sidebar` | projects, New session, RECENTS, resume, rename/delete, Todo, plan usage | `/project`, `/resume`, `/name`, `/delete`, `/sidebar` |
| `transcript` | `TranscriptView` (region `transcript`), messages, tool groups, images, Copy action, run state above the composer | `/thoughts` |
| `tools` | cards and the details page of bash, read, edit, write, codemode and the generic `*` | |
| `composer` | input, completion, steering, queue, images, footer, model panel | `/new`, `/abort`, `/compact`, `/model`, `/thinking` |
| `dialogs` | inline extension dialogs and questionnaire (region `transcript.after`), time limits, hint for other sessions | |
| `notices` | toasts, localized `session.notify`, statuses and widgets | |
| `dashboard` | home view of New session and empty sessions, its settings section, help | `/dashboard`, `/help` |
| `settings` | settings dialog: language, sidebar, content width, thinking process, theme, connection | `/setting`, `/theme`, `/language`, `/width` |
| `inspector` | details pane frame; cards and pages of ask_question, update_plan and the web tools | |
| `worker` | Worker batch card, task conversation page, brief fallback | |
| `fork` | "Fork from here", turn picker | `/fork` |
| `daemons` | daemon switcher (region `sidebar.daemon`), connect screen card (region `connect`), pairing form and QR scanner, edit form, probes | `/daemon` |

## Interfaces

### Extension points (`src/ext`)

Every `register*` returns an unregister function.

```ts
registerToolCard(name: string, spec: { card: Component; detail?: Component; match?: (item: Item) => boolean; order?: number })
  // name = Item.toolName, or "*" for the fallback; matchers win over plain names.
  // Cards and details get ToolCardProps { item, tab: Tab | null, session, readonly }.
  // From a read-only recording without a tab, details open as a nested page.
resolveToolCard(item: Item): ToolCardSpec | undefined

registerMessageAction(role: string /* Item.role or "*" */, action: {
  id: string; label: () => string; icon?: string; order?: number
  when?: (ctx: MessageActionContext) => boolean
  run: (ctx: MessageActionContext) => void | Promise<void>
})  // ctx = { item, index, tab, session, readonly }

registerRegion(id: RegionId, component: Component, opts?: { order?: number; when?: () => boolean })
  // RegionId: 'sidebar' | 'main.empty' | 'main.header' | 'transcript' | 'transcript.after'
  //   | 'composer' | 'composer.above' | 'composer.footer' | 'overlay' | 'inspector' | 'toasts'
  //   | 'sidebar.daemon' | 'connect'
  // Single regions (sidebar, main.empty, transcript, composer, inspector, toasts,
  // sidebar.daemon, connect)
  // show the last registration; the others show all, in order.
  // Props: main.empty, composer, composer.above, composer.footer get { tab: Tab | null };
  // transcript gets TranscriptProps; transcript.after gets TranscriptAfterProps
  // { tab: Tab | null; session: string; readonly: boolean } and is rendered at the
  // end of the active tab's scrolling transcript (never in read-only recordings).

registerCommand({ name, description: () => string, args?, available?(ctx), run(ctx), order? })
  // "/name args" typed in the composer; ctx = { tab, args }. Unregistered
  // slash text is sent to Pi as a prompt. runCommand(text, tab), parseCommand(text).

registerSettingsSection({ id, title: () => string, component, order? })
  // A section saves each change itself, at once: the dialog has no Cancel or
  // Done and nothing to roll back.
```

`TranscriptProps` (props of `TranscriptView`, region `transcript`):
`{ items: Item[]; readonly?: boolean; session?: string }`. Render a read-only
recording with `<Region id="transcript" single :items="…" readonly />`.

Two more contracts between features (they may not import each other):

- **Tool folding.** The transcript's tool group provides `'mogu:tool-fold'`
  (`inject<ToolFold>('mogu:tool-fold')`, see `features/transcript/autofold.ts`):
  every tool card starts folded; `edit`, `write` and `worker` open while they
  run and fold about 3 s after they end; a fold chosen by the user wins and is
  kept per session and tool ID. An open card shows a short preview only; the
  full content is on its details page.
- **`tool.codemode.detail`** (custom region, props `ToolCardProps`): drawn at
  the end of a codemode call's details page by the tools feature; the worker
  feature registers the formatted view of Worker calls made by the script.

The main column: `COLUMN_CLASS` (from `src/ext`) is the width and side
padding shared by the transcript, `composer.above` and the composer; put the
content of anything shown in those places inside it. Its text is at most
`--mg-column` wide (set on `<html>` from `ui.columnWidth`: 760, 900 or
1200px), plus `px-4 sm:px-6`. The transcript writes
the width of its scroll bar to the CSS variable `GUTTER_VAR`
(`--mg-transcript-gutter`), and the shell pads the area under the transcript
by it, so both are centred on the same width.

### Stores (`src/stores`)

- `connection`: `connection` (state, error, generation, url),
  `connect(target)`, `disconnect()`, `call(method, params, opts)`,
  `onEvent(event, fn)`, `onReady(fn(info, { generation, restarted, first }))`,
  `onLeave(fn)` (before onReset, while the old daemon's state is there),
  `onReset(fn)`, `retryNow()`, `newClient(url, credential)` (a separate client
  for probes), `normalizeURL()` (drops query, fragment and user info). Listeners survive
  reconnects and switches; `generation` never repeats in a page. `call`
  is typed per method: parameters are checked against `MethodParams` (so a
  field name that is not on the wire does not compile) and results come from
  `MethodResults`.
- `daemons`: `daemons` (profiles, current, previous, switching, failure,
  panel, pairRequest, pairLink, legacyLink), `DaemonProfile` (id, url, name,
  remember, hostname, version, lastUsed, deviceId, legacy), `loadDaemons()`
  (migrates the address of earlier versions; deletes their tokens unread),
  `addProfile()`, `updateProfile()`, `addPairedDaemon()`, `removeProfile()`,
  `credentialOf()`, `isPaired()`, `forgetCredential(id)`, `requestPairing(id?)`,
  `profileLabel()`, `sortedProfiles()`, `switchTo(id)`,
  `disconnectDaemon(forget?)`, `checkDaemon(url, credential)`, `classify()`,
  `statusText()`, `statusHelp()`, `openDaemonPanel()`. Storage:
  `mogu.web.v1:daemons` (localStorage; the list, never a secret),
  `mogu.web.v1:daemon-credential:<id>` (sessionStorage always, localStorage
  only when remembered), per-daemon preferences under
  `mogu.web.v1:daemon:<url>:…` (moved with an edited address, dropped with
  a removed daemon).
- `daemon`: `daemon` (info, skew, live, projects, projectsLoaded,
  projectsSupported, usage, usageSupported, fast, fastSupported,
  historyVersion), `daemonNow()`, `liveSession()`, `liveByFile()`,
  `refreshLive()`, `refreshProjects()`, `applyProjects()`.
- `workspace`: `workspace` (project, cwd), `selectProject()`, `setCwd()`,
  `reconcileWorkspace()`. The selection is per page, remembered per daemon.
- `sessions`: `sessions` (tabs: this page's session views, not shown as tabs;
  activeId: the viewed one; active: the Active list, ids in joining order,
  memory only), `activeTab`, `activeTabs`, `closeSession(id)` (off the Active
  list: unsubscribe only, keeps the draft by `logicalId` or, without one, by file, views the neighbour or New
  session), `Tab` (id, session, file, cwd, phase
  `draft|opening|subscribing|ready|parked`, snapshot, draft, pending, sending,
  unread, staged), `newDraft(cwd?)` (the project's one New session),
  `openSession({ logicalId?, session?, file?, cwd? })` and `activate()` (view a session;
  a parked one reloads by file), `forgetSession({ file?, session? })` (after
  a delete), `IDLE_KEEP_MS`, `MAX_BACKGROUND`, `sweep()`, `send(id,
  text, { behavior?, images? })`, `abort()`, `setDraft()`, `setStaged()`,
  `resubscribe()`, `getTab()`, `tabBySession()`, `tabByFile()`, `tabMeta()`,
  `isBusy()`, `isDraft()`, `isEmptyTab()`, `tabTitle()`.
- `ui`: `ui` (theme, sidebarSide, sidebarHidden, sidebarWidth,
  inspectorWidth, columnWidth, drawerOpen, toasts, layers, inspector pages),
  `setColumnWidth(760 | 900 | 1200)`, `setPaneWidth()`, `resetPaneWidth()`,
  `PANE` (default, min and max of the sidebar and details widths),
  `toast(level, text, { title?, ms? })`, `openLayer(component, props)` (the
  component gets `@close`), `closeLayer()`, `openInspector({ key, title,
  component, props })`, `pushInspector()`, `backInspector()`,
  `closeInspector()`, `setLanguage()`, `setTheme()`, `setSidebarSide()`,
  `setSidebarHidden()`, `setPaneWidth()`.
- `prefs`: `loadPref(key, fallback, scope)`, `savePref()`, `usePref()`;
  scope `global` or `daemon` (keyed by the daemon URL).

Drafts stay local until the first send. Routed creation uses `session.new`, `session.subscribe`, then `session.submit`. On daemons advertising `nativeHandoff` the browser includes the chosen route and thinking level in each submit. Older route-aware daemons still use `session.selectRoute`. Legacy file clients use `session.prompt`.

The store buffers patches while subscribing and resubscribes on a revision gap. It reopens by `logicalId` or by file for legacy Pi sessions. A background release uses `session.unsubscribe`, leaving running tasks alone. The browser keeps a routed input with an unknown outcome separate from editable drafts until its receipt is checked. No message is automatically resent.

### Shared components and helpers

- `Popover` (`src/ui`): a panel teleported to `<body>` with fixed position,
  flipped when there is no room and kept inside the window, also when its
  content grows. Props: `open` (v-model), `placement`, `align`, `width`,
  `panelClass`, `escape` (false when the content handles Esc), `gap`.
- `Markdown` (`src/ui`): sanitized Markdown with code Copy buttons and lazily
  loaded code languages; with an `id` a finished text renders once from a
  cache and a streaming one at most once per frame.
- `src/lib/highlight.ts`: language of a file path, lazy highlight.js
  languages for paths and Markdown fences.
- `src/lib/quota.ts`: plan usage shown by the sidebar and the dashboard
  (`knownQuotas`, `quotaShort`, `quotaTone`, `quotaCountdown`).
- `src/lib/format.ts`: `oneLine`, `truncate`, `compactNumber`, `tokenBadge`,
  `percent`, `duration`, `relativeTime`, `baseName`, `displayPath`,
  `prettyJSON`.

### Language

`t(english, chinese)` from `src/lib/i18n` returns the text of the current
language (`en` or `zh`; default from the browser, saved by Settings). Only
Mogu's own interface text is translated. User input, model replies, tool
output, paths, names, commands, key names and protocol values are shown as
they are.

### Design tokens (`src/styles/theme.css`)

Edit palette colors in `src/styles/palettes.ts`. Vite expands the palette
rules into `main.css` before Tailwind runs. Soft colors use the palette's
own accent and status colors. The dark OS fallback shares the Dark palette.

Use the utilities, never raw colors or ad-hoc sizes. `<html data-theme>` is
the choice (`system` or a theme id), `data-palette` the palette in use; every
palette defines every color token (`tests/themes.test.ts` checks that, the
contrast of text on each background, and that the user bubble and selection
belong to the accent's family).

**Surfaces and text.** `bg-bg` (page), `bg-panel` (sidebar), `bg-surface`
(cards, inputs), `bg-elevated` (menus, popovers, dialogs), `bg-code`;
`border-line` (default), `border-line-strong` (emphasis); `text-fg`,
`text-muted` (secondary), `text-dim` (tertiary: timestamps, hints).

**One accent family.** `bg-accent`/`text-accent` for the primary action (the
send button), links, focus and progress; `bg-accent-soft` for small accent
badges; `bg-user` for your message bubbles (the accent washed into the
page); `text-on-accent` on `bg-accent`. Do not use other blues or teals.

**States.** `hover:bg-hover`; selected rows and options use `bg-selected`
(a quiet, mostly neutral overlay) with `text-selected-fg font-medium` (the
text carries the selection, not a strong background; ACTIVE rows keep the
normal weight); keyboard focus is the
global `:focus-visible` ring (`--mg-focus`; `outline-focus`/`ring-focus` if a
component draws its own); disabled controls are dimmed globally (opacity
0.45), not recolored. Status colors: `text-danger`/`bg-danger-soft`,
`text-warning`/`bg-warning-soft`, `text-success`/`bg-success-soft`,
`bg-status-done` (the "finished while away" dot).

**Meters** (plan usage rings and bars): `stroke-meter`/`bg-meter` on
`stroke-meter-track`/`bg-meter-track`, neutral by default; switch to warning
or danger only when the level calls for it.

**Type scale** (px, fixed): `text-caption` 11 (section headings, badges,
timestamps), `text-meta` 12 (secondary lines, status rows, stats), `text-ui`
13 (lists, menus, tool headers, most controls), `text-control` 14 (inputs,
dialogs, the composer), `text-body` 15 / 1.7 (reading text), `text-mono` 13 /
1.6 with `font-mono` (code, output, logs). Each sets its own line height.

**Spacing and shape.** Tailwind's 4px grid (`p-1` = 4px …); `h-bar` (48px:
the top bar and the sidebar's project head, which line up), `h-row` (32px: a
list row or small control). Radii: `rounded-control` (6px: buttons, rows,
inputs), `rounded-card` (12px: cards, code blocks, panels), `rounded-bubble`
(18px: message bubbles). Shadows: `shadow-soft` (a hairline lift) and
`shadow-pop` (menus, popovers, dialogs only).

**Text helpers** (`src/styles/main.css`): `.md` rendered Markdown at 15px /
1.7 (`<Markdown compact>` adds `.md-compact`, 14px / 1.6, for narrow panes);
`.mg-log` monospace output and logs at 13px / 1.6 that wrap at the edge
(`.mg-log-scroll` to scroll sideways instead); `.mg-path` paths that wrap at
any character; `.mg-sweep` the working title.

Icons come from `src/ui/icons.ts` through `<Icon name>`; do not draw text
glyphs or local SVGs instead.

### Untrusted content

Only `renderMarkdown()` / `renderCode()` from `src/lib/markdown.ts` may feed
`v-html` (in `src/ui/Markdown.vue` and `src/features/tools/CodeView.vue`;
`tests/security.test.ts` keeps it that way): raw HTML is escaped, output is
sanitized with DOMPurify, links are limited to `http(s)` and `mailto` (new
tab, no referrer) and images are never loaded. Everything else (model text
outside Markdown, tool output, names, widgets, notices) is interpolated as
text.

---

## 简体中文

Mogu 的浏览器客户端，使用 Vue 3、Tailwind CSS v4、TypeScript 和 Vite。与终端客户端一样，它只是公开协议的一个客户端：通过 WebSocket 连接正在运行的 `mogud`，没有私有通道，不读取 daemon 的文件，也不启动 Pi。Chromium 与终端联动测试使用同一沙箱 daemon 和模拟 Pi/Codex App Server 子进程，未调用真实模型或登录服务。模型菜单选择下一条输入的后端。丢回执后按原操作 ID 查询，刷新不会重发。切换可能向目标披露历史节选，见[配置、隐私与回滚](../docs/guide.zh-CN.md#选择后端)。真实 Worker 扩展、套餐用量、真实模型 Fastmode 和远端 `wss://` 不在这些测试的验证范围。

- **跨后端发送**：daemon 声明 `nativeHandoff` 时，选模只改变本页面当前会话的下次发送目标。同一后端实例继续原生会话。跨实例发送时，daemon 将公开对话和本次请求合成新会话的第一条普通用户消息。代码和其他敏感信息可能随文本发给目标后端，历史图片、工具输出和内部推理不随之发送。只有发起操作的视图会切换，提前到达的审批也可在此处理。原会话仍在“最近”中，可以独立继续或删除。再次切回也会新建会话。运行中切换目标后发送会排队，派发前取消不会交接。
- **运行**：`npm ci`，`npm run dev`（http://127.0.0.1:5174），`npm run build` 先做类型检查再生成静态站点。先在 daemon 主机运行 `mogud`，再用 `mogud --pair` 打开短时配对窗口：它显示 7 位 PIN、链接和二维码。页面中“添加 daemon”填写地址（或粘贴链接，PIN 会自动填入）、PIN、本设备名称和是否记住配对；页面通过独立的短连接（`…/pair`）发送 PIN，双方显示同一个 6 位校验码，宿主机确认后页面才获得自己的设备凭据（`mogu_dev_…`）。配对完成只保存到列表，不会切换正在使用的 daemon（未连接时可点“连接”）。`localhost` 只是默认地址，本机 daemon 同样需要配对。手机可用系统相机扫描二维码打开 `https://…/#daemon=<地址>&pin=<PIN>` 链接，或在表单中用“扫码配对”（浏览器 `BarcodeDetector`，只在本机识别，读到后立即关闭摄像头；不可用时提示改用系统相机或粘贴链接）。链接只预填表单，地址片段会立即从地址栏清除，确认目标后才配对。旧的 `#url=…&token=…` 链接被清除并忽略，旧版本保存的 token 会被直接删除，相应 daemon 显示“未配对”，需重新配对。页面可用的地址只取决于页面自身的协议：通过 `https://` 打开的页面使用 `wss://`（以及本机 `localhost`、`127.0.0.1`、`::1` 的 `ws://`，如 SSH 隧道）；其他 `ws://` 会被浏览器按混合内容拦截，页面提示「https 页面需要 wss://，或改用 http:// 打开 Mogu Web」。通过 `http://` 打开的页面可以对任意主机使用 `ws://` 或 `wss://`，例如用 `mogud --listen 192.168.31.141:8765` 启动的 daemon。地址一律不能带用户名、查询参数或片段。无需任何构建期配置；daemon 通常与页面不在同一端口（或主机）：daemon 只提供 WebSocket，`dist/` 由任意静态 Web 服务器在自己的端口提供。页面从其他电脑通过 `http://` 打开时，地址栏默认建议 `ws://<该主机>:8765/ws`。明文 `ws://` 不加密：所经网络上的任何人都能读取（甚至篡改）PIN、设备凭据和全部会话内容，只在可信网络（家庭局域网、EasyTier 等加密组网）内使用，跨公网请用 `wss://`；配对表单对任何连到其他电脑的 `ws://` 都会给出提示。`http://` 页面内无法扫码，请用系统相机扫码或粘贴链接。每个客户端都是独立设备，需要分别配对。
- **多个 daemon**：可保存多个 daemon，一次连接一个。点击侧栏左下角打开切换面板：列出名称、`host:port`、在线状态（离线、配对已失效、协议不兼容、未配对、需要 wss://——`https://` 页面上连到其他电脑的 `ws://`）和运行中的会话数（`?` 表示等待应答），当前项另显示 mogud 版本、协议、主机和运行时长；可添加（配对）、重新配对、编辑（名称、地址；更换地址后需重新配对）和移除（清除本机配对；如需吊销请在 daemon 主机上操作）。切换时保存当前 daemon 的草稿、清空属于它的状态（包括“活跃”列表），目标 daemon 从新会话开始，草稿和项目按它自己的保存；离开的 daemon 上的任务照常运行。面板打开且页面可见时，约每 10 秒用独立的短连接（`daemon.info`、`sessions.live`，随即关闭）检测其他 daemon。刷新后会连接上次成功连接的 daemon（需仍有配对凭据）；仅配对、探测或切换失败不会覆盖该记录。命令 `/daemon [名称]`。列表存 localStorage（`mogu.web.v1:daemons`，不含任何秘密）。
- **安全**：配对后的浏览器拥有 daemon 用户的全部权限。页面从不持有 daemon 的主 token，只以 WebSocket 子协议 `mogu.auth.<凭据>`（与 `mogu.v1` 一起）出示自己的设备凭据，不放进 URL、查询参数或日志；在 daemon 主机上吊销设备即可终止其访问。远程 daemon 通过 `wss://`（可信反向代理终止 TLS）、连到本机的 SSH 隧道（`ssh -L 8765:127.0.0.1:8765 host` 后用 `ws://127.0.0.1:8765/ws`），或在可信网络内从 `http://` 页面使用明文 `ws://`（不加密，见上）访问；`https://` 页面拒绝连到其他电脑的明文 `ws://`，也不会向其发送 PIN 或凭据。凭据默认只保存在当前标签页（sessionStorage），勾选“记住”才写入 localStorage。页面启用严格的 CSP（只加载自身脚本、无内联脚本、不加载远程图片和字体）；除了加载页面本身和 daemon 的 WebSocket（连接与配对），只在连接失败后请求 daemon 无需认证的 `/healthz`（不带凭据和 cookie，不读取响应），用来区分配对被拒和连不上。
- **最近与活跃**：在“最近”点哪个会话就查看哪个（已保存的会话只读加载，发送前不启动 Pi）；“新会话”是每个项目一份草稿，首次发送前文字、附件和暂存的模型都保留。“最近”下方的“活跃”列出本页面查看过的会话和由新会话首次发送创建的会话，每个只出现一次，按加入先后排列，每行都以项目名开头。加载页面或切换 daemon 时，首次收到的所有活跃句柄（含空闲及其他客户端打开的会话）在后台加入，当前仍查看新会话；重连不会加回已关闭的行。两区一起滚动。后台加入时立即订阅；有订阅者的空闲 Pi 不会被回收。正在查看的会话只在“活跃”里高亮，“最近”里不高亮。行上的标记都是临时的：等待应答时显示 `?`，在你看别处时跑完的显示绿点（查看后消失）；运行中只有标题扫光，没有圆点。“最近”和“活跃”的标题悬停时出现箭头，点击可整个收起或展开，并会记住。悬停行右侧出现 ×，点击立即关闭、不需确认，只发 `session.unsubscribe`、从不 `session.close`：正在运行的任务照常继续，空闲的 Pi 由 daemon 自行回收；会话不会被删除，仍在“最近”里，草稿保留。关闭正在查看的会话后转到列表里的下一个（没有则上一个），列表空了就回到新会话。订阅另由客户端在后台自动管理：离开后，运行中、等待应答或尚未保存文件的会话保持订阅；空闲的会话再保留 `IDLE_KEEP_MS`（5 分钟），同时最多保留 `MAX_BACKGROUND`（8）个后台会话（先退最久没看的空闲会话），两个常量都在 `src/stores/sessions.ts`。这样退订的会话仍留在“活跃”里，再次查看时按文件重新加载，草稿、折叠和内嵌对话里未提交的内容都还在。草稿按 daemon、会话文件和项目保存。
- **功能**：连接与自动重连（daemon 重启后按文件重新加载正在查看的会话，从未保存的会话已不存在，其未发送的文字移到新会话）；项目（按最近使用排序、置顶、目录补全）、只含当前项目、带分支缩进和运行状态的“最近”（运行中的标题有一道暗带扫过，等待应答显示 `?`，没有圆点；默认显示 10 条，“展开显示”看其余，正在查看、运行或等待中的行始终可见）、“活跃”列表、Todo、套餐用量（只显示剩余额度已知的套餐）；侧栏可左右切换、宽屏可隐藏、手机上为抽屉，侧栏和详情面板可拖动边缘调宽（双击或在聚焦的边缘上按 Enter 恢复默认宽度，←/→ 用键盘调整）；顶部栏有侧栏开关、当前会话标题与工作目录（悬停看完整路径）、运行状态、daemon 连接状态（悬停说明含义，点击打开 daemon 切换）和 ⋯ 会话菜单（重命名、从某一轮分叉、复制工作目录或会话文件路径、关闭、删除）；流式 Markdown、代码高亮、工具卡片与分组、Worker、图片和每轮统计；每个会话独立草稿、每个项目一个新会话草稿、`/` 命令与 `@` 文件补全（草稿也可按目录补全）、引导与 follow-up、排队与取回、图片附件、模型/思考档位/Fastmode 面板；运行状态行固定在输入框上方、不随消息滚动，消息列与输入框等宽对齐；正文区最大宽度默认 900px，可用 `/width 760|900|1200` 或设置里的“内容宽度”切换（对所有 daemon 生效），窗口较窄时自动收窄；Markdown 按阅读排版（15px、行高 1.7），长路径和 URL 自动换行，代码块与超宽表格在自身内横向滚动，`- [ ]` 任务项显示为方框；`/thoughts [on|off]`（或设置里的“思考过程”）在所有对话（包括 Worker 子会话）中显示或隐藏模型的思考过程，是全局偏好，默认显示；隐藏时，同一轮里只隔着思考（中间没有可见正文、错误、用户消息或摘要）的工具调用合并为一组，分组沿用第一次调用的标识，折叠选择不会丢失；它不同于设置模型思考档位的 `/thinking`；扩展对话与问卷以卡片形式显示在该会话消息列表末尾（不弹窗，可以先不回答、切到别的会话，回来时已选和已输入的内容仍在；断线时禁用）；详情面板与 Worker 子会话（只读、实时、读不到时显示简要页，内嵌工具详情可返回）；从此轮 fork；Dashboard；设置（语言、侧栏、内容宽度、思考过程、主题、Dashboard、连接；每次点击或输入都立即生效并保存，没有“取消/完成”，关闭弹窗不会撤销）。
- **与终端客户端的差异**：没有标签（终端客户端有标签，Web 端点哪个看哪个，“活跃”列表只在本页面内存中，订阅自动管理）；键位按浏览器习惯（Enter 发送、Shift+Enter 或 Ctrl+J 换行、忙时 Enter 按 daemon 能力引导或排队、Esc 中止或关闭弹层、Alt+↑ 取回）；复制用浏览器剪贴板和原生选择，不用 OSC 52；Markdown 链接在浏览器新标签页打开，不用 `$EDITOR` 打开文件；滚动和文字选择使用浏览器原生方式；没有内嵌终端。
- **测试**：`npm test`（`tests/**` 与 `src/**` 下的全部单元、契约和安全测试）、`npx vue-tsc --noEmit`、`npm run e2e`（真实 Chromium + 沙箱 mogud + 带 Worker 桥的假 Pi，不下载浏览器，截图在 `$MOGU_E2E/shots`；`e2e/journey.spec.mjs` 在桌面、平板、手机和明暗主题下走完全部功能，并覆盖第二个页面和 daemon 重启）。
- **约定**：功能目录 `src/features/<名>/` 只通过 `src/ext`、`src/stores`、`src/ui`、`src/lib`、`src/protocol` 交互，不互相引用；共用的纯函数放 `src/lib`，组件放 `src/ui`。界面文案用 `t(英文, 中文)`；用户输入、模型回复、工具原文、路径、命令和协议值不翻译。`v-html` 只能绑定 `src/lib/markdown.ts` 的消毒结果，由 `tests/security.test.ts` 守护。
