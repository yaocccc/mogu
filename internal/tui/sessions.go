package tui

import (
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

func (m *Model) runningInfo(id string) (proto.SessionInfo, bool) {
	i := slices.IndexFunc(m.running, func(s proto.SessionInfo) bool { return s.Session == id })
	if i < 0 {
		return proto.SessionInfo{}, false
	}
	return m.running[i], true
}

func (m *Model) byID(id int) *tab {
	for _, t := range m.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

// byHandle finds the tab bound to a daemon handle.
func (m *Model) byHandle(h string) *tab {
	if h == "" {
		return nil
	}
	for _, t := range m.tabs {
		if t.session == h {
			return t
		}
	}
	return nil
}

func sameFile(a, b string) bool { return a != "" && b != "" && filepath.Clean(a) == filepath.Clean(b) }

func (m *Model) byFile(f string) *tab {
	for _, t := range m.tabs {
		if sameFile(t.file, f) {
			return t
		}
	}
	return nil
}

// addTab appends a local draft tab in cwd.
func (m *Model) addTab(cwd string) *tab {
	m.nextID++
	t := newTab()
	t.id, t.cwd = m.nextID, cwd
	m.tabs = append(m.tabs, t)
	return t
}

// listedTabs are the open cards: every tab except the unlisted startup draft.
func (m *Model) listedTabs() []*tab {
	var out []*tab
	for _, t := range m.tabs {
		if !t.unlisted() {
			out = append(out, t)
		}
	}
	return out
}

func (m *Model) subscribe(t *tab) tea.Cmd {
	if t == nil || t.session == "" || t.subscribing || m.conn == nil {
		return nil
	}
	t.historyRead = nil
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
		m.cur.historyRead = nil
	}
	m.cur = t
	t.unread = false
	m.sideFocus = false
	m.syncInspector() // the inspector belongs to the previous tab
	m.dropModals(func(p *popup) bool { return p.session != "" && p.session != t.session })
	m.syncDialogs()
	if t.session != "" && !t.ready {
		return m.subscribe(t)
	}
	return m.loadCommands(t)
}

// newDraft is New session: no request, no Pi, no file. An existing draft is
// reused (pi-goui's open("")); the first send creates the session.
func (m *Model) newDraft() tea.Cmd {
	for _, t := range m.tabs {
		if t.draftOnly() {
			t.explicit = true
			t.cwd = m.opts.Cwd
			return m.activate(t)
		}
	}
	t := m.addTab(m.opts.Cwd)
	t.explicit = true
	return m.activate(t)
}

// recentTarget is a RECENTS row: a saved file, or a running session that
// has none yet.
type recentTarget struct {
	file, session, cwd string
}

// openRecent focuses the tab already showing the session, else reuses an
// empty startup draft (pi-goui's openRecent) or adds a tab, then attaches.
func (m *Model) openRecent(r recentTarget) tea.Cmd {
	if t := m.byFile(r.file); t != nil {
		return m.activate(t)
	}
	if t := m.byHandle(r.session); t != nil {
		return m.activate(t)
	}
	t := m.cur
	if !t.empty() {
		t = m.addTab(r.cwd)
	}
	t.cwd, t.file, t.explicit = r.cwd, r.file, true
	if t.cwd == "" {
		t.cwd = m.opts.Cwd
	}
	m.resetView(t)
	if r.session != "" && r.file == "" {
		t.session = r.session
		return m.activate(t)
	}
	cmd := m.activate(t)
	return tea.Batch(cmd, m.reopen(t))
}

// resetView forgets the previous session's snapshot when a tab is rebound.
func (m *Model) resetView(t *tab) {
	t.historyRead, t.historyAnchor, t.historyPadding = nil, nil, 0
	t.snapshot, t.ready, t.subscribing = proto.Snapshot{}, false, false
	t.preview, t.commands, t.commandsLoaded, t.commandsLoading = nil, nil, false, false
	t.offset, t.follow, t.dirty, t.phase = 0, true, true, ""
	t.assistantStats, t.planKey, t.planHidden = nil, "", false
	t.forking = false // a reply for the previous session is dropped
}

// reopen binds a tab to a handle for its file (session.open is idempotent
// per file, so every client shares one handle).
func (m *Model) reopen(t *tab) tea.Cmd {
	if t.file == "" || t.opening || m.conn == nil {
		return nil
	}
	t.opening = true
	return m.call(request{method: proto.MethodSessionOpen, tab: t.id, file: t.file}, proto.SessionOpenParams{File: t.file})
}

// lost handles a handle the daemon no longer knows (reclaimed cold handle,
// daemon restart): reopen by file, or keep the tab as a draft.
func (m *Model) lost(t *tab) tea.Cmd {
	t.session, t.ready, t.subscribing = "", false, false
	t.dirty = true
	if t.file != "" {
		return m.reopen(t)
	}
	if t.echo != nil {
		t.restoreDraft(t.echo.draft, t.echo.images)
		t.echo = nil
	}
	t.sending = false
	t.snapshot = proto.Snapshot{}
	m.warn(m.tr("The session no longer runs on the daemon and was never saved; kept as a draft", "会话已不在 daemon 上运行且尚未保存，已保留为草稿"))
	return nil
}

// cycle moves between the open cards.
func (m *Model) cycle(d int) tea.Cmd {
	list := m.listedTabs()
	n := len(list)
	if n == 0 {
		return nil
	}
	i := slices.Index(list, m.cur)
	if i < 0 && d < 0 {
		i = 0
	}
	return m.activate(list[((i+d)%n+n)%n])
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
	return cmd
}

// requestClose asks before discarding unsent typing.
func (m *Model) requestClose(t *tab) tea.Cmd {
	if t == nil {
		return nil
	}
	if t.editor.Value() != "" {
		m.confirm(t.session, m.tr("Close session", "关闭会话"), m.tr("The input has an unsent draft that will be lost. Close anyway?", "输入框中有未发送的草稿，关闭后草稿会丢失。确定关闭？"), func(m *Model) tea.Cmd {
			return m.closeTab(t)
		})
		return nil
	}
	return m.closeTab(t)
}

// target describes a session for rename/delete, open or not.
type target struct {
	session, file, title string
}

func (m *Model) currentTarget() target {
	meta := m.cur.meta()
	file := meta.File
	if file == "" {
		file = m.cur.file
	}
	return target{session: m.cur.session, file: file, title: meta.Title}
}

func (m *Model) rename(tg target, name string) tea.Cmd {
	if tg.file == "" {
		m.warn(m.tr("This session is not saved yet (the file appears after the first message); it cannot be renamed", "该会话尚未保存到磁盘（发送第一条消息后才有会话文件），暂不能重命名"))
		return nil
	}
	return m.call(request{method: proto.MethodSessionsRename, file: tg.file, session: tg.session}, proto.SessionsRenameParams{File: tg.file, Name: name})
}

func (m *Model) remove(tg target, force bool) tea.Cmd {
	if tg.file == "" {
		m.warn(m.tr("This session is not saved yet, so there is no history to delete; use /close to close it", "该会话尚未保存到磁盘，无可删除的历史；可用 /close 关闭"))
		return nil
	}
	return m.call(request{method: proto.MethodSessionsDelete, file: tg.file, session: tg.session, force: force}, proto.SessionsDeleteParams{File: tg.file, Force: force})
}

func (m *Model) askRename(tg target) tea.Cmd {
	if tg.file == "" {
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

func (m *Model) askDelete(tg target) tea.Cmd {
	if tg.file == "" {
		return m.remove(tg, false)
	}
	title := tg.title
	if title == "" {
		title = baseName(tg.file)
	}
	m.confirm("", m.tr("Delete session", "删除会话"), fmt.Sprintf(m.tr("Permanently delete the history of \"%s\"? This cannot be undone.", "永久删除「%s」的历史记录？此操作不可撤销。"), line(title)), func(m *Model) tea.Cmd {
		return m.remove(tg, false)
	})
	return nil
}

// closedByDaemon drops a tab whose handle is gone for good (deleted, or an
// unsaved session stopped). Unsent typing is kept in a draft.
func (m *Model) closedByDaemon(t *tab) tea.Cmd {
	if t.editor.Value() != "" {
		t.session, t.file, t.ready, t.subscribing = "", "", false, false
		t.snapshot = proto.Snapshot{}
		t.dirty = true
		m.warn(m.tr("The session was closed · the unsent draft is kept", "会话已关闭 · 未发送的草稿已保留"))
		return nil
	}
	t.session = "" // gone: nothing to unsubscribe
	return m.closeTab(t)
}
