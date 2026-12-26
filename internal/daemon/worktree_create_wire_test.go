//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreeSessionRejectWire(t *testing.T) {
	t.Parallel()
	repo := worktreeRepo(t)
	linked := filepath.Join(filepath.Dir(repo), "linked")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "topic", linked)
	cfg, fk := routedFakeConfig(t, "local", "store")
	f, _ := recoveryDaemon(t, cfg)
	a := f.connect(t)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	list := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: repo})
	require.That(t, len(list.Worktrees) == 2 && list.Worktrees[1].Cwd == linked, list)
	reject := func(id, cwd string) {
		t.Helper()
		v := proto.SessionNewParams{CreationID: id, RouteID: models.Routes[0].RouteID, ProjectCwd: repo, Cwd: cwd}
		e := a.wait(a.send(proto.MethodSessionNew, v), nil)
		counts, live := fk.Counts(), liveList(a)
		require.That(t, e != nil && e.Code == proto.CodeBadRequest && counts.Opened == 0 && counts.NativeSends == 0 && len(live) == 0, e, counts, live)
		a.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: id})
	}
	gitRun(t, repo, "worktree", "remove", linked)
	gitRun(t, repo, "init", "-q", "-b", "independent", linked)
	reject("replaced", list.Worktrees[1].Cwd)
}

func TestWorktreeSessionOrdinaryWire(t *testing.T) {
	t.Parallel()
	cfg, fk := routedFakeConfig(t, "local", "store")
	f, _ := recoveryDaemon(t, cfg)
	a := f.connect(t)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	for _, id := range []string{"default", "explicit"} {
		v := proto.SessionNewParams{CreationID: id, RouteID: models.Routes[0].RouteID}
		if id == "explicit" {
			v.Cwd, v.ProjectCwd = cfg.Cwd, cfg.Cwd+"/."
		}
		got := callResult[proto.SessionOpened](a, proto.MethodSessionNew, v).Session
		require.That(t, got.Cwd == cfg.Cwd && got.ProjectCwd == cfg.Cwd, got)
	}
	require.That(t, fk.Counts().Opened == 2, fk.Counts())
}

func TestWorktreeSessionDistinctWire(t *testing.T) {
	t.Parallel()
	repo := worktreeRepo(t)
	root := filepath.Dir(repo)
	linked, stale := filepath.Join(root, "linked"), filepath.Join(root, "stale")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	gitRun(t, repo, "worktree", "add", "-q", "--detach", stale)
	gitRun(t, repo, "worktree", "lock", stale)
	require.NoError(t, os.Rename(stale, stale+"-moved"))
	require.NoError(t, os.Mkdir(stale, 0o700))
	// A copied gitfile addresses the same per-worktree Git directory.
	marker, err := os.ReadFile(filepath.Join(linked, ".git"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(stale, ".git"), marker, 0o600))
	cfg, fk := routedFakeConfig(t, "local", "store")
	cfg.Cwd = repo // a valid default must not substitute for an explicit cwd
	f, _ := recoveryDaemon(t, cfg)
	a := f.connect(t)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	v := proto.SessionNewParams{CreationID: "copied", RouteID: models.Routes[0].RouteID, ProjectCwd: linked, Cwd: stale}
	a.fails(proto.CodeBadRequest, proto.MethodSessionNew, v)
	v.CreationID, v.Cwd = "implicit", ""
	a.fails(proto.CodeBadRequest, proto.MethodSessionNew, v)
	// The stale registration is not valid from a third checkout either.
	v.CreationID, v.ProjectCwd, v.Cwd = "sibling", repo, stale
	a.fails(proto.CodeBadRequest, proto.MethodSessionNew, v)
	require.That(t, fk.Counts().Opened == 0 && len(liveList(a)) == 0, fk.Counts())
	list := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: repo})
	require.That(t, len(list.Worktrees) == 2 && list.Worktrees[1].Cwd == linked, list)
	list = callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: stale})
	require.That(t, len(list.Worktrees) == 0 && list.DefaultDir == "", list)
}

func TestWorktreeSessionForkWire(t *testing.T) {
	t.Parallel()
	repo := worktreeRepo(t)
	e := queueEdgeFixture(t)
	linked := filepath.Join(e.root, "linked")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	v := proto.SessionNewParams{CreationID: "linked", RouteID: e.pi, ProjectCwd: repo, Cwd: linked}
	h := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v).Session
	e.submitCompleted(t, h.Session, e.pi, "warm", "original task")
	users := usersUntil(e.w, h.Session, 1, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Actions.Fork && e.s.SessionRefreshIdle(h.Session)
	})
	fork := e.w.forked(h.Session, users[0])
	page := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{ProjectCwd: repo})
	require.That(t, page.Total == 2 && len(page.Sessions) == 2, page)
	child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{File: fork.File}).Session
	require.That(t, child.ParentLogicalID == h.LogicalID && child.Cwd == linked && child.ProjectCwd == repo, child)
	snap := e.w.snapshot(child.Session)
	require.That(t, snap.Meta.ProjectCwd == repo, snap.Meta)
}

