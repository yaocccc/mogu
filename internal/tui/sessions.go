package tui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

// The open tabs are the client's own (proto "Ownership of state"): opening a
// recent session adds or reuses a tab and subscribes to the daemon handle;
// closing a tab unsubscribes. Several clients subscribed to one running
// session see the same snapshot and patches.

func firstMatch[T any](items []T, matches func(T) bool) T {
	for _, item := range items {
		if matches(item) {
			return item
		}
	}
	var zero T
	return zero
}

func (m *Model) byID(id int) *tab {
	return firstMatch(m.tabs, func(t *tab) bool { return t.id == id })
}

// Empty handles and logical IDs identify no tab, even a draft.
func (m *Model) byHandle(id string) *tab {
	if id == "" {
		return nil
	}
	return firstMatch(m.tabs, func(t *tab) bool { return t.session == id })
}

func (m *Model) byLogical(id string) *tab {
	if id == "" {
		return nil
	}
	return firstMatch(m.tabs, func(t *tab) bool { return t.logicalID == id })
}

func sameFile(a, b string) bool { return a != "" && b != "" && filepath.Clean(a) == filepath.Clean(b) }

// addTab appends a local draft tab in cwd.
func (m *Model) addTab(cwd string) *tab {
	t := m.allocTab(cwd)
	m.tabs = append(m.tabs, t)
	return t
}

func (m *Model) allocTab(cwd string) *tab {
	m.nextID++
	t := newTab()
	t.id, t.cwd, t.projectCwd = m.nextID, cwd, cwd
	return t
}

// listedTabs excludes the unlisted startup draft and hidden sessions.
func (m *Model) listedTabs() []*tab {
	return slices.DeleteFunc(slices.Clone(m.tabs), func(t *tab) bool { return t.unlisted() || t.activeHidden })
}

func (m *Model) subscribe(t *tab) tea.Cmd {
	if t == nil || t.session == "" || t.subscribing || m.conn == nil {
		return nil
	}
	m.clearSummary(t)
	t.deferred, t.historyFailed = nil, nil
	t.ready = false
	m.syncOwner(t)
	t.subscribing = true
	return m.call(request{method: proto.MethodSessionSubscribe, session: t.session, tab: t.id}, windowSubscription(t.session))
}

// activate focuses a tab. Popups bound to other sessions are dropped; their
// extension dialogs stay pending with the daemon.
func (m *Model) activate(t *tab) tea.Cmd {
	if t == nil {
		return nil
	}
	if m.cur != nil && m.cur != t {
		// A separate slash input can itself become an unsent message. Keep
		// it reachable even when another draft owns this project's New row.
		if m.cur.unlisted() && !m.cur.empty() && m.findDraft(m.cur.draftProjectCwd()) != m.cur {
			m.cur.explicit = true
		}
		m.closeImage()
		m.clearSummary(m.cur)
		m.dismissPluginPanel(m.cur)
		if d := m.cur.deferred; d != nil && d.summary {
			m.cur.dirty = true
		}
		m.cur.deferred = nil
		m.cur.owner.wake = nil
		if m.cur.historyTail != nil {
			m.cur.historyTail, m.cur.dirty = nil, true
		}
	}
	m.cur = t
	t.home = false
	if m.toast.creationTab != 0 && m.toast.creationTab != t.id {
		m.toast = toast{}
	}
	if n := t.pendingCreation; n != nil {
		m.notifyCreation(t, n.level, n.text)
	}
	t.unread = false
	m.sideFocus = false
	m.syncInspector() // the inspector belongs to the previous tab
	m.dropModals(func(p *popup) bool { return p.session != "" && p.session != t.session })
	m.syncDialogs()
	if t.session != "" && !t.ready {
		return m.subscribe(t)
	}
	return tea.Batch(m.loadCommands(t), m.sessionPreview(t))
}

