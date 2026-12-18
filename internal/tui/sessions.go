package tui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"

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

func (m *Model) byFile(file string) *tab {
	return firstMatch(m.tabs, func(t *tab) bool { return sameFile(t.file, file) })
}

// addTab appends a local draft tab in cwd.
func (m *Model) addTab(cwd string) *tab {
	t := m.allocTab(cwd)
	m.tabs = append(m.tabs, t)
	return t
}

func (m *Model) allocTab(cwd string) *tab {
	m.nextID++
	t := newTab()
	t.id, t.cwd = m.nextID, cwd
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
	t.deferred, t.historyFailed = nil, nil
	t.ready = false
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
		m.closeImage()
		m.dismissPluginPanel(m.cur)
		m.cur.deferred = nil
		if m.cur.historyTail != nil {
			m.cur.historyTail, m.cur.dirty = nil, true
		}
	}
	m.cur = t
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
	if !m.routes || t != m.cur || m.conn == nil || !t.ready || t.session == "" {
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

// newDraft is New session: no request, no Pi, no file. An existing draft is
// reused (pi-goui's open("")); the first send creates the session.
func (m *Model) newDraft() tea.Cmd {
	if m.workspace != nil {
		return m.inWorkspace(false, m.newDraft)
	}
	t := firstMatch(m.tabs, (*tab).draftOnly)
	if t == nil {
		t = m.addTab(m.opts.Cwd)
	}
	if t.unlisted() {
		t.order = m.newOrder()
	}
	t.cwd, t.explicit = m.opts.Cwd, true
	return m.activate(t)
}

// recentTarget is a RECENTS row: a saved file, or a running session that
// has none yet.
type recentTarget struct {
	file, session, cwd, logicalID string
}

// openRecent focuses the tab already showing the session, else reuses an
// empty startup draft (pi-goui's openRecent) or adds a tab, then attaches.
func (m *Model) openRecent(r recentTarget) tea.Cmd {
	return m.openTarget(r, true)
}

func (m *Model) openTarget(r recentTarget, focus bool) tea.Cmd {
	t := m.byLogical(r.logicalID)
	if r.logicalID == "" {
		t = m.byFile(r.file)
		if m.logical && t != nil && t.logicalID != "" {
			t = nil
		}
	}
	if t == nil {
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
	delete(m.closedLive, cmp.Or(historyKey(r.logicalID, r.file), r.session))
	m.saveTab(t, 0)
	m.resetView(t)
	if !focus {
		t.session = r.session
		return m.subscribe(t)
	}
	if r.session != "" && r.file == "" {
		t.session = r.session
		return m.activate(t)
	}
	cmd := m.activate(t)
	return tea.Batch(cmd, m.reopen(t))
}

// Forget commands and presentation data tied to a previous binding.
func (m *Model) resetBinding(t *tab) {
	m.dismissPluginPanel(t)
	t.historyTail = nil
	t.inlineDialog = inlineDialog{}
	t.preview, t.commands = nil, nil
	t.commandsLoaded, t.commandsLoading = false, false
	t.assistantStats = nil
	t.forking = false // a reply for the previous session is dropped
}

// resetView forgets the previous session's snapshot when a tab is rebound.
func (m *Model) resetView(t *tab) {
	m.resetBinding(t)
	t.deferred, t.historyAnchor, t.historyPadding = nil, nil, 0
	t.listTitle = ""
	t.snapshot, t.ready, t.subscribing = proto.Snapshot{}, false, false
	t.offset, t.follow, t.dirty, t.phase = 0, true, true, ""
}

// Follow only the submitting tab. Keep its editor, attachments and receipts,
// but start with a clean transcript, stop target, dialogs and model catalog.
func (m *Model) switchNative(t *tab, target string) tea.Cmd {
	if target == "" || target == t.logicalID || m.byLogical(target) != nil {
		return nil
	}
	if t.session != "" {
		m.dropModals(func(p *popup) bool { return p.session == t.session })
	}
	if m.sel.tab == t.id {
		m.sel = mouseSelection{}
	}
	*t = tab{
		id: t.id, order: t.order, cachedID: t.cachedID, cwd: t.cwd, explicit: true, logicalID: target, oldSession: t.session, switchOp: t.switchOp,
		editor: t.editor, images: t.images, pasting: t.pasting, pasteGen: t.pasteGen,
		localRoute: t.localRoute, localThinking: t.localThinking,
		operations: t.operations, latest: t.latest, unsent: t.unsent, uncertain: t.uncertain,
		thinking: t.thinking, expanded: t.expanded, folds: map[string]bool{}, follow: true, dirty: true, recall: -1,
	}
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

// reopen binds a tab to a handle for its file (session.open is idempotent
// per file, so every client shares one handle).
func (m *Model) reopen(t *tab) tea.Cmd {
	return m.reopenFor(t, "")
}

func (m *Model) reopenFor(t *tab, action string) tea.Cmd {
	if t.opening || m.conn == nil || (t.logicalID == "" && t.file == "") || (t.logicalID != "" && !m.logical) {
		return nil
	}
	// A logical identity always takes precedence over the Pi file.
	var file string
	if t.logicalID == "" {
		file = t.file
	}
	t.opening = true
	return m.call(request{method: proto.MethodSessionOpen, tab: t.id, logicalID: t.logicalID, file: file, action: action}, proto.SessionOpenParams{LogicalID: t.logicalID, File: file})
}

// lost handles a handle the daemon no longer knows (reclaimed cold handle,
// daemon restart): reopen by file, or keep the tab as a draft.
func (m *Model) lost(t *tab) tea.Cmd {
	cmd := m.lostQuiet(t)
	if t.file != "" || t.logicalID != "" {
		return cmd
	}
	return m.warn(m.tr("The session no longer runs on the daemon and was never saved; kept as a draft", "会话已不在 daemon 上运行且尚未保存，已保留为草稿"))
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
// background; the daemon stops an idle Pi once no client is attached.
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
	rememberClosed(&m.closedLive, cmp.Or(historyKey(t.logicalID, t.file), t.session), status)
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
	session, file, title, logicalID, deleteAll string
	nativeDelete, archived                     bool
	tabID                                      int // tab targeted when delete/hide started
}

func (t *tab) target() target {
	meta := t.meta()
	return target{nativeDelete: meta.NativeDelete, deleteAll: meta.DeleteAll, logicalID: t.logicalID, session: t.session, file: cmp.Or(meta.File, t.file), title: meta.Title}
}

func summaryTarget(s proto.SessionSummary, session, title string) target {
	return target{nativeDelete: s.NativeDelete, deleteAll: s.DeleteAll, logicalID: s.LogicalID, session: session, file: s.File, title: title}
}

func (m *Model) rename(tg target, name string) tea.Cmd {
	if m.logical && tg.logicalID != "" {
		return m.call(request{method: proto.MethodSessionsRename, logicalID: tg.logicalID}, proto.SessionsRenameParams{LogicalID: tg.logicalID, Name: name})
	}
	if tg.file == "" {
		return m.warn(m.tr("This session is not saved yet (the file appears after the first message); it cannot be renamed", "该会话尚未保存到磁盘（发送第一条消息后才有会话文件），暂不能重命名"))
	}
	return m.call(request{method: proto.MethodSessionsRename, file: tg.file, session: tg.session}, proto.SessionsRenameParams{File: tg.file, Name: name})
}

func (m *Model) remove(tg target, force bool) tea.Cmd {
	if tg.archived {
		// A concurrent restore must never turn this into a normal deletion.
		return m.call(request{method: proto.MethodSessionsDelete, action: actArchivedEdit, logicalID: tg.logicalID},
			proto.SessionsDeleteParams{ArchivedID: tg.logicalID, DeleteAll: tg.deleteAll})
	}
	params := proto.SessionsDeleteParams{File: tg.file, Force: force}
	if tg.deleteAll != "" && m.logical && tg.logicalID != "" {
		params = proto.SessionsDeleteParams{LogicalID: tg.logicalID, DeleteAll: tg.deleteAll}
		tg.file = ""
	} else if tg.file == "" && m.logical && tg.nativeDelete && tg.logicalID != "" {
		params.LogicalID = tg.logicalID
	} else if tg.file == "" {
		return m.warn(m.tr("This session is not saved yet, so there is no history to delete; use /close to close it", "该会话尚未保存到磁盘，无可删除的历史；可用 /close 关闭"))
	}
	return m.call(request{method: proto.MethodSessionsDelete, deleteAll: params.DeleteAll != "", tab: tg.tabID, logicalID: tg.logicalID, file: tg.file, session: tg.session, force: force}, params)
}

func (m *Model) askRename(tg target) tea.Cmd {
	if tg.file == "" && tg.logicalID == "" {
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
	if !m.logical {
		return m.warn(m.tr("This daemon does not support archiving", "当前 daemon 不支持归档"))
	}
	if tg.logicalID == "" {
		return m.warn(m.tr("Only saved sessions can be archived", "只能归档已保存的会话"))
	}
	if t := m.byLogical(tg.logicalID); t != nil {
		tg.tabID = t.id
		tg.title = m.tabName(t)
	}
	title := cmp.Or(tg.title, m.tr("Untitled session", "未命名会话"))
	message := m.tr("Archive “%s” and keep its native history? Restore it under Archived in /resume.", "归档「%s」并保留原生历史？可在 /resume 的已归档中恢复。")
	return m.confirmArchive(tg.logicalID, tg.tabID, fmt.Sprintf(message, line(title)))
}

func (m *Model) confirmArchive(id string, tabID int, message string) tea.Cmd {
	gen := m.generation
	m.confirm("", m.tr("Archive session", "归档会话"), message, func(m *Model) tea.Cmd {
		if gen != m.generation || !m.logical {
			return nil
		}
		return m.call(request{method: proto.MethodSessionsHide, logicalID: id, tab: tabID}, proto.LogicalRef{LogicalID: id})
	})
	return nil
}

func (m *Model) askDelete(tg target) tea.Cmd {
	if tg.archived && (!m.logical || tg.logicalID == "" || (tg.file == "" && !tg.nativeDelete && tg.deleteAll == "")) {
		return m.warn(m.tr("Permanent deletion is not supported for this session", "该会话不支持永久删除"))
	}
	if t := m.byLogical(tg.logicalID); t != nil {
		tg.tabID = t.id
	}
	if m.logical && tg.logicalID != "" && tg.deleteAll != "" {
		gen := m.generation
		message := m.tr("Permanently delete all native histories for “%s”, including all Codex-spawned subthreads? This cannot be undone.", "永久删除「%s」的全部原生会话及 Codex 派生的所有子线程？此操作不可撤销。")
		m.confirm("", m.tr("Delete all session history", "删除全部会话历史"), fmt.Sprintf(message, line(tg.title)), func(m *Model) tea.Cmd {
			if gen != m.generation || !m.logical {
				return nil
			}
			return m.remove(tg, false)
		})
		return nil
	}
	if m.logical && tg.logicalID != "" && tg.file == "" && !tg.nativeDelete {
		return m.askArchive(tg)
	}
	if tg.file == "" && !(m.logical && tg.logicalID != "" && tg.nativeDelete) {
		return m.remove(tg, false)
	}
	title := cmp.Or(tg.title, baseName(tg.file))
	gen := m.generation
	m.confirm("", m.tr("Delete session", "删除会话"), fmt.Sprintf(m.tr("Permanently delete the history of \"%s\"? This cannot be undone.", "永久删除「%s」的历史记录？此操作不可撤销。"), line(title)), func(m *Model) tea.Cmd {
		if gen != m.generation || (tg.archived && !m.logical) {
			return nil
		}
		return m.remove(tg, false)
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
		t.dirty = true
		return m.warn(m.tr("The session was closed · the unsent draft is kept", "会话已关闭 · 未发送的草稿已保留"))
	}
	t.session = "" // gone: nothing to unsubscribe
	return m.closeTab(t)
}
