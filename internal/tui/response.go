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
	"github.com/yaocccc/mogu/internal/view"
)

func (m *Model) succeeded(r request, t *tab, res json.RawMessage, staleSubmit bool) (tea.Cmd, error) {
	switch r.method {
	case proto.MethodClientEnableFeatures:
		return receiveJSON(res, m.negotiated)
	case proto.MethodOperationsGet, proto.MethodOperationsAcknowledge, proto.MethodSessionSubmit:
		return m.operationReply(r, t, res, staleSubmit)
	case proto.MethodSessionSelectRoute:
		if t != nil && r.thinkingKey != "" {
			m.rememberThinking(r.thinkingKey, r.thinking)
		}
		if r.action == "bind-first" && t != nil && t.sending && r.input != nil {
			return receiveJSON(res, func(v proto.SelectionResult) tea.Cmd {
				return m.seq(m.submitStep(t, r.model, v.SelectionVersion, "next", r.input.Text, r.draft, r.input.Images))
			})
		}
		if t != nil && t.meta().SelectedRoute == "" {
			return m.subscribe(t), nil
		}
	case proto.MethodSessionsLive:
		return receiveJSON(res, m.liveReady)
	case proto.MethodSessionsList:
		// A missing total distinguishes older daemons from an empty search.
		l := proto.SessionsListResult{Total: -1}
		if err := json.Unmarshal(res, &l); err != nil {
			return nil, err
		}
		if r.activeCache != nil {
			m.updateSideChoices(func() { m.restoreActive(nil, r.activeCache, l) })
			return nil, nil
		}
		if r.titleTabs != nil {
			m.acceptTabTitles(r, l.Sessions)
			return nil, nil
		}
		if r.action == actResume {
			return m.resumeReady(r, l), nil
		}
		return m.recentReady(r, l), nil
	case proto.MethodSessionFork:
		return receiveJSON(res, func(v proto.SessionForked) tea.Cmd { return m.forkReady(r, v) })
	case proto.MethodSessionToolView:
		v, _ := decode[proto.ToolViewResult](res)
		return m.namedReady(r, v), nil
	case proto.MethodSessionWorkerTranscript:
		return updateJSON(res, func(v proto.WorkerTranscript) { m.childReady(r, v) })
	case proto.MethodSessionsDirs:
		return updateJSON(res, func(v proto.DirsResult) { m.dirs = v.Dirs }) // the project count without projects support
	case proto.MethodFSDirs:
		return updateJSON(res, func(v proto.FSDirsResult) { m.formDirsReady(r, v) })
	case proto.MethodFSGit:
		return updateJSON(res, func(v proto.FSGitResult) {
			if r.action == actDashGit {
				m.worktreeReady(r, v.Git)
			} else {
				m.gitReady(r, v)
			}
		})
	case proto.MethodDashboardSubscribe:
		return updateJSON(res, func(v view.Dashboard) {
			if r.version == m.dash.version {
				m.dashboardData(v)
			}
		})
	case proto.MethodFSFiles:
		return updateJSON(res, func(v proto.FSFilesResult) { m.filesReady(r, v) })
	case proto.MethodProjectsList, proto.MethodProjectsAdd, proto.MethodProjectsUse,
		proto.MethodProjectsRename, proto.MethodProjectsPin, proto.MethodProjectsDelete:
		return receiveJSON(res, func(v proto.ProjectsResult) tea.Cmd { return m.projectsResponse(r, v) })
	case proto.MethodDaemonReload:
		return receiveJSON(res, m.reloaded)
	case proto.MethodFastGet, proto.MethodFastSet:
		return updateJSON(res, m.fastReady)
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
	case proto.MethodSessionPrompt:
		if t != nil {
			t.echo = nil
			t.dirty = true
		}
	case proto.MethodSessionSetModel, proto.MethodSessionSetThinking:
		if t != nil && r.action == actApplyStaged {
			if r.method == proto.MethodSessionSetModel {
				t.staged.model = view.ModelInfo{}
			} else {
				t.staged.thinking = ""
			}
			// Only user items after the last setup reply can be ours.
			if t.echo != nil && t.staged.empty() {
				t.echo.from = t.snapshot.ItemBase + len(t.snapshot.Items)
			}
		}
	case proto.MethodSessionDequeue:
		return updateJSON(res, func(v proto.DequeueResult) {
			if t != nil {
				t.setDraft(mergeDraft(v, t.editor.Value()))
			}
		})
	case proto.MethodSessionModels:
		return receiveJSON(res, func(v proto.ModelsResult) tea.Cmd {
			if r.action == actFooter {
				return m.footerModelsReady(r, t, v)
			}
			return m.modelsReady(r, v)
		})
	case proto.MethodSessionThinkingLevels:
		return receiveJSON(res, func(v proto.ThinkingLevelsResult) tea.Cmd {
			if r.action == actFooter {
				m.footerLevelsReady(r, t, v.Levels)
				return nil
			}
			return m.thinkingReady(r, v)
		})
	case proto.MethodSessionCommands:
		return updateJSON(res, func(v proto.CommandsResult) {
			if t != nil {
				t.commands, t.commandsLoaded = v.Commands, true
				m.refreshSlash(t)
			}
		})
	case proto.MethodSessionsRename:
		m.notice(m.tr("Renamed", "已重命名"))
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
			close = m.requestClose(t)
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
		m.notice(m.tr("Session deleted", "已删除会话"))
		if r.action == actArchivedEdit {
			delete(m.hidden, r.logicalID)
			m.historyVersion++
			return tea.Batch(m.history(), m.refreshResume()), nil
		}
	case proto.MethodSessionCompact:
		m.notice(m.tr("Context compacted", "上下文已压缩"))
	}
	return nil, nil
}

