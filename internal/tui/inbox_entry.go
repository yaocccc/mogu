package tui

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
)

// A parked scope's info still identifies its last foreground process (for
// reattachment). Handles in the feed belong to the watch handshake instead.
type inboxSnapshot struct {
	items     []proto.InboxItem
	source    *client.Client
	pid       int
	started   int64
	skew      time.Duration
	attention int
}

func (m *Model) acceptInbox(s *daemonScope, c *client.Client, info proto.DaemonInfo, snapshot *proto.InboxSnapshot) {
	if snapshot == nil {
		return
	}
	prev := s.inbox
	if prev.source == c && prev.pid == info.PID && prev.started == info.StartedAt && prev.skew == s.skew && slices.Equal(prev.items, snapshot.Items) {
		return
	}
	feed := inboxSnapshot{items: snapshot.Items, source: c, pid: info.PID, started: info.StartedAt, skew: s.skew}
	for _, item := range feed.items {
		if item.Kind != "working" {
			feed.attention++
		}
	}
	s.inbox = feed
	if s == &m.daemonScope {
		m.refreshReadResult(false)
	}
	m.projectInbox()
}

func (m *Model) foregroundInbox(snapshot *proto.InboxSnapshot) {
	m.acceptInbox(&m.daemonScope, m.conn, m.info, snapshot)
}

func inboxMarkable(item proto.InboxItem) bool {
	return item.LogicalID != "" && item.Version != "" && (item.Kind == "error" || item.Kind == "unread")
}

func (s *inboxSnapshot) result(id string) proto.InboxItem {
	for _, r := range s.items {
		if r.LogicalID == id && inboxMarkable(r) {
			return r
		}
	}
	return proto.InboxItem{}
}

func (m *Model) inboxCount() int {
	n := m.inbox.attention
	for _, s := range m.parked {
		n += s.inbox.attention
	}
	return n
}

func (m *Model) inboxHost(key string) (*daemonScope, *client.Client) {
	if key == m.daemonKey() {
		if m.conn == m.inbox.source {
			return &m.daemonScope, m.conn
		}
		return &m.daemonScope, nil
	}
	s, w := m.parked[key], m.watches[key]
	if s != nil && w != nil && w.online && w.conn == s.inbox.source {
		return s, w.conn
	}
	return s, nil
}

func (m *Model) inboxOnline(host string) bool {
	_, c := m.inboxHost(host)
	return c != nil
}

func (m *Model) openInbox() tea.Cmd {
	m.closeInspector()
	m.dismissFooter(m.cur)
	m.clearSummary(m.cur)
	m.dismissWorktree()
	m.sel = mouseSelection{}
	m.sideFocus = false
	m.afterConnect = nil
	m.board.open = true
	m.reader = inboxReader{}
	m.projectInbox()
	return nil
}

func (m *Model) leaveInbox() {
	m.board.open, m.board.search = false, false
	if r := m.board.current(); r != nil {
		m.board.selected = r.key()
	}
	m.board.rows = nil
}

func (m *Model) openInboxChat() tea.Cmd {
	row := m.board.current()
	if row == nil {
		return nil
	}
	s, c := m.inboxHost(row.host)
	if c == nil {
		return nil
	}
	target := recentTarget{logicalID: row.LogicalID, session: row.Session, cwd: row.Cwd, source: row.BackendID}
	pid, started := row.pid, row.started
	remote := s != &m.daemonScope
	open := func() tea.Cmd {
		if target.logicalID == "" && (remote && started == 0 || pid != m.info.PID || started != m.info.StartedAt) {
			return m.warn(m.tr("That session has expired", "会话已失效"))
		}
		cmd := m.openRecent(target)
		// A previous session.open may have failed and retained the tab.
		if t := m.cur; target.logicalID != "" && t.logicalID == target.logicalID && t.session == "" && !t.opening {
			return tea.Batch(cmd, m.reopen(t))
		}
		return cmd
	}
	m.afterConnect = nil
	if !remote {
		return open()
	}
	cmd := m.followChat(s.item())
	if m.daemonKey() == s.key {
		m.afterConnect = open
	}
	return cmd
}

type inboxUndo struct{ host, id, version string }

type inboxMarked struct {
	params proto.InboxMarkParams
	host   string
	conn   *client.Client
	err    error
}

func (m *Model) markInbox(host string, p proto.InboxMarkParams) tea.Cmd {
	_, c := m.inboxHost(host)
	if c == nil || p.LogicalID == "" || p.Version == "" {
		return nil
	}
	if p.Unread {
		// Consume once on dispatch, not on reply: a newer read may finish first.
		m.board.undo = inboxUndo{}
	}
	life := m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(life, 10*time.Second)
		defer cancel()
		return inboxMarked{p, host, c, c.Call(ctx, proto.MethodInboxMark, p, &struct{}{})}
	}
}

// Never edit the feed from an RPC reply, or retry a conflict against a newer result.
func (m *Model) inboxMarkReady(v inboxMarked) tea.Cmd {
	s, c := m.inboxHost(v.host)
	if c != v.conn {
		return nil
	}
	p := v.params
	if v.err == nil {
		if !p.Unread {
			m.board.undo = inboxUndo{v.host, p.LogicalID, p.Version}
		}
	} else if p.Unread {
		return m.warn(m.tr("Could not mark unread: ", "标为未读失败：") + line(v.err.Error()))
	} else if s.inbox.result(p.LogicalID).Version == p.Version {
		return m.warn(m.tr("Could not mark read: ", "标为已读失败：") + line(v.err.Error()))
	}
	return nil
}

