package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func gitProject(d *fakeDaemon) {
	d.on(proto.MethodFSGit, func(proto.Frame) (any, *proto.Error) {
		return proto.FSGitResult{Git: &view.GitStatus{Branch: "main"}}, nil
	})
}

func TestWorktreeHistoryStartup(t *testing.T) {
	m, d := treeFixture(t)
	m.askedSetup = true
	gitProject(d)
	const liveDir = "/trees/z\x1b[32med\n"
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{
		{LogicalID: "saved", Name: "Saved", Cwd: "/trees/one", ProjectCwd: "/project"},
	}, Next: "next"}, nil))
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	q := proto.SessionsListParams{ProjectCwd: "/project"}
	var pages int
	for _, f := range queued(d) {
		require.That(t, f.Method != proto.MethodWorktreesList)
		if f.Method == proto.MethodSessionsList {
			pages++
			got, err := decode[proto.SessionsListParams](f.Params)
			require.NoError(t, err)
			require.That(t, got.ProjectCwd == "/project" && got.Cwd == "" && got.Indexed && got.Limit == sessionPageSize && got.Cursor == "", got)
		}
	}
	require.That(t, pages == 1)
	m.running = []proto.SessionInfo{
		{Session: "live", LogicalID: "live", Cwd: liveDir, ProjectCwd: "/project", Name: "Live"},
		{Session: "other", Cwd: "/trees/one/sub", ProjectCwd: "/elsewhere", Name: "Excluded"},
	}
	ctx, _ := sideLayout(m)
	text := strings.Join(ctx.History, " ")
	require.That(t, len(ctx.History) == 2 && strings.Contains(text, "Saved") && strings.Contains(text, "one") && strings.Contains(text, "Live") && strings.Contains(text, "zed") && !strings.ContainsAny(text, "\x1b\n"), ctx.History)
	drain(t, m, m.moreRecent())
	q.Cursor = "next"
	wantPages(t, d, q)
	m.running = append(m.running, proto.SessionInfo{Session: "exact", Name: "Exact", Cwd: "/project", ProjectCwd: "/elsewhere"})
	require.That(t, len(m.sideEntries()) == 3)
	for _, e := range m.sideEntries() {
		if e.sum.LogicalID == "saved" {
			drain(t, m, m.selectEntry(e))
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
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "id", Name: "Title", Cwd: "/trees/one", ProjectCwd: "/project"}}, Next: "more"}, nil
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
	wantRefresh(t, m, d)
	drain(t, m, m.moreRecent())
	wantPages(t, d, proto.SessionsListParams{ProjectCwd: "/project", Cursor: "next"})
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
		{Session: "two", Cwd: "/trees/two", ProjectCwd: "/project", Name: "Owner"},
		{Session: "one", Cwd: "/trees/one", Name: "Old"},
	}
	drain(t, m, m.loadRecent(s, ""))
	q := proto.SessionsListParams{ProjectCwd: "/project"}
	wantPages(t, workspace, q)
	require.That(t, len(m.sideEntries()) == 1 && m.sideEntries()[0].session == "two")
	drain(t, m, m.moreRecent())
	q.Cursor = "next"
	wantPages(t, workspace, q)
	noQueuedRequest(t, guest)
	drain(t, m, m.history())
	wantPages(t, guest, proto.SessionsListParams{ProjectCwd: "/project"})
	noQueuedRequest(t, workspace)
}

func TestWorktreeHistoryContinue(t *testing.T) {
	m, d := treeFixture(t)
	m.opts.Continue = true
	gitProject(d)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		s := proto.SessionSummary{Cwd: "/project", LogicalID: "project", Name: "Project"}
		if q.ProjectCwd == "/project" && q.Cwd == "" {
			s.Cwd, s.LogicalID, s.ProjectCwd = "/trees/one", "other", q.ProjectCwd
		} else if len(q.LogicalIDs) == 0 && (q.Cwd != "/project" || q.ProjectCwd != "") {
			t.Errorf("unexpected continue scope: %+v", q)
		}
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{s}}, nil
	})
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	require.That(t, m.startup && !slices.Contains(methods(d), proto.MethodSessionOpen))
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	var open proto.SessionOpenParams
	expect(t, d, proto.MethodSessionOpen, &open)
	require.That(t, open.LogicalID == "project" && open.File == "" && m.cur.logicalID == "project", open)
	require.That(t, len(m.recent) == 1 && m.recent[0].LogicalID == "other")
}
