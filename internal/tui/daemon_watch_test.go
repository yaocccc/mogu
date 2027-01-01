package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure/securetest"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// A watch command may wait indefinitely for unsolicited traffic. Drive only
// one message at a time; drain handles ordinary foreground RPCs separately.
func watchStep(t *testing.T, cmd tea.Cmd) watchMsg {
	t.Helper()
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		v, ok := msg.(watchMsg)
		require.Thatf(t, ok, "expected watch update, got %T", msg)
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("watch timed out")
		return watchMsg{}
	}
}

// watchClosed fails with why unless v's connection closes within a second.
func watchClosed(t *testing.T, v watchMsg, why string) {
	t.Helper()
	select {
	case <-v.conn.Done():
	case <-time.After(time.Second):
		t.Fatal(why)
	}
}

func TestActiveParkPendingTitle(t *testing.T) {
	m, _ := activeFixture(t)
	live := make([]proto.SessionInfo, maxBackground+1)
	for i := range live {
		id := fmt.Sprint(i)
		live[i] = proto.SessionInfo{Session: "h" + id, LogicalID: id, Status: proto.StatusWorking, Modified: int64(i + 1)}
	}
	drain(t, m, m.acceptLive(live))
	require.That(t, len(m.summaries) == 1 && m.summaries[0].logicalID == "0")
	drain(t, m, m.acceptLive(nil))
	s := m.parkScope()
	require.That(t, s.openedLive && len(m.summaries) == 1)
	w := &daemonWatch{item: s.item(), conn: m.conn}
	require.That(t, m.watchTitles(s, w) != nil, "new watch lost pending overflow title after parking")
}

func TestActiveFollowedPendingTitles(t *testing.T) {
	t.Run("startup", func(t *testing.T) { followedPendingTitles(t, false) })
	t.Run("reconnect", func(t *testing.T) { followedPendingTitles(t, true) })
}

func followedPendingTitles(t *testing.T, reconnect bool) {
	m, _ := activeFixture(t)
	b := &fakeDaemon{requests: make(chan proto.Frame, 8), handlers: map[string]handler{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := securetest.Accept(w, r, switchCredential)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var f proto.Frame
			if securetest.Read(r.Context(), c, &f) != nil {
				return
			}
			b.requests <- f
			if securetest.Write(r.Context(), c, b.reply(f)) != nil {
				return
			}
			if f.Method == proto.MethodSessionsList {
				_ = securetest.Write(r.Context(), c, proto.Frame{Event: proto.EventSessionsChanged})
			}
		}
	}))
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{url: {PID: 13, StartedAt: 10}}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(url, "Build", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(url, true))
	b.on(proto.MethodSessionsLive, liveRows(
		proto.SessionInfo{Session: "h", LogicalID: "remote", Status: proto.StatusWorking},
		proto.SessionInfo{Session: "n", LogicalID: "named", Title: "Known", Status: proto.StatusWorking},
	))
	b.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "remote"}, {LogicalID: "named", Title: "Known"}}, Total: 2, TitlesPending: true}, nil
	})
	first := watchStep(t, m.followOnStartup())
	m.receiveWatch(first)
	first.live = nil
	b.on(proto.MethodSessionsLive, liveRows())
	initial, ok := m.receiveWatch(first)().(tea.BatchMsg)
	require.That(t, ok && len(initial) == 2, "expected a title lookup when work finishes")
	early := watchStep(t, initial[0])
	require.That(t, early.listed.TitlesPending && m.receiveWatch(early) == nil)
	next := initial[1]
	require.That(t, len(queued(b)) == 2)
	s := m.parked[url]
	card := s.tabs[0]
	require.That(t, card.logicalID == "remote" && card.summary.Title == "")
	if reconnect {
		// Drop the first reader before it can consume sessions.changed.
		fresh := watchStep(t, m.startWatch(first.watch.item, 0))
		batch, ok := m.receiveWatch(fresh)().(tea.BatchMsg)
		require.That(t, ok && len(batch) == 2, "expected catch-up and one reader")
		early := watchStep(t, batch[0])
		require.That(t, early.listed.TitlesPending && m.receiveWatch(early) == nil)
		calls := queued(b)
		require.That(t, len(calls) == 2 && calls[0].Method == proto.MethodSessionsLive && calls[1].Method == proto.MethodSessionsList, calls)
		p, err := decode[proto.SessionsListParams](calls[1].Params)
		require.NoError(t, err)
		require.That(t, p.Indexed && slices.Equal(p.LogicalIDs, []string{"remote"}), p)
		first.titles = map[string]int{"remote": card.id}
		first.listed = proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{{LogicalID: "remote", Title: "Stale"}}}
		require.That(t, m.receiveWatch(first) == nil && card.summary.Title == "")
		next = batch[1]
	}
	answerActive(b, proto.SessionSummary{LogicalID: "remote", Title: "Remote task"})
	local := &proto.SessionInfo{LogicalID: "remote", Status: proto.StatusIdle}
	m.summaries = []*tab{{logicalID: "remote", summary: local}}
	changed := watchStep(t, next)
	batch, ok := m.receiveWatch(changed)().(tea.BatchMsg)
	require.That(t, ok && len(batch) == 2, "expected a title lookup alongside the watch")
	reply := watchStep(t, batch[0])
	// A second hint during the request must not start another lookup once resolved.
	m.receiveWatch(watchStep(t, batch[1]))
	require.That(t, m.receiveWatch(reply) == nil && local.Title == "" && !slices.ContainsFunc(s.tabs, func(t *tab) bool { return t.pendingTitle != nil }))
	calls := queued(b)
	require.That(t, len(calls) == 1 && calls[0].Method == proto.MethodSessionsList, calls)
	p, err := decode[proto.SessionsListParams](calls[0].Params)
	require.NoError(t, err)
	require.That(t, p.Indexed && slices.Equal(p.LogicalIDs, []string{"remote"}), p)
	require.That(t, card.summary.Title == "Remote task" && parkedTitle(m, s, card) == "Remote task", s.cards[card])
}

