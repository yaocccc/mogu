package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func activeFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, d := wideFixture(t)
	m.opts.DaemonLocal = true
	return m, d
}

func netActiveFixture(t *testing.T) (*Model, *fakeDaemon) {
	t.Helper()
	m, d := netWideFixture(t)
	m.opts.DaemonLocal = true
	return m, d
}

func activeFile(m *Model) string { return filepath.Join(m.opts.StateDir, "tui-active.json") }

func activeIDs(m *Model) []string {
	s := m.sideChoices()
	var ids []string
	for i := 0; i < s.activeCount(); i++ {
		tab, r := s.activeAt(i)
		if r != nil {
			ids = append(ids, r.LogicalID)
		} else {
			ids = append(ids, tab.logicalID)
		}
	}
	return ids
}

func cachedIDs(t *testing.T, m *Model) map[string]int64 {
	t.Helper()
	b, err := os.ReadFile(activeFile(m))
	require.NoError(t, err)
	var buckets map[string]map[string]int64
	require.NoError(t, json.Unmarshal(b, &buckets))
	return buckets["local"]
}

func answerActive(d *fakeDaemon, rows ...proto.SessionSummary) {
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: rows, Total: len(rows)}, nil
	})
}

func TestActiveStartupMerge(t *testing.T) {
	t.Parallel()
	m, d := activeFixture(t)
	require.NoError(t, os.WriteFile(activeFile(m), []byte(`{"local":{"old":40,"busy":3,"deleted":9,"hidden":99}}`), 0600))
	answerActive(d, proto.SessionSummary{LogicalID: "old", Name: "Old", Cwd: "/else"}, proto.SessionSummary{LogicalID: "busy"})
	draft := m.cur
	drain(t, m, m.acceptLive([]proto.SessionInfo{
		{Session: "a", LogicalID: "busy", Modified: 20, Status: proto.StatusWorking},
		{Session: "b", LogicalID: "idle", Status: proto.StatusIdle},
		{Session: "c", LogicalID: "other", Cwd: "/else", WorkingStartedAt: 50, Status: proto.StatusWaiting},
		{Session: "d", LogicalID: "hidden", Hidden: true, Status: proto.StatusWorking},
		{Session: "e", LogicalID: "starting", Phase: proto.PhaseStarting, Modified: 30},
	}))
	got := activeIDs(m)
	require.That(t, slices.Equal(got, []string{"other", "old", "starting", "busy"}) && m.cur == draft, got)
	ids := cachedIDs(t, m)
	require.That(t, len(ids) == 4 && ids["old"] == 40 && ids["other"] == 50 && ids["busy"] == 20, ids)
	_, layout := sideLayout(m)
	rows := m.sessionRows(m.sideChoices(), layout)
	require.That(t, rows[1].Name == "Old" && rows[1].Project == "else", rows)
}

func TestActiveStartupPendingTitles(t *testing.T) {
	t.Parallel()
	m, d := activeFixture(t)
	require.NoError(t, os.WriteFile(activeFile(m), []byte(`{"local":{"here":40,"away":20}}`), 0600))
	here := proto.SessionSummary{LogicalID: "here", Cwd: m.opts.Cwd}
	away := proto.SessionSummary{LogicalID: "away", Cwd: "/else"}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{here, away}, Total: 2, TitlesPending: true}, nil
	})
	drain(t, m, m.acceptLive(nil))
	_, layout := sideLayout(m)
	rows := m.sessionRows(m.sideChoices(), layout)
	untitled := m.tr("Untitled session", "未命名会话")
	require.That(t, len(rows) == 2 && rows[0].Name == untitled && rows[1].Name == untitled, rows)
	here.FirstMessage, away.FirstMessage = "Local task", "Other task"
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
	rows = m.sessionRows(m.sideChoices(), layout)
	require.That(t, len(rows) == 2 && rows[0].Name == "Local task" && rows[1].Name == "Other task", rows)
}

