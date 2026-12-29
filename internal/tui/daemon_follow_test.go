package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// liveRows answers sessions.live with rows.
func liveRows(rows ...proto.SessionInfo) handler {
	return func(proto.Frame) (any, *proto.Error) { return proto.SessionsLive{Sessions: rows}, nil }
}

func TestSidebarChildFollow(t *testing.T) {
	m, front := wideFixture(t)
	remote, url := newFakeDaemon(t)
	var targets []DaemonTarget
	info := proto.DaemonInfo{StartedAt: 1, DefaultCwd: "/remote"}
	switchConnect(m, map[string]proto.DaemonInfo{url: info}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(url, "Build", switchCredential, true))
	s := &daemonScope{key: url, url: url, cards: map[*tab]parkedCard{}, watchOnly: true, recent: []proto.SessionSummary{{LogicalID: "parent", Title: "Parent"}}}
	m.parked[url] = s
	child := proto.SessionInfo{LogicalID: "child", DelegatedBy: "parent", Session: "pending", Status: proto.StatusWaiting}
	remote.on(proto.MethodSessionsLive, liveRows(child))
	m.updateParked(s, info, []proto.SessionInfo{child})
	m.sideFocus, m.choice = true, sessionChoice(m, 0)
	cmd := m.sidebarKey("right")
	require.That(t, m.daemonKey() == url && m.afterConnect != nil)
	drain(t, m, cmd)
	require.That(t, m.cur.logicalID == "child" && m.cur.ready && m.workspace != nil)
	noQueuedRequest(t, front)
}

func TestDaemonFollowRestart(t *testing.T) {
	m, front := wideFixture(t)
	m.setLanguage(i18n.English)
	b, url := newFakeDaemon(t)
	_, other := newFakeDaemon(t)
	frontKey := m.daemonKey()
	var targets []DaemonTarget
	info := proto.DaemonInfo{PID: 13, StartedAt: 10, DefaultCwd: "/remote"}
	switchConnect(m, map[string]proto.DaemonInfo{url: info}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(url, "Build", switchCredential, true))
	require.NoError(t, config.AddVerifiedDaemon(other, "Other", testCredential, true))
	require.NoError(t, config.SaveLastDaemon(frontKey, false))
	require.That(t, m.followOnStartup() == nil && len(targets) == 0, "bookmarks must be opt-in")
	m.openDaemonMenu()
	press(t, m, key(tea.KeyDown), key(tea.KeyRight), key(tea.KeyUp))
	mustContain(t, m, "Follow on startup")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "★ Build")
	press(t, m, key(tea.KeyEscape))
	require.That(t, len(targets) == 0 && m.daemonKey() == frontKey)

	// A new client uses the saved preference, never the foreground token.
	t.Setenv(proto.EnvToken, "mogu_dev_unrelatedEnvironmentToken")
	require.NoError(t, config.AddVerifiedDaemon(frontKey, "Here", harnessCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(frontKey, true))
	front.on(proto.MethodSessionsLive, liveRows())
	row := proto.SessionInfo{Session: "a", LogicalID: "id-b", Cwd: "/remote", Status: proto.StatusWaiting, Phase: proto.PhaseLive, Title: "Approve B"}
	b.on(proto.MethodSessionsLive, liveRows(row, proto.SessionInfo{Session: "hidden", LogicalID: "hidden", Hidden: true, Status: proto.StatusWorking},
		proto.SessionInfo{Session: "idle", LogicalID: "idle", Status: proto.StatusIdle}))
	m = New(m.ctx, m.conn, m.info, m.dial, m.opts)
	m.manualPump = true
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	cmds := m.Init()().(tea.BatchMsg)
	require.That(t, len(cmds) == 2 && len(targets) == 1 && targets[0].URL == url && targets[0].Token == switchCredential)
	drain(t, m, cmds[0])
	flush(front)
	initial := m.cur
	initial.editor.SetValue("private draft A")
	msg := watchStep(t, cmds[1])
	m.handle(msg)
	require.That(t, req(t, b).Method == proto.MethodSessionsLive)
	noQueuedRequest(t, b)
	noQueuedRequest(t, front)
	require.That(t, m.followOnStartup() == nil && len(targets) == 1)
	require.That(t, m.cur == initial && m.workspace == nil && m.daemonKey() == frontKey)
	rows := sessionLines(m)
	require.That(t, len(rows) == 1 && rows[0].Name == "Approve B" && rows[0].Host == "Build" && rows[0].Status == "input", rows)
	m.openDaemonMenu()
	mustContain(t, m, "★ Build", "online · ? 1")
	mustNotContain(t, m, switchCredential, "unrelatedEnvironmentToken")
	m.closeDaemonMenu()

	// Promote an active row, reopening by logical ID on the owning host.
	b.on(proto.MethodSessionsLive, liveRows(row))
	b.on(proto.MethodProjectsList, func(proto.Frame) (any, *proto.Error) {
		return proto.ProjectsResult{Projects: []proto.Project{{Name: "Build", Cwd: row.Cwd}}}, nil
	})
	b.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionOpened{Session: row}, nil
	})
	b.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		s := snapshot(row.Session)
		s.Meta.SessionInfo = row
		return s, nil
	})
	drain(t, m, m.selectSide(m.sidebarSessions()[0]))
	var open proto.SessionOpenParams
	expect(t, b, proto.MethodSessionOpen, &open)
	expect(t, b, proto.MethodSessionSubscribe, nil)
	require.That(t, open.LogicalID == row.LogicalID && open.File == "" && m.cur.ready && m.cur.logicalID == row.LogicalID)
	require.That(t, m.watches[url] == nil && m.daemonKey() == url && m.sidebarScope().key == frontKey)
	require.That(t, initial.editor.Value() == "private draft A" && m.cur.editor.Value() == "" && m.opts.Cwd == "/remote")
	last, err := config.LastDaemon()
	require.That(t, err == nil && last == frontKey && m.handle(msg) == nil)
	noQueuedRequest(t, front)
	remote := m.cur
	remote.editor.SetValue("private draft B")
	drain(t, m, m.newDraft())
	require.That(t, m.daemonKey() == frontKey && m.cur == initial && m.cur.editor.Value() == "private draft A")
	// Turning off startup follow does not discard a host already visited.
	m.openDaemonMenu()
	press(t, m, key(tea.KeyDown), key(tea.KeyRight), key(tea.KeyUp), key(tea.KeyEnter))
	keys, err := config.ReadPreferences().DaemonFollowAtStartup()
	require.That(t, err == nil && !slices.Contains(keys, url) && slices.Contains(keys, frontKey))
	require.That(t, m.parked[url].cur == remote && remote.editor.Value() == "private draft B" && m.cur == initial)
}

