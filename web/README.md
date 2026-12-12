# Mogu Web

[简体中文](#简体中文) · [Documentation](../docs/README.md) · [Use](#use) · [Sessions](#routed-sessions) · [Develop](#develop) · [Interfaces](#interfaces)

A browser client for [Mogu](../README.md), built with Vue 3, Tailwind CSS v4,
TypeScript and Vite. Like the terminal client it is just another client of the
public protocol: it connects to a running `mogud` over its WebSocket
([docs/protocol.md](../docs/protocol.md)), with no private channel, never reads
daemon files and never starts backend processes.

[▶ Watch the Mogu demo](../docs/media/mogu.mp4) · 15 seconds · Simulated session

Chromium and terminal tests exercise the same sandbox daemon with simulated Pi and Codex App Server subprocesses. They do not use real models or logins. In the model menu choose the backend instance for the next input. After a lost reply, check the original operation. Reloading only queries the receipt and reopens the session. Changing backends can disclose a history excerpt to the target. See [setup, privacy and rollback](../docs/guide.md#choosing-backends). Real Worker extensions, real plan usage, real-model Fastmode and remote `wss://` are not verified by these tests.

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
host) than the page: the daemon serves WebSockets and `/healthz`, while any static web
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
  again) and remove (forgets the pairing here). Revoke access separately on the
  daemon host. Switching saves this daemon's drafts and opens the other
  daemon's workspace. Runs continue on the daemon you leave. Other daemons are probed with a short separate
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
- **ACTIVE** lists sessions viewed or created here in joining order, with the
  project name on each row. The initial live list also adds visible sessions
  in the background, including other clients' sessions. Reconnecting does not
  add back closed rows. The current session is highlighted in ACTIVE.
  A spinner follows a running title, `?` marks a pending question and a green
  dot marks a run that finished while you were away. Viewing it clears the dot.
  Both section headings fold their lists and remember the choice.
- **Closing a view.** Hover and click × to unsubscribe. The task keeps
  running and the history and draft remain. Closing the viewed entry opens
  the next one, then the previous one if needed, or New session if none remain.
  Browsing elsewhere keeps active work, dialogs and unsaved sessions subscribed.
  Idle background subscriptions are released after five minutes or sooner
  when more than eight views are loaded in the background. The least recently
  viewed idle entry goes first. See `IDLE_KEEP_MS` and `MAX_BACKGROUND` in
  [sessions.ts](src/stores/sessions.ts). Released views can reopen from ACTIVE.
- **Reloading.** With logical sessions enabled, the browser restores saved
  ACTIVE entries for this daemon and checks their titles against history.
  A complete lookup can prune a vanished idle entry while preserving its draft.
  Failed or partial lookups and unresolved inputs keep their entries. A saved
  view without a file, or one tracking a native handoff receipt, can reopen
  automatically. Otherwise the page starts on New session.
- **Projects and sessions**: project picker (add with directory completion,
  pin, rename, delete; most recently used first), RECENTS of the current
  project only, with fork threads and live state (a working title has a
  normal-to-dim sweep, a session waiting for an answer shows `?`; no dots),
  ten rows until "Show more" (running and waiting ones stay in sight), ACTIVE below, resume, rename, delete, Todo of the
  current plan, plan usage (only plans with a known remaining share). The
  sidebar sits left or right, can be hidden on wide screens and is a drawer on
  phones. Switching projects keeps the drawer open. The sidebar and the details pane can be resized by dragging their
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
  web tools, Codex collaboration calls and agent states, compaction summaries, images, per-turn statistics and the running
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
- **Fork**: on a compatible file session from the first Pi instance, "Fork from here" on your messages and `/fork` copy the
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
  the panel and `/fast` or `/ultrafast` use the model's advertised speeds.
  The browser remembers the choice per daemon, backend instance, provider
  and model. It applies only to `next` when the route still offers that speed.
  Choose `auto` to clear the preference and inherit backend settings.