func TestActiveStartupFinalBlankTitle(t *testing.T) {
	t.Parallel()
	m, d := activeFixture(t)
	info := &proto.SessionInfo{LogicalID: "old", Status: proto.StatusIdle}
	card := &tab{id: 42, logicalID: "old", cachedID: "old", summary: info, pendingTitle: info}
	m.summaries = []*tab{card}
	list := proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{}}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) { return list, nil })
	drain(t, m, m.requestTabTitles())
	require.That(t, card.pendingTitle == info, "incomplete response settled the pending title")
	answerActive(d, proto.SessionSummary{LogicalID: "old"})
	drain(t, m, m.requestTabTitles())
	require.That(t, m.requestTabTitles() == nil && card.pendingTitle == nil)
	m.recent = []proto.SessionSummary{{LogicalID: "old", FirstMessage: "Known"}}
	require.That(t, m.requestTabTitles() == nil && info.Title == "Known", info.Title)
}

func TestActiveStartupLateTitle(t *testing.T) {
	t.Parallel()
	m, _ := activeFixture(t)
	info := &proto.SessionInfo{LogicalID: "old", Status: proto.StatusIdle}
	card := &tab{id: 42, logicalID: "old", cachedID: "old", summary: info, pendingTitle: info}
	m.summaries = []*tab{card}
	r := request{version: m.historyVersion, titleTabs: map[string]int{"old": card.id}}
	list := proto.SessionsListResult{Total: 1, TitlesPending: true, Sessions: []proto.SessionSummary{{LogicalID: "old", FirstMessage: "Late"}}}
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

func TestActivePersistRestore(t *testing.T) {
	t.Parallel()
	m, _ := activeFixture(t)
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: "secret-handle", LogicalID: "stable", File: "/secret", Title: "private title", Status: proto.StatusWorking, Modified: 12}}))
	b, err := os.ReadFile(activeFile(m))
	require.NoError(t, err)
	require.That(t, string(b) == `{"local":{"stable":12}}`+"\n", string(b))
	require.That(t, len(cachedIDs(t, m)) == 1 && cachedIDs(t, m)["stable"] == 12)
	next, daemon := activeFixture(t)
	next.opts.StateDir = m.opts.StateDir
	answerActive(daemon, proto.SessionSummary{LogicalID: "stable", Name: "Saved"})
	drain(t, next, next.acceptLive(nil))
	require.That(t, slices.Equal(activeIDs(next), []string{"stable"}), activeIDs(next))
}

func TestActiveLateRunStable(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	m, d := activeFixture(t)
	require.NoError(t, os.WriteFile(activeFile(m), []byte(`{"local":{"saved":150,"second":75,"third":1}}`), 0600))
	answerActive(d, proto.SessionSummary{LogicalID: "saved", Name: "Cached"}, proto.SessionSummary{LogicalID: "second"}, proto.SessionSummary{LogicalID: "third"})
	var live []proto.SessionInfo
	for i := 1; i <= 100; i++ {
		live = append(live, proto.SessionInfo{LogicalID: fmt.Sprint(i), Session: fmt.Sprintf("h%d", i), Status: proto.StatusWorking, Modified: int64(i)})
	}
	draft := m.cur
	drain(t, m, m.acceptLive(live))
	got := activeIDs(m)
	require.That(t, len(got) == 103 && got[0] == "saved" && got[1] == "100" && got[2] == "99" && m.cur == draft, got)
	for _, r := range live {
		require.That(t, slices.Contains(got, r.LogicalID), r)
	}
	lists, opened, subscribed := 0, 0, 0
	for _, f := range queued(d) {
		switch f.Method {
		case proto.MethodSessionsList:
			lists++
			var q proto.SessionsListParams
			require.NoError(t, json.Unmarshal(f.Params, &q))
			require.That(t, q.Indexed && slices.Equal(q.LogicalIDs, []string{"saved", "second", "third"}), q)
		case proto.MethodSessionOpen:
			opened++
		case proto.MethodSessionSubscribe:
			var ref proto.SessionRef
			require.NoError(t, json.Unmarshal(f.Params, &ref))
			require.That(t, ref.Session == fmt.Sprintf("h%d", 100-subscribed), ref)
			subscribed++
		default:
			t.Fatalf("unexpected request: %s", f.Method)
		}
	}
	require.That(t, lists == 1 && opened == 0 && subscribed == 8, lists, opened, subscribed)
	d.on(proto.MethodSessionOpen, func(f proto.Frame) (any, *proto.Error) {
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "cached-h", LogicalID: "saved"}}, nil
	})
	drain(t, m, m.cycle(1))
	calls := queued(d)
	require.That(t, len(calls) >= 2 && calls[0].Method == proto.MethodSessionOpen && calls[1].Method == proto.MethodSessionSubscribe, calls)
	var p proto.SessionOpenParams
	require.NoError(t, json.Unmarshal(calls[0].Params, &p))
	require.That(t, p.LogicalID == "saved" && m.cur.logicalID == "saved" && slices.Equal(activeIDs(m), got))
	drain(t, m, m.cycle(1))
	require.That(t, m.cur.logicalID == "100")
	drain(t, m, m.cycle(-1))
	require.That(t, m.cur.logicalID == "saved")
}

