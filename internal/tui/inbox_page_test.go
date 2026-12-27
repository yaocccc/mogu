package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func TestInboxBoard(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	m.dial = nil // preview transport is covered separately
	m.cur.setDraft("keep this")
	rows := []proto.InboxItem{
		{Kind: "working", Title: "Index", LogicalID: "c", Summary: "never visible"},
		{Kind: "waiting", Title: "Decide 升级方案 👩‍💻", Summary: "Ship today? 现在发布吗？", Cwd: "/work/a", ProjectCwd: "/source/repo", LogicalID: "b", At: 2},
		{Kind: "error", Title: "Tests", Summary: "go test failed", LogicalID: "d"},
		{Kind: "waiting", Title: "First", LogicalID: "a", At: 1},
	}
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: rows}}))
	_, l := sideLayout(m)
	x, _ := m.sideContent()
	clickAt(t, m, x, l.InboxRow)
	require.That(t, m.board.open && m.top() == nil && m.board.preview.item.LogicalID == "a")
	mustContain(t, m, "Inbox", "Ship today?", "go test failed", "repo/a")
	mustNotContain(t, m, "never visible")
	press(t, m, key('j'))
	require.That(t, m.board.preview.item.LogicalID == "b")
	press(t, m, key('/'))
	typeText(t, m, "ship")
	press(t, m, key(tea.KeyEnter))
	mustNotContain(t, m, "go test failed")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !m.board.open && m.cur.editor.Value() == "keep this")
	m.sideFocus, m.choice = true, sideHome
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.board.open && m.board.preview.item.LogicalID == "b")
	mustNotContain(t, m, "go test failed")
	for _, size := range [][2]int{{140, 34}, {100, 24}, {70, 20}, {27, 12}, {7, 4}, {1, 1}} {
		m.update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, focus := range []bool{true, false} {
			m.board.focus = focus
			view := strings.Split(m.View().Content, "\n")
			require.That(t, len(view) == size[1], size)
			for _, v := range view {
				require.That(t, ansi.StringWidth(v) == size[0], size, v)
			}
		}
	}
	noQueuedRequest(t, d)
}

func TestInboxNarrowHints(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage("zh")
	for _, tc := range []struct {
		focus bool
		want  string
	}{
		{false, "j/k 选择   / 搜索   Space 预览   Enter 打开会话"},
		{true, "Esc 列表   Ctrl+n 下一条   PgUp/PgDn 滚动"},
	} {
		m.board.focus = tc.focus
		rows := m.inboxView(58, 20)
		got := strings.TrimSpace(ansi.Strip(rows[len(rows)-1]))
		require.That(t, got == tc.want, got)
	}
}

func TestInboxHosts(t *testing.T) {
	m, a := wideFixture(t)
	m.setLanguage("en")
	m.cur.setDraft("my draft")
	from := m.daemonKey()
	other, addr := newFakeDaemon(t)
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{addr: {PID: 8, StartedAt: 2, Hostname: "stage", DefaultCwd: "/project"}}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(addr, "stage", switchCredential, true))
	row := proto.InboxItem{LogicalID: "same", Kind: "waiting", Title: "Remote issue", Summary: "Proceed?", Cwd: "/project", At: 1}
	other.on(proto.MethodSessionsLive, func(f proto.Frame) (any, *proto.Error) {
		return proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{row}}}, nil
	})
	scope := &daemonScope{key: addr, url: addr, watchOnly: true, cards: map[*tab]parkedCard{}}
	m.parked[addr] = scope
	v := watchStep(t, m.startWatch(scope.item(), 0))
	t.Cleanup(func() { m.stopWatch(addr) })
	m.receiveWatch(v)
	req(t, other)
	local := proto.InboxItem{LogicalID: "same", Kind: "unread", Title: "Local result", At: 2}
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{local}}}))
	previewDrain(t, m, &m.board.preview, m.openInbox())
	require.That(t, m.board.preview.child.cur.ready && m.board.preview.key.host == addr && m.cur.editor.Value() == "my draft" && m.daemonKey() == from)
	mustContain(t, m, "Remote issue", "Local result", "Proceed?", "stage")
	require.That(t, m.inboxCount() == 2)
	for _, want := range []string{proto.MethodSessionOpen, proto.MethodSessionSubscribe} {
		f := req(t, other)
		require.That(t, f.Method == want)
	}
	noQueuedRequest(t, a)
	flush(other)
	m.stopWatch(addr)
	drain(t, m, m.syncInbox())
	require.That(t, m.board.current().Offline && m.board.current().Kind == "waiting" && m.inboxCount() == 2)
	mustContain(t, m, "Offline", "Remote issue")
	// A retired watcher cannot clear newer data.
	m.receiveWatch(watchMsg{watch: v.watch, inbox: &proto.InboxSnapshot{}})
	require.That(t, m.inboxCount() == 2)
	next := watchStep(t, m.startWatch(scope.item(), 0))
	m.receiveWatch(next)
	req(t, other)
	previewDrain(t, m, &m.board.preview, m.syncInbox())
	flush(other)
	drain(t, m, m.openInboxChat())
	require.That(t, !m.board.open && m.daemonKey() == addr && m.workspace != nil && m.workspace.key == from && m.cur.logicalID == "same" && m.cur.ready)
	require.That(t, m.workspace.cur.editor.Value() == "my draft")
}

