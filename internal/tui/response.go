package tui

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func (m *Model) succeeded(r request, t *tab, res json.RawMessage) (tea.Cmd, error) {
	switch r.method {
	case proto.MethodOperationsGet, proto.MethodSessionSubmit:
		return m.operationReply(r, t, res)
	case proto.MethodSessionAbort:
		return receiveJSON(res, func(result proto.SessionAbortResult) tea.Cmd {
			if t == nil || t.epoch != r.epoch {
				return nil
			}
			draft := render.Clean(result.Draft)
			if strings.TrimSpace(draft) == "" {
				return nil
			}
			if current := t.editor.Value(); current != "" {
				draft += "\n\n" + current
			}
			t.setDraft(draft)
			return m.notifyDraft(t, levelInfo, m.tr("Unprocessed input restored to editor", "未处理的文字已放回输入框"))
		})
	case proto.MethodSessionsLive:
		return receiveJSON(res, m.liveReady)
	case proto.MethodSessionsList:
		return receiveJSON(res, func(l proto.SessionsListResult) tea.Cmd {
			if r.titleTabs != nil {
				m.acceptTabTitles(r, l)
				return nil
			}
			if r.action == actResume {
				return m.resumeReady(r, l)
			}
			return m.recentReady(r, l)
		})
	case proto.MethodSessionFork:
		return receiveJSON(res, func(v proto.SessionForked) tea.Cmd { return m.forkReady(r, v) })
	case proto.MethodSessionHandoff:
		return receiveJSON(res, func(v proto.SessionHandoffResult) tea.Cmd { return m.handoffReady(r, v) })
	case proto.MethodSessionToolView:
		return receiveJSON(res, func(v proto.ToolViewResult) tea.Cmd { return m.namedReady(r, v) })
	case proto.MethodSessionsDirs:
		return updateJSON(res, func(v proto.DirsResult) { m.dirs = v.Dirs }) // the project count without projects support
	case proto.MethodFSDirs:
		return updateJSON(res, func(v proto.FSDirsResult) { m.formDirsReady(r, v) })
	case proto.MethodFSGit:
		return updateJSON(res, func(v proto.FSGitResult) {
			if r.action == actHeaderGit {
				m.worktreeReady(r, v.Git)
			} else {
				m.gitReady(r, v)
			}
		})
	case proto.MethodFSFiles:
		return updateJSON(res, func(v proto.FSFilesResult) { m.filesReady(r, v) })
	case proto.MethodProjectsList, proto.MethodProjectsAdd, proto.MethodProjectsUse,
		proto.MethodProjectsRename, proto.MethodProjectsPin, proto.MethodProjectsDelete:
		return receiveJSON(res, func(v proto.ProjectsResult) tea.Cmd { return m.projectsResponse(r, v) })
	case proto.MethodDaemonReload:
		return receiveJSON(res, m.reloaded)
	case proto.MethodModelsPreview:
		return receiveJSON(res, func(v proto.ModelsPreviewResult) tea.Cmd { return m.previewReady(r, v) })
	case proto.MethodSessionNew:
		return receiveJSON(res, func(v proto.SessionOpened) tea.Cmd { return m.created(r, t, v.Session) })
	case proto.MethodSessionOpen:
		return m.openReply(r, t, res)
	case proto.MethodSessionHistory, proto.MethodSessionItemChunk:
		return m.historyReply(r, t, res), nil
	case proto.MethodSessionSubscribe:
		return m.subscriptionReply(r, t, res)
	case proto.MethodSessionModels:
		return receiveJSON(res, func(v proto.ModelsResult) tea.Cmd {
			return m.footerModelsReady(r, t, v)
		})
	case proto.MethodSessionCommands:
		return receiveJSON(res, func(v proto.CommandsResult) tea.Cmd {
			if t != nil {
				t.commands, t.commandsLoaded = v.Commands, true
				m.refreshSlash(t)
				if r.wake != nil {
					return m.resumeCommand(t, r.wake)
				}
			}
			return nil
		})
	case proto.MethodSessionsRename:
		m.notice(m.tr("Renamed", "已重命名"))
		return m.refreshRenamedCard(r.logicalID), nil
	case proto.MethodSessionsHide:
		m.dropSummary(r.logicalID)
		if m.hidden == nil {
			m.hidden = map[string]bool{}
		}
		if !slices.ContainsFunc(m.running, func(s proto.SessionInfo) bool { return s.LogicalID == r.logicalID && s.Hidden }) {
			m.hidden[r.logicalID] = true
		}
		var close tea.Cmd
		if t != nil && t.logicalID == r.logicalID {
			close = m.requestRemoval(t)
		}
		m.notice(m.tr("Archived · native history retained", "已归档，原生历史保留"))
		m.historyVersion++
		return tea.Batch(close, m.history(), m.refreshResume()), nil
	case proto.MethodSessionsRestore:
		delete(m.hidden, r.logicalID)
		for i, row := range m.running {
			if row.LogicalID == r.logicalID {
				m.running[i].Hidden = false
			}
		}
		m.historyVersion++
		if r.action == actArchivedEdit {
			m.notice(m.tr("Session restored", "已恢复会话"))
			return tea.Batch(m.history(), m.refreshResume()), nil
		}
		return tea.Batch(m.history(), m.openRecent(recentTarget{logicalID: r.logicalID, cwd: r.cwd})), nil
	case proto.MethodSessionsDelete:
		m.dropSummary(r.logicalID)
		result, err := decode[proto.SessionsDeleteResult](res)
		parentFailed := r.cwd != "" && (err != nil || !result.WorktreeRemoved)
		switch {
		case parentFailed && result.SubagentWorktreesIncomplete:
			m.warn(m.tr("Session deleted, parent worktree not removed. Some subagent worktrees may remain.", "会话已删除，父会话工作树未移除，子会话工作树可能未全部移除。"))
		case result.SubagentWorktreesIncomplete:
			m.warn(m.tr("Session deleted. Check subagent worktrees: cleanup may be incomplete.", "会话已删除。子会话工作树可能未全部移除，请检查。"))
		case parentFailed:
			m.warn(m.tr("Session deleted, worktree not removed", "会话已删除，工作树未移除"))
		case r.deletion != nil && r.deletion.branches > result.BranchesRemoved:
			m.warn(m.tr("Session deleted; not all local branches were removed", "会话已删除，部分本地分支未移除"))
		default:
			m.notice(m.tr("Session deleted", "已删除会话"))
		}
		var cmds []tea.Cmd
		if r.logicalID != "" && r.deletion != nil && r.deletion.confirmedSubagents() {
			// Cold tabs may have no handle to receive session.closed.
			for _, tab := range slices.Clone(m.tabs) {
				if tab.logicalID == r.logicalID || tab.parentID() == r.logicalID {
					cmds = append(cmds, m.closedByDaemon(tab))
				}
			}
		}
		if r.action == actArchivedEdit {
			delete(m.hidden, r.logicalID)
			m.historyVersion++
			cmds = append(cmds, m.history(), m.refreshResume())
		}
		return tea.Batch(cmds...), nil
	case proto.MethodSessionCompact:
		m.notice(m.tr("Context compacted", "上下文已压缩"))
	}
	return nil, nil
}