func TestActiveCacheUnavailable(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"error", "ignored", "partial", "no-total"} {
		t.Run(mode, func(t *testing.T) {
			m, d := activeFixture(t)
			const saved = `{"local":{"id":7}}`
			require.NoError(t, os.WriteFile(activeFile(m), []byte(saved), 0600))
			d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
				switch mode {
				case "ignored":
					return proto.SessionsListResult{Total: 1, Sessions: []proto.SessionSummary{{LogicalID: "other"}}}, nil
				case "no-total":
					return struct{}{}, nil
				case "partial":
					return proto.SessionsListResult{Total: 2, Next: "page", Sessions: []proto.SessionSummary{{LogicalID: "id"}}}, nil
				}
				return nil, &proto.Error{Code: proto.CodeBadRequest}
			})
			drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: "volatile", Status: proto.StatusWorking}}))
			b, err := os.ReadFile(activeFile(m))
			require.NoError(t, err)
			require.That(t, string(b) == saved && m.sideChoices().activeCount() == 1 && m.byHandle("volatile") != nil, string(b))
			frames := queued(d)
			require.That(t, len(frames) == 2 && frames[0].Method == proto.MethodSessionsList && frames[1].Method == proto.MethodSessionSubscribe, frames)
		})
	}
}

func TestActiveEmptyLookupClearsCache(t *testing.T) {
	t.Parallel()
	m, d := activeFixture(t)
	require.NoError(t, m.stateStore().UpdateActive("local", map[string]int64{"gone": 7}))
	answerActive(d, []proto.SessionSummary{}...)
	drain(t, m, m.acceptLive(nil))
	require.That(t, len(cachedIDs(t, m)) == 0 && len(activeIDs(m)) == 0)
}

func TestActiveCloseAndRestart(t *testing.T) {
	t.Parallel()
	m, d := activeFixture(t)
	a := proto.SessionInfo{Session: "h", LogicalID: "a", Status: proto.StatusWorking, Modified: 3}
	b := proto.SessionInfo{Session: "j", LogicalID: "b", Status: proto.StatusWorking, Modified: 5}
	update := func() { drain(t, m, m.acceptLive([]proto.SessionInfo{a, b})) }
	update()
	require.That(t, len(cachedIDs(t, m)) == 2)
	drain(t, m, m.closeTab(m.byLogical("a")))
	drain(t, m, m.closeTab(m.byLogical("b")))
	queued(d)
	update()
	require.That(t, len(activeIDs(m)) == 0 && len(cachedIDs(t, m)) == 0)
	b.Status = proto.StatusIdle
	a.Status = proto.StatusWaiting
	draft := m.cur
	update()
	require.That(t, slices.Equal(activeIDs(m), []string{"a"}) && m.cur == draft && len(cachedIDs(t, m)) == 0, "a reminder must not restore a closed session to disk")
	_, layout := sideLayout(m)
	x, w := m.sideContent()
	move(m, x+w-2, layout.OpenStart)
	drain(t, m, m.sidebarClick(x+w-2, layout.OpenStart))
	update()
	require.That(t, len(activeIDs(m)) == 0 && len(cachedIDs(t, m)) == 0)
	require.That(t, len(queued(d)) == 0)
	next := New(m.ctx, m.conn, m.info, m.dial, m.opts)
	next.manualPump = true
	drain(t, next, next.acceptLive([]proto.SessionInfo{a, b}))
	require.That(t, slices.Equal(activeIDs(next), []string{"a"}) && len(cachedIDs(t, next)) == 1, activeIDs(next))
	calls := queued(d)
	require.That(t, len(calls) == 1 && calls[0].Method == proto.MethodSessionSubscribe, calls)
}

