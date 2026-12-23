package tui

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func decode[T any](b json.RawMessage) (T, error) {
	var v T
	err := json.Unmarshal(b, &v)
	return v, err
}

// Decode before touching the model. Malformed events and replies both go
// back to receive, which disconnects and requests fresh state.
func receiveJSON[T any](raw json.RawMessage, handle func(T) tea.Cmd) (tea.Cmd, error) {
	v, err := decode[T](raw)
	if err != nil {
		return nil, err
	}
	return handle(v), nil
}

func updateJSON[T any](raw json.RawMessage, update func(T)) (tea.Cmd, error) {
	return receiveJSON(raw, func(v T) tea.Cmd { update(v); return nil })
}

func (m *Model) receive(msg client.Message) tea.Cmd {
	var cmd tea.Cmd
	var err error
	if msg.Event != "" {
		cmd, err = m.event(msg.Frame)
	} else {
		cmd, err = m.response(msg)
	}
	if err != nil {
		m.fail(m.tr("Invalid daemon message: ", "daemon 消息无效：") + err.Error())
		return m.disconnected()
	}
	return tea.Batch(cmd, m.ensureFooter(), m.ensureSummary())
}

func (m *Model) event(f proto.Frame) (tea.Cmd, error) {
	switch f.Event {
	case proto.EventSessionOperationChanged:
		s, e := decode[proto.OperationStatus](f.Data)
		if e != nil {
			return nil, e
		}
		t := m.byLogical(s.TargetLogicalID)
		if t == nil {
			t = m.byLogical(s.LogicalID)
		}
		for _, tab := range m.tabs {
			if tab.ownsInput(s) {
				t = tab
				break
			}
		}
		if t != nil {
			if s.Seq == t.orderedStatus(s).Seq {
				m.receiptNotice(s)
			}
			return m.operationUpdate(t, s), nil
		}
	case proto.EventSessionsLive:
		return receiveJSON(f.Data, func(l proto.SessionsLive) tea.Cmd {
			changed := !sameHandles(m.running, l.Sessions)
			cmd := m.acceptLive(l.Sessions)
			if changed {
				// Started/stopped sessions change RECENTS (fileless rows, files).
				return tea.Batch(cmd, m.refreshLater())
			}
			return cmd
		})
	case proto.EventSessionsChanged:
		if p := m.findPopup("resume"); p != nil {
			p.resumeDirty = true
		}
		return m.refreshLater(), nil
	case proto.EventProjectsChanged:
		return updateJSON(f.Data, m.projectsReady)
	case proto.EventSpeedChanged:
		return updateJSON(f.Data, m.speedReady)
	case proto.EventUsageSettingsChanged:
		return m.daemonSettingsChanged(proto.MethodUsageSettings), nil
	case proto.EventBackendToolsChanged:
		return m.daemonSettingsChanged(proto.MethodBackendTools), nil
	case proto.EventPluginsSummaryChanged:
		return m.refreshSummary(false), nil
	case proto.EventPluginsChanged:
		return receiveJSON(f.Data, func(v proto.PluginsChanged) tea.Cmd {
			if v.Widgets != nil {
				hadSummary := m.hasSummary()
				m.info.PluginWidgets = v.Widgets
				if hadSummary != m.hasSummary() {
					m.setPluginCommands(m.info.PluginCommands)
				}
				m.syncDashboardWidgets()
			}
			return tea.Batch(m.daemonSettingsChanged(proto.MethodPluginsList), m.refreshSummary(true))
		})
	case proto.EventPluginCommandsChanged:
		return updateJSON(f.Data, func(v proto.PluginCommands) {
			previous := contextBinding(m.info)
			m.info.PluginBindings = v.Bindings
			m.setPluginCommands(v.Commands)
			if previous != contextBinding(m.info) {
				m.dismissBoundView()
			}
		})
	case proto.EventPluginSidebarChanged:
		return updateJSON(f.Data, func(v proto.PluginSidebar) { m.info.PluginSidebar, m.info.PluginFooter = v.Items, v.Footer })
	case proto.EventDashboardChanged:
		return updateJSON(f.Data, m.dashboardData)
	case proto.EventSessionClosed:
		return receiveJSON(f.Data, func(v proto.SessionClosed) tea.Cmd {
			cmd := m.refreshLater()
			if v.Reason == "deleted" {
				if t := m.takeSummary(recentTarget{session: v.Session}); t != nil {
					m.forgetActive(m.daemonKey(), t)
				}
			}
			if t := m.byHandle(v.Session); t != nil {
				if t.logicalID != "" && v.Reason != "deleted" {
					return tea.Batch(cmd, m.lostQuiet(t))
				}
				cmd = tea.Batch(cmd, m.closedByDaemon(t))
			}
			return cmd
		})
	case proto.EventSessionNotify:
		return updateJSON(f.Data, func(v proto.Notify) {
			text := localizedNotice(v, m.opts.Theme.Language)
			if v.Session != m.sid() {
				if t := m.byHandle(v.Session); t != nil && t.meta().Title != "" {
					text = "「" + t.meta().Title + "」" + text
				}
			}
			m.notify(v.Level, text)
		})
	case proto.EventSessionEditor:
		return updateJSON(f.Data, func(v proto.EditorText) {
			if t := m.byHandle(v.Session); t != nil && t.epoch <= 1 && t.meta().File != "" {
				// An editor notification has no binding epoch. Never let it overwrite a draft after handoff.
				t.setDraft(render.Clean(v.Text))
			}
		})
	case proto.EventSessionPatch:
		return receiveJSON(f.Data, func(p proto.Patch) tea.Cmd {
			t := m.byHandle(p.Session)
			if t == nil || !t.ready {
				return nil
			}
			t.deferred.cancelRead() // a new revision invalidates any in-flight page or chunk
			routeChanged := p.Meta != nil && (p.Meta.BindingEpoch != t.epoch || p.Meta.SelectedRoute != t.snapshot.Meta.SelectedRoute)
			modelChanged := p.Meta != nil && liveModelChanged(&t.snapshot.Meta, p.Meta)
			if t.snapshot.Apply(p) != nil {
				return m.subscribe(t)
			}
			// Only a validated, continuous patch can vouch for an unchanged
			// prefix. Several may arrive before the next visible frame.
			base := t.snapshot.ItemBase
			if p.Items != nil {
				t.changedAt(max(0, p.Items.Start-base))
			}
			for _, d := range p.Deltas {
				if d.Index >= base {
					t.changedAt(d.Index - base)
				}
			}
			t.patched = true
			if modelChanged {
				t.footer.invalidateModels()
			}
			cmd := m.snapshotChanged(t, p.Meta != nil)
			if t == m.cur {
				cmd = tea.Batch(cmd, m.refreshSummary(false))
			}
			if routeChanged || modelChanged {
				cmd = tea.Batch(cmd, m.sessionPreview(t))
			}
			return cmd
		})
	}
	return nil, nil
}

