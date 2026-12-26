package daemon_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreesListWire(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	a := newWireDaemon(t).connect(t)
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q", "-b", "main")
	got := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: repo})
	require.Thatf(t, len(got.Worktrees) == 1 && got.Worktrees[0] == (proto.Worktree{Cwd: repo, Branch: "main"}), "unborn checkout: %+v", got)
	a.fails(proto.CodeBadRequest, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{Cwd: repo, Name: "no-commit"})
}

func worktreeFixture(t *testing.T) (*wire, string) {
	t.Helper()
	repo := worktreeRepo(t)
	state := filepath.Join(filepath.Dir(repo), "state")
	require.NoError(t, os.MkdirAll(state, 0o700))
	return newWireDaemon(t, func(c *daemon.Config) { c.StateDir = state }).connect(t), repo
}

func worktreeRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "my project")
	gitRun(t, root, "init", "-q", "-b", "main", repo)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file"), []byte("first"), 0o600))
	gitRun(t, repo, "add", "file")
	gitRun(t, repo, "commit", "-qm", "first")
	return repo
}

func TestWorktreesSelectionWire(t *testing.T) {
	t.Parallel()
	a, repo := worktreeFixture(t)
	root := filepath.Dir(repo)
	alias, linked := filepath.Join(root, "alias"), filepath.Join(root, "linked checkout")
	detached, stale := filepath.Join(root, "detached\ntree"), filepath.Join(root, "stale")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "topic/one", linked)
	gitRun(t, repo, "worktree", "add", "-q", "--detach", detached)
	gitRun(t, repo, "worktree", "add", "-q", "--detach", stale)
	require.NoError(t, os.Rename(stale, stale+"-moved"))
	require.NoError(t, os.Symlink(linked, alias))
	head := gitRun(t, repo, "rev-parse", "HEAD")
	list := func(cwd string) proto.WorktreesListResult {
		return callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: cwd})
	}
	for _, cwd := range []string{linked, alias} {
		got := list(cwd)
		want := proto.Worktree{Cwd: linked, Branch: "topic/one", Head: head}
		require.Thatf(t, got.DefaultDir == filepath.Join(root, "state", "worktrees") && len(got.Worktrees) == 3 && got.Worktrees[0] == want &&
			slices.Contains(got.Worktrees, proto.Worktree{Cwd: repo, Branch: "main", Head: head}) &&
			slices.Contains(got.Worktrees, proto.Worktree{Cwd: detached, Head: head}), "linked selection: %+v", got)
	}
	_, err := os.Lstat(filepath.Join(root, "state", "worktrees"))
	require.That(t, errors.Is(err, os.ErrNotExist), "list created default parent")
	sub, bare := filepath.Join(repo, "sub"), filepath.Join(root, "bare")
	require.NoError(t, os.Mkdir(sub, 0o700))
	gitRun(t, root, "init", "-q", "--bare", bare)
	for _, cwd := range []string{root, sub, bare, filepath.Join(repo, ".git"), filepath.Join(repo, ".git", "worktrees"), stale + "-moved"} {
		got := list(cwd)
		require.Thatf(t, got.Worktrees != nil && len(got.Worktrees) == 0 && got.DefaultDir == "", "%s: %+v", cwd, got)
		a.fails(proto.CodeBadRequest, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{Cwd: cwd, Name: "never"})
	}
	for _, cwd := range []string{"", "relative", filepath.Join(repo, "file")} {
		a.fails(proto.CodeBadRequest, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: cwd})
	}
	a.fails(proto.CodeNotFound, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: stale})
	a.fails(proto.CodeConflict, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{Cwd: repo, Name: "never", Path: stale})
}

func TestWorktreesReusedRegistrationWire(t *testing.T) {
	t.Parallel()
	a, repo := worktreeFixture(t)
	root := filepath.Dir(repo)
	linked, stale := filepath.Join(root, "linked"), filepath.Join(root, "stale")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	gitRun(t, repo, "worktree", "add", "-q", "--detach", stale)
	gitRun(t, repo, "worktree", "lock", stale)
	require.NoError(t, os.Rename(stale, stale+"-moved"))
	gitRun(t, root, "init", "-q", "-b", "independent", stale)
	for _, pair := range [][2]string{{repo, linked}, {linked, repo}} {
		got := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: pair[0]})
		require.Thatf(t, len(got.Worktrees) == 2 && got.Worktrees[0].Cwd == pair[0] && got.Worktrees[1].Cwd == pair[1], "reused registration: %+v", got)
	}
	require.NoError(t, os.Rename(stale, stale+"-independent"))
	a.fails(proto.CodeConflict, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{Cwd: linked, Name: "never", Path: stale})
}