func (m *Model) operationReply(r request, t *tab, res json.RawMessage) (tea.Cmd, error) {
	v, e := decode[proto.OperationStatus](res)
	if e != nil {
		return nil, e
	}
	if t == nil || r.op == "" || v.OperationID != r.op || !t.matchesOperation(v) {
		return nil, nil
	}
	v = t.orderedStatus(v)
	// A first uncertainty notice takes precedence over the raw lookup result.
	before := m.toast
	if cmd := m.operationUpdate(t, v); cmd != nil {
		return cmd, nil
	}
	if r.method == proto.MethodOperationsGet && r.action == actInspectReceipt && !v.NotDelivered && m.toast == before {
		m.notice(line(v.State) + " · " + line(v.Reason) + " · " + line(v.OperationID))
	}
	return nil, nil
}

func (m *Model) openReply(r request, t *tab, res json.RawMessage) (tea.Cmd, error) {
	v, e := decode[proto.SessionOpened](res)
	if e != nil {
		return nil, e
	}
	if t == nil || t.session != "" || t.logicalID != r.logicalID ||
		(r.logicalID != "" && v.Session.LogicalID != r.logicalID) ||
		(r.logicalID == "" && !sameFile(t.file, r.file)) {
		return nil, nil // closed or rebound meanwhile
	}
	if other := m.byHandle(v.Session.Session); other != nil {
		// Another tab already shows it: keep one tab per session.
		focused := m.cur == t
		cmd := m.requestRemoval(t)
		if focused && m.byID(t.id) == nil {
			cmd = tea.Batch(cmd, m.activate(other))
		}
		return cmd, nil
	}
	t.session, t.logicalID = v.Session.Session, v.Session.LogicalID
	m.absorbSummary(t)
	t.cwd = cmp.Or(v.Session.Cwd, t.cwd)
	return m.subscribe(t), nil
}