func liveModelChanged(prev, next *proto.SessionMeta) bool {
	return (prev.Phase == proto.PhaseLive || next.Phase == proto.PhaseLive) &&
		(prev.Phase != next.Phase || prev.ActiveRoute != next.ActiveRoute ||
			prev.Model.Provider != next.Model.Provider || prev.Model.ID != next.Model.ID)
}

// snapshotChanged runs after a snapshot or patch: echo, dialogs, commands.
func (m *Model) snapshotChanged(t *tab, metaReplaced bool) tea.Cmd {
	meta := t.meta()
	t.logicalID = cmp.Or(meta.LogicalID, t.logicalID)
	if t.draftSummary != nil {
		m.summaryPreferences(t) // a first send can finish in the background
	}
	if metaReplaced {
		t.activeHidden = meta.Hidden
	}
	if t.activeHidden {
		m.forgetActive(m.daemonKey(), t)
	} else {
		m.saveTab(t, meta.Modified)
	}
	if t.epoch != meta.BindingEpoch {
		t.epoch = meta.BindingEpoch
		t.footer = footerPanel{}
		m.resetBinding(t)
		t.dirty = true // A metadata-only patch can clear historical assistant stats.
		t.comp = completion{}
	}
	if t.logicalID != "" || meta.File != "" {
		t.file = meta.File
	}
	t.cwd = cmp.Or(meta.Cwd, t.cwd)
	if t.comp.kind == '@' && t.comp.scope != m.fileScope(t) {
		t.comp = completion{}
	}
	var receipts tea.Cmd
	if metaReplaced {
		receipts = m.reconcileOperations(t)
		if !t.ready && t.logicalID != meta.LogicalID {
			return receipts
		}
	}
	t.settleEcho()
	if active := meta.Working.Active; t.wasWorking && !active {
		t.saveAssistantStats()
		if t != m.cur {
			t.unread = true // Mark the session as done until the tab gains focus.
		}
	}
	t.wasWorking = meta.Working.Active
	cmd := m.syncOwner(t)
	m.syncDialogs()
	return tea.Batch(cmd, receipts)
}

