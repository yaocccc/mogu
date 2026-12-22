package daemon_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gitRun(t, dir, args...)
}

func gitRepo(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o700))
	gitRun(t, dir, "init", "-q", "-b", "main")
	for name, body := range files {
		p := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func worktreeDaemon(t *testing.T) (*wire, fixture, string) {
	t.Helper()
	state := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(state, 0o700))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = state })
	return f.connect(t), f, state
}

func addWorktree(t *testing.T, w *wire, v proto.FSGitWorktreeAddParams) proto.FSGitWorktreeAddResult {
	t.Helper()
	return callResult[proto.FSGitWorktreeAddResult](w, proto.MethodFSGitWorktreeAdd, v)
}

func addWorktreeFails(t *testing.T, w *wire, v proto.FSGitWorktreeAddParams, reason string) *proto.Error {
	t.Helper()
	e := w.wait(w.send(proto.MethodFSGitWorktreeAdd, v), nil)
	require.Thatf(t, e != nil && e.Reason == reason, "%+v -> %v, want %s", v, e, reason)
	return e
}

func hasBranch(dir, branch string) bool {
	return exec.Command("git", "-C", dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func TestGitWorktreesRPCsAndConfig(t *testing.T) {
	needGit(t)
	state := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(state, 0o700))
	writeJSON(t, filepath.Join(state, proto.DaemonConfigFile), map[string]any{"worktreeRoot": "~/custom-wt"})
	cfg, err := daemon.LoadConfig(state)
	require.NoError(t, err)
	require.That(t, cfg.WorktreeRoot == "~/custom-wt", cfg)
	for _, bad := range []string{"relative/path", "~", "/", "~/../escape", "/tmp/a/../b", " /abs"} {
		writeJSON(t, filepath.Join(state, proto.DaemonConfigFile), map[string]any{"worktreeRoot": bad})
		_, err := daemon.LoadConfig(state)
		require.Thatf(t, err != nil, "accepted invalid worktreeRoot %q", bad)
	}
	require.NoError(t, os.Remove(filepath.Join(state, proto.DaemonConfigFile)))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = state })
	w := f.connect(t)

	// Outside Git and in an unborn repository.
	res := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: t.TempDir()})
	require.That(t, !res.IsGit && len(res.Worktrees) == 0, res)
	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: t.TempDir()}, "not_git_repo")
	empty := t.TempDir()
	gitRun(t, empty, "init", "-q", "-b", "main")
	emptyRes := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: empty})
	require.That(t, emptyRes.IsGit && !emptyRes.CanCreate && emptyRes.CannotReason == "unborn_head", emptyRes)
	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: empty}, "unborn_head")

	repo := gitRepo(t, filepath.Join(t.TempDir(), "repo"), map[string]string{"README.md": "hello\n", "apps/web/index.ts": "export {}\n"})
	gitRun(t, repo, "branch", "existing-free")
	listed := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: repo})
	require.That(t, listed.IsGit && listed.CanCreate && listed.DefaultBase == "refs/heads/main", listed)
	require.That(t, len(listed.Worktrees) == 1 && listed.Worktrees[0].Current && listed.Worktrees[0].Cwd == repo && listed.Worktrees[0].Branch == "main", listed)
	require.That(t, listed.Refs[0].Ref == "refs/heads/main" && listed.Refs[0].Current && listed.Refs[0].CheckedOutAt == repo, listed.Refs)

	// A new branch lands under <state>/worktrees; Cwd is the worktree root.
	created := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/new-chat", Base: "refs/heads/main"})
	require.That(t, created.Worktree.Branch == "feat/new-chat" && created.Worktree.Head != "" && created.Cwd == created.Worktree.Path, created)
	require.That(t, strings.HasPrefix(created.Worktree.Path, filepath.Join(state, "worktrees")+string(filepath.Separator)), created.Worktree.Path)
	_, err = os.Stat(filepath.Join(created.Cwd, "README.md"))
	require.NoError(t, err)

	auto := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo})
	require.That(t, strings.HasPrefix(auto.Worktree.Branch, "mogu/"), auto)

	// An unattached existing branch is checked out rather than recreated.
	free := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "existing-free", Base: "refs/heads/does-not-matter"})
	require.That(t, free.Worktree.Branch == "existing-free", free)
	require.That(t, gitRun(t, free.Cwd, "branch", "--show-current") == "existing-free")

	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "main"}, "branch_checked_out")
	for _, bad := range []string{"--option", "bad..branch", "bad\nname"} {
		addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: bad}, "invalid_branch")
	}
	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/ok", Base: "refs/heads/does-not-exist"}, "invalid_base_ref")

	// A subdirectory project uses the same subdirectory inside the worktree.
	sub := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: filepath.Join(repo, "apps", "web"), Branch: "feat/web-sub"})
	require.That(t, sub.Cwd == filepath.Join(sub.Worktree.Path, "apps", "web"), sub)

	// Concurrent automatic names never collide.
	var wg sync.WaitGroup
	results := make([]proto.FSGitWorktreeAddResult, 3)
	for i := range results {
		wg.Go(func() { results[i] = addWorktree(t, f.connect(t), proto.FSGitWorktreeAddParams{Cwd: repo}) })
	}
	wg.Wait()
	paths := []string{results[0].Worktree.Path, results[1].Worktree.Path, results[2].Worktree.Path}
	slices.Sort(paths)
	require.That(t, len(slices.Compact(paths)) == 3, paths)

	// A worktree whose directory vanished is listed as unavailable.
	require.NoError(t, os.RemoveAll(auto.Worktree.Path))
	after := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: repo})
	i := slices.IndexFunc(after.Worktrees, func(wt proto.GitWorktree) bool { return wt.Path == auto.Worktree.Path })
	require.That(t, i >= 0 && after.Worktrees[i].Unavailable == "missing" && after.Worktrees[i].Cwd == "", after.Worktrees)
}