func (m *Model) subscriptionReply(r request, t *tab, res json.RawMessage) (tea.Cmd, error) {
	if t == nil {
		return nil, nil
	}
	s, e := decode[proto.Snapshot](res)
	if e != nil {
		return nil, e
	}
	if s.Meta.Session != r.session {
		return nil, errors.New("snapshot handle mismatch")
	}
	if liveModelChanged(&t.snapshot.Meta, &s.Meta) {
		t.footer.invalidateModels()
	}
	defer m.restoreSideFocus()()
	t.snapshot, t.ready, t.dirty = s, true, true
	cmd := tea.Batch(m.snapshotChanged(t, true), m.sessionPreview(t))
	if r.action == actCreate && r.input != nil && r.input == t.setupInput() && t.sending && t.sendingOp == "" {
		// The click froze the input and route. Only recheck session authority.
		owner := t.routeOwner()
		if r.logicalID == "" || s.Meta.LogicalID != r.logicalID || !t.writableOwner() ||
			s.Meta.Availability != "" && s.Meta.Availability != "available" ||
			owner == "" || owner == "mixed" || owner != r.input.settings.backend {
			t.restoreInput(r.draft, r.input.images, r.input.handoff)
			t.sending, t.echoes = false, nil
			m.notifyDraft(t, levelWarning, m.tr("Session or permissions changed · draft kept", "会话或权限已变化 · 草稿已保留"))
			return cmd, nil
		}
		send := m.submitStep(t, r.input)
		return tea.Batch(cmd, m.call(send.r, send.p)), nil
	}
	return cmd, nil
}

// stopSession stops a session's backend for every client (session.close). Only
// used to release a session created for a tab closed meanwhile.
func (m *Model) stopSession(id string, force bool) tea.Cmd {
	if id == "" {
		return nil
	}
	p := proto.SessionCloseParams{Session: id, Force: force}
	if t := m.byHandle(id); force && t != nil {
		p.BindingEpoch = t.stopEpoch()
	}
	return m.call(request{method: proto.MethodSessionClose, session: id}, p)
}