// The first live tab can belong to a different project than the startup
// draft. Its snapshot may identify the selected model only by route ID.
func (m *Model) sessionPreview(t *tab) tea.Cmd {
	if t != m.cur || m.conn == nil || !t.ready || t.session == "" {
		return nil
	}
	meta := t.meta()
	if t.footer.loading {
		return nil
	}
	// A preview can identify the model but cannot certify live thinking
	// levels. During a handoff wait for the destination's active binding.
	if meta.Phase == proto.PhaseLive && (meta.SelectedRoute != "" || meta.Model.ID != "") {
		awaitingTarget := meta.ActiveRoute == "" && slices.ContainsFunc(meta.PendingOperations, func(op proto.OperationStatus) bool {
			return op.TargetLogicalID != "" && op.TargetLogicalID == t.logicalID
		})
		if t.footer.modelsFor != t.session && !awaitingTarget {
			return m.fetchFooterModels(t)
		}
		if meta.SelectedRoute == "" && t.footer.modelsFor == t.session {
			return nil
		}
	}
	if meta.SelectedRoute == "" {
		// Imported history can inherit an exact native model match.
		if meta.Model.ID != "" && meta.Source != "" && m.previews[t.cwd] == nil {
			return m.requestPreview(t.cwd)
		}
		return nil
	}
	if _, ok := routeByID(m.routeRows(t), meta.SelectedRoute); ok || t.footer.previewing {
		return nil
	}
	if t.offline() {
		return m.fallbackRoutePreview(t)
	}
	return m.fetchFooterModels(t)
}

func (m *Model) findDraft(cwd string) *tab {
	return firstMatch(m.tabs, func(t *tab) bool { return t.draftOnly() && t.draftProjectCwd() == cwd })
}

// Each project's unsent work stays local. Home shares the project draft's
// context without creating a session or adding a navigation card.
func (m *Model) projectDraft() *tab {
	if t := m.findDraft(m.opts.Cwd); t != nil {
		return t
	}
	return m.addTab(m.opts.Cwd)
}

func (m *Model) goHome() tea.Cmd {
	if m.workspace != nil {
		return m.inWorkspace(false, m.goHome)
	}
	t := m.projectDraft()
	cmd := m.activate(t)
	// An earlier clipboard read must not edit a now-hidden draft, even
	// when navigation returned to the same tab.
	t.cancelPaste()
	t.home = true
	t.comp = completion{}
	return cmd
}

// Keep the previous input, attachments and undo history intact when starting
// a slash command. Reuse the empty command input on subsequent visits.
func (m *Model) startInput(text string) tea.Cmd {
	t := m.cur
	if !m.showDashboard(t) {
		return nil
	}
	t.home = false
	if !strings.HasPrefix(text, "/") || t.editor.Value() == "" {
		return nil
	}
	t.explicit = true
	next := firstMatch(m.tabs, func(other *tab) bool { return other.cwd == t.cwd && other.empty() })
	if next == nil {
		next = m.addTab(t.cwd)
	}
	return m.activate(next)
}

// newDraft is New session: no request, no backend, no file. An existing draft is
// reused; the first send creates the session.
func (m *Model) newDraft() tea.Cmd {
	if m.workspace != nil {
		return m.inWorkspace(false, m.newDraft)
	}
	t := m.projectDraft()
	if t.unlisted() {
		t.order = m.newOrder()
	}
	t.explicit = true
	return m.activate(t)
}

// A RECENTS row is identified by logical ID or a live handle. The file
// is display metadata, not a durable identity.
type recentTarget struct {
	file, session, cwd, logicalID string
}

// openRecent focuses the tab already showing the session, else reuses an
// empty startup draft or adds a tab, then attaches.
func (m *Model) openRecent(r recentTarget) tea.Cmd {
	return m.openTarget(r, true)
}

