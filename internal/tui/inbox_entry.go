package tui

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/inbox"
	"github.com/yaocccc/mogu/internal/tui/input"
)

// Only this host's own ordered sessions.live stream replaces its tasks. The
// feed follows its scope while parked; disconnecting does not settle turns.
func (s *daemonScope) acceptInbox(snapshot *proto.InboxSnapshot) {
	if snapshot == nil {
		return
	}
	if s.inbox != nil && slices.Equal(s.inbox.Items, snapshot.Items) {
		return
	}
	s.inbox = snapshot
	s.inboxResults = make(map[string]proto.InboxItem)
	s.attention = 0
	for _, t := range snapshot.Items {
		if t.Kind != "working" && !t.Read {
			s.attention++
		}
		if t.LogicalID != "" && !t.Read {
			s.inboxResults[t.LogicalID] = t
		}
	}
}

// A reconnect must receive its own projection before handles can be used.
func (m *Model) foregroundInbox(snapshot *proto.InboxSnapshot) {
	if snapshot != nil {
		m.board.generation = m.generation
	}
	m.acceptInbox(snapshot)
}

func (m *Model) inboxCount() int {
	count := m.attention
	for _, s := range m.parked {
		count += s.attention
	}
	return count
}

type inboxPage struct {
	open, focus, search bool
	list                inbox.List
	query               *input.Editor
	hosts               map[string]inboxHost
	preview             inboxPreview
	drafts              map[previewKey]proto.InboxItem
	undo                *inbox.Task
	pending             map[inbox.Key]bool
	seen                proto.InboxItem
	generation          uint64
	viewed              *tab
	geo                 inboxGeometry
}

type inboxHost struct {
	feed  *proto.InboxSnapshot
	conn  *client.Client
	label string
}

func (m *Model) inboxHost(id string) (*daemonScope, *client.Client) {
	if id == m.daemonKey() {
		if m.generation != m.board.generation {
			return &m.daemonScope, nil
		}
		return &m.daemonScope, m.conn
	}
	s := m.parked[id]
	if w := m.watches[id]; s != nil && w != nil && w.online {
		return s, w.conn
	}
	return s, nil
}

func (m *Model) openInbox() tea.Cmd {
	m.closeInspector()
	m.clearSummary(m.cur)
	m.dismissWorktree()
	m.sel = mouseSelection{}
	m.sideFocus = false
	m.afterConnect = nil
	m.board.open = true
	m.board.hosts = nil
	return m.syncInbox()
}

func (m *Model) leaveInbox() {
	if !m.board.open {
		return
	}
	b := &m.board
	b.open, b.focus, b.search = false, false, false
	b.hosts, b.drafts = nil, nil
	b.preview.selectTask(m, nil, proto.InboxItem{}, false)
	// Leaving via Escape must not mark the previously hidden conversation.
	b.seen, b.viewed = m.inboxResults[m.cur.logicalID], m.cur
}

func (m *Model) projectInbox() {
	b := &m.board
	selected := b.list.Selected
	// Replace reuses list storage. Save the effective editor owner by value;
	// a read anchor can differ from the cursor behind it.
	var owner inbox.Key
	if t := b.current(); t != nil {
		owner = t.Key
	}
	var all []inbox.Task
	for key, host := range b.hosts {
		scope, _ := m.inboxHost(key)
		if scope == nil || host.feed == nil {
			continue
		}
		items := slices.Clip(host.feed.Items)
		for k, draft := range b.drafts {
			if k.host == key {
				items = append(items, draft)
			}
		}
		for _, r := range items {
			root := cmp.Or(r.ProjectCwd, r.Cwd)
			project := baseName(root)
			if n := workspaceProject(scope.projects, root); n >= 0 {
				project = scope.projects[n].Name
			}
			if r.At > 0 {
				r.At -= scope.skew.Milliseconds()
			}
			backend := scope.backendIdentity(r.BackendID)
			task := inbox.New(r, key, host.label, project, cmp.Or(backend.Name, r.BackendID), backend.Short, host.conn == nil, m.opts.Theme.Language)
			task.Root = task.Project
			if checkout := checkoutLabel(root, r.Cwd); checkout != "" {
				task.Project += "/" + checkout
			}
			all = append(all, task)
		}
	}
	if a := b.undo; a != nil {
		// Opening chat reserves an anchor before the automatic mark. If
		// another client got there first, there is no local mark to undo.
		scope, conn := m.inboxHost(a.Key.Host)
		if scope == nil {
			b.undo = nil
		} else if r, ok := scope.inboxResults[a.LogicalID]; (ok && r.Version != a.Version) || (!ok && !a.Read && !b.pending[a.Key]) {
			b.undo = nil
		} else {
			a.Offline = conn == nil
		}
	}
	oldPos := b.list.Cursor - b.list.Offset
	b.list.Replace(all, m.opts.Theme.Language)
	if b.list.Selected == selected && b.list.Cursor >= 0 {
		b.list.Offset = max(0, b.list.Cursor-oldPos)
	}
	b.list.Offset = min(b.list.Offset, max(0, len(b.list.Rows)-1))
	// Never redirect a key queued for a previous editor to another task.
	if t := b.current(); t == nil || t.Key != owner {
		b.focus = false
	}
}

