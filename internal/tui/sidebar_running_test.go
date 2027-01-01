package tui

import (
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSideEntriesOrder(t *testing.T) {
	var m Model
	m.recent = []proto.SessionSummary{
		{LogicalID: "a", Modified: 3},
		{LogicalID: "b", Modified: 3},
		{LogicalID: "c", Modified: 1},
		{LogicalID: "waiting", Modified: 1},
	}
	m.recentPages.pages = []sessionPage{{start: 3, waiting: true}}
	m.running = []proto.SessionInfo{{LogicalID: "waiting", Session: "pending", Modified: 5}}
	check := func(first, second, third string) []sideEntry {
		t.Helper()
		rows := sessionEntries(&m)
		require.That(t, len(rows) == 3 && rows[0].sum.LogicalID == first && rows[1].sum.LogicalID == second && rows[2].sum.LogicalID == third, rows)
		return rows
	}
	check("a", "b", "c")
	m.running = append(m.running, proto.SessionInfo{LogicalID: "c", Session: "live", Modified: 4, Title: "Updated"})
	rows := check("a", "b", "c")
	require.That(t, sessionLines(&m)[2].Name == "Updated" && rows[2].sum.Modified == 4 && m.recent[2].Modified == 1, rows[2])
	m.running = m.running[:1]
	m.recent[0].ParentLogicalID = "c"
	m.recent[1].Modified = 2
	rows = check("c", "a", "b")
	require.That(t, rows[1].sum.ParentLogicalID == "c" && !sessionLines(&m)[1].Indented, rows[1])
}

func TestActiveProjectRows(t *testing.T) {
	m, _ := wideFixture(t)
	m.projects = []proto.Project{{Cwd: "/work/a", Name: "agent"}, {Cwd: "/work/b", Name: "mogu"}}
	add := func(cwd string) *tab {
		tab := m.addTab(cwd)
		tab.explicit = true
		tab.editor.SetValue("unsent")
		return tab
	}
	a, b, c := add("/work/a"), add("/work/b"), add("/work/a/client")
	m.activate(b)
	rows := sessionLines(m)
	require.That(t, len(rows) == 3 && rows[0].Project == "agent" && rows[1].Project == "mogu" && rows[2].Project == "agent", "expected one card per tab in tab order")
	sideLayout(m)
	x, width := m.sideContent()
	closeX := x + width - 2
	m.update(tea.MouseMotionMsg{X: closeX, Y: sessionY(m, 0)})
	_, choices, _ := m.sidebarLayout(m.height)
	require.That(t, choices.items[sessionChoice(m, 0)-sideList].row.Hovered, "session row hover")
	m.sidebarClick(closeX, sessionY(m, 0))
	require.That(t, m.cur == a && len(m.listedTabs()) == 3, "project row should activate, not close")
	m.sidebarClick(closeX+1, sessionY(m, 0))
	require.That(t, len(m.listedTabs()) == 3, "right padding closed the session")
	m.sideFocus, m.choice = true, m.activeChoice()
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.cur == b, "keyboard skipped a session")
	m.sidebarClick(x, sessionY(m, 2))
	require.That(t, m.cur == c, "title click did not follow tab order")

	for i := 0; i < 32; i++ {
		m.activate(add("/work/a"))
	}
	m.sideFocus, m.choice = true, m.activeChoice()
	_, layout := sideLayout(m)
	require.That(t, layout.HistoryOffset > 0 && layout.HistoryOffset+layout.HistoryCount == layout.HistoryTotal, "last session was not scrolled into view")
	m.sideFocus = false
	m.sidebarWheel(layout.HistoryStart, -100)
	m.sidebarClick(x, sessionY(m, 0))
	require.That(t, m.cur == a, "scrolling back lost row mapping")
}

