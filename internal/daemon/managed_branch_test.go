//go:build linux

package daemon

import (
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// Changes after the preview (even ones that preserve both OIDs) must still
// veto the final ref transaction. Aborting must release both Git locks.
func TestManagedBranchRefTransaction(t *testing.T) {
	for _, name := range []string{"main alias", "other checkout", "copied", "new commit"} {
		t.Run(name, func(t *testing.T) {
			s, parent, _ := agentCheckout(t)
			ctx, repo := t.Context(), parent.CWD
			w, err := s.agentWorktree(repo)
			require.NoError(t, err)
			b := s.branchCandidate(ctx, w.Cwd)
			require.That(t, b != nil, "expected managed checkout")
			gitIn(t, repo, "worktree", "remove", w.Cwd)
			switch name {
			case "main alias":
				gitIn(t, repo, "symbolic-ref", b.Main, b.Ref)
			case "other checkout":
				gitIn(t, repo, "worktree", "add", filepath.Join(t.TempDir(), "other"), w.Branch)
			case "copied":
				gitIn(t, repo, "branch", "-m", w.Branch, "original")
				gitIn(t, repo, "branch", "-c", "original", w.Branch)
			case "new commit":
				gitIn(t, repo, "commit", "--allow-empty", "-qm", "later")
				gitIn(t, repo, "branch", "-f", w.Branch, "HEAD")
			}
			require.That(t, !s.removeBranch(ctx, repo, b), "stale consent removed a ref")
			gitIn(t, repo, "show-ref", "--verify", b.Ref, b.Main)
			gitIn(t, repo, "pack-refs", "--all")
		})
	}
}
