package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func inboxFeed(t *testing.T, m *Model, rows ...proto.InboxItem) {
	t.Helper()
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: rows}}))
}

func inboxRequest(t *testing.T, d *fakeDaemon, method string, params any) {
	t.Helper()
	f := req(t, d)
	require.That(t, f.Method == method && string(f.Params) == string(raw(params)), f.Method, string(f.Params))
}

// Locate the displayed cell, independent of the sidebar and wide glyphs.
func inboxCell(t *testing.T, m *Model, label string) (int, int) {
	t.Helper()
	for y, row := range rowsOf(m) {
		if i := strings.Index(row, label); i >= 0 {
			return ansi.StringWidth(row[:i]), y
		}
	}
	t.Fatalf("missing %q in Inbox:\n%s", label, screen(m))
	return 0, 0
}

func TestInboxStatusLayout(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	m.daemonAliases = map[string]string{m.daemonKey(): "studio"}
	inboxFeed(t, m,
		proto.InboxItem{Kind: "waiting", LogicalID: "Plan", At: 1},
		proto.InboxItem{Kind: "waiting", LogicalID: "Review", At: 2},
		proto.InboxItem{Kind: "unread", LogicalID: "Notes", At: time.Now().UnixMilli(), ProjectCwd: "/repo", Cwd: "/trees/feat", Summary: "check\n\x1b[31mresults\x1b[0m"},
		proto.InboxItem{Kind: "unread", LogicalID: "Reply"},
		proto.InboxItem{Kind: "working", LogicalID: "Build"})
	drain(t, m, m.openInbox())
	for _, w := range []int{170, 150} {
		checkGeometry(t, m, w, 22)
		require.That(t, m.lay.mainX > 0)
		last := m.lay.mainX
		for _, label := range []string{"Waiting 2", "Error 0", "Unread 2", "Working 1"} {
			x, y := inboxCell(t, m, label)
			require.That(t, y == 1 && x > last, label, x, y)
			last = x
		}
		for _, title := range []string{"Plan", "Notes", "Build"} {
			_, y := inboxCell(t, m, title)
			require.That(t, y == 2, title, y)
		}
		mustContain(t, m, "studio", "repo/feat", "now", "check results")
	}
	press(t, m, key('j'), key(tea.KeyRight))
	require.That(t, m.board.current().Title == "Reply")
	press(t, m, key(tea.KeyRight), key(tea.KeyRight))
	require.That(t, m.board.current().Title == "Build")
	press(t, m, key(tea.KeyLeft), key('/'), key(tea.KeyLeft))
	require.That(t, m.board.search && m.board.current().Title == "Notes")
	press(t, m, key(tea.KeyEscape), key('k'))
	require.That(t, m.board.current().Title == "Review")
	for _, w := range []int{149, 120, 80} {
		checkGeometry(t, m, w, 26)
		last := 0
		for _, label := range []string{"Waiting 2", "Plan", "Review", "Unread 2", "Notes", "Reply", "Working 1", "Build"} {
			_, y := inboxCell(t, m, label)
			require.That(t, y > last, label, y)
			last = y
		}
		mustNotContain(t, m, "Error 0")
		require.That(t, strings.Count(screen(m), "Waiting") == 1)
	}
	checkGeometry(t, m, 80, 14)
	mustContain(t, m, "Waiting 2", "Review", "Unread 2", "Notes")
	checkGeometry(t, m, 1, 1)
	checkGeometry(t, m, 11, 4)
	noQueuedRequest(t, d)
}

func TestInboxLaneHits(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	inboxFeed(t, m, proto.InboxItem{Kind: "waiting", LogicalID: "Accept"}, proto.InboxItem{Kind: "working", LogicalID: "Compile", Summary: "Building"})
	drain(t, m, m.openInbox())
	checkGeometry(t, m, 170, 22)
	x, y := inboxCell(t, m, "Compile")
	empty, _ := inboxCell(t, m, "Error 0")
	for _, point := range [][2]int{{x, y - 1}, {empty, y}, {x - 3, y}, {x, y + 3}, {x, m.height - 1}} {
		x, y := point[0], point[1]
		require.That(t, m.pointerShapeAt(x, y) == pointerText, x, y)
		clickAt(t, m, x, y)
		require.That(t, m.board.open && m.board.current().Title == "Accept")
	}
	noQueuedRequest(t, d)
	x, y = inboxCell(t, m, "Building")
	require.That(t, m.pointerShapeAt(x, y) == pointerHand)
	clickAt(t, m, x, y)
	inboxRequest(t, d, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: "Compile"})
}