func (m *Model) openTarget(r recentTarget, focus bool) tea.Cmd {
	if r.logicalID == "" && r.session == "" {
		return nil
	}
	t := m.byLogical(r.logicalID)
	if t == nil && (!focus || r.logicalID == "") {
		t = m.byHandle(r.session)
	}
	if t != nil {
		if focus {
			return m.activate(t)
		}
		return nil
	}
	t = m.cur
	if !focus || !t.empty() {
		t = m.addTab(r.cwd)
	}
	t.cwd, t.file, t.explicit, t.logicalID = cmp.Or(r.cwd, m.opts.Cwd), r.file, true, r.logicalID
	t.order = m.newOrder()
	if card := m.takeSummary(r); card != nil {
		t.order, t.cachedID = card.order, card.cachedID
	}
	delete(m.closedLive, cmp.Or(historyKey(r.logicalID, ""), r.session))
	m.saveTab(t, 0)
	m.resetView(t)
	if !focus {
		t.session = r.session
		return m.subscribe(t)
	}
	// A saved row may still carry a handle from an earlier live list.
	// Attach by handle only when no logical identity is available.
	if r.logicalID == "" {
		t.session = r.session
		return m.activate(t)
	}
	cmd := m.activate(t)
	return tea.Batch(cmd, m.reopen(t))
}

// Forget presentation data tied to a previous binding. syncOwner retires
// the corresponding actions once the new snapshot and readiness are set.
func (m *Model) resetBinding(t *tab) {
	m.clearSummary(t)
	m.dismissPluginPanel(t)
	t.historyTail = nil
	t.inlineDialog = inlineDialog{}
	t.assistantStats = nil
}

// resetView forgets the previous session's snapshot when a tab is rebound.
func (m *Model) resetView(t *tab) {
	t.draftSummary = nil // reusing an empty tab isn't a first send
	m.resetBinding(t)
	t.deferred, t.Viewport = nil, Viewport{follow: true}
	t.transcriptProjection = transcriptProjection{}
	t.listTitle = ""
	t.snapshot, t.ready, t.subscribing = proto.Snapshot{}, false, false
	m.syncOwner(t)
	t.dirty = true
}

// Follow only the submitting tab. Keep its editor, attachments and receipts,
// but start with a clean transcript, stop target, dialogs and model catalog.
func (m *Model) switchNative(t *tab, target string) tea.Cmd {
	if target == "" || target == t.logicalID || m.byLogical(target) != nil {
		return nil
	}
	m.clearSummary(t)
	if t.session != "" {
		m.dropModals(func(p *popup) bool { return p.session == t.session })
	}
	if m.sel.tab == t.id {
		m.sel = mouseSelection{}
	}
	*t = tab{
		id: t.id, order: t.order, cachedID: t.cachedID, cwd: t.cwd, explicit: true, logicalID: target, oldSession: t.session, switchOp: t.switchOp,
		editor: t.editor, images: t.images, pasting: t.pasting, pasteGen: t.pasteGen,
		owner: t.owner, forkVersion: t.forkVersion,
		localRoute: t.localRoute, localThinking: t.localThinking,
		operations: t.operations, latest: t.latest, unsent: t.unsent, uncertain: t.uncertain,
		thinking: t.thinking, expanded: t.expanded, folds: map[string]bool{}, Viewport: Viewport{follow: true}, dirty: true, recall: -1,
	}
	// Keep callback generations monotonic if a refusal returns this same
	// tab to the original handle with the original wire target.
	m.syncOwner(t)
	m.saveTab(t, 0)
	m.syncInspector()
	return tea.Batch(m.reopen(t), m.refreshLater())
}

// Keep the previous subscription until the new snapshot covers events
// emitted during session.open, including requests for pre-acceptance approval.
func (m *Model) releasePrevious(t *tab) tea.Cmd {
	old := t.oldSession
	t.oldSession = ""
	if old == "" || m.byHandle(old) != nil {
		return nil
	}
	return m.call(request{method: proto.MethodSessionUnsubscribe, session: old}, proto.SessionRef{Session: old})
}

// Only --session and a new file-based fork import a file. Keep the path
// even on failure: this tab is not an empty draft and must not start a session.
func (m *Model) importFile(t *tab, file string) tea.Cmd {
	t.file, t.explicit, t.opening = file, true, true
	t.order = m.newOrder()
	m.resetView(t)
	return tea.Batch(m.activate(t), m.call(request{method: proto.MethodSessionOpen, tab: t.id, file: file}, proto.SessionOpenParams{File: file}))
}

