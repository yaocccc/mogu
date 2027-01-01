package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func TestSessionTitleFromDaemon(t *testing.T) {
	for _, literal := range []string{"New session", "id", "native", "handle", strings.Repeat("字", 101)} {
		row := proto.SessionSummary{LogicalID: "id", NativeID: "native", Session: "handle", Title: literal}
		info := proto.SessionInfo{LogicalID: "id", NativeID: "native", Session: "handle", Title: literal}
		require.That(t, summaryText(row) == literal && liveTitle(info) == literal, literal)
	}
	require.That(t, summaryText(proto.SessionSummary{IndexName: "alias", NativeName: "native", Title: "display"}) == "display")
	require.That(t, liveTitle(proto.SessionInfo{NativeName: "native", Title: "display"}) == "display")
	// FirstMessage is for search only; empty display fields fall back to localized untitled.
	require.That(t, summaryText(proto.SessionSummary{FirstMessage: "search only"}) == "")
	m, _ := activeFixture(t)
	require.That(t, summaryTitle(proto.SessionSummary{LogicalID: "id", FirstMessage: "search only"}, m.opts.Theme.Language) == m.tr("Untitled session", "未命名会话"))
}

func activeFixture(t *testing.T) (*Model, *fakeDaemon) {
	m, d := wideFixture(t)
	m.opts.DaemonLocal = true
	return m, d
}

func activeFile() string { return filepath.Join(os.Getenv(proto.EnvStateDir), "tui-active.json") }

func activeIDs(m *Model) []string {
	var ids []string
	for _, i := range m.sidebarSessions() {
		ids = append(ids, i.entry.sum.LogicalID)
	}
	return ids
}

func answerActive(d *fakeDaemon, rows ...proto.SessionSummary) {
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: rows, Total: len(rows)}, nil
	})
}

func TestActiveStartupMerge(t *testing.T) {
	m, d := activeFixture(t)
	const legacy = `{"local":{"old":40,"busy":3,"deleted":9,"hidden":99}}`
	require.NoError(t, os.WriteFile(activeFile(), []byte(legacy), 0600))
	d.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		ref, err := decode[proto.SessionRef](f.Params)
		require.NoError(t, err)
		s := snapshot(ref.Session)
		if ref.Session == "c" {
			s.Meta.Cwd, s.Meta.Title = "/else", "Other"
		}
		return s, nil
	})
	draft := m.cur
	drain(t, m, m.acceptLive([]proto.SessionInfo{
		{Session: "a", LogicalID: "busy", Modified: 20, Status: proto.StatusWorking},
		{Session: "b", LogicalID: "idle", Status: proto.StatusIdle},
		{Session: "c", LogicalID: "other", Cwd: "/else", WorkingStartedAt: 50, Status: proto.StatusWaiting},
		{Session: "d", LogicalID: "hidden", Hidden: true, Status: proto.StatusWorking},
		{Session: "e", LogicalID: "starting", Phase: proto.PhaseStarting, Modified: 30},
	}))
	got := activeIDs(m)
	require.That(t, slices.Equal(got, []string{"other", "starting", "busy"}) && m.cur == draft, got)
	for _, f := range queued(d) {
		require.That(t, f.Method == proto.MethodSessionSubscribe, f.Method)
	}
	data, err := os.ReadFile(activeFile())
	require.NoError(t, err)
	require.That(t, string(data) == legacy, "startup modified the old opened list")
	rows := sessionLines(m)
	require.That(t, rows[0].Name == "Other" && rows[0].Project == "else", rows)
}