func TestActiveFollowedLateTitles(t *testing.T) {
	m, _ := activeFixture(t)
	s := &daemonScope{cards: make(map[*tab]parkedCard)}
	var list proto.SessionsListResult
	requested := map[string]int{}
	for _, id := range []string{"live", "hidden", "removed", "replaced", "blank"} {
		card := m.addSummary(s, proto.SessionInfo{LogicalID: id, Status: proto.StatusIdle}, 1)
		card.pendingTitle = card.summary
		requested[id] = card.id
		row := proto.SessionSummary{LogicalID: id, Title: "Late"}
		switch id {
		case "live":
			card.summary.Session = "running"
		case "hidden":
			s.hidden = map[string]bool{id: true}
		case "removed":
			delete(s.cards, card)
		case "replaced":
			copy := *card.summary
			card.summary = &copy
		case "blank":
			row.Title = ""
		}
		list.Sessions = append(list.Sessions, row)
	}
	list.Total = len(list.Sessions)
	s.updateTitles(s.tabs, requested, list)
	require.That(t, len(s.cards) == 4)
	for _, card := range s.tabs {
		require.That(t, card.pendingTitle == nil && card.summary.Title == "" && parkedTitle(m, s, card) != "Late", card.logicalID)
	}
}

func TestMultiDaemonActive(t *testing.T) {
	m, a := wideFixture(t)
	m.setLanguage(i18n.English)
	m.acceptLive(nil)
	original := focusLive(t, m, a, "a")
	original.editor.SetValue("private draft A")
	focusLive(t, m, a, "other").unread = true
	keyA := m.daemonKey()
	b := &fakeDaemon{requests: make(chan proto.Frame, 64), handlers: map[string]handler{}, opened: map[string]proto.SessionInfo{}}
	footer := func(pct float64) proto.Frame {
		v := proto.UsageFooter{Footer: &view.QuotaFooter{Title: "QUOTA", Meters: []view.QuotaMeter{{Label: "Codex", Percent: pct}}}}
		return proto.Frame{Event: proto.EventUsageFooterChanged, Data: raw(v)}
	}
	nowB := time.Now().Add(-2 * time.Hour)
	row := proto.SessionInfo{Session: "a", LogicalID: "shared", Cwd: "/project", Title: "Build B", Status: proto.StatusWorking,
		WorkingStartedAt: nowB.Add(-132 * time.Second).UnixMilli()}
	list := proto.SessionsLive{Sessions: []proto.SessionInfo{row, {Session: "secret", Title: "Hidden B", Status: proto.StatusWaiting, Hidden: true}}}
	b.on(proto.MethodSessionsLive, liveRows())
	b.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		var ref proto.SessionRef
		_ = json.Unmarshal(f.Params, &ref)
		s := snapshot(ref.Session)
		s.Meta.LogicalID, s.Meta.Title = row.LogicalID, row.Title
		return s, nil
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := securetest.Accept(w, r, switchCredential)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var f proto.Frame
			if securetest.Read(r.Context(), c, &f) != nil {
				return
			}
			b.requests <- f
			res := b.reply(f)
			watching := f.Method == proto.MethodSessionsLive && strings.Contains(string(res.Result), "Build B")
			if watching {
				_ = securetest.Write(r.Context(), c, footer(42))
			}
			if securetest.Write(r.Context(), c, res) != nil {
				return
			}
			if watching {
				_ = securetest.Write(r.Context(), c, footer(77))
				s := row
				s.Status, s.Title = proto.StatusWaiting, "Approval B"
				extra := proto.SessionInfo{Session: "c", LogicalID: "other", Title: "New work", Status: proto.StatusWorking,
					WorkingStartedAt: nowB.Add(-9 * time.Second).UnixMilli()}
				_ = securetest.Write(r.Context(), c, proto.Frame{Event: proto.EventSessionsLive, Data: raw(proto.SessionsLive{Sessions: []proto.SessionInfo{s, extra}})})
				_ = securetest.Write(r.Context(), c, proto.Frame{Event: proto.EventProjectsChanged, Data: raw(proto.ProjectsResult{Projects: []proto.Project{{Name: "Renamed B", Cwd: "/project"}}})})
				_ = securetest.Write(r.Context(), c, proto.Frame{Event: proto.EventSessionsChanged})
			}
		}
	}))
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{url: {PID: 8, StartedAt: 2, Now: nowB.UnixMilli(), DefaultCwd: "/project"}}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(url, "Bee", switchCredential, true))
	m.openDaemonMenu()
	press(t, m, key(tea.KeyDown))
	require.That(t, len(targets) == 0)
	press(t, m, key('w'))
	require.That(t, len(targets) == 0 && len(m.watches) == 0)
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.daemonKey() == url)
	bee := focusLive(t, m, b, "a")
	require.That(t, bee != original && bee.logicalID == row.LogicalID)
	rows := sessionLines(m)
	require.That(t, len(rows) == 3 && sessionTabs(m)[0] == bee, rows)
	originalIndex := slices.Index(sessionTabs(m), original)
	require.That(t, originalIndex >= 1 && rows[originalIndex].Name == "Title a" && rows[0].Name == "Build B" && rows[0].Host == "Bee" && rows[originalIndex].Host != "" && rows[originalIndex].Host != rows[0].Host)
	flush(b)
	// An item from A must not target B's identically named handle for
	// rename or delete. Exiting must also protect the parked draft.
	m.sideFocus, m.choice = true, sessionChoice(m, originalIndex)
	for _, ch := range []string{"f2", "delete"} {
		drain(t, m, m.sidebarKey(ch))
		require.That(t, m.top() == nil && m.cur == bee)
	}
	m.sideFocus = false
	press(t, m, key('d', tea.ModCtrl))
	require.That(t, m.top() != nil && m.top().session == "" && !m.quitting)
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.cur == bee && original.editor.Value() == "private draft A")
	noRequest(t, b)
	b.on(proto.MethodSessionsLive, func(f proto.Frame) (any, *proto.Error) { return list, nil })
	b.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		var q proto.SessionsListParams
		_ = json.Unmarshal(f.Params, &q)
		if q.Cursor == "more-b" {
			return proto.SessionsListResult{Total: 2, Sessions: []proto.SessionSummary{{Title: "Older B", File: "/project/older-b.jsonl"}}}, nil
		}
		return proto.SessionsListResult{Total: 2, Next: "more-b", Sessions: []proto.SessionSummary{{Title: "Updated B", File: "/project/b.jsonl"}}}, nil
	})
	// Select A by keyboard without first choosing the daemon. Run the
	// actual switch command, then drive each socket's pump independently.
	m.sideFocus, m.choice = true, sessionChoice(m, originalIndex)
	m.manualPump = false
	batch := m.sidebarKey("enter")().(tea.BatchMsg)
	m.manualPump = true
	drain(t, m, batch[0])
	flush(a) // foreground reattachment completed before the watch starts
	first := watchStep(t, batch[1])
	next := m.handle(first)
	// Even an update before the first live list belongs to the workspace,
	// not to the active chat's daemon. It must not replace the live list.
	mustContain(t, m, "42%")
	next = m.handle(watchStep(t, next))
	mustContain(t, m, "77%")
	mustNotContain(t, m, "42%")
	// The browsed workspace's footer comes from its own daemon, not A's.
	_, meters := m.footerMeters()
	require.Thatf(t, len(meters) == 1 && meters[0].RemainingPercent == 77 && m.info.QuotaFooter == nil, "workspace footer %+v, foreground %+v", meters, m.info.QuotaFooter)
	require.That(t, m.cur == original && m.cur.editor.Value() == "private draft A" && m.daemonKey() == keyA)
	require.That(t, req(t, b).Method == proto.MethodSessionsLive)
	require.That(t, m.parked[url].cards[bee].status == "working" && len(sessionTabs(m)) == 3)
	m.skew = time.Hour
	original.snapshot.Meta.Working.Active = true
	original.snapshot.Meta.Working.Started = time.Now().Add(m.skew - 44*time.Second)
	rows = sessionLines(m)
	require.That(t, rows[0].Status == "working" && rows[0].Age == "" && rows[originalIndex].Age == "", rows)
	skewB := m.parked[url].skew
	update := watchStep(t, next)
	// The selected workspace keeps receiving its own changes over the
	// live-list connection, without consulting the remote chat's client.
	project := watchStep(t, m.handle(update))
	history := watchStep(t, m.handle(project))
	refresh := m.handle(history)().(tea.BatchMsg)
	drain(t, m, refresh[0])
	var params proto.SessionsListParams
	expect(t, b, proto.MethodSessionsList, &params)
	ws, _ := sideLayout(m)
	require.That(t, params.Indexed && params.Limit == 20, params)
	mustNotContain(t, m, "1/2", "^R more")
	require.Thatf(t, params.ProjectCwd == "" && params.Cwd == "" && m.sidebarScope().projects[0].Name == "Renamed B" && slices.Contains(sessionNames(m), "Updated B") && ws.Connected && ws.DaemonName == "Bee", "workspace was not updated: %+v", ws)
	drain(t, m, recentButton(t, m, render.HistoryMore))
	expect(t, b, proto.MethodSessionsList, &params)
	require.That(t, params.Cursor == "more-b" && params.ProjectCwd == "" && params.Cwd == "" && params.Indexed && params.Limit == 20, params)
	require.That(t, slices.Contains(sessionNames(m), "Updated B") && slices.Contains(sessionNames(m), "Older B"), sessionNames(m))
	noRequest(t, a)
	rows = sessionLines(m)
	require.That(t, len(rows) == 6 && rows[1].Status == "input" && rows[1].Name == "Approval B" && rows[0].Name == "New work", rows)
	require.That(t, m.parked[url].skew == skewB && rows[1].Age == "" && rows[0].Age == "", rows)
	require.That(t, m.byHandle("a") == original && original.meta().Title != "Approval B" && m.daemonKey() == keyA)
	drain(t, m, m.history())
	expect(t, a, proto.MethodSessionsList, nil)
	flush(a)
	// Repeated monitor updates keep the new row without stealing focus.
	m.handle(update)
	require.That(t, len(sessionTabs(m)) == 4 && m.cur == original)
	noRequest(t, a)
	noRequest(t, b)
	// Completion leaves a readable card. Open it by stable ID even if
	// the old handle has been reclaimed since the background update.
	m.handle(watchMsg{watch: first.watch, conn: first.conn, info: first.info})
	require.That(t, len(sessionTabs(m)) == 4 && m.parked[url].cards[bee].status == "done")
	require.That(t, m.parked[url].cards[bee].started.IsZero())
	// The replacement daemon has the same endpoint and a new process
	// identity. Returning to the workspace still resolves by logical ID.
	switchConnect(m, map[string]proto.DaemonInfo{url: {PID: 12, StartedAt: 3, DefaultCwd: "/project"}}, nil, &targets)
	b.on(proto.MethodSessionsLive, liveRows())
	b.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) {
		s := row
		s.Session = "fresh"
		return proto.SessionOpened{Session: s}, nil
	})
	x, _ := m.sideContent()
	drain(t, m, m.sidebarClick(x, sessionY(m, slices.IndexFunc(m.sidebarSessions(), func(i sideItem) bool { return i.tab == bee }))))
	var opened proto.SessionOpenParams
	expect(t, b, proto.MethodSessionOpen, &opened)
	var ref proto.SessionRef
	expect(t, b, proto.MethodSessionSubscribe, &ref)
	require.That(t, opened.LogicalID == "shared" && ref.Session == "fresh" && m.cur == bee && bee.ready && m.daemonKey() == url && m.form == nil)
	require.That(t, original.editor.Value() == "private draft A" && m.cur.editor.Value() == "" && slices.Contains(sessionTabs(m), original))
	watchClosed(t, first, "watch still connected after foreground attach")
	require.That(t, m.handle(update) == nil && m.cur.session == "fresh")
	// On the next visit, deleting a bookmark releases the parked feed.
	m.manualPump = false
	batch = chooseKey(t, m, keyA)().(tea.BatchMsg)
	m.manualPump = true
	drain(t, m, batch[0])
	resumed := watchStep(t, batch[1])
	m.handle(resumed)
	m.handle(watchMsg{watch: first.watch})
	require.That(t, resumed.conn != nil && m.watches[url] == resumed.watch && m.cur == original && m.cur.editor.Value() == "private draft A")
	m.openDaemonMenu()
	press(t, m, key(tea.KeyDown), key(tea.KeyRight), key(tea.KeyDown), key(tea.KeyEnter), key('y'))
	require.That(t, m.watches[url] == nil && m.parked[url] == nil && m.handle(resumed) == nil && len(sessionTabs(m)) == 2)
	watchClosed(t, resumed, "deleting the daemon did not stop its watch")
}

