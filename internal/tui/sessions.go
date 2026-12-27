package tui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// The open tabs are the client's own (proto "Ownership of state"): opening a
// recent session adds or reuses a tab and subscribes to the daemon handle;
// removing a tab unsubscribes. Several clients subscribed to one running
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
	t.id, t.cwd = m.nextID, cwd
	return t
}

// listedTabs excludes local editors and hidden sessions.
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
		// it reachable without replacing New.
		if m.cur.slashInput && m.cur.unlisted() && !m.cur.empty() {
			m.cur.explicit = true
		}
		m.dismissWorktree()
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
	if m.toast.tabID != 0 && m.toast.tabID != t.id {
		m.toast = toast{}
	}
	if n := t.draftNotice; n != nil {
		m.notifyDraft(t, n.level, n.text)
	}
	t.unread = false
	m.sideFocus = false
	m.syncInspector() // the inspector belongs to the previous tab
	m.dropModals(func(p *popup) bool { return p.session != "" && p.session != t.session })
	m.syncDialogs()
	if t.session != "" && !t.ready {
		return m.subscribe(t)
	}
	if t.draftOnly() && m.conn != nil && m.git.cwd != t.cwd && (t.projectCwd != "" || m.git.cwd != "") {
		return m.refreshDraftContext()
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
	if t.footer.loading || t.nextBackend != "" && t.nextBackend != t.routeOwner() {
		return nil
	}
	// A preview can identify the model but cannot certify live thinking levels.
	if meta.Phase == proto.PhaseLive && (t.nextID() != "" || meta.Model.ID != "") {
		if t.footer.modelsFor != t.session {
			return m.fetchFooterModels(t)
		}
		if t.nextID() == "" && t.footer.modelsFor == t.session {
			return nil
		}
	}
	if t.nextID() == "" {
		// Imported history can inherit an exact native model match.
		if meta.Model.ID != "" && meta.Source != "" && m.previews[t.cwd] == nil {
			return m.requestPreview(t.cwd)
		}
		return nil
	}
	if _, ok := routeByID(m.routeRows(t), t.nextID()); ok || t.footer.previewing {
		return nil
	}
	if t.offline() {
		return m.fallbackRoutePreview(t)
	}
	return m.fetchFooterModels(t)
}

// New and Home share one local editor per daemon. An in-flight creation
// already belongs to its own card, even before a handle exists.
func (m *Model) composer() *tab {
	if t := m.newEditor(); t != nil {
		return t
	}
	return m.addTab(m.opts.Cwd)
}

func (m *Model) goHome() tea.Cmd {
	if m.workspace != nil {
		return m.inWorkspace(false, m.goHome)
	}
	// The workspace may already be restored while its dial is still pending.
	m.afterConnect = nil
	t := m.composer()
	cmd := m.activate(t)
	// An earlier clipboard read must not edit a now-hidden draft, even
	// when navigation returned to the same tab.
	m.dismissWorktree()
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
	if !strings.HasPrefix(text, "/") || t.editor.Value() == "" && len(t.images) == 0 {
		return nil
	}
	project := t.draftProject()
	next := firstMatch(m.tabs, func(other *tab) bool { return other.slashInput && other.empty() })
	if next == nil {
		next = m.addTab(project)
		next.slashInput = true
	}
	next.setDraftTarget(project, project)
	return m.activate(next)
}

// newDraft is New session: no request, no backend, no file. An existing draft is
// reused; the first send creates the session.
func (m *Model) newDraft() tea.Cmd {
	if m.workspace != nil {
		return m.inWorkspace(false, m.newDraft)
	}
	m.afterConnect = nil
	return m.activate(m.composer())
}

// A history row is identified by logical ID or a live handle. The file
// is display metadata, not a durable identity.
type recentTarget struct {
	file, session, cwd, logicalID, source string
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
	t.cwd, t.file, t.explicit, t.logicalID, t.source = cmp.Or(r.cwd, m.opts.Cwd), r.file, true, r.logicalID, r.source
	t.order = m.newOrder()
	if card := m.takeSummary(r); card != nil {
		t.order = card.order
	}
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
	t.removeEchoes(func(e *echo) bool { return e.run != "" })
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
	t.hasHistoryMarkers = false
	t.listTitle = ""
	t.snapshot, t.ready, t.subscribing = proto.Snapshot{}, false, false
	m.syncOwner(t)
	t.dirty = true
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

// cycle follows the displayed session order, including unopened history.
func (m *Model) cycle(d int) tea.Cmd {
	rows := m.sidebarSessions()
	if len(rows) == 0 {
		return nil
	}
	n := slices.IndexFunc(rows, func(i sideItem) bool { return i.row.Selected })
	if n < 0 && d < 0 {
		n = 0
	}
	return m.selectSide(rows[(n+d+len(rows))%len(rows)])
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
		cmd = m.call(request{method: proto.MethodSessionUnsubscribe, session: t.session, tab: t.id}, proto.SessionRef{Session: t.session})
	}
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
	return cmd
}

