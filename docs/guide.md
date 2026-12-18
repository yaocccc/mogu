# Mogu User and Reference Guide

[简体中文](guide.zh-CN.md) · [Documentation](../README.md#documentation) · [Protocol](protocol.md) · [Contributing](../CONTRIBUTING.md) · [Roadmap](../README.md#roadmap)

Start `mogud` on the host that runs [Pi](https://pi.dev/) or Codex App Server. It manages backend processes, session state, queued messages and extension dialogs, and reads native history from Pi JSONL files and Codex threads.

The terminal client `mogu` (Bubble Tea) and [Mogu Web](../web/README.md#use) use WebSockets. Neither starts agents nor accesses files on the daemon host directly. Both can run on another machine. Serve the web page separately and [pair the browser](#pairing), even on the daemon host.

**Do not write to the same session from another process.** Each session has at most one writer within a daemon. Mogu takes no cross-process session lock and cannot detect or prevent writes by another daemon or a standalone CLI.

- **Start here** · [Build and run](#build-and-run) · [Dashboard](#dashboard-empty-session-home) · [Model panel](#model-panel) · [Keys](#key-bindings) · [Commands](#slash-commands)
- **Set up the daemon** · [Backends](#choosing-backends) · [Init](#mogud-init) · [Doctor](#mogud-doctor) · [mogud.json](#mogudjson) · [Pairing](#pairing) · [Environment](#environment-variables) · [systemd](#systemd)
- **Customize** · [Client settings](#client-settings-tuijson) · [Lua plugins](#lua-plugins-trial) · [Tool views](tool-views.md) · [Notifications](notifications.md)
- **Maintain** · [Troubleshooting](#troubleshooting) · [State and security](#state-directory-and-security) · [Backups](#stop-back-up-and-restore) · [Upgrades and removal](#upgrade-roll-back-or-uninstall)
- **Reference** · [Sessions](#session-model) · [Compatibility](#compatibility) · [Protocol](#protocol-overview) · [Development and testing](#development-and-testing) · [Known limitations](#known-limitations) · [License](#license-and-provenance)

## Build and run

Use the [quick start](../README.md#build-and-run) to build on Linux and choose Pi, Codex or both. Run the native CLI first as the daemon user. Check which [histories the daemon may discover](#choosing-backends) before starting it. For Codex alone, use [`mogud init`](#mogud-init) or your own explicit configuration.

From the repository root after `make build` (drop `bin/` for commands installed on `PATH`):

```sh
# Terminal 1: check the local setup, then keep the daemon running (Ctrl+C to stop)
bin/mogud doctor && bin/mogud

# Terminal 2: check the connection, then open the terminal client
bin/mogu --check
bin/mogu
```

Check the project in the [sidebar](#sidebar). Select a model with `/model` if needed, then ask for a short reply without tools. A reply confirms this route works; the request may incur charges. Neither [offline checks](#mogud-doctor) nor a successful connection proves a model can answer.

`mogu` never starts the daemon. If local discovery finds no daemon, the client asks you to start `mogud` and exits with status 1. On success, `--check` prints the `daemon.info` JSON and exits with 0 without opening a session. It checks `--url` or `MOGU_URL`, otherwise the local daemon, without reading or changing the last connection preference.

## Usage

### Dashboard (empty-session home)

A blank draft, or a loaded session without messages, shows the Dashboard; sending switches straight back to the conversation. It contains an activity heatmap, today's numbers, the Git worktree of the current project, model and token usage over the last 7 days, project activity, weekly activity and shortcuts. Enabled plugins can add independent cards such as Todo and plan usage from `quota`. Empty meters take up no space. Cards sit side by side on wide terminals and in one column on narrow ones; scroll for more cards and hover a heatmap cell for its date and turns.

History statistics cover **all projects across the daemon's available Pi and native Codex instances** and use the daemon's local calendar day; the worktree card queries the directory selected by that client. All clients looking at the Dashboard share one background scan and one snapshot, refreshed at most about once a minute. A client unsubscribes when it switches to a conversation or disconnects. If it hides every history widget, a client that supports plugins keeps a passive subscription for [plugin cards](#lua-plugins-trial), which starts no scan; once no subscriber needs history, no new scans start. For Codex, the daemon scans `rollout-*.jsonl` and `.jsonl.zst` files under each `CODEX_HOME/sessions/`, not the archive directory. Archiving or deleting a file does not remove activity already counted. It skips damaged compressed files and those requiring a window larger than 8 MiB or expanding beyond 512 MiB. The same working directory in different backends counts as one project, while sessions stay separated by store. Responses without recorded usage add no tokens. Viewing the Dashboard never starts Pi or Codex, creates sessions or calls a model. Any client holding the token can subscribe to these cross-project statistics, so do not hand the token to untrusted clients.

**Git worktree** counts each status entry once, even if a file has both staged and unstaged changes. Git may group an untracked directory into one entry. Line totals add the staged and unstaged text diffs. For example, staging a new line and then deleting it in the worktree counts as `+1` and `−1`. Untracked files, binary files and submodules contribute no lines. Line counts are unavailable on conflicts or incomplete diffs.

The TUI input footer shows nonzero line counts after the current branch, such as `main +12 −3`. Additions are green and deletions are red. The footer omits counts when unavailable or short of space.

Open `/setting dashboard` in the TUI to preview a local layout. Press `Enter` or `Space` to show or hide a widget. Press `[` to move it up and `]` to move it down. Each plugin card appears under its own title. You can move it among built-in widgets or hide it independently of other cards from the same plugin. On the Web, drag to reorder. Changes save immediately.

In the TUI's “Welcome message…” editor, `Ctrl+S` keeps the text in the draft. Leave it blank to hide the heading. “Restore default layout” resets the draft’s widget order and visibility and preserves its welcome message. Back on the Dashboard page, choose **Apply and save** or press `Ctrl+S` to save all changes together. Switching groups keeps the draft. Closing settings with `Esc` discards unsaved changes. None of these preferences change what other clients receive.

### Sidebar

On the left by default (change with `sidebarPosition` in `tui.json` or **Sidebar position** in `/setting`). From top to bottom:

- **Project header**: current project name and session count. Click it (or `/project`) to open the project list below: `↑↓` to select, `Enter` to switch, `→` or click `⋯` for pin/rename/delete, and the last row adds a project (name + path). Projects are stored in `projects.json` in the daemon's state directory; which project is selected is client state. At startup the client selects the project of its workspace: the one whose directory is the launch directory or its deepest parent (compared by whole path components, e.g. `/a/foo` does not contain `/a/foobar`; nothing is resolved on either machine), the most recently used one if several share that directory. The project's own directory is then used, also when you start in a subdirectory. With an address and no `--cwd`, this client's current directory is tried first and the daemon's default directory second; a local path is never registered on the daemon by itself. This selection belongs to this client: it does not mark the project as used or change other clients. If no project contains the directory, the main pane shows a "Set up a project" form for the launch directory (`--cwd`, the local directory, or the daemon's default with an address). `--continue` waits for this choice. While the list is open, a reorder from another client keeps the highlighted row and the `⋯` menu on the same project.
- **RECENTS**: sessions of the current project, indented by branch. Working titles stay at normal brightness except for a dim band moving left to right; a static `?` marks sessions waiting for an answer; hover for details. Move to the top right of the tooltip to reveal **Archive** and **Delete** together when the session supports archiving.
- **+ New session** opens a local draft in the current project.
- **Open sessions** use two rows each. The first shows the status and title. Hover to reveal Close on the right. The second shows the project. A `host · ` prefix identifies sessions from several daemons. A session followed in the background at startup shows its host even if it is the only row. A `· backend` suffix appears when the list spans several backends. Elapsed time appears on the right while running, including for sessions on other daemons (those need a daemon that reports `workingStartedAt` in `sessions.live`; older daemons show it only for the current conversation). A custom daemon name takes precedence over its hostname. At startup, the TUI combines all visible sessions starting, running or awaiting input or approval on the foreground and followed daemons with verified entries from its local list. An idle session held by another client alone does not qualify. The list starts with the most recent activity first. New entries go to the top; updates do not reorder existing entries. The TUI automatically subscribes to at most eight running or waiting sessions in the foreground daemon's initial list. Other entries, including restored idle sessions, are summaries until selected. The current tab stays selected. Starting with `--continue` or a session file still opens that session. Open tabs on the current conversation’s daemon stay subscribed, preventing idle cleanup. Other daemons update the list without streaming conversations. Closing a row removes it from the local list without stopping the task. The same run stays dismissed on reconnect, but a new question can appear as a summary. A task still running at the next startup appears again. If you use several daemons in one run, their sessions stay together in the list. Selecting one only changes the conversation: the workspace daemon, project header and RECENTS stay put, so new sessions and history still use the workspace, while sending, answering and stopping go to the session's own daemon. You can [follow selected hosts after restarting](#follow-on-startup).
- **Footer**: a fixed bottom row. On the left, a dot and right arrow (`● ›`, or `● name ›` once the daemon is named) show the connection (green when connected, the error color when disconnected) and open the `DAEMON` list, styled like the project list: each daemon takes two rows, its name and then its address and connection state. Use `⋯` on a row to name the daemon or set startup following. Removing the last bookmark for an endpoint also clears its local name, credential and follow preference after confirmation. The daemon and its sessions are unaffected. A separate `+ Add daemon` button sits at the bottom of the list. An empty name restores the default. Names are stored only in this client's `tui.json` under `daemonAliases` (at most 40 characters, keyed by `local` for local discovery or by the WebSocket address). `+ Add daemon` opens the pairing form ([Pairing](#pairing)): address or share link, 7-digit PIN (shown in the form), and optional name. Once the host approves, the address is saved to `daemonBookmarks` in `tui.json` and the credential to `daemon-tokens.json`, and the TUI switches straight to that daemon; the previous daemon keeps running its sessions. A daemon whose credential is missing or refused can be paired again. Choose another daemon in the list to switch workspaces. The local daemon appears if the TUI can discover it, has used it in this run or follows it at startup. The TUI keeps one foreground workspace. The previous daemon keeps running its sessions, and switching back restores its tabs and drafts. A daemon without a usable credential opens the pairing form instead; a refused credential asks you to pair again. Plan usage, when a plugin provides it, follows the selector and is right-aligned; the selector is shown even without plan usage. Open settings with `/setting`.
- **QUOTA**: shown only when a plugin provides a sidebar footer, such as the `quota` example ([Lua plugins](#lua-plugins-trial)); there is none by default. The middle of the footer then shows the plugin's meters right-aligned, independent of the current session, in the default compact style as `12% | 42% | 12%` (dim separators; the plugin chooses warning colors). When it does not fit, the leading whole percentages remain and ` | …` marks the rest; numbers are never cut. Hover over the middle or the Dashboard meter card (tap on phones) for names, bars and known reset countdowns. `quota` uses only weekly windows (`windowMinutes` exactly 10080) as meters, warning at 25% remaining or less and danger at 10% or less. With details alone, the footer shows a neutral `…` trigger instead of a fake percentage and the Dashboard hides the card.

**Native Codex titles**: After Codex accepts the first message in a new, unnamed session, Mogu generates a title if the message contains text. This takes one extra background call to the selected model in a read-only temporary thread and may use quota. Mogu sends up to 960 bytes from the start of the message text, without images, and saves the title to the native thread without adding the exchange to the conversation. If generation fails, the first message remains the title. Manual names in Mogu take precedence. Resuming, forking, or handing off across instances does not trigger naming.

On narrow terminals the sidebar hides automatically, and `Tab` toggles a full-screen sidebar.

Drag the sidebar's divider (the pointer turns into a resize arrow over it) to change its width: at least 24 columns, and the conversation keeps at least 40. The width lasts until this client exits; it is not saved, and a smaller terminal narrows it without forgetting it.

### Model panel

- Open with `Ctrl+L`, a click on the footer model name, or `/model`. On the Web, `Ctrl+L` works only if the browser passes it through; if the browser takes it, use `/model` or click the model name.
- With more than one backend, `Tab`/`Shift+Tab` cycles between All and each backend group; in the model list, `←`/`→` also cycle to the previous/next group. All lists models as a tree under backend headings, which cannot be selected; the client remembers the last group you used (not the group of the selected model). Filtering only changes what is listed, never the selection. Without groups (the older panel), `Tab` still switches between enabled and all models.
- `Space` selects a model and keeps the panel open; `Enter` selects and closes; `Esc` only closes and does not undo what was already applied.
- `↑/↓` also reach the `Thinking` and `Fastmode` rows (shown when available), where `←/→` adjust only that row. In the TUI, you can also use `Alt+←/→` to change Fastmode, click a setting row to open its dropdown, or scroll on it to cycle. `Esc` first closes the dropdown, then the panel. On the Web, Thinking is a stepped slider you can click or drag; click a Fastmode option directly.
- **Thinking**: When switching models or starting a fresh draft, the client restores the last level you chose for that backend and model. If unavailable, it tries `high`, `medium`, then `xhigh`, leaving the level unset if none is supported. TUI and WebUI remember choices separately for each daemon, in `tui.json` and browser local storage respectively. If the TUI cannot save a thinking or speed choice, it warns you and keeps using the choice until the client exits.
- Active sessions can load titles from other projects. Opening history shows the recorded model and reasoning effort. An explicit route takes precedence. Without one, the first send can use a unique match for the original backend, provider, model and any recorded effort. If no such match exists, choose a model in the panel.
- **Native Codex speed** appears in the model panel when the model advertises service tiers. `auto` inherits the current Codex thread’s speed setting and `normal` requests standard speed. Like thinking levels, the choice is remembered per daemon, backend instance, provider and model, separately by the TUI (`tui.json`) and the Web UI (browser local storage). It survives client restarts and applies when you reopen sessions or start new ones, but only to new turns, not steering or follow-ups. `normal` is saved as an explicit choice. Choosing `auto` clears it and follows the thread again. A saved level the model no longer supports is ignored.
- **Codex approvals** may offer **Trust (directory)** alongside one-time and narrow native options. Check the full path first. It persists across restarts, applying to eligible pending and future requests from every client with that exact session working directory. See [mogud.json](#mogudjson).
- **Codex async questions** appear in the conversation with choices and free text. Submitting sends your answer to the same model. Cancelling dismisses the question.
- **Pi Fastmode**: `openai-codex` offers `normal`, `fast` and `ultrafast`. The TUI shows the running Pi’s level even when switching models on the same backend. The running Pi needs the `codex-fast` and `pi-ui` extensions; without them the row is hidden. Drafts and switches from native Codex show the daemon’s desired level unless multiple Pi backends offer `openai-codex` and the target is ambiguous. The footer shows the multiplier of the actual tier, with no suffix for `normal`; the tier actually served for `ultrafast` depends on the extension and model. The setting is shared by every client of one daemon; with no suitable Pi it is only kept in daemon memory (no Pi is started for it) and the next supporting Pi saves it. Concurrent saves may return `busy`.
- After changing Pi settings, reopen the model panel in the TUI or WebUI to refresh the routes. Before Pi starts, Mogu previews the local catalog (`models-store.json` and `models.json`) plus any explicit `defaultProvider` and `defaultModel` pair, filtered by `enabledModels`. Restarting `mogud` leaves Pi's catalog unchanged. A running Pi confirms actual availability. If a new draft has no available default route, choose a backend and model manually.

### Inspect tool results

The live preview of a native Codex turn holds up to 256 items and 4 MiB of content. Earlier progress may temporarily leave the preview to make room for new messages and replies, and very long text or tool output may end with `[output truncated]`. When the turn ends and Mogu verifies native history, the transcript shows the items Codex saved.

During a burst of Codex updates, the preview may briefly lag while Mogu processes queued events. If the queue fills, Mogu closes the Codex connection rather than skip an approval or miss the end of a turn. Check the session and submission status before resending input.

For native Codex `fileChange` calls, expand a card to preview files added, deleted, updated or moved, with line counts. The inspector shows each full patch. Only completed calls are marked as applied. Declined, failed and interrupted calls keep their proposed changes available for inspection. Older daemons may lack operation types and move destinations.

Each unknown Codex history item stays visible. For example, `[unsupported Codex item] · futureType · 2/5` identifies the second of five native items in that turn. If the type cannot be safely displayed, the marker and position remain.

In the TUI, click a tool group header to open or close the whole group. The latest group opens during a run. If you close it, new calls in that group leave it closed. An open group shows the last four calls plus any earlier calls that are running, failed or manually expanded. Click **N earlier calls** just below the group header to show or hide the rest. Only the last call can open its details automatically. You can still open other calls individually.

Expand a tool card (click its header, or press `Ctrl+O` for all cards), then hover just inside its upper-right corner and click `View ↗`. Scroll inside the inspector to read the full result without losing your place in the conversation. Press `Esc` or click `Close ×` to return. The inspector sits beside the conversation; drag its left border to resize it (at least 20 columns, leaving the conversation 40; kept until the client exits, not saved). While a divider is held, the panes are clipped rather than reflowed, and they reflow on release; dragging a divider never selects or copies text. On narrow terminals (below 60 columns) the inspector uses the whole screen and has no border to drag.

In Mogu Web, collapsed tool cards shorten lines longer than 8,192 UTF-16 code units in text previews only. Open the details to read the full text.

**Tool views.** A [tool view](tool-views.md) can change how TUI and Web show an existing call, including one in history. The card and details name the source: an enabled plugin ID, or `@host` for a template built into mogud. Open the details and choose **Show raw** to check the arguments, output and details against the view. The tool’s own failure indicator still applies. A task row with a recording action opens a read-only Pi conversation, not a new chat. If reading fails, check the reason and the introduction supplied by the view.

- **Built-in templates.** The only built-in template is for native Codex collaboration (`codex:worker`), which gets an `@host` card and details. Other tools, including `ask_question`, `web_search`, `fetch_content`, `get_search_content`, `source_check`, `web_enable`, `obs_recall` and `update_plan`, show generic details unless a plugin declares a view. `ask_question` has no dedicated card or details, only its question dialog. Codemode and dedicated views for native operations are unchanged.
- **Precedence.** An enabled plugin declaring the same backend and tool replaces the whole built-in template, even when its condition does not match. Turn off that plugin or its tool views to get the `@host` view back, where one exists. See [built-in templates and precedence](tool-views.md#built-in-templates-and-precedence).
- **No view.** Other calls keep the client's own rendering: dedicated views for edits, diffs, images and shell output, otherwise a generic card and details. Clients that do not request views get no `display` at all, not even `@host`, and render every call this way.

Native Codex collaboration calls appear as tool cards in both live and reopened conversations, with the agent states reported by Codex. They do not need the `worker` plugin and have no recordings.

**Pi Worker.** Mogu has no built-in Pi Worker view. Without the [Worker example](#pi-worker-example), a Pi `worker` call shows as a generic tool card, its tasks have no recording action, and their tokens count neither toward the working totals nor in Dashboard statistics. Codemode cards list `worker` calls like other nested calls, with their original arguments. The rest of this section assumes `worker` is enabled.

The Worker card header counts tasks by mode, for example `worker 3 executor 1 review · 41s`. An expanded batch shows up to 12 tasks, one line each, for example `✓ Task title bash command=ls…      normal · 14 turns · ↑420K ↓68K · 12m55s`. In Worker 1.0.3 the left icon replaces the visible status: green `✓` when done, an accent-colored loading indicator while running (spinning on Web, braille animation in the TUI; see [tool views](tool-views.md)), red `!` when failed or blocked. The title is followed, without a separator, by the first line of the latest activity's label and detail, whatever its type: it is not necessarily the arguments and may be a tool result summary or non-tool activity; it is omitted when there is none. The right side shows preset · turns · `↑` input of the latest completed model call (not cumulative) and `↓` cumulative output (`—` when missing) · elapsed time. Long titles and summaries are shortened to fit.

In Worker 1.0.4, click **View next to the batch title** to open the standard tool details in the TUI or Web: the saved arguments, output and details. Click a **task row** to open its read-only execution log. Below the title, the log shows the task, recorded thinking, tool calls and results, and assistant replies in order. Complete JSON is indented. While the task runs, the log updates about every half second and follows the end. Scroll up to stop following and back to the end to resume. In the TUI, press `Esc` to close the inspector without losing your place or draft. Leading items of a very long recording are left out with a note; a recording without a complete end shows “Incomplete recording” with the original error at its end.

Reading a recording needs the session’s Pi to be running with the Worker and pi-ui extensions (the daemon reads it through Pi and never starts Pi for it). Otherwise, or when the task saved no recording or it is missing, unreadable or invalid, the task page explains why and shows the plugin’s task brief and any saved activity and report. Tool calls inside a recording cannot open another recording.

### Fork from a turn

Fork on the same backend, regardless of the model selected for the next turn. For a different backend, see [cross-instance sends](#choosing-backends).

Hover one of your messages in a saved session and click `[Fork from here]` on its header (in the empty space left of a short bubble, otherwise over the right end of its top border). `/fork` lists the session's turns instead, newest first (`Turn N · <message>`, with the reply as detail); choose one with `Enter`. `app.session.fork` opens the same list but is unbound by default. There is no confirmation.

- **Pi** requires a compatible session file on the first Pi instance. The daemon copies the conversation through the reply, stopping before your next message, to `[n]<original name>` in the same directory.
- **Codex** forks through the entire selected native turn, including tools and any further input in that turn. Choose a completed turn. This requires a Codex version supporting `thread/fork` with `lastTurnId`. Mixed histories and sessions whose ownership cannot be verified are unsupported.

The fork opens cold in a new, focused tab with an empty input; it is listed in the history under its source. The source tab, its running task, scroll position and draft stay as they were.

The button is hidden while a popup, form or project picker is open, while the sidebar has focus, while a fork is being created, on drafts and the Dashboard, on terminals lower than 8 rows or too narrow, when the inspector fills the screen, and where a toast, the model panel, a sidebar tooltip or the inspector covers it. A fork is refused, with the reason, when the turn is still running, its reply did not finish, the conversation changed meanwhile (choose again), the message is not in the current conversation, the session has no usable writer, or the daemon is too old for forking. If the connection drops while a fork is being created, the result is unknown and it is not retried; check the history list.

### Key bindings

Defaults are listed below; `/help` shows the bindings actually in effect.

| Scope | Key | Action |
| --- | --- | --- |
| Input | `Enter` | Send. During a run, steer if the active route allows it, otherwise queue the next turn when available |
| | `Alt+Enter` | Queue a follow-up when supported, otherwise request the next turn when available |
| | `Ctrl+J`, `Shift+Enter` | New line |
| | `Ctrl+G` | Edit the current draft on the machine running `mogu`. Mogu uses `$EDITOR`, then `$VISUAL` if unset, then `vi`. For a GUI editor, use its wait option (e.g. `EDITOR='code --wait'`). Save and close to return the text to the input without sending it. If editing fails, the original draft is kept. |
| | `Esc` | Abort the run (closes completion/overlays first) |
| | `Ctrl+V` (`Alt+V` on Windows/WSL) | Paste from the system clipboard: images attach as `[imageN]`, copied files become images or `@path` references, text is inserted |
| | `Ctrl+C` | Clear input; press twice on empty input to quit the client |
| | `Ctrl+C`, `Ctrl+X` (with a mouse selection) | Copy the selection again (before clearing or quitting) |
| | `Alt+↑` | Pull queued messages back into the input |
| | `Alt+R` | Check receipts, retrieve held input, acknowledge an uncertain outcome or resume a paused queue. You can also click the prompt |
| | `↑` (empty input) | Recall sent messages |
| Session | `Ctrl+N` | New session in the current project (created on first send) |
| | `Ctrl+R` | From the input, open the session picker (`/resume`) without clearing the draft |
| | `Ctrl+↑` / `Ctrl+↓` | Previous / next open session |
| | `Ctrl+D` | Close the current tab (tasks keep running); quits when only an empty draft is left |
| | `F2` | Rename the current session or the selected sidebar item |
| | (unbound) | `app.session.fork`: fork from a turn (same as `/fork`) |
| Model | `Ctrl+L` | Open the footer model panel (or click the footer model name) |
| | `Ctrl+P` / `Shift+Ctrl+P` | Next / previous model |
| | `Shift+Tab` | Cycle thinking levels |
| View | `Alt+H` | Show/hide thinking |
| | `Ctrl+S` | Open settings (same as `/setting`) |
| | `Ctrl+T` | Show/hide the terminal (same as `/terminal`; local daemon only) |
| | `Ctrl+O` | Expand/collapse all tool cards |
| | `PgUp` / `PgDn` | Page |
| | `Ctrl+Home` / `Ctrl+End` | Jump to the top / back to the latest and follow |
| Sidebar | `Tab` | Focus the sidebar (`↑↓` select, `Enter` open, `Esc` back); accepts a completion when one is shown |
| | `Alt+S` | Show/hide the sidebar |
| | `Delete`, `Ctrl+D`, `Ctrl+Backspace` | Delete the selected session while the sidebar is focused (with confirmation) |
| | `Ctrl+R` | Rename the selected session in the resume list. In the resume list's **Archived** group, `Ctrl+R` restores without opening, `Enter` restores and opens, and `Delete`/`Ctrl+D` permanently deletes after confirmation |

Mouse: click sidebar items, tool cards, overlay options and the footer model; hover your message to fork from it; hover history for details; scroll with the wheel. While the conversation overflows, scrolling it (wheel, `PgUp`/`PgDn`, jumping to the top or the latest, or dragging a selection past its edge) shows a scrollbar in its last column for under a second; it is not a click target and is never copied. Scrollbar and divider dragging are ported from pi-goui (MIT).

Type `/` at the start of the draft to see commands. Moving the caret before the slash closes the suggestions.

Type `@` to complete files and directories on the daemon host. A session uses its working directory and a draft uses its project directory. `@gitn` matches `.gitignore`. File names rank ahead of full paths. Older daemons match substrings only. Both the TUI and Web request up to 50 results at a time. Keep typing to narrow the list. While the search is pending, Tab and the submit key cannot select an old result or send a partial path. Press Esc to dismiss completion before sending. Some paths may be missing in large projects because the daemon checks at most 20,000 entries and skips `.git`, `node_modules`, `.cache` and `.venv` directories.

**Paste images and files.** `Ctrl+V` (`app.clipboard.pasteImage`) reads the system clipboard with `wl-paste` (Wayland) or `xclip` (X11), so images and file-manager copies work in any terminal. An image attaches as an `[imageN]` marker at the caret; only images whose marker is still in the text are sent (renumbered in order), so deleting a marker drops the image, and `Ctrl+C` clears them all. Copied image files attach the same way; other copied files become `@path` references to paths on this machine, which a daemon on another host may not see. Without a helper the terminal's clipboard (OSC 52) is asked for text. Sending waits for a clipboard read in flight; a message with its images must stay under the daemon's 16 MiB frame limit, otherwise the image is not attached or the draft is kept. A failed send returns the images along with the text. Ported from pi-goui (MIT).

**Click to preview images.** The pointer turns into a hand over images you can preview. Click an `[imageN]` marker in a sent message or an image path in an assistant reply (PNG, JPEG, GIF or WebP, not HTTP(S) URLs) to open a preview in the center of the terminal. Dragging still selects and copies text. Press `Esc`, click anywhere or resize the terminal to close the preview.

`[imageN]` uses the attachment in the message. Assistant image paths require a daemon advertising `filePreviewV1` and a current subscription to the session. Only on click does the TUI ask the daemon via `fs.preview` to read a file inside the session’s working directory. A preview never looks for a local file with the same name. The window reports a preview failure if the file is unreadable, unsupported or too large.

At startup, the TUI queries the terminal for Kitty graphics support. It prefers native display if confirmed. Without confirmation or if native display fails, it tries a local `ueberzugpp` on demand (Linux with X11, `DISPLAY` set and `ueberzugpp` on `PATH`). Without either backend, `[imageN]` markers remain plain text. In that case, or without daemon support or a session subscription, an assistant image path behaves like any other file path, as described under **Files and links** below.

**Terminal.** `/terminal` or `Ctrl+T` (`mogu.terminal.toggle`) opens a terminal (floating by default, see below); the same key hides it again while the shell keeps running. It is available only when connected to the local daemon found through its private Unix socket; a daemon reached by TCP, even on a loopback address or through a tunnel, is refused, and the terminal is unavailable while a remote daemon is in front. The shell (`$SHELL`, else `/bin/sh`) runs on the machine running `mogu`, as your user, starting in the current project's directory. Each TUI keeps one terminal; exiting the shell closes it, and quitting `mogu` ends it. While it is shown, keys go to the shell except the toggle key. The cursor follows the shape the application requests (for example the bar Neovim uses in insert mode by default), if the outer terminal supports cursor shapes. The **Terminal** entry in `/setting` chooses how it is shown: **Floating** (default) is a framed window sized by its width and height; **Replace message area** takes over the whole message area, including the editor, keeping a visible sidebar (on narrow screens it fills the screen). Either way the terminal takes all input; toggling back restores your draft, and the shell keeps running.

**Select and copy.** Drag with the left button over the conversation, the inspector (including a read-only task recording) or your draft in the input box. The text is highlighted while you drag and copied when you release, with a "Copied" notice; `Ctrl+C` (or `Ctrl+X`) copies the selection again instead of clearing the input or quitting. Dragging past the bottom of the conversation or the inspector scrolls it. A click that does not move still folds a block or opens a task, on release, so a drag never folds a card. Selection copies only: the caret and the draft stay as they are, and any other key or click ends it. Copied conversation text is what is on screen: frames, padding at line ends and Mogu's buttons are left out, while text inside nested cards is copied as shown. A draft copies exactly as typed: soft wraps join, line breaks and trailing spaces stay, and the placeholder is never copied. The input box does not scroll while you drag. Copying uses OSC 52, so the terminal must allow it (over SSH and tmux it may need `set -g set-clipboard on`); hold `Shift` to use the terminal's own selection instead. Text selection is ported from pi-goui (MIT).

**Markdown and code.** Sent messages keep blank lines between paragraphs and list items. Inline code has a tinted background. Tool code previews use four-column tab stops, measured after terminal control sequences are removed. Click **Copy** at the top right of a fenced or indented code block in an assistant reply. The copied code keeps its original indentation and excludes the fence, visual padding and soft line breaks. This uses OSC 52 regardless of the file and link setting.

**Files and links.** Except for the conversation image previews above, links and file paths in messages, in the conversation and in a read-only task recording, show a hand pointer; tool details have none. A click (a press and release without moving; never a drag or a `Shift` click) acts on them, as chosen under **Clicking files and links** in `/setting` (`linkClick` in `tui.json`). **Open** (the default): an `http`/`https` link opens in the browser (`xdg-open` on Linux and the BSDs, `open` on macOS; other systems show an error), and a regular file opens in `$EDITOR`, else `$VISUAL`, else `vi`, which takes over the terminal until you quit it. Relative paths are taken from the session's directory and a `:line[:column]` suffix is ignored. The variable may name a program or a simple command line such as `code --wait`; quotes group words, nothing is expanded, and no shell runs. Other schemes, network paths (`//host/…`) and directories are refused. **Copy**: the link or path is copied with OSC 52. Everything opens on the machine running `mogu`. With a remote daemon, a matching path opens the **local** file, not the remote one. If the file is missing locally, Mogu copies the path and tells you; it never asks the daemon to open anything. Ported from pi-goui (MIT).

### Slash commands

| Command | Description |
| --- | --- |
| `/new` | New session (local draft) |
| `/project` | Choose, add or manage projects in the sidebar |
| `/resume` | Browse and resume past sessions. The top of the list (also the Web search popup at the top left) has the groups **Current project**, **All projects**, **Archived**, then, when sessions come from two or more backend instances, one group per instance. All but the first span projects. A backend group lists unarchived sessions by the backend each session came from, not by the selected model. `Tab`/`Shift+Tab` switch groups and keep the filter. The sidebar and resume list load 20 sessions at a time. The TUI and the Web resume list load the next page as you scroll near the end. The Web sidebar shows five sessions by default. Click **Load more** to reveal the rest of the first page, then load subsequent pages. After the last page, **Show less** returns to five sessions. The daemon searches all pages for the filter (titles, first message, project directory and IDs, not message bodies). Each page appears once its titles have loaded in the background. Earlier pages remain visible while the next one loads. Older daemons keep local filtering. Choosing an archived session restores and opens it. In the TUI, click **Restore** or **Delete** in the shortcut row below the list, or use the keyboard: `Ctrl+R` restores without opening, and `Delete`/`Ctrl+D` permanently deletes after confirmation (needs a daemon with `archivedId` and a backend that can delete). Older daemons without archive support show no **Archived** or backend groups. Open lists refresh when the session list changes; the TUI’s local archive marker is temporary until refresh. The TUI and Web client initially load up to 64 KiB and 100 recent items. Scrolling within two screens of the top prefetches an older page of up to 256 KiB and 256 items. An oversized item that was deferred loads when you scroll near it (one at a time, once streaming updates pause); the reading position does not move. While a large tool item, such as a running Worker batch, waits to load, the TUI shows the compact card the daemon sends with it, if any, rather than an older card; task rows open only when the item's own tool ID is available. If a large item fails to load, click “Retry” on the placeholder in Web, or close the tab and reopen the session in the TUI. Older daemons still send the full transcript. |
| `/model` | Open the model panel (model, thinking level, Fastmode) |
| `/name [name]` | Rename the current session; without a name, ask for one |
| `/fork` | Fork from a turn into a new session (opens in a new tab) |
| `/delete` | Confirm permanent deletion of all native histories and Codex subthreads in this session. After a partial deletion, refresh and review the remaining records before confirming again. If the outcome is unknown, check native history first. |
| `/archive` | Confirm archiving the current session: it leaves the list, native history is kept, and it can be restored from **Archived** in `/resume`. In the TUI, a session's hover tooltip also shows an archive button left of delete when the pointer is near; in Web, use **Archive…** before **Delete…** in the session menu. |
| `/close` | Close the current tab (running tasks continue on the daemon) |
| `/compact [instructions]` | Compact the context. Pi accepts optional instructions. On Codex, use `/compact` without arguments. Success is reported only after compaction finishes. |
| `/abort` | Abort the current run |
| `/setting [group]` | Open client settings (separate from Pi’s `/settings`). Use `appearance`, `dashboard`, `terminal`, `plugins` or `connection` to jump to a group. See [settings controls](#navigate-client-settings) and [plugin settings](#manage-plugins-and-usage). |
| `/terminal` | Show/hide the [terminal](#key-bindings) (local daemon only). Takes no arguments |
| `/reload` | Reload plugins and hot settings for the chat’s daemon, without arguments. See [what reload applies](#reload-plugins-and-settings). |
| `/help` | Key and command reference |
| `/quit` | Quit the client (the daemon and tasks keep running) |

`/<command> [args]` runs a daemon [Lua plugin](#lua-plugins-trial) command under the name it registered, also from a draft; `/<id>.<command>` picks the plugin explicitly. Other `/commands` (extensions, prompt templates, skills) are sent to Pi unchanged. Drafts and sessions that are not running only complete built-in and plugin commands.

### Navigate client settings

Open settings with `/setting`. In Web, select a tab in the dialog. **Sidebar** lets you choose the side and drag sections above or below a movable divider. The TUI also accepts group names, for example `/setting appearance`, `/setting terminal` or `/setting connection`.

- **Switch groups.** Click a top tab or use `←` / `→` or `Shift+Tab` / `Tab`. From the theme list or plugin details, `←` goes back and `→` switches to the next group. In the welcome editor, arrows move the cursor. `Esc` goes back from details or closes settings from a group.
- **Appearance and Dashboard.** Browsing themes previews each palette across the interface; `Enter` saves, `Esc` restores the previous theme. Dashboard previews the layout and greeting; `Ctrl+S` saves both and `Esc` discards the draft. Press `Enter` to change and save sidebar position, language, message style or link clicks in place.
- **Terminal and Connection.** Press `Enter` on mode to switch between **Floating** and **Replace message area**. Floating width and height are percentages of the TUI (40–100%, default 85%). On either size, `[` / `]` adjust by 5 points and `Enter` adds 5, wrapping from 100 to 40. Changes save immediately and resize any open terminal. **Connection** shows status and opens the daemon manager.

## Session model

- **The daemon tracks session ownership even when no writer is running.** `sessions.list` includes cold histories; `sessions.live` is for active sessions; several clients can attach to the same running session and see the same content; extension dialogs go to whoever answers first. The TUI shows questions at the end of the scrolling transcript without covering messages. In a card, press `Tab` to answer later or `Esc` to cancel. Click the card or press Enter in an empty composer to resume. Switching sessions preserves your choices and input; the card disappears on timeout or when another client answers.
- **Each client manages which sessions it has open**: tabs, drafts, scrolling and folding are client state that the daemon does not record.
- **A new session starts as a local draft**: `Ctrl+N`, `+ New session` and `/new` do not create a daemon session. The first send creates it on the selected backend and applies the model and thinking level chosen while drafting. Session files that never got a conversation are removed when their Pi stops.
- **Opening history starts no writer**: Codex may use a separate read-only metadata connection. The first write starts the writer. Other daemons and programs (such as `pi` started by hand) are not detected; do not write the same session from them at the same time.
- **Closing a tab means unsubscribing**: when the last subscriber leaves, the daemon stops the writer once it confirms the session is idle; a running task continues in the background, shows a normal-to-dim sweep across its title in `RECENTS`, and is reclaimed after it finishes and stays idle for `--idle-timeout`. A disconnect is not a close: the session stays until the idle timeout, and clients reopen by session ID (verified Pi file for legacy clients).
- When the daemon exits it closes its native bindings. Operations with an unknown outcome (timeouts, Pi exiting unexpectedly) are reported explicitly and never retried automatically.

## Choosing backends

**Automatic discovery.** Run `bin/mogud` without a backend list to keep Pi as the default and discover `codex` on the host’s `PATH` at startup. If the executable is available and the existing `CODEX_HOME` (default `~/.codex`) passes storage identity checks, the daemon adds Codex and scans its history. Paired clients can browse these records. Discovery never edits the configuration or signs you in. Use `--auto-backends=false` to disable discovery.

**Explicit configuration.** Set up the native CLI on the daemon host. Pi uses its agent directory (`PI_CODING_AGENT_DIR`); Codex uses an existing private `CODEX_HOME` or `~/.codex`. Mogu does not copy credentials, sign you in or change the native sandbox.

An explicit `backends` list takes precedence. An empty array disables all instances. See the examples for [Pi only](../examples/backends/pi-only.json), [Codex only](../examples/backends/codex-only.json), or [both](../examples/backends/pi-and-codex.json). **Back up the existing `<state-dir>/mogud.json` first** and merge any existing listen and other settings. Use a regular file owned by the daemon user (preferably `0600`) in a private directory (`0700`). Restart the daemon to apply it.

The examples inherit the native directories. You can set an instance’s `root` to an absolute directory and `bin` to a command name or trusted absolute path. Never take these settings from a project or browser, put credentials in the JSON or point different instances at the same store.

**Switching in a tab.** Choose the instance, model and thinking level in the TUI or Web model menu. You can change the selection until you send. It affects only this tab. A draft creates a session on first send. An unavailable target never silently falls back to another instance.

- **Same instance:** continue the native session.
- **Different instance:** wait for earlier work and the native queue to finish, then open a new session in the same tab. Pi A → Codex B → Pi C leaves three independent sessions. Reconnect by session ID; reopen A to continue the original task.

**Check that the target may receive code and sensitive data from your history.** Its first ordinary user message combines a Markdown excerpt of the visible conversation with your request, for a single inference. [Redaction](#protocol-overview) masks common credentials in copied history, not every secret. It does not change your current input. Deleting the source does not erase copies; deleting the destination leaves the source intact.

Current images follow the target’s capabilities. Past images, reasoning, tool calls and results stay behind. [`handoff.maxBytes`](#mogudjson), model capacity and transport limits bound the excerpt. The original task, user constraints and recent exchanges take priority. Further switches expand earlier handoff text without accessing the original sessions.

**Archive or delete?** Archiving is the former hide feature (same protocol) and keeps native history. Permanent deletion removes native history and cannot be undone. If a single Pi session’s history file is already gone, you can still delete it the usual way without recreating the file. For Codex and legacy mixed sessions, one confirmation covers every native member, including all Codex-spawned descendant threads. If an older Codex lacks deletion support or a fork or attached thread still references the history, you can confirm archiving separately.

In Web search results, use **⋯** (`Shift+F10`) to rename, archive or delete. **Archived** also lists previously hidden sessions. Select one to restore and open it. The menu’s **Restore** action (in place of **Archive**) keeps the search and group without opening the session.

In the browser, archiving closes the tab but keeps its unsent draft by session ID; restore and reopen the session to continue editing. Successful permanent deletion clears the draft and its in-memory attachments, even if no filename is shown. The browser offers **Force delete** only for deletion by file. A busy `logicalId` delete reports the refusal; it cannot stop the run or bypass an unresolved operation.

In **Archived** on the Web, **Clear** applies across all projects, regardless of the search filter. After confirmation, it permanently deletes the listed archived sessions one at a time, including native histories and Codex-spawned subthreads. Restored sessions and those that do not support deletion are skipped. Deletion cannot be undone. If only some deletions succeed, check the remaining sessions before trying again.

### Codex context usage

The footer shows the most recent context usage reported by Codex. When the window size is known it shows the percentage and token count. Otherwise it shows only the used tokens. Older conversations without a reading stay blank until Codex reports usage.

On a clean shutdown the daemon caches readings for up to 512 recent threads in `<state-dir>/context-v1.json`. It stores only hashes of thread identities and history fingerprints along with numeric usage. Reopening a conversation restores the reading only when both the native thread and its history version match.

## Startup options and connections

### mogud init

Run this optional command **on the daemon host**, not in each project. It creates `mogud.json` for the whole daemon: all its projects and connected clients share the enabled instances and their history sources. Model selection stays local to each tab. Like `mogud doctor`, it accepts `--state-dir DIR` after the subcommand, overriding `MOGU_STATE_DIR` and the default `~/.config/mogu`.

```sh
bin/mogud init --backend pi,codex --default codex --dry-run
```

- **Preview or create.** `--dry-run` prints JSON without prompting or writing (Pi if no backend is given). To create the file non-interactively, omit that flag and set `--backend` to `pi`, `codex` or `pi,codex`. `--default` must name an enabled backend; the first is the default.
- **Interactive.** With no arguments, select the backend(s), choose a default if using both and confirm with `y`. Declining exits normally without writing. End of input before confirmation, invalid options or a write failure return status 1.
- **No overwrite.** A new private state directory uses `0700`; the file uses `0600`. The final directory must be yours, not a symlink. Publishing uses a hard link and fails if unsupported or the destination exists, even as a dangling symlink. [Edit existing settings](#mogudjson) instead. Mogu does not install software, sign you in or start the daemon. Run the checks below, then start or restart the daemon.

### mogud doctor

```sh
bin/mogud doctor --json
```

Without `--json` the report is plain text. Run as the daemon user with the same environment and state directory. The checks use the current shell and [file configuration](#mogudjson), not the flags or environment of a running daemon.

- **Plugins.** Checks the source, permissions, private configuration and stored state for each enabled plugin. Compiles Lua without running any script or setup code. A failed check returns 1. The JSON `plugins` list contains IDs, available header versions and problem categories. See `/setting plugins` for runtime status.
- **Scope.** Checks the state directory, configuration (including listener syntax), enabled backends, default instance, commands and native storage paths. A missing state directory or Pi agent directory is allowed on first use. A missing Codex directory prevents automatic discovery; an explicitly enabled Codex instance needs its directory.
- **Result.** Status 0 means the local checks passed. A failed check (including no enabled backend or any unavailable enabled instance) returns 1; the JSON report still contains `ok`, `backends` and a `problem`. Inspect the instance IDs and reasons before [troubleshooting](#troubleshooting).
- **Limits.** Does not write files, open the index, execute a backend, contact the daemon or verify login, model access or inference. Use `mogu --check` separately for the connection.

### mogud flags

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `listen` in `mogud.json`, otherwise `127.0.0.1:8765` | One or more TCP listen addresses, comma separated (at most 8; duplicates dropped), e.g. `127.0.0.1:8765,192.168.31.141:8765`. Each host must be loopback (`127.0.0.1`, `::1`, `localhost`) or a literal private IPv4 address (`10/8`, `172.16/12`, `192.168/16`); wildcards (`0.0.0.0`, `::`), public addresses and host names are refused, and if one address cannot be bound the daemon does not start. Port `0` picks a random port. Mogu encrypts `ws://` connections without TLS. See [Private network](#private-network) |
| `--token` | empty | Private token for local clients on the private socket only; never accepted over TCP. When both are set, `--token` wins over `MOGU_TOKEN`; the environment variable is recommended so the token does not show up in process lists. With neither, the `token` file in the state directory is read or generated |
| `--pi` | `$PI_BIN`, otherwise `pi` on `PATH` | Pi executable |
| `--auto-backends` | `true` | When `backends` is omitted, also detect local Codex at startup and scan its history |
| `--agent-dir` | `$PI_CODING_AGENT_DIR`, otherwise Pi's default | Pi agent directory (sessions, settings, model catalog) |
| `--cwd` | the daemon's working directory | Default project directory (`defaultCwd` in `daemon.info`) |
| `--idle-timeout` | `10m` | Release the writer when a session without subscribers has been idle this long. `0` disables the timeout |
| `--no-plan-usage` | `false` | Disable plan usage on every backend instance: no quota credentials or caches are read and no quota requests are made. Account metadata is unaffected |
| `--state-dir` | `$MOGU_STATE_DIR`, otherwise `~/.config/mogu` | Private state directory |
| `--version` | | Print the project version and build revision when available |
| `--pair` | | Pair a device with the **running** daemon and wait (see [Pairing](#pairing)); with `--public-url`, `--web-url` |

Use `mogud pair` with `open`, `status`, `approve CODE`, `cancel`, `list` or `revoke ID` for separate host controls. Put `--state-dir DIR` after the subcommand and before its argument, e.g. `mogud pair revoke --state-dir DIR ID`. These commands and `--pair` use only the private socket.

The daemon serves only its WebSocket endpoints (`/ws`, `/pair`) and `/healthz`; it does not serve the WebUI. Serve the WebUI's static files (`web/dist`) with any web server on **another port** (see [web/README.md](../web/README.md)).

When you return to a browser tab, Mogu Web checks the connection. If the daemon does not reply within 10 seconds, Web reconnects and requests a fresh snapshot of the active conversation. It does not resend pending commands.

#### mogud.json

The daemon reads the optional `<state-dir>/mogud.json` at startup. Command-line flags take precedence. Use a regular file owned by the daemon user, preferably mode `0600`. The daemon rejects symlinks, files writable by others, files over 64 KiB, malformed JSON, unknown or duplicate keys and `null` values. The following example assumes the listed IP addresses are assigned to this host.

```json
{
  "listen": ["127.0.0.1:8765", "192.168.31.141:8765", "10.147.83.2:8765"],
  "publicUrl": "ws://192.168.31.141:8765/ws",
  "webUrl": "http://192.168.31.141:8080/",
  "trustAll": false,
  "trustedDirectories": []
}
```

- `listen`: as `--listen` (an array, or one comma-separated string).
- `publicUrl`, `webUrl`: defaults of `mogud --pair --public-url` and `--web-url`.
- `backends` lists native instances. Give each a unique `id`, a `driver` of `pi` or `codex` and `"enabled": true` to activate it. Omitting `enabled` disables that entry. Optional `name`, `root` and `bin` set its label, absolute storage directory and executable. See [examples and discovery](#choosing-backends).
- `defaultBackend` names an enabled instance by ID. It defaults to the first enabled entry. If its model is unavailable, choose a model explicitly.
- `handoff.maxBytes` limits copied history on a cross-instance send. The default is 32 KiB. An explicit integer from 1 through 16777216 sets the cap in bytes. Target context and frame limits can reduce it further.
- Notifications: `mogud.json` no longer accepts a `notify` key. Telegram notifications come from the `tgNotify` plugin, configured with `tg_token` and `tg_chat` in the `tgNotify` group of the private, shared plugin configuration `<state-dir>/plugins/config.json` (`0600`); the plugin itself validates them and builds the Telegram request. See [Notifications](notifications.md), including migration from the old `notify.webhook`.
- `plugins`: optional list of Lua plugin IDs to enable, for example `["todo"]`. Nothing loads unless listed. IDs are case-sensitive and must equal the plugin's own ID exactly (use `quota` for the Quota example); they match `[a-z][a-zA-Z0-9_-]{0,31}`, at most 16, no duplicates; an invalid list stops mogud from starting. See [Lua plugins (trial)](#lua-plugins-trial). **Plugins** in the TUI's `/setting` edits this list.
- `pluginHttpProxy`: optional and unset by default. Plugin `mogu.http.post` requests, including [Telegram notifications](notifications.md), connect directly and ignore environment proxy variables; they use a proxy only when you name one here, for example `"http://127.0.0.1:7890"`. The value is an `http`, `https`, `socks5` or `socks5h` address with a host and a port, without credentials, path or query; mogud refuses to start on an invalid value. **Setting it changes the address check.** mogud then connects only to the proxy, which may be on a loopback or private address. The proxy resolves each host name and connects to the destination, so mogud no longer checks that the connected address is public, and no longer refuses a name that resolves to a loopback, private or other non-public address. Unchanged: the URL must still be `https://`, a host written as `localhost` or as a non-public IP address is still refused, the destination's TLS certificate is still verified, and there are still no retries or redirects, with the same timeout and queue limits. With a proxy the host name must also be ASCII: write an internationalized name in its `xn--` form. A proxy that only tunnels the connection sees the host name and port, not the URL path or the body; a proxy that inspects TLS with a certificate authority this host trusts can read both. Name only a proxy you trust, and restrict its destinations there if you need to. The key affects plugin HTTP only; [plan usage](#plan-usage-and-accounts-outbound-requests) requests still connect directly. A change needs a restart, and mogud prints a note at startup while the key is set.
- `trustedDirectories`: exact, clean absolute paths on the daemon host, for example `["/home/me/work/mogu"]`. **Trust (mogu)** adds only this path after a successful approval. No descendants or symlink aliases. A new session using a reused path inherits the rule; remove it before repurposing the path.
- `trustAll` (default `false`): **automatically approve supported Codex requests in every directory**, even with an empty list. Both settings cover commands, network access, file changes and permissions for all clients. The directory selects sessions, **not** what their operations can affect. Neither option answers ordinary questions or grants permissions to Pi.

`/reload` (or `SIGHUP`) applies `plugins` (including plugin private configuration) and `handoff.maxBytes` without a restart; see **Reload** under [Lua plugins (trial)](#lua-plugins-trial). Other keys, such as `listen`, `backends` and `pluginHttpProxy`, need a restart.

To revoke, set `trustAll` to `false` and remove the path from `trustedDirectories`. The daemon rereads these settings for new approvals, including on open sessions. This cannot undo submitted answers or separate Codex grants. Avoid editing while a client is saving trust; on Linux use `flock mogud.json.lock vi mogud.json` from the state directory to coordinate with the daemon.

Arguments after `--` are passed to every Pi instance, but only startup configuration options are accepted (such as `--provider`, `--model`, `--thinking`, `--extension`/`-e`, `--skill`, `--no-extensions`, `--offline`; see [cmd/mogud/args.go](../cmd/mogud/args.go) for the full list). Mode and session options and positional arguments are rejected:

```sh
bin/mogud -- --no-extensions --thinking high
```

### mogu flags

| Flag | Description |
| --- | --- |
| `--url` | Daemon WebSocket URL: `wss://` (trusted TLS proxy), or `ws://` to a loopback address (SSH tunnel) or a literal private IPv4 address ([Private network](#private-network)). Overrides `MOGU_URL`. Without either, the TUI restores its last successful connection; on first use it discovers the local daemon |
| `--token` | Paired device credential (`mogu_dev_…`) for an explicit URL; wins over `MOGU_TOKEN` (the environment variable is recommended). Without either, the credential saved for exactly that URL is used. The local private token is never sent to an explicit URL |
| `--cwd` | Project directory on the daemon host; when given, it alone picks the startup project. Default: the current directory with local discovery; with an explicit or restored remote address, the daemon's default directory, but a registered project containing this client's current directory is preferred (see the project header in the [sidebar](#sidebar)) |
| `--session` | Open a compatible Pi session by its file path on the daemon host. Use `/resume` to browse other native sessions |
| `--continue`, `-c` | Open the most recent session of the current project (not with `--session`) |
| `--check` | Check the connection without entering the UI |
| `--version` | Print the project version, optional build revision and protocol version |

Check client and mogud versions in `/setting connection`. Git builds may include the short revision and a `-dirty` suffix for local changes. Compatibility depends on the protocol version and advertised features. A revision is optional.

### Pairing

**Local or remote?** A TUI using local discovery connects over the private socket and needs no pairing. TCP clients (including a TUI with an explicit URL, scripts and browsers on the same machine) need a pairing. Start it on the daemon host and confirm on both sides.

1. Choose an address the device can reach. On an untrusted network, use a trusted HTTPS/WSS reverse proxy (e.g. `wss://mogu.example.com/ws`) or an [SSH tunnel](#ssh-tunnel). On a trusted [private network](#private-network), you can also connect directly.
2. On the daemon host, with `mogud` already running:

   ```sh
   bin/mogud --pair --public-url wss://mogu.example.com/ws --web-url https://mogu-web.example.com/
   ```

   The host shows a 7-digit PIN, a link and a locally generated QR code, then waits. The QR code is never uploaded. The PIN works once for up to 2 minutes. All devices share 5 attempts. The daemon counts an attempt before answering the handshake, even if the device disconnects.
3. On the device, open **+ Add daemon** (TUI daemon list or WebUI), paste the link or enter the address and PIN, optionally a name, check the target address, and submit.
4. The device and the host show the same 6-digit check code. Compare them, then type the code on the host to approve. Only then does the device receive its credential: the PIN only requests pairing and never grants access by itself.

**Links and QR codes.** Command-line flags override `mogud.json`. Invalid addresses in either source prevent the pairing window from opening.

- `--public-url` or `publicUrl` sets the daemon URL the device uses. With neither set, the first private listener takes precedence (others appear under “Also reachable at”), then loopback, which works only on this machine.
- `--web-url` or `webUrl` sets the WebUI address. The link and QR code open the page with the address and PIN filled in by a URL fragment (`#daemon=…&pin=…`). Browsers do not send the fragment to the server. You can scan the code with a phone camera.
- Without a WebUI address the link points to the daemon (`wss://…/ws#pin=…`). Paste it into the TUI or WebUI or scan it in the WebUI. A phone camera app cannot open it directly.

`Esc` or `Ctrl+C` in `mogud --pair` cancels the pairing window only; the daemon keeps running. Without an interactive terminal, use the separate commands `mogud pair open`, `mogud pair status`, `mogud pair approve 123456` and `mogud pair cancel`.

**Device credentials.** Pair only trusted devices. Each successful pairing saves a credential for that daemon address. `--token` and `MOGU_TOKEN` apply only to the current run and are never saved.

- The TUI uses `daemon-tokens.json` (`0600`). Restoring a remote daemon uses only the pairing saved for that address. If restoration fails, the TUI tells you and tries the local daemon without overwriting the remembered target. With `--session` or `--continue` it stops instead, so it cannot open a session on the wrong machine.
- Web uses the page origin’s `localStorage`. If persistent storage is unavailable, Web warns you and uses `sessionStorage` for this tab only. If neither works, allow browser storage and pair again.

**Switching workspaces.** Approval opens the new workspace immediately. Otherwise, switch explicitly in the daemon list at the bottom of the sidebar. Tasks on other daemons continue and their sessions stay in the active list for this run. Switching back restores TUI tabs and drafts.

**Loss or revocation.** If you no longer trust a device, revoke it on the host (disconnects immediately), then remove the address from the client list. Pair again if the credential is lost.

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

Upgrading: clients that used the daemon token remotely must pair again. That token is now accepted only on the private socket.

Upgrading to encrypted transport (`auth` 2): existing pairings keep working without pairing again, but old and new versions cannot connect to each other and nothing falls back to plaintext. Upgrade `mogud`, remote TUIs and the deployed WebUI files together. The local TUI on the private socket is unaffected. See [Transport encryption](protocol.md#transport-encryption).

#### Follow on startup

A `?` in Active marks a conversation awaiting input or approval. The TUI also shows new requests that arrive from another client after startup. Select the row to open the conversation and answer. Closing a row leaves the task running. If it later needs input or approval, the row returns without taking focus. Dismissing a request hides it until the task resumes and needs input again.

To see work awaiting your attention on another machine while staying in your local workspace, follow its daemon. This is off by default for each host. The TUI and [Web](../web/README.md#what-it-does) keep separate preferences.

1. Click the daemon name at the bottom of the sidebar, or open **Settings → Connection** and choose **Manage daemons**.
2. Click `⋯` on a host, or select it with `↑↓` and press `→`. Choose **Follow on startup**. A `★` marks the host. Remote addresses need a saved pairing. A credential supplied only through `--token` or `MOGU_TOKEN` cannot enable this option. Local discovery always uses the private socket.
3. The next time the TUI connects to its foreground workspace at startup, the sidebar adds visible sessions running or awaiting input or approval on those hosts. The daemon menu shows running (`▶`) and waiting (`?`) counts. Background connections follow lists without subscribing to conversations. Select a row to view the conversation on its host while keeping your workspace and drafts.

Each background connection retries independently. A pairing refusal stops retries and retains the saved credential. Pair again to reconnect. **Unfollow on startup** immediately stops a connection created solely by this preference. Hosts visited explicitly stay in the list until you quit. The local `daemonFollowAtStartup` list in `tui.json` stores only `local` or normalized addresses. The TUI keeps up to 200 entries per daemon in `$MOGU_STATE_DIR/tui-active.json` (only logical session IDs and timestamps, never drafts or transcripts). At startup it checks these IDs with the daemon. If verification fails, cached entries stay on disk but are not shown on the strength of the cache alone. `mogu --check` never starts background connections.

<a id="private-network-plain-ws"></a>

#### Private network

On a trusted LAN or encrypted overlay such as EasyTier, the daemon can listen on private addresses without a proxy or tunnel. `ws://` does not use TLS, but Mogu still [encrypts WebSocket traffic with Noise](protocol.md#transport-encryption).

Run this example from the repository root, substituting addresses assigned to your host. For the WebUI, build `web/dist` with `make web` first. Use separate ports for the page and the daemon.

```sh
# Terminal 1: start the daemon
bin/mogud --listen 127.0.0.1:8765,192.168.31.141:8765,10.147.83.2:8765

# Terminal 2: serve the static WebUI files
python3 -m http.server 8080 --bind 192.168.31.141 --directory web/dist

# Terminal 3: pair using the first private listener by default
bin/mogud --pair --web-url http://192.168.31.141:8080/
```

Set `--public-url ws://PRIVATE-IP:PORT/ws` and `--web-url http://PRIVATE-IP:PORT/` to share specific addresses. Which connections work depends on the client:

| Client | Allowed connections |
| --- | --- |
| Go client and TUI | `wss://` to any host; `ws://` only to loopback or literal private IPv4 addresses (`10/8`, `172.16/12`, `192.168/16`). No allow-list needed. Direct private connections bypass proxies, refuse redirects and verify the peer IP |
| HTTPS page | Use `wss://`. Browsers allow `ws://` to loopback but treat other `ws://` connections as mixed content |
| HTTP page | `ws://` or `wss://` to any host. For non-loopback `ws://`, Web warns that the connection is encrypted but the page itself is unprotected |

**What encryption covers.** Mogu protects the PIN, device credentials and session content. Pairing uses CPace to prevent offline PIN guessing, with at most 5 attempts per window. Addresses, timing and traffic sizes remain visible.

**An HTTP page can be altered in transit to steal what you type or see.** Use HTTP only on a trusted network. Never forward these ports to the internet. Elsewhere use HTTPS/`wss://` or an SSH tunnel. In-page scanning needs a secure context and a browser with `BarcodeDetector`. Otherwise scan a web link with your phone camera or paste the link.

#### Phone: EasyTier without a TUN interface

Suppose the host's overlay IP is `10.147.83.2`. Nginx serves the static `web/dist` on **8888**; `mogud` serves `/ws` and `/pair` on **8765**. Allow both TCP ports on the overlay interface, not on the public internet. You can keep the Nginx configuration at `~/.config/mogu/web/nginx.conf`; never serve `~/.config/mogu` as the document root.

Without a TUN interface the phone browser does not route to the overlay IP directly. Set up **two TCP forwards** in EasyTier on the phone:

| Listen on the phone | Forward to | Purpose |
| --- | --- | --- |
| `127.0.0.1:65535` | `10.147.83.2:8888` | Web page |
| `127.0.0.1:8765` | `10.147.83.2:8765` | Daemon |

Open `http://127.0.0.1:65535/` on the phone. For a pairing QR code run this **on the host**, using both addresses as seen **by the phone browser**:

```sh
bin/mogud --pair --public-url ws://127.0.0.1:8765/ws --web-url http://127.0.0.1:65535/
```

On upgrade from a single-port deployment the approved device records migrate, but saved client addresses do not change port automatically. Change the daemon address from the web port to the new WS port; pair again if the client has no credential for the new address. Bind both phone forwards to loopback, not `0.0.0.0`.

#### SSH tunnel

Leave `mogud` on the remote host's loopback interface. In a local terminal, forward a local port (replace `user@host`):

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

On the remote host run `bin/mogud --pair --public-url ws://127.0.0.1:18765/ws`. Pair from the local TUI using this address; the credential is saved, so a separate `--check` process can use it. With the tunnel open, verify the connection below. Omit `--check` to enter the TUI.

```sh
bin/mogu --url ws://127.0.0.1:18765/ws --check
```

### Environment variables

| Variable | Used by | Description |
| --- | --- | --- |
| `MOGU_STATE_DIR` | both | State directory, default `~/.config/mogu` |
| `MOGU_TOKEN` | both | `mogud`: private token for the local socket; `mogu`: paired device credential for the explicit address (`--url` or `MOGU_URL`) |
| `MOGU_URL` | mogu | Daemon URL, overrides local discovery |
| `PI_BIN` | mogud | Pi executable |
| `PI_CODING_AGENT_DIR` | mogud | Pi agent directory |
| `CODEX_HOME` | mogud | Default native storage for an enabled Codex instance |

## State directory and security

The state directory (default `~/.config/mogu`) must have mode `0700`, be owned by the daemon user and must not be a symlink:

| File | Description |
| --- | --- |
| `daemon.json` | Discovery record: PID, URL (first loopback listener, otherwise the first listener) and URLs (all listen addresses), private socket path, token, agent directory, start time. `0600`, removed when the daemon exits cleanly |
| `mogud.json` | Optional daemon settings ([mogud.json](#mogudjson)) |
| `AGENTS.md` | A short English state directory reference for coding agents. It links to docs on GitHub’s `main` branch, which may be ahead of the version shown by `mogud --version`. At startup mogud writes the bundled copy only if the file is missing, preserving local edits |
| `plugin-usage.json` | Disabled usage sources and the last reported catalog, without quota values or account information |
| `plugin-data/<id>.json` | Optional per-plugin data managed by the daemon. Directory mode `0700`, file mode `0600`. Keep backups private. |
| `plugins/` | Lua plugin sources, `plugins/<id>.lua` or `plugins/<id>/init.lua`; only IDs listed in `mogud.json` `plugins` load |
| `paired-devices.json` | Device IDs, labels, approval times and secret credential hashes, `0600` |
| `daemon.sock` | Private Unix socket (`0600`) for local clients and the host-only pairing controls |
| `token` | Persistent token (generated when neither `--token` nor `MOGU_TOKEN` is given), `0600` |
| `daemon.lock` | Single-instance lock: one daemon per state directory |
| `sessions/index.sqlite` | Native session identities, user metadata, receipts and legacy history references. The daemon user must own `sessions/` (`0700`) and its index, the index’s `-wal`, `-shm` or `-journal` files and backups (`0600`). [Back up the complete state directory offline](#stop-back-up-and-restore). |
| `projects.json` (+ `projects.json.lock`) | Project list up to 4 MiB, mode `0600`, replaced atomically under the lock. Each name and directory pair must be unique |
| `dashboard/` | Dashboard snapshots and dedup ledgers, separated per history source; contains project paths, model names and usage, never conversation text |
| `tui.json` | Client preferences (see below), read and written only by `mogu` |
| `tui.json.lock` | Shared by TUI instances in this state directory while updating or rolling back preferences and device credentials |
| `daemon-tokens.json` | Device credentials saved by TUI pairing, keyed by daemon address, `0600` |
| `context-v1.json` | Cached [Codex context usage](#codex-context-usage) written on clean shutdown |
| `cache/quota-v1/`, `cache/claude-quota-v1/` | Per-account plan usage caches for Codex and Claude (valid for 24 hours, rebuilt automatically) |

Mogu no longer uses cross-process session locks. `daemon.lock` in the state directory only keeps two daemons from sharing one state directory; daemons with different state directories can still start. Files left in `~/.config/mogu/locks` by earlier versions are ignored and need no cleanup.

The machine running `mogu` stores `tui.json` and `daemon-tokens.json`. The other files in the table live on the daemon host. Browser preferences and drafts use browser storage.

**Anyone holding a credential can run enabled agents and their tools (read and write files, run commands) with the daemon user's permissions. Mogu is not a sandbox.** Pair only trusted devices and revoke lost ones.

**Device records.** Each daemon’s `paired-devices.json` omits PINs, check codes and raw credentials. If the file is missing, `mogud` checks the legacy `~/.config/mogud/pairing/<instance>/paired-devices.json`, writes it atomically to the new location, then removes the old file and empty directories. The file must fit within 1 MiB after formatting. An oversized pairing update preserves the current file and issues no credential. If the legacy file is unsafe, malformed or too large to migrate, startup stops with the original file intact.

- The credential hashes in `paired-devices.json` also authenticate the daemon to its devices: anyone holding them can impersonate the daemon and obtain those devices' credentials. Protect the file like a private key. Encryption does not help with a credential that has already leaked (for example over plain `ws://` in earlier versions): revoke the device and pair again.
- The private token works only on `daemon.sock`. Tokens and credentials are never logged or included in error messages, and `mogud --help` does not show them.

**Network endpoints.** The daemon has no built-in TLS. WebSockets are encrypted on both loopback and [private networks](#private-network), but this does not protect a page loaded over HTTP. Across untrusted networks use a trusted HTTPS/WSS reverse proxy or an SSH tunnel.

- TCP `GET /ws` and `GET /pair` require the `mogu.noise.v1` subprotocol and [encrypted transport](protocol.md#transport-encryption). Do not send credentials in `Authorization`, subprotocols or URL queries. This causes the upgrade to be rejected (HTTP 401).
- `/ws` accepts only paired devices that prove their credentials in the encrypted channel, not the private local token. Unknown devices get close code `4401`. This signal is unauthenticated; never delete credentials on that basis.
- `GET /healthz` requires no authentication and returns `{"ok":true,"protocol":1,"auth":2}`.

### Plan usage and accounts (outbound requests)

Plan usage is fetched on demand: only while a connection has explicitly called `usage.plans` or an enabled plugin has called `mogu.usage.subscribe()`. The official clients never subscribe on their own, not even to show the Dashboard. Such a plugin keeps it on even without connected clients; polling stops when the last subscriber leaves. All subscribers share one poll, about once a minute per instance. Each enabled backend instance answers for itself:

- **Pi**: reads the official OAuth logins configured in that instance's agent directory and queries the quota endpoints of `chatgpt.com` (Codex) and `api.anthropic.com` (Claude) over HTTPS only, without proxies or redirects, and without refreshing credentials. These endpoints are not public APIs and may change at any time. On failure it falls back to Mogu's per-account caches in the state directory (`cache/quota-v1/`, `cache/claude-quota-v1/`, valid for 24 hours).
- **Native Codex**: asks a short-lived, read-only App Server of that instance's `CODEX_HOME` (`account/rateLimits/read`); no thread, writer, login or token refresh. Codex itself contacts OpenAI, and Mogu keeps no disk cache for it.

Instances without a login or without this capability contribute nothing, and a slow or failing instance does not hold back the others. Each quota is identified by `instanceId`, `provider` and `item`, and every reported window and every credit balance is its own item, never merged: native Codex returns each bucket's windows and its credits separately, without assuming whether primary or secondary is the weekly one, and Pi's Codex weekly quota and credit balance are two items. `windowMinutes` carries a window's actual length when the backend reports it (10080 is one week) and is absent otherwise. It never includes credentials, usernames or account identifiers. `mogud --no-plan-usage` turns plan usage off for every instance: no quota credentials or caches are read and no quota requests are made. Neither the sidebar footer nor the Dashboard has built-in plan usage: both show it only with the `quota` plugin ([Lua plugins](#lua-plugins-trial)). Each reported item can be turned off per plugin under `/setting` → **Plugins** (see **Usage sources** under [Lua plugins (trial)](#lua-plugins-trial)); an upstream request is skipped only once no subscriber needs any item it returns.

Account metadata (`accounts.list` for clients, `mogu.accounts.subscribe()` for plugins) is separate, is likewise read only while subscribed, and is not affected by `--no-plan-usage`. Pi reads only the explicitly configured entries of its own `auth.json`: provider, `oauth` or `api_key`, and a username or email only when one is stored there. It never inspects tokens and never goes online. Native Codex uses the App Server's `account/read` without refreshing tokens. Usernames and emails are visible to every authenticated client and to every enabled plugin that subscribes; keys, tokens, account IDs and file paths are never sent.

## Lua plugins (trial)

mogud can run small, explicitly enabled Lua plugins (Lua 5.1 via gopher-lua). A plugin can react to turn events, add slash commands, persist its own data, add Dashboard and sidebar cards with action buttons, and supply footer meters. Plugins run only inside mogud; clients receive declarative data over the protocol and never run Lua. Configuration stays in JSON.

The repository ships independent examples; enable any subset:

| Example | Commands | What it does |
| --- | --- | --- |
| [todo.lua](../examples/plugins/todo.lua) | `/todo <text>`, `/todo_clear [done]` | Shared Dashboard and sidebar list. Complete, reopen or delete individual tasks. Completed rows use literal `spans` (`muted`, `strike`); the empty hint uses static `markdown`. |
| [quota.lua](../examples/plugins/quota.lua) | — | Shows up to 8 weekly meters in the sidebar footer and 64 on the Dashboard. Each carries up to 64 detail rows in advance: other windows (including unknown lengths), balances (including zero and unlimited) and weekly windows beyond that view’s limit. In the TUI, use the wheel over the trigger to scroll. |
| [devFlow.lua](../examples/plugins/devFlow.lua) | `/review [focus]`, `/debug <log>`, `/handoff [next]` | Prompt templates for reviewing changes, debugging and handoff notes |
| [context.lua](../examples/plugins/context.lua) | [`/context`](#command-panels-and-snapshots) | Compare the session’s context reading with estimates of recorded context, tool definitions and history in a read-only panel |
| [review.lua](../examples/plugins/review.lua) | — | [Tool view](tool-views.md) for an existing Pi or Codex `review` tool. Not the `/review` prompt from devFlow. |
| [worker.lua](../examples/plugins/worker.lua) | — | The only Pi Worker view: batch card, read-only task recordings and task usage. See [Pi Worker example](#pi-worker-example). |

Example commands never send messages for you.

### Install and enable plugins

1. **Check the source.** Install trusted code only, on the daemon host. Mogu loads either `<state-dir>/plugins/<id>.lua` or `<state-dir>/plugins/<id>/init.lua`, never both. The state directory, `plugins/` and the source must belong to the daemon user and must not be writable by group or others. Symlinks are rejected and each source is limited to 64 KiB. The file must return a table with the configured `id`. Mogu does not load plugins from projects or `add-ons/`.

2. **Copy the example.** Run this from the repository root. Use your actual state directory if it is not the default. If the destination file or symlink exists, review it first or choose a different plugin ID; do not overwrite it.

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/todo.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
     install -m 0600 examples/plugins/todo.lua "$dest"
   fi
   ```

3. **Enable it.** In the TUI, open `/setting plugins`, select **Todo** and turn on its first option. Or add `"todo"` to the `plugins` list in `mogud.json`, keeping other entries and keys, then [reload](#reload-plugins-and-settings) or restart mogud. The settings switch applies immediately without a reload.

**Try the examples.** Use the same steps with each example's own source and ID:

- **`todo`** manages a [shared Todo list](#shared-todo-list).
- **`quota`.** One subscription feeds both views; there is no command. The footer uses the defaults (`compact`, `hover`); the Dashboard keeps `bars` and explicitly sets `popover = "hover"`. Without the plugin or its data, neither is shown. To hide just its Dashboard meters, use the [local display preference](#manage-plugins-and-usage).
- **`review`.** Copy `examples/plugins/review.lua` to `<state-dir>/plugins/review.lua` as above and enable **Code review** (ID `review`). In plugin settings, look for `pi:review` and `codex:review`. Open a conversation with a `review` call: the card shows the target, verdict and up to three findings, or previews output when findings are absent. Open the details for the longer list and output. The script does not install or run a tool. See the [sample data and Lua API](tool-views.md).
- **`worker`.** See [Pi Worker example](#pi-worker-example).

#### Pi Worker example

Mogu never installs or enables `worker.lua`; without it, Pi Worker calls stay generic (see [Tool views](#inspect-tool-results)). Codex collaboration does not need it.

1. **Copy it** from the repository root, without overwriting an existing file:

   ```sh
   state_dir="$HOME/.config/mogu"
   install -d -m 0700 "$state_dir" "$state_dir/plugins"
   dest="$state_dir/plugins/worker.lua"
   if [ ! -e "$dest" ] && [ ! -L "$dest" ] && [ ! -e "$state_dir/plugins/worker/init.lua" ]; then
     install -m 0600 examples/plugins/worker.lua "$dest"
   fi
   ```

2. **Enable it.** In `/setting plugins`, select **Worker** and turn on its first option, or add `"worker"` to `plugins` in `mogud.json` and [reload](#reload-plugins-and-settings).
3. **Check it.** The plugin details list `pi:worker` and the subsession method `worker.transcript`. Open a Pi conversation with a `worker` call: its card shows the batch, and task rows open recordings.
4. **Recordings** need the session's Pi running with the Worker and pi-ui extensions. Mogu reads them only through that Pi and does not install those extensions.

To keep the plugin but drop its card, recordings and usage, set `{"worker":{"toolViews":false}}` in `plugins/config.json` and run `/reload`; to remove it entirely, turn it off in `/setting plugins`. Either way Pi Worker calls return to the generic card. The view, fields and usage rules are described in [Try worker.lua](tool-views.md#try-workerlua).

Worker 1.0.4 adds `genericDetail` and shows up to 12 tasks; daemons without it reject the script. Worker 1.0.3 uses the `last` expression, the `tokens_k` format, the `dim` tone and the row fields `marker`, `markerLabel` and `hint`. If the running daemon does not support them, upgrade and restart mogud before updating `worker.lua`; older clients ignore the new fields and the protocol version is unchanged.

**Upgrading the examples.** Upgrade mogud before installing scripts with new Lua fields: older daemons may reject them. Update clients for styles and popovers; older clients can still read the plain text. Review local changes before replacing a script. The new `quota.lua` replaces `planUsage.lua`. Install the new file, turn off the old ID and enable `quota` in `/setting plugins`. Official clients no longer show a session plan, so the former `plan` and `planTodos` examples have no visible effect; turn them off and remove their copies if you no longer need them. To enable per-task deletion, update `<state-dir>/plugins/todo.lua` from [the example](../examples/plugins/todo.lua) and restart the updated mogud and TUI. Refresh the updated Web page. If only the script has changed and the running daemon already supports all fields in the script, `/reload` is sufficient. Mogu leaves installed files and custom IDs alone, including earlier `plan_usage` and `devflow` copies.

The new quota meter inherits the old Dashboard position and visibility unless it already has its own settings. When `planUsage` is inactive and `quota` has no disabled sources of its own, Quota inherits the disabled sources from `planUsage`. The first change to those filters saves the keys under `quota`.

### Hello sidebar card

Create `<state-dir>/plugins/hello.lua` (`0600`) on the daemon host only if neither it nor `plugins/hello/init.lua` exists. Then [enable the plugin](#install-and-enable-plugins) with the ID `hello`.

```lua
-- @name Hello
-- @version 1.0.0
return {
  id = "hello", version = "1.0.0",
  setup = function(mogu)
    mogu.action("greet", function(ctx) ctx:notify("Hello!") end)
    mogu.sidebar.register("welcome", {
      title = "Hello",
      render = function()
        return {text = "Hello is ready", actions = {
          {text = "Say hello", label = "Greet", action = "greet"}
        }}
      end
    })
  end
}
```

When mogud loads the plugin, `setup` registers the card and action. `render` returns the [card contents](#displaying-cards-and-meters). Clicking **Greet** runs the `greet` callback and shows `Hello!` only to the caller. It does not register a `/greet` command. [`mogud doctor`](#mogud-doctor) compiles Lua without running it. Check runtime status in `/setting plugins`, then click the button to test the callback.

### Shared Todo list

Upgrade mogud and the clients, then install and enable [todo.lua](../examples/plugins/todo.lua). Enter `/todo Update the guide`. All clients of the same daemon share up to eight single-line tasks, including completed items. Each task can use up to 180 bytes.

- Click the checkbox or task text on the Dashboard or sidebar. A completed task stays in place with dimmed text. The Web sidebar shows a blue check, the Dashboard uses a green checkbox and struck-through text, and the TUI shows a green check. Click again to reopen it. The pointer changes to a hand over the row in browsers and terminals that support pointer shapes. The `TODO` card shows completed tasks over the total on the right, including `0/0` when empty. The Web sidebar shows the same count in a collapsible `TODO` section below Recent. The sidebar lists unnumbered tasks and hides the section when empty.
- **Delete one task.** Hover over an open or completed task and click the cross at the end of the row (`✗` in the TUI). On Web, the control also appears on keyboard focus. In narrow windows, use **… → Delete task** in the drawer or the cross on the Dashboard. This immediately removes the task for all clients of this daemon. The remaining tasks keep their order.
- **Clear the list.** Use `/todo_clear` to immediately clear all tasks, including unfinished ones. Use `/todo_clear done` to remove only checked tasks and keep the order of the rest. Both affect all clients on the same daemon and cannot be undone.
- Checking, reopening and deleting tasks preserve your draft. Sidebar actions target the workspace daemon. Slash commands go to the current chat daemon.
- **Choose where Todo appears.** Open **Settings → Plugins → Todo** and toggle **Dashboard** and **Sidebar** independently. Both are on by default. Even if you hide both, the list and commands remain available. These choices save immediately on this client. Use **Settings → Dashboard** to move the Todo card. Both settings pages share the same Dashboard visibility preference.
- If the daemon's `plugins/config.json` sets `dashboard` or `sidebar` to `false` in the `todo` group, the plugin skips that registration. Set the corresponding value to `true` and run `/reload` to restore its switch.
- The daemon saves tasks and completion states in `plugin-data/todo.json` across reloads, disabling and re-enabling, and restarts. Entries from earlier versions of `todo` without a completion flag start unchecked. This list is unrelated to Pi's `update_plan`.

**Switching from the previous examples.** The repository replaces `board` with `todo` and retires `pin`. Those examples kept data in memory. While the old plugins are still running, use `/board.tasks` to copy out the list and save any notes you need. Disable them, enable `todo` and add the tasks again. If both versions are enabled, use `/todo.todo` and `/todo.todo_clear` to address the new one. Mogu leaves installed scripts untouched and does not migrate data automatically.

### Manage plugins and usage

- **Versions.** Add a leading comment such as `-- @version 1.2.0`. Start with a digit and use up to 48 ASCII letters, digits or characters from `. + _ -`. Without a tag the loaded version may come from the Lua return table’s `version`. Refresh to compare the running version with the file. Changes to the source or plugin configuration are detected even when the version stays the same. Unknown versions appear as `—`.

- **Browse in the TUI.** On wide screens, the left column lists plugin names and enabled states. The right column shows the selected plugin's description and options. On narrow screens the two appear one at a time. `↑` / `↓` update the selection and details; `Enter` or a click moves focus into details without toggling, and `Esc` returns to the list. Press `r` to refresh the list, not to reload plugins. Listing does not execute code or install missing plugins. Both clients display `-- @name <name>` (up to 96 bytes) or the plugin ID. The exact ID still identifies the plugin in requests and configuration. Use `-- @description <text>` and optional `-- @descriptionZh <text>` (up to 512 bytes each) for the default and Simplified Chinese descriptions.
- **Enable or disable for the daemon.** On the first detail row, press `Enter` or click the switch (even while focus is in the list). No confirmation is required. This saves the `plugins` list in `mogud.json` and starts or stops only this plugin for all connected clients. Other plugins keep their VMs; the disabled plugin loses its in-memory state. You cannot edit Lua code settings from the panel.
- **Choose what appears on this device.** Press `Enter` or click each Dashboard card, meter or sidebar switch in the plugin details. Registered widgets remain configurable even while empty. The TUI saves these choices in `tui.json` and Web saves them in this browser. Hiding a card leaves the plugin, its subscriptions and the sidebar footer running. Re-enabling a plugin restores its saved order and visibility. There is no separate footer switch. Styles, meter layouts and popover triggers are chosen in Lua, not in client settings.

**Usage sources** are daemon-wide but scoped to one plugin. For plugins that subscribe to usage or declare `-- @usage`, open **Settings → Plugins** in the TUI or Web:

- **Find an item.** There is one switch per item the instance actually reported, such as `pi-codex`, `pi-claude`, `pi-fable` or `codex-codex`. Items are keyed by instance and item, not a fixed provider list: Claude and Fable can be turned off separately even with the same provider.
- **Turn it off.** The item disappears at once from that plugin's `mogu.usage.plans()`, sidebar footer and Dashboard meters for all clients of the daemon. Other plugins and direct `usage.plans` subscribers still receive it. An upstream request continues while any subscriber needs any item from it. These choices are stored in the daemon's state directory and survive restarts.
- **Wait for data.** Settings do not subscribe or fetch. Until an enabled subscriber such as `quota` receives data, the list stays empty. A successful report replaces the group's entries, even when empty. A failed request or paused polling retains the last known entries so you can re-enable them.

### Configure plugin data

- **File format.** Use one private file, `<state-dir>/plugins/config.json`, with an object for each valid plugin ID, e.g. `{"tgNotify": {"tg_token": "…", "tg_chat": "…"}, "myPlugin": {"foo": 123}}`. It must belong to the daemon user, be mode `0600`, not be a symlink and be at most 64 KiB. Strict JSON allows nested objects, arrays, strings, numbers and booleans; it rejects `null` and duplicate keys.
- **Read and apply.** From `setup` on, `mogu.config` gives a plugin a separate copy of its own group; arrays become 1-based Lua arrays, and a missing file or group means an empty table. Reload after edits; enabling reads the current file as well. The client protocol cannot read or change this file. The enabled list is separate, in `mogud.json`.
- **Fix errors.** Invalid structure, JSON or permissions prevent plugins from being reloaded. Loaded plugins keep their previous versions, but stop sending HTTP requests if their group can no longer be read. You can still disable plugins. The daemon does not interpret group values: a wrong value such as a mistyped `tg_token` affects only the plugin that validates it.

### Persistent plugin data

`mogu.state.read()` returns a fresh copy of the plugin’s own JSON object, initially an empty table. Commands, card actions and event callbacks can stage a full replacement with `mogu.state.save(table)`. The callback and subsequent renderers can read their staged changes. Read state at the start of each callback so failed writes do not linger in Lua globals.

The encoded object can use up to 64 KiB and 32 levels of nesting. Root keys must be strings. Nested values may be objects, dense arrays starting at 1, UTF-8 strings, finite numbers and booleans. Cycles, sparse arrays and mixed keys are rejected. Setup, render and teardown are read-only. After the callback and all renderers succeed, the daemon atomically replaces the file before publishing new cards. A failed write leaves the old file and published view intact. Corrupt or unsafe files are rejected. Stop the daemon and verify your backup before repairing them.

### Reload plugins and settings

- **Reload one plugin.** In a guest conversation, plugin settings apply to the chat daemon. Check the host shown before reloading. Select an enabled plugin in **Settings → Plugins** and choose **Reload plugin** to apply its source and private configuration. Other plugins keep running. A failed load preserves the previous VM and shows the problem category. Fix the issue before retrying. Older daemons only support the full `/reload`. Upgrading the mogud executable itself requires a restart.

- **When to reload.** After editing a source, configuration or the enabled list by hand, use `/reload` (no arguments) in the TUI or Web. It acts on the current chat's daemon for all clients without starting a session. On the host, you can instead send `SIGHUP` (`kill -HUP <pid>`, using the PID in `daemon.json` after verifying the process) or restart mogud. There is no file watcher.
- **What applies.** Mogu rereads and validates all of `mogud.json` but applies only `plugins`, enabled sources and their `plugins/config.json` data, and `handoff.maxBytes`. Listeners, backends and other startup settings require restart; trust is reread on each approval. Pi, its extensions and `tui.json` are not reloaded.
- **What happens to running plugins.** Successful reloads start fresh VMs, clearing in-memory Lua variables. Saved plugin data survives. Unlisted plugins are unloaded with `teardown`. Invalid `mogud.json` leaves everything unchanged; if a plugin fails to load, it keeps its previous version if it had one, while others can update. `/reload` lists failures without raw Lua errors. At startup, a plugin load failure is logged but does not stop mogud.

### Events and commands

- **Events**: `turn.completed`, `turn.failed`, `turn.cancelled`, `input.required`, `approval.required`. `mogu.on(name, fn)` callbacks get only `event`, `backend` and `logicalId`, never prompts, replies or credentials. Any plugin may instead subscribe with `mogu.on(name, fn, { payload = true })` during `setup`, per event: its callback then also gets the standard v1 event as `e.payload` (including session content; see [Notifications](notifications.md#event-format)) and may queue one HTTP request with `mogu.http.post(url, { json = table })`. The plugin builds the whole URL and body; see **HTTP** below. Each subscribed plugin gets its own copy of the same event. The `tgNotify` example (`examples/plugins/tgNotify.lua`) uses this to send Telegram messages; it has no special status in the daemon. Events go to a bounded queue per plugin; a full queue drops new events.
- **Commands**: only the caller receives the notice, unsent draft or read-only panel. The client never submits it to a model or retries automatically. Commands can also update shared cards: for example, other clients can see tasks added with `/todo`. Names are case-sensitive, 1–32 letters, digits, `_` or `-` (any script, e.g. `记录`); plugin IDs match `[a-z][a-zA-Z0-9_-]{0,31}` (ASCII, starting with a lowercase letter) and card and sidebar item names keep `[a-z][a-z0-9_-]{0,31}`. On the wire a command is always `<id>.<command>`. Built-in client commands win over plugins, and plugins win over Pi commands of the same name. If two plugins register the same name, `/<name>` is not sent; use `/<id>.<name>`. Within one connection a command that was unloaded is still not sent as a prompt; after reconnecting, unknown slash commands go to Pi as usual. The legacy `/plugin:<id>.<command>` form still works and is always reserved: it never becomes a prompt, even on an old daemon.

In `setup`, register `/draft` with `mogu.command("draft", function(ctx) ctx:set_editor(ctx.args) end)`. Each plugin can register up to 16 commands with distinct names. `ctx.args` is the argument string (4096 bytes max). `ctx:notify(text)` shows a notification (1024 bytes max) and `ctx:set_editor(text)` fills the draft (8192 bytes max). All three strings must be UTF-8; the only control characters allowed are LF and tab. Call the result methods inside the command or action handler. Reusing a saved context during rendering or in a later callback fails the call.

### Command panels and snapshots

**Try `/context`.** You need only a mogud of this version and the matching [context.lua](../examples/plugins/context.lua) 0.4.0, [installed and enabled](#install-and-enable-plugins) as `context` instead of `todo`. No Pi extension, backend setting or running Pi is involved. It works on live and cold (not running) Pi and Codex sessions, and on other backends whose history Mogu projects the same way.

- **Upgrade order.** Upgrade and restart mogud first, then install the script and `/reload`. `/reload` loads scripts but does not replace the running mogud executable. An older mogud rejects 0.4.0 at load and keeps any copy it already had.
- **Older script.** context.lua 0.2.0 still needs the Pi extension snapshot described below and a live Pi session; on cold sessions it receives `not_live`. Replace it with 0.4.0.

1. Open the session in the TUI or Web, so this client is subscribed to it. `/context` reads only that session; on a draft it asks you to select a session.
2. Run `/context`, or in Web click or tap the context usage in the header when it is shown (also on phones). The panel opens without changing your draft. If the read fails, Web shows the session’s token counts instead.
3. Switch between Overview, Tools and History (`Tab` in the terminal). In Tools, use `↑` / `↓` to select an entry. Wide screens preview it automatically; press `Enter` to scroll the details and `Esc` to return to the list. On phones, tap an entry, then Back to return to your place. Browsing stays local. Run the command again for fresh data.

**Reading the numbers.**

- **Reading.** The top line is the backend’s last usage reading (*Last recorded context* on a cold session). The window can fall back to the model’s configured size instead of a backend report. `unknown` means no usable reading, for example none was reported or it was invalidated; `0` is a real reading. Usage above the window is marked as a warning.
- **Recorded context.** Newer Pi versions (such as 1.10) record system prompt sections and tool changes in the session. When Mogu holds a complete, verified Pi branch, Overview estimates the last *recorded* context by category: system prompt, instructions, skills, tool definitions, messages, tool calls and output, extensions and summaries. It follows the last compaction and context edits and uses about four characters per token. This is the last recorded state, not live input or the provider’s count, and cannot exactly reconstruct what the model received. Shares use the recorded total. Replay is budgeted to 8192 entries and 8 MiB of recorded data on the branch; a larger session can fall back to history estimates. This budget applies only to recorded context, not to the history Mogu keeps or projects.
- **History.** The History tab (Overview, when nothing is recorded) shows Mogu’s estimates from its projected history: the current segment the daemon publishes, not just the pages loaded in your client, and not the model’s actual input. It counts projected blocks in that segment by role (user, assistant, thinking, tools, other), not messages or billed tokens. A tool call and its result can share one block. A block’s existing token estimate wins; otherwise Mogu adds the Unicode characters of text and thinking and the bytes of non-empty tool argument JSON (an empty-array placeholder adds nothing), divides by four and rounds up, without parsing details. Shares compare these estimates with each other, not with the window.
- **Tools.** With recorded context, Tools lists the recorded definitions (at most 64) with their estimated size, the backend’s description and their history calls; tools seen only in history are marked. Hidden names still count toward the tool definitions total. Descriptions come from the backend: Mogu shows them as plain text, tries to hide any that look like paths, links or credentials (best effort) and shortens long ones. Otherwise Tools shows only tool blocks observed in history: blocks, estimated tokens, errors and running calls per tool name. Neither view is guaranteed to include every tool available to the model. *Unnamed / grouped* collects names that cannot be shown and any beyond the first 64.
- **Partial.** Recorded or projected data is incomplete, filtered or limited; see `partial` below.
- **Cache.** In History, cumulative cache reads and writes are shown only when nonzero. They may include other branches and are not added to usage.
- **Fallback.** For Codex, Pi sessions without native records and legacy mixed histories, the panel shows history estimates only. It does not guess the system prompt, injected skills, tool definitions or model input after compaction. The same applies while a reply is streaming or history has gaps. Switching backends now starts a separate session. If Pi owns the new session and the records are complete, the breakdown is still available.

**Writing a command.** During a `mogu.command` callback, call `ctx:panel(document)` with [read-only panel data for the caller](protocol.md#plugin-command-panels), not renderer code. No snapshot is required. Only commands can opt in to one with a third argument; events and card actions cannot. Clients never choose the source.

**Session statistics: `{ snapshot = "session" }`.** The daemon aggregates its in-memory projection of the caller’s session. It sends no backend request, reads no session file and never starts, resumes or takes over a session. The caller must still be subscribed with the displayed `bindingEpoch` and allowed to read history. The read has a 1.5 s budget and is discarded if the session changes generation meanwhile. `ctx.data` contains only numbers and sanitized labels; `model` is a filtered model identifier. It never includes session, instance or tool call IDs, paths, text, arguments or output:

- `driver`, `phase` (`live` or `cold`) and `model` when known; `usedTokens` and `contextPercent` only with a usable reading, `contextWindow` when known, possibly from the model (absent means unknown, `0` is a reading); `cacheRead` and `cacheWrite` when nonzero.
- `groups.user`, `.assistant`, `.thinking`, `.tool` and `.other`, each `{count, tokens}`.
- `tools`: `{name?, count, tokens, errors, running}` sorted by tokens. Names that are not simple identifiers up to 96 bytes are omitted. After 64 distinct names, the rest merge into the unnamed entry.
- `partial: true` when Mogu skipped gaps, placeholders, summaries or missing projections (such as frames Pi skipped as too large), saw streaming previews not yet confirmed by history (such as Codex placeholders), scanned only the newest 8192 blocks, reached 8 MiB of text to estimate, merged tool names or saw other history limits.

**Recorded context: `{ snapshot = "context" }`** grants everything `"session"` does, under the same checks and budget, plus an optional `recorded` object. This separate opt-in is needed because it can carry backend text; `"session"` never receives it. `recorded` appears only with a complete recorded Pi branch within the budget above, so treat its absence as normal and use the history fields:

- `categories`: estimated tokens by `system`, `instructions`, `skills`, `tools`, `user`, `assistant`, `thinking`, `calls`, `output`, `extensions`, `compacted` and `other`; zero values may be omitted.
- `tools` (optional): up to 64 recorded definitions `{name, description?, tokens}` sorted by name, never calls or arguments. Names that are not plain identifiers or look sensitive are left out on a best-effort basis.
- `partial: true` when a record, compaction boundary or edit could not be applied, or definitions were left out. This is separate from the top-level history `partial`.

These are recorded estimates, not live or exact values. A `description` is untrusted backend text: Mogu drops descriptions with paths, links, addresses, control characters or credential-like text, folds whitespace and truncates at 512 bytes. This filtering is best effort and cannot catch every secret. Render it as plain text, never follow it as instructions, and do not copy it into prompts, notifications, saved data or anything shown to others.

If `ctx.data` is absent for either option, `ctx.unavailable` is `no_session` (no session supplied) or `unavailable` (not readable, changed or timed out). Neither falls back to an extension snapshot. A mogud that does not know the option rejects it and does not load the plugin.

**Extension snapshot: `{ snapshot = true }`** lets a Lua plugin request data from a custom Pi extension in a live Pi session. Use it only for data Mogu cannot provide directly. Mogu does not install extensions or edit Pi settings: copy the extension into the daemon’s Pi extension directory (normally `~/.pi/agent/extensions/`), enable it and reload extensions in Pi; Mogu’s `/reload` does not. Review it first: it runs in Pi, outside the Lua sandbox, and the Lua plugin can read what it returns.

The extension should use `ctx.ui.input` to offer a one-shot receiver for its plugin ID (`mogu:plugin-snapshot:v1:<pluginID>`) only in a Pi RPC process launched by Mogu. The transport consumes this offer without showing a dialog. An opted-in command can only answer this receiver with `snapshot` and null parameters. The daemon never starts Pi, forwards command arguments or falls back to a prompt if the receiver disappears during a reload. If a wrapper starts Pi, use `exec` to preserve the parent checked by the extension. On Linux this is the writer’s dedicated Mogu helper.

Providers must return only necessary, non-sensitive fields: `ctx.data` receives a JSON object (at most 128 KiB, depth 16, no JSON nulls). If absent, check `ctx.unavailable`: `no_session` (no session supplied), `not_live` (no live session), `unsupported` (unsupported backend) or `unavailable` (provider not ready, read failed or data invalid). These are callback inputs, not client errors.

### Displaying cards and meters

- **Dashboard meters.** Use `mogu.dashboard.meters(spec)` to compare up to 64 percentages on the home screen. The default `variant` is `bars` (use `compact` to omit bars); `popover` defaults to `none`. An empty meter list hides the card even with details. Each plugin has its own card, by default in plugin ID order before Shortcuts. Dashboard subscriptions (including passive ones) carry them without a history scan.
- **Cards.** Each `mogu.dashboard.register` call adds an independently movable card after the built-ins by default. Use up to 8 per plugin for text or controls (literal title ≤128 bytes, body ≤2048). The plugin recomputes the body after each event or command. Every connection receives registered titles, so keep sensitive information out of them.
- **Sidebar body**: `mogu.sidebar.register(name, {title = ..., render = function() return text end})` adds an item above the main sidebar footer, also during a session and without the Dashboard. It supports text and controls. It updates with the cards and belongs to the workspace daemon. Returning `""` hides the item. Per plugin at most 2 items; the title is one line without tabs, at most 64 bytes; fallback text has at most 4 lines and 512 bytes. Long lines are cut with `…`; the TUI shows at most 6 rows (scroll inside with the wheel) and hides the area first on short terminals so navigation stays usable. Every authenticated client sees the items: do not put secrets in them.

**Inline styles.** Cards and sidebar items can still return a literal string. In a table, choose exactly one of `text`, `markdown` or `spans` per body, action row or panel `heading`, `text` or `meter` block. Meter detail rows use `value` instead of `text`. Styles affect only that text, not button labels, checkbox state, tables or numbers. Existing byte and line limits apply.

- Keep user input literal with `text` or fragments, e.g. `return {spans = {{text = task, tone = "muted", strike = true}}}`. Use 1–64 nonempty fragments. Boolean styles: `bold`, `italic`, `strike`, `underline`, `code`. A body, action row or supported block can set a default `tone` for its fragments: `default`, `muted`, `accent`, `success`, `warning`, `danger`.
- Only explicit `markdown` is parsed by mogud, e.g. `return {markdown = "**Todo**: *empty*"}`. Only bold, italic, `~~strike~~` and backtick code are supported. The byte limit applies to the source too; the result may have at most 64 fragments. Never interpolate user input; no links, HTML, CSS or ANSI.

- **Checklists.** Return `checklist = true` alongside the body and `actions` to show a checkbox icon and the completion count on the Dashboard. Every row must supply a boolean `checked`. An empty `actions` table displays `0/0` and the fallback text.
- **Interactive cards.** A `render` function registered with `mogu.dashboard.register` or `mogu.sidebar.register` can return a table with a nonempty fallback body and `actions`. Supporting clients display the action rows in place of the fallback text. Each card has at most 10 rows. Each row provides single-line text (up to 256 bytes), a `label` (up to 32 bytes) and optional single-line `args` (up to 4096 bytes).
- **Action bindings.** For the primary action, set exactly one of `command` (a local command name) or `action` (a callback registered during setup through `mogu.action(name, fn)`). These private callbacks have the same name rules, arguments and results as commands, with a separate limit of 16. They never appear as slash commands. Omit `checked` for a regular button. Set `checked = false` for an open task. A row with `checked = true` shows a check and strikethrough and is read-only by default. To allow reopening, set `canUncheck = true` on the checked row and bind the action that reopens it. For a separate delete control, set `deleteAction = "remove"` on the checkbox row and register the plugin’s private `remove` callback with `mogu.action`. It receives the same `args` as the primary action. Use stable internal task IDs as arguments. See [todo.lua](../examples/plugins/todo.lua).

  ```lua
  return {id = "counter", setup = function(m)
    m.command("add", function()
      local data = m.state.read()
      data.count = (data.count or 0) + 1
      m.state.save(data)
    end)
    local function render()
      local text = "Count " .. (m.state.read().count or 0)
      return {text = text, actions = {{text = text, label = "+1", command = "add"}}}
    end
    m.dashboard.register("counter", {title = "Counter", render = render})
    m.sidebar.register("counter", {title = "Counter", render = render})
  end}
  ```

- **Fixed sidebar footer.** Use `mogu.sidebar.footer(spec)` for up to 8 persistent status meters without using a sidebar body slot. The default `variant` is `compact`; `minimal` shows the first percentage and remaining count. The default `popover` is `hover`.

**Register each meter view separately**, at most once each during `setup`. For example, to open Dashboard details only on click:

```lua
mogu.dashboard.meters({title = "Quota", popover = "click",
  render = function() return {{label = "Weekly", percent = 75}} end,
  details = function() return {{label = "Credits", value = "12"}} end})
```

`render` gets no arguments; read data yourself, for example `mogu.usage.plans()` after `mogu.usage.subscribe()` (see `examples/plugins/quota.lua`). Return meters `{label = ..., short = ..., percent = 0..100, tone = "" | "warning" | "danger", resetAt = ...}`, in display order; `short`, `tone` and `resetAt` are optional. Title (≤64 bytes), `titleZh` (optional, ≤64), labels (≤128) and short names (≤16) are one line. `render` runs after `setup`, events, commands and whenever a subscribed snapshot changes (also right after `/reload`, from cached values).

Optional no-argument `details` runs alongside each view’s `render`, returning up to 64 rows per view after the meters in its own popover. Single-line `label` ≤128 bytes and `value` ≤64; optional row `tone` and `resetAt` follow the meter rules (Unix milliseconds), separate from span styles. Both views support `hover` (preview on hover, click/tap to pin), `click` (open on click/tap only) and `none` (no popover). Opening, scrolling and closing are local, without Lua callbacks or requests. A details-only footer can show a neutral trigger.

A footer is visible if it has meters, or if it has details and `popover` is not `none`. Among visible footers, the lowest plugin ID wins. An invalid result in either view fails the call and keeps the previous view.

### Session views and usage data

- **Tool views**: in `setup`, call [`mogu.tools.view({...})`](tool-views.md) to describe individual tool cards and details. This does not subscribe to session state. Plugin settings list drivers, tools and subsession RPCs. Set `"toolViews": false` in the plugin's group in `plugins/config.json` and run `/reload` to disable just its tool views, including associated subsession and usage projections. Optional Pi declarations describe read-only child recordings and map tool usage to live working totals and Dashboard history, independently of plan quotas. A plugin's declaration replaces mogud's built-in `@host` template for the same key; see [precedence](tool-views.md#built-in-templates-and-precedence).
- **Backend views**: call `mogu.backend.subscribe({driver = "pi", key = "demo.progress", renderer = "todos"})` in `setup`. Only `pi` is supported today. Both `key` and `renderer` must match `[a-zA-Z][a-zA-Z0-9_.-]{0,63}`. Declare at most eight distinct keys per plugin. In lexical plugin ID order, then declaration order, the first eight distinct keys per driver win, first declaration per key. Lua neither receives the data nor chooses the RPC method. The default `source = "extension_state"` queries only live sessions with subscribers; absent providers and disabled or removed subscriptions leave nothing to show. See [extension views and the Pi bridge](protocol.md#session-extension-views). Official clients do not display any renderer, including `todos`; third-party clients may. Legacy `mogu.plan.place()` is still accepted but does not subscribe to data and has no visible effect in official clients.
- **Tool results**: for example, `mogu.backend.subscribe({driver = "pi", source = "tool_result", tool = "demo_progress", key = "demo.progress", renderer = "todos", fields = {steps = "details.steps"}})`. The tool name and 1–8 output names follow the key rules. Paths start with `details.` followed by 1–8 object keys matching `[a-zA-Z_][a-zA-Z0-9_-]{0,63}`. No array indexing, expressions, arguments or text. Map only fields safe for all session subscribers. The latest successful top-level result in the current Pi segment supplies the view, including on reopen and plugin reload. Missing fields, invalid data, details over 64 KiB or a view over 16 KiB clear it. No bridge or running Pi is required.
- **Plan usage and accounts**: call `mogu.usage.subscribe()` and/or `mogu.accounts.subscribe()` during `setup` to declare what the plugin needs. `mogu.usage.plans()` then returns items `{instanceId, provider, item, label, short?, remainingPercent?, resetAt?, windowMinutes?, credits?, unlimitedCredits?}` (`item` is a stable key for that quota within its provider, `remainingPercent` missing when unknown, `resetAt` in Unix ms, `windowMinutes` the window length when reported, `credits` a known balance including 0, `unlimitedCredits` true for unlimited credits), leaving out the sources turned off for this plugin under **Usage sources**, and `mogu.accounts.list()` returns items `{instanceId, driver, provider, type, username?}`. Both read the daemon's local snapshot (a new table each call) and return an empty table without the matching subscription. A subscription keeps the daemon refreshing that data while the plugin is enabled, even without connected clients, and ends when the plugin is unloaded. Account items may contain usernames or emails; neither list contains credentials or session data. A standalone `-- @usage` line in the leading header comments marks the plugin as a usage consumer so its usage sources can be configured even while it is off; it does not subscribe by itself, so `setup` must still call `mogu.usage.subscribe()`.

### Execution and delivery limits

- **Limits**: each plugin has its own VM and runs one callback at a time with a 100 ms budget; errors and timeouts are contained and do not stop mogud. Lua has only basic functions plus parts of `string` and `math`: no `os`, `io`, `require`, `load`, `debug` or shell, and no network access except `mogu.http.post` (see **HTTP**). At most 16 commands, 8 cards and one handler per event per plugin; 4 KiB of arguments, 1 KiB notices, 8 KiB drafts, 128-byte card titles and 2 KiB card text.
- **HTTP**: `mogu.http.post(url, { json = table })` exists for every plugin but succeeds only inside a callback registered with `{ payload = true }` that currently has `e.payload`, at most once per callback; elsewhere it returns `false`. `url` must be an absolute `https://` URL of at most 4096 bytes without user info or a fragment, whose host resolves to a public address: loopback, private, link-local and other non-public addresses are refused, as is a host that ends in a number without being a dotted IPv4 address (`127.1`, `0x7f000001`); connections go directly (environment proxy variables are ignored) and the address actually dialled is checked. When the host user sets `pluginHttpProxy` in [`mogud.json`](#mogudjson), requests go through that proxy instead: it resolves the host name, which must then be ASCII, and mogud no longer checks the dialled address. The table is sent as a JSON `POST` body. The call returns only whether the request was queued: there is no response, retry or redirect, requests have a timeout and a bounded queue (a full queue drops the new request). Failures are logged without the URL or body. Plugins deliver independently; when a plugin is disabled or its source or its `config.json` group changes, its queued and in-flight requests are cancelled, and turns started before the change are not delivered to the new version.
- **Security**: plugins are trusted local code, not a sandbox (memory use, for example, is not bounded). Read the source before enabling a plugin: it can read every value in its own `config.json` group (including credentials such as tokens) and, for events it subscribes to with `payload`, session content, and can send both to any public HTTPS address. A plugin must never send credentials anywhere other than their intended service or put them in notices, cards or logs. There is no per-ID permission: enabling a plugin grants these capabilities. Every authenticated client sees the cards and sidebar items and can run the commands. A plugin can persist data it reads. Keep credentials out of tasks and stored data.

## Client settings `tui.json`

Stored in the state directory of the client machine (default `~/.config/mogu/tui.json`) and only affects that client:

```json
{
  "theme": "gradient-classic",
  "sidebarPosition": "left",
  "dashboard": [{"id": "worktree"}, {"id": "weekly-activity", "hidden": true}],
  "dashboardWelcome": "",
  "language": "en",
  "linkClick": "open",
  "messageStyle": "style2",
  "terminalMode": "floating",
  "terminalWidth": 85,
  "terminalHeight": 85,
  "keybindings": {
    "app.session.new": "ctrl+n",
    "tui.input.newLine": ["ctrl+j"],
    "app.thinking.toggle": [],
    "mogu.terminal.toggle": "f12"
  }
}
```

- `theme`: built-in theme name, default `gradient-classic`; saved under **Theme** in `/setting`.
- `sidebarPosition`: `left` (default) or `right`; any other value is reported at startup and treated as left. Saved under **Sidebar position** in `/setting`.
- `dashboard` stores widget order and visibility. IDs include `card:todo.tasks` for cards and `meter:quota` for meters. Clients read the legacy `plugin-meters` position and `hiddenPluginMeters` list and save individual preferences. `dashboardWelcome` sets the welcome message. An empty string hides it.
- `hiddenPluginSidebar` lists the qualified IDs of hidden sidebar items, such as `["todo.tasks"]`. It defaults to an empty list. Change it through `/setting plugins`.
- `language`: UI language, `en` or `zh`; saved by `/setting`. When it is missing or not one of these values, the client's locale decides: the first non-empty of `LC_ALL`, `LC_MESSAGES`, `LANG` selects Chinese if its language part is `zh` (such as `zh_CN.UTF-8`), otherwise English; with none set, English. The language only changes Mogu's own client UI text. Your messages, model replies, tool output, session and project names, notices from the daemon or Pi extensions (except the known facts the daemon sends with a `code`, such as auto-naming, context compaction, hidden sensitive files and Worker/Codex settings, whose wording follows the language while names, paths and reasons stay as sent), and Pi's own command descriptions are shown as they are.
- `linkClick`: what clicking a file or link in a message does, `open` (default) or `copy`; any other value is reported at startup and treated as `open`. Saved by `/setting`.
- `terminalMode`: `floating` (default) or `pane` (replace the message area and editor); any other value is reported at startup and treated as `floating`. Set under **Terminal** in `/setting`.
- `terminalWidth`, `terminalHeight`: terminal size in **Floating** mode only, as whole percentages of the TUI's width and height, 40–100, default 85; an invalid value is reported at startup and that dimension uses 85. Set under **Terminal** in `/setting`.
- `messageStyle`: message list style, `style1` (bordered messages; expanded tool results drop their boxes for a dim tree guide under the call row (`│` on each row, `└` on the last)), `style2` (default; minimal, no borders, soft theme-derived backgrounds on user messages and tool results) or `style3` (user messages use the selected session card’s background, while assistant replies use the terminal background; left markers show ownership: at the column edge for agent replies and beside the right-aligned bubble for your messages; expanded tool results use the same dim `│`/`└` guide as `style1`); any other value is reported at startup and treated as `style2`. Saved by `/setting`. In every style the messages and input box share a centered column: full width up to 110 cells, then 110 plus 80% of the extra pane width, capped at 180.
- `keybindings`: action name → one key or a list of keys; an empty list unbinds. Action names and defaults are in [internal/tui/config/defaults.json](../internal/tui/config/defaults.json).

Saving one setting keeps every other entry in the file.

## Troubleshooting

Run host checks where `mogud` runs. A remote client has its own settings and credentials.

| Symptom | Next step |
|---|---|
| `mogud init` refuses to write | Check the effective [state directory](#state-directory-and-security) and ownership. Edit an existing file; do not replace the directory. |
| `mogu --check` cannot connect | Start the daemon, then compare the client’s `--url` or `MOGU_URL` with the intended target. For local discovery use the same account and state directory. |
| Connection works but there are no models | Run [`mogud doctor`](#mogud-doctor). Check the service’s `PATH` and native directories. Verify login and model access in each enabled CLI, then reopen `/model`. An empty list alone does not establish a login problem. |
| Only Codex is installed, but Pi is the default | Use the [Codex-only configuration](../examples/backends/codex-only.json) and restart. Discovery does not change the default. |
| History is missing | Check the project path on the host, [backend roots](#choosing-backends), archive filter and [history limits](#large-pi-sessions-or-incomplete-history). Never delete the index to rescan. |
| Browser or pairing fails | Check the separate page and WebSocket addresses, HTTPS/WSS requirements and [pairing](#pairing) window. Start a new window if the PIN expired. |
| Configuration changes do not apply | Check [reload scope](#mogudjson). Restart after changing backends or listeners. For [plugins](#install-and-enable-plugins), check the ID, source path, permissions and enabled list. |
| Telegram notifications do not arrive | Follow [notification troubleshooting](notifications.md#troubleshooting) to find the reason in the daemon log. mogud connects directly and does not read environment proxy variables. |
| Delivery is uncertain or a write is blocked | [Check the receipt](#the-message-ended-but-writes-are-still-blocked) before doing anything else. Do not resend automatically. |
| Index error at startup | Stop all writers and [preserve and restore the complete backup](#stop-back-up-and-restore). |

## Compatibility

| Component | Tested scope and requirements |
|---|---|
| Host | Linux is the tested platform. macOS and Windows are not verified. |
| Build | Go 1.26+ and `make` for the binaries. [Web builds and tests](../CONTRIBUTING.md#web-client) also need Node.js and npm. |
| Pi / Codex App Server | [Integration tests](../CONTRIBUTING.md#backend-integration-checks) simulate native processes. Offline checks for v0.1.1 covered Pi 1.10.0 RPC `get_state` and Codex CLI 0.177.1 App Server initialization. They did not exercise login or inference. No specific CLI version range is guaranteed. |
| Browser | CI uses Chrome for secure transport, history, archives and daemon switching. The local suite uses Chromium. This does not establish support for all browsers. |
| Clients | Match the [protocol](#protocol-overview) (currently 1); use advertised capabilities for optional features. Rebuild the static Web client from the same revision when upgrading. |
| Plugins | The [Lua API](#lua-plugins-trial) is experimental. Test plugins with the target version before upgrading. |

## Recovery and maintenance

### systemd

Optional on Linux. Use the [user unit](../examples/systemd/mogud.service) as the regular account that owns the backends. It pins `--listen 127.0.0.1:8765` even if the file names other addresses. It does not serve Web files or sign in to a backend.

Stop the foreground daemon first. From a built checkout, for a **new** installation only (the install commands replace files):

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogu bin/mogud "$HOME/.local/bin/"
install -m 0644 examples/systemd/mogud.service "$HOME/.config/systemd/user/"
```

Inspect the installed unit before starting. `%h` is your home directory and the default working directory here; set `WorkingDirectory` to an existing trusted project if needed. The user manager does not source your interactive shell. Set the actual `PATH` (including the directory with Node if required), `PI_CODING_AGENT_DIR` and `CODEX_HOME` as needed, or configure absolute `bin` and `root` paths in [mogud.json](#mogudjson). Keep credentials out of the unit.

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
"$HOME/.local/bin/mogu" --check
```

Use `systemctl --user enable mogud.service` only if you want startup with the user manager. To stop and disable it, run `systemctl --user disable --now mogud.service`. Inspect `journalctl --user -u mogud.service` locally; redact paths, project data, pairing details and secrets before sharing any excerpts.

### Upgrade, roll back or uninstall

1. **Pin a revision.** In a separate clean checkout, set `REV` to a verified tag or full commit ID. Record the current revision and both `--version` outputs; keep the old binaries and any Web build.

   ```sh
   git switch --detach "${REV:?Set REV to a verified tag or commit}"
   make build
   bin/mogud --version
   bin/mogu --version
   ```

2. **Upgrade.** Read the target version’s migration notes. [Stop writes and back up](#stop-back-up-and-restore) before first launch. Replace both programs, rebuild and deploy the [Web client](../web/README.md) if used, and check the configuration with `mogud doctor`. Start just one daemon. Verify `mogu --check`, history and receipts before accepting new writes.
3. **Roll back.** Stop the new daemon and save the current data separately. Revert the programs and Web files together. Restore the matching pre-upgrade configuration, index and native stores offline as described below. Restoring a snapshot does not include later work.
4. **Uninstall.** Revoke any pairings for retiring devices, then stop the daemon. If installed, disable the user service, remove only its unit file and run `systemctl --user daemon-reload`. Remove the installed binaries and any separately hosted Web files. This leaves state and native history intact. Keep private backups; do not delete Pi or Codex data or discard the index as part of uninstalling Mogu.

### The message ended, but writes are still blocked

**Do not resend an uncertain input, even with a new ID.** An ACK is not completion, and a pending notice can disappear before writing is safe.

1. **Check the original operation.** Reopen the session by ID and query the original operation or creation ID on the same daemon. In the browser, **Acknowledge uncertainty → Confirm end of waiting** ends your wait; it does not prove non-delivery, unlock writes or resume the queue.
2. **Check native history before sending again.** If the browser cannot find a receipt, use **Retrieve input without sending** to copy the saved input into the draft. Images are available only while the page stays open.
3. **Check current status.** Bound sessions check old receipts in the background. Use the current daemon status and submit reply to judge readiness. A fresh subscription replaces the pending list. The TUI can send plain text on a selected route without a local model list.

**If the queue is paused**, check the first message before resuming. Continuing runs the remaining entries in order. To skip the first one, withdraw it and confirm cancellation before continuing. New messages join the end of a nonempty queue. Once the session is idle, writable and the queue is empty, send normally. See [queue and receipt handling](protocol.md#routed-submissions).

**Unconfirmed session creation.** On the first send, the TUI creates the session before submitting the message. If creation returns `creation_unconfirmed`, the TUI restores the draft and checks the original creation ID once. It does not retry creation or send the message automatically. If the notice says no session was created or the empty session was removed, you can send again manually. If the result is still uncertain, press `Alt+R` in the original tab to check the receipt. If the session is already bound, the TUI reopens it.

**Retrieving input.** For routed sends, a recognized refusal before registration (such as `history_checkpoint_unverified`), cancellation before dispatch, or a failed receipt known to mean no write (such as `source_tail_unverified`) can return the text and any attachments still in memory. Neither client resends them automatically. The browser automatically requests a fresh snapshot after a revision gap, a history window reset, or a patch buffer overflow. It backs off between repeated attempts. If loading fails, use **Retry sync**.

The TUI restores input automatically only when it knows it was not written. An `unknown` receipt, a disconnect after sending but before acceptance, a submit refusal with `reconciliation_required`, or an unrecognized failure keeps the text and attachments separate from the editor, by ID in this tab’s memory. With an empty editor, press `Alt+R` and choose “Retrieve input without sending” for the matching ID. **Check delivery before sending again.**

**If writes remain blocked.** Once the writer exits, the daemon needs to keep the session idle and reread native history. Only legacy mixed sessions also need segment and handoff prefix verification.

- Pi checks that the latest user message on the active branch is recent enough for this send and that the terminal reply is no earlier than the message. An interrupted result can mean the evidence was missing, not that the input never ran.
- Codex checks the recorded turn ID. A missing turn does not settle an accepted send. Paginated history must agree across two complete reads. If a page contains duplicate fields, lacks an explicit end marker or changes during the read, wait for the native session to become idle and refresh to verify the result.
- Unreadable history (including a Pi file over 512 MiB or a single JSONL record over 256 MiB during recovery checks), changed identity, unresolved handoff or a create fence may still block writing.

If Pi cleanup is unconfirmed, verify that the original writer has stopped before reopening the session. A PID alone can refer to a different process after reuse.

**After a `mogud` crash, confirm that Pi and Codex processes from the previous run have exited before sending again.** The restarted daemon has no cross-process writer marker and cannot detect them. Old `~/.config/mogu/locks` files do not block writing or need cleanup.

### Large Pi sessions or incomplete history

Pi session files can exceed 256 MiB. Strict reads limit **each JSONL record** to 256 MiB, not the file as a whole. Session lists and activity statistics may skip lines over 64 MiB.

Pi stdout has a 272 MiB limit per line. `mogud` skips oversized or malformed lines and resumes reading at the next line. `invalid Pi stdout frame` (formerly `invalid pi JSONL`) refers to output from the running Pi process. It does not mean the session file on disk is damaged or that Pi has exited. If a send acknowledgment was lost, check the operation status first.

If `mogud` identifies an oversized `get_entries` response, it keeps the existing view and continues showing live events, but history may be incomplete. Display refreshes stop requesting full history for this Pi process and retry the next time Pi starts.

Forking and restoring write access still require complete evidence. **Do not resend input if the outcome is uncertain.** If a single record on disk exceeds the limit, keep the original file and start a new session with a short manual summary. Do not truncate the JSONL file.

### Stop, back up and restore

The index stores session identities, names, paths and receipts. Pi and Codex store the conversations. **Back up both at the same point in time.**

1. **Stop writes.** Stop sending input, wait for active work to finish and record any unresolved operation IDs. Stop the daemon and confirm its writers have exited. Keep other clients and native CLIs from writing during the backup.
2. **Back up.** Copy the **entire state directory** to a private location, preserving permissions. Keep `sessions/index.sqlite` together with `index.sqlite-wal` and `index.sqlite-shm` when they exist, and with the configuration and device state. A clean stop folds the write-ahead log into `index.sqlite` and removes both files. If they remain after a crash, the latest changes may exist only in `index.sqlite-wal`. Separately back up each native directory (`PI_CODING_AGENT_DIR`, `CODEX_HOME` or a configured `root`), including its history. Protect all copies like credentials.
3. **Restore separately.** To restore, leave the original directory intact and use a separate private directory (`0700`). Restore the complete offline backup there. If using a standalone pre-upgrade snapshot, copy it to `sessions/index.sqlite` (`0600`) without any other database’s `-wal`, `-shm` or `-journal` files. Never use a temporary `.backup-v*` file or a copy of a running database’s main file alone.
4. **Verify.** With a compatible daemon and the matching native histories, check the session IDs, conversation history and operation receipts in isolation before resuming writes.

**Upgrades, rollback and damaged indexes**

- The index uses schema 9. The daemon compares indexed sessions with the backend list in memory, without writing scan generations to the index. Only after a successful full scan does it check unlisted sessions individually. It marks confirmed absences as missing and preserves session ownership.
- Before upgrading a supported older index, the daemon checks the installation key and, from schema 6 onward, the list generation. Only after validation does it save a consistent `sessions/backup-v<version>-*.sqlite` snapshot. To roll back, restore a compatible pre-upgrade backup separately. If the index is missing but a backup, temporary snapshot or journal remains, the daemon refuses to create an empty index.
- The index keeps a write-ahead log (WAL), so reading it does not wait for a write in progress. Every change is still synced to disk before it is confirmed. The first start of this version switches an existing index to WAL without changing its schema or saving a backup, and earlier versions open such an index as it is. While the daemon runs, and after a crash, `index.sqlite-wal` and `index.sqlite-shm` belong to the index. Never delete them or copy the index without them.
- A damaged, unrecognized or newer index must not be deleted, downgraded in place, or replaced with an empty one. Preserve the damaged copy and use a **separate** private restore location. If the index is lost, rediscovery cannot recover original session IDs, segment order, coverage, aliases, receipts or no-resend fences.
- An old Pi-only binary rejects the new configuration and cannot enforce mixed ownership. Only after restoring a known old config, in a separate state directory, may it access an independently verified **pure-Pi copy**. Never run it with the mixed agent directory, even just to browse. To return to the new version: stop the old copy, restore a compatible binary first, then matched state/config and native stores at their trusted paths. Check session IDs, gaps, ordered histories and operation receipts **read-only before enabling writes**. See the [offline rehearsal script](../tests/multi-backend/rollback.sh).

**Changing backends without rolling back**

- To disable one backend, keep the current binary and index. Set that instance's `enabled` to false, choose an enabled `defaultBackend` (or omit the field), and restart. Its unavailable parts remain attached to their legacy mixed sessions. Don't expose their Pi members as standalone histories. Mogu does not lock sessions against standalone `pi` or `codex`.
- Changing only an instance ID can leave a verified single-member conversation readable under its old ID; choose the send route again. The old selection is not migrated.

## Protocol overview

On each connection, check `daemon.info.features` and negotiate `logicalSessionsV1` and `modelRoutesV1` when offered. The `nativeHandoff` advertisement lets a tab stage its own route. See [routed submissions](protocol.md#routed-submissions) for the distinction between the next selection, current writer, queued input and receipt.

During a cross-instance send, Mogu masks common credential values in the copied history. “Check the password field” stays intact and `password=example` becomes `password=[redacted]`. If the value cannot be safely separated, Mogu may mask the whole historical message. Masking is silent and does not block sending. The source history and current request stay unchanged. These rules cannot detect every secret. Only send to trusted backends.

The [protocol guide](protocol.md) explains version 1. Check the [core definitions](../internal/proto/proto.go), [routes and receipts](../internal/proto/routes.go) and [display types](../internal/view/) for exact fields.

- One WebSocket per client: `GET /ws`, one JSON message per frame, carried in encrypted binary records on TCP and as text frames on the private socket; authentication as above (pairing: [internal/proto/pairing.go](../internal/proto/pairing.go)).
- Frames: request `{"id":N,"method":"...","params":{...}}`; response `{"id":N,"result":...}` or `{"id":N,"error":{"code":"...","message":"..."}}`; event `{"event":"...","data":...}`. Every request gets exactly one response; receivers ignore unknown fields and events.
- `session.subscribe` returns a `Snapshot` (full by default, recent items only when a byte budget is requested and supported), followed by `session.patch` events with consecutive `Revision`s. Frames to one connection are totally ordered and the snapshot response precedes later patches. Clients apply patches with `proto.Snapshot.Apply`; on `ErrResync` (revision gap or mismatched item) they subscribe again. Connections that cannot keep up are dropped; reconnect and resubscribe.
- [Errors](protocol.md#errors) include `bad_request`, `conflict`, `unknown_method`, `not_found`, `busy`, `read_only`, `backend`, `unknown`, `internal`, `shutting_down` and `unavailable`. Reopen a reclaimed handle by negotiated `logicalId`. Use `file` only for a compatible Pi session. **Never automatically resend after `unknown`.**

| Category | Methods |
| --- | --- |
| daemon | `daemon.info` (optional `buildRevision`), `daemon.shutdown` |
| Session lists (`indexed` pages of 20 with `total`, server `query`/`source` search, `logicalIds` title lookup) | `sessions.live` (running sessions), `sessions.list`, `sessions.dirs`, `sessions.rename`, `sessions.delete` |
| Projects | `projects.list`, `projects.add`, `projects.use`, `projects.rename`, `projects.pin`, `projects.delete` |
| Assistant file previews (Web and TUI; images only in TUI) | `fs.preview` on click only; requires advertised `filePreviewV1` (no `client.enableFeatures`), a current subscription and `bindingEpoch` including `0`. See [examples](../web/README.md#preview-files-in-assistant-replies). |
| No Pi needed | `models.preview`, `fs.dirs`, `fs.files` (`fuzzy:true` for subsequence matching), `fs.git` (`withLines:true` requests tracked line counts) |
| Native Codex speed | `routes[].speeds`, `session.submit.speed` |
| [Codex approvals](protocol.md#5-answer-dialogs) | `session.dialog` accepts `trustDirectory:true` only when the dialog advertises a `trustDirectory` path |
| Pi Fastmode | `fast.get`, `fast.set` (the daemon's desired tier; a session's actual tier is `SessionMeta.fast`) |
| Dashboard | `dashboard.subscribe` (returns the full current snapshot at once, with 36 weeks of activity in `window.counts`; `passive:true` receives the same snapshots, including plugin cards, without starting history scans), `dashboard.unsubscribe`; per connection, independent of sessions, idempotent |
| Lua plugins (`pluginsV1`) | `daemon.info.pluginCommands`, `daemon.info.pluginWidgets` (registered widgets), `plugins.run` (result for the caller only), `Dashboard.pluginCards`, `Dashboard.pluginMeters`, `daemon.info.pluginSidebar`, `daemon.info.pluginFooter`, `daemon.info.planPlacement` (legacy; ignored by official clients); optional body `spans`; each meter view has its own optional `variant`, `popover`, `details` (values may have `spans`) |
| Session extension views | `session.subscribe` → `Snapshot.meta.extensions`, replaced with `meta` in `session.patch`. See [protocol](protocol.md#session-extension-views) |
| [Command panels](protocol.md#plugin-command-panels) (`pluginPanelsV1`) | `plugins.run`: optional `session` and `bindingEpoch` together; caller-only `panel` result; optional `spans` on text, heading and meter blocks |
| Plugin card actions (`pluginActionsV1`) | `PluginAction.spans` (optional row text styles), `PluginCard.checklist` (optional progress display), `PluginAction.canUncheck` (optional reopening), `PluginAction.deleteActionId` (optional single-row deletion), `plugins.act` (current card and button IDs, result for the caller only) |
| Individual reload (`pluginReloadV1`) | `plugins.reload` for one enabled ID, versions and diagnostics in `plugins.list` |
| Plugin settings (`pluginSettingsV1`) | `plugins.list` (plugin IDs, names, `description`, optional `descriptionZh`, state and reported usage items; never runs Lua), `plugins.setEnabled` (target state; saves `mogud.json` and starts or stops only that plugin), `plugins.setUsageSource` (enable or disable one reported item for one plugin) |
| Reload | `daemon.reload` (no parameters; the daemon rereads its own `mogud.json` and plugins and returns the active plugins and per-plugin errors) |
| Plan usage | `usage.plans` (current quotas of every backend instance, one item per window or credit balance; also subscribes), `usage.unsubscribe` |
| Accounts | `accounts.list` (public login metadata of every backend instance; also subscribes), `accounts.unsubscribe` |
| Native history (opt-in) | `client.enableFeatures`, `sessions.list`, `sessions.dirs`, `session.open`, `sessions.rename`, `sessions.delete` (including [archive-only deletion with `archivedId`](protocol.md#renaming-deleting-and-hiding-sessions)), `sessions.hide`, `sessions.restore`. See [reopening by ID](protocol.md#feature-negotiation) and [cross-instance sends](protocol.md#handoff-disclosure). |
| Routed input and recovery (opt-in) | `session.selectRoute`, `session.submit`, `session.cancelPending`, `session.resumePending`, `operations.get`, `operations.acknowledge` and [queued input previews](protocol.md#routed-submissions) |
| Paged history and deferred content | `session.history`, `session.itemChunk`. Request a byte budget on `session.subscribe` and optionally set `lazyToolDetails` to load full tool results on expansion. See [paging](protocol.md#3-subscribe-and-follow) |
| [Tool views](protocol.md#declarative-tool-views) (`toolDisplayV1`) | Opt in per `session.subscribe` with `toolDisplay:true`; read `items[].display`. [Lua reference](tool-views.md) · [Pi recording bridge](protocol.md#subsession-bridge-v1) |
| Session handles | `session.new`, `session.open`, `session.close`, `session.subscribe`, `session.unsubscribe` |
| Session actions | `session.prompt`, `session.abort`, `session.dequeue`, `session.compact`, `session.models`, `session.setModel`, `session.thinkingLevels`, `session.setThinking`, `session.commands`, `session.dialog`, [`session.workerTranscript`](protocol.md#7-subsession-conversations), [`session.fork` (Pi and Codex)](#fork-from-a-turn) |

On a routes-enabled connection, the TUI guards `session.abort` with the displayed writer generation when available and the running operation ID when unambiguous. A forced `session.close` can guard the generation too. If a guard no longer matches, nothing stops: the TUI warns without retrying or changing your queue or draft.

| Event | Sent to | Description |
| --- | --- | --- |
| `sessions.live` | all connections | Running sessions (full replacement), with the optional `workingStartedAt` of an active run |
| `sessions.changed` | all connections | History on disk changed; call `sessions.list` again |
| `projects.changed` | all connections | Project list (full replacement) |
| `fast.changed` | all connections | Desired Pi Fastmode tier and options |
| `dashboard.changed` | Dashboard subscribers | Full snapshot replacement, not a delta. The subscribe response precedes later events. `revision` is only comparable within one daemon lifetime; resubscribe after reconnecting |
| `usage.changed` | `usage.plans` subscribers | Plan quotas (full replacement) |
| `accounts.changed` | `accounts.list` subscribers | Account metadata (full replacement); may contain usernames or emails |
| `plugins.commandsChanged` | all connections | Plugin command names after a reload (full replacement) |
| `plugins.sidebarChanged` | all connections, no subscription | Plugin sidebar items and footer (full replacement; `[]` clears items, an absent footer clears it) |
| `plugins.changed` | all connections, no subscription | Refetch `plugins.list` if needed. A `widgets` array replaces the widget registry in full |
| `plugins.planChanged` | all connections, no subscription | Legacy plan placement; ignored by official clients and does not control `extensions` |
| `session.operationChanged` | negotiated session subscribers | Updated operation status |
| `session.patch` | subscribers | Session delta |
| `session.notify` | subscribers | Extension notification; known facts add optional `code`/`params` |
| `session.editor` | subscribers | Extension sets the input text |
| `session.closed` | subscribers | The handle is gone (session deleted, or a session without conversation stopped) |

## Development and testing

See [Contributing](../CONTRIBUTING.md#test-in-isolation) for the full Go and Web checks, fake Pi and Codex processes, and a runnable PTY example. In a dedicated Bash shell, source [tests/e2e-env.sh](../tests/e2e-env.sh) before testing. Verify that `HOME`, `MOGU_STATE_DIR`, `PI_CODING_AGENT_DIR` and `CODEX_HOME` all point inside the sandbox. Never use personal sessions or credentials.

## Known limitations

- See [compatibility](#compatibility) for the scope of fixture and native CLI checks. They do not guarantee model service availability.
- Not implemented yet: status-line slots. Lua plugins are a trial; their API may change.
- The daemon has no built-in TLS. WebSockets are encrypted, but serving the WebUI over plain `http://` relies on a [trusted network](#private-network); otherwise use an SSH tunnel or HTTPS/WSS proxy. The transport encryption has not been independently audited.
- Plan usage of Pi instances depends on non-public endpoints and may break.

## License and provenance

MIT licensed; see [LICENSE](../LICENSE) (the original copyright notice is kept). Parts of the code are adapted from the MIT-licensed pi-goui project; its copyright notice is kept in `LICENSE`, and the affected source files say so in their comments.