func TestActiveKeepsWorkspace(t *testing.T) {
	m, a := wideFixture(t)
	keyA := m.daemonKey()
	b, keyB := newFakeDaemon(t)
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{keyB: {PID: 8, StartedAt: 2, DefaultCwd: "/bee"}}, nil, &targets)
	require.NoError(t, config.SetDaemonAlias(keyA, "Host A"))
	require.NoError(t, config.AddVerifiedDaemon(keyB, "Host B", switchCredential, true))
	for d, cwd := range map[*fakeDaemon]string{a: "/project", b: "/bee"} {
		d.on(proto.MethodSessionsLive, liveRows())
		d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
			var ref proto.SessionRef
			_ = json.Unmarshal(f.Params, &ref)
			s := snapshot(ref.Session)
			s.Meta.Cwd, s.Meta.Title, s.Meta.LogicalID = cwd, "Chat "+cwd, ref.Session
			return s, nil
		})
		d.on(proto.MethodProjectsList, func(proto.Frame) (any, *proto.Error) {
			return proto.ProjectsResult{Projects: []proto.Project{{Name: "Project " + cwd, Cwd: cwd}}}, nil
		})
		d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
			var l proto.SessionsListResult
			for i := 0; i < 30; i++ {
				l.Sessions = append(l.Sessions, proto.SessionSummary{LogicalID: fmt.Sprintf("history-%d", i), Cwd: cwd, File: fmt.Sprintf("%s/%d.jsonl", cwd, i), Title: fmt.Sprintf("History %s %d", cwd, i)})
			}
			l.Total = len(l.Sessions)
			return l, nil
		})
	}
	aTab := focusLive(t, m, a, "a")
	drain(t, m, chooseKey(t, m, keyB))
	bTab := focusLive(t, m, b, "a")
	drain(t, m, chooseKey(t, m, keyA))
	drain(t, m, recentButton(t, m, render.HistoryMore))
	m.side.historyOffset = 3
	before, _ := sideLayout(m)
	beforeNames := sessionNames(m)
	require.Thatf(t, m.sidebarScope().projects[0].Name == "Project /project" && before.DaemonName == "Host A" && len(beforeNames) >= 30 && before.HistoryOffset == 3, "workspace fixture: %+v", before)
	visitB := func() {
		t.Helper()
		flush(a)
		flush(b)
		bTab.unread = true // a viewed idle tab outside loaded history is intentionally absent
		at := slices.IndexFunc(m.sideChoices().items, func(i sideItem) bool { return i.tab == bTab })
		require.That(t, at >= 0, "unread B not reachable")
		m.sideFocus, m.choice = true, sideList+at
		drain(t, m, m.sidebarKey("enter"))
		require.That(t, m.cur == bTab && bTab.ready && m.daemonKey() == keyB)
		flush(b)
		noRequest(t, a)
	}
	visitB()
	ctx, layout := sideLayout(m)
	require.Thatf(t, m.sidebarScope().projects[0].Name == "Project /project" && m.sidebarScope().cwd == "/project" && ctx.DaemonName == before.DaemonName && slices.Equal(sessionNames(m)[:30], beforeNames[:30]) && ctx.HistoryOffset == before.HistoryOffset, "chat replaced workspace: %+v", ctx)
	last, err := config.LastDaemon()
	require.NoError(t, err)
	require.That(t, last == keyA)
	st := m.openDaemonMenuAt(0)
	name, _ := m.daemonCard(st, 0)
	require.That(t, name == "Host A" && len(st.items) == 1 && st.items[0].key == keyB)
	m.closeDaemonMenu()
	typeText(t, m, "only B")
	press(t, m, key(tea.KeyEnter))
	var prompt proto.SubmitParams
	expect(t, b, proto.MethodSessionSubmit, &prompt)
	require.That(t, prompt.Session == "a" && prompt.Text == "only B")
	drain(t, m, m.abort())
	expect(t, b, proto.MethodSessionAbort, nil)
	noRequest(t, a)
	flush(b)
	// Mouse selection from RECENTS still opens the saved row on A.
	x, _ := m.sideContent()
	_, layout = sideLayout(m)
	want := "history-1"
	drain(t, m, m.sidebarClick(x, historyY(m, want)))
	// Reconnecting A also resolves its existing tab by logical ID.
	for _, id := range []string{aTab.logicalID, want} {
		var opened proto.SessionOpenParams
		expect(t, a, proto.MethodSessionOpen, &opened)
		require.That(t, opened.LogicalID == id && opened.File == "", opened, id)
	}
	require.That(t, m.cur.logicalID == want && m.cur.ready && m.daemonKey() == keyA && m.workspace == nil)
	noRequest(t, b)

	visitB()
	_, layout = sideLayout(m)
	drain(t, m, m.sidebarClick(x, layout.NewRow))
	require.That(t, m.cur.draftOnly() && m.cur.cwd == "/project" && m.daemonKey() == keyA)
	seedDraft(m)
	typeText(t, m, "new on A")
	press(t, m, key(tea.KeyEnter))
	var created proto.SessionNewParams
	expect(t, a, proto.MethodSessionNew, &created)
	require.That(t, created.Cwd == "/project")
	noRequest(t, b)

	visitB()
	drain(t, m, m.openProjectPicker())
	expect(t, a, proto.MethodProjectsList, nil)
	require.That(t, m.picker != nil && m.projects[0].Name == "Project /project")
	m.picker = nil
	noRequest(t, b)

	visitB()
	m.sideFocus, m.choice = true, sideList+slices.IndexFunc(m.sideChoices().items, func(i sideItem) bool { return i.entry.sum.File != "" && i.scope == m.workspace })
	want = m.sideChoices().items[m.choice-sideList].entry.sum.File
	drain(t, m, m.sidebarKey("delete"))
	expect(t, a, proto.MethodSessionsDeletePreview, nil)
	press(t, m, key('y'))
	var deleted proto.SessionsDeleteParams
	expect(t, a, proto.MethodSessionsDelete, &deleted)
	require.That(t, deleted.File == want)
	noRequest(t, b)

	visitB()
	// Retiring the last remote chat must not strand a default draft on B.
	drain(t, m, m.requestRemoval(bTab))
	expect(t, b, proto.MethodSessionUnsubscribe, nil)
	require.That(t, m.workspace == nil && m.daemonKey() == keyA)
	drain(t, m, chooseKey(t, m, keyB))
	flush(b)
	bTab = focusLive(t, m, b, "a")
	drain(t, m, chooseKey(t, m, keyA))

	visitB()
	// Explicitly selecting the chat owner in the daemon menu moves the
	// workspace too, without disrupting the focused conversation.
	drain(t, m, chooseKey(t, m, keyB))
	ctx, _ = sideLayout(m)
	require.That(t, ctx.DaemonName == "Host B" && m.sidebarScope().cwd == "/bee" && m.cur == bTab && m.workspace == nil)
	aTab.unread = true
	drain(t, m, m.selectSide(m.sidebarSessions()[slices.IndexFunc(m.sidebarSessions(), func(i sideItem) bool { return i.tab == aTab })]))
	ctx, _ = sideLayout(m)
	require.That(t, m.cur == aTab && m.sidebarScope().cwd == "/bee" && ctx.DaemonName == "Host B")
}

