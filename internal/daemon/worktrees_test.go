package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/worktree"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreeResetRejectsConcurrentCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := newRepo(t)
	tip := func(ref string) string {
		t.Helper()
		out, err := worktreeGit(t.Context(), repo, "rev-parse", ref)
		require.NoError(t, err)
		return strings.TrimSpace(out)
	}
	old := tip("HEAD")
	gitIn(t, repo, "branch", "topic")
	gitIn(t, repo, "commit", "--allow-empty", "-qm", "new base")
	runner := worktreeRunner()
	adds, updates := 0, 0
	var concurrent string
	runner.Git = func(ctx context.Context, cwd string, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "worktree" && args[1] == "add" {
			// A commit lands after checkBranch but before the final ref update.
			adds++
			gitIn(t, repo, "commit", "--allow-empty", "-qm", "concurrent")
			gitIn(t, repo, "branch", "-f", "topic")
			concurrent = tip("topic")
		}
		if args[0] == "update-ref" {
			updates++
			require.That(t, args[len(args)-1] == old, "wrong expected tip", args)
		}
		return worktreeGit(ctx, cwd, args...)
	}
	path := filepath.Join(t.TempDir(), "checkout")
	_, err := runner.Create(t.Context(), "", worktree.CreateParams{
		Cwd: repo, Name: "topic", Path: path, OverwriteBranchHead: old,
	})
	require.That(t, adds == 1 && updates == 1, "expected one checkout and one compare-and-swap", adds, updates)
	require.That(t, errors.Is(worktreeError(err), errWorktreeAddFailed), "stale reset succeeded", err)
	ref, err := worktreeGit(t.Context(), path, "symbolic-ref", "HEAD")
	require.NoError(t, err)
	require.That(t, ref == "refs/heads/topic\n", "branch not claimed")
	head := tip("topic")
	require.That(t, head != old && head == concurrent, "concurrent commit was overwritten", head, concurrent)
}

func TestWorktreeAddOutcomeUnknown(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo, path := newRepo(t), filepath.Join(t.TempDir(), "checkout")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runner := worktreeRunner()
	adds := 0
	runner.Git = func(ctx context.Context, cwd string, args ...string) (string, error) {
		out, err := worktreeGit(ctx, cwd, args...)
		if len(args) >= 2 && args[0] == "worktree" && args[1] == "add" {
			adds++
			require.NoError(t, err)
			cancel() // Git has already claimed the branch and the path.
			return "", ctx.Err()
		}
		return out, err
	}
	_, err := runner.Create(ctx, "", worktree.CreateParams{Cwd: repo, Name: "topic", Path: path})
	err = worktreeError(err)
	require.That(t, adds == 1 && errors.Is(err, errWorktreeUnknown) && wireErr(err).Code == proto.CodeUnknown, err)
	hint := agentToolError("create_subagent", nil, err).Error()
	require.That(t, strings.HasPrefix(hint, "worktree_unknown;") && strings.Contains(hint, "do not resend"), hint)
	_, err = os.Lstat(filepath.Join(path, ".git"))
	require.NoError(t, err)
}

func TestWorktreesIgnoreInheritedGitEnvironment(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := newRepo(t)
	outside := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(outside, "missing"))
	t.Setenv("GIT_WORK_TREE", outside)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(outside, "index"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "filter.test.smudge")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	w, err := createWorktree(t.Context(), "", proto.WorktreeCreateParams{Cwd: repo, Name: "topic", Path: filepath.Join(t.TempDir(), "checkout")})
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(w.Cwd, "b.txt"))
	require.NoError(t, err)
	require.That(t, string(data) == "x\n", "wrong checkout")
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	require.That(t, len(entries) == 0, "Git overrides affected another directory")
}