// Compare immutable snapshot pointers, not transcript revisions. A stream
// patch in the selected preview does not reproject the list.
func (m *Model) syncInbox() tea.Cmd {
	b := &m.board
	key := m.daemonKey()
	_, front := m.inboxHost(key)
	changed := len(b.hosts) != len(m.parked)+1 || b.hosts[key].feed != m.inbox || b.hosts[key].conn != front
	for id, s := range m.parked {
		_, c := m.inboxHost(id)
		prev, ok := b.hosts[id]
		if !ok || prev.conn != c || prev.feed != s.inbox {
			changed = true
		}
	}
	drafts := b.preview.localDrafts(m)
	if changed || !maps.Equal(drafts, b.drafts) {
		b.drafts = drafts
		parked := make([]*daemonScope, 0, len(m.parked))
		for _, s := range m.parked {
			parked = append(parked, s)
		}
		names := m.hostNames(parked, true)
		b.hosts = make(map[string]inboxHost, len(parked)+1)
		b.hosts[key] = inboxHost{m.inbox, front, cmp.Or(names[key], m.hostLabel(key, m.daemonURL, m.info.Hostname, m.opts.DaemonLocal), m.tr("local", "本机"))}
		for id, s := range m.parked {
			_, c := m.inboxHost(id)
			b.hosts[id] = inboxHost{s.inbox, c, cmp.Or(names[id], m.hostLabel(id, s.url, s.info.Hostname, s.local))}
		}
		if _, ok := b.hosts[b.list.Host]; !ok {
			b.list.Host = ""
		}
		m.projectInbox()
	}
	t := b.current()
	side, _ := m.sideWidth(m.width, m.height)
	width := m.width - side
	g := b.geometry(width, m.height)
	if t == nil || g.previewX >= width || g.height <= inboxPreviewY {
		return b.preview.selectTask(m, nil, proto.InboxItem{}, false)
	}
	scope, c := m.inboxHost(t.Key.Host)
	return b.preview.selectTask(m, scope, t.InboxItem, c != nil)
}

func (b *inboxPage) current() *inbox.Task {
	if b.undo != nil {
		return b.undo
	}
	return b.list.Current()
}

func (m *Model) openInboxChat() tea.Cmd {
	t := m.board.current()
	if t == nil {
		return nil
	}
	scope, c := m.inboxHost(t.Key.Host)
	if c == nil {
		return m.notice(m.tr("Host offline", "主机已离线"))
	}
	target := recentTarget{logicalID: t.LogicalID, session: t.Session, cwd: t.Cwd, source: t.BackendID}
	if t.Version != "" {
		copy := *t
		m.board.undo = &copy // keep this preview on return, not a phantom row
	}
	m.leaveInbox()
	m.afterConnect = nil
	if scope == &m.daemonScope {
		return m.openRecent(target)
	}
	cmd := m.followChat(scope.item())
	if m.daemonKey() == t.Key.Host {
		// A handle without a logical identity cannot cross a restart.
		m.afterConnect = func() tea.Cmd {
			if target.logicalID == "" && (scope.info.PID != m.info.PID || scope.info.StartedAt != m.info.StartedAt) {
				return m.warn(m.tr("That session has expired", "会话已失效"))
			}
			return m.openRecent(target)
		}
	}
	return cmd
}