func TestDaemonWatchLifecycle(t *testing.T) {
	m, _ := wideFixture(t)
	life, cancel := context.WithCancel(m.ctx)
	defer cancel()
	m.ctx = life
	b, url := newFakeDaemon(t)
	var targets []DaemonTarget
	nowB := time.Now().Add(-time.Hour)
	infos := map[string]proto.DaemonInfo{url: {Now: nowB.UnixMilli()}, m.startURL: m.info}
	switchConnect(m, infos, nil, &targets)
	b.on(proto.MethodSessionsLive, liveRows(proto.SessionInfo{Session: "s", LogicalID: "id", Status: proto.StatusWorking,
		WorkingStartedAt: nowB.Add(-time.Minute).UnixMilli()}))
	require.NoError(t, config.AddVerifiedDaemon(url, "", switchCredential, true))
	it := daemonItem{key: url, url: url, saved: true, ready: true}
	require.That(t, m.startWatch(it, 0) == nil)
	// The re-pair below will restore this parked workspace, including its draft.
	original := m.currentScope()
	m.freshScope(false, url)
	m.visited = true
	m.parked[url] = m.parkScope()
	m.loadScope(original)
	v := watchStep(t, m.startWatch(it, 0))
	next := m.handle(v)
	elapsed := func() time.Duration {
		item := m.sidebarSessions()[0]
		return time.Now().Add(item.scope.skew).Sub(item.scope.cards[item.tab].started).Truncate(time.Second)
	}
	require.That(t, elapsed() == time.Minute && sessionLines(m)[0].Status == "working" && sessionLines(m)[0].Age == "")
	v.conn.Close()
	retry := m.handle(watchStep(t, next))
	require.That(t, m.watches[url].retry > 0 && !m.watches[url].online)
	infos[url] = proto.DaemonInfo{Now: nowB.Add(10 * time.Second).UnixMilli()}
	v = watchStep(t, retry)
	m.handle(v)
	require.That(t, m.watches[url].online && elapsed() == 70*time.Second && sessionLines(m)[0].Status == "working" && sessionLines(m)[0].Age == "", "reconnect should remeasure skew without restarting the run")
	m.stopWatch(it.key)
	require.That(t, m.watches[url] == nil && m.handle(v) == nil)
	watchClosed(t, v, "stopping the monitor did not close connection")
	_, rejected := newGuardedDaemon(t)
	require.NoError(t, config.AddVerifiedDaemon(rejected, "", switchCredential, true))
	m.parked[rejected] = &daemonScope{key: rejected, url: rejected, visited: true}
	refusal := watchStep(t, m.startWatch(m.parked[rejected].item(), 0))
	require.That(t, m.handle(refusal) == nil && m.watches[rejected].refused)
	saved, err := config.SavedDaemonToken(rejected)
	require.That(t, err == nil && saved == switchCredential)
	v = watchStep(t, m.startWatch(it, 0))
	m.handle(v)
	m.openPairForm(url, "")
	m.pairDaemon = fakePair(make(chan pairCall, 1), "123456", nil)
	typeText(t, m, testPairInvite)
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.watches[url] == nil && m.handle(v) == nil)
	watchClosed(t, v, "re-pairing did not stop the old watch")
	require.That(t, m.daemonKey() == url && m.conn != nil && targets[len(targets)-1].Token == testCredential)
	require.That(t, m.watches[rejected] != nil && m.watches[rejected].refused)
	m.startDial = m.opts.Connect(DaemonTarget{URL: m.startURL, Token: harnessCredential})
	v = watchStep(t, m.startWatch(m.parked[m.startKey].item(), 0))
	m.handle(v)
	require.That(t, v.conn != nil && m.watches[m.startKey].online)
	cancel()
	watchClosed(t, v, "watch outlived application")
}