func TestInboxScrolledCards(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	items := []proto.InboxItem{{Kind: "waiting", LogicalID: "Decide"}}
	for i := range 10 {
		items = append(items,
			proto.InboxItem{Kind: "unread", LogicalID: "Task-" + itoa(i), At: int64(10 - i)},
			proto.InboxItem{Kind: "working", LogicalID: "Job-" + itoa(i), At: int64(10 - i)})
	}
	inboxFeed(t, m, items...)
	drain(t, m, m.openInbox())
	checkGeometry(t, m, 170, 22)
	wheelAt(m, m.lay.mainX+4, 4, true)
	_, start := inboxCell(t, m, "Task-2")
	press(t, m, key(tea.KeyRight))
	_, right := inboxCell(t, m, "Job-2")
	require.That(t, m.board.current().Title == "Job-2" && right == start)
	press(t, m, key(tea.KeyLeft))
	_, left := inboxCell(t, m, "Task-2")
	require.That(t, m.board.current().Title == "Task-2" && left == start, left, start)
	for range 2 {
		wheelAt(m, m.lay.mainX+4, 4, true)
	}
	require.That(t, m.board.current().Title == "Task-8")
	_, y := inboxCell(t, m, "Task-8")
	inboxFeed(t, m, append(items, proto.InboxItem{Kind: "unread", LogicalID: "New", At: 11})...)
	_, after := inboxCell(t, m, "Task-8")
	require.That(t, after == y && m.board.current().Title == "Task-8")
	press(t, m, key(tea.KeyEscape))
	drain(t, m, m.openInbox())
	checkGeometry(t, m, 80, 14)
	mustContain(t, m, "Unread 11", "Task-8")
	mustNotContain(t, m, "Task-0")
	for _, w := range []int{170, 80} {
		checkGeometry(t, m, w, 22)
		x, y := inboxCell(t, m, "Task-7")
		require.That(t, m.pointerShapeAt(x, y+1) == pointerHand && m.pointerShapeAt(x, y+2) == pointerText)
	}
	x, y := inboxCell(t, m, "Task-7")
	clickAt(t, m, x, y+1)
	inboxRequest(t, d, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: "Task-7"})
}

func TestInboxNavigation(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	m.cur.setDraft("keep this")
	m.dial = nil
	inboxFeed(t, m,
		proto.InboxItem{Kind: "working", LogicalID: "c", Title: "Index", At: 5},
		proto.InboxItem{Kind: "waiting", LogicalID: "b", Title: "Decide", ProjectCwd: "/repo", Summary: "Ship today?", At: 2},
		proto.InboxItem{Kind: "error", LogicalID: "d", Title: "Tests", Summary: "go test failed", At: 9},
		proto.InboxItem{Kind: "waiting", LogicalID: "a", Title: "First", At: 1})
	ctx, l := sideLayout(m)
	require.That(t, l.InboxRow == l.HomeRow+1 && ctx.InboxCount == 3)
	x, _ := m.sideContent()
	clickAt(t, m, x, l.InboxRow)
	mustContain(t, m, "Inbox", "Decide", "repo", "Ship today?", "go test failed", "Index")
	press(t, m, key(tea.KeyDown), key('k'), key(tea.KeyUp), key('j'))
	require.That(t, m.board.current().LogicalID == "b")
	noQueuedRequest(t, d)
	press(t, m, key('/'))
	typeText(t, m, "ship")
	press(t, m, key(tea.KeyEnter))
	mustNotContain(t, m, "go test failed")
	noQueuedRequest(t, d)
	clickAt(t, m, m.lay.mainX+4, inboxListY)
	tab := m.cur
	require.That(t, !m.board.open && tab.ready && tab.logicalID == "b")
	inboxRequest(t, d, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: "b"})
	inboxRequest(t, d, proto.MethodSessionSubscribe, windowSubscription("b"))
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodSessionModels, f.Method)
	}
	drain(t, m, m.openInbox())
	mustContain(t, m, "ship", "Decide")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur == tab)
	noQueuedRequest(t, d)
	drain(t, m, m.openInbox())
	press(t, m, key('n', tea.ModCtrl))
	require.That(t, !m.board.open && m.cur.editor.Value() == "keep this")
}

func TestInboxProjectChange(t *testing.T) {
	m, _ := wideFixture(t)
	inboxFeed(t, m, proto.InboxItem{Kind: "working", LogicalID: "b", ProjectCwd: "/repo", Cwd: "/trees/feat"})
	drain(t, m, m.openInbox())
	mustContain(t, m, "repo")
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{
		Projects: []proto.Project{{Name: "Orchid", Cwd: "/repo"}},
	}))
	mustContain(t, m, "Orchid/feat")
}