func TestActiveTitleAfterRename(t *testing.T) {
	m, d := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	info := proto.SessionInfo{Session: "a", LogicalID: "here", Cwd: m.opts.Cwd, Status: proto.StatusWorking, Title: "First message"}
	check := func(want string) {
		t.Helper()
		got := sessionNames(m)
		require.That(t, slices.Equal(got, []string{want}), got, want)
	}
	drain(t, m, m.acceptLive([]proto.SessionInfo{info}))
	check("First message")
	info.NativeName, info.Title = "Live native", "Live native"
	drain(t, m, m.acceptLive([]proto.SessionInfo{info}))
	older := proto.SessionSummary{LogicalID: "here", Cwd: m.opts.Cwd, NativeName: "Older native", Title: "Older native"}
	m.recent = []proto.SessionSummary{older}
	check("Live native")
	// Release the handle: an older history NativeName must not overwrite the newer live name.
	m.recent = nil
	drain(t, m, m.acceptLive(nil))
	check("Live native")
	m.recent = []proto.SessionSummary{older}
	check("Live native")
	answerActive(d, older)
	drain(t, m, m.history())
	check("Live native")
	m.recent = nil
	check("Live native")
	// An explicit history IndexName must override the cached live name (and later renames too).
	renamed := proto.SessionSummary{LogicalID: "here", Cwd: m.opts.Cwd, IndexName: "Renamed", NativeName: "Older native", Title: "Renamed"}
	m.recent = []proto.SessionSummary{renamed}
	check("Renamed") // Project pages render without a separate title lookup.
	answerActive(d, renamed)
	drain(t, m, m.history())
	check("Renamed")
	m.recent = nil
	check("Renamed")
	again := proto.SessionSummary{LogicalID: "here", Cwd: m.opts.Cwd, IndexName: "Renamed again", Title: "Renamed again"}
	answerActive(d, again)
	drain(t, m, m.history())
	m.recent = nil
	check("Renamed again")
}

func TestTabTitleSources(t *testing.T) {
	m, _ := activeFixture(t)
	x := m.cur
	x.logicalID, x.session = "one", "h"
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{LogicalID: "one", Session: "h", NativeName: "Native", Title: "Native"}
	m.running = []proto.SessionInfo{{LogicalID: "one", Session: "h", IndexName: "Latest", Title: "Latest", Status: proto.StatusWorking}}
	m.recent = []proto.SessionSummary{{LogicalID: "one", IndexName: "Old", Title: "Old"}}
	require.That(t, m.tabName(x) == "Latest", m.tabName(x))
	require.That(t, slices.Equal(sessionNames(m), []string{"Latest"}), sessionNames(m))

	// Parking drops subscriptions. Keep the selected daemon title, not the older page.
	x.explicit = true
	parked := m.parkScope()
	require.That(t, parkedTitle(m, parked, x) == "Latest", parkedTitle(m, parked, x))

	// A lookup can finish while reopening. It must not rewrite the daemon snapshot.
	x.session, m.recent, m.running = "", nil, nil
	before := x.snapshot.Meta.SessionInfo
	m.acceptTabTitles(request{version: m.historyVersion, titleTabs: map[string]int{"one": x.id}}, proto.SessionsListResult{
		Total: 1, Sessions: []proto.SessionSummary{{LogicalID: "one", IndexName: "Renamed", Title: "Renamed"}},
	})
	require.That(t, m.tabName(x) == "Renamed", m.tabName(x))
	require.That(t, x.snapshot.Meta.SessionInfo == before, "history changed snapshot metadata")
	m.recent = []proto.SessionSummary{{LogicalID: "one", IndexName: "Old", Title: "Old"}}
	require.That(t, m.tabName(x) == "Renamed" && slices.Equal(sessionNames(m), []string{"Renamed"}), sessionNames(m))
}

func TestActiveRecoveredName(t *testing.T) {
	m, d := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	drain(t, m, m.acceptLive([]proto.SessionInfo{
		{Session: "a", LogicalID: "here", Cwd: m.opts.Cwd, Status: proto.StatusWorking, Modified: 40},
		{Session: "b", LogicalID: "away", Cwd: "/else", Status: proto.StatusWorking, Modified: 30},
		{Session: "c", LogicalID: "native-id", Cwd: "/else", Status: proto.StatusWorking, Modified: 20},
		{Session: "d", LogicalID: "alias-new", Cwd: "/else", Status: proto.StatusWorking, Modified: 10},
	}))
	drain(t, m, m.acceptLive(nil))
	m.recent = []proto.SessionSummary{{LogicalID: "here", Title: "here"}}
	answerActive(d,
		proto.SessionSummary{LogicalID: "away", Title: "New session"},
		proto.SessionSummary{LogicalID: "native-id", NativeName: "native-id", Title: "native-id"},
		proto.SessionSummary{LogicalID: "alias-new", IndexName: "New session", Title: "New session"},
	)
	drain(t, m, m.requestTabTitles())
	require.That(t, m.requestTabTitles() == nil, "settled literal titles triggered repeat lookup")
	m.recent = nil // All cards must retain their literal names/titles off-page.
	got := sessionNames(m)
	require.That(t, slices.Equal(got, []string{"here", "New session", "native-id", "New session"}), got)
}