func (m *Model) operationReply(r request, t *tab, res json.RawMessage, staleSubmit bool) (tea.Cmd, error) {
	v, e := decode[proto.OperationStatus](res)
	if e != nil {
		return nil, e
	}
	if t == nil || r.op == "" || v.OperationID != r.op || !t.matchesOperation(v) && r.op != t.creationID {
		return nil, nil
	}
	if r.op == t.creationID {
		if v.Seq != t.orderedStatus(v).Seq {
			return nil, nil
		}
		t.rememberStatus(v)
		t.creationState = v.State
		m.creationNotice(t, v)
		switch v.State {
		case "acknowledged", "not_written", "discarded_empty":
			t.creationID = ""
		case "bound":
			if v.LogicalID != "" {
				t.creationID, t.logicalID = "", v.LogicalID
				m.saveTab(t, 0)
				return m.reopenFor(t, actCreateCheck), nil
			}
		}
		return nil, nil
	}
	v = t.orderedStatus(v)
	if cmd := m.operationUpdate(t, v); cmd != nil {
		return cmd, nil
	}
	if staleSubmit || r.method == proto.MethodOperationsGet && r.action != actInspectReceipt {
		return nil, nil
	}
	// Pending hints live in extraLines, so replacement meta can remove
	// them immediately. Only an explicit query needs a status toast.
	if !m.receiptNotice(v) && (r.method == proto.MethodOperationsAcknowledge || r.method == proto.MethodOperationsGet) {
		m.notice(line(v.State) + " · " + line(v.Reason) + " · " + line(v.OperationID))
	}
	if r.method == proto.MethodSessionSubmit {
		if t.echo != nil && v.State == "accepted" && v.Intent != "steer" && v.Intent != "followUp" {
			// Acceptance of a next input may precede its native user item.
			t.echo.acceptedOp = r.op
			t.settleEcho()
		} else {
			t.echo = nil
		}
		t.dirty = true
	}
	return nil, nil
}