func TestWatchFormerWorkspaceLatePage(t *testing.T) {
	m, front := wideFixture(t)
	m.setLanguage("en")
	m.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Local"}}
	owner, remote := modelFixture(t)
	s := owner.parkScope()
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{s.url: s.info}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(s.url, "Build", switchCredential, true))
	w := &daemonWatch{item: s.item(), online: true, conn: owner.conn}
	m.workspace, m.parked[s.key], m.watches[s.key] = s, s, w
	child := proto.SessionInfo{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
	remote.on(proto.MethodSessionsLive, liveRows(child))
	m.updateParked(s, s.info, []proto.SessionInfo{child})
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Private"})
	late := m.loadRecent(s, "", "")()
	wantPages(t, remote, proto.SessionsListParams{ByLastUser: true})

	// The socket remains valid after selecting the guest as workspace.
	// Its newer ID lookup confirms the old workspace's parent is archived.
	m.promoteChat()
	remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
	batch := m.receiveWatch(watchMsg{watch: w, conn: owner.conn, recent: true})().(tea.BatchMsg)
	m.receiveWatch(watchStep(t, batch[0]))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
	want := []string{"Subtask waiting", "Local"}
	require.That(t, slices.Equal(sessionNames(m), want), sessionNames(m))

	drain(t, m, m.update(late))
	require.That(t, slices.Equal(sessionNames(m), want), "late workspace page changed visibility", sessionNames(m))
	require.That(t, !s.recentPages.busy && len(s.recent) == 0, "obsolete page updated the parked cursor chain")
	move(m, 3, sessionY(m, 0))
	mustNotContain(t, m, "Private", "Archive", "Delete")
	noQueuedRequest(t, remote)
	clickWatchedChild(t, m, remote, s.key)
	noQueuedRequest(t, front)
}