// Reopen by durable identity, never by a saved file path or native ID.
func (m *Model) reopen(t *tab) tea.Cmd {
	return m.reopenFor(t, "")
}

func (m *Model) reopenFor(t *tab, action string) tea.Cmd {
	if t.opening || m.conn == nil || t.logicalID == "" {
		return nil
	}
	t.opening = true
	return m.call(request{method: proto.MethodSessionOpen, tab: t.id, logicalID: t.logicalID, action: action}, proto.SessionOpenParams{LogicalID: t.logicalID})
}

// lost handles a handle the daemon no longer knows (reclaimed cold handle,
// daemon restart): reopen by logical ID, or keep the tab as a draft.
func (m *Model) lost(t *tab) tea.Cmd {
	cmd := m.lostQuiet(t)
	if t.logicalID != "" {
		return cmd
	}
	t.file = ""
	return m.warn(m.tr("The session is no longer running and has no logical ID; kept as a draft", "会话已不在 daemon 上运行且没有逻辑 ID，已保留为草稿"))
}

// cycle moves between the open cards.
func (m *Model) cycle(d int) tea.Cmd {
	s := m.sideChoices()
	n := s.activeCount()
	if n == 0 {
		return nil
	}
	i := slices.Index(s.open, m.cur)
	if i < 0 && d < 0 {
		i = 0
	}
	return m.selectActive(s, ((i+d)%n+n)%n)
}

// closeTab removes a tab and unsubscribes. A running task continues in the
// background; the daemon's idle timer is independent of subscriptions.
func (m *Model) closeTab(t *tab) tea.Cmd {
	i := slices.Index(m.tabs, t)
	if i < 0 {
		return nil
	}
	var cmd tea.Cmd
	if t.session != "" {
		if t.meta().Busy || t.meta().Compacting || t.sending {
			m.notice(m.tr("Tab closed · the task keeps running in the daemon", "已关闭标签 · 任务将在 daemon 后台继续运行"))
		}
		cmd = m.call(request{method: proto.MethodSessionUnsubscribe, session: t.session, tab: t.id}, proto.SessionRef{Session: t.session})
	}
	m.forgetActive(m.daemonKey(), t)
	status := m.cardStatus(t)
	if !t.ready {
		if row := firstMatch(m.running, func(r proto.SessionInfo) bool {
			return t.session != "" && t.session == r.Session || t.logicalID != "" && t.logicalID == r.LogicalID
		}); row.Session != "" {
			status = runningStatus(row)
		}
	}
	rememberClosed(&m.closedLive, cmp.Or(historyKey(t.logicalID, ""), t.session), status)
	m.tabs = slices.Delete(m.tabs, i, i+1)
	m.dropModals(func(p *popup) bool { return p.session != "" && p.session == t.session })
	if len(m.tabs) == 0 {
		m.addTab(m.opts.Cwd)
	}
	if m.cur == t {
		next := m.tabs[min(i, len(m.tabs)-1)]
		if list := m.listedTabs(); len(list) > 0 && next.unlisted() {
			next = list[min(i, len(list)-1)]
		}
		cmd = tea.Batch(cmd, m.activate(next))
	}
	if m.cur.unlisted() && m.workspace != nil && (t.session == "" || m.conn == nil) {
		return m.followChat(m.workspace.item())
	}
	return tea.Batch(cmd, m.releasePrevious(t))
}

// requestClose asks before discarding unsent typing.
func (m *Model) requestClose(t *tab) tea.Cmd {
	return m.closeCard(nil, t)
}