func TestInboxAuthoritativeMark(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	r := proto.InboxItem{Kind: "error", LogicalID: "a", Title: "Lost", Version: "v1"}
	inboxFeed(t, m, r)
	drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{}))
	drain(t, m, m.openInbox())
	mustContain(t, m, "Lost")
	d.on(proto.MethodInboxMark, fixedReply(nil, &proto.Error{Code: proto.CodeConflict, Message: "stale"}))
	mark := m.update(key('r'))
	r.Version = "v2"
	inboxFeed(t, m, r)
	drain(t, m, mark)
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "v1"})
	noQueuedRequest(t, d)
	require.That(t, m.inboxCount() == 1 && m.board.current().Version == "v2")
	mustNotContain(t, m, "u unread")
	press(t, m, key('u'))
	noQueuedRequest(t, d)
	d.on(proto.MethodInboxMark, fixedReply(struct{}{}, nil))
	press(t, m, key('r'))
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "v2"})
	require.That(t, m.inboxCount() == 1)
	inboxFeed(t, m, []proto.InboxItem{}...)
	require.That(t, m.inboxCount() == 0)
	checkGeometry(t, m, 37, 12)
	mustContain(t, m, "No tasks", "u unread")
	press(t, m, key('u'), key('u'))
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "v2", Unread: true})
	noQueuedRequest(t, d)
	mustContain(t, m, "No tasks")
	mustNotContain(t, m, "u unread")
}

func TestInboxManual(t *testing.T) {
	m, d := wideFixture(t)
	r := proto.InboxItem{Kind: "unread", LogicalID: "a", Version: "restored", Manual: true}
	inboxFeed(t, m, r)
	snap := snapshot("a")
	snap.Meta.LogicalID, snap.Meta.Status, snap.Meta.Busy = "a", proto.StatusIdle, false
	d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	queued(d)
	mustContain(t, m, "stream")
	drain(t, m, m.update(tickMsg{}))
	noQueuedRequest(t, d)
	drain(t, m, m.openInbox())
	press(t, m, key('r'))
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "restored"})
}

func TestInboxAliasColumns(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage("en")
	const prefix = "ws://very-long-build-hostname.example.test:"
	m.daemonURL = prefix + "7101/ws"
	other := prefix + "7102/ws"
	m.daemonAliases = map[string]string{m.daemonKey(): "Build", other: "Build"}
	r := proto.InboxItem{Kind: "unread", LogicalID: "same", Title: "Job", Cwd: "/Repo"}
	inboxFeed(t, m, r)
	m.parked[other] = &daemonScope{key: other, url: other, inbox: inboxSnapshot{items: []proto.InboxItem{r}}}
	drain(t, m, m.openInbox())
	checkGeometry(t, m, 48, 14)
	rows := rowsOf(m)
	for i, port := range []string{"7101", "7102"} {
		y := inboxListY + 3*i
		meta := strings.TrimSpace(ansi.Cut(rows[y+1], 2, 48))
		require.That(t, strings.Contains(rows[y], "Job") && strings.HasPrefix(meta, port+" Build (") && strings.HasSuffix(meta, " · Repo"), meta)
	}
	x, y := inboxCell(t, m, "7102 Build")
	require.That(t, strings.Contains(rows[y-1], "Offline") && m.pointerShapeAt(x, y) == pointerText)
	clickAt(t, m, x, y)
	require.That(t, m.board.open && m.board.current().host == m.daemonKey())
	press(t, m, key('h'))
	checkGeometry(t, m, 48, 14)
	mustContain(t, m, "7101 Build (", "7102 Build (")
	press(t, m, key(tea.KeyEscape))

	// With equal ports even the ends of the addresses can be identical.
	third := "ws://another-long-build-hostname.example.test:7102/ws"
	m.daemonAliases[third] = "Build"
	m.parked[third] = &daemonScope{key: third, url: third, inbox: m.parked[other].inbox}
	m.projectInbox()
	checkGeometry(t, m, 37, 14)
	rows = rowsOf(m)
	for i, tag := range []string{"#1", "7101", "#3"} {
		y := inboxListY + 3*i
		require.That(t, strings.HasPrefix(ansi.Cut(rows[y+1], 2, 37), tag+" Build") && strings.Contains(rows[y], "Job"), rows[y], rows[y+1])
	}
	press(t, m, key('h'))
	checkGeometry(t, m, 37, 14)
	mustContain(t, m, "#1 Build (", "#3 Build (")
	m.daemonAliases[other] = "Build QA"
	require.That(t, m.inboxNames()[other] == "Build QA", m.inboxNames()[other])
}