func TestActiveCardBackend(t *testing.T) {
	m, _ := wideFixture(t)
	a, b := m.addTab("/work"), m.addTab("/work")
	a.session, b.session = "a", "b"
	a.snapshot.Meta.Source = "studio"
	b.footer.modelsFor = b.session
	b.footer.models.Routes = []proto.ModelRoute{
		{RouteID: "A", BackendID: "studio", BackendName: "Studio"}, {RouteID: "B", BackendID: "remote", BackendName: "Remote Lab"},
	}
	b.snapshot.Meta.Source = "mixed"
	b.snapshot.Meta.ActiveRoute, b.nextRouteID = "A", "B"
	m.info.Backends = map[string]view.BackendIdentity{"studio": {Short: "ST"}, "remote": {Short: "RM"}}
	rows := sessionLines(m)
	require.That(t, rows[0].Short == "ST" && rows[1].Short == "ST", "next selection should not change the owner")
	b.snapshot.Meta.ActiveRoute = "B"
	rows = sessionLines(m)
	require.That(t, rows[0].Short == "ST" && rows[1].Short == "RM", rows)
	b.footer.models.Routes[1].BackendName = "studio"
	require.That(t, sessionLines(m)[1].Short == "RM", "display names must not decide identity")
	b.snapshot.Meta = proto.SessionMeta{}
	require.That(t, sessionLines(m)[1].Short == "", "unknown backend should not trigger labels")
}

func TestActiveRowAge(t *testing.T) {
	m, _ := wideFixture(t)
	m.skew = time.Minute
	tab := m.addTab("/work")
	tab.explicit, tab.ready, tab.session = true, true, "s"
	meta := &tab.snapshot.Meta
	meta.Modified = time.Now().Add(m.skew - 5*time.Minute).UnixMilli()
	row := func() render.SessionRow { return sessionLines(m)[0] }
	meta.Working = view.Working{Active: true, Started: time.Now().Add(m.skew - 3*time.Second)}
	meta.Status = proto.StatusWorking
	require.That(t, row().Status == "working" && row().Age == "")
	meta.Status = proto.StatusWaiting
	require.That(t, row().Status == "input" && row().Age == "")
	meta.Status, meta.Working.Active = proto.StatusIdle, false
	require.That(t, row().Age == "5m", "age should use daemon clock, not run start")
	tab.unread = true
	require.That(t, row().Status == "done" && row().Age == "5m")
	tab.sending = true
	require.That(t, row().Status == "working" && row().Age == "")
}

func TestParkedRowActivity(t *testing.T) {
	m, _ := wideFixture(t)
	m.lay.sideW = 32
	// Park an active snapshot, leaving the foreground idle.
	m.skew = 30 * time.Minute
	tab := m.addTab("/work")
	tab.session, tab.logicalID, tab.explicit, tab.ready = "s", "id", true, true
	tab.snapshot.Meta.Status = proto.StatusWorking
	tab.snapshot.Meta.Working = view.Working{Active: true, Started: time.Now().Add(m.skew - 3*time.Minute)}
	s := m.parkScope()
	m.freshScope(false, "ws://other:8765/ws")
	tab.ready = false
	m.parked[s.key] = s
	m.watches[s.key] = &daemonWatch{online: true}
	rowState := func() render.SessionRow { return sessionLines(m)[0] }
	require.That(t, rowState().Status == "working" && rowState().Age == "")
	row := proto.SessionInfo{Session: "s", LogicalID: "id", Status: proto.StatusWaiting}
	update := func() { m.updateParked(s, s.info, []proto.SessionInfo{row}) }
	update()
	require.That(t, rowState().Status == "input" && rowState().Age == "")
	ok, _ := m.needsTick(time.Now())
	require.That(t, !ok, "idle foreground should not tick for a waiting row without a timer")
	row.WorkingStartedAt = time.Now().Add(s.skew - 65*time.Second).UnixMilli()
	update()
	require.That(t, rowState().Status == "input" && rowState().Age == "")
	ok, delay := m.needsTick(time.Now())
	require.That(t, ok && delay <= time.Second, "the background waiting timer must tick with an idle foreground")
	row.Status = proto.StatusIdle
	update()
	require.That(t, rowState().Status == "done" && rowState().Age == "")
	row.Status = proto.StatusWorking
	row.WorkingStartedAt = time.Now().Add(s.skew - 2*time.Second).UnixMilli()
	update()
	require.That(t, rowState().Status == "working" && rowState().Age == "")
	ok, delay = m.needsTick(time.Now())
	require.That(t, ok && delay == frameEvery, "background work should animate with an idle foreground")
}

