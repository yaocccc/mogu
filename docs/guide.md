# Mogu User Guide

[简体中文](guide.zh-CN.md) · [Documentation](../README.md#documentation) · [Configuration](configuration.md) · [Web client](../web/README.md#use) · [Plugins](plugins.md)

`mogud` runs [Pi](https://pi.dev/), native Codex App Server, or Antigravity CLI (`agy acp`) on the backend host, managing writers, session state, operation receipts, extension dialogs, and native history reads.

`mogu` (Bubble Tea TUI) and [Mogu Web](../web/README.md#use) are pure WebSocket protocol clients: neither starts backends nor accesses daemon host files directly, and both can run on another machine.

**Never write concurrently to the same native session** from another daemon or standalone CLI (`pi`, `codex`, or `agy`); Mogu enforces at most one writer per session within a single daemon and takes no cross-process lock.

- **Daily use** · [First-run recap](#first-run-recap) · [Dashboard](#dashboard-home) · [Sidebar](#sidebar) · [Worktrees](#worktrees-for-new-sessions) · [Model picker](#model-picker) · [Tool results](#tool-results-and-views) · [Fork](#fork-from-a-turn) · [Questionnaires](#questionnaires-and-dialogs)
- **TUI reference** · [Key bindings](#key-bindings) · [Slash commands](#slash-commands) · [Client settings](#client-settings) · [`tui.json`](#client-configuration-tuijson) · **Other guides:** [Configuration](configuration.md) · [Protocol](protocol.md#protocol-index)

## First-run recap

Follow the [quick start](../README.md#build-and-run) to build on Linux, verify your native CLI as the daemon user, and launch:

```sh
bin/mogud doctor && bin/mogud
bin/mogu --check && bin/mogu
```

Drop `bin/` if installed on `PATH`.

- **`--check` vs interactive launch.** Without `--url` or `MOGU_URL`, `--check` probes the local daemon, prints `daemon.info` JSON, and exits `0` without reading or updating saved daemon state; interactive `mogu` may reconnect to the last used daemon (`lastDaemon`).
- **`mogu` never starts `mogud`.** If local discovery finds no running daemon, `mogu` prompts you to start `mogud` and exits `1`.
- **Projects and `--cwd`.** Launch in another directory with `--cwd`. The client matches the deepest parent project in `projects.json` (by whole path components), or opens **Set up a project** to register the directory on the daemon host.
- **First-send session creation.** New sessions start as local drafts (`Ctrl+N` / `/new`); the daemon creates the session only on the first send, applying the staged model and thinking route.

For backend setup, CLI flags, pairing, remote access, state security, backups, and troubleshooting, see [Configuration](configuration.md).

## Dashboard (Home)

The TUI opens on Home unless you launch directly into a session. Switching between Home and drafts preserves unsent input and never stops running tasks.

- **Home vs drafts.** Press `Ctrl+N` to open the new-session draft, `Ctrl+H` to return to Home, or `Ctrl+R` to search history. A dot beside **New session** marks an unsent draft; click the centered project name on New session to switch projects in place (keeping your input and focusing the composer). Typing or pasting on Home edits the draft; `/` opens commands.
- **Overview.** One full-width card shows today’s sessions, turns, active projects, and tool calls. Below them, the activity heatmap and 7-day token usage (including cache hit rate) sit side by side on wide screens and stack on narrow screens. Hover over a day for its date and turn count. Session and project totals cover the weeks shown.
- **Other widgets.** Home also shows shortcuts, built-in [plan quota](configuration.md#plan-usage-and-accounts) (when enabled), and [plugin cards](plugins.md) (hidden when returning no blocks). Widgets do not appear in drafts or empty sessions.
- **History scope & caching.** History statistics aggregate **all enabled Pi and native Codex instances** on the daemon (Antigravity CLI does not contribute to Dashboard history statistics yet; dates use daemon local calendar days, and identical working directories merge into one project while sessions remain separated by store). All Dashboard viewers share one cached background scan refreshed at most about once a minute; viewing never launches Pi, Codex, or Antigravity CLI or calls a model. Switching to a chat or disconnecting unsubscribes. Hiding Overview keeps a passive subscription (no scan) so plugin cards and built-in quota still update.
- **Codex scan limits.** Scans `rollout-*.jsonl` and `.jsonl.zst` under each `CODEX_HOME/sessions/` (excluding archived directories; archiving or deleting later does not erase counted activity), skipping damaged archives and files needing >8 MiB decompression window or expanding beyond 512 MiB.
- **Layout editing.** In TUI `/setting dashboard`, press `Enter`/`Space` to toggle a widget and `[`/`]` to reorder (each plugin card moves independently by title). In the welcome editor, `Ctrl+S` stages the text (`""` hides the heading); **Restore default layout** resets widget order/visibility while keeping the welcome draft. Choose **Apply and save** (`Ctrl+S`) to commit together, or `Esc` to discard. In Web, drag widgets to reorder and changes save immediately.

## Sidebar

**Web sidebar**

- **Navigation.** The daemon switcher and search (`/resume`) are at the top left. Toggle the sidebar from the chat header. **New session** and **Home** are below. **Settings** and any enabled quota appear at the bottom.
- **Grouping.** The sliders button on the first session heading lists **By status** and **By project** on separate lines. A check marks the current choice, which is remembered. Selecting a project in the draft doesn't filter history. In either grouping, opening a saved session highlights it in place rather than moving it to the top.
- **By status.** **In progress** lists sessions waiting for input or running. **Idle** includes recent history across the workspace daemon’s projects. Each session appears once, with its backend’s brand on the left. Hover over the logo for the instance name and `short`. On the right, a dot (waiting) or spinner (running) replaces the time. If work finishes while you’re away, a check appears beside the time. Opening the session clears the check.
- **History.** Each list previews five idle sessions. The current session, unread completions, and running or waiting sessions stay visible even outside that preview. Visiting other sessions doesn’t add extra rows. Use **Load more** to expand the list and **Show less** to return to the preview. Reload restores Home, the new draft, or the current chat, not a list of past visits.
- **By project.** Groups start collapsed. Each time you expand or collapse a group, the browser saves only the groups still open and restores them on reload. Each saved project loads its own history. **Load more** shows more sessions in that group only. Worktree sessions appear under their recorded project. If no project was recorded, only an exact match between the working directory and a saved project counts. Unmatched sessions appear together under **No project**.
- **Project controls.** Hover over **Projects** to add a project, or over a saved project for **Project actions** and **+**. **+** opens a draft in that project’s root, keeping typed text without sending it. Keyboard focus and touch also expose these controls. The chat header shows the session name followed by the project name; hover over the project for the actual working directory.

**TUI sidebar**

- **Navigation.** The top-left daemon menu switches workspaces. Use it to manage bookmarks, aliases (`daemonAliases`), [pairing](configuration.md#pairing-and-remote-access) and [follow on startup](configuration.md#follow-on-startup). Search beside it opens `/resume` on **All projects**. Below, choose **New session** or **Home**. Removing the last bookmark for a daemon clears its alias, credential and follow setting.
- **Group by.** Use the grouping control on **In progress** or **Projects** (`g` with that heading focused). Click a heading or press `Enter` to collapse or expand it.
- **By status** (default). **In progress** shows running and waiting sessions. **Idle** includes recent history across the workspace daemon’s projects. Live updates and history share one row per session. Opening a followed daemon’s session switches the chat, not the workspace.
- **By project.** Expand a saved project to load its history. Worktrees follow their recorded project. Without one, only an exact directory match counts. Unmatched sessions go under **No project**. Other daemons’ live sessions appear under separate host headings.
- **Project controls.** Hover over **Projects** or a project row to reveal the available `+` and `⋯` controls. The grouping control stays visible. Use `+` or `n` on **Projects** to add a directory, or on a saved project to open its draft in the main workspace. On a saved project, `⋯`, `→` or `m` opens actions to pin, rename or delete it.
- **Session rows.** The left symbol identifies the owning backend (`backends[].short` if configured), not the model provider. A loading icon means running, `●` waiting and `✓` an unread completion. Hover for details and available archive or delete actions.
- **Order.** Each group lists sessions by the send time of the last confirmed user message, newest first. Opening a session, receiving a reply or finishing a task does not update this time. History without a recorded send follows in its original order.
- **History.** Idle and each expanded project preview five idle history entries. Current, unread and running or waiting sessions can appear beyond the preview. Use **Load more** (`→` on the pager) or **Show less** (`←`) for that list.
- **Top bar.** When space allows, the project name appears beside the title. Hover over the project to see the actual working directory, including a linked worktree. Click the session title marked `›` for available actions.
- **Projects.** Use `/project` to switch or manage projects. Projects live in daemon `projects.json`, while the active selection is client-local. On startup, the client selects the project matching the launch directory or its deepest parent (with a remote address and no `--cwd`, tries local cwd first and daemon default second without auto-registering local paths; otherwise opens **Set up a project**, and `--continue` waits for it).
- **Footer.** The gear (`󰒓`) on the left opens `/setting`. Quota appears to the right when available.
- **QUOTA.** When [plan quota](configuration.md#plan-usage-and-accounts) is enabled, displays up to 8 remaining weekly percentages (exact 10,080-minute windows; Dashboard shows up to 64), colored warning at ≤25% and danger at ≤10%. Unlike session lists, quota entries identify the actual **quota source**: Pi → Codex (`⌘` / OpenAI), Pi → Claude (`✳` / Claude), native Codex (`⌘` / OpenAI), Antigravity Gemini (`✦` / Gemini), and Antigravity shared third-party or unknown pools (`△` / Antigravity). Web renders compact quota readouts (~16px neutral SVG logo beside ~12px remaining percentage for 1–2 items, or stacked icon above percentage for 3+ items, with no background or border, folding overflow into `+N`) in the sidebar footer, and a structured popover titled **Remaining quota** with ~45px two-line rows (icon, bold model name, muted cycle, rounded backend badge, bold percentage on line 1; 4px progress bar and reset countdown on line 2; separated bottom Credits balance with thousand separators; neutral ≥15%, warning <15%, danger at 0%). TUI renders compact identifiable entries such as `⌘ 0% | ✦ 94% | ✳ 62%` or `C1 32% | C2 96% | △ 94%` (explicit `backends[].short` overrides the terminal symbol while preserving Web logos; overflowing whole items collapse to ` | …`, and ultra-narrow terminals drop optional symbols before hiding the first percentage). Hover (tap on mobile; wheel-scroll in TUI) for popover details, bars, reset countdowns, and up to 64 detail rows.

**Session names.** Renaming a session sets a Mogu alias, even during a run. It does not change the name in the native client. A [native rename event](protocol.md#renaming-deleting-and-hiding-sessions) from the bound writer replaces the alias; reconnecting does not pick up offline renames.

If a session has no name, Mogu can display the first user message as its title. This does not call a model or write a name to the backend.

**Sending.** Press `Enter` to send directly. During a run, match the active route and thinking level. No settings or speed changes apply. If injection is unavailable, the send is rejected before writing rather than queued. Sending clears the composer and shows a dimmed copy of your message marked “Sending…” in the transcript. The message returns to normal brightness when accepted. Each message stays visible until it appears in the transcript or the run ends. If delivery of your message is uncertain, Web and TUI warn once and restore the original text, images and any handoff draft. If non-delivery is confirmed, they restore the input and show the reason once, even after an earlier warning. Restoration replaces any new draft in the original composer without prompting. Duplicate receipts leave later edits intact. If the backend accepted the message but the outcome is unknown, you get one warning without restoration. Neither client shows a notice just because a lookup found no receipt, requires confirmation or retries automatically.

**Antigravity CLI.** Sending during a run starts another request in the same session, without pinning it to a particular turn. The working line shows elapsed time and, when reported, input and output tokens for this request. It omits the model call count rather than assuming `1 turn`.

**Narrow terminals & resizing.** The sidebar hides automatically on narrow screens; click `◫` in the header for a full-screen sidebar. `Tab` does not focus the sidebar by default—bind `mogu.sidebar.focus` for keyboard focus. Drag the divider to resize (≥24 cols sidebar, ≥40 cols chat; session-local, not saved).

## Worktrees for new sessions

If the project path is a Git checkout root, you can start a session in another worktree without changing the selected project or switching branches in the original checkout.

- **TUI:** In a connected, idle new-session draft not yet bound to a session, click the Git branch status below the project path or enter `/worktree` without arguments. Choose **Main workspace**, an existing checkout, or **New worktree**. To create one, enter a name such as `fix-login`, then review or edit the optional branch, base, and absolute path in the list and confirm.
- **Web:** In **New session**, click **Main workspace** or the current worktree name below the project path. Use the field at the top to find an existing worktree by name and select it, or enter a new name and click **Create** to create and select it.

By default, Mogu creates a branch with the worktree name from the project checkout’s `HEAD`. The checkout goes under `worktrees/` in the daemon’s state directory (normally `~/.config/mogu/worktrees/<name>`). Web can preview images and static HTML from this worktree or another checkout. Relative paths start at the session’s working directory. For files in the main workspace, use an absolute path to avoid confusion.

Each daemon’s New session draft stays in client memory only and is cleared on reload or restart. The draft marker appears only when the composer contains text or images—opening a blank page or changing the model or worktree alone shows none. Your input follows project and worktree changes; switching projects resets the target to the new project’s main workspace. Receipts and existing sessions’ input stay with their original targets.

If session creation fails or the connection drops during creation, the client keeps the text and images with the original project and worktree. It never resends them automatically. Use **Unsent draft** in the Web sidebar to reopen or discard a draft kept separate from New session.

**Creation is immediate.** The new worktree does not copy uncommitted changes and stays even if you never send a message. Mogu never automatically merges or deletes it. If the result is unclear, reopen the worktree list and inspect the checkout before retrying.

**TUI session title bar.** The right side shows context usage, the Git branch with nonzero `+add-del` counts, and the summary button. Line counts include staged and unstaged text changes, excluding untracked files, binary files, and submodules. Conflicts or incomplete diffs hide the counts.

At session creation the daemon validates linked worktree ownership; clients do not rediscover worktrees on first send. The **Current project** list in TUI `/resume` matches the recorded project or actual working directory. For sidebar grouping, see [By project](#sidebar). Removing a worktree preserves indexed ownership; independently managed native worktree sessions are not automatically grouped. `--continue` matches only the exact working directory.

## Model picker

- **Open & filter.** Open with `Ctrl+L` (in Web, subject to browser shortcuts), footer model click, or `/model`. When multiple backends are available, the picker always opens on **All**, with models grouped under non-selectable backend headings. Use `Tab`/`Shift+Tab` (or `←`/`→` inside the list) to cycle between **All** and individual backends. `Space` applies and stays open; `Enter` applies and closes; `Esc` closes without reverting applied choices.
- **New drafts.** TUI and Web each remember the last model you explicitly selected for this daemon, even in an existing session. An unselected draft uses that exact model if available, otherwise the first available model in the list. This fallback does not replace your saved choice. **All** only changes which models you see.
- **Thinking & Fastmode.** `↑`/`↓` reach `Thinking` and `Fastmode` rows when available (`←`/`→` adjusts; TUI also supports `Alt+←`/`Alt+→` for Fastmode, clicking for a dropdown, or scroll wheel; Web uses a stepped slider and option buttons).
- **Client-local persistence.** Thinking level and Codex speed persist per daemon, instance, provider, and model (`routeThinking` / `routeSpeed` in `tui.json`; browser local storage in Web; if the TUI cannot write the file, it warns and keeps the choice until exit). When switching models or starting a draft without a saved thinking level (or if unsupported), the client falls back through `high` → `medium` → `xhigh`, else unset. For native Codex speed (when advertised by the model), `normal` saves explicit standard speed and `auto` clears the saved override to inherit thread speed; speed applies to new turns only. Each send fixes its own parameters. Changing a preference does not alter running inputs or confirm a change in live backend settings.
- **Cold preview & history matching.** Reopen `/model` after changing Pi or Antigravity CLI settings to refresh. Before Pi starts, Mogu previews local `models-store.json` + `models.json` plus any explicit `defaultProvider`/`defaultModel` filtered by `enabledModels`; a running Pi confirms live availability. For Antigravity CLI, new drafts query `agy models` within a 6-second budget; a failure or timeout omits its models until refreshed. Reopened history displays its recorded route and reuses it on first send only on a unique match.
- **Same-instance vs cross-instance.** On a new draft, `/model` shows all ready backends; once a session is bound to a backend, the picker lists only that instance’s models under the `Model` heading. Ordinary sends continue the same native session. To move a conversation to another backend, run `/handoff` (or **Handoff to backend…** in Web) to prepare a redacted Markdown draft in the New session composer (prompting before overwriting any existing draft) for explicit review and submission (see [Choosing backends](configuration.md#choosing-backends)).

## Tool results and views

- **Native Codex live preview & items.** Live turn previews hold up to 256 items and 4 MiB (long output ends with `[output truncated]`; full saved history loads after turn verification). If a burst fills the event queue, Mogu closes the Codex connection rather than dropping an approval or turn end—check session status before resending. `fileChange` cards expand per-file add/delete/update/move counts and full patches in the Inspector (only completed calls are marked applied; declined, failed, and interrupted calls keep proposed patches). Unknown Codex items stay visible with markers such as `[unsupported Codex item] · futureType · 2/5`.
- **TUI tool groups & Inspector.** Click a group header to toggle it (the latest group opens during a run unless manually closed). Open groups show the 4 most recent calls plus any running, failed, or manually expanded earlier calls (click **N earlier calls** to reveal the rest); `Ctrl+O` toggles all tool cards. Hover the top-right corner of an expanded card and click `View ↗` for the side-by-side Inspector (`Esc` or `Close ×` returns; drag its left divider to resize ≥20 cols while keeping ≥40 cols chat, session-local—panes clip while dragging and reflow on release; full-screen below 60 cols).
- **Web preview clipping.** Collapsed tool cards in Mogu Web shorten lines exceeding 8,192 UTF-16 code units in text previews only; open details for the full text.
- **Declarative tool views.** Optional summary cards identify their source (`@host` or plugin ID) and open read-only pages on demand without running the tool (in TUI, `F7` cycles visible page links and `Enter` opens). Native raw details (**View ↗**) and failure indicators always stay available; an enabled plugin declaring the same backend and tool replaces the built-in card, and clients not requesting views receive no `display` payload. Native Codex collaboration (`codex:worker`) uses the single built-in `@host` template; Pi Worker (`pi:worker`) has no built-in view and uses the opt-in `worker.lua` plugin. See [Worker and built-in templates](tool-views.md#worker-and-built-in-templates) for setup, precedence, and the view DSL.

## Fork from a turn

Forking is available on backends that support it (Pi and Codex; unsupported on Antigravity CLI v1) and stays on the original session's backend regardless of the next-turn model selected (to continue on another backend, use `/handoff`; see [Choosing backends](configuration.md#choosing-backends)).

- **How to trigger.** Hover one of your messages in a saved session and click `[Fork from here]`, or run `/fork` (newest-first turn list; action `app.session.fork`, unbound by default). Forking runs immediately with no confirmation.
- **Pi rules.** Requires a visible fork-enabled session with verified history. Picking your latest message while idle copies the entire active branch (even if aborted, failed, or missing tool results); picking an earlier message requires a completed reply with all tool results and stops before your next message. Saves a sibling file named `[n]<original name>` in the same directory.
- **Codex rules.** Forks through the complete selected native turn (including tools and extra input in that turn). Requires a completed turn, verified ownership, and a Codex build supporting `thread/fork` with `lastTurnId`.
- **Result & disconnects.** The new session opens cold with an empty draft and appears under the source in history; the source session, running task, scroll position, and draft stay untouched. Forking is refused if the turn is running, incomplete, stale, or lacks a writer; if the connection drops mid-fork, the outcome is unknown—check history instead of retrying.

## Subagents

With [subagent profiles](configuration.md#subagent-profiles), Pi and Codex can delegate to each other. Each child is a persistent session with its own model, context and native history, not a fork. Open it under its parent in either sidebar to chat directly. Children cannot detach, delegate further or message siblings. The writer's existing `ask_question` tool is unchanged.

- **Create:** `create_subagent(profile, title, prompt, worktree?)` starts the first turn asynchronously and returns `logicalId`, `operationId` and delivery state, not the finished answer. Sessions share the working directory by default. Set `worktree` to `true` to create a separate Git worktree. If startup fails after checkout, inspect `git worktree list` before trying again.
- **Resume:** `list_subagents()` returns all direct children, including archived and finished ones, with ID, title, model, directory, runtime status, latest dispatch state and any available summary. After context compaction or restart, use this list to continue an existing session. Reuse keeps the session’s current model, including changes made by the user.
- **Message:** The parent calls `send_message(to, message)` with a child's ID. The child's only new tool is `send_message(message)`, addressed to its parent. Messages start a turn when idle or steer the current turn when supported. A busy Antigravity CLI child returns `writer_busy` without starting a second request. You can reuse it when idle. A child also gets `writer_busy` if its parent is still accepting a previous report or running a turn started by one. Automatic results still wait their turn.
- **Interrupt:** `interrupt_subagent(logicalId, operationId)` stops only the matching current dispatch. Use the `operationId` from the turn’s initial dispatch, not a later message injected into that turn. The session survives, and a stale ID cannot stop a later user turn.

Child messages and dispatch completion or failure notify the parent automatically and can wake it without polling. Notifications are not new dispatches. A user stop suppresses late wakeups from prior work. Wakeups are not guaranteed across crashes. If delivery is uncertain, check the receipt by `operationId` rather than resending.

## Questionnaires and dialogs

- **Extension dialogs (`select`, `confirm`, `input`, `editor`).** Sent to every attached client; **the first client to answer wins**, and the prompt clears elsewhere or on timeout. In the TUI, dialogs render inline at the bottom of the transcript without obscuring messages: press `Tab` to defer, `Esc` to cancel, or click / press `Enter` on an empty composer to resume. Switching sessions keeps partial selections and input.
- **Questionnaires (Pi, Codex & Antigravity CLI).** All three backends feed the same generic questionnaire UI: Pi uses Mogu's ephemeral loopback `ask_question` MCP tool per writer (isolated credentials revoked on exit, without editing user settings); Codex supports native multi-question `request_user_input` (writer-level default-mode support is enabled automatically unless disabled under **Settings → Backend Tools**) alongside per-writer loopback MCP injection; Antigravity CLI uses native ACP `elicitation/create` form prompts (keeping `mcpServers: []`, without injecting Mogu MCP). TUI and Web uniformly render per-question tabs (`←`/`→` in TUI), option descriptions, `Space` to toggle multi-select (`multiSelect: true`), optional custom **"Type your own…"** answers when permitted, and skippable optional questions (`Enter` saves the question, `Esc` leaves text entry).
- **Single-question direct submit & multi-question Review.** Single-question forms submit immediately on answer without a review step (validation failures re-prompt inline with an error message). Multi-question forms require explicit **Submit** on the **Review** page before returning all answers together (select any question to edit; `Shift+↑`/`↓` scrolls long answers in TUI; cancelling discards all). Answers return directly to the active native request or tool call, never as a new user message.
- **Permission approvals & trust.** When Codex requires approval for MCP `ask_question`, it prompts for a one-time approval first—approval trust does not auto-approve it, and approving the call does not submit answers (24-hour tool timeout). Supported Codex approvals and unambiguous one-time Antigravity CLI permission prompts (`allow_once`) default to manual approval and offer **Trust this session** alongside one-time options: after a successful one-time answer, the daemon auto-approves pending and future eligible approvals in that logical session in memory (across clients and idle writer reopens) until `mogud` restarts, without writing `mogud.json` or affecting other sessions. Persistent global and per-backend rules are configured on the daemon host in `mogud.json` with clear precedence: global top-level `trustAll` / `trustedDirectories` (highest, covering both Codex and Antigravity CLI), then per-backend `backendTrust.<kind>` (`codex`, `agy`). Config changes take effect live on every new approval without restarting `mogud`. Mogu always sends one-time native approvals, never enables native persistent rules, and never uses session trust, directory trust, or `trustAll` to auto-answer ordinary questionnaires on any backend. See [`mogud.json`](configuration.md#mogudjson) and [Local MCP server (`ask_question`)](architecture.md#local-mcp-server-ask_question).

## Key bindings

Defaults are shown below; `/help` displays active bindings. On Windows/WSL several defaults shift (including `Alt+V` paste and `Alt+P` previous model). Override any binding in `tui.json`.

| Scope | Key | Action |
| --- | --- | --- |
| Input | `Enter` | Send directly |
| | `Ctrl+J`, `Shift+Enter` | New line |
| | `Ctrl+G` | Edit draft locally in `$EDITOR`, `$VISUAL`, or `vi` (e.g. `EDITOR='code --wait'`); keeps draft on failure |
| | `Esc` | Close completion/overlays first, otherwise abort the run |
| | `Ctrl+V` (`Alt+V` on Windows/WSL) | Paste from system clipboard (`[imageN]`, `@path`, or text) |
| | `Ctrl+C` | Clear input; press twice on empty input to quit |
| | `Ctrl+C`, `Ctrl+X` (with selection) | Re-copy active mouse selection (before clearing/quitting) |
| | `Alt+R` | View receipts (read-only) |
| | `↑` (empty input) | Recall sent messages |
| | `Tab` | Accept active completion |
| Session | `Ctrl+N` | Open the new-session draft |
| | `Ctrl+H` | Return to Home without discarding drafts or stopping tasks |
| | `Ctrl+R` | Search `/resume` without clearing the draft: **Current project** from the input, **All projects** from the sidebar |
| | `Ctrl+↑` / `Ctrl+↓` | Cycle through sidebar session rows in order, skipping controls and collapsed groups |
| | `Ctrl+1`–`Ctrl+9` | Select the first nine session rows in that same order |
| | `Ctrl+D` | Quit the client from the input. You’ll be asked before unsent drafts or local copies of pending input are discarded. Tasks keep running. |
| | `F2` | Rename current session or selected sidebar item |
| | (unbound) | `app.session.fork`: fork from a turn (same as `/fork`) |
| Model | `Ctrl+L` | Open model picker (or click footer model name) |
| | `Ctrl+P` / `Shift+Ctrl+P` | Next / previous model |
| | `Shift+Tab` | Cycle thinking levels |
| View | `Alt+H` | Show/hide thinking blocks |
| | `Ctrl+S` | Open settings (same as `/setting`) |
| | `Ctrl+O` | Expand/collapse all tool cards |
| | `PgUp` / `PgDn` | Scroll page |
| | `Ctrl+Home` / `Ctrl+End` | Jump to top / latest and follow |
| Sidebar | `Alt+S` | Show/hide sidebar |
| | `Delete`, `Ctrl+D`, `Ctrl+Backspace` | Delete selected session when sidebar is focused (with confirmation) |
| | `Ctrl+R` | Rename in `/resume`; in **Archived**, `Ctrl+R` restores without opening, `Enter` restores and opens, `Delete`/`Ctrl+D` permanently deletes |

- **`/` and `@` completion.** Leading `/` completes built-in, plugin, and (when running) backend commands. `@` completes files/directories on the daemon host (session cwd or project dir; filenames rank ahead of paths; up to 50 shown). The daemon scans at most 20,000 entries and skips `.git`, `node_modules`, `.cache`, and `.venv`; pending lookups block `Tab`/submit from picking stale results.
- **Clipboard paste.** `Ctrl+V` (`app.clipboard.pasteImage`) uses `wl-paste` (Wayland) or `xclip` (X11), falling back to OSC 52 text. Images attach as `[imageN]` markers (deleting a marker drops the image; non-image copied files become local `@path` references). Messages plus images must fit the 16 MiB frame limit; failed sends restore text and images.
- **Code blocks.** Web and TUI fold Markdown code blocks longer than 18 lines, showing the first 18 by default. Web counts source lines and lets you scroll through the full code inside the preview. TUI counts screen rows after wrapping. Click **Show N more lines** below the preview to expand the full block, then click **Collapse** at the top or bottom of the block to return to the preview. **Copy** always copies the full code, preserving indentation without fences or soft wraps.
- **Drag-to-copy.** Left-drag over the conversation, Inspector, or draft copies on release via OSC 52 (dragging past the edge scrolls; draft copy joins soft wraps and keeps line breaks; SSH/tmux may need `set -g set-clipboard on`; hold `Shift` for native selection). Scrolling briefly displays a non-clickable transient scrollbar in the rightmost column.
- **Files & links.** Clicking a link or path in conversation messages follows `linkClick`: `open` (default: `xdg-open`/`open` for `http`/`https`, or `$EDITOR` / `$VISUAL` / `vi` on the **client** machine for local regular files, ignoring `:line[:column]`, refusing directories and network paths, and copying the path if missing locally) or `copy` (OSC 52).

## Slash commands

| Command | Description |
| --- | --- |
| `/new` | Open the new-session draft |
| `/worktree` | Choose or create a Git worktree for a new session |
| `/home` | Return to the Dashboard |
| `/project` | Choose, add, pin, rename, or delete projects |
| `/summary` | Show read-only plugin summaries for the current session |
| `/resume` | Browse, search, restore, and resume sessions (see pagination and loading notes below) |
| `/model` | Open the model picker (model, thinking, Fastmode) |
| `/name [name]` | Rename the current session (prompts if omitted) |
| `/fork` | Fork from a chosen turn into a new session |
| `/handoff` | Prepare a sanitized handoff draft for another backend in the New session draft (no arguments; confirms before overwriting) |
| `/archive` | Confirm archiving the current session (keeps native history; restorable from **Archived**) |
| `/delete` | Confirm permanent deletion of all native histories and Codex subthreads |
| `/compact [instructions]` | Compact context on an active idle published session (Pi accepts optional instructions; Codex takes no arguments; unsupported on Antigravity CLI v1; resume cold sessions first) |
| `/abort` | Abort the current run |
| `/setting [group]` | Open client settings (`appearance`, `dashboard`, `quota`, `plugins`, `connection`, `backend-tools`) |
| `/reload` | Reload plugins and hot settings on the chat's daemon (see [Reload](plugins.md#reload)) |
| `/help` | Show active key bindings and slash commands |
| `/quit` | Quit the client (daemon and running tasks keep running) |

- **Permanently deleting one session.** When you confirm deletion in the TUI or Web, the session disappears from the list. You have **3 seconds** to choose **Undo** (or press `Esc` in the TUI) to cancel the entire operation. Only then does the client send the request. Deleted content cannot be recovered.
  - If the session is associated with a Git worktree, check the path in the dialog. Mogu only tries to remove the worktree after successful session deletion if you turn on **Also delete worktree** on the Web or choose **Delete session and worktree** in the TUI. **Branches are kept, but uncommitted changes and untracked files are lost.** Mogu does not check whether other sessions share the directory. Removal failures are reported separately and do not restore the session. Archiving, closing and clearing the archive never remove worktrees.
- **Deleting an Antigravity CLI session.** After you confirm `/delete`, Mogu runs `agy conversations clean --yes <ID>` once with the full ID of the selected session under `~/.gemini/antigravity-cli`. You do not need to close unrelated sessions. The CLI may also delete the session’s subagents. This cannot be undone. Use `/archive` to keep the history.
  - If an archived session’s database is already missing, Mogu skips the command. It removes the archive entry only after verifying that the session’s summary and upload directory are also absent. Otherwise the entry stays archived.
  - **If the outcome is unknown, check native history first. Do not retry blindly.** Mogu blocks further writes and deletion attempts for this session until you restart `mogud`. Wait for active tasks to finish before restarting. A restart neither completes the deletion nor verifies that it succeeded.
- **Resume lists & lazy history (`/resume`).** Groups span **Current project**, **All projects**, **Archived**, and per-backend instances (`Tab`/`Shift+Tab` keeps the filter). Lists load 20/page (sidebars show 5 + **Load more**/**Show less**); filters search titles, first message, directory, and IDs across all pages. Archived items restore via `Enter` (and open) or `Ctrl+R` (restore only), or delete via `Delete`/`Ctrl+D`. Chats initially load ≤64 KiB / 100 items, prefetch ≤256 KiB / 256 items near the top, and lazy-load deferred oversized items on scroll (showing a compact card meanwhile; reopen the session in TUI or click **Retry** in Web on failure).
- **Plugin commands.** Invoke daemon [Lua plugin](plugins.md) commands via `/<cmd> [args]`, `/<id>.<cmd>`, or the legacy reserved `/plugin:<id>.<cmd>` syntax (also in drafts). Precedence is **built-in > plugin > backend** (ambiguous short names require `/<id>.<cmd>`); unknown `/commands` pass through to Pi unchanged.

## Client settings

Open settings via `/setting [group]` (`Ctrl+S` in TUI) or the footer gear (`󰒓`); Web provides tabbed settings dialogs (including drag reordering for sidebar sections).

- **TUI navigation.** Groups: `appearance`, `dashboard`, `quota`, `plugins`, `connection`, `backend-tools`. Switch tabs with `←`/`→` or `Shift+Tab`/`Tab`, press `Enter` to toggle or drill in, and `Esc` to return or close. Browsing themes previews live (`Enter` saves, `Esc` restores); Dashboard changes stage in draft until `Ctrl+S`.
- **Client-local vs daemon-wide.** `appearance`, `dashboard`, `connection` bookmarks/aliases/follow, and per-client plugin card/sidebar visibility save locally (`tui.json` in TUI, browser storage in Web). Enabling/disabling plugins (`plugins`), built-in [plan quota](configuration.md#plan-usage-and-accounts) master/sources (`quota`), and disabled backend tools (`backend-tools`) save on the daemon (`mogud.json`, `plugin-usage.json`, and `backend-tools.json`) and apply to all clients on that daemon.
- **Backend tools (`backend-tools`).** Disable tools per instance (wide TUI splits instances left and tools right; narrow opens separately); changes apply on the **next writer start** (including reopening a reclaimed session, not to a running writer). Pi accepts suggestions or exact case-sensitive tool names (e.g. `mcp__mogu__ask_question`, no wildcards; undoing does not override Pi CLI args); Codex exposes its 5 native switches (`web_search`, `update_plan`, `request_user_input`, `view_image`, `shell_tool` covering `exec_command` and `write_stdin`). Antigravity CLI is read-only until you [enable the hook](configuration.md#antigravity-cli-tool-switches). It blocks execution without hiding tools from the model. This is a tool filter, not a security sandbox.

## Client configuration (tui.json)

Stored in the client host's state directory (`~/.config/mogu/tui.json` by default; concurrent writes serialize through `tui.json.lock`). Saving one setting preserves all other keys; invalid values report a startup notice and fall back to defaults.

```json
{
  "theme": "gradient-classic",
  "dashboard": [{"id": "overview"}, {"id": "keyboard-shortcuts", "hidden": true}],
  "dashboardWelcome": "",
  "hiddenPluginSidebar": ["todo.tasks"],
  "language": "en",
  "linkClick": "open",
  "messageStyle": "style2",
  "keybindings": {
    "app.session.new": "ctrl+n",
    "tui.input.newLine": ["ctrl+j"],
    "app.thinking.toggle": []
  }
}
```

**User-editable preferences:**

| Key | Default / values | Description |
| --- | --- | --- |
| `theme` | `"gradient-classic"` | 20 built-in palettes plus `"random"` (picked once per launch); legacy theme aliases accepted. |
| `dashboard` | Built-in order | Array of `{"id", "hidden"}` entries; supports built-in widget IDs, `card:<plugin>.<card>`, and `meter:quota`. |
| `dashboardWelcome` | `null` (default text) | Custom Dashboard greeting; `""` hides the heading. |
| `hiddenPluginSidebar` | `[]` | Array of qualified plugin sidebar IDs hidden locally (e.g. `["todo.tasks"]`). |
| `language` | `"en"` / `"zh"` | Client UI language only; when omitted/invalid, falls back to first non-empty `LC_ALL`, `LC_MESSAGES`, `LANG` (`zh*` → Chinese, else English). |
| `linkClick` | `"open"` / `"copy"` | Action when clicking links or file paths in conversation messages. |
| `messageStyle` | `"style1"` / `"style2"` / `"style3"` | Default `style2` (borderless soft backgrounds); `style1` adds borders and `│`/`└` tool gutter; `style3` uses left ownership markers, card-tinted user bubbles, and `│`/`└` gutter. Centered column width: 110..180 cols (full ≤110, else `110 + 80%` extra, max 180). |
| `keybindings` | See [`defaults.json`](../internal/tui/config/defaults.json) | Map of action name → key string or array (`[]` unbinds). |

**Client-managed persistence keys** (updated via the UI; never store tokens, which live in `daemon-tokens.json`):

| Key | Description |
| --- | --- |
| `lastDaemon` | Last connected daemon key (`local` or canonical `ws://`/`wss://` URL) used for reconnect when `--url` and `MOGU_URL` are unset. |
| `daemonBookmarks` | Saved remote `ws://`/`wss://` daemon URLs (no credentials, query, or fragment). |
| `daemonAliases` | Map of daemon key (`local` or canonical URL) → display name (≤40 characters, no control or formatting characters). |
| `daemonFollowAtStartup` | List of daemon keys (`local` or bookmarked paired URLs) monitored for active sessions on startup. |
| `sidebarByProject` | `false` (default) groups by status; `true` groups by project. |
| `expandedProjects` | Expanded project groups, initially `[]`. The TUI saves opaque keys per daemon and project root, including **No project** (empty root). |
| `lastRoute` | Last explicitly selected model per daemon, stored as an opaque route ID. |
| `routeThinking` | Saved thinking level per daemon, instance, provider, and model. |
| `routeSpeed` | Saved Codex service-tier speed override per daemon, instance, provider, and model (`auto` removes the entry). |
