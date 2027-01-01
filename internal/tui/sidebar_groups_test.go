package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/sidebar"
)

func TestSidebarGroupOwnership(t *testing.T) {
	m, d := modelFixture(t)
	m.projects = []proto.Project{{Name: "One", Cwd: "/a/"}, {Name: "Alias", Cwd: "/a"}, {Name: "Root", Cwd: "/"}}
	groups := m.sidebarGroups()
	require.That(t, len(groups) == 3 && groups[0].Name == "One" && groups[0].Root == "/a" && groups[1].Root == "/" && groups[2].Root == "" && groups[1].Key != groups[2].Key, groups)
	m.recent = []proto.SessionSummary{
		{Cwd: "/", ProjectCwd: "/a", Title: "checkout"}, {Cwd: "/a/", Title: "exact"}, {Cwd: "/", Title: "root"},
		{Cwd: "/a/sub", Title: "nested"}, {Cwd: "/a", ProjectCwd: "/removed", Title: "orphan"},
	}
	m.opts.ExpandedProjects = []string{"other\x00/a", groups[0].Key, groups[2].Key}
	drain(t, m, m.setSidebarByProject(true))
	for i, want := range [][]string{{"checkout", "exact"}, {"root"}, {"nested", "orphan"}} {
		_, rows := m.sidebarScope().groupRecent(groups[i])
		var names []string
		for _, row := range rows {
			names = append(names, row.Title)
		}
		require.That(t, slices.Equal(names, want), names)
	}
	noQueuedRequest(t, d)
	drain(t, m, event(m, proto.EventProjectsChanged, proto.ProjectsResult{Projects: m.projects[2:]}))
	pref := config.ReadPreferences()
	keys, err := pref.ExpandedProjects()
	require.NoError(t, err)
	mode, err := pref.SidebarByProject()
	require.NoError(t, err)
	require.That(t, mode && slices.Equal(keys, []string{"other\x00/a", groups[2].Key}), keys)
}

func TestSidebarFoldedOwnerAndHost(t *testing.T) {
	m, d := wideFixture(t)
	m.projects = []proto.Project{{Name: "Owner", Cwd: "/a"}, {Name: "Checkout", Cwd: "/b"}}
	m.recent = []proto.SessionSummary{{LogicalID: "parent", ProjectCwd: "/a", Cwd: "/b", Title: "Parent"}}
	m.running = []proto.SessionInfo{
		{LogicalID: "parent", Session: "live", ProjectCwd: "/b", Cwd: "/b", Status: proto.StatusWorking},
		{LogicalID: "child", DelegatedBy: "parent", Session: "worker", Status: proto.StatusWaiting},
	}
	remote := newTab()
	remote.logicalID = "parent"
	host := &daemonScope{key: "remote", cards: map[*tab]parkedCard{remote: {status: "working"}}}
	m.parked[host.key] = host
	m.opts.SidebarByProject = true
	groups := m.sidebarGroups()
	m.opts.ExpandedProjects = []string{groups[1].Key}
	items := m.sideChoices().items
	if len(items) < 3 || items[1].row.Name != "● Owner" || items[2].row.Name != "Checkout" || m.groupPages[groups[0].Key] != nil {
		t.Fatal("waiting child moved to its checkout or fetched the folded owner", sessionLines(m))
	}
	if rows := m.sidebarSessions(); len(rows) != 1 || rows[0].scope != host || rows[0].tab != remote || rows[0].activity.WaitingChild != "" {
		t.Fatal("folded owner leaked into shortcuts or remote host", rows)
	}
	m.side.folded = map[string]bool{"host:" + host.key: true}
	m.opts.ExpandedProjects = append(m.opts.ExpandedProjects, groups[0].Key)
	if rows := m.sidebarSessions(); len(rows) != 1 || rows[0].scope != &m.daemonScope || rows[0].activity.WaitingChild != "child" {
		t.Fatal("expected only the local waiting target", rows)
	}
	m.side.folded["projects"] = true
	if len(m.sidebarSessions()) != 0 {
		t.Fatal("projects heading did not fold the entire list")
	}
	noQueuedRequest(t, d)
}