func TestDaemonFollowMenuAndOptOut(t *testing.T) {
	m, _ := wideFixture(t)
	b, url := newFakeDaemon(t)
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{url: {PID: 10, StartedAt: 123}}, nil, &targets)
	require.NoError(t, config.AddVerifiedDaemon(url, "构建机", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(url, true))
	b.on(proto.MethodSessionsLive, liveRows(proto.SessionInfo{Session: "b", Status: proto.StatusWorking, Title: "编译"}))
	v := watchStep(t, m.followOnStartup())
	m.handle(v)
	m.openDaemonMenu()
	g, st, _ := daemonBox(t, m)
	mustContain(t, m, "★ 构建机", "在线 · ▶ 1")
	clickBox(t, m, g, moreCol(st), cardRow(st, 1))
	mustContain(t, m, "取消启动时关注")
	clickBox(t, m, g, moreCol(st), cardRow(st, 1)+3)
	keys, err := config.ReadPreferences().DaemonFollowAtStartup()
	require.That(t, err == nil && len(keys) == 0 && m.watches[url] == nil && m.parked[url] == nil)
	require.That(t, m.handle(v) == nil && len(sessionTabs(m)) == 0 && m.followOnStartup() == nil)
	watchClosed(t, v, "watch did not stop")
	saved, err := config.SavedDaemonToken(url)
	require.That(t, err == nil && saved == switchCredential && len(targets) == 1)
	require.That(t, req(t, b).Method == proto.MethodSessionsLive)
	noRequest(t, b)
}