func TestInboxHosts(t *testing.T) {
	m, a := wideFixture(t)
	m.setLanguage("en")
	drain(t, m, m.openRecent(recentTarget{logicalID: "same"}))
	local := m.cur
	queued(a)
	other, addr := newFakeDaemon(t)
	var targets []DaemonTarget
	info := proto.DaemonInfo{PID: 8, StartedAt: 2, Hostname: "stage", DefaultCwd: "/project"}
	switchConnect(m, map[string]proto.DaemonInfo{addr: info}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(addr, "stage", switchCredential, true))
	row := proto.InboxItem{LogicalID: "same", Session: "old", Kind: "error", Version: "remote-v", Title: "Remote", At: 3000}
	other.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{row}}}, nil))
	s := &daemonScope{key: addr, url: addr, watchOnly: true, cards: map[*tab]parkedCard{}}
	m.parked[addr] = s
	watch := func() {
		v := watchStep(t, m.startWatch(s.item(), 0))
		v.skew = 2 * time.Second
		m.receiveWatch(v)
		require.That(t, req(t, other).Method == proto.MethodSessionsLive)
	}
	watch()
	t.Cleanup(func() { m.stopWatch(addr) })
	inboxFeed(t, m, proto.InboxItem{LogicalID: "same", Kind: "error", Title: "Local", At: 1500})
	drain(t, m, m.openInbox())
	mustContain(t, m, "Remote", "Local", "stage")
	require.That(t, m.board.current().Title == "Local")
	press(t, m, key('k'), key('j'))
	require.That(t, len(targets) == 1 && m.board.current().Title == "Remote")
	noQueuedRequest(t, other)
	press(t, m, key('h'))
	require.That(t, m.top() != nil)
	for _, o := range m.top().options {
		if o.value == addr {
			break
		}
		press(t, m, key(tea.KeyDown))
	}
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.board.host == addr && len(m.board.rows) == 1 && len(targets) == 1)
	noQueuedRequest(t, other)
	other.on(proto.MethodInboxMark, fixedReply(struct{}{}, nil))
	press(t, m, key('r'))
	inboxRequest(t, other, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "same", Version: "remote-v"})
	noQueuedRequest(t, a)
	m.stopWatch(addr)
	mustContain(t, m, "Offline", "Remote")
	mustNotContain(t, m, "Enter open", "r mark read", "u unread")
	press(t, m, key(tea.KeyEnter), key('r'), key('u'))
	noQueuedRequest(t, a)
	require.That(t, m.board.open && len(targets) == 1 && m.inboxCount() == 2)
	noQueuedRequest(t, other)
	watch()
	mustContain(t, m, "u unread")
	other.on(proto.MethodInboxMark, fixedReply(nil, &proto.Error{Code: proto.CodeConflict, Message: "stale"}))
	press(t, m, key('u'), key('u'))
	inboxRequest(t, other, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "same", Version: "remote-v", Unread: true})
	noQueuedRequest(t, other)
	noQueuedRequest(t, a)
	mustNotContain(t, m, "u unread")
	dial := m.update(key(tea.KeyEnter))
	// The live handle and status may change while switching hosts.
	row.Session, row.Kind, row.Version = "new", "working", ""
	other.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{row}}}, nil))
	drain(t, m, dial)
	require.That(t, !m.board.open && m.daemonKey() == addr && m.cur.ready && m.cur != local && m.cur.logicalID == "same" && m.workspace.cur == local)
	var opens, subs int
	for _, f := range queued(other) {
		switch f.Method {
		case proto.MethodSessionOpen:
			require.That(t, string(f.Params) == string(raw(proto.SessionOpenParams{LogicalID: "same"})))
			opens++
		case proto.MethodSessionSubscribe:
			subs++
		}
	}
	require.That(t, opens == 1 && subs == 1, opens, subs)
	drain(t, m, m.openInbox())
	require.That(t, m.board.host == addr && len(m.board.rows) == 1 && m.board.current().Title == "Remote")
}

func TestInboxRecentSupersedesReturn(t *testing.T) {
	m, d := wideFixture(t)
	_, addr := newFakeDaemon(t)
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{m.daemonKey(): m.info, addr: {PID: 9, StartedAt: 20}}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(addr, "stage", switchCredential, true))
	// The workspace watch requires a versioned handshake on return.
	m.startDial = m.opts.Connect(DaemonTarget{URL: m.daemonKey(), Token: harnessCredential})
	drain(t, m, m.followChat(daemonItem{key: addr, url: addr}))
	row := proto.InboxItem{Kind: "unread", LogicalID: "older", Version: "v"}
	d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{row}}}, nil))
	m.receiveWatch(watchStep(t, m.startWatch(m.workspace.item(), 0)))
	require.That(t, req(t, d).Method == proto.MethodSessionsLive)
	drain(t, m, m.openInbox())
	require.That(t, m.board.current() != nil && m.board.current().LogicalID == "older")
	dial := m.openInboxChat()
	require.That(t, m.workspace == nil && m.conn == nil && m.afterConnect != nil, "workspace return dial not pending")
	recent := sideItem{scope: &m.daemonScope}
	recent.entry.sum.LogicalID = "newer"
	drain(t, m, m.selectSide(recent))
	require.That(t, m.cur.logicalID == "newer")
	drain(t, m, dial)
	require.That(t, m.cur.logicalID == "newer" && m.cur.ready && m.byLogical("older") == nil, m.cur.logicalID)
}

