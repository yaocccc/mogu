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
	repo := worktreeRepo(t)
	linked := filepath.Join(filepath.Dir(repo), "linked")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "topic", linked)
	cfg, fk := routedFakeConfig(t, "local", "store")
	f, _ := recoveryDaemon(t, cfg)
	a := f.connect(t)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	list := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: repo})
	require.That(t, len(list.Worktrees) == 2 && list.Worktrees[1].Cwd == linked, list)
	reject := func(cwd string) {
		t.Helper()
		v := proto.SessionNewParams{RouteID: models.Routes[0].RouteID, ProjectCwd: repo, Cwd: cwd}
		e := a.wait(a.send(proto.MethodSessionNew, v), nil)
		counts, live := fk.Counts(), liveList(a)
		require.That(t, e != nil && e.Code == proto.CodeBadRequest && counts.Opened == 0 && counts.NativeSends == 0 && len(live) == 0, e, counts, live)
	}
	gitRun(t, repo, "worktree", "remove", linked)
	gitRun(t, repo, "init", "-q", "-b", "independent", linked)
	reject(list.Worktrees[1].Cwd)
}

func TestWorktreeSessionOrdinaryWire(t *testing.T) {
	cfg, fk := routedFakeConfig(t, "local", "store")
	f, _ := recoveryDaemon(t, cfg)
	a := f.connect(t)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	for _, id := range []string{"default", "explicit"} {
		v := proto.SessionNewParams{RouteID: models.Routes[0].RouteID}
		if id == "explicit" {
			v.Cwd, v.ProjectCwd = cfg.Cwd, cfg.Cwd+"/."
		}
		got := callResult[proto.SessionOpened](a, proto.MethodSessionNew, v).Session
		require.That(t, got.Cwd == cfg.Cwd && got.ProjectCwd == cfg.Cwd, got)
	}
	require.That(t, fk.Counts().Opened == 2, fk.Counts())
}

func TestWorktreeSessionDistinctWire(t *testing.T) {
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
	v := proto.SessionNewParams{RouteID: models.Routes[0].RouteID, ProjectCwd: linked, Cwd: stale}
	a.fails(proto.CodeBadRequest, proto.MethodSessionNew, v)
	v.Cwd = ""
	a.fails(proto.CodeBadRequest, proto.MethodSessionNew, v)
	// The stale registration is not valid from a third checkout either.
	v.ProjectCwd, v.Cwd = repo, stale
	a.fails(proto.CodeBadRequest, proto.MethodSessionNew, v)
	require.That(t, fk.Counts().Opened == 0 && len(liveList(a)) == 0, fk.Counts())
	list := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: repo})
	require.That(t, len(list.Worktrees) == 2 && list.Worktrees[1].Cwd == linked, list)
	list = callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: stale})
	require.That(t, len(list.Worktrees) == 0 && list.DefaultDir == "", list)
}

func TestDeleteSessionWorktreeWire(t *testing.T) {
	repo := worktreeRepo(t)
	e := queueEdgeFixture(t)
	linked := filepath.Join(e.root, "linked checkout")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "topic", linked)
	require.NoError(t, os.WriteFile(filepath.Join(linked, "untracked"), []byte("local"), 0o600))
	v := proto.SessionNewParams{RouteID: e.pi, ProjectCwd: repo, Cwd: linked}
	h := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v).Session
	e.submitCompleted(t, h.Session, e.pi, "warm", "worktree task")
	e.awaitPublished(t, h.Session)
	rows := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{ProjectCwd: repo}).Sessions
	require.That(t, len(rows) == 1 && rows[0].LogicalID == h.LogicalID, rows)
	row := rows[0]
	require.That(t, row.File != "", row)
	result := callResult[proto.SessionsDeleteResult](e.w, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: row.File, RemoveWorktree: linked})
	requireMemberDeleted(t, row.File)
	requireMemberDeleted(t, linked)
	require.That(t, result.WorktreeRemoved, result)
	gitRun(t, repo, "show-ref", "--verify", "refs/heads/topic")
}