func TestDaemonFollowOnlyRememberedTargets(t *testing.T) {
	m, _ := wideFixture(t)
	b, url := newFakeDaemon(t)
	m.opts.DaemonLocal = true
	m.startKey = config.LocalDaemonAliasKey
	duplicate := strings.TrimSuffix(url, "/ws")
	const other = "wss://other.example/ws"
	for _, u := range []string{url, duplicate, m.daemonURL, "ws://public.example/ws", other} {
		require.NoError(t, config.AddVerifiedDaemon(u, "", switchCredential, true))
	}
	require.NoError(t, config.AddVerifiedDaemon("wss://invalid.example", "", "not-a-device-credential", true))
	require.NoError(t, config.AddDaemonBookmark("wss://no-token.example"))
	keys := []string{url, duplicate, "local", m.daemonURL, "ws://public.example/ws", "wss://no-token.example", "wss://invalid.example", "wss://not-bookmarked.example"}
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	saved, err := config.ReadPreferences().DaemonBookmarks()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw(map[string]any{"daemonBookmarks": saved, "daemonFollowAtStartup": keys}), 0600))
	var targets []DaemonTarget
	// Restore by canonical endpoint regardless of which alias was saved last.
	switchConnect(m, nil, nil, &targets)
	v := watchStep(t, m.followOnStartup())
	m.handle(v)
	require.That(t, len(targets) == 1 && targets[0].Token == switchCredential && len(m.watches) == 1 && m.watches[url].online)
	require.That(t, req(t, b).Method == proto.MethodSessionsLive)
	noQueuedRequest(t, b)
	m.openDaemonMenu()
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "取消启动时关注")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	updated, err := config.ReadPreferences().DaemonFollowAtStartup()
	require.That(t, err == nil && !slices.Contains(updated, "local") && slices.Contains(updated, url))
}

func TestDaemonFollowIndependentReconnect(t *testing.T) {
	m, _ := wideFixture(t)
	b, url := newFakeDaemon(t)
	_, refused := newGuardedDaemon(t)
	for _, u := range []string{"local", url, refused} {
		if u != "local" {
			require.NoError(t, config.AddVerifiedDaemon(u, "", switchCredential, true))
		}
		require.NoError(t, config.SetDaemonFollowAtStartup(u, true))
	}
	local, localURL := newFakeDaemon(t)
	b.on(proto.MethodSessionsLive, liveRows(
		proto.SessionInfo{Session: "a", LogicalID: "approval", Status: proto.StatusWaiting},
		proto.SessionInfo{Session: "b", LogicalID: "work", Status: proto.StatusWorking},
		proto.SessionInfo{Session: "c", LogicalID: "hidden", Status: proto.StatusWorking, Hidden: true}))
	var targets []DaemonTarget
	switchConnect(m, nil, map[string]string{"local": localURL}, &targets)
	dial := m.opts.Connect
	offline := true
	m.opts.Connect = func(target DaemonTarget) Dialer {
		connect := dial(target)
		return func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
			if target.Local && offline {
				return nil, proto.DaemonInfo{}, client.ErrDaemonUnreachable
			}
			return connect(ctx)
		}
	}
	front, draft, gen := m.conn, m.cur, m.generation
	cmds := m.followOnStartup()().(tea.BatchMsg)
	require.That(t, len(cmds) == 3 && targets[0] == (DaemonTarget{Local: true}))
	retry := m.handle(watchStep(t, cmds[0]))
	pump := m.handle(watchStep(t, cmds[1]))
	m.handle(watchStep(t, cmds[2]))
	require.That(t, retry != nil && m.watches["local"].retry > 0 && !m.watches["local"].incompatible)
	require.That(t, m.watches[url].online && m.watches[refused].refused)
	require.That(t, req(t, b).Method == proto.MethodSessionsLive)
	other := m.watches[url]
	offline = false
	m.handle(watchStep(t, retry))
	require.That(t, req(t, local).Method == proto.MethodSessionsLive && m.watches["local"].online)
	require.That(t, m.watches[url] == other && m.conn == front && m.cur == draft && m.generation == gen && m.top() == nil)
	token, err := config.SavedDaemonToken(refused)
	require.That(t, err == nil && token == switchCredential)

	// Drop an established connection. Only this host should reconnect,
	// preserving card identities while replacing its connection.
	localWatch, refusedWatch := m.watches["local"], m.watches[refused]
	cards := sessionTabs(m)
	require.That(t, len(cards) == 2 && m.daemonActivity(m.parked[url].running) == "在线 · ▶ 1 · ? 1")
	other.conn.Close()
	lost := watchStep(t, pump)
	retry = m.handle(lost)
	require.That(t, m.watches[url].retry > 0 && m.handle(lost) == nil)
	m.handle(watchStep(t, retry))
	require.That(t, m.watches[url] != other && m.watches[url].online && slices.Equal(cards, sessionTabs(m)))
	require.That(t, m.watches["local"] == localWatch && m.watches[refused] == refusedWatch && m.conn == front && m.generation == gen)
	require.That(t, req(t, b).Method == proto.MethodSessionsLive)
	noQueuedRequest(t, b)
}