// failed handles a daemon error response.
func (m *Model) failed(r request, t *tab, e *proto.Error) tea.Cmd {
	if (r.method == proto.MethodSessionAbort || r.method == proto.MethodSessionClose) && e.Code == proto.CodeUnavailable && (e.Reason == "stale_binding" || e.Reason == "stale_operation") {
		return m.warn(m.tr("Run changed; nothing was stopped", "运行已变化，未停止任何内容"))
	}
	if t != nil && r.method == proto.MethodSessionNew {
		m.releaseCreation(t)
	}
	lost := t != nil && e.Code == proto.CodeNotFound && r.session != "" && t.session == r.session
	switch {
	case r.method == proto.MethodSessionHistory || r.method == proto.MethodSessionItemChunk:
		if m.historyOwner(r, t) {
			t.deferred.cancelRead()
			if e.Code == proto.CodeConflict && t.deferred.attempts < maxDeferredAttempts {
				t.deferred.due = time.Now().Add(deferredQuiet)
			} else {
				t.failHistoryTarget()
			}
		}
	case r.method == proto.MethodOperationsGet:
		// A lookup miss is not proof of non-delivery. Retain the body
		// for a later receipt without disturbing the current editor.
		if t != nil && r.op != t.sendingOp {
			if state := t.operations[r.op].State; state == "" || state == "submitting" {
				t.holdReceipt(r.op)
			}
		}
		if r.action == actInspectReceipt && e.Code != proto.CodeNotFound {
			m.warn(m.tr("Receipt unavailable · ", "回执不可用 · ") + line(r.op) + ": " + line(e.Message))
		}
	case r.method == proto.MethodSessionToolView:
		return m.namedReady(r, proto.ToolViewResult{})
	case r.method == proto.MethodSessionFork:
		// A refused fork leaves the source tab alone, whatever the code.
		m.forkFailed(r, e)
	case r.method == proto.MethodSessionHandoff:
		// A refused handoff leaves the source tab alone, whatever the code.
		m.handoffFailed(r, e)
	case r.method == proto.MethodSessionSubmit || r.method == proto.MethodSessionNew ||
		(t != nil && r.action == actCreate && r.method == proto.MethodSessionSubscribe):
		return m.sendFailed(r, t, e, lost)
	case r.method == proto.MethodSessionDialog:
		if e.Code != proto.CodeNotFound { // otherwise answered elsewhere or expired
			delete(m.answered, dialogKey(r.session, r.file))
			m.fail(m.tr("Reply failed: ", "应答失败：") + e.Message)
		}
		m.syncDialogs()
	case r.method == proto.MethodSessionUnsubscribe, r.method == proto.MethodSessionClose:
		// Best-effort release.
	case r.method == proto.MethodSessionSubscribe && e.Code == proto.CodeNotFound:
		if t != nil {
			return m.lost(t) // a reclaimed cold handle or a restarted daemon
		}
	case r.method == proto.MethodSessionOpen:
		if t != nil && r.logicalID != "" {
			m.warn(m.tr("Session unavailable · tab and draft retained", "会话不可用 · 已保留标签和草稿"))
			return nil
		}
		return m.fail(m.tr("Opening the session failed ("+e.Code+"): ", "打开会话失败（"+e.Code+"）：") + e.Message)
	case r.action == actArchivedEdit && r.method == proto.MethodSessionsRestore:
		m.warn(m.tr("Restore failed: ", "恢复失败：") + line(e.Message))
		return tea.Batch(m.refreshLater(), m.refreshResume())
	case r.method == proto.MethodSessionsDelete && (r.action == actArchivedEdit || e.Reason == "subagents_changed" ||
		r.deletion != nil && (r.deletion.deleteAll != "" || r.deletion.confirmedSubagents()) && (e.Code == proto.CodeUnavailable || e.Code == proto.CodeBackend)):
		return m.permanentDeleteFailed(r, e)
	case r.method == proto.MethodSessionsDelete && e.Code == proto.CodeUnavailable && e.Reason == "hide_only":
		return m.warn(m.tr("This session can only be archived", "该会话只能归档"))
	case r.method == proto.MethodSessionsDelete && e.Reason == "logical_session_required":
		if r.logicalID == "" {
			m.warn(m.tr("Refreshing the list; select the session again", "正在刷新列表，请重新选择会话"))
			return m.history()
		}
		return m.confirmArchive(r.logicalID, r.tab, m.tr("This session cannot be permanently deleted. Archive it and keep its native history?", "无法永久删除此会话，仅归档并保留原生历史？"))
	case r.method == proto.MethodSessionsDelete && e.Code == proto.CodeBusy:
		return m.warn(m.tr("Session busy. Wait for it to finish or stop it separately, then retry deletion.", "会话忙碌。请等待任务完成或单独停止会话，再重试删除。"))
	case r.method == proto.MethodSessionCompact && e.Code == proto.CodeBusy:
		return m.warn(m.tr("Session busy · wait for the current operation to finish before compacting", "会话正忙 · 请等待当前操作完成后再压缩"))
	case r.method == proto.MethodFSGit:
		if r.action == actHeaderGit {
			m.worktreeReady(r, nil)
		} else if r.version == m.git.version {
			m.git.status = nil
		}
	case r.action == actFooter:
		m.finishFooter(r, t, e)
		if lost {
			return m.lost(t)
		}
	case r.method == proto.MethodModelsPreview:
		if r.action == actHandoff {
			m.warn(m.tr("Could not load available backends for handoff", "无法加载可用的目标后端列表"))
			return nil
		}
		if r.action == "" && r.step == 0 {
			r.step++ // Retry only the background directory read, never the send.
			return m.call(r, proto.ModelsPreviewParams{Cwd: r.cwd})
		}
	case r.method == proto.MethodDaemonReload:
		return m.reloadFailed(e)
	case r.method == proto.MethodProjectsList && r.action == "":
		return m.projectsListFailed()
	case strings.HasPrefix(r.method, "projects."):
		return m.projectsFailed(r, e)
	case r.method == proto.MethodFSDirs && r.action == actProjectPath:
		// Path completion is best effort.
	case r.method == proto.MethodSessionCommands, r.method == proto.MethodFSFiles:
		if t != nil && r.method == proto.MethodFSFiles && t.comp.version == r.version {
			t.comp.waiting = false
		}
	case r.action == actResume:
		if p := m.findPopup("resume"); p != nil && p.version == r.version {
			p.resumeBusy = false
			if r.cursor != "" && e.Reason == "list_changed" && !p.resumeRestart {
				p.resumeRestart = true
				return m.refreshResume()
			}
			if len(p.options) == 1 && p.options[0].disabled {
				p.options[0].label = m.tr("Could not load sessions", "无法加载会话")
			}
			m.warn(m.tr("Could not load sessions: ", "无法加载会话：") + line(e.Message))
		}
	case r.action == "" && r.method == proto.MethodSessionsList:
		if r.titleTabs == nil && m.currentRecent(nil, r) {
			return m.recentFailed(nil, r, e)
		}
	case r.action == "" && r.method == proto.MethodSessionsDirs:
		// Background reads are best effort.
	default:
		if lost {
			return m.lost(t)
		}
		if e.Code == proto.CodeReadOnly {
			return m.warn(m.tr("Read-only: ", "只读：") + e.Message)
		}
		return m.fail(m.tr(fmt.Sprintf("%s failed (%s): %s", r.method, e.Code, e.Message), fmt.Sprintf("%s 失败（%s）：%s", r.method, e.Code, e.Message)))
	}
	return nil
}