func TestInboxBoardRemoteSelectionAndCollapse(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage("en")
	m.dial = nil
	m.acceptInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{
		{Kind: "working", LogicalID: "one", Title: "Build", Cwd: "/repo"},
		{Kind: "error", LogicalID: "two", Title: "Failure", Summary: "Error cause", Cwd: "/repo"},
	}})
	drain(t, m, m.openInbox())
	mustContain(t, m, "Error cause", "Build")
	clickAt(t, m, m.lay.mainX+4, inboxListY)
	mustNotContain(t, m, "Error cause")
	require.That(t, m.board.current().LogicalID == "one")
	clickAt(t, m, m.lay.mainX+4, inboxListY)
	mustContain(t, m, "Error cause")
	press(t, m, key('g'), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "By project", "repo")
	press(t, m, key('n'))
	require.That(t, m.board.current().LogicalID == "two")
	press(t, m, key(tea.KeyTab))
	require.That(t, m.board.focus)
	press(t, m, key('n'), key('/'))
	require.That(t, m.board.focus && !m.board.search)
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.board.open && !m.board.focus)
	press(t, m, key(tea.KeyEnter))
	require.That(t, !m.board.open && m.cur.logicalID == "two" && m.cur.ready)
	drain(t, m, m.openInbox())
	require.That(t, m.board.current().LogicalID == "two" && m.board.list.Mode == 2)
}

func TestInboxReconnectFence(t *testing.T) {
	m, _ := wideFixture(t)
	m.dial = nil
	list := &proto.InboxSnapshot{Items: []proto.InboxItem{{LogicalID: "a", Title: "Current", Kind: "waiting"}}}
	m.foregroundInbox(list)
	drain(t, m, m.openInbox())
	require.That(t, !m.board.current().Offline)
	m.generation++
	drain(t, m, m.syncInbox())
	require.That(t, m.board.current().Offline && m.inboxCount() == 1)
	m.foregroundInbox(list)
	drain(t, m, m.syncInbox())
	require.That(t, !m.board.current().Offline)
}
func TestInboxFullRead(t *testing.T) {
	m, d := wideFixture(t)
	m.dial = nil
	v := focusLive(t, m, d, "full")
	d.on(proto.MethodInboxMark, func(f proto.Frame) (any, *proto.Error) {
		return proto.InboxItem{LogicalID: "full", Version: "ack", Read: true}, nil
	})
	drain(t, m, m.openInbox())
	items := []proto.InboxItem{{LogicalID: "full", Kind: "unread", Title: "Ready", Version: "v"}}
	m.acceptInbox(&proto.InboxSnapshot{Items: items})
	drain(t, m, m.syncInbox())
	noQueuedRequest(t, d)
	require.That(t, m.board.open && m.board.current() != nil)
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur == v && !m.board.open)
	f := req(t, d)
	p, err := decode[proto.InboxMarkParams](f.Params)
	require.That(t, err == nil && p.LogicalID == "full" && p.Version == "v" && p.Read)
	// Metadata unrelated to this result must not resubmit the mark.
	m.acceptInbox(&proto.InboxSnapshot{Items: append(items, proto.InboxItem{LogicalID: "other", Kind: "working"})})
	drain(t, m, m.inboxViewed())
	noQueuedRequest(t, d)
}