func TestGitWorktreesCollidingTagName(t *testing.T) {
	needGit(t)
	w, _, _ := worktreeDaemon(t)
	repo := gitRepo(t, t.TempDir(), map[string]string{"file.txt": "v1\n"})
	c1 := gitRun(t, repo, "rev-parse", "--short=8", "HEAD")
	gitRun(t, repo, "tag", "release")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file.txt"), []byte("v2\n"), 0o600))
	gitRun(t, repo, "commit", "-qam", "v2")
	c2 := gitRun(t, repo, "rev-parse", "--short=8", "HEAD")
	gitRun(t, repo, "branch", "release")

	listed := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: repo})
	i := slices.IndexFunc(listed.Refs, func(r proto.GitRef) bool { return r.Ref == "refs/heads/release" })
	require.That(t, i >= 0 && listed.Refs[i].Name == "release" && listed.Refs[i].Kind == "local", listed.Refs)

	// A short base prefers the branch over the colliding tag.
	fromRel := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/from-release", Base: "release"})
	require.That(t, fromRel.Worktree.Head == c2, fromRel, c1, c2)
	checked := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "release"})
	require.That(t, checked.Worktree.Head == c2 && gitRun(t, checked.Cwd, "branch", "--show-current") == "release", checked)
	fromWT := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: checked.Cwd})
	require.That(t, fromWT.DefaultBase == "refs/heads/release" && fromWT.Refs[0].Current && fromWT.Refs[0].Name == "release", fromWT)

	// Full refs distinguish a local branch from a same-named remote ref.
	gitRun(t, repo, "branch", "origin/main", "refs/heads/main")
	gitRun(t, repo, "update-ref", "refs/remotes/origin/main", gitRun(t, repo, "rev-parse", "refs/tags/release"))
	remote := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/from-remote", Base: "refs/remotes/origin/main"})
	local := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/from-local", Base: "refs/heads/origin/main"})
	require.That(t, remote.Worktree.Head == c1 && local.Worktree.Head == c2, remote, local)
}