// requestTab finds the tab a response belongs to. Session-bound responses
// must still match the tab's handle.
func (m *Model) requestTab(r request) *tab {
	if r.tab == 0 {
		return m.byHandle(r.session)
	}
	t := m.byID(r.tab)
	if t == nil {
		return nil
	}
	// A submit sent through the source handle may be acknowledged
	// after a pre-acceptance approval opened the target in this tab.
	if r.method == proto.MethodSessionSubmit && r.op != "" {
		if _, held := t.unsent[r.op]; held || t.switchOp == r.op {
			return t
		}
	}
	if r.session != "" && t.session != r.session ||
		r.method == proto.MethodSessionOpen && r.logicalID != "" && t.logicalID != r.logicalID {
		return nil
	}
	return t
}

// response resolves the request owner and clears pending flags before
// dispatching either outcome. Rebound tabs may no longer own the request.
func (m *Model) response(msg client.Message) (tea.Cmd, error) {
	r, ok := msg.Tag.(request)
	if !ok {
		return nil, errors.New("missing response tag")
	}
	if r.tree != nil {
		return m.treeReply(r, msg), nil
	}
	if r.method == proto.MethodSessionSummary {
		return m.summaryReply(r, msg), nil
	}
	if r.method == proto.MethodFSPreview {
		if r.preview == nil || r.preview != m.preview || !r.preview.fetching || !m.imageVisible() {
			return nil, nil
		}
		m.preview.fetching = false
		if msg.Error != nil || m.requestTab(r) != m.cur || m.cur.epoch != r.epoch || !m.cur.ready {
			m.preview.failed = true
			return nil, nil
		}
		result, err := decode[proto.FSPreviewResult](msg.Result)
		if err != nil {
			m.preview.failed = true
			return nil, nil
		}
		return m.prepareImage(view.Image{MimeType: result.MIMEType, Data: result.Data}), nil
	}
	// Closing the last card from another host must not leave its implicit
	// New session draft under this workspace's project header. Wait for
	// unsubscribe before retiring the connection, unless the user moved on.
	if r.method == proto.MethodSessionUnsubscribe && r.tab != 0 && m.workspace != nil && m.cur.unlisted() {
		return m.followChat(m.workspace.item()), nil
	}
	switch r.method {
	case proto.MethodBackendTools, proto.MethodBackendSetToolDisabled,
		proto.MethodUsageSettings, proto.MethodUsageSetEnabled, proto.MethodUsageSetSource,
		proto.MethodPluginsList, proto.MethodPluginsReload, proto.MethodPluginsSetEnabled:
		return m.daemonSettingsReply(r, msg)
	}
	t := m.requestTab(r)
	// Check ownership before clearing flags or restoring input. A draft's
	// empty logical ID is not enough to identify a creation receipt.
	switch r.method {
	case proto.MethodSessionNew:
		// A success for a closed tab still has a handle to release.
		if (t == nil && msg.Error != nil) || (t != nil && r.op != t.creationID) {
			return nil, nil
		}
	case proto.MethodOperationsGet, proto.MethodOperationsAcknowledge:
		if r.action == actCreateCheck && (t == nil || r.op != t.creationID) {
			return nil, nil
		}
	}
	if r.method == proto.MethodPluginsRun {
		return m.pluginReply(r, t, msg)
	}
	if t != nil && r.method == proto.MethodSessionCompact && r.compact != nil && t.owner.compactReq == r.compact {
		t.owner.compactReq = nil
	}
	if t.staleActionResult(r, msg.Error == nil) {
		return nil, nil
	}
	if r.wake != nil {
		t.owner.wake = nil
		if msg.Error != nil || !t.actions().Commands {
			return m.warn(m.tr("Command unavailable · draft kept", "命令不可用 · 草稿已保留")), nil
		}
	}
	if r.method == proto.MethodModelsPreview && t != nil && r.cwd != t.cwd {
		return nil, nil // an earlier project or checkout no longer owns the panel
	}
	if t != nil && r.epoch != t.epoch {
		switch r.method {
		case proto.MethodSessionModels, proto.MethodModelsPreview:
			return nil, nil
		}
	}
	// Replacement meta can settle an admitted input before its submit reply
	// arrives. Such a reply is a receipt, not an answer to today's send.
	staleSubmit := r.method == proto.MethodSessionSubmit && t != nil && t.sendingOp != r.op
	if staleSubmit && msg.Error != nil {
		m.staleSubmitFailed(t, r.op, msg.Error)
		return nil, nil
	}
	if t != nil {
		t.clearRequestFlags(r, staleSubmit)
	}
	if r.method == proto.MethodSpeedSet {
		delete(m.speedSetting, r.speedBackend)
	}
	if r.method == proto.MethodDashboardSubscribe || r.method == proto.MethodDashboardUnsubscribe {
		m.dashboardSettled(r, msg.Error)
	}
	if r.action == actFooter && t == nil {
		m.finishFooter(r, m.byID(r.tab), nil) // the tab was rebound: drop the reply
		return nil, nil
	}
	if r.action == actFooter && r.method == proto.MethodSessionModels {
		if r.version != t.footer.version {
			return nil, nil
		}
		t.footer.loading = false
		if r.model != t.meta().SelectedRoute {
			return m.sessionPreview(t), nil
		}
		if msg.Error != nil && !t.footer.pinned {
			return m.fallbackRoutePreview(t), nil
		}
	}
	if msg.Error != nil {
		return m.failed(r, t, msg.Error), nil
	}
	return m.succeeded(r, t, msg.Result, staleSubmit)
}

