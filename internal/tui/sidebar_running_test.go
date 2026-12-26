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
	t.Parallel()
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
		rows := m.sideEntries()
		require.That(t, len(rows) == 3 && rows[0].sum.LogicalID == first && rows[1].sum.LogicalID == second && rows[2].sum.LogicalID == third, rows)
		return rows
	}
	check("a", "b", "c")
	m.running = append(m.running, proto.SessionInfo{LogicalID: "c", Session: "live", Modified: 4, Name: "Updated"})
	rows := check("c", "a", "b")
	require.That(t, rows[0].name == "Updated" && rows[0].sum.Modified == 4 && m.recent[2].Modified == 1, rows[0])
	m.running = m.running[:1]
	m.recent[0].ParentLogicalID = "c"
	m.recent[1].Modified = 2
	rows = check("c", "a", "b")
	require.That(t, rows[1].depth == 1, rows[1])
}

func TestActiveProjectRows(t *testing.T) {
	t.Parallel()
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
	ctx, layout := sideLayout(m)
	s := m.sideChoices()
	rows := m.sessionRows(s, layout)
	require.That(t, ctx.OpenCount == 3 && rows[0].Project == "agent" && rows[1].Project == "mogu" && rows[2].Project == "agent", "expected one card per tab in tab order")
	x, width := m.sideContent()
	closeX := x + width - 2
	m.update(tea.MouseMotionMsg{X: closeX, Y: layout.OpenStart + 1})
	require.That(t, m.sessionRows(s, layout)[0].Hovered, "project row should hover its session")
	m.sidebarClick(closeX, layout.OpenStart+1)
	require.That(t, m.cur == a && len(m.listedTabs()) == 3, "project row should activate, not close")
	m.sidebarClick(closeX+1, layout.OpenStart)
	require.That(t, len(m.listedTabs()) == 3, "right padding closed the session")
	m.sideFocus, m.choice = true, m.activeChoice()
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.cur == b, "keyboard skipped a session")
	m.sidebarClick(x, layout.OpenStart+2*render.SidebarSessionRows)
	require.That(t, m.cur == c, "title click did not follow tab order")

	for i := 0; i < 12; i++ {
		m.activate(add("/work/a"))
	}
	m.sideFocus, m.choice = true, m.activeChoice()
	_, layout = sideLayout(m)
	require.That(t, layout.OpenOffset > 0 && layout.OpenOffset+layout.OpenCount == len(m.listedTabs()), "last card was not scrolled into view")
	m.sideFocus = false
	m.sidebarWheel(layout.OpenStart, -100)
	m.sidebarClick(x, layout.OpenStart+1)
	require.That(t, m.cur == a, "scrolling back lost row mapping")
}

func TestActiveCardBackend(t *testing.T) {
	t.Parallel()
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
	cards := func() []render.SessionRow { return m.sessionRows(m.sideChoices(), render.SidebarLayout{}) }
	rows := cards()
	require.That(t, rows[0].Backend == "" && rows[1].Backend == "", "catalog and next selection should not count as another active backend")
	b.snapshot.Meta.ActiveRoute = "B"
	rows = cards()
	require.That(t, rows[0].Backend == "studio" && rows[1].Backend == "Remote Lab", "expected source fallback and advertised name", rows)
	b.footer.models.Routes[1].BackendName = "studio"
	rows = cards()
	require.That(t, rows[0].Backend == "studio" && rows[1].Backend == "studio", "display names must not decide whether to show backends", rows)
	b.snapshot.Meta = proto.SessionMeta{}
	rows = cards()
	require.That(t, rows[0].Backend == "" && rows[1].Backend == "", "unknown backend should not trigger labels")
}

func TestActiveCardElapsed(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	m.skew = time.Minute
	tab := m.addTab("/work")
	tab.explicit, tab.ready, tab.session = true, true, "s"
	meta := &tab.snapshot.Meta
	s := m.sideChoices()
	elapsed := func() string { return m.sessionRows(s, render.SidebarLayout{})[0].Elapsed }
	meta.Working = view.Working{Active: true, Started: time.Now().Add(m.skew - 3*time.Second)}
	meta.Status = proto.StatusWorking
	require.That(t, elapsed() == "3s", "running time should use the daemon clock")
	meta.Status = proto.StatusWaiting
	meta.Working.Started = time.Now().Add(m.skew - 12*time.Minute - 2*time.Second)
	require.That(t, elapsed() == "12m2s", "waiting should keep the current run time")
	meta.Status = proto.StatusIdle
	require.That(t, elapsed() == "", "idle card showed a timer")
	tab.unread = true
	require.That(t, elapsed() == "", "done card showed a timer")
	meta.Working.Active, tab.sending = false, true
	require.That(t, elapsed() == "", "new send reused the last run time")
}