// A refusal may race an unknown event or arrive after the editor has
// moved on. Consume only this operation's still-restorable input.
func (t *tab) takeRejectedInput(op string) (echo, bool) {
	body, ok := t.unsent[op]
	if !ok {
		body, ok = t.uncertain[op]
	}
	if ok {
		delete(t.unsent, op)
		delete(t.uncertain, op)
		delete(t.operations, op)
		delete(t.awaitingOutcome, op)
	}
	return body, ok
}

func (m *Model) staleSubmitFailed(t *tab, op string, e *proto.Error) {
	if !e.NotDelivered {
		m.holdOperation(t, op)
	} else if body, ok := t.takeRejectedInput(op); ok {
		t.restoreInput(body.draft, body.images, body.handoff)
		m.warn(m.unsentWarning(t, cmp.Or(e.Reason, e.Message, e.Code)))
	}
	t.removeEcho(op)
}

func (m *Model) sendFailed(r request, t *tab, e *proto.Error, lost bool) tea.Cmd {
	// A setup failure precedes submit. Once submitted, consult its receipt.
	// An error on the input request itself need not be a refusal.
	if r.method == proto.MethodSessionSubmit && !e.NotDelivered {
		if t != nil {
			m.holdOperation(t, r.op)
			t.removeEcho(r.op)
		}
		return nil
	}
	if t != nil {
		draft, images, handoff := r.draft, []view.Image(nil), false
		if r.input != nil {
			images, handoff = r.input.images, r.input.handoff
		}
		if r.method == proto.MethodSessionSubmit {
			// An earlier receipt may already have consumed this body.
			held, ok := t.takeRejectedInput(r.op)
			if !ok {
				t.sending = false
				return nil
			}
			draft, images, handoff = held.draft, held.images, held.handoff
		} else if input := t.setupInput(); input != nil {
			draft, images, handoff = input.draft, input.images, input.handoff
		}
		t.removeEcho(r.op)
		t.sending = false
		t.restoreInput(draft, images, handoff)
	}
	notify := m.notify
	if t != nil && r.method != proto.MethodSessionSubmit {
		notify = func(level, text string) tea.Cmd { return m.notifyDraft(t, level, text) }
	}
	en, zh := "Send", "发送"
	if r.method == proto.MethodSessionNew {
		en, zh = "Creating the session", "新建会话"
	}
	if r.method == proto.MethodSessionSubmit || e.Reason == "unsupported_images" || e.Reason == "unsupported_thinking" {
		cmd := notify(levelWarning, m.unsentWarning(t, cmp.Or(e.Reason, e.Message, e.Code)))
		if lost {
			return m.lost(t)
		}
		return cmd
	}
	if e.Reason == "reconciliation_required" {
		return notify(levelWarning, m.tr("Native history tail needs verification · input kept, not resent", "原生历史尾部尚待核验 · 输入已保留，未重发"))
	}
	if e.Code == proto.CodeUnknown && !e.NotDelivered {
		notify(levelError, m.tr(en+" result unknown; not retried. Draft restored · ", zh+"结果未知，未自动重发；草稿已恢复 · ")+line(e.Message))
	} else {
		notify(levelError, m.tr(en+" failed ("+line(e.Code)+"): "+line(e.Message)+" · draft restored", zh+"失败（"+line(e.Code)+"）："+line(e.Message)+" · 草稿已恢复"))
	}
	if lost {
		return m.lost(t)
	}
	return nil
}