func TestDeleteSessionWorktreeOptionsWire(t *testing.T) {
	for _, name := range []string{"logical", "opt-out", "alias", "wrong checkout", "copied marker", "recreated", "main", "locked", "missing file", "archived", "archived missing"} {
		t.Run(name, func(t *testing.T) {
			repo := worktreeRepo(t)
			linked := filepath.Join(filepath.Dir(repo), "linked")
			gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
			e := piEdgeFixture(t)
			v := proto.SessionNewParams{RouteID: e.pi, ProjectCwd: repo, Cwd: linked}
			if name == "main" {
				v.ProjectCwd, v.Cwd = linked, repo
			}
			h := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v).Session
			e.submitCompleted(t, h.Session, e.pi, "warm", "worktree task")
			row := singleDiscoveredRow(t, e.w)
			require.That(t, row.File != "" && row.Cwd == v.Cwd, row)
			del := proto.SessionsDeleteParams{LogicalID: row.LogicalID, RemoveWorktree: row.Cwd}
			switch name {
			case "opt-out":
				del.RemoveWorktree = ""
			case "alias":
				del.RemoveWorktree = linked + "/."
			case "wrong checkout", "copied marker":
				other := linked + "-other"
				gitRun(t, repo, "worktree", "add", "-q", "--detach", other)
				if name == "wrong checkout" {
					del.RemoveWorktree = other
				} else {
					marker, err := os.ReadFile(filepath.Join(other, ".git"))
					require.NoError(t, err)
					require.NoError(t, os.WriteFile(filepath.Join(linked, ".git"), marker, 0o600))
				}
			case "recreated":
				gitRun(t, repo, "worktree", "remove", linked)
				gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
			case "locked":
				gitRun(t, repo, "worktree", "lock", linked)
			case "missing file":
				del.File, del.LogicalID = row.File, ""
			case "archived", "archived missing":
				e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
				del.ArchivedID, del.LogicalID = row.LogicalID, ""
			}
			if name == "missing file" || name == "archived missing" {
				e.stop()
				restartEdge(t, &e)
				// Keep startup discovery from changing availability mid-delete.
				discoveryWait(t, e.w, func(l proto.SessionsListResult) bool {
					return discoveryStatus(l, row.Source).Complete
				})
				require.NoError(t, os.Remove(row.File))
			}
			result := callResult[map[string]bool](e.w, proto.MethodSessionsDelete, del)
			requireMemberDeleted(t, row.File)
			removed, ok := result["worktreeRemoved"]
			if name == "opt-out" {
				require.That(t, len(result) == 0, result)
			} else {
				require.That(t, ok && removed == (name == "logical" || name == "archived"), result)
			}
			if removed {
				requireMemberDeleted(t, linked)
				return
			}
			for _, dir := range []string{repo, linked, del.RemoveWorktree} {
				if dir != "" {
					_, err := os.Stat(filepath.Join(dir, "file"))
					require.NoError(t, err)
				}
			}
		})
	}
}