func (t *tab) pendingInput() bool {
	// A retained copy for late non-delivery is not an in-flight send.
	if t.sending || t.sendingOp != "" || len(t.unsent) > 0 {
		return true
	}
	for id, o := range t.operations {
		if _, held := t.uncertain[id]; !held && operationOutstanding(o) && !operationUnknown(o) {
			return true
		}
	}
	return false
}

func (t *tab) hasLocalInput() bool {
	return t.summary == nil && (t.editor.Value() != "" || len(t.images) > 0 || t.pendingInput() || len(t.uncertain) > 0)
}

// An archive or duplicate open may retire a tab while input is still pending.
func (m *Model) requestRemoval(t *tab) tea.Cmd {
	if !t.hasLocalInput() {
		return m.closeTab(t)
	}
	message := m.tr("Discard the unsent draft?", "确定丢弃未发送的草稿？")
	if t.pendingInput() || len(t.uncertain) > 0 {
		message = m.tr("Discard local copies of pending input and drafts? This does not stop delivery.", "确定丢弃待决输入和草稿的本地副本？这不会停止发送。")
	}
	m.confirm(t.session, m.tr("Discard input", "丢弃输入"), message, func(m *Model) tea.Cmd { return m.closeTab(t) })
	return nil
}

// Exiting affects every editor, including those on parked daemons.
func (m *Model) requestExit() tea.Cmd {
	unsent := slices.ContainsFunc(m.tabs, (*tab).hasLocalInput)
	for _, s := range m.parked {
		unsent = unsent || slices.ContainsFunc(s.tabs, (*tab).hasLocalInput)
	}
	if !unsent {
		return m.quit()
	}
	m.confirm("", m.tr("Quit client", "退出客户端"), m.tr(
		"Quitting discards unsent drafts and local copies of pending input. Delivery continues. Quit anyway?",
		"退出将丢弃未发送的草稿和待决输入的本地副本，不会停止发送。确定退出？"), (*Model).quit)
	return nil
}

// target describes a session for rename, archive or deletion, open or not.
type target struct {
	session, file, title, logicalID, deleteAll string
	worktree                                   string
	nativeDelete, archived                     bool
	tabID                                      int // tab targeted when delete/hide started
}

func associatedWorktree(project, cwd string) string {
	if project == "" || project == cwd {
		return ""
	}
	return cwd
}

func (t *tab) target() target {
	meta := t.meta()
	return target{
		session: t.session, logicalID: t.logicalID, file: cmp.Or(meta.File, t.file), title: meta.Title,
		archived: t.activeHidden, nativeDelete: meta.NativeDelete, deleteAll: meta.DeleteAll,
		worktree: associatedWorktree(meta.ProjectCwd, meta.Cwd),
	}
}

func summaryTarget(s proto.SessionSummary, session, title string) target {
	return target{
		session: session, logicalID: s.LogicalID, file: s.File, title: title,
		nativeDelete: s.NativeDelete, deleteAll: s.DeleteAll, worktree: associatedWorktree(s.ProjectCwd, s.Cwd),
	}
}

func (m *Model) rename(tg target, name string) tea.Cmd {
	if tg.logicalID != "" {
		return m.call(request{method: proto.MethodSessionsRename, logicalID: tg.logicalID}, proto.SessionsRenameParams{LogicalID: tg.logicalID, Name: name})
	}
	return m.warn(m.tr("This session is not saved yet; it cannot be renamed", "该会话尚未保存，暂不能重命名"))
}

func (m *Model) remove(tg target, worktree string) tea.Cmd {
	if tg.archived {
		// A concurrent restore must never turn this into a normal deletion.
		return m.call(request{method: proto.MethodSessionsDelete, action: actArchivedEdit, logicalID: tg.logicalID, cwd: worktree},
			proto.SessionsDeleteParams{ArchivedID: tg.logicalID, DeleteAll: tg.deleteAll, RemoveWorktree: worktree})
	}
	params := proto.SessionsDeleteParams{RemoveWorktree: worktree}
	switch {
	case tg.logicalID != "" && (tg.deleteAll != "" || worktree != "" || tg.file == "" && tg.nativeDelete):
		// A path alone could identify a different session after the undo window.
		params.LogicalID, params.DeleteAll = tg.logicalID, tg.deleteAll
	case tg.file != "":
		params.File = tg.file
	default:
		return m.warn(m.tr("This session is not saved yet, so there is no history to delete", "该会话尚未保存到磁盘，无可删除的历史"))
	}
	return m.call(request{
		method: proto.MethodSessionsDelete, cwd: worktree, deleteAll: params.DeleteAll != "",
		tab: tg.tabID, logicalID: tg.logicalID, file: params.File, session: tg.session,
	}, params)
}