func TestSidebarGroupPages(t *testing.T) {
	m, d := modelFixture(t)
	m.projects = []proto.Project{{Cwd: "/a"}, {Cwd: "/b"}}
	groups := m.sidebarGroups()
	a, b, none := groups[0], groups[1], groups[2]
	m.opts.SidebarByProject, m.opts.ExpandedProjects = true, []string{a.Key, none.Key}
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		row := proto.SessionSummary{Title: q.ProjectCwd + q.Cursor, Cwd: q.ProjectCwd}
		if q.ProjectCwd == "" {
			row.Cwd = "/b"
		}
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}, Next: q.Cursor + "x"}, nil
	})
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, proto.SessionsListParams{ByLastUser: true, ProjectCwd: "/a"})
	drain(t, m, m.toggleSidebarGroup(b))
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, ProjectCwd: "/b"})
	groups = m.sidebarGroups()
	a, b, none = groups[0], groups[1], groups[2]
	require.That(t, a.Expanded && b.Expanded && none.Expanded)
	stale := m.moreGroup(a)
	other := m.moreGroup(b)
	drain(t, m, other)
	drain(t, m, m.toggleSidebarGroup(a))
	drain(t, m, m.toggleSidebarGroup(m.sidebarGroups()[0]))
	drain(t, m, stale)
	pa, ra := m.sidebarScope().groupRecent(a)
	pb, rb := m.sidebarScope().groupRecent(b)
	require.That(t, len(ra) == 1 && pa.next == "x" && len(rb) == 2 && rb[1].Title == "/bx" && pb.next == "xx", ra, rb)
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, ProjectCwd: "/b", Cursor: "x"}, proto.SessionsListParams{ByLastUser: true, ProjectCwd: "/a"}, proto.SessionsListParams{ByLastUser: true, ProjectCwd: "/a", Cursor: "x"})
	drain(t, m, m.moreGroup(none))
	for _, cursor := range []string{"x", "xx", "xxx", "xxxx", "xxxxx"} {
		wantList(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: cursor})
	}
	pn, rows := m.sidebarScope().groupRecent(none)
	require.That(t, len(rows) == 0 && pn.next == "xxxxxx" && m.recentPages.next == "x" && len(m.recent) == 1)
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Next: "x", Sessions: []proto.SessionSummary{{Cwd: "/other", Title: "found"}}}, nil))
	drain(t, m, m.moreGroup(none))
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: "xxxxxx"})
	_, rows = m.sidebarScope().groupRecent(none)
	require.That(t, len(rows) == 1 && rows[0].Title == "found" && pn.next == "", "repeated cursor", pn.next, rows)
	m.lessGroup(none)
	m.lessGroup(b)
	require.That(t, pn.next == "x" && pb.next == "x" && len(m.tabs) == 1 && !m.recentPages.expanded)
	noQueuedRequest(t, d)
}

func TestSidebarProjectDraftSuperseded(t *testing.T) {
	m, _ := modelFixture(t)
	owner, d := modelFixture(t)
	owner.projects = []proto.Project{{Name: "Other", Cwd: "/other"}, {Name: "Current", Cwd: "/project"}}
	owner.selected, owner.cwdChecked = refOf(owner.projects[1]), true
	owner.cur.setDraftTarget("/project", "/worktree")
	projectDaemon(d, owner.projects)
	s := owner.parkScope()
	m.workspace, m.parked[s.key] = s, s
	m.startKey, m.startDial = s.key, owner.dial

	// The workspace is restored synchronously, but retryMsg arrives after navigation.
	reconnect := m.sidebarProjectDraft(m.sidebarGroups()[0])
	require.That(t, m.workspace == nil && m.conn == nil && m.cur == owner.cur)
	drain(t, m, m.newDraft())
	drain(t, m, reconnect)
	require.That(t, m.conn != nil && m.cur == owner.cur)
	if !m.cur.unlisted() || m.selected != owner.selected || m.cur.draftProject() != "/project" || m.cur.cwd != "/worktree" {
		t.Errorf("after reconnect: unlisted=%t selected=%v project=%q cwd=%q", m.cur.unlisted(), m.selected, m.cur.draftProject(), m.cur.cwd)
	}
	require.That(t, !slices.Contains(methods(d), proto.MethodProjectsUse), "superseded project was activated")
}

func TestSidebarGroupPromoteGuest(t *testing.T) {
	m, d := modelFixture(t)
	m.projects = []proto.Project{{Cwd: "/a"}, {Cwd: "/b"}}
	groups := m.sidebarGroups()
	a, b := groups[0], groups[1]
	m.opts.SidebarByProject, m.opts.ExpandedProjects = true, []string{a.Key, b.Key}
	m.groupPager(b).pages = []sessionPage{{}} // cached before this host became a guest
	m.workspace = &daemonScope{key: "other"}
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		return proto.SessionsListResult{Next: "next", Sessions: []proto.SessionSummary{{LogicalID: "id", Cwd: q.ProjectCwd}}}, nil
	})
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true})
	drain(t, m, m.useDaemon(m.daemonScope.item()))
	for _, g := range []sidebar.Group{a, b} {
		p, rows := m.sidebarScope().groupRecent(g)
		if p.next != "next" || len(rows) != 1 {
			t.Errorf("promoted guest did not load %s", g.Root)
		}
	}
	require.That(t, len(methods(d)) == 2, "expected just the two expanded project requests")
}

