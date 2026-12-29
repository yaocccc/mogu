package tui

import (
	"maps"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func gitProject(d *fakeDaemon) {
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return proto.FSGitResult{Git: &view.GitStatus{Branch: "main"}}, nil
	})
}

func TestWorktreeSidebarLabels(t *testing.T) {
	m, _ := treeFixture(t)
	m.projects = []proto.Project{{Cwd: "/project", Name: "mogu"}}
	m.recent = []proto.SessionSummary{{LogicalID: "saved", Title: "Saved", Cwd: "/trees/fix-PR2", ProjectCwd: "/project"}}
	m.summaries = []*tab{{session: "live", summary: &proto.SessionInfo{Status: proto.StatusWorking, Title: "Live", Cwd: "/trees/fix-PR2", ProjectCwd: "/project"}}}
	m.opts.ExpandedProjects = []string{m.sidebarGroups()[0].key}
	for _, grouped := range []bool{false, true} {
		m.opts.SidebarByProject = grouped
		ctx, choices := m.sidebarContext(40)
		rows, _ := render.SidebarRowsWithButtons(choices.rows(), m.opts.Theme, 30, 40, ctx)
		text := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, strings.Contains(text, "Live") && strings.Contains(text, "Saved"), text)
		require.That(t, !strings.Contains(text, "fix-PR2"), text)
		if grouped {
			require.That(t, !strings.Contains(text, "mogu/"), text)
		} else {
			require.That(t, strings.Contains(text, "mogu/Live") && strings.Contains(text, "mogu/Saved"), text)
		}
	}
}

func TestWorktreeSidebarProjectSources(t *testing.T) {
	m, _ := treeFixture(t)
	const cwd = "/trees/fix-PR2"
	m.projects = []proto.Project{{Cwd: "/project", Name: "Local"}}
	m.running = []proto.SessionInfo{{Session: "live", ProjectCwd: "/project"}}
	m.recent = []proto.SessionSummary{{LogicalID: "saved", ProjectCwd: "/project"}}
	opened := &tab{cwd: cwd, logicalID: "opened"}
	opened.snapshot.Meta.ProjectCwd = "/project"
	require.That(t, m.cardProjectCwd(opened) == "/project")
	require.That(t, m.cardProjectCwd(&tab{session: "live"}) == "/project")
	require.That(t, m.cardProjectCwd(&tab{logicalID: "saved"}) == "/project")
	require.That(t, m.cardProjectCwd(&tab{projectCwd: "/repo"}) == "/repo")
	require.That(t, m.cardProjectCwd(&tab{}) == "")

	remote := &tab{cwd: cwd, session: "live", listTitle: titleSource{text: "Parked"}}
	host := &daemonScope{
		key:      "remote",
		projects: []proto.Project{{Cwd: "/project", Name: "Remote"}},
		running:  []proto.SessionInfo{{Session: "live", ProjectCwd: "/project"}},
		cards:    map[*tab]parkedCard{remote: {}},
	}
	m.parked[host.key] = host
	rows := sessionLines(m)
	require.That(t, rows[1].Project == "Remote" && rows[1].Name == "Parked" && remote.cwd == cwd, rows)

	m.recent = []proto.SessionSummary{{LogicalID: "orphan", Title: "Unassigned", Cwd: "/unknown"}}
	m.opts.SidebarByProject = true
	m.opts.ExpandedProjects = []string{m.sidebarGroups()[1].key} // No project
	rows = sessionLines(m)
	require.That(t, len(rows) == 2 && rows[0].Name == "Unassigned" && rows[1].Name == "Parked", rows)
	require.That(t, rows[0].Project == "" && rows[1].Project == "", rows)
}

func TestWorktreeHistoryStartup(t *testing.T) {
	m, d := treeFixture(t)
	m.cwdChecked = true
	gitProject(d)
	const liveDir = "/trees/z\x1b[32med\n"
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{
		{LogicalID: "saved", Title: "Saved", Cwd: "/trees/one", ProjectCwd: "/project"},
	}, Next: "next"}, nil))
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	q := proto.SessionsListParams{ByLastUser: true}
	var pages int
	for _, f := range queued(d) {
		require.That(t, f.Method != proto.MethodWorktreesList)
		if f.Method == proto.MethodSessionsList {
			pages++
			got, err := decode[proto.SessionsListParams](f.Params)
			require.NoError(t, err)
			require.That(t, got.ProjectCwd == "" && got.Cwd == "" && got.Indexed && got.ByLastUser && got.Limit == sessionPageSize && got.Cursor == "", got)
		}
	}
	require.That(t, pages == 1)
	m.running = []proto.SessionInfo{
		{Status: proto.StatusWorking, Session: "live", LogicalID: "live", Cwd: liveDir, ProjectCwd: "/project", Title: "Live"},
		{Status: proto.StatusWorking, Session: "other", Cwd: "/trees/one/sub", ProjectCwd: "/elsewhere", Title: "Other"},
	}
	rows := sessionLines(m)
	require.That(t, len(rows) == 3)
	labels := map[string]string{}
	for _, row := range rows {
		labels[row.Name] = row.Project
	}
	require.That(t, maps.Equal(labels, map[string]string{"Other": "elsewhere", "Saved": "project", "Live": "project"}), labels)
	drain(t, m, m.moreRecent())
	q.Cursor = "next"
	wantPages(t, d, q)
	m.running = append(m.running, proto.SessionInfo{Status: proto.StatusWaiting, Session: "exact", Title: "Exact", Cwd: "/project", ProjectCwd: "/elsewhere"})
	require.That(t, len(sessionEntries(m)) == 4)
	for _, e := range m.sidebarSessions() {
		if e.entry.sum.LogicalID == "saved" {
			drain(t, m, m.selectSide(e))
			var open proto.SessionOpenParams
			expect(t, d, proto.MethodSessionOpen, &open)
			require.That(t, open.LogicalID == "saved" && open.File == "" && m.opts.Cwd == "/project", open)
			return
		}
	}
	t.Fatal("missing saved worktree row")
}