func TestDaemonFollowLocalDeduplication(t *testing.T) {
	m, _ := wideFixture(t)
	var targets []DaemonTarget
	_, url := newFakeDaemon(t)
	switchConnect(m, nil, map[string]string{"local": url}, &targets)
	require.NoError(t, config.SetDaemonFollowAtStartup("local", true))
	m.opts.LocalAddress = func() string { return m.daemonURL }
	require.That(t, m.followOnStartup() == nil && len(targets) == 0, "foreground dialed again over local socket")
	require.NoError(t, config.AddVerifiedDaemon(url, "", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(url, true))
	m.opts.LocalAddress = func() string { return strings.TrimSuffix(url, "/ws") }
	cmd := m.followOnStartup()
	require.That(t, len(targets) == 1 && targets[0] == (DaemonTarget{Local: true}) && len(m.watches) == 1)
	m.stopWatch("local")
	require.That(t, cmd() == nil, "cancelled command still dialed")
}

func TestDaemonFollowAfterLocalFallback(t *testing.T) {
	m, _ := wideFixture(t)
	m.opts.DaemonLocal, m.startKey = true, config.LocalDaemonAliasKey
	const refused = "wss://last.example/ws"
	require.NoError(t, config.AddVerifiedDaemon(refused, "Last", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(refused, true))
	m.opts.RefusedDaemon = refused
	var targets []DaemonTarget
	switchConnect(m, nil, nil, &targets)
	require.That(t, m.followOnStartup() == nil && len(targets) == 0, "refused pairing retried on launch")
	require.That(t, m.watches[refused].refused && m.daemonKey() == config.LocalDaemonAliasKey)
	m.setLanguage(i18n.English)
	m.openDaemonMenu()
	mustContain(t, m, "★ Last", "pair again")
	token, err := config.SavedDaemonToken(refused)
	require.That(t, err == nil && token == switchCredential)
}

func TestDaemonFollowMissingProtocol(t *testing.T) {
	m, _ := wideFixture(t)
	b, url := newFakeDaemon(t)
	require.NoError(t, config.AddVerifiedDaemon(url, "", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(url, true))
	m.opts.Connect = func(target DaemonTarget) Dialer {
		return func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
			c, err := client.Dial(ctx, target.URL, target.Token)
			return c, proto.DaemonInfo{}, err
		}
	}
	msg := watchStep(t, m.followOnStartup())
	require.That(t, m.handle(msg) == nil && m.watches[url].incompatible)
	noRequest(t, b)
}

func TestDaemonFollowUnpairedOrIncompatible(t *testing.T) {
	m, _ := wideFixture(t)
	m.setLanguage(i18n.English)
	b, url := newFakeDaemon(t)
	require.NoError(t, config.AddDaemonBookmark(m.daemonURL))
	require.NoError(t, config.AddVerifiedDaemon(url, "Old", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(url, true))
	var targets []DaemonTarget
	switchConnect(m, map[string]proto.DaemonInfo{url: {Protocol: proto.Version + 1}}, nil, &targets)
	msg := watchStep(t, m.followOnStartup())
	require.That(t, m.handle(msg) == nil && m.watches[url].incompatible)
	noRequest(t, b)
	st := m.openDaemonMenuAt(0)
	require.That(t, len(m.daemonActions(st, 0)) == 1, "ephemeral startup credential enabled follow")
	mustContain(t, m, "incompatible")
	m.closeDaemonMenu()
	m.stopWatch(url)
	delete(m.parked, url)
	require.NoError(t, os.Chmod(filepath.Join(os.Getenv(proto.EnvStateDir), "daemon-tokens.json"), 0644))
	require.That(t, m.followOnStartup() == nil && len(targets) == 1 && len(m.parked) == 0, "unsafe token file used")
}

func TestDaemonFollowLiveIdentity(t *testing.T) {
	m, _ := wideFixture(t)
	b, url := newFakeDaemon(t)
	require.NoError(t, config.AddVerifiedDaemon(url, "", switchCredential, true))
	require.NoError(t, config.SetDaemonFollowAtStartup(url, true))
	var targets []DaemonTarget
	infos := map[string]proto.DaemonInfo{url: {PID: 2, StartedAt: 100}}
	switchConnect(m, infos, nil, &targets)
	// Neither an ephemeral handle nor a reused display path identifies a session across restarts.
	row := proto.SessionInfo{Session: "h", File: "/same.jsonl", Status: proto.StatusWorking, Title: "First"}
	b.on(proto.MethodSessionsLive, liveRows(row))
	v := watchStep(t, m.followOnStartup())
	m.handle(v)
	s := m.parked[url]
	require.That(t, len(s.tabs) == 1 && s.tabs[0].session == "h")
	first := s.tabs[0]
	m.sideFocus, m.choice = true, sessionChoice(m, len(m.sidebarSessions())-1)
	// A restart reuses the same ephemeral handle for unrelated work.
	infos[url] = proto.DaemonInfo{PID: 2, StartedAt: 200}
	row.Title = "Second"
	b.on(proto.MethodSessionsLive, liveRows(row))
	next := watchStep(t, m.startWatch(s.item(), 0))
	m.handle(next)
	require.That(t, len(s.tabs) == 1 && s.tabs[0] != first && parkedTitle(m, s, s.tabs[0]) == "Second")
	require.That(t, m.choice == sideNew, "focus transferred to a reused handle")
	require.That(t, m.handle(v) == nil, "stale live message accepted")
	row.LogicalID = "saved"
	next.live = []proto.SessionInfo{row}
	m.handle(next)
	require.That(t, len(s.cards) == 1 && s.tabs[0].logicalID == "saved" && s.tabs[0].session == "")
	next.live[0].Status = proto.StatusWaiting
	m.handle(next)
	require.That(t, len(s.cards) == 1 && s.cards[s.tabs[0]].status == "input")
	next.live = nil
	m.handle(next)
	next.live = []proto.SessionInfo{row}
	m.handle(next)
	require.That(t, len(s.cards) == 1 && s.tabs[0].logicalID == "saved" && s.tabs[0].session == "")
	next.live[0].Hidden = true
	m.handle(next)
	require.That(t, len(s.cards) == 0 && len(s.tabs) == 0, "archived row still shown")

	// A visible row that gains a stable ID must stop matching by handle.
	row.LogicalID, row.Title = "", "Third"
	next.live = []proto.SessionInfo{row}
	m.handle(next)
	third := s.tabs[0]
	next.live[0].LogicalID = "third"
	m.handle(next)
	require.That(t, len(s.tabs) == 1 && s.tabs[0] == third && third.logicalID == "third" && third.session == "")
	infos[url] = proto.DaemonInfo{PID: 3, StartedAt: 300}
	row.Title = "Fourth"
	b.on(proto.MethodSessionsLive, liveRows(row))
	fourth := watchStep(t, m.startWatch(s.item(), 0))
	m.handle(fourth)
	// The reused path shows the newest card; the old one keeps its own title.
	require.That(t, len(s.tabs) == 2 && third.summary.Title == "Third" && s.cards[third].status == "done", third.summary, s.cards[third])
	latest := s.tabs[1]
	require.That(t, latest.session == "h" && parkedTitle(m, s, latest) == "Fourth")
	require.That(t, sessionTabs(m)[0] == latest)
	m.choice = sessionChoice(m, 0)
	fourth.live = append(fourth.live, proto.SessionInfo{Session: "t", LogicalID: "third", Hidden: true})
	m.handle(fourth)
	require.That(t, len(s.tabs) == 1 && s.tabs[0] == latest && m.choice == sessionChoice(m, len(m.sidebarSessions())-1), "selection moved off the surviving card")
}