func TestInboxDialFailure(t *testing.T) {
	m, _ := wideFixture(t)
	d, addr := newFakeDaemon(t)
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{addr: {PID: 9, StartedAt: 20, DefaultCwd: "/project"}}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(addr, "stage", switchCredential, true))
	s := &daemonScope{key: addr, url: addr, watchOnly: true, cards: map[*tab]parkedCard{}}
	m.parked[addr] = s
	row := proto.InboxItem{LogicalID: "a", Kind: "unread", Version: "v"}
	d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{row}}}, nil))
	m.receiveWatch(watchStep(t, m.startWatch(s.item(), 0)))
	t.Cleanup(func() { m.stopWatch(addr) })
	require.That(t, req(t, d).Method == proto.MethodSessionsLive)
	drain(t, m, m.openInbox())
	delayed := m.update(key(tea.KeyEnter))
	require.That(t, m.daemonKey() == addr && m.afterConnect != nil)
	// A later successful reconnection is not another user navigation.
	m.update(retryMsg{gen: m.generation, err: errors.New("offline")})
	drain(t, m, delayed)
	screen(m)
	drain(t, m, m.update(tickMsg{}))
	require.That(t, m.conn != nil && m.cur.logicalID == "" && m.afterConnect == nil)
	for _, f := range queued(d) {
		require.That(t, f.Method != proto.MethodSessionOpen && f.Method != proto.MethodSessionSubscribe && f.Method != proto.MethodInboxMark, f.Method)
	}
}

func TestInboxWatchRestart(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "current", true: "expired"}[changed], func(t *testing.T) {
			m, _ := wideFixture(t)
			d, addr := newFakeDaemon(t)
			var targets []DaemonTarget
			infos := map[string]proto.DaemonInfo{addr: {PID: 9, StartedAt: 20, DefaultCwd: "/project"}}
			switchConnect(m, infos, nil, &targets)
			require.NoError(t, config.AddVerifiedDaemon(addr, "stage", switchCredential, true))
			// This host was visited before the restart. Its last foreground
			// process is not the one that just supplied this handle.
			draft := newTab()
			s := &daemonScope{key: addr, url: addr, visited: true, cur: draft, tabs: []*tab{draft}, cards: map[*tab]parkedCard{}, info: proto.DaemonInfo{PID: 9, StartedAt: 10}}
			m.parked[addr] = s
			row := proto.InboxItem{Session: "temp", Title: "Fresh", Kind: "working", At: 8000}
			d.on(proto.MethodSessionsLive, fixedReply(proto.SessionsLive{Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{row}}}, nil))
			v := watchStep(t, m.startWatch(s.item(), 0))
			v.skew = 3 * time.Second
			m.receiveWatch(v)
			t.Cleanup(func() { m.stopWatch(addr) })
			require.That(t, req(t, d).Method == proto.MethodSessionsLive)
			drain(t, m, m.openInbox())
			require.That(t, m.board.current().At == 5000 && s.info.StartedAt == 10)
			if changed {
				infos[addr] = proto.DaemonInfo{PID: 9, StartedAt: 30, DefaultCwd: "/project"}
			}
			press(t, m, key(tea.KeyEnter))
			subs := 0
			for _, f := range queued(d) {
				require.That(t, f.Method != proto.MethodSessionOpen)
				if f.Method == proto.MethodSessionSubscribe {
					subs++
					require.That(t, string(f.Params) == string(raw(windowSubscription("temp"))))
				}
			}
			if changed {
				require.That(t, subs == 0 && m.cur.session == "")
			} else {
				require.That(t, subs == 1 && m.cur.session == "temp" && m.cur.ready)
			}
		})
	}
}

func TestInboxFailedOpenRetry(t *testing.T) {
	m, d := wideFixture(t)
	r := proto.InboxItem{LogicalID: "a", Kind: "unread", Version: "v"}
	inboxFeed(t, m, r)
	d.on(proto.MethodSessionOpen, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound, Message: "gone"}))
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	tab := m.cur
	require.That(t, !tab.ready)
	screen(m)
	drain(t, m, m.update(tickMsg{}))
	inboxRequest(t, d, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: "a"})
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionOpen, nil)
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur == tab && tab.ready)
	inboxRequest(t, d, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: "a"})
	inboxRequest(t, d, proto.MethodSessionSubscribe, windowSubscription("a"))
}