func (m *Model) closeCard(s *daemonScope, t *tab) tea.Cmd {
	if t == nil {
		return nil
	}
	session := t.session
	close := func(m *Model) tea.Cmd { return m.closeTab(t) }
	if s != nil {
		session = "" // a parked handle has no meaning on the current connection
		close = func(m *Model) tea.Cmd { return m.closeParked(s, t) }
	}
	pending := t.sending || len(t.uncertain) > 0 || len(t.unsent) > 0 || t.creationID != ""
	for _, o := range t.operations {
		pending = pending || operationOutstanding(o)
	}
	if t.editor.Value() != "" || len(t.images) > 0 || pending {
		message := m.tr("The input has an unsent draft that will be lost. Close anyway?", "输入框中有未发送的草稿，关闭后草稿会丢失。确定关闭？")
		if pending {
			message = m.tr("Closing discards local copies of pending input and drafts; it does not cancel queued sends. Close anyway?", "关闭将丢弃待决输入和草稿的本地副本，不会取消排队发送。确定关闭？")
		}
		m.confirm(session, m.tr("Close session", "关闭会话"), message, close)
		return nil
	}
	return close(m)
}

// target describes a session for rename, archive or deletion, open or not.
type target struct {
	session, file, title, logicalID, deleteAll, cwd string
	nativeDelete, archived                          bool
	tabID                                           int // tab targeted when delete/hide started
}

func (t *tab) target() target {
	meta := t.meta()
	return target{nativeDelete: meta.NativeDelete, deleteAll: meta.DeleteAll, logicalID: t.logicalID, session: t.session, file: cmp.Or(meta.File, t.file), title: meta.Title, cwd: cmp.Or(meta.Cwd, t.cwd)}
}

func summaryTarget(s proto.SessionSummary, session, title string) target {
	return target{nativeDelete: s.NativeDelete, deleteAll: s.DeleteAll, logicalID: s.LogicalID, session: session, file: s.File, title: title, cwd: s.Cwd}
}

func (m *Model) worktreeKeepNote(cwd string) string {
	if cwd == "" || m.opts.Cwd == "" || filepath.Clean(cwd) == filepath.Clean(m.opts.Cwd) {
		return ""
	}
	return m.tr(" The Git worktree directory and files are kept.", " 不会删除对应 Git Worktree 及目录文件。")
}

func (m *Model) rename(tg target, name string) tea.Cmd {
	if tg.logicalID != "" {
		return m.call(request{method: proto.MethodSessionsRename, logicalID: tg.logicalID}, proto.SessionsRenameParams{LogicalID: tg.logicalID, Name: name})
	}
	return m.warn(m.tr("This session is not saved yet; it cannot be renamed", "该会话尚未保存，暂不能重命名"))
}

func (m *Model) remove(tg target) tea.Cmd {
	if tg.archived {
		// A concurrent restore must never turn this into a normal deletion.
		return m.call(request{method: proto.MethodSessionsDelete, action: actArchivedEdit, logicalID: tg.logicalID},
			proto.SessionsDeleteParams{ArchivedID: tg.logicalID, DeleteAll: tg.deleteAll})
	}
	params := proto.SessionsDeleteParams{File: tg.file}
	if tg.deleteAll != "" && tg.logicalID != "" {
		params = proto.SessionsDeleteParams{LogicalID: tg.logicalID, DeleteAll: tg.deleteAll}
		tg.file = ""
	} else if tg.file == "" && tg.nativeDelete && tg.logicalID != "" {
		params.LogicalID = tg.logicalID
	} else if tg.file == "" {
		return m.warn(m.tr("This session is not saved yet, so there is no history to delete; use /close to close it", "该会话尚未保存到磁盘，无可删除的历史；可用 /close 关闭"))
	}
	return m.call(request{method: proto.MethodSessionsDelete, deleteAll: params.DeleteAll != "", tab: tg.tabID, logicalID: tg.logicalID, file: tg.file, session: tg.session}, params)
}

func (m *Model) askRename(tg target) tea.Cmd {
	if tg.logicalID == "" {
		return m.rename(tg, "")
	}
	name := tg.title
	if t := m.byHandle(tg.session); t != nil {
		name = t.meta().Name
	}
	m.prompt("", m.tr("Rename session", "重命名会话"), "", name, func(m *Model, text string) tea.Cmd {
		return m.rename(tg, text)
	})
	return nil
}