func TestWorktreesLockedAliasWire(t *testing.T) {
	t.Parallel()
	a, repo := worktreeFixture(t)
	root := filepath.Dir(repo)
	stale, linked := filepath.Join(root, "stale"), filepath.Join(root, "linked")
	gitRun(t, repo, "worktree", "add", "-q", "-b", "topic", stale)
	gitRun(t, repo, "worktree", "lock", stale)
	require.NoError(t, os.Rename(stale, stale+"-moved"))
	require.NoError(t, os.Symlink(repo, stale))
	list := func(cwd string) []proto.Worktree {
		return callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: cwd}).Worktrees
	}
	main := proto.Worktree{Cwd: repo, Branch: "main", Head: gitRun(t, repo, "rev-parse", "HEAD")}
	got := list(repo)
	require.Thatf(t, len(got) == 1 && got[0] == main, "stale alias replaced main: %+v", got)

	gitRun(t, repo, "worktree", "add", "-q", "-b", "other", linked)
	require.NoError(t, os.Remove(stale))
	require.NoError(t, os.Symlink(linked, stale))
	other := proto.Worktree{Cwd: linked, Branch: "other", Head: main.Head}
	for _, cwd := range []string{repo, linked, stale} {
		got := list(cwd)
		require.Thatf(t, len(got) == 2 && slices.Contains(got, main) && slices.Contains(got, other), "stale alias via %s: %+v", cwd, got)
	}
	require.NoError(t, os.Remove(stale))
	a.fails(proto.CodeConflict, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{Cwd: repo, Name: "never", Path: stale})
}

func TestWorktreesCreateWire(t *testing.T) {
	t.Parallel()
	a, repo := worktreeFixture(t)
	root := filepath.Dir(repo)
	first := gitRun(t, repo, "rev-parse", "HEAD")
	file := filepath.Join(repo, "file")
	require.NoError(t, os.WriteFile(file, []byte("second"), 0o600))
	gitRun(t, repo, "commit", "-qam", "second")
	head := gitRun(t, repo, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(file, []byte("staged"), 0o600))
	gitRun(t, repo, "add", "file")
	require.NoError(t, os.WriteFile(file, []byte("dirty"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "untracked"), []byte("private"), 0o600))
	marker := filepath.Join(root, "hook-fired")
	hooks := filepath.Join(repo, ".git", "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o700))
	for _, hook := range []string{"post-checkout", "reference-transaction", "post-index-change"} {
		require.NoError(t, os.WriteFile(filepath.Join(hooks, hook), []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o700))
		// Newer Git can run configured hooks independently of core.hooksPath.
		gitRun(t, repo, "config", "hook.guard-"+hook+".event", hook)
		gitRun(t, repo, "config", "hook.guard-"+hook+".command", "touch '"+marker+"'")
	}
	create := func(v proto.WorktreeCreateParams) proto.Worktree {
		return callResult[proto.Worktree](a, proto.MethodWorktreesCreate, v)
	}
	one := create(proto.WorktreeCreateParams{Cwd: repo, Name: "topic"})
	require.Thatf(t, one == (proto.Worktree{Cwd: filepath.Join(root, "state", "worktrees", "topic"), Branch: "topic", Head: head}), "default: %+v", one)
	info, err := os.Lstat(filepath.Dir(one.Cwd))
	require.NoError(t, err)
	require.That(t, info.IsDir() && info.Mode().Perm() == 0o700, "default parent not private")
	a.fails(proto.CodeConflict, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{Cwd: repo, Name: "topic", Branch: "unused"})
	other := filepath.Join(root, "more", "custom path")
	two := create(proto.WorktreeCreateParams{Cwd: one.Cwd, Name: "other", Branch: "feature/new", Base: "HEAD~1", Path: other})
	require.Thatf(t, two == (proto.Worktree{Cwd: other, Branch: "feature/new", Head: first}), "advanced: %+v", two)
	got := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: repo})
	require.Thatf(t, len(got.Worktrees) == 3 && got.Worktrees[0] == (proto.Worktree{Cwd: repo, Branch: "main", Head: head}) &&
		slices.Contains(got.Worktrees, one) && slices.Contains(got.Worktrees, two), "created: %+v", got)
	for cwd, want := range map[string]string{repo: "dirty", one.Cwd: "second", two.Cwd: "first"} {
		b, err := os.ReadFile(filepath.Join(cwd, "file"))
		require.NoError(t, err)
		require.Thatf(t, string(b) == want, "%s: %q", cwd, b)
	}
	require.That(t, gitRun(t, repo, "show", ":file") == "staged", "index changed")
	b, err := os.ReadFile(filepath.Join(repo, "untracked"))
	require.NoError(t, err)
	require.That(t, string(b) == "private", "untracked file changed")
	for _, path := range []string{marker, filepath.Join(one.Cwd, "untracked"), filepath.Join(two.Cwd, "untracked")} {
		_, err := os.Lstat(path)
		require.Thatf(t, errors.Is(err, os.ErrNotExist), "unexpected checkout side effect: %s", path)
	}
}