func TestLiveWorkUsesSummariesBeyondBackgroundLimit(t *testing.T) {
	m, _ := wideFixture(t)
	draft := m.cur
	list := make([]proto.SessionInfo, 100)
	for i := range list {
		list[i] = proto.SessionInfo{Session: fmt.Sprint(i), Status: proto.StatusWorking, Cwd: "/work"}
	}
	m.acceptLive(list)
	require.That(t, len(m.tabs) == 1+maxBackground && len(m.summaries) == 100-maxBackground && len(m.sidebarSessions()) == 100)
	list[99].Status = proto.StatusWaiting
	m.acceptLive(append(list, proto.SessionInfo{Session: "later", Cwd: "/another", Status: proto.StatusWorking}))
	items := m.sidebarSessions()
	require.That(t, m.cur == draft && items[0].entry.session == "later" && items[100].row.Status == "input")
	m.selectSide(items[100])
	require.That(t, m.cur.session == "99" && m.cur.subscribing && len(m.sidebarSessions()) == 101)
}

func TestInitialLiveTabs(t *testing.T) {
	m, _ := wideFixture(t)
	cur, cwd := m.cur, m.opts.Cwd
	m.sideFocus = true
	cur.editor.SetValue("draft") // a draft in progress keeps the view
	existing := m.addTab(cwd)
	existing.file = "/saved"
	list := proto.SessionsLive{Sessions: []proto.SessionInfo{
		{Session: "one", Cwd: "/work/other", Status: proto.StatusIdle},
		{Session: "existing", File: "/saved"},
		{Session: "two", File: "/other/file", Cwd: "/work/second", Status: proto.StatusWorking},
		{Session: "one", Cwd: "/work/other"},
	}}
	event(m, proto.EventSessionsLive, list)
	require.That(t, len(m.tabs) == 3 && m.tabs[2].session == "two" && m.tabs[2].cwd == "/work/second" && m.tabs[2].subscribing && m.byHandle("one") == nil, "live handles not subscribed in order or already-open file duplicated")
	require.That(t, m.cur == cur && m.opts.Cwd == cwd && m.sideFocus && cur.draftOnly(), "background open changed the current project, tab, draft or focus")
	background := m.tabs[2]
	list.Sessions = append(list.Sessions, proto.SessionInfo{Session: "later", Status: proto.StatusWorking})
	event(m, proto.EventSessionsLive, list)
	m.disconnected()
	m.liveReady(list)
	require.That(t, len(m.tabs) == 3 && m.tabs[2] == background && m.byHandle("one") == nil && m.byHandle("later") == nil && m.sidebarSessions()[0].entry.session == "later", "later event or reconnect opened tabs again")
	// An untouched draft stays selected; live sessions open in the background.
	m.switchDaemon("other", false, "ws://other", m.dial)
	m.liveReady(list)
	require.Thatf(t, m.byHandle("later") != nil && m.byHandle("one") == nil && m.cur.session == "", "new daemon did not open its live tabs in the background: %q", m.cur.session)
	// Unless startup names its own session.
	m.switchDaemon("third", false, "ws://third", m.dial)
	m.startup, m.opts.Continue = true, true
	m.liveReady(list)
	require.That(t, m.byHandle("two") != nil && m.byHandle("one") == nil && m.cur.session == "", "--continue lost to the first live session")
}

func TestActiveHostNames(t *testing.T) {
	m, _ := wideFixture(t)
	m.projects = []proto.Project{{Cwd: "/work/a", Name: "agent"}}
	m.addTab("/work/a").session = "s"
	rows := sessionLines(m)
	require.Thatf(t, rows[0].Host == "" && rows[0].Project == "agent" && rows[0].Short == "", "single daemon should not be labeled: %+v", rows[0])
	m.info.Hostname = "box\x1b[31m"
	require.That(t, m.hostLabel(m.daemonKey(), m.daemonURL, m.info.Hostname, false) == "box", "hostname should win over local/address and be sanitized")
	m.daemonAliases = map[string]string{m.daemonKey(): "Mine"}
	require.That(t, m.hostLabel(m.daemonKey(), m.daemonURL, m.info.Hostname, false) == "Mine", "alias should win")
	other := &daemonScope{key: "ws://10.0.0.2:8765/ws", url: "ws://10.0.0.2:8765/ws", info: proto.DaemonInfo{Hostname: "Mine"}}
	names := m.hostNames([]*daemonScope{other}, true)
	require.Thatf(t, names[other.key] == "Mine (10.0.0.2:8765)" && names[m.daemonKey()] != names[other.key], "duplicates not told apart: %v", names)
	remote := m.allocTab("/other")
	remote.session = "other"
	remote.snapshot.Meta.Title = "other"
	other.cards = map[*tab]parkedCard{remote: {}}
	m.parked[other.key] = other
	m.tabs = m.tabs[:1] // only the unlisted startup draft on this machine
	rows = sessionLines(m)
	require.Thatf(t, len(rows) == 1 && rows[0].Name == "other" && rows[0].Host == names[other.key], "wrong parked host label: %+v", rows)
}