func TestWorktreeSessionHandoffWire(t *testing.T) {
	t.Parallel()
	repo := worktreeRepo(t)
	e := queueEdgeFixture(t)
	// The destination fixture only accepts execution directories inside its sandbox.
	linked := filepath.Join(e.root, "linked")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	v := proto.SessionNewParams{CreationID: "linked", RouteID: e.pi, ProjectCwd: repo, Cwd: linked}
	h := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v).Session
	require.That(t, e.w.snapshot(h.Session).Meta.ProjectCwd == repo, h)
	e.submitCompleted(t, h.Session, e.pi, "warm", "original task")
	m := e.w.until(h.Session, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Source == "pi" }).Meta
	require.That(t, m.ProjectCwd == repo, m)
	draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: h.Session, TargetBackend: "cx",
	})
	require.That(t, draft.Cwd == linked && draft.ProjectCwd == repo && draft.TargetBackend == "cx", draft)
	dst := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{
		CreationID: "linked-handoff", RouteID: e.cx, ProjectCwd: draft.ProjectCwd, Cwd: draft.Cwd,
	}).Session
	e.submitCompleted(t, dst.Session, e.cx, "next", draft.Text+"continue")
	reopened := coldEdge(t, e, dst.LogicalID)
	require.That(t, reopened.Cwd == linked && reopened.ProjectCwd == repo && reopened.LogicalID != h.LogicalID, reopened)
}

func TestWorktreeSessionReplayWire(t *testing.T) {
	t.Parallel()
	repo := worktreeRepo(t)
	root := filepath.Dir(repo)
	project, alias := filepath.Join(root, "project"), filepath.Join(root, "alias")
	linked := filepath.Join(root, "linked")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "project", project)
	gitRun(t, repo, "worktree", "add", "-q", "-b", "topic", linked)
	require.NoError(t, os.Symlink(project, alias))
	cfg, fk := routedFakeConfig(t, "local", "store")
	f, stop := recoveryDaemon(t, cfg)
	a, b := f.connect(t), f.connect(t)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	v := proto.SessionNewParams{CreationID: "lost", RouteID: models.Routes[0].RouteID, ProjectCwd: alias + "/.", Cwd: linked + "/."}
	a.send(proto.MethodSessionNew, v) // lose the reply; observe publication from another connection
	var live []proto.SessionInfo
	waitFor(t, 5*time.Second, "linked session", func() bool {
		live = liveList(b)
		return len(live) == 1
	})
	a.c.CloseNow()
	events := decodedWireEvents[proto.SessionsLive](t, b.events, proto.EventSessionsLive)
	require.That(t, len(events) > 0 && len(events[len(events)-1].Sessions) == 1 && events[len(events)-1].Sessions[0].ProjectCwd == alias, events)
	require.That(t, live[0].Cwd == linked && live[0].ProjectCwd == alias && live[0].LogicalID != "", live)
	gitRun(t, repo, "worktree", "remove", linked)
	require.NoError(t, os.Remove(alias))
	v.ProjectCwd, v.Cwd = alias, linked
	got := callResult[proto.SessionOpened](b, proto.MethodSessionNew, v).Session
	require.That(t, got.Session == live[0].Session && got.LogicalID == live[0].LogicalID && got.ProjectCwd == alias, got, live)
	for _, changed := range []string{repo, ""} {
		v.ProjectCwd = changed
		b.fails(proto.CodeConflict, proto.MethodSessionNew, v)
	}
	counts := fk.Counts()
	require.That(t, counts.Opened == 1 && counts.NativeSends == 0 && len(liveList(b)) == 1, counts)

	stop()
	reopened, _ := recoveryDaemon(t, cfg)
	c := reopened.connect(t)
	page := callResult[proto.SessionsListResult](c, proto.MethodSessionsList, proto.SessionsListParams{ProjectCwd: alias})
	require.That(t, page.Total == 1 && len(page.Sessions) == 1, page)
	row := page.Sessions[0]
	require.That(t, row.LogicalID == got.LogicalID && row.Cwd == linked && row.ProjectCwd == alias, row)
	tabs := callResult[proto.SessionsListResult](c, proto.MethodSessionsList, proto.SessionsListParams{LogicalIDs: []string{row.LogicalID}})
	require.That(t, len(tabs.Sessions) == 1 && tabs.Sessions[0].ProjectCwd == alias, tabs)
	resumed := callResult[proto.SessionOpened](c, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID}).Session
	require.That(t, resumed.Cwd == linked && resumed.ProjectCwd == alias, resumed)
	snap := c.snapshot(resumed.Session)
	require.That(t, snap.Meta.ProjectCwd == alias && fk.Counts().Opened == 1, snap.Meta, fk.Counts())
}
