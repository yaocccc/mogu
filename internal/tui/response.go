package tui

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"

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
	case proto.MethodSessionWorkerTranscript:
		return updateJSON(res, func(v proto.WorkerTranscript) { m.workerReady(r, v) })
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
		}
	case proto.MethodSessionDequeue:
		return updateJSON(res, func(v proto.DequeueResult) {
			if t != nil {
				t.editor.SetValue(mergeDraft(v, t.editor.Value()))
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