func parkedTitle(m *Model, s *daemonScope, t *tab) string {
	src := m.sideLive(s, nil, "")
	for _, item := range src.live {
		if item.tab == t {
			row, _ := src.sessionItem(item, nil)
			return row.row.Name
		}
	}
	return ""
}

func TestActiveOffPageIdleRenameRefresh(t *testing.T) {
	m, d := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	drain(t, m, m.acceptLive([]proto.SessionInfo{
		{Session: "a", LogicalID: "away", Cwd: "/else", Status: proto.StatusWorking, NativeName: "Live native", Title: "Live native", Modified: 40},
		{Session: "b", LogicalID: "other", Cwd: "/other", Status: proto.StatusWorking, NativeName: "Fresh native", Title: "Fresh native", Modified: 20},
	}))
	drain(t, m, m.acceptLive(nil))
	queued(d)

	// History refreshes and unrelated sessions.changed must not broadly re-query off-page idle cards.
	here := proto.SessionSummary{LogicalID: "here", Cwd: m.opts.Cwd, Title: "Local"}
	var logicalQueries [][]string
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		p, err := decode[proto.SessionsListParams](f.Params)
		require.NoError(t, err)
		if len(p.LogicalIDs) > 0 {
			logicalQueries = append(logicalQueries, slices.Clone(p.LogicalIDs))
			return proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{
				{LogicalID: "away", Cwd: "/else", IndexName: "Renamed away", NativeName: "Older native", Title: "Renamed away"},
			}}, nil
		}
		return proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{here}}, nil
	})
	drain(t, m, m.history())
	require.That(t, len(logicalQueries) == 0 && m.requestTabTitles() == nil, logicalQueries)
	drain(t, m, m.update(historyTick(t, m)))
	require.That(t, len(logicalQueries) == 0, "unrelated sessions.changed queried off-page idle cards", logicalQueries)

	// Renaming an off-page idle card from this client triggers one targeted lookup for that ID only.
	drain(t, m, m.rename(target{logicalID: "away"}, "Renamed away"))
	require.That(t, len(logicalQueries) == 1 && slices.Equal(logicalQueries[0], []string{"away"}), logicalQueries)
	require.That(t, m.requestTabTitles() == nil, "targeted rename lookup left card pending")
	got := sessionNames(m)
	require.That(t, slices.Equal(got, []string{"Local", "Renamed away", "Fresh native"}), got)

	// Already-fetched /resume rows hydrate off-page idle cards with zero extra queries,
	// while still refusing to let an older NativeName overwrite a cached live name.
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{
		{LogicalID: "other", Cwd: "/other", NativeName: "Stale native", Title: "Stale native"},
	}}, nil))
	drain(t, m, m.openResume(true))
	require.That(t, slices.Equal(sessionNames(m), []string{"Local", "Renamed away", "Fresh native"}), sessionNames(m))
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{
		{LogicalID: "other", Cwd: "/other", IndexName: "Renamed in resume", NativeName: "Stale native", Title: "Renamed in resume"},
	}}, nil))
	drain(t, m, m.refreshResume())
	require.That(t, slices.Equal(sessionNames(m), []string{"Local", "Renamed away", "Renamed in resume"}), sessionNames(m))

	// Project-group pages also hydrate off-page idle cards without extra queries.
	m.projects = []proto.Project{{Name: "Other", Cwd: "/other"}}
	m.groupPager(m.sidebarGroups()[0])
	m.mergeRecent(nil, request{group: m.sidebarGroups()[0].Key}, proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{
		{LogicalID: "other", Cwd: "/other", IndexName: "Renamed in group", Title: "Renamed in group"},
	}})
	require.That(t, slices.Equal(sessionNames(m), []string{"Local", "Renamed away", "Renamed in group"}), sessionNames(m))

	// A later rename from /resume must survive a missing-title pass over cached group pages.
	drain(t, m, m.refreshResume())
	require.That(t, slices.Equal(sessionNames(m), []string{"Local", "Renamed away", "Renamed in resume"}), sessionNames(m))
	require.That(t, m.requestTabTitles() == nil)
	require.That(t, slices.Equal(sessionNames(m), []string{"Local", "Renamed away", "Renamed in resume"}), sessionNames(m))

	// Parked workspace idle cards follow the same rules: older NativeName never overwrites
	// cached live NativeName, while IndexName overrides it and literal titles hydrate cleanly.
	s := &daemonScope{key: "remote", cards: make(map[*tab]parkedCard)}
	liveCard := m.addSummary(s, proto.SessionInfo{LogicalID: "p1", Status: proto.StatusIdle, NativeName: "Live remote", Title: "Live remote"}, 2)
	blankCard := m.addSummary(s, proto.SessionInfo{LogicalID: "p2", Status: proto.StatusIdle}, 1)
	blankCard.pendingTitle = blankCard.summary
	s.updateTitles(s.tabs, map[string]int{"p2": blankCard.id}, proto.SessionsListResult{
		Total:    1,
		Sessions: []proto.SessionSummary{{LogicalID: "p2", Title: "New session"}},
	})
	require.That(t, blankCard.pendingTitle == nil && liveTitle(*blankCard.summary) == "New session" && parkedTitle(m, s, blankCard) == "New session", s.cards[blankCard])
	s.hydrateTitles(s.tabs, []proto.SessionSummary{{LogicalID: "p1", NativeName: "Older remote", Title: "Older remote"}})
	require.That(t, liveTitle(*liveCard.summary) == "Live remote" && parkedTitle(m, s, liveCard) == "Live remote", s.cards[liveCard])
	s.hydrateTitles(s.tabs, []proto.SessionSummary{{LogicalID: "p1", IndexName: "Renamed remote", NativeName: "Older remote", Title: "Renamed remote"}})
	require.That(t, liveTitle(*liveCard.summary) == "Renamed remote" && parkedTitle(m, s, liveCard) == "Renamed remote", s.cards[liveCard])
}