func TestDeleteAllWorktreeWire(t *testing.T) {
	for _, name := range []string{"deleted", "missing", "unknown"} {
		t.Run(name, func(t *testing.T) {
			repo := worktreeRepo(t)
			e := queueEdgeFixture(t)
			linked := filepath.Join(e.root, "linked")
			gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
			v := proto.SessionNewParams{RouteID: e.cx, ProjectCwd: repo, Cwd: linked}
			h := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v).Session
			e.submitCompleted(t, h.Session, e.cx, "warm", "worktree task")
			row := singleDiscoveredRow(t, e.w)
			require.That(t, row.DeleteAll != "" && row.Availability == "available", row)
			del := proto.SessionsDeleteParams{LogicalID: row.LogicalID, DeleteAll: row.DeleteAll, RemoveWorktree: linked}
			config := filepath.Join(e.cxHome, "fixture.json")
			if name == "unknown" {
				writeJSON(t, config, map[string]any{"dropDeleteReply": true})
				requireDeleteReason(t, e.w, del, "delete_unknown")
			} else {
				if name == "missing" {
					e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
					del.ArchivedID, del.LogicalID = row.LogicalID, ""
					// A live writer cannot prove idle once its thread is gone.
					e.stop()
					restartEdge(t, &e)
					require.NoError(t, os.Remove(filepath.Join(e.cxHome, "fixture-threads", row.NativeID+".json")))
					writeJSON(t, config, map[string]any{"readError": map[string]any{"code": -32600, "message": "thread not loaded: {id}"}})
				}
				result := callResult[proto.SessionsDeleteResult](e.w, proto.MethodSessionsDelete, del)
				require.That(t, result.WorktreeRemoved == (name == "deleted"), result)
			}
			if name == "deleted" {
				requireMemberDeleted(t, linked)
			} else {
				_, err := os.Stat(filepath.Join(linked, "file"))
				require.NoError(t, err)
			}
		})
	}
}

func TestWorktreeSessionForkWire(t *testing.T) {
	repo := worktreeRepo(t)
	e := queueEdgeFixture(t)
	linked := filepath.Join(e.root, "linked")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	v := proto.SessionNewParams{RouteID: e.pi, ProjectCwd: repo, Cwd: linked}
	h := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v).Session
	e.submitCompleted(t, h.Session, e.pi, "warm", "original task")
	fork := e.w.forked(h.Session, firstPiForkEntry(e.w, h.Session))
	page := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{ProjectCwd: repo})
	require.That(t, page.Total == 2 && len(page.Sessions) == 2, page)
	child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{File: fork.File}).Session
	require.That(t, child.ParentLogicalID == h.LogicalID && child.Cwd == linked && child.ProjectCwd == repo, child)
	snap := e.w.snapshot(child.Session)
	require.That(t, snap.Meta.ProjectCwd == repo, snap.Meta)
}

func TestWorktreeSessionHandoffWire(t *testing.T) {
	repo := worktreeRepo(t)
	e := queueEdgeFixture(t)
	// The destination fixture only accepts execution directories inside its sandbox.
	linked := filepath.Join(e.root, "linked")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	v := proto.SessionNewParams{RouteID: e.pi, ProjectCwd: repo, Cwd: linked}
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
		RouteID: e.cx, ProjectCwd: draft.ProjectCwd, Cwd: draft.Cwd,
	}).Session
	e.submitCompleted(t, dst.Session, e.cx, "next", draft.Text+"continue")
	reopened := coldEdge(t, e, dst.LogicalID)
	require.That(t, reopened.Cwd == linked && reopened.ProjectCwd == repo && reopened.LogicalID != h.LogicalID, reopened)
}

func TestWorktreeSessionRestartPersistenceWire(t *testing.T) {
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
	v := proto.SessionNewParams{RouteID: models.Routes[0].RouteID, ProjectCwd: alias + "/.", Cwd: linked + "/."}
	got := callResult[proto.SessionOpened](a, proto.MethodSessionNew, v).Session
	var live []proto.SessionInfo
	waitFor(t, 5*time.Second, "linked session", func() bool {
		live = liveList(b)
		return len(live) == 1
	})
	a.c.CloseNow()
	events := decodedWireEvents[proto.SessionsLive](t, b.events, proto.EventSessionsLive)
	require.That(t, len(events) > 0 && len(events[len(events)-1].Sessions) == 1 && events[len(events)-1].Sessions[0].ProjectCwd == alias, events)
	require.That(t, live[0].Cwd == linked && live[0].ProjectCwd == alias && live[0].LogicalID == got.LogicalID, live)
	gitRun(t, repo, "worktree", "remove", linked)
	require.NoError(t, os.Remove(alias))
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