func TestActiveFirstSend(t *testing.T) {
	t.Parallel()
	m, d := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	drain(t, m, m.newDraft())
	require.That(t, len(m.stateStore().ActiveSessions(m.daemonKey())) == 0 && len(queued(d)) == 0)
	seedDraft(m)
	info := proto.SessionInfo{Session: "tmp", LogicalID: "stable", Modified: 18, Phase: proto.PhaseCold, Source: "pi"}
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: info}, nil })
	m.cur.editor.SetValue("private message")
	drain(t, m, m.send(false))
	var submit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &submit)
	require.That(t, submit.Session == "tmp" && submit.RouteID == "fixture" && submit.Text == "private message", submit)
	require.That(t, cachedIDs(t, m)["stable"] == 18 && slices.Equal(activeIDs(m), []string{"stable"}))
}

func TestActiveFullCacheStillListed(t *testing.T) {
	t.Parallel()
	m, d := activeFixture(t)
	cache := map[string]int64{}
	var rows []proto.SessionSummary
	for i := 1; i <= 200; i++ {
		id := fmt.Sprint(i)
		cache[id] = int64(i)
		rows = append(rows, proto.SessionSummary{LogicalID: id})
	}
	require.NoError(t, m.stateStore().UpdateActive("local", cache))
	answerActive(d, rows...)
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: "busy", LogicalID: "busy", Status: proto.StatusWorking, Modified: 201}}))
	ids := activeIDs(m)
	require.That(t, len(ids) == 201 && ids[0] == "busy" && ids[200] == "1", len(ids))
	require.That(t, len(cachedIDs(t, m)) == 200 && cachedIDs(t, m)["1"] == 0)
	calls := queued(d)
	require.That(t, len(calls) == 2 && calls[0].Method == proto.MethodSessionsList && calls[1].Method == proto.MethodSessionSubscribe)
	var q proto.SessionsListParams
	require.NoError(t, json.Unmarshal(calls[0].Params, &q))
	require.That(t, len(q.LogicalIDs) == 200)
}

func TestActiveHiddenAfterOpen(t *testing.T) {
	t.Parallel()
	m, _ := activeFixture(t)
	row := proto.SessionInfo{Session: "h", LogicalID: "stable", Status: proto.StatusWorking, Modified: 9}
	drain(t, m, m.acceptLive([]proto.SessionInfo{row}))
	row.Hidden = true
	drain(t, m, m.acceptLive([]proto.SessionInfo{row}))
	require.That(t, len(activeIDs(m)) == 0 && len(cachedIDs(t, m)) == 0, activeIDs(m))
}

func TestActiveTwoClients(t *testing.T) {
	t.Parallel()
	a, _ := activeFixture(t)
	b, _ := activeFixture(t)
	b.opts.StateDir = a.opts.StateDir
	drain(t, a, a.acceptLive(nil))
	drain(t, b, b.acceptLive(nil))
	row := func(id string) proto.SessionInfo {
		return proto.SessionInfo{Session: "h" + id, LogicalID: id, Status: proto.StatusWorking, Modified: 1}
	}
	drain(t, a, a.acceptLive([]proto.SessionInfo{row("a")}))
	drain(t, b, b.acceptLive([]proto.SessionInfo{row("b"), row("a")}))
	require.That(t, len(cachedIDs(t, a)) == 2)
	_, layout := sideLayout(a)
	x, w := a.sideContent()
	move(a, x+w-2, layout.OpenStart)
	drain(t, a, a.sidebarClick(x+w-2, layout.OpenStart))
	drain(t, b, b.acceptLive([]proto.SessionInfo{row("a"), row("b"), row("c")}))
	drain(t, a, a.acceptLive([]proto.SessionInfo{row("d")}))
	ids := cachedIDs(t, a)
	require.That(t, len(ids) == 3 && ids["b"] == 1 && ids["c"] == 1 && ids["d"] == 1, ids)
}