func TestInboxNoStealFocus(t *testing.T) {
	m, d := wideFixture(t)
	m.dial = nil
	items := []proto.InboxItem{
		{LogicalID: "a", Kind: "waiting", Title: "One"},
		{LogicalID: "b", Kind: "waiting", Title: "Two"},
	}
	m.acceptInbox(&proto.InboxSnapshot{Items: items})
	drain(t, m, m.openInbox())
	press(t, m, key(' '))
	require.That(t, m.board.focus)
	m.acceptInbox(&proto.InboxSnapshot{Items: items[1:]})
	drain(t, m, m.syncInbox())
	require.That(t, !m.board.focus && m.board.current().Title == "Two", "must not redirect typed replies")
	noQueuedRequest(t, d)
}

func TestInboxRestoreReadPreview(t *testing.T) {
	m, d := wideFixture(t)
	m.dial = nil
	focusLive(t, m, d, "full")
	d.on(proto.MethodInboxMark, func(f proto.Frame) (any, *proto.Error) {
		return proto.InboxItem{LogicalID: "full", Version: "ack", Read: true}, nil
	})
	drain(t, m, m.openInbox())
	m.foregroundInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{{LogicalID: "full", Kind: "unread", Version: "v"}}})
	drain(t, m, m.syncInbox())
	press(t, m, key(tea.KeyEnter))
	req(t, d)
	m.foregroundInbox(&proto.InboxSnapshot{})
	drain(t, m, m.openInbox())
	require.That(t, m.board.current() != nil && m.board.current().Version == "ack" && m.board.current().Read)
	require.That(t, m.inboxCount() == 0)
	noQueuedRequest(t, d)
}

func TestInboxDelayedMark(t *testing.T) {
	m, d := wideFixture(t)
	m.dial = nil
	d.on(proto.MethodInboxMark, func(f proto.Frame) (any, *proto.Error) {
		return proto.InboxItem{LogicalID: "a", Version: "new", Read: true}, nil
	})
	row := proto.InboxItem{LogicalID: "a", Kind: "unread", Title: "Before", Version: "old", At: 2}
	other := proto.InboxItem{LogicalID: "b", Kind: "unread", Title: "Other", Version: "one", At: 1}
	m.acceptInbox(&proto.InboxSnapshot{Items: []proto.InboxItem{row, other}})
	drain(t, m, m.openInbox())
	cmd := m.markInbox(m.board.current(), false)
	press(t, m, key('j'))
	drain(t, m, cmd)
	require.That(t, m.board.current().LogicalID == "b", "late read reply stole focus")
	require.That(t, req(t, d).Method == proto.MethodInboxMark)
	noQueuedRequest(t, d)
}

func TestInboxMarkCAS(t *testing.T) {
	m, d := wideFixture(t)
	// List-only: a visible failed preview would bind r to retry.
	m.update(tea.WindowSizeMsg{Width: 75, Height: 36})
	d.on(proto.MethodInboxMark, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.InboxMarkParams](f.Params)
		return proto.InboxItem{LogicalID: p.LogicalID, Title: "Result", Kind: "unread", Version: p.Version + "!", Read: p.Read}, nil
	})
	row := proto.InboxItem{LogicalID: "a", Title: "Result", Kind: "unread", Version: "v"}
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{row}}}))
	drain(t, m, m.openInbox())
	noQueuedRequest(t, d)
	press(t, m, key('r'))
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{}}}))
	press(t, m, key('r'))
	for _, want := range []proto.InboxMarkParams{{LogicalID: "a", Version: "v", Read: true}, {LogicalID: "a", Version: "v!"}} {
		f := req(t, d)
		got, err := decode[proto.InboxMarkParams](f.Params)
		require.That(t, err == nil && f.Method == proto.MethodInboxMark && got == want, got, want)
	}
	noQueuedRequest(t, d)
}