func TestParkedCardElapsed(t *testing.T) {
	t.Parallel()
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
	elapsed := func() string { return m.sessionRows(m.sideChoices(), render.SidebarLayout{})[0].Elapsed }
	require.That(t, elapsed() == "3m0s", "lost the active timer before the first background list")
	row := proto.SessionInfo{Session: "s", LogicalID: "id", Status: proto.StatusWaiting}
	update := func() { m.updateParked(s, s.info, []proto.SessionInfo{row}, nil) }
	update()
	require.That(t, elapsed() == "", "an old daemon's list cannot confirm the previous start")
	ok, _ := m.needsTick(time.Now())
	require.That(t, !ok, "idle foreground should not tick for a waiting row without a timer")
	row.WorkingStartedAt = time.Now().Add(s.skew - 65*time.Second).UnixMilli()
	update()
	require.That(t, elapsed() == "1m5s")
	ok, delay := m.needsTick(time.Now())
	require.That(t, ok && delay <= time.Second, "the background waiting timer must tick with an idle foreground")
	row.Status = proto.StatusIdle
	update()
	require.That(t, elapsed() == "")
	row.Status = proto.StatusWorking
	row.WorkingStartedAt = time.Now().Add(s.skew - 2*time.Second).UnixMilli()
	update()
	require.That(t, elapsed() == "2s", "new run reused a previous start")
	ok, delay = m.needsTick(time.Now())
	require.That(t, ok && delay == frameEvery, "background work should animate with an idle foreground")
}

func TestLiveWorkUsesSummariesBeyondBackgroundLimit(t *testing.T) {
	t.Parallel()
	m, _ := wideFixture(t)
	draft := m.cur
	list := make([]proto.SessionInfo, 100)
	for i := range list {
		list[i] = proto.SessionInfo{Session: fmt.Sprint(i), Status: proto.StatusWorking, Cwd: "/work"}
	}
	m.acceptLive(list)
	s := m.sideChoices()
	require.That(t, len(m.tabs) == 1+maxBackground && len(m.summaries) == 100-maxBackground && s.activeCount() == 100)
	list[99].Status = proto.StatusWaiting
	m.acceptLive(append(list, proto.SessionInfo{Session: "later", Cwd: "/another", Status: proto.StatusWorking}))
	s = m.sideChoices()
	require.That(t, m.cur == draft && s.open[0].session == "later" && s.open[100].summary.Status == proto.StatusWaiting)
	m.selectActive(s, 100)
	require.That(t, m.cur.session == "99" && m.cur.subscribing && m.sideChoices().activeCount() == 101)
}

func TestInitialLiveTabs(t *testing.T) {
	t.Parallel()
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
	m.closeTab(m.tabs[2])
	list.Sessions = append(list.Sessions, proto.SessionInfo{Session: "later", Status: proto.StatusWorking})
	event(m, proto.EventSessionsLive, list)
	m.disconnected()
	m.liveReady(list)
	require.That(t, len(m.tabs) == 2 && m.byHandle("one") == nil && m.byHandle("later") == nil && m.sideChoices().open[0].session == "later", "later event or reconnect opened tabs again")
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
	t.Parallel()
	m, _ := wideFixture(t)
	m.projects = []proto.Project{{Cwd: "/work/a", Name: "agent"}}
	m.addTab("/work/a").session = "s"
	_, layout := sideLayout(m)
	rows := m.sessionRows(m.sideChoices(), layout)
	require.Thatf(t, rows[0].Host == "" && rows[0].Project == "agent" && rows[0].Backend == "", "single daemon should not be labeled: %+v", rows[0])
	m.info.Hostname = "box\x1b[31m"
	require.That(t, m.hostLabel(m.daemonKey(), m.daemonURL, m.info.Hostname, false) == "box", "hostname should win over local/address and be sanitized")
	m.daemonAliases = map[string]string{m.daemonKey(): "Mine"}
	require.That(t, m.hostLabel(m.daemonKey(), m.daemonURL, m.info.Hostname, false) == "Mine", "alias should win")
	other := &daemonScope{key: "ws://10.0.0.2:8765/ws", url: "ws://10.0.0.2:8765/ws", info: proto.DaemonInfo{Hostname: "Mine"}}
	names := m.hostNames([]*daemonScope{other}, true)
	require.Thatf(t, names[other.key] == "Mine (10.0.0.2:8765)" && names[m.daemonKey()] != names[other.key], "duplicates not told apart: %v", names)
	remote := m.allocTab("/other")
	other.cards = map[*tab]parkedCard{remote: {title: "other"}}
	m.parked[other.key] = other
	m.tabs = m.tabs[:1] // only the unlisted startup draft on this machine
	rows = m.sessionRows(m.sideChoices(), layout)
	require.Thatf(t, len(rows) == 1 && rows[0].Name == "other" && rows[0].Host == "", "single parked host labeled: %+v", rows)
}