func TestActivePendingTitles(t *testing.T) {
	m, d := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	drain(t, m, m.acceptLive([]proto.SessionInfo{
		{Session: "a", LogicalID: "here", Cwd: m.opts.Cwd, Status: proto.StatusWorking, Modified: 40},
		{Session: "b", LogicalID: "away", Cwd: "/else", Status: proto.StatusWorking, Modified: 20},
	}))
	drain(t, m, m.acceptLive(nil))
	here := proto.SessionSummary{LogicalID: "here", Cwd: m.opts.Cwd}
	away := proto.SessionSummary{LogicalID: "away", Cwd: "/else"}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{here, away}, Total: 2, TitlesPending: true}, nil
	})
	drain(t, m, m.requestTabTitles())
	rows := sessionLines(m)
	untitled := m.tr("Untitled session", "未命名会话")
	require.That(t, len(rows) == 2 && rows[0].Name == untitled && rows[1].Name == untitled, rows)
	here.Title, away.Title = "Local task", "Other task"
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		p, err := decode[proto.SessionsListParams](f.Params)
		require.NoError(t, err)
		row := here
		if len(p.LogicalIDs) > 0 {
			require.That(t, p.Indexed && slices.Equal(p.LogicalIDs, []string{"away"}), p)
			row = away
		}
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}, Total: 1}, nil
	})
	drain(t, m, m.update(historyTick(t, m)))
	rows = sessionLines(m)
	require.That(t, len(rows) == 2 && rows[0].Name == "Local task" && rows[1].Name == "Other task", rows)
}

func TestActiveFinalBlankTitle(t *testing.T) {
	m, d := activeFixture(t)
	info := &proto.SessionInfo{LogicalID: "old", Status: proto.StatusIdle}
	card := &tab{id: 42, logicalID: "old", summary: info, pendingTitle: info}
	m.summaries = []*tab{card}
	list := proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{}}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return list, nil })
	drain(t, m, m.requestTabTitles())
	require.That(t, card.pendingTitle == info, "incomplete response settled the pending title")
	answerActive(d, proto.SessionSummary{LogicalID: "old"})
	drain(t, m, m.requestTabTitles())
	require.That(t, m.requestTabTitles() == nil && card.pendingTitle == nil)
	m.recent = []proto.SessionSummary{{LogicalID: "old", Title: "Known"}}
	require.That(t, m.requestTabTitles() == nil && info.Title == "Known", info.Title)
}