func (m *Model) askRename(tg target) tea.Cmd {
	if tg.logicalID == "" {
		return m.rename(tg, "")
	}
	name := tg.title
	if t := m.byHandle(tg.session); t != nil {
		name = t.meta().Name
	}
	m.prompt("", m.tr("Rename session", "重命名会话"), "", render.Clean(name), func(m *Model, text string) tea.Cmd {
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
	return m.confirmArchive(tg.logicalID, tg.tabID, fmt.Sprintf(message, line(title)))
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
	title := m.tr("Delete session", "删除会话")
	message := m.tr("Permanently delete the history of \"%s\"?", "永久删除「%s」的历史记录？")
	if tg.logicalID != "" && tg.deleteAll != "" {
		title = m.tr("Delete all session history", "删除全部会话历史")
		message = m.tr("Permanently delete all native histories for “%s”, including all spawned subthreads?", "永久删除「%s」的全部原生会话及派生的所有子线程？")
	} else if tg.file == "" && !tg.nativeDelete && tg.logicalID != "" {
		return m.askArchive(tg)
	} else if tg.file == "" && tg.logicalID == "" {
		return m.remove(tg, "")
	}
	message = fmt.Sprintf(message, line(cmp.Or(tg.title, baseName(tg.file)))) +
		m.tr(" After 3 seconds this cannot be undone.", "3 秒后此操作不可撤销。")
	gen := m.generation
	start := func(m *Model, worktree string) tea.Cmd {
		if gen != m.generation || m.findPopup("undoDelete") != nil {
			return nil
		}
		d := &pendingDelete{target: tg, gen: gen, removeWorktree: worktree}
		p := newPopup(kindList, m.tr("Deleting session in 3 seconds", "3 秒后删除会话"))
		if worktree != "" {
			p.title = m.tr("Deleting session and worktree in 3 seconds", "3 秒后删除会话和工作树")
		}
		p.tag, p.stash = "undoDelete", d
		p.options = []option{{label: m.tr("Undo", "撤销")}}
		p.help = m.popupConfirmKey() + " / " + m.keyLabel("tui.select.cancel") + m.tr(" undo", " 撤销")
		p.choose = func(*Model, option) tea.Cmd { return nil }
		m.push(p)
		return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return d })
	}
	if tg.worktree == "" {
		m.confirm("", title, message, func(m *Model) tea.Cmd { return start(m, "") })
		return nil
	}
	p := newPopup(kindList, title)
	p.tag = "deleteWorktree"
	p.message = message + "\n" + line("“"+tg.worktree+"”") + "\n" + m.tr(
		"Removing the worktree discards uncommitted changes and untracked files. The branch is kept.",
		"删除工作树会丢弃未提交的修改和未跟踪文件，保留分支。")
	p.options = []option{
		{label: m.tr("Cancel", "取消")},
		{label: m.tr("Delete session only", "仅删除会话"), value: "session"},
		{label: m.tr("Delete session and worktree", "连同工作树删除"), value: "worktree"},
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		switch o.value {
		case "session":
			return start(m, "")
		case "worktree":
			return start(m, tg.worktree)
		}
		return nil
	}
	m.push(p)
	return nil
}

// The undo popup owns the pending delete. Closing it invalidates its timer.
type pendingDelete struct {
	target
	gen            uint64
	removeWorktree string
}

func (m *Model) deleting(logicalID, file string) bool {
	if p := m.top(); p != nil {
		if d, ok := p.stash.(*pendingDelete); ok {
			if logicalID != "" && d.logicalID != "" {
				return logicalID == d.logicalID
			}
			return sameFile(file, d.file)
		}
	}
	return false
}

// closedByDaemon drops a tab whose handle is gone for good (deleted, or an
// unsaved session stopped). Unsent typing is kept in a draft.
func (m *Model) closedByDaemon(t *tab) tea.Cmd {
	before := m.toast
	m.detachInput(t)
	for id := range t.unsent {
		m.holdOperation(t, id)
	}
	if t.editor.Value() != "" || len(t.images) > 0 || len(t.uncertain) > 0 {
		t.session, t.file, t.logicalID, t.ready, t.subscribing = "", "", "", false, false
		t.nextBackend, t.nextRouteID, t.nextThinking, t.unpublishedID = "", "", "", ""
		t.snapshot = proto.Snapshot{}
		m.syncOwner(t)
		t.dirty = true
		if m.toast != before {
			return nil // keep the delivery warning from detachInput
		}
		return m.warn(m.tr("The session was closed · the unsent draft is kept", "会话已关闭 · 未发送的草稿已保留"))
	}
	t.session = "" // gone: nothing to unsubscribe
	return m.closeTab(t)
}