func (m *Model) askArchive(tg target) tea.Cmd {
	if tg.logicalID == "" {
		return m.warn(m.tr("Only saved sessions can be archived", "只能归档已保存的会话"))
	}
	if t := m.byLogical(tg.logicalID); t != nil {
		tg.tabID = t.id
		tg.title = m.tabName(t)
	}
	title := cmp.Or(tg.title, m.tr("Untitled session", "未命名会话"))
	message := m.tr("Archive “%s” and keep its native history? Restore it under Archived in /resume.", "归档「%s」并保留原生历史？可在 /resume 的已归档中恢复。")
	return m.confirmArchive(tg.logicalID, tg.tabID, fmt.Sprintf(message, line(title))+m.worktreeKeepNote(tg.cwd))
}

func (m *Model) confirmArchive(id string, tabID int, message string) tea.Cmd {
	gen := m.generation
	m.confirm("", m.tr("Archive session", "归档会话"), message, func(m *Model) tea.Cmd {
		if gen != m.generation {
			return nil
		}
		return m.call(request{method: proto.MethodSessionsHide, logicalID: id, tab: tabID}, proto.LogicalRef{LogicalID: id})
	})
	return nil
}

func (m *Model) askDelete(tg target) tea.Cmd {
	if tg.archived && (tg.logicalID == "" || (tg.file == "" && !tg.nativeDelete && tg.deleteAll == "")) {
		return m.warn(m.tr("Permanent deletion is not supported for this session", "该会话不支持永久删除"))
	}
	if t := m.byLogical(tg.logicalID); t != nil {
		tg.tabID = t.id
	}
	if tg.logicalID != "" && tg.deleteAll != "" {
		gen := m.generation
		message := m.tr("Permanently delete all native histories for “%s”, including all spawned subthreads? This cannot be undone.", "永久删除「%s」的全部原生会话及派生的所有子线程？此操作不可撤销。")
		m.confirm("", m.tr("Delete all session history", "删除全部会话历史"), fmt.Sprintf(message, line(tg.title))+m.worktreeKeepNote(tg.cwd), func(m *Model) tea.Cmd {
			if gen != m.generation {
				return nil
			}
			return m.remove(tg)
		})
		return nil
	}
	if tg.logicalID != "" && tg.file == "" && !tg.nativeDelete {
		return m.askArchive(tg)
	}
	if tg.file == "" && !(tg.logicalID != "" && tg.nativeDelete) {
		return m.remove(tg)
	}
	title := cmp.Or(tg.title, baseName(tg.file))
	gen := m.generation
	m.confirm("", m.tr("Delete session", "删除会话"), fmt.Sprintf(m.tr("Permanently delete the history of \"%s\"? This cannot be undone.", "永久删除「%s」的历史记录？此操作不可撤销。"), line(title))+m.worktreeKeepNote(tg.cwd), func(m *Model) tea.Cmd {
		if gen != m.generation {
			return nil
		}
		return m.remove(tg)
	})
	return nil
}

// closedByDaemon drops a tab whose handle is gone for good (deleted, or an
// unsaved session stopped). Unsent typing is kept in a draft.
func (m *Model) closedByDaemon(t *tab) tea.Cmd {
	m.forgetActive(m.daemonKey(), t)
	m.detachInput(t)
	for id := range t.unsent {
		m.holdOperation(t, id)
	}
	if t.editor.Value() != "" || len(t.images) > 0 || len(t.uncertain) > 0 {
		t.session, t.file, t.logicalID, t.ready, t.subscribing = "", "", "", false, false
		t.localRoute, t.localThinking, t.switchOp = "", "", ""
		t.snapshot = proto.Snapshot{}
		m.syncOwner(t)
		t.dirty = true
		return m.warn(m.tr("The session was closed · the unsent draft is kept", "会话已关闭 · 未发送的草稿已保留"))
	}
	t.session = "" // gone: nothing to unsubscribe
	return m.closeTab(t)
}
