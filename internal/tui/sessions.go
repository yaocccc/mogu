package tui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"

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

// A history key is for indexing, not alias matching. Handles are temporary
// and never identify history across a daemon restart.
func historyKey(id, file string) string {
	if id != "" {
		return "logical:" + id
	}
	if file != "" {
		return filepath.Clean(file)
	}
	return ""
}

// Compare only within one daemon. Callers omit aliases they cannot trust
// (e.g. a watched handle or a failed import's path).
type sessionRef struct{ id, file, handle string }

type sessionMatch uint8

const (
	noMatch sessionMatch = iota
	aliasMatch
	logicalMatch
)

func (a sessionRef) match(b sessionRef) sessionMatch {
	if a.id != "" && b.id != "" {
		if a.id == b.id {
			return logicalMatch
		}
		return noMatch
	}
	if a.handle != "" && a.handle == b.handle || sameFile(a.file, b.file) {
		return aliasMatch
	}
	return noMatch
}

func (t *tab) matchesLive(r proto.SessionInfo) bool {
	ref := sessionRef{t.logicalID, t.file, t.session}
	return ref.match(sessionRef{r.LogicalID, r.File, r.Session}) != noMatch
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

// listedTabs excludes local editors and hidden sessions.
func (m *Model) listedTabs() []*tab {
	return slices.DeleteFunc(slices.Clone(m.tabs), func(t *tab) bool { return t.unlisted() || t.activeHidden || t.isChild() })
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

// New session uses one local editor per daemon. An in-flight creation
// already belongs to its own card, even before a handle exists.
func (m *Model) composer() *tab {
	if t := m.newEditor(); t != nil {
		return t
	}
	return m.addTab(m.opts.Cwd)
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
	file, session, cwd, logicalID, source, delegatedBy string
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
	} else {
		t.cancelPaste() // An OSC 52 reply may still be pending for the draft.
	}
	t.cwd, t.file, t.explicit, t.logicalID, t.source = cmp.Or(r.cwd, m.opts.Cwd), r.file, true, r.logicalID, r.source
	t.order = m.newOrder()
	if card := m.takeSummary(r); card != nil {
		t.order = card.order
	}
	m.resetView(t)
	t.delegatedBy = r.delegatedBy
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
	t.delegatedBy = ""
	t.draftSummary = nil // reusing an empty tab isn't a first send
	m.resetBinding(t)
	t.deferred, t.Viewport = nil, Viewport{follow: true}
	t.hasHistoryMarkers = false
	t.listTitle = titleSource{}
	t.snapshot, t.ready, t.subscribing = proto.Snapshot{}, false, false
	m.syncOwner(t)
	t.dirty = true
}

// Only --session and a new file-based fork import a file. Keep the path
// even on failure: this tab is not an empty draft and must not start a session.
func (m *Model) importFile(t *tab, file string) tea.Cmd {
	t.cancelPaste() // --session can reuse the startup draft before its OSC 52 reply.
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
	deleteParams                               *proto.SessionsDeleteParams
	tabID                                      int // tab targeted when delete/hide started
}

func associatedWorktree(project, cwd, delegatedBy string) string {
	if delegatedBy != "" || project == "" || project == cwd {
		return ""
	}
	return cwd
}

func (t *tab) target() target {
	meta := t.meta()
	return target{
		session: t.session, logicalID: t.logicalID, file: cmp.Or(meta.File, t.file), title: liveTitle(meta.SessionInfo),
		archived: t.activeHidden, nativeDelete: meta.NativeDelete, deleteAll: meta.DeleteAll,
		worktree: associatedWorktree(meta.ProjectCwd, meta.Cwd, meta.DelegatedBy),
	}
}

func summaryTarget(s proto.SessionSummary, session, title string) target {
	return target{
		session: session, logicalID: s.LogicalID, file: s.File, title: title,
		nativeDelete: s.NativeDelete, deleteAll: s.DeleteAll, worktree: associatedWorktree(s.ProjectCwd, s.Cwd, s.DelegatedBy),
	}
}

func (m *Model) rename(tg target, name string) tea.Cmd {
	if tg.logicalID != "" {
		return m.call(request{method: proto.MethodSessionsRename, logicalID: tg.logicalID}, proto.SessionsRenameParams{LogicalID: tg.logicalID, Name: name})
	}
	return m.warn(m.tr("This session is not saved yet; it cannot be renamed", "该会话尚未保存，暂不能重命名"))
}

func (tg target) confirmedSubagents() bool {
	return tg.deleteParams != nil && tg.deleteParams.DeleteSubagents != ""
}

// The preview and mutation must address the same session, even if a worktree
// checkbox changes. Never send a delete request to discover the options.
func (m *Model) previewDelete(tg target, title, message string) tea.Cmd {
	var params proto.SessionsDeleteParams
	switch {
	case tg.archived:
		// A concurrent restore must never turn this into a normal deletion.
		params.ArchivedID, params.DeleteAll = tg.logicalID, tg.deleteAll
	case tg.logicalID != "" && (tg.deleteAll != "" || tg.worktree != "" || tg.file == "" && tg.nativeDelete):
		// A path alone could identify a different session by the time deletion runs.
		params.LogicalID, params.DeleteAll = tg.logicalID, tg.deleteAll
	case tg.file != "":
		params.File = tg.file
	default:
		return m.warn(m.tr("This session is not saved yet, so there is no history to delete", "该会话尚未保存到磁盘，无可删除的历史"))
	}
	if m.conn == nil {
		return m.warn(m.tr("Not connected to the daemon · request not sent", "未连接 daemon · 请求未发送"))
	}
	tg.deleteParams = &params
	p := m.push(newPopup(kindText, title))
	p.tag, p.message = "deleteOptions", m.tr("Checking deletion options…", "正在查询删除选项…")
	return m.call(request{method: proto.MethodSessionsDeletePreview, deletion: &tg, deletePreview: p, draft: message}, params)
}

func (m *Model) remove(tg target, params proto.SessionsDeleteParams) tea.Cmd {
	tg.deleteParams = &params
	r := request{method: proto.MethodSessionsDelete, logicalID: tg.logicalID, cwd: params.RemoveWorktree, deletion: &tg}
	if tg.archived {
		r.action = actArchivedEdit
	} else {
		r.tab, r.file, r.session = tg.tabID, params.File, tg.session
	}
	return m.call(r, params)
}

func (m *Model) deleteOptions(p *popup, tg target, message string, group proto.SessionsDeletePreviewResult) {
	n, trees := group.SubagentCount, group.SubagentWorktreeCount
	if trees < 0 || trees > n || (n > 0) != (group.DeleteSubagents != "") {
		m.pop(p)
		m.warn(m.tr("Could not verify the deletion scope.", "无法核实删除范围。"))
		return
	}
	gen := m.generation
	parent := false
	p.kind, p.message = kindConfirm, message
	if n > 0 {
		p.message += "\n" + m.tr(
			fmt.Sprintf("Also delete %d %s, including archived history and native subthreads.", n, render.Variant(n == 1, "subagent", "subagents")),
			fmt.Sprintf("同时删除 %d 个子会话（含已归档会话和原生子线程）。", n),
		)
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		if gen != m.generation || o.value != "yes" {
			return nil
		}
		params := *tg.deleteParams
		params.DeleteSubagents = group.DeleteSubagents
		if parent {
			params.RemoveWorktree = tg.worktree
		}
		return m.remove(tg, params)
	}
	refresh := func() {
		p.options = p.options[:0]
		if tg.worktree != "" {
			p.options = append(p.options, option{
				label:  render.Variant(parent, "[x] ", "[ ] ") + m.tr("Delete worktree", "删除工作树"),
				detail: line(tg.worktree), value: "parent",
			})
		}
		p.warning = ""
		if trees > 0 {
			p.warning = m.tr(
				fmt.Sprintf("Also delete %d subagent %s used exclusively by these sessions. Uncommitted changes and untracked files will be lost. Git branches stay.", trees, render.Variant(trees == 1, "worktree", "worktrees")),
				fmt.Sprintf("同时删除 %d 个子会话工作树（独占）。\n未提交的修改和未跟踪文件会丢失，保留 Git 分支。", trees),
			)
		} else if parent {
			p.warning = m.tr("Uncommitted changes and untracked files in this worktree will be lost. The Git branch stays.", "删除工作树会丢失未提交的修改和未跟踪文件，保留 Git 分支。")
		}
		p.options = append(p.options,
			option{label: m.tr("Cancel", "取消"), value: "no"},
			option{label: m.tr("Delete", "删除"), value: "yes", disabled: p.warning != "" || n > 0})
		p.messageTop = 0
	}
	p.toggle = func(value string) bool {
		if value != "parent" {
			return false
		}
		parent = !parent
		refresh()
		return true
	}
	refresh()
	p.selectValue("no")
}

func (m *Model) askRename(tg target) tea.Cmd {
	if tg.logicalID == "" {
		return m.rename(tg, "")
	}
	name := tg.title
	if t := m.byHandle(tg.session); t != nil {
		meta := t.meta()
		name = cmp.Or(meta.IndexName, meta.NativeName)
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
	title := m.tr("Delete session?", "删除会话？")
	message := m.tr("Permanently delete the history of “%s”.", "永久删除「%s」的历史记录。")
	if tg.logicalID != "" && tg.deleteAll != "" {
		title = m.tr("Delete all session history?", "删除全部会话历史？")
		message = m.tr("Permanently delete all native histories for “%s”, including all spawned subthreads.", "永久删除「%s」的全部原生会话及派生的所有子线程。")
	} else if tg.file == "" && !tg.nativeDelete && tg.logicalID != "" {
		return m.askArchive(tg)
	}
	message = fmt.Sprintf(message, line(cmp.Or(tg.title, baseName(tg.file)))) +
		m.tr(" This cannot be undone.", "此操作不可撤销。")
	return m.previewDelete(tg, title, message)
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
		t.delegatedBy = ""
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