func TestInboxRestoreAndBinding(t *testing.T) {
	m, d := wideFixture(t)
	r := proto.InboxItem{LogicalID: "a", Session: "a", Kind: "unread", Version: "v"}
	inboxFeed(t, m, r)
	snap := snapshot("a")
	snap.Meta.LogicalID, snap.Meta.Busy, snap.Meta.Status = "a", false, proto.StatusIdle
	d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
	m.opts.Continue = true
	m.recent = []proto.SessionSummary{{LogicalID: "a", Cwd: m.opts.Cwd}}
	drain(t, m, m.continueStartup())
	require.That(t, m.cur.ready)
	queued(d)
	frame := func() { screen(m); drain(t, m, m.update(tickMsg{})) }
	frame()
	noQueuedRequest(t, d)
	m.running = []proto.SessionInfo{{Session: "a", LogicalID: "a", BindingEpoch: 2}}
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	frame()
	noQueuedRequest(t, d)
	m.running = nil
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	screen(m)
	drain(t, m, m.openInbox())
	frame()
	press(t, m, key(tea.KeyEscape))
	frame()
	noQueuedRequest(t, d)
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	screen(m)
	r.Version = "other"
	inboxFeed(t, m, r)
	frame()
	noQueuedRequest(t, d)
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	frame()
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "other"})
	noQueuedRequest(t, d)
}

func TestInboxBackgroundRemoval(t *testing.T) {
	m, d := wideFixture(t)
	drain(t, m, m.openRecent(recentTarget{logicalID: "a"}))
	tab := m.cur
	queued(d)
	inboxFeed(t, m, proto.InboxItem{LogicalID: "b", Kind: "waiting", Title: "Next"})
	drain(t, m, m.openInbox())
	press(t, m, key('/'))
	typeText(t, m, "next")
	press(t, m, key(tea.KeyEnter))
	drain(t, m, m.requestRemoval(tab)) // a delayed archive response
	require.That(t, m.board.open && m.board.current().LogicalID == "b" && m.board.query.Value() == "next" && m.cur != tab)
}

func TestInboxOldTailDoesNotConfirmExit(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	inboxFeed(t, m, proto.InboxItem{Kind: "error", LogicalID: "a", Version: "exit"})
	snap := snapshot("a") // The previous answer is visible, but the exit isn't.
	snap.Meta.LogicalID, snap.Meta.Status, snap.Meta.Busy = "a", proto.StatusIdle, false
	d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	queued(d)
	mustContain(t, m, "stream")
	drain(t, m, m.update(tickMsg{}))
	noQueuedRequest(t, d)
	m.setMessageStyle(config.MessageStyle2)
	m.update(tea.WindowSizeMsg{Width: 4, Height: 8})
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Phase = proto.PhaseFailed })
	inboxRequest(t, d, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: "/project"})
	mustNotContain(t, m, "Backend exited:")
	drain(t, m, m.update(tickMsg{}))
	noQueuedRequest(t, d)
	ticking, _ := m.needsTick(time.Now().Add(time.Minute))
	require.That(t, !ticking, "clipped exit status keeps ticking")
	m.update(tea.WindowSizeMsg{Width: 120, Height: 8})
	mustNotContain(t, m, "stream")
	mustContain(t, m, "Backend exited:")
	drain(t, m, m.update(tickMsg{}))
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "exit"})
}

func TestInboxExitAfterOldError(t *testing.T) {
	m, d := wideFixture(t)
	m.setLanguage("en")
	snap := snapshot("a")
	snap.Meta.LogicalID = "a"
	snap.Items[0].Error, snap.Items[0].Text = true, "previous error"
	d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
	d.on(proto.MethodInboxMark, fixedReply(struct{}{}, nil))
	r := proto.InboxItem{LogicalID: "a", Kind: "working"}
	inboxFeed(t, m, r)
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	queued(d)
	tick := func() { drain(t, m, m.update(tickMsg{})) }
	noMark := func() {
		t.Helper()
		for _, f := range queued(d) {
			require.That(t, f.Method == proto.MethodSessionModels || f.Method == proto.MethodModelsPreview, f.Method)
		}
	}
	unread := func() {
		t.Helper()
		tick()
		mustContain(t, m, "previous error")
		tick()
		noMark()
	}
	r.Kind, r.Version = "error", "exit"
	inboxFeed(t, m, r)
	unread()
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Status, s.Busy = proto.StatusIdle, false })
	unread()
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Phase = proto.PhaseStopping })
	unread()
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Phase, s.ReadOnly, s.Error = proto.PhaseFailed, true, "exit 7" })
	unread()
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.ReadOnly = false })
	tick()
	noMark()
	mustContain(t, m, "Backend exited: exit 7")
	noQueuedRequest(t, d)
	tick()
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "exit"})
	inboxFeed(t, m)
	inboxFeed(t, m, r)
	unread()
}