func TestGitWorktreesKeepsCurrentLocalBranchBeyondRefLimit(t *testing.T) {
	needGit(t)
	w, _, _ := worktreeDaemon(t)
	repo := filepath.Join(t.TempDir(), "many-refs")
	require.NoError(t, os.MkdirAll(repo, 0o700))
	gitRun(t, repo, "init", "-q", "-b", "origin/main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file.txt"), []byte("old\n"), 0o600))
	gitRun(t, repo, "add", ".")
	cmd := exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "old")
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE=2020-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2020-01-01T00:00:00Z")
	out, err := cmd.CombinedOutput()
	require.Thatf(t, err == nil, "%v: %s", err, out)
	old := gitRun(t, repo, "rev-parse", "HEAD")
	gitRun(t, repo, "checkout", "-q", "-b", "newer")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file.txt"), []byte("new\n"), 0o600))
	gitRun(t, repo, "commit", "-qam", "newer")
	newer := gitRun(t, repo, "rev-parse", "HEAD")
	gitRun(t, repo, "update-ref", "refs/remotes/origin/main", newer)
	for i := range 205 {
		gitRun(t, repo, "update-ref", fmt.Sprintf("refs/heads/b-%03d", i), newer)
	}
	gitRun(t, repo, "checkout", "-q", "refs/heads/origin/main")
	gitRun(t, repo, "symbolic-ref", "HEAD", "refs/heads/origin/main")

	listed := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: repo})
	require.That(t, listed.DefaultBase == "refs/heads/origin/main" && len(listed.Refs) <= 200, listed.DefaultBase, len(listed.Refs))
	require.That(t, listed.Refs[0].Ref == "refs/heads/origin/main" && listed.Refs[0].Current, listed.Refs[0])
	added := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/from-old", Base: listed.DefaultBase})
	require.That(t, gitRun(t, added.Cwd, "rev-parse", "HEAD") == old, old, newer)
}

func TestGitWorktreeMissingSubdir(t *testing.T) {
	needGit(t)
	w, _, _ := worktreeDaemon(t)
	repo := gitRepo(t, t.TempDir(), map[string]string{"README.md": "root\n"})
	gitRun(t, repo, "branch", "old-no-web")
	gitRun(t, repo, "branch", "old-checked-out")
	webDir := filepath.Join(repo, "apps", "web")
	require.NoError(t, os.MkdirAll(webDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.ts"), []byte("export {}\n"), 0o600))
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "add apps/web")
	oldWT := filepath.Join(t.TempDir(), "old-wt")
	gitRun(t, repo, "worktree", "add", oldWT, "old-checked-out")

	listed := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: webDir})
	i := slices.IndexFunc(listed.Worktrees, func(wt proto.GitWorktree) bool { return wt.Branch == "old-checked-out" })
	require.That(t, i >= 0 && listed.Worktrees[i].Unavailable == "no_subdir" && listed.Worktrees[i].Cwd == "", listed.Worktrees)
	require.That(t, slices.ContainsFunc(listed.Worktrees, func(wt proto.GitWorktree) bool { return wt.Current && wt.Cwd == webDir }), listed.Worktrees)

	// Refused before anything is created, both for a new and an existing branch.
	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: webDir, Branch: "feat/from-old", Base: "refs/heads/old-no-web"}, "missing_subdir")
	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: webDir, Branch: "old-no-web"}, "missing_subdir")
	require.That(t, !hasBranch(repo, "feat/from-old"))
	after := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: webDir})
	require.That(t, len(after.Worktrees) == 2, after.Worktrees)
}