func (t *tab) clearRequestFlags(r request, staleSubmit bool) {
	switch r.method {
	case proto.MethodSessionSubscribe:
		t.subscribing = false
	case proto.MethodSessionSubmit:
		if !staleSubmit {
			t.sending, t.sendingOp = false, ""
		}
	case proto.MethodSessionCommands:
		t.commandsLoading = false
	case proto.MethodSessionOpen:
		t.opening = false
	case proto.MethodSessionNew:
		t.creating = false
	}
}

func sameHandles(a, b []proto.SessionInfo) bool {
	return slices.EqualFunc(a, b, func(x, y proto.SessionInfo) bool {
		return x.Session == y.Session && x.File == y.File
	})
}

func mergeDraft(q proto.DequeueResult, old string) string {
	parts := append(slices.Clone(q.Steering), q.FollowUp...)
	// Clean each wire message in isolation. An unterminated escape must
	// never swallow the next message or edits made while waiting.
	for i := range parts {
		parts[i] = render.Clean(parts[i])
	}
	if old != "" {
		parts = append(parts, old)
	}
	return strings.Join(parts, "\n\n")
}

// An ordinary sessions.list row supersedes an optimistic local hide.
func (m *Model) listedVisible(rows []proto.SessionSummary) {
	for _, row := range rows {
		delete(m.hidden, row.LogicalID)
	}
}

// Bound automatic window subscriptions, not explicitly opened sessions.
// Other live work stays visible using sessions.live until selected.
const maxBackground = 8

func (m *Model) liveReady(l proto.SessionsLive) tea.Cmd {
	cmds := []tea.Cmd{m.acceptLive(l.Sessions), m.history(), m.requestDirs(), m.refreshDraftContext()}
	if m.startup && m.opts.File != "" {
		m.startup = false
		t := m.cur
		if !t.empty() {
			t = m.addTab(m.opts.Cwd)
		}
		cmds = append(cmds, m.importFile(t, m.opts.File))
	}
	return tea.Batch(cmds...)
}

func (m *Model) recentReady(r request, l proto.SessionsListResult) tea.Cmd {
	if !m.currentRecent(r) {
		return nil
	}
	m.listedVisible(l.Sessions)
	follow := m.mergeRecent(nil, r.cursor, l)
	if r.cursor != "" {
		return follow
	}
	titles := tea.Batch(m.requestTabTitles(), follow)
	if m.startup {
		if !m.askedSetup {
			// The project may still move to this client's workspace; decide
			// once the list has answered (settleStartup).
			m.startupHistory = true
			return titles
		}
		return tea.Batch(m.continueStartup(), titles)
	}
	return titles
}

// continueStartup ends startup on the current project's history: with
// --continue it opens the most recent session.
func (m *Model) continueStartup() tea.Cmd {
	m.startup, m.startupHistory = false, false
	if !m.opts.Continue {
		return nil
	}
	var open tea.Cmd
	if len(m.recent) > 0 && sameFile(m.recent[0].Cwd, m.opts.Cwd) {
		s := m.recent[0]
		open = m.openRecent(recentTarget{logicalID: s.LogicalID, file: s.File, cwd: s.Cwd})
	} else {
		open = m.notice(m.tr("No saved sessions in this project", "当前项目没有历史会话"))
	}
	// --continue reads the exact execution directory. Its cursor cannot
	// be used for the project sidebar, even when the first page is empty.
	m.updateSideChoices(func() {
		m.recent, m.recentPages = nil, recentPager{}
		m.side.historyOffset = 0
	})
	return tea.Batch(open, m.history())
}

// settleStartup runs after the first project list when the directory did
// not change: a history that arrived meanwhile is the right one.
func (m *Model) settleStartup() tea.Cmd {
	if m.startup && m.startupHistory {
		return m.continueStartup()
	}
	return nil
}
