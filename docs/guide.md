# Mogu user guide

[Home](../README.en.md) · [Configuration](configuration.md) · [Web and mobile](../web/README.md#use) · [简体中文](guide.zh-CN.md)

New to Mogu? [Start the service](../README.en.md#build-and-run) first. The examples below use the terminal client (TUI). Most slash commands also work on the Web. Type `/help` to see the commands and keys available now.

| What do you want to do? | How |
| --- | --- |
| Start a task | `/new` → choose a directory with `/project` → choose a model with `/model` → [send](#sending-messages) |
| Pick up where you left off | Search [history](#sidebar) with `/resume` instead of starting a new session |
| Leave a task running | `/quit` the terminal client or close the page. Leave the service running |
| Stop a task | `/abort` stops the current run. Switching sessions doesn't stop it |
| Try another approach or split the work | [Choose between models, forks, handoffs, worktrees, and subagents](#ways-to-continue-a-task) |
| Adjust the interface, keys, or tools | [Settings](#client-settings) · [Shortcuts](#key-bindings) · [Command list](#slash-commands) |

<a id="first-run-recap"></a>

## Starting and connecting

Start `mogud` on the machine running your coding tools, then choose one of the following ways to open the terminal client. The client never starts the service for you. These commands assume the binaries are on your `PATH`. For a source build, run them from the repository root with a `bin/` prefix.

```sh
mogu                         # Open the terminal interface
mogu --cwd /home/me/project  # Choose a directory on the service host
mogu -c                      # Continue the most recent session in this directory
```

**Check which host owns the current chat before sending.** The first connection defaults to the local host. Later runs may reconnect to the last host. Use the top-left menu to switch workspaces or [pair a new device](configuration.md#pairing-and-remote-access). A chat opened from a followed host can belong to a different host than the workspace at the top left.

- **A project is a working directory.** You can chat without adding a project. Use `/project` to save frequently used directories. Other clients see these projects but choose their own working project. Click `+` beside a project to open a draft there.
- **A new session starts as a draft.** Each client keeps one New Session draft per host. `Ctrl+N` or `/new` returns to it. Switching projects keeps the input and resets the target to the new project's main worktree. **Refreshing or quitting discards this temporary draft.** The first send creates the session.
- **Use multiple clients, but only one service for a session.** Don't write to the same session concurrently from another `mogud` or a standalone `pi`, `codex`, or `agy`.

## Sidebar

Press `Ctrl+R` or use `/resume` to find a session. Search by title, words in the first message, directory, or ID. `Tab` cycles through Current project, All projects, Archived, and individual backends without clearing the query. **If it's missing from the current project, try All projects**, then check the host and archive.

| In the sidebar | What it means |
| --- | --- |
| In progress, idle | The default grouping is by status. `●` means a reply is needed, a spinner means running, and `✓` means finished but unread. The symbol on the left identifies the backend, not necessarily the model provider. |
| Projects | Click the grouping control or press `g` on the focused heading. Expand a project for its history. Linked worktrees appear under their project. Without a recorded association, only exact directory matches count; others appear under No project. |
| Load more | Each group previews 5 idle sessions. Current, running, pending, and unread sessions can also appear. Opening history doesn't move it to the top; the last confirmed user send determines the order. |
| Other hosts | [Follow hosts on startup](configuration.md#follow-on-startup). In the terminal, opening a followed host's session doesn't switch the workspace for new drafts. |

Press `Alt+S` to toggle the sidebar, or click `◫` in a narrow window. Drag the divider to resize it for this run. Hover over a project name to see the working directory. Use `F2` or `/name title` to set an alias without modifying native history or calling a model to generate a title.

<details>
<summary>Keyboard navigation, search, and history loading</summary>

- `Tab` doesn't focus the sidebar by default. You can [bind a key](configuration.md#tuijson) to `mogu.sidebar.focus`. Press `n` on the Projects heading to add a directory. On a project row, `n` opens a draft; `→` or `m` lets you pin, rename, or remove the project. On the paging row, `→` loads more and `←` collapses the list.
- `Ctrl+R` starts with the current project from the editor or all projects from the sidebar. Results load 20 at a time; search covers all pages. Current project in `/resume` matches the recorded project or working directory. `mogu --continue` requires the exact working directory.
- Scroll up to load older messages. Very large items load as you approach them. If loading fails, reopen the session in the terminal or click Retry on the Web.

</details>

## Sending messages

In the terminal, press `Enter` to send and `Ctrl+J` or `Shift+Enter` for a new line. On the Web, click Send or [configure Enter](../web/README.md#differences-from-the-terminal-client). You can add instructions during a run, but not change the model, thinking level, or speed on that input. Backends that don't support this reject the message rather than queueing it. Antigravity CLI starts another request in the session, not necessarily in the same turn.

**Don't resend after a disconnect or timeout without checking.** A restored draft doesn't mean the previous send failed.

| Status | What to do |
| --- | --- |
| Sending… | Wait for the backend. When the label clears on acceptance, the task isn't necessarily finished. |
| Definitely not delivered | Check the reason. The client restores text, images, and the handoff draft. Correct the issue before sending again. |
| Delivery unknown | In the terminal, `Alt+R` checks pending receipts for the current session only. No match doesn't prove non-delivery. Reopen the original session and check history. The client restores the input but doesn't resend it. |
| Accepted, outcome unknown | Input isn't restored. [Check the original operation and native history](configuration.md#recovery) first. |

Restoring input **overwrites new text in that editor** without prompting. Duplicate receipts don't overwrite later edits again. If session creation fails or disconnects, look for the draft in the original project and worktree. On the Web, also check Unsent drafts.

### Files and images

- Type `@` to find project files **on the service host**. Press `Tab` to accept a completion. Pasting a local file path doesn't upload it to the remote machine.
- Press `Ctrl+V` in the terminal to paste an image or text. Removing an `[imageN]` marker removes the image. Keep messages including images below 16 MiB. [Web attachment limits](../web/README.md#sessions-and-controls) differ.
- Clicking a path in a reply opens it in an editor **on the client machine** by default in the terminal, or copies the path if the file is missing. The Web can [preview remote images and static HTML](../web/README.md#preview-files-in-assistant-replies).
- Drag to copy, or hold `Shift` for the terminal's native selection. Long code blocks initially show only 18 lines. Copy still copies the full code.

### Tool results and views

Click a group heading to expand it. `Ctrl+O` toggles all tool cards. A group shows the last 4 calls plus running, failed, or manually expanded calls. Click the earlier calls row for the rest. Use View ↗ for raw details and `Esc` to return.

- On Codex file-change cards, only completed calls indicate an applied patch. A failed or rejected call can still show a proposed patch. If live output is truncated, check the [full history](protocol.md#native-codex-file-changes-and-unknown-items) when the turn ends.
- Summaries labeled `@host` or a plugin name are [tool views](tool-views.md). Opening one doesn't rerun the tool. In the terminal use `F7` to select a link, then `Enter` to open it.

### Questionnaires and dialogs

**When several devices see a request, the first submitted response wins.** In the terminal, press `Tab` to defer, then click the question card or press `Enter` in an empty editor to resume. Switching sessions keeps your answers.

- A single answer is submitted immediately. For several questions, use `←`/`→` to switch questions, `Space` to select options, and `Enter` to save an answer. Review the summary and explicitly confirm to submit all answers. Cancelling discards the batch. Mogu questionnaires allow free text; native forms may restrict the options.
- **Tool approval isn't an answer.** Codex may first request one-time approval for `ask_question`. You still need to answer it. Trust rules don't answer questions.
- Choose a one-time approval to allow just this request. Trust this session also automatically approves supported pending and future requests for that session across all clients until `mogud` restarts. See [Approvals and trust](configuration.md#approvals-and-trust).

## Ways to continue a task

Pi, Codex, and Antigravity CLI are **backends**. The same tool can have multiple **instances** using different storage directories. A new draft can use any available instance. Once sent, the session can only use models from its original instance.

| Goal | Choose | Result |
| --- | --- | --- |
| Change model or thinking level next turn | [`/model`](#model-picker) | Same session; running requests don't change |
| Try another approach from an earlier turn | [`/fork`](#fork-from-a-turn) | New session on the same instance; the original stays intact |
| Move from Pi to Codex or to another instance of the same tool | [`/handoff`](#hand-off-to-another-backend) | Editable handoff draft; a separate session starts only when you send |
| Work in a separate checkout | [`/worktree`](#worktrees-for-new-sessions) | Independent Git working directory for a new draft; no chat history copied |
| Delegate part of the work | [Subagents](#subagents) | A separate session runs the task and reports back |

### Model picker

Press `Ctrl+L`, click the model name, or use `/model`. `Tab` switches backend groups, `↑`/`↓` selects a model, and `Enter` applies and closes. `Space` applies without closing. `Esc` doesn't undo applied changes.

<details>
<summary>Default model, thinking level, and Codex speed</summary>

The terminal and Web remember the last manually selected model separately for each host. If it's unavailable, a new draft preselects the first available model without overwriting the preference. Handoffs choose only within the target instance. Opening history never silently switches instances.

On supported models, use `←`/`→` on the `Thinking` and `Fastmode` rows. Choices are stored by instance, provider, and model. Without a usable preference, thinking tries `high`, `medium`, then `xhigh`, otherwise stays unspecified. Codex `normal` sets standard speed explicitly. `auto` clears the override and uses the thread setting. Speed affects new turns only.

After changing native configuration, reopen `/model` to refresh. Still missing a model? See [Troubleshooting](configuration.md#troubleshooting).

</details>

### Fork from a turn

Run `/fork` in a saved session, or hover over one of your messages and choose to fork. **Selecting a turn creates the fork immediately, without a second confirmation.** It opens with an empty editor. The original task, draft, and reading position stay intact. If disconnected, check history before doing anything else. Don't create duplicates.

When Pi is idle, forking from the last message copies the current branch. Earlier turns need a complete reply and tool results. Codex forks at the end of a completed turn, including inputs added during that turn. Antigravity CLI doesn't support forks. [Fork rules](protocol.md#7-fork-from-a-turn)

### Hand off to another backend

1. Run `/handoff` in the original session and choose a target instance. If New Session already has a draft, cancel or confirm replacement.
2. Review the Markdown summary. By default it copies up to 32 KiB, prioritizing the original task, constraints, and recent conversation. It excludes images, reasoning, tool calls, and results.
3. **Look for remaining secrets, private code, or personal details.** Automatic redaction can miss sensitive data. Send manually only after checking that the target can receive the content.

A handoff doesn't rewrite the original or start the target task before you send. Both histories are independent. [Adjust the size limit](configuration.md#mogudjson) · [Redaction rules](protocol.md#handoff-disclosure)

### Worktrees for new sessions

Want two tasks on different branches without switching the branch in your current directory? Start a new draft at the root of a Git worktree. Run `/worktree` or click the main workspace below the project. Select an existing worktree or type a new name and confirm creation.

- Mogu creates a branch of the same name from the current `HEAD`. The default location is `~/.config/mogu/worktrees/<name>`. **Uncommitted changes aren't copied** and nothing is merged automatically.
- **Creation is immediate. The directory remains even if you never send.** Check the worktree list after a disconnect. Switching worktrees keeps the input, so verify the directory before sending.
- The header shows the branch and staged and unstaged text changes. Counts exclude untracked files, binaries, and submodules, and disappear for conflicts or incomplete statistics.

### Subagents

Delegate independent tasks such as review or testing to another assistant. Add a profile such as `review` in [Settings → Subagents](configuration.md#subagent-profiles). In a new Pi or Codex session, ask: “Use the review subagent to review my changes. Report issues only.”

- **Check progress:** Click the summary button in the header or use `/summary` to see subtasks. Idle doesn't mean successful. In the terminal, select with `Alt+↑`/`Alt+↓`, open with `Alt+Enter`, and return to the parent with `Alt+↑`. Click the summary button again to close it.
- **Answer requests:** Normally only parents appear in the sidebar. When one needs an answer, press `→` on its row in the terminal or use the subtask reply control on the Web. Archived tasks can still need a reply; use the pending subtask entry.
- **Divide work:** Each child has its own model, context, and history. The working directory is shared by default. For parallel edits, ask for a separate worktree. Children can't detach or create another level of subagents.
- **Wait for results:** Children report completion or failure automatically. No polling is needed. The parent may reply several times. Late reports don't wake a stopped parent. After a service crash, notifications may be missed. Check the subtasks directly. [Dispatch and interruption rules](architecture.md#subagent-ownership)

## Archiving and deletion

**Just want a shorter list? Use `/archive`.** Archiving keeps history, children, and worktrees. In `/resume` → Archived, `Enter` restores and opens a session; `Ctrl+R` only restores it.

`/delete` **permanently removes native history**. Stop related tasks first, then check the confirmation carefully:

- Deleting a parent also removes its direct children (including archived ones), related native subthreads, and the exclusive child worktrees listed in the prompt. Ordinary forks aren't included.
- Delete worktree for the current session is unchecked by default. Removing a worktree loses **uncommitted changes and untracked files** but keeps the Git branch. Shared or unverified directories are skipped. A failed worktree removal doesn't restore a deleted session.
- Clear in the Web archive deletes all eligible archived sessions **across all projects**, including items outside the filter. It doesn't remove worktrees. It isn't limited to the search results.
- If deletion is uncertain, check native history before taking any action. Don't retry blindly. Antigravity CLI cleanup may also remove derived sessions. An unknown result blocks further writes and deletion. After tasks finish, restarting `mogud` lifts the block but neither repeats nor confirms deletion. [Backend deletion rules](protocol.md#renaming-deleting-and-hiding-sessions)

## Client settings

<a id="client-configuration-tuijson"></a>

Press `Ctrl+S` or use `/setting`. Switch groups with `←`/`→`, select with `Enter`, and go back with `Esc`. Themes preview live; `Esc` restores the previous one.

- **This client only:** Appearance, language, keys, host aliases, follow preferences, and plugin card visibility. The terminal uses [`tui.json`](configuration.md#tuijson); Web uses browser storage.
- **Everyone connected to the target service:** [Quota, plugins, subagent profiles, and backend tools](configuration.md#where-and-when-settings-apply). In the terminal, shared settings and `/reload` target the **current chat's host**. When using multiple hosts, check the hostname in the settings panel before saving.

## Key bindings

These are the terminal defaults. Use `/help` to see the active bindings or [customize the keys](configuration.md#tuijson).

| Action | Keys |
| --- | --- |
| Send / new line | `Enter` / `Ctrl+J` or `Shift+Enter` |
| Complete / recall a sent message | `Tab` / `↑` in an empty editor |
| Edit a draft on the client machine | `Ctrl+G` (uses `$EDITOR`, `$VISUAL`, or `vi`; keeps the draft on failure) |
| Paste / copy selection again | `Ctrl+V` / `Ctrl+C` or `Ctrl+X` with text selected |
| Clear input / quit | Without a selection, `Ctrl+C` clears; press twice in an empty editor to quit. `Ctrl+D` in the editor also quits |
| Close an overlay or completion / stop a run | `Esc` closes overlays and completions first |
| Pending receipts for the current session | `Alt+R`, read-only |
| New draft / find sessions / rename | `Ctrl+N` / `Ctrl+R` / `F2` |
| Switch in sidebar order | `Ctrl+↑` / `Ctrl+↓`, or `Ctrl+1` to `Ctrl+9`. Skips collapsed groups |
| Model picker / next / previous model | `Ctrl+L` / `Ctrl+P` / `Ctrl+Shift+P` |
| Cycle thinking level / toggle thinking display | `Shift+Tab` / `Alt+H` |
| Settings / sidebar / tool cards | `Ctrl+S` / `Alt+S` / `Ctrl+O` |
| Page / jump to start / follow latest | `PgUp`, `PgDn` / `Ctrl+Home` / `Ctrl+End` |
| Delete selected session in the sidebar | `Delete`, `Ctrl+D`, or `Ctrl+Backspace` with confirmation |

On Windows/WSL, paste and previous model may use `Alt+V` and `Alt+P`. Pasting images requires `wl-paste` on Wayland or `xclip` on X11. Otherwise the terminal tries OSC 52 text paste. For copy problems over SSH or tmux, check terminal clipboard permissions and `set -g set-clipboard on`.

## Slash commands

| Purpose | Terminal commands |
| --- | --- |
| Start and resume | `/new` draft · `/project` manage projects · `/worktree` select a worktree · `/resume` search history |
| Organize | `/name [name]` rename · `/archive` archive · `/delete` permanently delete |
| Models and delegation | `/model` choose model · `/fork` fork · `/handoff` hand off · `/summary` subtasks and plugin summaries |
| Control a run | `/abort` stop · `/compact [instructions]` compact context (requires a running but idle session process; Pi accepts instructions, Codex takes no arguments, Antigravity CLI doesn't support it) |
| Settings and help | `/setting [group]` settings · `/reload` [reload plugins and selected settings](configuration.md#where-and-when-settings-apply) · `/help` help · `/quit` exit the client |

Type `/` at the start of a line for completions. Built-ins take precedence over [plugin commands](plugins.md), then backend commands. Use `/<id>.<cmd>` or `/plugin:<id>.<cmd>` to target a plugin. An unknown command may be sent as an ordinary message to the backend.
