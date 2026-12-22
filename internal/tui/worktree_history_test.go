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

func historyTrees(d *fakeDaemon, trees ...proto.Worktree) {
	d.on(proto.MethodWorktreesList, func(proto.Frame) (any, *proto.Error) {
		return proto.WorktreesListResult{DefaultDir: "/trees", Worktrees: trees}, nil
	})
}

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
	historyTrees(d, proto.Worktree{Cwd: "/canonical"}, proto.Worktree{Cwd: liveDir}, proto.Worktree{Cwd: "/trees/one"}, proto.Worktree{Cwd: "/trees/one"}, proto.Worktree{Cwd: "/project"})
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		var rows []proto.SessionSummary
		if slices.Contains(q.AdditionalCwds, "/trees/one") {
			rows = append(rows, proto.SessionSummary{LogicalID: "saved", Name: "Saved", Cwd: "/trees/one"})
		}
		return proto.SessionsListResult{Sessions: rows, Next: "next"}, nil
	})
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	var discovery proto.WorktreesListParams
	expect(t, d, proto.MethodWorktreesList, &discovery)
	require.That(t, discovery.Cwd == "/project")
	q := proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{"/trees/one", liveDir}}
	wantPages(t, d, q)
	m.running = []proto.SessionInfo{
		{Session: "live", LogicalID: "live", Cwd: liveDir, Name: "Live"},
		{Session: "other", Cwd: "/trees/one/sub", Name: "Excluded"},
	}
	ctx, _ := sideLayout(m)
	text := strings.Join(ctx.History, " ")
	require.That(t, len(ctx.History) == 2 && strings.Contains(text, "Saved") && strings.Contains(text, "one") && strings.Contains(text, "Live") && strings.Contains(text, "zed") && !strings.ContainsAny(text, "\x1b\n"), ctx.History)
	drain(t, m, m.moreRecent())
	q.Cursor = "next"
	wantPages(t, d, q)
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
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "id", Name: "Title", Cwd: "/trees/one"}}, Next: "more"}, nil
	})
	drain(t, m, m.openResume(false))
	q := proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{"/trees/one"}}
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

func TestWorktreeHistoryCreate(t *testing.T) {
	m, d := treeFixture(t)
	d.on(proto.MethodWorktreesCreate, func(proto.Frame) (any, *proto.Error) {
		return proto.Worktree{Cwd: "/actual", Branch: "topic"}, nil
	})
	drain(t, m, m.history())
	wantPages(t, d, proto.SessionsListParams{Cwd: "/project"})
	drain(t, m, m.openDraftTree(""))
	require.That(t, req(t, d).Method == proto.MethodWorktreesList)
	wantPages(t, d, proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{"/trees/one"}})
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	typeText(t, m, "topic")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEnter))
	require.That(t, req(t, d).Method == proto.MethodWorktreesCreate)
	var q proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &q)
	require.That(t, q.Cwd == "/project" && q.Cursor == "" && slices.Equal(q.AdditionalCwds, []string{"/actual", "/trees/one"}), q)
	require.That(t, m.cur.cwd == "/actual" && m.opts.Cwd == "/project")
}

func TestWorktreeHistoryStablePages(t *testing.T) {
	m, d := treeFixture(t)
	gitProject(d)
	root, a, b := proto.Worktree{Cwd: "/project"}, proto.Worktree{Cwd: "/a"}, proto.Worktree{Cwd: "/b"}
	historyTrees(d, root, a, b)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		if q.Cursor == "" {
			return recentPage(0, "second"), nil
		}
		return recentPage(20, "third"), nil
	})
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	queued(d)
	drain(t, m, m.moreRecent())
	q := proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{"/a", "/b"}, Cursor: "second"}
	wantPages(t, d, q)
	drain(t, m, m.openResume(false))
	p := m.top()
	resumeInput(t, m, tea.KeyPressMsg{Code: 'x', Text: "x"})
	p.selected = 19
	drain(t, m, m.resumeScrolled(p, 1))
	queued(d)
	require.That(t, len(m.recent) == 40 && len(p.options) == 40)
	a.Branch, b.Head = "renamed", "new"
	historyTrees(d, root, b, a, a)
	drain(t, m, m.update(historyTick(t, m)))
	reads := 0
	for _, f := range queued(d) {
		if f.Method == proto.MethodWorktreesList {
			reads++
		}
	}
	require.That(t, reads == 1 && len(m.recent) == 40 && len(p.options) == 40 && p.nextPage == "third")
	late := m.moreRecent()
	p.selected = 39
	lateResume := m.resumeScrolled(p, 1)
	require.That(t, late != nil && lateResume != nil)
	historyTrees(d, root, b)
	drain(t, m, m.discoverTrees())
	require.That(t, req(t, d).Method == proto.MethodWorktreesList)
	head := proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{"/b"}}
	search := head
	search.Query = "x"
	wantPages(t, d, head, search)
	drain(t, m, late)
	drain(t, m, lateResume)
	q.Cursor = "third"
	oldSearch := q
	oldSearch.Query = "x"
	wantPages(t, d, q, oldSearch)
	require.That(t, len(m.recent) == 20 && len(p.options) == 20 && !p.resumeBusy && !m.recentPages.busy)
	drain(t, m, m.moreRecent())
	head.Cursor = "second"
	wantPages(t, d, head)
}