// A delayed read must never consume a newer result. The event can precede the
// call reply, so retain one selection for undo without reinserting it as a task.
type inboxMarked struct {
	host   *client.Client
	task   inbox.Task
	auto   bool
	result proto.InboxItem
	err    error
}

func (m *Model) markInbox(t *inbox.Task, automatic bool) tea.Cmd {
	if t == nil || t.LogicalID == "" || t.Version == "" {
		return nil
	}
	if m.board.pending[t.Key] {
		if !automatic {
			return m.notice(m.tr("Updating read status…", "正在更新已读状态…"))
		}
		return nil
	}
	_, c := m.inboxHost(t.Key.Host)
	if c == nil {
		return nil
	}
	if m.board.pending == nil {
		m.board.pending = make(map[inbox.Key]bool)
	}
	m.board.pending[t.Key] = true
	p := inboxMarked{host: c, task: *t, auto: automatic}
	if !automatic {
		// Keep a copy until both the event and the reply have arrived.
		// User navigation releases it; a late reply must not steal focus.
		anchor := *t
		m.board.undo = &anchor
	}
	params := proto.InboxMarkParams{LogicalID: t.LogicalID, Version: t.Version, Read: !t.Read}
	life := m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 10*time.Second)
		defer cancel()
		msg := p
		msg.err = c.Call(ctx, proto.MethodInboxMark, params, &msg.result)
		return msg
	}
}

func (m *Model) inboxMarkReady(r inboxMarked) tea.Cmd {
	b := &m.board
	delete(b.pending, r.task.Key)
	scope, c := m.inboxHost(r.task.Key.Host)
	anchored := b.undo != nil && b.undo.Key == r.task.Key && b.undo.Version == r.task.Version
	if c != r.host || r.err != nil || r.result.LogicalID != r.task.LogicalID {
		if anchored {
			b.dropReadAnchor()
		}
		if r.auto && scope != nil && scope.inboxResults[r.task.LogicalID].Version != r.task.Version {
			return nil
		}
		return m.warn(m.tr("Could not update read status", "无法更新已读状态") + " · " + r.task.Host + " · " + r.task.Title)
	}
	if !anchored {
		return nil
	}
	if r.result.Read {
		b.undo.Read = true
		b.undo.Version = r.result.Version
		// The RPC reply can be delivered before the ordered stream removes this exact version.
		return nil
	}
	b.dropReadAnchor()
	b.list.Selected = r.task.Key
	if b.open {
		m.projectInbox()
	}
	return nil
}

func (b *inboxPage) dropReadAnchor() {
	if b.undo != nil && b.list.Selected != b.undo.Key {
		b.focus = false
	}
	b.undo = nil
}

// Only a ready full conversation acknowledges a result. A silent
// background subscription, an Inbox preview or a disconnected tab never can.
func (m *Model) inboxViewed() tea.Cmd {
	b, t := &m.board, m.cur
	if b.open || m.inbox == nil || m.conn == nil || m.generation != b.generation ||
		t == nil || !t.explicit || !t.ready || t.logicalID == "" || m.showDashboard(t) ||
		m.width < 1 || m.height < 8 || m.hasOverlay() || m.inspectorFullscreen() {
		return nil
	}
	if _, full := m.sideWidth(m.width, m.height); full {
		return nil
	}
	r := m.inboxResults[t.logicalID]
	// Read rows are absent. A changed CAS token (or a row reappearing
	// after an empty snapshot) can be another client's manual unread.
	// Acknowledge on explicit entry or an observed new settlement only.
	prev, opened := b.seen, b.viewed != t
	ended := (prev.Kind == "working" || prev.Kind == "waiting") && r.At >= prev.At
	newer := prev.Version != "" && r.At > prev.At
	var cmd tea.Cmd
	if r.Version != "" && (opened || ended || newer) {
		task := inbox.New(r, m.daemonKey(), m.daemonLabel(), "", "", "", false, m.opts.Theme.Language)
		cmd = m.markInbox(&task, true)
		if cmd == nil {
			// An older mark for this session is outstanding. Its completion
			// will re-evaluate the visible row; don't consume it prematurely.
			return nil
		}
	}
	b.seen, b.viewed = r, t
	return cmd
}