func TestGitWorktreeSparseCheckoutRollsBack(t *testing.T) {
	needGit(t)
	w, _, _ := worktreeDaemon(t)
	repo := gitRepo(t, filepath.Join(t.TempDir(), "sparse"), map[string]string{"apps/web/index.ts": "export {}\n", "apps/api/main.go": "package main\n"})
	webDir := filepath.Join(repo, "apps", "web")
	keepWeb := func() {
		// An untracked file keeps the excluded directory in the main worktree.
		require.NoError(t, os.MkdirAll(webDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(webDir, "untracked.tmp"), []byte("local\n"), 0o600))
	}
	gitRun(t, repo, "sparse-checkout", "init", "--cone")
	gitRun(t, repo, "sparse-checkout", "set", "apps/api")
	keepWeb()
	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: webDir, Branch: "feat/sparse-cone"}, "missing_subdir")
	require.That(t, !hasBranch(repo, "feat/sparse-cone"), "a rolled-back branch remained")
	listed := callResult[proto.FSGitWorktreesResult](w, proto.MethodFSGitWorktrees, proto.FSGitWorktreesParams{Cwd: webDir})
	require.That(t, len(listed.Worktrees) == 1, listed.Worktrees)

	// An existing branch is never deleted by the rollback.
	gitRun(t, repo, "branch", "pre-existing")
	addWorktreeFails(t, w, proto.FSGitWorktreeAddParams{Cwd: webDir, Branch: "pre-existing"}, "missing_subdir")
	require.That(t, hasBranch(repo, "pre-existing"), "rollback deleted an existing branch")

	gitRun(t, repo, "sparse-checkout", "init", "--no-cone")
	sparseFile := filepath.Join(repo, ".git", "info", "sparse-checkout")
	require.NoError(t, os.WriteFile(sparseFile, []byte("/apps/web/index.ts\n"), 0o600))
	gitRun(t, repo, "read-tree", "-mu", "HEAD")
	ok := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: webDir, Branch: "feat/sparse-ok"})
	require.That(t, ok.Cwd == filepath.Join(ok.Worktree.Path, "apps", "web"), ok)
}

func TestSessionProjectBinding(t *testing.T) {
	needGit(t)
	root := t.TempDir()
	repo := gitRepo(t, filepath.Join(root, "mogu"), map[string]string{"f.txt": "hi\n"})
	ext := filepath.Join(root, "external-wt")
	gitRun(t, repo, "worktree", "add", "-b", "ext", ext, "main")
	fake := drivertest.New(drivertest.Config{Kind: "custom", Namespace: "wt-test", Models: []driver.Model{{Provider: "p", ID: "m"}}})
	cfg := routeWireConfig(t, repo, driver.Instance{ID: "fake", Kind: "custom", Driver: fake, Health: driver.Ready})
	cfg.StateDir = filepath.Join(root, "state")
	f := fixture{root: repo}.serve(t, cfg)
	w := f.connect(t)

	live := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/live"})
	gone := addWorktree(t, w, proto.FSGitWorktreeAddParams{Cwd: repo, Branch: "feat/gone"})
	route := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: repo}).Routes[0].RouteID
	create := func(id, cwd, project string) proto.SessionInfo {
		t.Helper()
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: id, Cwd: cwd, RouteID: route, Project: project}).Session
		require.That(t, opened.ProjectCwd == project, opened)
		v := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: opened.Session}).Meta.SelectionVersion
		callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{Session: opened.Session, OperationID: id + "-send", RouteID: route, ExpectedSelectionVersion: &v, Intent: "next", Text: id})
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if l := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{LogicalIDs: []string{opened.LogicalID}}); len(l.Sessions) == 1 {
				return opened
			}
		}
		t.Fatalf("session %s not indexed", id)
		return opened
	}
	sMain := create("c-main", repo, repo)
	sExt := create("c-ext", ext, repo)
	sLive := create("c-live", live.Cwd, repo)
	sGone := create("c-gone", gone.Cwd, repo)
	sLoose := create("c-loose", ext, "") // not created for the project

	// Live sessions carry their project and worktree label.
	lives := callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil).Sessions
	i := slices.IndexFunc(lives, func(s proto.SessionInfo) bool { return s.Session == sLive.Session })
	require.That(t, i >= 0 && lives[i].ProjectCwd == repo && lives[i].Worktree != nil && lives[i].Worktree.Label == "feat-live", lives)

	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: sGone.Session, Force: true}, nil)
	gitRun(t, repo, "worktree", "remove", gone.Worktree.Path)

	// The project lists its bound sessions wherever they run, never unbound ones elsewhere.
	l := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Cwd: repo})
	got := map[string]proto.SessionSummary{}
	for _, s := range l.Sessions {
		got[s.LogicalID] = s
	}
	require.That(t, l.Total == 4 && len(got) == 4, l)
	require.That(t, got[sMain.LogicalID].Worktree == nil && got[sMain.LogicalID].ProjectCwd == repo, got[sMain.LogicalID])
	require.That(t, got[sExt.LogicalID].Worktree != nil && got[sExt.LogicalID].Worktree.Label == "external-wt" && !got[sExt.LogicalID].Worktree.Removed, got[sExt.LogicalID])
	require.That(t, got[sLive.LogicalID].Worktree != nil && got[sLive.LogicalID].Worktree.Label == "feat-live", got[sLive.LogicalID])
	require.That(t, got[sGone.LogicalID].Worktree != nil && got[sGone.LogicalID].Worktree.Label == "feat-gone" && got[sGone.LogicalID].Worktree.Removed, got[sGone.LogicalID])
	_, loose := got[sLoose.LogicalID]
	require.That(t, !loose, "an unbound session in a worktree joined the project")

	// The worktree directory itself still lists sessions running in it.
	byCwd := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Cwd: ext})
	require.That(t, byCwd.Total == 2, byCwd)
	// Recent directories report the project, not its worktrees.
	dirs := callResult[proto.DirsResult](w, proto.MethodSessionsDirs, proto.DirsParams{})
	require.That(t, !slices.Contains(dirs.Dirs, live.Cwd) && slices.Contains(dirs.Dirs, repo), dirs)

	// Archiving a worktree session never deletes the worktree.
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: sLive.Session, Force: true}, nil)
	w.call(proto.MethodSessionsHide, proto.SessionsDeleteParams{LogicalID: sLive.LogicalID}, nil)
	_, err := os.Stat(live.Worktree.Path)
	require.NoError(t, err)
}