func TestWorktreeHistoryFirstSend(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	m.trees.started = true
	m.cur.setDraft("keep")
	historyTrees(d, proto.Worktree{Cwd: "/project"})
	drain(t, m, m.send(false))
	list := nextParams[proto.WorktreesListParams](t, d, proto.MethodWorktreesList)
	require.That(t, list.Cwd == "/project" && m.cur.editor.Value() == "keep" && m.cur.cwd == "/trees/one")
	q := proto.SessionsListParams{Cwd: "/project"}
	wantPages(t, d, q)
	drain(t, m, m.openResume(false))
	wantPages(t, d, q)
}

func TestWorktreeHistoryForeignCheck(t *testing.T) {
	for _, scope := range []string{"project", "daemon"} {
		t.Run(scope, func(t *testing.T) {
			m, d := treeFixture(t)
			pickTree(t, m, d)
			m.cur.setDraft("keep")
			late := m.send(false)
			if scope == "project" {
				m.opts.Cwd = "/other"
			} else {
				m.generation++
			}
			historyTrees(d, proto.Worktree{Cwd: "/project"})
			drain(t, m, late)
			list := nextParams[proto.WorktreesListParams](t, d, proto.MethodWorktreesList)
			require.That(t, list.Cwd == "/project" && m.trees.contains("/trees/one"))
			noQueuedRequest(t, d)
		})
	}
}

func TestWorktreeHistoryLateCheck(t *testing.T) {
	m, d := treeFixture(t)
	pickTree(t, m, d)
	m.cur.setDraft("keep")
	late := m.send(false)
	historyTrees(d, proto.Worktree{Cwd: "/project"}, proto.Worktree{Cwd: "/new"})
	drain(t, m, m.discoverTrees())
	historyTrees(d, proto.Worktree{Cwd: "/project"})
	drain(t, m, late)
	for range 2 {
		list := nextParams[proto.WorktreesListParams](t, d, proto.MethodWorktreesList)
		require.That(t, list.Cwd == "/project")
	}
	noQueuedRequest(t, d)
	drain(t, m, m.openResume(false))
	wantPages(t, d, proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{"/new"}})
}

func TestWorktreeHistorySwitch(t *testing.T) {
	m, d := treeFixture(t)
	gitProject(d)
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	queued(d)
	late := m.discoverTrees()
	historyTrees(d, proto.Worktree{Cwd: "/other"}, proto.Worktree{Cwd: "/other-tree"})
	drain(t, m, m.setProject("/other"))
	var discovery proto.WorktreesListParams
	expect(t, d, proto.MethodWorktreesList, &discovery)
	require.That(t, discovery.Cwd == "/other")
	queued(d)
	historyTrees(d, proto.Worktree{Cwd: "/project"}, proto.Worktree{Cwd: "/stale"})
	drain(t, m, late)
	require.That(t, req(t, d).Method == proto.MethodWorktreesList)
	noQueuedRequest(t, d)
	drain(t, m, m.openResume(false))
	wantPages(t, d, proto.SessionsListParams{Cwd: "/other", AdditionalCwds: []string{"/other-tree"}})
}

func TestWorktreeHistoryDiscoveryFailure(t *testing.T) {
	m, d := treeFixture(t)
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return recentPage(0, "next"), nil
	})
	drain(t, m, m.liveReady(proto.SessionsLive{}))
	require.That(t, !slices.Contains(methods(d), proto.MethodWorktreesList), "non-Git startup probed worktrees")
	gitProject(d)
	d.on(proto.MethodWorktreesList, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnknownMethod}
	})
	drain(t, m, m.requestGit())
	require.That(t, slices.Contains(methods(d), proto.MethodWorktreesList) && m.toast.text == "")
	drain(t, m, m.update(historyTick(t, m)))
	wantRefresh(t, m, d)
	drain(t, m, m.moreRecent())
	wantPages(t, d, proto.SessionsListParams{Cwd: "/project", Cursor: "next"})
}

func TestWorktreeHistoryParkedWorkspace(t *testing.T) {
	m, guest := treeFixture(t)
	owner, workspace := treeFixture(t)
	pickTree(t, owner, workspace)
	s := owner.parkScope()
	s.key = "workspace"
	m.workspace, m.parked[s.key] = s, s
	m.watches[s.key] = &daemonWatch{item: s.item(), conn: owner.conn, online: true}
	historyTrees(workspace, proto.Worktree{Cwd: "/project"}, proto.Worktree{Cwd: "/trees/two"})
	workspace.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Next: "next"}, nil
	})
	s.running = []proto.SessionInfo{
		{Session: "two", Cwd: "/trees/two", Name: "Owner"},
		{Session: "one", Cwd: "/trees/one", Name: "Old"},
	}
	drain(t, m, m.loadRecent(s, ""))
	require.That(t, req(t, workspace).Method == proto.MethodWorktreesList)
	q := proto.SessionsListParams{Cwd: "/project", AdditionalCwds: []string{"/trees/two"}}
	wantPages(t, workspace, q)
	require.That(t, len(m.sideEntries()) == 1 && m.sideEntries()[0].session == "two")
	drain(t, m, m.moreRecent())
	q.Cursor = "next"
	wantPages(t, workspace, q)
	noQueuedRequest(t, guest)
	drain(t, m, m.history())
	wantPages(t, guest, proto.SessionsListParams{Cwd: "/project"})
	noQueuedRequest(t, workspace)
}

func TestWorktreeHistoryContinue(t *testing.T) {
	m, d := treeFixture(t)
	m.opts.Continue = true
	gitProject(d)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		q, _ := decode[proto.SessionsListParams](f.Params)
		s := proto.SessionSummary{Cwd: "/project", LogicalID: "project", Name: "Project"}
		if len(q.AdditionalCwds) != 0 {
			s.Cwd, s.LogicalID = "/trees/one", "other"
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