func TestActiveCacheLimitAndWriteFailure(t *testing.T) {
	t.Parallel()
	m, _ := activeFixture(t)
	drain(t, m, m.acceptLive(nil))
	var live []proto.SessionInfo
	for i := 1; i <= 205; i++ {
		live = append(live, proto.SessionInfo{Session: fmt.Sprint(i), LogicalID: fmt.Sprintf("id%d", i), Status: proto.StatusWorking, Modified: int64(i)})
	}
	drain(t, m, m.acceptLive(live))
	ids := cachedIDs(t, m)
	require.That(t, len(ids) == 200 && ids["id6"] == 6 && ids["id205"] == 205 && ids["id5"] == 0 && len(activeIDs(m)) == 205)
	m.opts.StateDir = activeFile(m) // a file cannot contain the state directory
	drain(t, m, m.acceptLive(append(live, proto.SessionInfo{Session: "new", LogicalID: "new", Status: proto.StatusWaiting})))
	require.That(t, len(activeIDs(m)) == 206 && activeIDs(m)[0] == "new")
}

func TestActiveFollowedCache(t *testing.T) {
	t.Parallel()
	m, _ := netActiveFixture(t)
	b, url := newFakeDaemon(t)
	var targets []DaemonTarget
	now := time.Now().UnixMilli()
	info := proto.DaemonInfo{PID: 13, StartedAt: 10, Hostname: "Build", Now: now + 3600000}
	switchConnect(m, map[string]proto.DaemonInfo{url: info}, nil, &targets)
	require.NoError(t, m.stateStore().AddVerifiedDaemon(url, "Build", switchCredential, true))
	require.NoError(t, m.stateStore().SetDaemonFollowAtStartup(url, true))
	require.NoError(t, m.stateStore().UpdateActive(url, map[string]int64{"remote": now + 3500000, "gone": 1}))
	b.on(proto.MethodSessionsLive, liveRows(proto.SessionInfo{Session: "work", LogicalID: "busy", Status: proto.StatusWorking, Modified: now + 3700000}))
	answerActive(b, proto.SessionSummary{LogicalID: "remote", Name: "Remote idle", Cwd: "/remote"})
	drain(t, m, m.acceptLive([]proto.SessionInfo{{Session: "here", LogicalID: "here", Status: proto.StatusWorking, Modified: now}}))
	initial := m.cur
	first := watchStep(t, m.followOnStartup())
	m.handle(first)
	got := activeIDs(m)
	require.That(t, slices.Equal(got, []string{"busy", "here", "remote"}) && m.cur == initial, got)
	calls := queued(b)
	require.That(t, len(calls) == 2 && calls[0].Method == proto.MethodSessionsLive && calls[1].Method == proto.MethodSessionsList, calls)
	ids := m.stateStore().ActiveSessions(url)
	require.That(t, len(ids) == 2 && ids["busy"] != 0 && ids["remote"] != 0 && len(cachedIDs(t, m)) == 1, ids)
	_, layout := sideLayout(m)
	rows := m.sessionRows(m.sideChoices(), layout)
	require.That(t, rows[0].Host == "Build" && rows[2].Name == "Remote idle" && rows[2].Host == "Build", rows)
	remote := proto.SessionInfo{Session: "remote-handle", LogicalID: "remote", Cwd: "/remote"}
	b.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: remote}, nil })
	b.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		return proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: remote}}, nil
	})
	drain(t, m, m.selectActive(m.sideChoices(), 2))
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