func TestActiveLateTitle(t *testing.T) {
	m, _ := activeFixture(t)
	info := &proto.SessionInfo{LogicalID: "old", Status: proto.StatusIdle}
	card := &tab{id: 42, logicalID: "old", summary: info, pendingTitle: info}
	m.summaries = []*tab{card}
	r := request{version: m.historyVersion, titleTabs: map[string]int{"old": card.id}}
	list := proto.SessionsListResult{Total: 1, TitlesPending: true, Sessions: []proto.SessionSummary{{LogicalID: "old", Title: "Late"}}}
	reply := func() {
		m.acceptTabTitles(r, list)
		require.That(t, info.Title == "" && card.pendingTitle == info)
	}
	m.historyVersion++
	reply()
	r.version = m.historyVersion
	card.id++
	reply()
	card.id--
	card.activeHidden = true
	reply()
	card.activeHidden = false
	info.Session = "live"
	reply()
}

func TestActiveDoesNotPersist(t *testing.T) {
	m, _ := activeFixture(t)
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: "secret-handle", LogicalID: "stable", File: "/secret", Title: "private title", Status: proto.StatusWorking, Modified: 12}}))
	_, err := os.Stat(activeFile())
	require.That(t, os.IsNotExist(err), "live subscription wrote an opened list")
}

func TestActiveLateRunStable(t *testing.T) {
	m, d := activeFixture(t)
	a := proto.SessionInfo{Session: "a", LogicalID: "a", Status: proto.StatusWorking, Modified: 20}
	b := proto.SessionInfo{Session: "b", LogicalID: "b", Status: proto.StatusWorking, Modified: 10}
	drain(t, m, m.acceptLive([]proto.SessionInfo{a, b}))
	queued(d)
	b.Modified = 100
	c := proto.SessionInfo{Session: "c", LogicalID: "c", Cwd: "/else", Status: proto.StatusWorking, Modified: 5}
	drain(t, m, m.acceptLive([]proto.SessionInfo{b, a, c}))
	got := activeIDs(m)
	require.That(t, slices.Equal(got, []string{"c", "a", "b"}), fmt.Sprint(got))
	require.That(t, len(queued(d)) == 0)
}

func TestActiveBudgetAndSelection(t *testing.T) {
	m, d := activeFixture(t)
	var live []proto.SessionInfo
	for i := 1; i <= 100; i++ {
		live = append(live, proto.SessionInfo{LogicalID: fmt.Sprint(i), Session: fmt.Sprintf("h%d", i), Status: proto.StatusWorking, Modified: int64(i)})
	}
	draft := m.cur
	drain(t, m, m.acceptLive(live))
	got := activeIDs(m)
	require.That(t, len(got) == 100 && got[0] == "100" && got[1] == "99" && got[99] == "1" && m.cur == draft, got)
	for _, r := range live {
		require.That(t, slices.Contains(got, r.LogicalID), r)
	}
	subscribed := 0
	for _, f := range queued(d) {
		switch f.Method {
		case proto.MethodSessionSubscribe:
			var ref proto.SessionRef
			require.NoError(t, json.Unmarshal(f.Params, &ref))
			require.That(t, ref.Session == fmt.Sprintf("h%d", 100-subscribed), ref)
			subscribed++
		default:
			t.Fatalf("unexpected request: %s", f.Method)
		}
	}
	require.That(t, subscribed == 8, subscribed)
	d.on(proto.MethodSessionOpen, func(f proto.Frame) (any, *proto.Error) {
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "h1", LogicalID: "1"}}, nil
	})
	drain(t, m, m.cycle(-1))
	calls := queued(d)
	require.That(t, len(calls) >= 2 && calls[0].Method == proto.MethodSessionOpen && calls[1].Method == proto.MethodSessionSubscribe, calls)
	var p proto.SessionOpenParams
	require.NoError(t, json.Unmarshal(calls[0].Params, &p))
	require.That(t, p.LogicalID == "1" && m.cur.logicalID == "1" && slices.Equal(activeIDs(m), got))
	drain(t, m, m.cycle(1))
	require.That(t, m.cur.logicalID == "100")
	drain(t, m, m.cycle(-1))
	require.That(t, m.cur.logicalID == "1")
}

func TestActiveVolatileStartup(t *testing.T) {
	m, d := activeFixture(t)
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: "volatile", Status: proto.StatusWorking}}))
	require.That(t, len(m.sidebarSessions()) == 1 && m.byHandle("volatile") != nil)
	frames := queued(d)
	require.That(t, len(frames) == 1 && frames[0].Method == proto.MethodSessionSubscribe, frames)
}