func TestSidebarGroupShortPager(t *testing.T) {
	m, d := wideFixture(t)
	g := m.sidebarGroups()[0]
	m.opts.SidebarByProject, m.opts.ExpandedProjects = true, []string{g.Key}
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.Cursor == "" {
			return proto.SessionsListResult{Next: "next"}, nil
		}
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "one"}}}, nil
	})
	drain(t, m, m.history())
	refresh := m.history()
	if row := pagerLine(m); row.Pager&render.HistoryMore != 0 && !row.Busy {
		t.Error("No project More enabled during shared refresh")
	}
	drain(t, m, refresh)
	drain(t, m, recentButton(t, m, render.HistoryMore))
	require.That(t, pagerLine(m).Pager == render.HistoryLess, "short expanded page missing Less")
	drain(t, m, recentButton(t, m, render.HistoryLess))
	require.That(t, len(m.sidebarSessions()) == 0 && pagerLine(m).Pager == render.HistoryMore)
}

func TestSidebarGroupWatchRefresh(t *testing.T) {
	m, guest := modelFixture(t)
	owner, d := modelFixture(t)
	s := owner.parkScope()
	s.projects = []proto.Project{{Cwd: "/a"}}
	m.workspace, m.parked[s.key] = s, s
	watch := &daemonWatch{item: s.item(), conn: owner.conn, online: true}
	m.watches[s.key] = watch
	g := m.sidebarGroups()[0]
	m.opts.SidebarByProject, m.opts.ExpandedProjects = true, []string{g.Key}
	first := proto.SessionsListParams{ByLastUser: true, ProjectCwd: "/a"}
	next := proto.SessionsListParams{ByLastUser: true, ProjectCwd: "/a", Cursor: "next"}
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.Cursor == "next" {
			return proto.SessionsListResult{Next: "last", TitlesPending: true, Sessions: []proto.SessionSummary{{Cwd: "/a", LogicalID: "cold"}}}, nil
		}
		return proto.SessionsListResult{Next: "next", Sessions: []proto.SessionSummary{{Cwd: "/a", Title: "head"}}}, nil
	})
	drain(t, m, m.refreshHistory(s))
	drain(t, m, m.moreGroup(g))
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, first, next)
	p, rows := m.sidebarScope().groupRecent(g)
	require.That(t, len(rows) == 1 && p.waitingStart() == 1 && m.moreGroup(g) == nil)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		return proto.SessionsListResult{Next: "next", Sessions: []proto.SessionSummary{{Cwd: "/a", Title: "ready" + q.Cursor}}}, nil
	})
	// A new send on a watched writer refreshes both loaded cursor chains.
	s.running = []proto.SessionInfo{{Session: "h", LogicalID: "cold", LastUserAt: 1}}
	live := []proto.SessionInfo{{Session: "h", LogicalID: "cold", LastUserAt: 2}}
	cmds := m.receiveWatch(watchMsg{watch: watch, conn: owner.conn, live: live})().(tea.BatchMsg)
	drain(t, m, cmds[0]) // the other command waits for the next watch event
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, first, next)
	_, rows = m.sidebarScope().groupRecent(g)
	require.That(t, len(rows) == 2 && rows[1].Title == "readynext" && p.waitingStart() < 0)
	late := m.loadRecent(s, g.Key, "")()
	m.watches[s.key] = &daemonWatch{item: s.item(), conn: owner.conn, online: true}
	s.cancelRecent()
	current := m.loadRecent(s, g.Key, "")
	drain(t, m, m.update(late))
	require.That(t, p.busy, "old watch completed a newer request")
	drain(t, m, current)
	wantPages(t, d, first, first)

	// A watch change invalidates an in-flight unassigned continuation, too.
	none := m.sidebarGroups()[1]
	drain(t, m, m.toggleSidebarGroup(none))
	old := m.moreGroup(none)()
	refresh := m.refreshHistory(s)
	drain(t, m, m.update(old))
	pn, _ := m.sidebarScope().groupRecent(none)
	require.That(t, len(pn.pages) == 1 && pn.next == "next", "applied stale watch continuation")
	drain(t, m, refresh)
	require.That(t, len(pn.pages) == 2 && !pn.busy && s.recentPages.next == "next")
	noQueuedRequest(t, guest)
}