func (m *Model) permanentDeleteFailed(r request, e *proto.Error) tea.Cmd {
	if r.deletion != nil && r.deletion.confirmedSubagents() && (e.Reason == "hide_only" || e.Reason == "delete_referenced" || e.Reason == "logical_session_required") {
		m.warn(m.tr("One of these sessions cannot be permanently deleted.", "其中有会话无法永久删除。"))
		return tea.Batch(m.refreshLater(), m.refreshResume())
	}
	if r.action == actArchivedEdit && (e.Reason == "hide_only" || e.Reason == "delete_referenced" || e.Reason == "logical_session_required") {
		m.warn(m.tr("This session cannot be permanently deleted", "该会话无法永久删除"))
		return m.refreshResume()
	}
	switch e.Reason {
	case "delete_referenced":
		return m.confirmArchive(r.logicalID, r.tab, m.tr("A fork or attached thread still references this session. Archive it and keep its native history?", "仍有分支或附属线程引用此会话，无法删除。仅归档会话并保留原生历史？"))
	case "hide_only":
		return m.confirmArchive(r.logicalID, r.tab, m.tr("This backend cannot delete threads. Archive the session and keep its native history?", "此后端不支持删除线程。仅归档会话并保留原生历史？"))
	case "subagents_changed":
		m.warn(m.tr("The subagents changed. Review the sessions before deleting again.", "子会话已变化，请重新查看后再确认删除。"))
	case "delete_changed":
		m.warn(m.tr("Session changed. Review it before deleting again.", "会话已变化，请重新查看后再确认删除。"))
	case "delete_partial":
		m.fail(m.tr("Only part of the history was deleted. Review the remaining sessions.", "仅删除了部分历史，请检查剩余会话。"))
	case "delete_unknown":
		m.fail(m.tr(
			"Deletion outcome unknown. Check native history before retrying. If writes to this session remain blocked, you may need to restart mogud after active tasks finish.",
			"删除结果未知，先检查原生历史，勿直接重试。若本会话仍无法写入，可能需在任务结束后重启 mogud。",
		))
	default:
		m.fail(m.tr("Delete failed: ", "删除失败：") + line(e.Message))
	}
	return tea.Batch(m.refreshLater(), m.refreshResume())
}