func TestActiveFirstSend(t *testing.T) {
	m, d := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	drain(t, m, m.newDraft())
	require.That(t, len(activeIDs(m)) == 0 && len(queued(d)) == 0)
	seedDraft(m)
	info := proto.SessionInfo{Session: "tmp", LogicalID: "stable", Modified: 18, Phase: proto.PhaseCold, Source: "pi"}
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: info}, nil })
	m.cur.editor.SetValue("private message")
	drain(t, m, m.send())
	var submit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &submit)
	require.That(t, submit.Session == "tmp" && submit.RouteID == "fixture" && submit.Text == "private message", submit)
	require.That(t, slices.Equal(activeIDs(m), []string{"stable"}))
}

func TestActiveHiddenAfterOpen(t *testing.T) {
	m, _ := activeFixture(t)
	row := proto.SessionInfo{Session: "h", LogicalID: "stable", Status: proto.StatusWorking, Modified: 9}
	drain(t, m, m.acceptLive([]proto.SessionInfo{row}))
	row.Hidden = true
	drain(t, m, m.acceptLive([]proto.SessionInfo{row}))
	require.That(t, len(activeIDs(m)) == 0, activeIDs(m))
}

func TestActiveLargeLiveList(t *testing.T) {
	m, _ := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	var live []proto.SessionInfo
	for i := 1; i <= 205; i++ {
		live = append(live, proto.SessionInfo{Session: fmt.Sprint(i), LogicalID: fmt.Sprintf("id%d", i), Status: proto.StatusWorking, Modified: int64(i)})
	}
	drain(t, m, m.acceptLive(live))
	ids := activeIDs(m)
	require.That(t, len(ids) == 205 && ids[0] == "id205" && ids[204] == "id1", ids)
	drain(t, m, m.acceptLive(append(live, proto.SessionInfo{Session: "new", LogicalID: "new", Status: proto.StatusWaiting})))
	require.That(t, len(activeIDs(m)) == 206 && activeIDs(m)[0] == "new")
}

func TestActiveFollowedLive(t *testing.T) {
	m, _ := activeFixture(t)
	b, url := newFakeDaemon(t)
	var targets []DaemonTarget
	now := time.Now().UnixMilli()
	info := proto.DaemonInfo{PID: 13, StartedAt: 10, Hostname: "Build", Now: now + 3600000}
	switchConnect(m, map[string]proto.DaemonInfo{url: info}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(url, "Build", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(url, true))
	busy := proto.SessionInfo{Session: "work", LogicalID: "busy", Status: proto.StatusWorking, Modified: now + 3700000}
	b.on(proto.MethodSessionsLive, liveRows(busy, proto.SessionInfo{Session: "task", LogicalID: "remote", Title: "Remote task", Cwd: "/remote", Status: proto.StatusWorking, Modified: now + 3500000}))
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: "here", LogicalID: "here", Status: proto.StatusWorking, Modified: now}}))
	initial := m.cur
	first := watchStep(t, m.followOnStartup())
	m.handle(first)
	first.live = []proto.SessionInfo{busy}
	m.handle(first)
	got := activeIDs(m)
	require.That(t, slices.Equal(got, []string{"here", "busy", "remote"}) && m.cur == initial, got)
	calls := queued(b)
	require.That(t, len(calls) == 1 && calls[0].Method == proto.MethodSessionsLive, calls)
	rows := sessionLines(m)
	require.That(t, rows[1].Host == "Build" && rows[2].Name == "Remote task" && rows[2].Host == "Build", rows)
	remote := proto.SessionInfo{Session: "remote-handle", LogicalID: "remote", Cwd: "/remote"}
	b.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: remote}, nil })
	b.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		return proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: remote}}, nil
	})
	drain(t, m, m.selectSide(m.sidebarSessions()[2]))
	opens, subs := 0, 0
	for _, f := range queued(b) {
		switch f.Method {
		case proto.MethodSessionOpen:
			opens++
			var p proto.SessionOpenParams
			require.NoError(t, json.Unmarshal(f.Params, &p))
			require.That(t, p.LogicalID == "remote" && p.File == "", p)
		case proto.MethodSessionSubscribe:
			subs++
		}
	}
	require.That(t, opens == 1 && subs == 1 && m.cur.logicalID == "remote" && slices.Equal(activeIDs(m), got), opens, subs, activeIDs(m))
}