- **Codex approvals.** When offered, **Trust this session** approves all
  pending and future supported requests from every client on this running
  session. It covers commands, network access, file changes and permissions.
  Ordinary questions still need an answer. Trust ends when the session stops.
- **While running.** Enter uses the advertised intents. Without them it steers
  only a matching pure Pi file session without a queued next turn. Otherwise
  it requests **Next**. On a matching route the Steer button requests steering
  explicitly. Cancel withdraws only an unsent entry.
- **Lost reply.** Use **Check receipt**. If there is no receipt, **Retrieve
  input without sending** puts the local copy into the draft. Check native
  history before sending again.

The browser keeps unsent text by daemon and native session (or project draft before creation). It tracks which browser tab chose the route and submitted each pending request. Attachments stay in page memory only. On startup the app requests deletion of the legacy `mogu-input-images` IndexedDB database without waiting for it. An ambiguous submit keeps its input separate from editable drafts until its ID is checked. Acknowledging uncertainty ends waiting, not the daemon’s history check: only the daemon decides whether a new input may be written. An unresolved creation can be reviewed separately while starting a new blank session. A cancelled or interrupted unsent queue entry can return its text; its in-memory image bytes cannot be recovered after the page is lost. Browser storage is local to this browser profile and subject to its quota. Native approval dialogs display the requested action; declining does not grant permission.

When the active and next selections differ, the controls show both configurations. Route status also shows switch progress when the daemon reports it. The pending list follows the latest daemon metadata. A receipt lookup for an earlier input does not delay a new explicit submit on a bound session; an unresolved creation is checked without starting another session. A definite refusal before dispatch restores the text and any attachments still in memory. A lookup miss, turn failure or interruption **after delivery** is not proof of non-delivery. Nothing is resent automatically. If transcript sync fails, **Retry sync** reloads only the subscription. The history lists show backend scan progress and availability. Hidden live sessions stay out of Recents and Active; choose **Hidden sessions** in Resume to restore one. An open picker refreshes its current scope without clearing the title filter when another client hides or restores a session.

### Differences from the terminal client