func TestInboxTrailingGap(t *testing.T) {
	m, d := wideFixture(t)
	m.setMessageStyle(config.MessageStyle2)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 8})
	inboxFeed(t, m, proto.InboxItem{Kind: "unread", LogicalID: "a", Version: "done"})
	snap := snapshot("a")
	snap.Meta.LogicalID, snap.Meta.Status, snap.Meta.Busy = "a", proto.StatusIdle, false
	d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	queued(d)
	mustNotContain(t, m, "stream")
	require.That(t, m.cur.follow && m.lay.bodyHeight == 1)
	drain(t, m, m.update(tickMsg{}))
	noQueuedRequest(t, d)
	ticking, _ := m.needsTick(time.Now().Add(time.Minute))
	require.That(t, !ticking, "blank tail keeps ticking")
	m.update(tea.WindowSizeMsg{Width: 120, Height: 12})
	ticking, _ = m.needsTick(time.Now())
	require.That(t, ticking, "resize must recheck the rendered answer")
	mustContain(t, m, "stream")
	drain(t, m, m.update(tickMsg{}))
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "done"})
}

func TestInboxToastCoversReply(t *testing.T) {
	m, d := wideFixture(t)
	m.update(tea.WindowSizeMsg{Width: 60, Height: 15})
	inboxFeed(t, m, proto.InboxItem{Kind: "unread", LogicalID: "a", Version: "done"})
	snap := snapshot("a")
	snap.Meta.LogicalID, snap.Meta.Status, snap.Meta.Busy = "a", proto.StatusIdle, false
	d.on(proto.MethodSessionSubscribe, fixedReply(snap, nil))
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	queued(d)
	mustContain(t, m, "stream")
	m.notice(strings.Repeat("x", 900))
	mustNotContain(t, m, "stream")
	drain(t, m, m.update(tickMsg{}))
	noQueuedRequest(t, d)
	m.toast.until = time.Now().Add(-time.Second)
	drain(t, m, m.update(tickMsg{}))
	noQueuedRequest(t, d)
	ticking, _ := m.needsTick(time.Now())
	require.That(t, ticking, "expiry must recheck the uncovered frame")
	mustContain(t, m, "stream")
	drain(t, m, m.update(tickMsg{}))
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "done"})
}

func inboxFirstAnswer(m *Model, meta *proto.SessionMeta) tea.Cmd {
	return event(m, proto.EventSessionPatch, proto.Patch{
		Session: "a", Revision: m.cur.snapshot.Revision + 1, Meta: meta,
		Items: &proto.ItemsPatch{Start: 1, Items: []view.Item{
			{ID: "q", Role: "user", Text: "Question"},
			{ID: "first", Role: "assistant", Text: "First answer"},
		}},
	})
}

func TestInboxPatchBeforeResult(t *testing.T) {
	for _, ahead := range []string{"current", "modified", "lastUserAt"} {
		t.Run(ahead, func(t *testing.T) {
			m, d := wideFixture(t)
			r := proto.InboxItem{Kind: "working", LogicalID: "a", Session: "a"}
			inboxFeed(t, m, r)
			drain(t, m, m.openInbox())
			press(t, m, key(tea.KeyEnter))
			queued(d)
			meta := m.cur.snapshot.Meta
			meta.Status, meta.Busy = proto.StatusIdle, false
			drain(t, m, inboxFirstAnswer(m, &meta))
			frame := func() { mustContain(t, m, "First answer"); drain(t, m, m.update(tickMsg{})) }
			frame()
			noQueuedRequest(t, d)
			live := meta.SessionInfo
			switch ahead {
			case "modified":
				live.Modified++
			case "lastUserAt":
				live.LastUserAt++
			}
			r.Kind, r.Version = "unread", "done"
			drain(t, m, event(m, proto.EventSessionsLive, proto.SessionsLive{
				Sessions: []proto.SessionInfo{live}, Inbox: &proto.InboxSnapshot{Items: []proto.InboxItem{r}},
			}))
			inboxRequest(t, d, proto.MethodSessionsList, proto.SessionsListParams{ByLastUser: true, Indexed: true, Limit: sessionPageSize})
			inboxRequest(t, d, proto.MethodSessionsDirs, proto.DirsParams{Limit: 50})
			frame()
			if ahead != "current" {
				noQueuedRequest(t, d)
				ticking, _ := m.needsTick(time.Now().Add(time.Minute))
				require.That(t, !ticking, "waiting for a fresh patch keeps ticking")
				patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.SessionInfo = live })
				frame()
			}
			inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "done"})
			frame()
			noQueuedRequest(t, d)
		})
	}
}