func TestActiveIncomingQuestions(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.acceptLive(nil)
	draft := m.cur
	draft.editor.SetValue("my draft")
	a := proto.SessionInfo{Session: "a", Status: proto.StatusWaiting, Cwd: "/another", Title: "First question", Phase: proto.PhaseLive}
	b := proto.SessionInfo{Session: "b", Status: proto.StatusWaiting, Cwd: "/project", Title: "Second question", Phase: proto.PhaseLive}
	hidden := proto.SessionInfo{Session: "hidden", LogicalID: "hidden", Status: proto.StatusWaiting, Cwd: "/another", Hidden: true}
	m.projects = []proto.Project{{Name: "Other project", Cwd: a.Cwd}}
	drain(t, m, m.acceptLive([]proto.SessionInfo{a, b, hidden, b}))
	ctx, layout := sideLayout(m)
	rows := m.sessionRows(m.sideChoices(), layout)
	require.That(t, ctx.OpenCount == 2 && len(rows) == 2 && rows[0].Name == a.Title && rows[0].Status == "input" && rows[0].Project == "Other project", rows)
	require.That(t, len(m.tabs) == 1 && m.cur == draft, "discovery created a tab")
	noQueuedRequest(t, d)

	// A reply elsewhere removes the first row. Keep the selection on b.
	m.sideFocus, m.choice = true, m.sideChoices().last()
	a.Status = proto.StatusIdle
	drain(t, m, m.acceptLive([]proto.SessionInfo{a, b}))
	require.That(t, m.choice == m.sideChoices().last() && m.sideChoices().activeCount() == 1)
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
	require.That(t, m.sideChoices().activeCount() == 1 && len(m.summaries) == 0, "opened session listed twice")
}

func TestClosedWorkNeedsAttention(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.acceptLive(nil)
	r := proto.SessionInfo{Session: "q", Cwd: "/other", Status: proto.StatusWorking, Phase: proto.PhaseLive}
	rememberClosed(&m.closedLive, r.Session, "working")
	m.acceptLive([]proto.SessionInfo{r})
	r.LogicalID = "durable"
	m.acceptLive([]proto.SessionInfo{r})
	require.That(t, m.closedLive[liveKey(r)] == "working")
	r.Status = proto.StatusWaiting
	m.acceptLive([]proto.SessionInfo{r})
	require.That(t, len(m.summaries) == 1 && len(m.tabs) == 1, "question hidden or focused")
	noQueuedRequest(t, d)
}

func TestActiveDismissIncomingQuestion(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.acceptLive(nil)
	r := proto.SessionInfo{Session: "q", Cwd: "/other", Title: "Incoming", Status: proto.StatusWaiting, Phase: proto.PhaseLive}
	update := func() { drain(t, m, m.acceptLive([]proto.SessionInfo{r})) }
	update()
	ctx, layout := sideLayout(m)
	require.That(t, ctx.OpenCount == 1)
	x, w := m.sideContent()
	m.update(tea.MouseMotionMsg{X: x + w - 2, Y: layout.OpenStart})
	drain(t, m, m.sidebarClick(x+w-2, layout.OpenStart))
	require.That(t, m.sideChoices().activeCount() == 0 && len(m.tabs) == 1)
	// A just-saved session gets a durable identity while it waits.
	r.LogicalID = "saved"
	update()
	require.That(t, m.sideChoices().activeCount() == 0)
	r.Status = proto.StatusIdle
	update()
	r.Status = proto.StatusWaiting
	update()
	require.That(t, m.sideChoices().activeCount() == 1)
	noQueuedRequest(t, d)
	m.sideFocus, m.choice = true, m.sideChoices().last()
	r.Status = proto.StatusWorking
	update()
	require.That(t, m.choice == m.sideChoices().last() && m.sideChoices().activeCount() == 1 && m.sideChoices().open[0].session == r.Session)
}