- No tabs: the terminal client keeps open tabs; here you choose which
  session to view, ACTIVE entries with a session ID can reopen without a file, and
  subscriptions are managed for you (see **RECENTS** and **ACTIVE** above).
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
npm run typecheck
npm run e2e        # real Chromium + sandboxed mogud + synthetic stdio backends
bash scripts/e2e.sh --routes  # only the separately configured Pi/Codex browser suite
```

`scripts/e2e.sh` sources `../tests/e2e-env.sh` (an isolated `HOME`, state
directory and backend storage under `/tmp/mogu-e2e.*`), builds `mogud` into that
sandbox, starts it with the fake Pi and its Worker bridge
(`MOGU_TEST_BRIDGE=worker`), builds the app and runs `e2e/*.spec.mjs` with
`node --test` and `playwright-core`. The full run starts a separate sandbox
for `multi-backend.spec.mjs` with simulated Pi and Codex processes. Pass files to run only some specs. It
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
              workspace, sessions (views), routes, sessionHistory, queuedInput, attachments, ui, prefs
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
| `composer` | input, completion, steering, queue, images, footer, model panel | `/new`, `/abort`, `/compact`, `/model`, `/thinking`, `/fast`, `/ultrafast` |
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
  restored by logical ID when available), `activeTab`, `activeTabs`, `closeSession(id)` (off the Active
  list: unsubscribe only, keeps the draft by `logicalId` or, without one, by file, views the neighbour or New
  session), `Tab` (id, session, file, cwd, phase
  `draft|opening|subscribing|ready|parked`, snapshot, draft, pending, sending,
  unread, staged), `newDraft(cwd?)` (the project's one New session),
  `openSession({ logicalId?, session?, file?, cwd? })` and `activate()` (view a session;
  a parked one reopens by logical ID or compatible Pi file), `forgetSession({ logicalId?, file?, session? })` (after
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

[文档导航](../docs/README.zh-CN.md) · [后端与隐私](../docs/guide.zh-CN.md#选择后端) · [协议](../docs/protocol.zh-CN.md) · [开发约定](#layout)

Mogu Web 是 Vue 3、Tailwind CSS v4、TypeScript 和 Vite 构建的浏览器客户端。它通过公开协议连接已运行的 `mogud`，不读取 daemon 的文件，也不启动后端。

[▶ 观看 Mogu 英文演示](../docs/media/mogu.mp4) · 15 秒 · 模拟会话

### 启动与配对

1. 按[构建与运行](../README.zh-CN.md#构建与运行)单独启动 daemon。另开终端进入 `web/`，使用 Node.js 20.19+ 和 npm 执行 `npm ci`、`npm run dev`，打开 Vite 显示的地址（通常是 `http://127.0.0.1:5174/`）。部署时运行 `npm run build`，在单独端口只提供 `dist/` 内的静态文件。
2. 在 daemon 主机执行 `mogud --pair`。在页面选择「添加 daemon」，粘贴链接或填写地址、7 位 PIN 和设备名。即使浏览器在本机也要配对。核对双方的 6 位校验码后，在主机输入该码批准。配对只添加设备，连接目标由你选择。
3. 手机可用系统相机扫描带 Web 地址的二维码，也可在浏览器支持 `BarcodeDetector` 的安全页面内扫码。识别在本机进行，链接只预填地址与 PIN，请核对地址后再提交。页面会清除配对片段，忽略旧 token 链接。
4. 左下角或 `/daemon [名称]` 可以切换 daemon。可以保存多个地址，一次使用一个工作区，旧主机上的任务继续运行。切换面板可见时会定期短连其他已配对的 daemon 来检查状态。刷新页面优先连接上次成功连接且凭据仍可用的地址。更改地址需要重新配对。

**访问与凭据。** 配对设备能以 daemon 用户的权限运行工具。只有设备凭据通过 WebSocket 子协议发送，私有 token 不进入网页。凭据默认存在 `sessionStorage`，勾选「记住」才写入 `localStorage`。移除本地记录后，仍可在主机执行 `mogud pair revoke ID` 撤销设备。连接失败时，页面可能向 daemon 请求不带凭据的 `/healthz`。页面使用内容安全策略，禁止远程图片、字体与内联脚本。

HTTPS 页面连接非回环地址需要 `wss://`。HTTP 页面可以使用 `ws://`，但 PIN、凭据和会话内容均是明文。只在可信私网内使用明文连接。远程部署方式见[配对、私网与隧道](../docs/guide.zh-CN.md#配对)。

### 会话与输入

- **最近**列出当前项目历史，默认显示十条，当前、运行中和待答的会话保持可见。运行中的标题有暗带扫过，等待回答时显示 `?`。手机上切换项目后侧栏抽屉保持展开。
- **活跃**按加入顺序列出本页查看或创建的会话。首次连接会在后台加入当前可见的活动会话，断线重连不会重新加入已关闭的行。当前会话仅在「活跃」高亮，运行时标题后显示旋转图标，待答显示 `?`，离开后完成显示绿点，查看后清除。两个列表都能折叠。
- **关闭与恢复。** 点击 × 仅退订，任务继续执行，保留历史和草稿。关闭当前行会切换到下一行、上一行或新会话。离开会话后，运行中、待答或尚无持久标识的会话保持订阅。后台空闲会话通常保留五分钟，后台加载超过八个时优先释放最久未看的空闲订阅。再次查看会重新订阅。
- **刷新页面。** 支持逻辑会话时，按 daemon 和 `logicalId` 恢复「活跃」列表，兼容的旧 Pi 会话可按文件重开。后台批量查标题，完整查询确认记录已消失时才移除对应空闲行，并保留草稿。查询失败、分页不完整或输入未决时保留该行。无文件的逻辑会话或有待查交接收据的视图可自动重开，其余情况从新会话开始。
- **草稿与发送。** 每个会话和每个项目的新会话都有独立草稿，首次发送才创建会话。输入 `/` 查命令，`@` 模糊补全项目文件，文件名优先。粘贴、拖放或选择图片可附加 PNG、JPEG、GIF、WebP，合计最多 8 MiB。图片只留在当前页面内存。按 Enter 发送，忙时按能力插话或排队，Shift+Enter 或 Ctrl+J 换行，Esc 关闭浮层或中止，Alt+↑ 取回队列消息。
- **模型与速度。** `/model` 中用 Tab 或 Shift+Tab 切换后端筛选，↑↓ 与 Enter 选模，←→ 调整思考档位。原生 Codex 可用 `/fast`、`/ultrafast` 切换速度。浏览器按 daemon、后端实例、提供方和模型记住思考档位与速度。速度仅在路由仍支持该档位时对 `next` 生效。选择 `auto` 清除速度偏好，沿用后端设置。Pi Fastmode 由扩展提供。
- **Codex 审批。** 选择「信任(本会话)」后，同一运行中会话的所有客户端待处理和后续发起的命令、网络访问、文件修改及权限审批都会自动通过。普通提问仍需手动回答。会话停止后信任失效。
- **跨实例发送。** 支持 `nativeHandoff` 时，选模只影响本视图。同实例继续原会话，跨实例或切回时新建会话，只有发起视图跟随。目标首条消息包含公开对话节选与本次请求，可能包含代码和敏感内容。历史图片、工具输出和内部推理不复制。运行中切换目标后输入会排队，派发前可撤销。审批与停止针对实际目标。
- **结果不明。** 按原操作 ID 查询回执。查不到时可「取回输入，不发送」，先核对原生历史。确认知悉仅结束等待。同步失败可点「重新同步」。参见[恢复步骤](../docs/guide.zh-CN.md#消息结束后仍提示写入被阻止怎么办)。
- **隐藏与删除。** 隐藏会保留原生历史与草稿，从恢复列表的「已隐藏」可还原。永久删除会清除草稿，删除 Codex 或旧版混合会话时一次确认涵盖全部原生成员和 Codex 派生子线程。只有按文件删除才提供强制删除。

### 阅读与设置

- 空白会话显示 Dashboard。项目支持添加、置顶、改名和删除。侧栏有 Todo 和可用的套餐额度。侧栏和详情面板可以拖动调整宽度，双击边缘恢复。
- 对话支持流式 Markdown、代码高亮、图片、工具分组、Codex 协作状态与每轮统计。向上滚动会自动加载更早的历史。工具卡片可打开详情，Worker 任务可查看只读子会话。兼容的首个 Pi 实例文件会话可用 `/fork` 从某轮分叉。
- 对话框和问卷显示在会话末尾，可暂时切换会话并保留输入，断线期间禁用。多个客户端先答先得。
- `/setting` 修改语言、侧栏、内容宽度、思考过程、主题、Dashboard 和连接，修改立即保存。`/width 760|900|1200` 调整正文宽度，默认 900px。`/thoughts [on|off]` 控制思考内容的显示，`/thinking` 调整模型思考档位。
- 浏览器使用原生滚动、选区与剪贴板，Markdown 链接在新标签页打开。文件路径不会调用本机编辑器。没有内嵌终端。

### 开发与验证

在 `web/` 运行 `npm test`、`npm run typecheck` 和 `npm run build`。浏览器验证用 `npm run e2e`，只测双后端可用 `bash scripts/e2e.sh --routes`。脚本使用本机 Chromium、隔离的 daemon 与模拟 Pi 和 Codex App Server 子进程，截图写入各沙箱的 `shots/`。这些测试未验证真实模型、登录、Worker 扩展、套餐额度或远程 `wss://`。详见[测试环境](#develop)。

功能目录 `src/features/<名>/` 只通过 `src/ext`、`src/stores`、`src/ui`、`src/lib`、`src/protocol` 交互，不互相引用。共用纯函数放 `src/lib`，组件放 `src/ui`。界面文案用 `t(英文, 中文)`，用户输入、模型回复、工具原文、路径、命令和协议值不翻译。`v-html` 只能绑定 `src/lib/markdown.ts` 的消毒结果，由 `tests/security.test.ts` 守护。