func clickWatchedChild(t *testing.T, m *Model, remote *fakeDaemon, key string) {
	t.Helper()
	clickAt(t, m, 3, sessionY(m, 0))
	require.That(t, m.daemonKey() == key && m.cur.logicalID == "child" && m.cur.ready, "click did not open the remote child")
	var opened []string
	for _, f := range queued(remote) {
		if f.Method == proto.MethodSessionOpen {
			p, err := decode[proto.SessionOpenParams](f.Params)
			require.NoError(t, err)
			opened = append(opened, p.LogicalID)
		}
	}
	require.That(t, slices.Equal(opened, []string{"child"}), opened)
}

func TestWatchStaleRecentParentVisibility(t *testing.T) {
	for _, scenario := range []string{"parked", "refreshing workspace", "click during refresh", "writer left"} {
		t.Run(scenario, func(t *testing.T) {
			m, front := wideFixture(t)
			m.setLanguage("en")
			remote, url := newFakeDaemon(t)
			info := proto.DaemonInfo{StartedAt: 1, DefaultCwd: "/remote"}
			var targets []DaemonTarget
			switchConnect(m, map[string]proto.DaemonInfo{url: info}, nil, &targets)
			require.NoError(t, config.AddVerifiedDaemon(url, "Build", switchCredential, true))
			c, err := client.Dial(m.ctx, url, switchCredential)
			require.NoError(t, err)
			defer c.Close()
			s := &daemonScope{key: url, url: url, info: info, visited: true, openedLive: true, cards: map[*tab]parkedCard{}}
			s.cur = m.allocTab("/remote")
			s.tabs = []*tab{s.cur}
			s.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Private"}}
			w := &daemonWatch{item: s.item(), online: true, conn: c}
			m.parked[url], m.watches[url] = s, w
			child := proto.SessionInfo{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
			remote.on(proto.MethodSessionsLive, liveRows(child))
			remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}}, nil))
			msg := watchMsg{watch: w, conn: c, info: info}
			var page tea.Cmd
			switch scenario {
			case "refreshing workspace", "click during refresh":
				m.workspace = s
				move(m, 3, sessionY(m, 0))
				_, ok := m.sidebarTooltipBox()
				require.That(t, ok, "expected a tooltip before the live update")
				change := msg
				change.recent = true
				refresh := m.receiveWatch(change)
				require.That(t, s.recentPages.busy, "expected a workspace refresh")
				page = refresh().(tea.BatchMsg)[0]
			case "writer left":
				parent := proto.SessionInfo{Session: "main", LogicalID: "owner", Status: proto.StatusIdle}
				m.updateParked(s, info, []proto.SessionInfo{parent, child})
			}

			// A parked page can predate an archive. A waiting child may
			// appear before the next page arrives, or without a new page.
			msg.live = []proto.SessionInfo{child}
			cmd := m.receiveWatch(msg)
			if page != nil {
				// Neither the new head nor the ID lookup has arrived. The
				// previous page must not supply a title or a parent target.
				if got := sessionNames(m); !slices.Equal(got, []string{"Subtask waiting"}) {
					t.Errorf("unverified workspace page exposed %v", got)
				}
				move(m, 3, sessionY(m, 0))
				if _, ok := m.sidebarTooltipBox(); ok {
					t.Error("unverified parent offered management actions")
				}
				head := page().(watchRecentMsg)
				wantPages(t, remote, proto.SessionsListParams{ByLastUser: true})
				if scenario == "click during refresh" {
					titles := watchStep(t, cmd().(tea.BatchMsg)[0])
					wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
					clickWatchedChild(t, m, remote, url)
					drain(t, m, m.watchRecentReady(head))
					drain(t, m, m.receiveWatch(titles))
					noQueuedRequest(t, remote)
					noQueuedRequest(t, front)
					return
				}
				m.watchRecentReady(head)
			}
			if !w.titleBusy {
				t.Fatal("stale page prevented parent lookup", sessionNames(m))
			}
			if got := sessionNames(m); !slices.Equal(got, []string{"Subtask waiting"}) {
				t.Errorf("copied a parked page into the unverified parent: %v", got)
			}
			m.receiveWatch(watchStep(t, cmd().(tea.BatchMsg)[0]))
			wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
			require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), sessionNames(m))
			m.receiveWatch(msg)
			require.That(t, !w.titleBusy, "unchanged live snapshot reissued the lookup")
			y := sessionY(m, 0)
			move(m, 3, y)
			mustNotContain(t, m, "Private", "Archive", "Delete")
			if _, ok := m.sidebarTooltipBox(); ok {
				t.Fatal("archived parent offered management actions")
			}
			clickWatchedChild(t, m, remote, url)
			noQueuedRequest(t, front)
		})
	}
}