func TestWorktreeHistoryResume(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "id", Title: "Title", Cwd: "/trees/one", ProjectCwd: "/project"}}, Next: "more"}, nil
	})
	drain(t, m, m.openResume(false))
	q := proto.SessionsListParams{ProjectCwd: "/project"}
	wantPages(t, d, q)
	p := m.top()
	require.That(t, p.options[0].detail == "one" && p.options[0].value == historyKey("id", ""), p.options)
	resumeInput(t, m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	q.Query = "a"
	wantPages(t, d, q)
	drain(t, m, m.resumeScrolled(p, 1))
	q.Cursor = "more"
	wantPages(t, d, q)
	for _, tc := range []struct {
		filter string
		want   proto.SessionsListParams
	}{
		{"all", proto.SessionsListParams{Query: "a"}},
		{"archived", proto.SessionsListParams{Query: "a", Hidden: true}},
		{"backend:test", proto.SessionsListParams{Query: "a", Source: "test"}},
	} {
		drain(t, m, m.selectResumeFilter(p, tc.filter))
		wantPages(t, d, tc.want)
	}
}

func TestWorktreeHistoryIndependentOfPicker(t *testing.T) {
	m, d := treeFixture(t)
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return recentPage(0, "next"), nil
	})
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	require.That(t, !slices.Contains(methods(d), proto.MethodWorktreesList), "non-Git startup probed worktrees")
	gitProject(d)
	drain(t, m, m.requestGit())
	require.That(t, !slices.Contains(methods(d), proto.MethodWorktreesList))
	pickTree(t, m, d)
	drain(t, m, m.update(historyTick(t, m)))
	wantRefresh(t, d)
	drain(t, m, m.moreRecent())
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true, Cursor: "next"})
}

func TestWorktreeHistoryParkedWorkspace(t *testing.T) {
	m, guest := treeFixture(t)
	owner, workspace := treeFixture(t)
	pickTree(t, owner, workspace)
	s := owner.parkScope()
	s.key = "workspace"
	m.workspace, m.parked[s.key] = s, s
	m.watches[s.key] = &daemonWatch{item: s.item(), conn: owner.conn, online: true}
	workspace.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Next: "next"}, nil
	})
	s.running = []proto.SessionInfo{
		{Status: proto.StatusWorking, Session: "two", Cwd: "/trees/two", ProjectCwd: "/project", Title: "Owner"},
		{Status: proto.StatusWorking, Session: "one", Cwd: "/trees/one", Title: "Old"},
	}
	drain(t, m, m.refreshHistory(s))
	q := proto.SessionsListParams{ByLastUser: true}
	wantPages(t, workspace, q)
	require.That(t, len(sessionEntries(m)) == 2 && sessionEntries(m)[0].session == "two" && sessionEntries(m)[1].session == "one")
	drain(t, m, m.moreRecent())
	q.Cursor = "next"
	wantPages(t, workspace, q)
	noQueuedRequest(t, guest)
	drain(t, m, m.history())
	wantPages(t, guest, proto.SessionsListParams{ByLastUser: true})
	noQueuedRequest(t, workspace)
}

func TestWorktreeHistoryContinue(t *testing.T) {
	m, d := treeFixture(t)
	m.opts.Continue = true
	gitProject(d)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		s := proto.SessionSummary{Cwd: "/project", LogicalID: "project", Title: "Project"}
		if q.ProjectCwd == "" && q.Cwd == "" && len(q.LogicalIDs) == 0 {
			s.Cwd, s.LogicalID, s.ProjectCwd = "/trees/one", "other", "/elsewhere"
		} else if len(q.LogicalIDs) == 0 && (q.Cwd != "/project" || q.ProjectCwd != "") {
			t.Errorf("unexpected continue scope: %+v", q)
		}
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{s}}, nil
	})
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	wantList(t, d, proto.SessionsListParams{Cwd: "/project"})
	require.That(t, m.startup && !slices.Contains(methods(d), proto.MethodSessionOpen))
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	var open proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &open)
	require.That(t, open.LogicalID == "project" && open.File == "" && m.cur.logicalID == "project", open)
	require.That(t, len(m.recent) == 1 && m.recent[0].LogicalID == "other")
}
