# Mogu user guide

[Home](../README.en.md) · [Configuration](configuration.md) · [Web and mobile](../web/README.md#use) · [简体中文](guide.zh-CN.md)

New here? [Start the service](../README.en.md#build-and-run) first. These examples use the terminal. Most commands also work on the Web. `/help` shows available commands and [shortcuts](#key-bindings).

## Slash commands

| Task | How |
| --- | --- |
| Start work | `/new` for a draft → `/project` for a directory → `/model` for a model → [send](#sending-messages) |
| Pick up where you left off | `/resume` to [search history](#sidebar), `/name <name>` to set an alias |
| Leave a task running | `/quit` the terminal or close the page. Keep the service running. Use `/abort` to stop the task |
| Try another approach | [`/fork` from a turn](#fork-from-a-turn) · [`/handoff` to another backend](#hand-off-to-another-backend) · [`/worktree` for a separate checkout](#worktrees-for-new-sessions) |
| Check progress | `/summary` for [subtasks](#subagents) and plugin summaries |
| Compact context | Use `/compact` with a running but idle session process. Pi accepts instructions, Codex takes no arguments, and Antigravity CLI doesn't support it |
| Organize history | [`/archive` to hide, `/delete` to permanently delete](#archiving-and-deletion) |
| Change settings | [`/setting [group]`](#client-settings) · [`/reload` for plugins and selected settings](configuration.md#mogudjson) |

Type `/` at the start of a line for completions. Built-ins take precedence over [plugins](plugins.md), then backend commands. Use `/<id>.<cmd>` or `/plugin:<id>.<cmd>` for a specific plugin. Unknown commands may be sent as ordinary messages.

<a id="first-run-recap"></a>

## Starting and connecting

`mogu` doesn't start `mogud`. For a source build, run these from the repository root with a `bin/` prefix:

```sh
mogu                         # Open the terminal client
mogu --cwd /home/me/project  # Pick a directory on the service host
mogu -c                      # Resume the latest session in this directory
```

- **Check the host.** The first run defaults to the local host. Later runs may restore the last connection. Switch workspaces or [pair](configuration.md#pairing-and-remote-access) at the top left. Opening a session on a [followed host](configuration.md#follow-on-startup) doesn't switch workspaces. **The chat can be on a different host.**
- **Pick a directory.** Projects are shared shortcuts to directories. Each client chooses its own. Click `+` next to a project to open a draft, or chat without a project.
- **Mind the draft.** Each client keeps one New Session draft per host. Switching projects keeps the input but selects the new project's main worktree. The first send creates the session. **Refreshing or quitting discards temporary drafts.**

You can use several clients, but don't write to the same session from another `mogud` or native CLI at the same time.

## Sidebar

Press `Ctrl+R` to search titles, first messages, directories, or IDs. Search starts in the current project from the editor, or all projects from the sidebar. Can't find a session? Press `Tab` for All projects, Archived, or a specific backend, then check the host. Search covers all pages.

- **Status:** `●` needs a reply, a spinner means running, and `✓` means completed but unread. The left icon identifies the backend. Each group starts with 5 idle sessions plus current, active, pending, or unread sessions. The last confirmed user message determines order, not when you opened a session.
- **Projects:** Click the grouping control or press `g` on a focused heading. Worktrees appear under their project. Without a recorded link, only exact directory matches count. Hover over a project for its path.
- **Keyboard:** [Bind a key](configuration.md#tuijson) to `mogu.sidebar.focus`. Press `n` on the Projects heading to add a directory. On a project, `n` opens a draft and `→` or `m` opens its menu. On a pagination row, `→` loads more and `←` collapses.

## Sending messages

During a run you can add instructions but can't also change the model, thinking level, or speed. Unsupported follow-ups are rejected, not queued. Antigravity CLI sends a separate request that may not join the current turn.

**Don't resend after a disconnect or timeout.** Restored input doesn't prove non-delivery.

| Status | What to do |
| --- | --- |
| Sending | Wait for acceptance. Accepted doesn't mean finished |
| Definitely not delivered | Text, images, and handoff drafts return. Fix the issue before resending |
| Delivery unknown | Input returns without resending. `Alt+R` checks only this session's pending receipts. Check the original history even if there's no match |
| Accepted, outcome unknown | Input isn't restored. [Check the original operation and history](configuration.md#recovery) |

Restoring input **overwrites new text in the same editor without asking**. Duplicate receipts don't overwrite later edits again. If creation fails or disconnects, look under the original project and worktree. On the Web, also check Unsent drafts.

### Files and images

- Type `@` to search project files on the service host, then `Tab` to complete. Pasting a local path doesn't upload the file. The terminal opens paths locally by default or copies missing paths. Web can [preview remote files](../web/README.md#preview-files-in-assistant-replies).
- `Ctrl+V` pastes an image. Delete its `[imageN]` marker to remove it. Keep terminal messages under 16 MiB including images. [Web limits differ](../web/README.md#sessions-and-controls).
- Drag to copy. Hold `Shift` for the terminal's native selection. Copy on a folded code block still copies all the code.

### Tool results and views

Click a tool group to expand it, earlier calls for older entries, or View ↗ for details. `F7` selects [tool view](tool-views.md) links, `Enter` opens one, and `Esc` returns. Opening a view doesn't rerun the tool.

Even failed or rejected Codex calls may show a proposed patch. **Only a completed call indicates an applied change.** For truncated output, check the [full history](protocol.md#native-codex-file-changes-and-unknown-items) after the turn.

### Questionnaires and dialogs

- Press `Tab` to defer. Press `F6` or click the question to resume. Across devices, the first submission wins.
- Single answers submit immediately. For multiple questions, `←`/`→` switches questions, `Space` selects options, and `Enter` saves an answer. Confirm on the summary page. Cancelling discards all answers. Mogu accepts free text; native forms may restrict choices.
- **Tool approval isn't an answer.** Codex may first request one-time approval for `ask_question`. For a single approval, don't choose [Trust this session](configuration.md#approvals-and-trust).

## Ways to continue a task

### Model picker

In `/model`, switch backend groups with `Tab`, select with `↑`/`↓`, and apply and close with `Enter`. `Space` applies without closing. `Esc` doesn't undo changes. A new draft can use any available instance. Existing sessions stay on their original instance. Changes apply next turn.

The terminal and Web remember your last manual choice separately for each host. If unavailable, new drafts preselect the first available model without changing your preference. [Missing a model?](configuration.md#troubleshooting)

Use `←`/`→` on `Thinking` and `Fastmode` when supported. Choices are stored by instance, provider, and model. Without a preference, thinking tries `high`, `medium`, then `xhigh`, otherwise stays unspecified. Codex `normal` sets standard speed; `auto` uses the thread setting.

### Fork from a turn

Use `/fork` in a saved session or hover over your message. **Selecting a turn immediately creates a separate session.** The original task and draft stay intact. Check history after a disconnect to avoid duplicates.

When idle, Pi can copy the current branch from the last message. Earlier turns require complete replies and tool results. Codex forks at the end of a completed turn, including later input in that turn. Antigravity CLI doesn't support forks. [Fork rules](protocol.md#7-fork-from-a-turn)

### Hand off to another backend

1. Use `/handoff` to choose the target instance. Confirm replacement of any existing draft or cancel.
2. Check the summary ([32 KiB by default](configuration.md#mogudjson), excluding images, reasoning, tool calls, and results). [Automatic redaction](protocol.md#handoff-disclosure) can miss secrets, private code, or personal data.
3. Verify the destination before sending manually. Only then does the new task start. The histories stay separate.

### Worktrees for new sessions

Open a draft at a Git worktree root. Use `/worktree` to select an existing worktree or enter a name and confirm creation. Switching keeps your input but doesn't copy history.

New worktrees use a same-named branch from `HEAD`, under `~/.config/mogu/worktrees/<name>` by default. **Creation is immediate, even if you never send.** Uncommitted changes aren't copied. Nothing merges automatically. Check the list after a disconnect and verify the directory before sending.

### Subagents

[Set up a `review` profile](configuration.md#subagent-profiles). In a new Pi or Codex session, ask: “Use the review subagent to check my changes. Report issues only.” Children have separate contexts but share the directory by default. Request a separate worktree for parallel edits. Children can't detach or delegate further.

- Check subtasks in `/summary`. Select with `Alt+↑`/`Alt+↓`, open with `Alt+Enter`, and return to the parent with `Alt+↑`.
- When the parent row shows a pending request, press `→` or use the subtask reply control on the Web. Archived tasks can still appear under pending requests.
- Children report completion or failure automatically. Late reports don't wake a stopped parent. After a service crash, notifications may be lost. Check the result; idle doesn't mean success. [Dispatch and interruption](architecture.md#subagent-ownership)

## Archiving and deletion

**Use `/archive` to hide a session** without losing history, children, or worktrees. In `/resume` → Archived, `Enter` restores and opens; `Ctrl+R` only restores.

`/delete` **permanently removes native history**. Stop related tasks and check the confirmation:

- Deleting a parent includes direct children (even archived ones), related native subthreads, and listed exclusive child worktrees, not ordinary forks.
- Delete worktree is unchecked by default for the current session. Removal loses **uncommitted changes and untracked files** but keeps the branch. Shared or unverified directories are skipped. Removal failure doesn't restore sessions.
- Clear on the Web deletes eligible archived sessions **across all projects**, even outside the filter. It doesn't remove worktrees.
- If uncertain, check native history instead of retrying. Antigravity CLI may also delete derived sessions. Unknown results block writes and deletion. Restarting `mogud` after tasks finish only lifts the block; it neither retries nor confirms deletion. [Deletion rules](protocol.md#renaming-deleting-and-hiding-sessions)

## Client settings

<a id="client-configuration-tuijson"></a>

In `/setting`, use `←`/`→` for groups, `Enter` to select, and `Esc` to go back. Appearance, keys, and sidebar visibility affect only the local [`tui.json`](configuration.md#tuijson) or browser. In the terminal, [shared settings](configuration.md#where-and-when-settings-apply) and `/reload` target the **current chat host**. Check the hostname before saving.

## Key bindings

| Terminal action | Default keys |
| --- | --- |
| Send / new line | `Enter` / `Ctrl+J` or `Shift+Enter` |
| Complete / recall sent input / local editor | `Tab` / `↑` in an empty editor / `Ctrl+G` |
| Paste / copy selection again | `Ctrl+V` / `Ctrl+C` or `Ctrl+X` |
| Clear / quit | With no selection, `Ctrl+C` clears. Press twice in an empty editor to quit, or use `Ctrl+D` in the editor |
| Stop / check pending receipts | `Esc` (closes overlays and completions first) / `Alt+R` |
| New draft / find sessions / rename | `Ctrl+N` / `Ctrl+R` / `F2` |
| Switch sessions | `Ctrl+↑`, `Ctrl+↓`, or `Ctrl+1` to `Ctrl+9`, skipping collapsed groups |
| Model picker / next / previous | `Ctrl+L` / `Ctrl+P` / `Ctrl+Shift+P` |
| Cycle thinking level / toggle thinking display | `Shift+Tab` / `Alt+H` |
| Settings / sidebar / all tool cards | `Ctrl+S` / `Alt+S` / `Ctrl+O` |
| Page / start / follow latest | `PgUp`, `PgDn` / `Ctrl+Home` / `Ctrl+End` |
| Delete in sidebar (confirmation required) | `Delete`, `Ctrl+D`, or `Ctrl+Backspace` |

On Windows/WSL, paste and previous model may use `Alt+V` and `Alt+P`. Image paste needs `wl-paste` or `xclip`, otherwise the terminal tries OSC 52 text paste. For copy issues over SSH or tmux, check clipboard permissions and `set -g set-clipboard on`.