func TestWatchWorkspaceParentRecheck(t *testing.T) {
	m, front := wideFixture(t)
	m.setLanguage("en")
	m.running = []proto.SessionInfo{{LogicalID: "b", Title: "Other", Status: proto.StatusWorking, LastUserAt: 20}}
	host, remote := modelFixture(t)
	s := host.parkScope()
	s.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Private", LastUserAt: 30}}
	w := &daemonWatch{item: s.item(), online: true, conn: host.conn}
	m.workspace, m.parked[s.key], m.watches[s.key] = s, s, w
	msg := watchMsg{watch: w, conn: host.conn, info: s.info}
	msg.live = []proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}
	lookup := proto.SessionsListParams{LogicalIDs: []string{"owner"}}
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Private"})
	first := m.receiveWatch(msg)().(tea.BatchMsg)
	m.receiveWatch(watchStep(t, first[0]))
	wantPages(t, remote, lookup)
	require.That(t, slices.Equal(sessionNames(m), []string{"Private", "Other"}), sessionNames(m))
	move(m, 3, sessionY(m, 0))
	box, ok := m.sidebarTooltipBox()
	archive, remove := box.actions()
	require.That(t, ok && archive.w > 0 && remove.w > 0, "verified owner had no controls")
	move(m, remove.x, remove.y)
	mustContain(t, m, "Private", "Archive", "Delete")

	// The owner was previously verified, but either a peer archive
	// or a change in page membership could have produced this hint.
	msg.recent = true
	batch := m.receiveWatch(msg)().(tea.BatchMsg)
	if got := sessionNames(m); !slices.Equal(got, []string{"Other", "Subtask waiting"}) {
		t.Errorf("cached parent exposed during recheck: %v", got)
	}
	if _, ok := m.sidebarTooltipBox(); ok {
		t.Error("cached parent kept its controls during recheck")
	}
	if cmd, handled := m.tooltipClick(remove.x, remove.y); cmd != nil || handled || m.top() != nil {
		t.Error("old Delete control intercepted a click during recheck")
	}
	move(m, 3, historyY(m, "owner"))
	if _, ok := m.sidebarTooltipBox(); ok {
		t.Error("the neutral entry offered parent controls")
	}
	mustNotContain(t, m, "Private", "Archive", "Delete")
	remote.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{}, Next: "more"}, nil))
	m.watchRecentReady(batch[0]().(watchRecentMsg))
	wantPages(t, remote, proto.SessionsListParams{ByLastUser: true})
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Renamed"})
	m.receiveWatch(watchStep(t, batch[1]))
	wantPages(t, remote, lookup)
	if got := sessionNames(m); !slices.Equal(got, []string{"Renamed", "Other"}) || m.sidebarSessions()[0].entry.sum.LastUserAt != 30 {
		t.Errorf("off-page parent lost confirmed send: %v", got)
	}
	noQueuedRequest(t, front)
}

func TestWatchChildEndsDuringRecheck(t *testing.T) {
	for _, archived := range []bool{true, false} {
		m, front := wideFixture(t)
		m.setLanguage("en")
		host, remote := modelFixture(t)
		owner := proto.SessionSummary{LogicalID: "owner", Title: "Private"}
		host.recent = []proto.SessionSummary{owner}
		drain(t, host, host.acceptLive([]proto.SessionInfo{{LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}}))
		s := host.parkScope()
		w := &daemonWatch{item: s.item(), online: true, conn: host.conn}
		m.workspace, m.parked[s.key], m.watches[s.key] = s, s, w
		change := watchMsg{watch: w, conn: host.conn, info: s.info, recent: true}
		replies := m.receiveWatch(change)().(tea.BatchMsg)
		require.That(t, slices.Equal(sessionNames(m), []string{"Subtask waiting"}), sessionNames(m))

		// The child disappears before the lookup and the head arrive.
		m.receiveWatch(watchMsg{watch: w, conn: host.conn, info: s.info})
		if got := sessionNames(m); len(got) != 0 {
			t.Errorf("finishing the child released an unverified parent: %v", got)
		}
		result := proto.SessionsListResult{Sessions: []proto.SessionSummary{}}
		var want []string
		if !archived {
			result.Sessions, result.Total = []proto.SessionSummary{owner}, 1
			want = []string{"Private"}
		}
		remote.on(proto.MethodSessionsList, fixedReply(result, nil))
		m.receiveWatch(watchStep(t, replies[1]))
		wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"owner"}})
		if got := sessionNames(m); !slices.Equal(got, want) {
			t.Errorf("lost completed lookup for retired parent, archived=%v: %v", archived, got)
		}
		m.watchRecentReady(replies[0]().(watchRecentMsg))
		wantPages(t, remote, proto.SessionsListParams{ByLastUser: true})
		require.That(t, slices.Equal(sessionNames(m), want), sessionNames(m))
		noQueuedRequest(t, front)
	}
}

