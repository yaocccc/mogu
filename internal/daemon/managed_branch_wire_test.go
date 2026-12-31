//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestManagedBranchDeletion(t *testing.T) {
	for _, name := range []string{"merged", "unmerged", "old client", "stale", "shared", "switched", "recreated", "copied", "rebase", "reset", "alias", "upstream", "dependent", "short upstream", "worktree config", "locked", "keep checkout"} {
		t.Run(name, func(t *testing.T) {
			repo := worktreeRepo(t)
			e := queueEdgeFixture(t)
			w := callResult[proto.Worktree](e.w, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{
				Cwd: repo, Name: "linked", Branch: "topic/one", Path: filepath.Join(e.root, "linked checkout"),
			})
			h := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: e.pi, ProjectCwd: repo, Cwd: w.Cwd}).Session
			e.submitCompleted(t, h.Session, e.pi, "warm", "worktree task")
			e.awaitPublished(t, h.Session)
			switch name {
			case "merged", "unmerged":
				gitRun(t, w.Cwd, "commit", "-qm", "child change", "--allow-empty")
				if name == "merged" {
					gitRun(t, repo, "merge", "--ff-only", w.Branch)
				}
			case "shared":
				gitRun(t, repo, "worktree", "add", "-f", filepath.Join(e.root, "other"), w.Branch)
			case "switched":
				gitRun(t, w.Cwd, "switch", "-c", "other")
			case "recreated":
				gitRun(t, w.Cwd, "switch", "--detach")
				gitRun(t, repo, "branch", "-d", w.Branch)
				gitRun(t, w.Cwd, "switch", "-c", w.Branch)
			case "copied":
				gitRun(t, w.Cwd, "branch", "-m", "original")
				gitRun(t, w.Cwd, "branch", "-c", "original", w.Branch)
				gitRun(t, w.Cwd, "switch", w.Branch)
			case "rebase":
				other := filepath.Join(e.root, "other")
				gitRun(t, repo, "worktree", "add", "-f", other, w.Branch)
				gitRun(t, other, "switch", "--detach")
				// The detached registration no longer advertises the branch
				// while an interactive rebase is editing it.
				admin := gitRun(t, other, "rev-parse", "--git-dir")
				require.NoError(t, os.Mkdir(filepath.Join(admin, "rebase-merge"), 0700))
				require.NoError(t, os.WriteFile(filepath.Join(admin, "rebase-merge", "head-name"), []byte("refs/heads/"+w.Branch+"\n"), 0600))
			case "reset":
				gitRun(t, w.Cwd, "commit", "-qm", "only in reflog", "--allow-empty")
				gitRun(t, w.Cwd, "reset", "--hard", "main")
			case "short upstream":
				gitRun(t, repo, "config", "branch.main.remote", ".")
				gitRun(t, repo, "config", "branch.main.merge", w.Branch)
			case "worktree config":
				gitRun(t, repo, "config", "extensions.worktreeConfig", "true")
				gitRun(t, repo, "config", "--worktree", "branch.main.remote", ".")
				gitRun(t, repo, "config", "--worktree", "branch.main.merge", "refs/heads/"+w.Branch)
			case "alias":
				gitRun(t, repo, "symbolic-ref", "refs/heads/alias", "refs/heads/"+w.Branch)
			case "upstream":
				gitRun(t, w.Cwd, "branch", "--set-upstream-to=main")
			case "dependent":
				gitRun(t, repo, "branch", "--set-upstream-to="+w.Branch)
			}
			del := proto.SessionsDeleteParams{LogicalID: h.LogicalID}
			preview := callResult[proto.SessionsDeletePreviewResult](e.w, proto.MethodSessionsDeletePreview, del)
			eligible := name == "merged" || name == "old client" || name == "stale" || name == "locked" || name == "keep checkout"
			require.That(t, preview.WorktreeBranch == eligible && (preview.DeleteBranches != "") == eligible, name, preview.WorktreeBranch)
			if name != "old client" {
				del.DeleteBranches = preview.DeleteBranches
			}
			if name != "keep checkout" {
				del.RemoveWorktree = w.Cwd
			}
			switch name {
			case "stale":
				gitRun(t, w.Cwd, "commit", "-qm", "late", "--allow-empty")
				gitRun(t, repo, "merge", "--ff-only", w.Branch)
			case "locked":
				gitRun(t, repo, "worktree", "lock", w.Cwd)
			}
			result := callResult[proto.SessionsDeleteResult](e.w, proto.MethodSessionsDelete, del)
			require.That(t, result.WorktreeRemoved == (name != "locked" && name != "keep checkout"), result)
			if name == "merged" {
				require.That(t, result.BranchesRemoved == 1 && gitRun(t, repo, "branch", "--list", w.Branch) == "", result)
			} else {
				require.That(t, result.BranchesRemoved == 0, result)
				gitRun(t, repo, "show-ref", "--verify", "refs/heads/"+w.Branch)
			}
			gitRun(t, repo, "show-ref", "--verify", "refs/heads/main")
		})
	}
}