func TestInboxVisibleChat(t *testing.T) {
	m, d := wideFixture(t)
	r := proto.InboxItem{Kind: "working", LogicalID: "a", Session: "a", Title: "Work"}
	inboxFeed(t, m, r)
	drain(t, m, m.openInbox())
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.cur.ready)
	queued(d)
	d.on(proto.MethodInboxMark, fixedReply(struct{}{}, nil))
	frame := func() { screen(m); drain(t, m, m.update(tickMsg{})) }
	r.Kind, r.Version = "unread", "done"
	inboxFeed(t, m, r)
	frame()
	noQueuedRequest(t, d)
	m.cur.follow = false
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Status = proto.StatusIdle; s.Busy = false })
	frame()
	noQueuedRequest(t, d)
	m.cur.follow = true
	mustContain(t, m, "stream")
	frame()
	noQueuedRequest(t, d)
	// Replacing the suffix without changing the reply isn't new content.
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: m.cur.snapshot.Revision + 1,
		Items: &proto.ItemsPatch{Items: m.cur.snapshot.Items}}))
	frame()
	noQueuedRequest(t, d)
	m.cur.follow = false
	drain(t, m, inboxFirstAnswer(m, nil))
	frame()
	noQueuedRequest(t, d)
	m.cur.follow = true
	drain(t, m, m.openHelp())
	frame()
	noQueuedRequest(t, d)
	press(t, m, key(tea.KeyEscape))
	noQueuedRequest(t, d)
	drain(t, m, m.update(tea.BlurMsg{}))
	frame()
	noQueuedRequest(t, d)
	drain(t, m, m.update(tea.FocusMsg{}))
	mustContain(t, m, "First answer")
	frame()
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "done"})
	frame()
	noQueuedRequest(t, d)
	r.Version = "next"
	inboxFeed(t, m, r)
	frame()
	noQueuedRequest(t, d)
	// Idle metadata alone still isn't a reply when it precedes the live result.
	r.Kind, r.Version = "working", ""
	inboxFeed(t, m, r)
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Working.Active = true })
	patchMeta(t, m, "a", func(s *proto.SessionMeta) { s.Working.Active = false })
	frame()
	noQueuedRequest(t, d)
	r.Kind, r.Version = "unread", "second"
	inboxFeed(t, m, r)
	frame()
	noQueuedRequest(t, d) // merely toggling Working did not replace the previous answer
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: m.cur.snapshot.Revision + 1,
		Items: &proto.ItemsPatch{Start: 3, Items: []view.Item{{ID: "second", Role: "assistant", Text: "New answer"}}}}))
	frame()
	mustContain(t, m, "New answer")
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "second"})
	noQueuedRequest(t, d)
	inboxFeed(t, m)
	screen(m)
	ticking, every := m.needsTick(time.Now().Add(time.Minute))
	require.That(t, !ticking, "idle chat still ticking after read", every)
	drain(t, m, m.openInbox())
	press(t, m, key('u'))
	inboxRequest(t, d, proto.MethodInboxMark, proto.InboxMarkParams{LogicalID: "a", Version: "second", Unread: true})
}

func TestInboxOrderAndWidth(t *testing.T) {
	m, _ := wideFixture(t)
	var items []proto.InboxItem
	for i, kind := range []string{"working", "error", "unread", "waiting", "waiting", "error", "unread", "working"} {
		items = append(items, proto.InboxItem{LogicalID: itoa(i), Kind: kind, At: int64(i + 1), Title: "测试" + itoa(i), Summary: strings.Repeat("长", 200)})
	}
	inboxFeed(t, m, items...)
	drain(t, m, m.openInbox())
	for i, id := range []string{"3", "4", "5", "1", "6", "2", "7", "0"} {
		require.That(t, m.board.rows[i].LogicalID == id, i)
	}
	press(t, m, key('j'), key('j'))
	updated := append(items, proto.InboxItem{LogicalID: "added", Kind: "waiting", At: 1})
	inboxFeed(t, m, updated...)
	require.That(t, m.board.current().LogicalID == "5")
	press(t, m, key(tea.KeyEscape))
	inboxFeed(t, m, items...) // the row above disappeared while reading a chat
	drain(t, m, m.openInbox())
	require.That(t, m.board.current().LogicalID == "5", m.board.current().LogicalID)
	for _, w := range []int{160, 80, 37, 11, 1} {
		checkGeometry(t, m, w, 19)
	}
}