func TestWatchParentVisibility(t *testing.T) {
	m, front := wideFixture(t)
	m.recent = []proto.SessionSummary{{LogicalID: "owner", Title: "Local"}}
	remote, url := newFakeDaemon(t)
	c, err := client.Dial(m.ctx, url, harnessCredential)
	require.NoError(t, err)
	defer c.Close()
	s := &daemonScope{key: url, url: url, watchOnly: true, cards: map[*tab]parkedCard{}}
	w := &daemonWatch{item: s.item(), online: true, conn: c}
	m.parked[url], m.watches[url] = s, w
	child := proto.SessionInfo{Session: "worker", LogicalID: "child", DelegatedBy: "owner", Status: proto.StatusWaiting}
	m.updateParked(s, proto.DaemonInfo{StartedAt: 1}, []proto.SessionInfo{child})
	change := watchMsg{watch: w, conn: c, recent: true}
	lookup := proto.SessionsListParams{LogicalIDs: []string{"owner"}}
	refresh := func(list proto.SessionsListResult) {
		t.Helper()
		remote.on(proto.MethodSessionsList, fixedReply(list, nil))
		cmd := m.receiveWatch(change)
		require.That(t, w.titleBusy, "change did not revalidate the cached parent")
		batch, ok := cmd().(tea.BatchMsg)
		require.That(t, ok && len(batch) == 2, "expected a parent lookup alongside the watch")
		m.receiveWatch(watchStep(t, batch[0]))
		wantPages(t, remote, lookup)
	}
	refresh(proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "owner", Title: "Remote"}}, Total: 1})
	refresh(proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "owner"}}, Total: 1, TitlesPending: true})
	require.That(t, m.sidebarSessions()[0].row.Name == "Remote", "lost a known title while refreshing the same version")
	refresh(proto.SessionsListResult{Sessions: []proto.SessionSummary{}, Total: 1, Next: "more"})
	if got := sessionNames(m); !slices.Equal(got, []string{"Remote", "Local"}) {
		t.Fatal("incomplete lookup changed visibility", got)
	}
	refresh(proto.SessionsListResult{Sessions: []proto.SessionSummary{}})
	if rows := m.sidebarSessions(); len(rows) != 2 || !rows[0].hidden || rows[0].activity.WaitingChild != "child" || rows[1].row.Name != "Local" {
		t.Fatalf("remote archive leaked or hid the local row: %+v", rows)
	}

	// A newer hint invalidates parent visibility but must not discard an
	// unrelated idle card's reply or fetch that card a second time.
	card := m.addSummary(s, proto.SessionInfo{LogicalID: "idle", Status: proto.StatusIdle}, 1)
	card.pendingTitle = card.summary
	answerActive(remote, proto.SessionSummary{LogicalID: "idle", Title: "Fetched"}, proto.SessionSummary{LogicalID: "owner", Title: "Old"})
	early := watchStep(t, m.watchTitles(s, w))
	wantPages(t, remote, proto.SessionsListParams{LogicalIDs: []string{"idle", "owner"}})
	m.receiveWatch(change)
	follow := m.receiveWatch(early)
	require.That(t, card.pendingTitle == nil && card.summary.Title == "Fetched", "lost the unrelated idle title")
	require.That(t, m.sidebarSessions()[0].hidden, "a superseded response exposed the parent")
	answerActive(remote, proto.SessionSummary{LogicalID: "owner", Title: "Reopened"})
	m.receiveWatch(watchStep(t, follow))
	wantPages(t, remote, lookup)
	require.That(t, m.sidebarSessions()[0].row.Name == "Reopened", sessionNames(m))
	noQueuedRequest(t, front)
}

func TestWatchTitlesChunksOver200(t *testing.T) {
	m, _ := wideFixture(t)
	life, cancel := context.WithCancel(m.ctx)
	defer cancel()
	m.ctx = life
	b, url := newFakeDaemon(t)
	var batchSizes []int
	failSecond := false
	b.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		var p proto.SessionsListParams
		require.NoError(t, json.Unmarshal(f.Params, &p))
		batchSizes = append(batchSizes, len(p.LogicalIDs))
		if failSecond && len(batchSizes) == 2 {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "transient"}
		}
		var rows []proto.SessionSummary
		for _, id := range p.LogicalIDs {
			rows = append(rows, proto.SessionSummary{LogicalID: id, Title: "Title " + id})
		}
		return proto.SessionsListResult{Sessions: rows, Total: len(rows)}, nil
	})
	c, err := client.Dial(life, url, harnessCredential)
	require.NoError(t, err)
	defer c.Close()

	makeScope := func(n int) (*daemonScope, *daemonWatch) {
		s := &daemonScope{key: url, url: url, visited: true, cards: map[*tab]parkedCard{}}
		for i := range n {
			id := fmt.Sprintf("log-%03d", i)
			info := &proto.SessionInfo{LogicalID: id, Status: proto.StatusIdle}
			tb := &tab{id: i + 1, logicalID: id, pendingTitle: info, summary: info}
			s.tabs = append(s.tabs, tb)
			s.cards[tb] = parkedCard{}
		}
		w := &daemonWatch{item: s.item(), conn: c, online: true}
		m.parked[url] = s
		m.watches[url] = w
		return s, w
	}

	// 250 pending titles chunked into 200 + 50; all updated.
	s, w := makeScope(250)
	msg := watchStep(t, m.watchTitles(s, w))
	require.That(t, slices.Equal(batchSizes, []int{200, 50}), batchSizes)
	m.receiveWatch(msg)
	require.That(t, !w.titleBusy, "titleBusy not cleared")
	for _, tb := range s.tabs {
		require.That(t, tb.pendingTitle == nil && tb.summary.Title == "Title "+tb.logicalID, tb.logicalID, tb.summary.Title)
	}

	// Partial failure on second batch updates first 200 and keeps pendingTitle on remaining 50.
	batchSizes = nil
	failSecond = true
	s, w = makeScope(250)
	msg = watchStep(t, m.watchTitles(s, w))
	require.That(t, slices.Equal(batchSizes, []int{200, 50}), batchSizes)
	m.receiveWatch(msg)
	require.That(t, !w.titleBusy, "titleBusy not cleared after partial failure")
	resolved, pending := 0, 0
	for _, tb := range s.tabs {
		if tb.pendingTitle == nil {
			resolved++
		} else {
			pending++
		}
	}
	require.Thatf(t, resolved == 200 && pending == 50, "resolved=%d pending=%d", resolved, pending)
}