// Arm only the result explicitly opened, or the next result of a run
// observed in that chat. The final patch and sessions.live can arrive in
// either order; a list update by itself never demonstrates visibility.
type inboxReader struct {
	tab      *tab
	result   proto.InboxMarkParams
	running  bool
	alert    bool
	readTail bool // a metadata update cannot make the same reply a new result
}

func (m *Model) readChat(t *tab) {
	m.reader = inboxReader{tab: t, result: proto.InboxMarkParams{LogicalID: t.logicalID}}
	m.refreshReadResult(true)
	m.observeRun(t)
}

func inboxRunActive(meta *proto.SessionMeta) bool {
	return meta.Working.Active || meta.Busy || meta.Status == proto.StatusWorking || meta.Status == proto.StatusWaiting
}

func (m *Model) observeRun(t *tab) {
	if t != m.reader.tab || !t.ready || !inboxRunActive(&t.snapshot.Meta) {
		return
	}
	// On entry the snapshot can still end with the previous turn's reply.
	// Only a streaming tail already belongs to the observed run.
	if items := t.snapshot.Items; !m.reader.running && len(items) > 0 {
		last := &items[len(items)-1]
		m.reader.readTail = last.Role == "assistant" && !last.Running
	}
	m.reader.running = true
	if m.reader.result.LogicalID == "" {
		m.reader.result.LogicalID = t.logicalID
	}
}

func (m *Model) refreshReadResult(opened bool) {
	r := &m.reader
	if r.tab == nil || r.result.LogicalID == "" || !opened && !r.running && r.result.Version == "" {
		return
	}
	item := m.inbox.result(r.result.LogicalID)
	if item.Manual {
		r.result.Version, r.running = "", false
	} else if opened || r.running && item.Version != "" {
		r.result.Version, r.alert = item.Version, item.Kind == "error"
		r.running = false
	} else if item.Version != r.result.Version {
		r.result.Version = ""
	}
}

func (m *Model) canReadChat() bool {
	t, p := m.cur, m.reader.result
	if p.Version == "" || t != m.reader.tab || !t.ready || !t.follow || m.conn == nil || m.conn != m.inbox.source {
		return false
	}
	if m.blurred || m.board.open || m.sideFocus || m.hasOverlay() || m.inspectorFullscreen() || m.showDashboard(t) ||
		m.height < 8 || m.width < 1 || t.ask != nil || t.footer.pinned || m.usageHover.shown || m.summary != nil || len(t.snapshot.Items) == 0 {
		return false
	}
	last := &t.snapshot.Items[len(t.snapshot.Items)-1]
	meta := &t.snapshot.Meta
	if last.Running || last.DeferredBytes > 0 || meta.Compacting || inboxRunActive(meta) {
		return false
	}
	if m.reader.alert {
		// The tail can belong to a previous turn. Only the exit status shows this failure.
		if meta.Phase != proto.PhaseFailed || meta.ReadOnly {
			return false
		}
	} else if m.reader.readTail || last.Role != "assistant" || last.Error || strings.TrimSpace(last.Text) == "" && len(last.Images) == 0 {
		return false
	}
	// Wait for the matching patch without consuming the result or polling
	// the frame clock. Binding conflicts are still terminal at dispatch.
	for _, live := range m.running {
		if live.Session == t.session && live.LogicalID == p.LogicalID && live.BindingEpoch == t.epoch &&
			(live.LastUserAt > meta.LastUserAt || live.Modified > meta.Modified) {
			return false
		}
	}
	return t.session != "" && meta.Session == t.session && meta.LogicalID == p.LogicalID && t.logicalID == p.LogicalID && t.epoch == meta.BindingEpoch
}

func (m *Model) inboxResultVisible(t *tab, w int) bool {
	if m.reader.alert {
		// Leave room for the status row's leading space and truncation marker.
		return !t.creating && w >= ansi.StringWidth(m.exitLabel())+2
	}
	// Following Latest can expose just a section gap, border or stats row.
	if len(t.doc.Blocks) == 0 {
		return false
	}
	b := t.doc.Blocks[len(t.doc.Blocks)-1]
	if b.Role != "assistant" || b.ID != t.snapshot.Items[len(t.snapshot.Items)-1].ID {
		return false
	}
	for y := max(t.offset, b.Start+b.ProseOffset); y < b.End; y++ {
		if span, ok := t.doc.Span(y); ok && span.Content && span.End > span.Start {
			return true
		}
	}
	return false
}

// The frame clock runs after View. Check the displayed binding against
// both the feed and the live writer before sending the one-way CAS.
func (m *Model) inboxViewed() tea.Cmd {
	p := m.reader.result
	if m.lay.readResult != p || !m.canReadChat() || m.cur.dirty {
		return nil
	}
	t := m.cur
	m.reader.result.Version = ""
	m.reader.running = false
	for _, live := range m.running {
		if live.Session != t.session && live.LogicalID != p.LogicalID {
			continue
		}
		if live.Session != t.session || live.LogicalID != p.LogicalID || live.BindingEpoch != t.epoch {
			return nil
		}
	}
	item := m.inbox.result(p.LogicalID)
	if item.Version != p.Version || item.Session != "" && item.Session != t.session {
		return nil
	}
	m.reader.readTail = true
	return m.markInbox(m.daemonKey(), p)
}