func TestActiveIncomingQuestions(t *testing.T) {
	m, d := wideFixture(t)
	m.acceptLive(nil)
	draft := m.cur
	draft.editor.SetValue("my draft")
	a := proto.SessionInfo{Session: "a", Status: proto.StatusWaiting, Cwd: "/another", Title: "First question", Phase: proto.PhaseLive}
	b := proto.SessionInfo{Session: "b", Status: proto.StatusWaiting, Cwd: "/project", Title: "Second question", Phase: proto.PhaseLive}
	hidden := proto.SessionInfo{Session: "hidden", LogicalID: "hidden", Status: proto.StatusWaiting, Cwd: "/another", Hidden: true}
	m.projects = []proto.Project{{Name: "Other project", Cwd: a.Cwd}}
	drain(t, m, m.acceptLive([]proto.SessionInfo{a, b, hidden, b}))
	rows := sessionLines(m)
	require.That(t, len(rows) == 2 && rows[0].Name == a.Title && rows[0].Status == "input" && rows[0].Project == "Other project", rows)
	require.That(t, len(m.tabs) == 1 && m.cur == draft, "discovery created a tab")
	noQueuedRequest(t, d)

	// A reply elsewhere removes the first row. Keep the selection on b.
	m.sideFocus, m.choice = true, sessionChoice(m, len(m.sidebarSessions())-1)
	a.Status = proto.StatusIdle
	drain(t, m, m.acceptLive([]proto.SessionInfo{a, b}))
	require.That(t, m.choice == sessionChoice(m, len(m.sidebarSessions())-1) && len(m.sidebarSessions()) == 1)
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		v := snapshot(b.Session)
		v.Meta.SessionInfo = b
		return v, nil
	})
	press(t, m, key(tea.KeyEnter))
	var ref proto.SessionRef
	expect(t, d, proto.MethodSessionSubscribe, &ref)
	require.That(t, ref.Session == b.Session && m.cur.session == b.Session && draft.editor.Value() == "my draft")
	require.That(t, len(m.sidebarSessions()) == 1 && len(m.summaries) == 0, "opened session listed twice")
}

func TestLiveWorkNeedsAttention(t *testing.T) {
	m, d := wideFixture(t)
	m.acceptLive(nil)
	r := proto.SessionInfo{Session: "q", Cwd: "/other", Status: proto.StatusWorking, Phase: proto.PhaseLive}
	m.acceptLive([]proto.SessionInfo{r})
	r.LogicalID = "durable"
	m.acceptLive([]proto.SessionInfo{r})
	require.That(t, len(m.summaries) == 1 && m.summaries[0].logicalID == "durable")
	r.Status = proto.StatusWaiting
	m.acceptLive([]proto.SessionInfo{r})
	require.That(t, len(m.summaries) == 1 && len(m.tabs) == 1, "question hidden or focused")
	noQueuedRequest(t, d)
}

func TestActiveIncomingQuestionStatusChanges(t *testing.T) {
	m, d := wideFixture(t)
	m.acceptLive(nil)
	r := proto.SessionInfo{Session: "q", Cwd: "/other", Title: "Incoming", Status: proto.StatusWaiting, Phase: proto.PhaseLive}
	update := func() { drain(t, m, m.acceptLive([]proto.SessionInfo{r})) }
	update()
	require.That(t, len(m.sidebarSessions()) == 1 && len(m.tabs) == 1)
	// A just-saved session gets a durable identity while it waits.
	r.LogicalID = "saved"
	update()
	require.That(t, len(m.sidebarSessions()) == 1 && m.summaries[0].logicalID == "saved")
	r.Status = proto.StatusIdle
	update()
	r.Status = proto.StatusWaiting
	update()
	require.That(t, len(m.sidebarSessions()) == 1)
	noQueuedRequest(t, d)
	m.sideFocus, m.choice = true, sessionChoice(m, len(m.sidebarSessions())-1)
	r.Status = proto.StatusWorking
	update()
	require.That(t, m.choice == sessionChoice(m, len(m.sidebarSessions())-1) && len(m.sidebarSessions()) == 1 && m.sidebarSessions()[0].entry.session == r.Session)
}