func TestSessionNewProjectWorktreeValidation(t *testing.T) {
	needGit(t)
	root := t.TempDir()
	repo := gitRepo(t, filepath.Join(root, "project"), map[string]string{"apps/web/index.ts": "export {}\n"})
	wt := filepath.Join(root, "topic-wt")
	gitRun(t, repo, "worktree", "add", "-b", "topic", wt, "HEAD")
	fake := drivertest.New(drivertest.Config{Kind: "custom", Namespace: "wt-validate", Models: []driver.Model{{Provider: "p", ID: "m"}}})
	cfg := routeWireConfig(t, repo, driver.Instance{ID: "fake", Kind: "custom", Driver: fake, Health: driver.Ready})
	cfg.StateDir = filepath.Join(root, "state")
	f := fixture{root: repo}.serve(t, cfg)
	w := f.connect(t)
	route := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: repo}).Routes[0].RouteID
	refused := func(id, cwd, project string) {
		t.Helper()
		e := w.wait(w.send(proto.MethodSessionNew, proto.SessionNewParams{CreationID: id, RouteID: route, Cwd: cwd, Project: project}), nil)
		require.That(t, e != nil && e.Code == proto.CodeConflict && e.Reason == "worktree_mismatch", id, e)
	}

	valid := proto.SessionNewParams{CreationID: "valid", RouteID: route, Cwd: wt, Project: repo}
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, valid).Session
	// A subdirectory project needs the same subdirectory in the worktree.
	refused("bad-subdir", wt, filepath.Join(repo, "apps", "web"))
	// A path reused by an unrelated repository is refused before any writer starts.
	gitRun(t, repo, "worktree", "remove", "--force", wt)
	gitRepo(t, wt, map[string]string{"other.txt": "unrelated\n"})
	before := len(callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil).Sessions)
	refused("replaced", wt, repo)
	require.That(t, len(callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil).Sessions) == before)
	// The original creation receipt still replays first.
	replayed := callResult[proto.SessionOpened](w, proto.MethodSessionNew, valid).Session
	require.That(t, replayed.LogicalID == opened.LogicalID, replayed, opened)
	require.NoError(t, os.RemoveAll(wt))
	refused("deleted", wt, repo)
}