func (m *Model) openReply(r request, t *tab, res json.RawMessage) (tea.Cmd, error) {
	v, e := decode[proto.SessionOpened](res)
	if e != nil {
		return nil, e
	}
	if t == nil || t.session != "" || (r.logicalID != "" && (t.logicalID != r.logicalID || v.Session.LogicalID != r.logicalID)) || (r.logicalID == "" && !sameFile(t.file, r.file)) {
		return nil, nil // closed or rebound meanwhile
	}
	if other := m.byHandle(v.Session.Session); other != nil {
		// Another tab already shows it: keep one tab per session.
		focused := m.cur == t
		cmd := m.requestClose(t)
		if focused && m.byID(t.id) == nil {
			cmd = tea.Batch(cmd, m.activate(other))
		}
		return cmd, nil
	}
	t.session, t.logicalID = v.Session.Session, v.Session.LogicalID
	m.saveTab(t, v.Session.Modified)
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
	for i := range s.Items {
		s.Items[i].Freeze()
	}
	if m.routes && liveModelChanged(&t.snapshot.Meta, &s.Meta) {
		t.footer.invalidateModels()
	}
	t.snapshot, t.ready, t.dirty = s, true, true
	if r.action == actCreate && !m.routes && t.echo != nil {
		t.echo.from = s.ItemBase + len(s.Items)
	}
	var release tea.Cmd
	if t.switchOp == "" {
		release = m.releasePrevious(t)
	}
	cmd := tea.Batch(release, m.snapshotChanged(t, true), m.sessionPreview(t))
	if r.action == actCreate && r.input != nil && t.sending {
		if !m.routes || r.logicalID == "" || s.Meta.LogicalID != r.logicalID || s.Meta.SelectedRoute != r.model || s.Meta.SelectionVersion != r.version {
			t.restoreDraft(r.draft, r.input.Images)
			t.sending, t.echo = false, nil
			m.notifyCreation(t, levelWarning, m.tr("Selection changed · review before sending; draft kept", "选择已变化 · 请核对后发送；草稿已保留"))
			return cmd, nil
		}
		send := m.submitStep(t, r.model, r.version, "next", r.input.Text, r.draft, r.input.Images)
		return tea.Batch(cmd, m.seq(send)), nil
	}
	return cmd, nil
}

// stopSession stops a session's Pi for every client (session.close). Only
// used to release a session created for a tab closed meanwhile.
func (m *Model) stopSession(id string, force bool) tea.Cmd {
	if id == "" {
		return nil
	}
	p := proto.SessionCloseParams{Session: id, Force: force}
	if t := m.byHandle(id); force && m.routes && t != nil {
		p.BindingEpoch = t.stopEpoch()
	}
	return m.call(request{method: proto.MethodSessionClose, session: id, force: force}, p)
}