func TestWorktreesNoStateWire(t *testing.T) {
	t.Parallel()
	repo := worktreeRepo(t)
	a := newWireDaemon(t, func(c *daemon.Config) { c.StateDir = "" }).connect(t)
	got := callResult[proto.WorktreesListResult](a, proto.MethodWorktreesList, proto.WorktreesListParams{Cwd: repo})
	require.That(t, len(got.Worktrees) == 1 && got.DefaultDir == "", "unexpected fallback directory")
	v := proto.WorktreeCreateParams{Cwd: repo, Name: "topic"}
	a.fails(proto.CodeBadRequest, proto.MethodWorktreesCreate, v)
	v.Path = filepath.Join(t.TempDir(), "custom")
	w := callResult[proto.Worktree](a, proto.MethodWorktreesCreate, v)
	require.That(t, w.Cwd == v.Path, "explicit path ignored")
}

func TestWorktreesRedirectedParentWire(t *testing.T) {
	t.Parallel()
	a, repo := worktreeFixture(t)
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(filepath.Dir(repo), "state", "worktrees")))
	a.fails(proto.CodeBackend, proto.MethodWorktreesCreate, proto.WorktreeCreateParams{Cwd: repo, Name: "topic"})
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	require.That(t, len(entries) == 0, "followed redirected parent")
}

func TestWorktreesNonblockingWire(t *testing.T) {
	a, repo := worktreeFixture(t)
	// Hold Git until this same connection receives the other replies, then
	// let the actual Git binary finish the checkout.
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	bin := t.TempDir()
	gate := filepath.Join(bin, "continue")
	shim := `#!/bin/sh
while [ ! -f "$MOGU_TEST_GATE" ]; do sleep 0.01; done
exec "$MOGU_TEST_GIT" "$@"
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(shim), 0o700))
	t.Setenv("MOGU_TEST_GATE", gate)
	t.Setenv("MOGU_TEST_GIT", git)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	v := proto.WorktreeCreateParams{Cwd: repo, Name: "topic"}
	id := a.send(proto.MethodWorktreesCreate, v)
	a.call(proto.MethodDaemonInfo, nil, nil)
	a.fails(proto.CodeBusy, proto.MethodWorktreesCreate, v)
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	var w proto.Worktree
	a.mustWait(id, &w)
	require.That(t, w.Branch == v.Name, "first checkout completed")
}

func TestWorktreesRejectedWire(t *testing.T) {
	t.Parallel()
	a, repo := worktreeFixture(t)
	root := filepath.Dir(repo)
	gitRun(t, repo, "branch", "taken")
	gitRun(t, repo, "branch", "feature/other")
	empty, dangling, alias := filepath.Join(root, "empty"), filepath.Join(root, "dangling"), filepath.Join(root, "alias")
	require.NoError(t, os.Mkdir(empty, 0o700))
	require.NoError(t, os.Symlink(filepath.Join(root, "missing"), dangling))
	require.NoError(t, os.Symlink(repo, alias))
	reject := func(code string, v proto.WorktreeCreateParams) {
		t.Helper()
		v.Cwd = repo
		e := a.wait(a.send(proto.MethodWorktreesCreate, v), nil)
		require.Thatf(t, e != nil && e.Code == code && !strings.Contains(e.Message, root) && !strings.Contains(e.Message, "private-value"), "%+v: %v", v, e)
	}
	for _, name := range []string{"", " ", ".", "..", ".git", "../bad", "/bad", `bad\path`, "a\x00b", "a\nb"} {
		reject(proto.CodeBadRequest, proto.WorktreeCreateParams{Name: name, Branch: "valid", Path: filepath.Join(root, "custom")})
	}
	for _, branch := range []string{"-B", "HEAD", "@{-1}", "bad..ref", "bad:ref", "ref with space"} {
		reject(proto.CodeBadRequest, proto.WorktreeCreateParams{Name: "topic", Branch: branch})
	}
	for _, base := range []string{"--help", "--output=bad", "private-value", "HEAD:file", "HEAD\x00"} {
		reject(proto.CodeBadRequest, proto.WorktreeCreateParams{Name: "topic", Base: base})
	}
	for _, path := range []string{"relative", repo + "/../bad", filepath.Join(repo, "new"), filepath.Join(alias, "nested", "new"), filepath.Join(repo, ".git", "new")} {
		reject(proto.CodeBadRequest, proto.WorktreeCreateParams{Name: "topic", Path: path})
	}
	for _, path := range []string{empty, dangling, filepath.Join(repo, "file")} {
		reject(proto.CodeConflict, proto.WorktreeCreateParams{Name: "topic", Path: path})
	}
	for _, branch := range []string{"taken", "main", "taken/child", "feature"} {
		reject(proto.CodeConflict, proto.WorktreeCreateParams{Name: "topic", Branch: branch})
	}
	gitRun(t, repo, "config", "filter.private-value.smudge", "false")
	reject(proto.CodeBackend, proto.WorktreeCreateParams{Name: "topic"})
	require.That(t, gitRun(t, repo, "branch", "--format=%(refname:short)") == "feature/other\nmain\ntaken", "branches changed")
	_, err := os.Lstat(filepath.Join(root, "state", "worktrees"))
	require.That(t, errors.Is(err, os.ErrNotExist), "default parent created")
}