// failed handles a daemon error response.
func (m *Model) failed(r request, t *tab, e *proto.Error) tea.Cmd {
	if (r.method == proto.MethodSessionAbort || r.method == proto.MethodSessionClose) && e.Code == proto.CodeUnavailable && (e.Reason == "stale_binding" || e.Reason == "stale_operation") {
		return m.warn(m.tr("Run changed; nothing was stopped", "运行已变化，未停止任何内容"))
	}
	if r.method == proto.MethodClientEnableFeatures {
		m.warn(m.tr("Feature negotiation failed; reconnecting", "能力协商失败，正在重连"))
		return m.disconnected()
	}
	if t != nil && r.method == proto.MethodSessionNew && r.op == t.creationID && (commonAdmissionRefusal(e) || e.Code == proto.CodeUnavailable && e.Reason == "reconciliation_required") {
		t.creationID, t.creationState = "", ""
	}
	if t != nil && r.method == proto.MethodSessionSubmit && inputRejectedBeforeWrite(e) {
		delete(t.operations, r.op)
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
		// A lookup failure says nothing about delivery or permission to
		// submit new input. Keep held text separate from the current draft.
		if t != nil && t.creationID == r.op {
			m.notifyCreation(t, levelWarning, m.tr("Creation receipt unavailable · ", "创建回执查询失败 · ")+m.creationUnconfirmed())
			break
		}
		if t != nil && t.operations[r.op].State == "" {
			m.holdOperation(t, r.op)
		}
		if r.action == actInspectReceipt {
			m.warn(m.tr("Receipt unavailable · ", "回执不可用 · ") + line(r.op) + ": " + line(e.Message))
		}
	case r.method == proto.MethodOperationsAcknowledge && t != nil && t.creationID == r.op:
		return m.notifyCreation(t, levelError, m.tr("Acknowledgement failed · ", "确认知悉失败 · ")+m.creationUnconfirmed())
	case r.method == proto.MethodSessionToolView:
		return m.namedReady(r, proto.ToolViewResult{})
	case r.action == actChild:
		// The page explains it; not_found is about the recording, not the tab.
		m.childFailed(r, e)
	case r.action == actFork:
		// A refused fork leaves the source tab alone, whatever the code.
		m.forkFailed(r, e)
	case r.action == "bind-first" || r.method == proto.MethodSessionSubmit || r.method == proto.MethodSessionPrompt || r.method == proto.MethodSessionNew ||
		(t != nil && (r.action == actApplyStaged || (r.action == actCreate && r.method == proto.MethodSessionSubscribe))):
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
		if r.action == actCreateCheck {
			if t != nil {
				m.notifyCreation(t, levelWarning, m.tr("Session created · could not reopen · draft kept, not sent", "会话已创建 · 重新打开失败，草稿已保留，未发送"))
			}
			return nil
		}
		if t != nil && r.logicalID != "" {
			m.warn(m.tr("Session unavailable · tab and draft retained", "会话不可用 · 已保留标签和草稿"))
			return m.releasePrevious(t)
		}
		if t != nil && e.Code == proto.CodeNotFound && t.session == "" {
			m.warn(m.tr("Session file no longer exists · ", "会话文件已不存在 · ") + e.Message)
			t.file = ""
			return m.closedByDaemon(t)
		}
		return m.fail(m.tr("Opening the session failed ("+e.Code+"): ", "打开会话失败（"+e.Code+"）：") + e.Message)
	case r.action == actArchivedEdit && r.method == proto.MethodSessionsRestore:
		m.warn(m.tr("Restore failed: ", "恢复失败：") + line(e.Message))
		return tea.Batch(m.refreshLater(), m.refreshResume())
	case r.method == proto.MethodSessionsDelete && (r.action == actArchivedEdit || r.deleteAll && (e.Code == proto.CodeUnavailable || e.Code == proto.CodeBackend)):
		return m.permanentDeleteFailed(r, e)
	case r.method == proto.MethodSessionsDelete && e.Code == proto.CodeUnavailable && e.Reason == "hide_only":
		return m.warn(m.tr("This session can only be archived", "该会话只能归档"))
	case r.method == proto.MethodSessionsDelete && e.Reason == "logical_session_required" && m.logical:
		if r.logicalID == "" {
			m.warn(m.tr("Refreshing the list; select the session again", "正在刷新列表，请重新选择会话"))
			return m.history()
		}
		return m.confirmArchive(r.logicalID, r.tab, m.tr("This session cannot be permanently deleted. Archive it and keep its native history?", "无法永久删除此会话，仅归档并保留原生历史？"))
	case r.method == proto.MethodSessionsDelete && r.file != "" && e.Code == proto.CodeBusy && !r.force:
		tg := target{tabID: r.tab, logicalID: r.logicalID, session: r.session, file: r.file}
		m.confirm("", m.tr("Session is running", "会话正在运行"), m.tr("Deleting stops the running task first. Force delete?", "删除会先中止正在运行的任务。确定强制删除？"), func(m *Model) tea.Cmd {
			return m.remove(tg, true)
		})
	case r.method == proto.MethodDashboardSubscribe || r.method == proto.MethodDashboardUnsubscribe:
		// Settled above; the history widgets say "unavailable".
	case r.method == proto.MethodFSGit:
		if r.action == actDashGit {
			m.worktreeReady(r, nil)
		} else if r.version == m.git.version {
			m.git.status = nil
		}
	case r.action == actFooter:
		if e.Reason == "selection_conflict" && t != nil {
			m.warn(m.tr("Selection changed · review and select again", "选择已变化 · 请核对并重新选择"))
			return m.subscribe(t)
		}
		m.finishFooter(r, t, e)
		if lost {
			return m.lost(t)
		}
	case r.method == proto.MethodFastGet || r.method == proto.MethodFastSet:
		m.fastFailed(r, e)
	case r.method == proto.MethodModelsPreview:
		if m.routes && r.action == "" && r.step == 0 && e.Code != proto.CodeUnknownMethod {
			r.step++ // Retry only the background directory read, never the send.
			return m.call(r, proto.ModelsPreviewParams{Cwd: r.cwd})
		}
	case r.method == proto.MethodDaemonReload:
		return m.reloadFailed(e)
	case r.method == proto.MethodProjectsList && r.action == "":
		return m.projectsUnsupported(e)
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
			if p.resumeLegacy {
				p.nextPage = r.cursor
			}
			if len(p.options) == 1 && p.options[0].disabled {
				p.options[0].label = m.tr("Could not load sessions", "无法加载会话")
			}
			m.warn(m.tr("Could not load sessions: ", "无法加载会话：") + line(e.Message))
		}
	case r.action == "" && r.method == proto.MethodSessionsList:
		if r.activeCache == nil && r.titleTabs == nil && r.version == m.historyVersion && r.cwd == m.opts.Cwd {
			return m.recentFailed(nil, r.cursor, e)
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

func (m *Model) staleSubmitFailed(t *tab, op string, e *proto.Error) {
	// A second submit can still be awaiting admission when the first
	// one moves this tab. Restore only the rejected input by operation ID.
	if body, held := t.unsent[op]; held {
		if inputRejectedBeforeWrite(e) {
			t.restoreDraft(body.draft, body.images)
			delete(t.unsent, op)
			delete(t.operations, op)
			m.warn(m.unsentWarning(t, e.Reason))
		} else {
			m.holdOperation(t, op)
		}
	}
}

func (m *Model) sendFailed(r request, t *tab, e *proto.Error, lost bool) tea.Cmd {
	// An error in a setup step stops the sequence before the prompt.
	// An error on the input request itself need not be a refusal.
	if (r.method == proto.MethodSessionSubmit || r.method == proto.MethodSessionPrompt) && !inputRejectedBeforeWrite(e) {
		if t != nil {
			if r.method == proto.MethodSessionSubmit {
				m.holdOperation(t, r.op)
			} else if t.echo != nil {
				m.holdInput(t, operationID(), *t.echo)
			}
			t.echo, t.dirty = nil, true
		}
		return m.warn(m.tr("Input outcome unknown · not resent · ", "输入结果未知 · 未自动重发 · ") + m.keyLabel("mogu.session.pending") + " · " + line(e.Reason+" "+e.Message))
	}
	if t != nil {
		draft, images := r.draft, []view.Image(nil)
		if r.input != nil {
			images = r.input.Images
		}
		if r.method == proto.MethodSessionSubmit {
			// An earlier receipt may already have consumed this body.
			held := t.unsent[r.op]
			draft, images = held.draft, held.images
			delete(t.unsent, r.op)
		} else if t.echo != nil {
			draft, images = t.echo.draft, t.echo.images
		} else if r.method == proto.MethodSessionPrompt {
			draft, images = "", nil // the echo already appeared in native history
		}
		t.echo, t.dirty, t.sending = nil, true, false
		t.restoreDraft(draft, images)
	}
	notify := m.notify
	if t != nil && (r.method == proto.MethodSessionNew || r.action == actCreate) {
		notify = func(level, text string) tea.Cmd { return m.notifyCreation(t, level, text) }
	}
	en, zh := "Send", "发送"
	if r.method == proto.MethodSessionNew {
		en, zh = "Creating the session", "新建会话"
	} else if r.action == actApplyStaged {
		en, zh = "Applying model settings", "应用模型设置"
	}
	if r.method == proto.MethodSessionNew && t != nil && r.op != "" && r.op == t.creationID && e.Code == proto.CodeUnavailable && e.Reason == "creation_unconfirmed" {
		// Look up the original creation once. Never repeat session.new or submit.
		notify(levelWarning, m.tr("Draft restored · checking creation receipt…", "草稿已恢复 · 正在查询创建回执…"))
		return m.queryOperation(t, r.op, true)
	}
	if e.Reason == "unsupported_images" || e.Reason == "unsupported_thinking" {
		return notify(levelWarning, m.unsentWarning(t, e.Reason))
	}
	if e.Reason == "reconciliation_required" {
		return notify(levelWarning, m.tr("Native history tail needs verification · input kept, not resent", "原生历史尾部尚待核验 · 输入已保留，未重发"))
	}
	if e.Reason == "selection_conflict" {
		notify(levelWarning, m.tr("Selection changed on another client · review the next model; draft retained", "其他客户端已更改选择 · 请核对下轮模型，草稿已保留"))
		if t != nil {
			return m.subscribe(t)
		}
	}
	if e.Code == proto.CodeUnknown {
		notify(levelError, m.tr(en+" result unknown; not retried. Draft restored, check before sending again · ", zh+"结果未知，未自动重发；草稿已恢复，请确认后再发送 · ")+line(e.Message))
	} else {
		notify(levelError, m.tr(en+" failed ("+line(e.Code)+"): "+line(e.Message)+" · draft restored", zh+"失败（"+line(e.Code)+"）："+line(e.Message)+" · 草稿已恢复"))
	}
	if lost {
		return m.lost(t)
	}
	return nil
}

func (m *Model) permanentDeleteFailed(r request, e *proto.Error) tea.Cmd {
	if r.action == actArchivedEdit && (e.Reason == "hide_only" || e.Reason == "delete_referenced" || e.Reason == "logical_session_required") {
		m.warn(m.tr("This session cannot be permanently deleted", "该会话无法永久删除"))
		return m.refreshResume()
	}
	switch e.Reason {
	case "delete_referenced":
		return m.confirmArchive(r.logicalID, r.tab, m.tr("A fork or attached thread still references this Codex session. Archive it and keep its native history?", "仍有分支或附属线程引用此 Codex 会话，无法删除。仅归档会话并保留原生历史？"))
	case "hide_only":
		return m.confirmArchive(r.logicalID, r.tab, m.tr("This Codex version cannot delete threads. Archive the session and keep its native history?", "此版本的 Codex 不支持删除线程。仅归档会话并保留原生历史？"))
	case "delete_changed":
		m.warn(m.tr("Session changed. Review it before deleting again.", "会话已变化，请重新查看后再确认删除。"))
	case "delete_partial":
		m.fail(m.tr("Only part of the history was deleted. Review the remaining sessions.", "仅删除了部分历史，请检查剩余会话。"))
	case "delete_unknown":
		m.fail(m.tr("Deletion outcome unknown. Check native history before retrying.", "删除结果未知，请先检查原生历史，勿直接重试。"))
	default:
		m.fail(m.tr("Delete failed: ", "删除失败：") + line(e.Message))
	}
	return tea.Batch(m.refreshLater(), m.refreshResume())
}
