package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// gitLinesServer is a bare server for the Git flights: isolated HOME and
// agent directory, no plan usage, nothing listening.
func gitLinesServer(t *testing.T) *Server {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	agent := filepath.Join(root, "agent")
	require.NoError(t, os.MkdirAll(agent, 0o700))
	s, err := New(Config{Token: "t", BackendConfigs: FixturePiBackend(agent, ""), Cwd: root, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.Thatf(t, err == nil, "git %v: %v\n%s", args, err, out)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func newRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, "a.txt"), "1\n2\n3\n")
	writeFile(t, filepath.Join(repo, "b.txt"), "x\n")
	writeFile(t, filepath.Join(repo, "bin.dat"), "\x00\x01")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func queryGit(t *testing.T, s *Server, cwd string, lines bool) *view.GitStatus {
	t.Helper()
	ch := make(chan *view.GitStatus, 1)
	s.gitStatusFor(cwd, lines, func(g *view.GitStatus) { ch <- g })
	select {
	case g := <-ch:
		return g
	case <-time.After(10 * time.Second):
		t.Fatal("git query never answered")
		return nil
	}
}

// observeGit records every Git argv while the test runs.
func observeGit(t *testing.T) func() [][]string {
	var mu sync.Mutex
	var calls [][]string
	observe := func(args []string) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
	}
	gitQueryObserver.Store(&observe)
	t.Cleanup(func() { gitQueryObserver.Store(nil) })
	return func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		out := calls
		calls = nil
		return out
	}
}

func gitCommandCount(calls [][]string, command string) int {
	n := 0
	for _, c := range calls {
		if len(c) > 0 && c[0] == command {
			n++
		}
	}
	return n
}

func TestGitLinesStagedUnstagedUntracked(t *testing.T) {
	s := gitLinesServer(t)
	repo := newRepo(t)
	// Staged: +2 -1 in a.txt; then unstaged on top: +1 more line. Unstaged
	// in b.txt: -1 +1. A binary change and an untracked file add no lines.
	writeFile(t, filepath.Join(repo, "a.txt"), "1\n2b\n3\n4\n")
	gitIn(t, repo, "add", "a.txt")
	writeFile(t, filepath.Join(repo, "a.txt"), "1\n2b\n3\n4\n5\n")
	writeFile(t, filepath.Join(repo, "b.txt"), "y\n")
	writeFile(t, filepath.Join(repo, "bin.dat"), "\x00\x02\x03")
	writeFile(t, filepath.Join(repo, "new.txt"), "a\nb\nc\n")

	calls := observeGit(t)
	light := queryGit(t, s, repo, false)
	n := gitCommandCount(calls(), "diff")
	require.Thatf(t, n == 0, "plain status ran %d diffs", n)
	require.Thatf(t, light != nil && light.Branch == "main" && light.Staged == 1 && light.Modified == 3 && light.Untracked == 1, "light %+v", light)
	require.Thatf(t, !light.LinesKnown && light.ChangedFiles == 0 && light.AddedLines == 0 && !light.Truncated, "plain status carries Dashboard fields: %+v", light)

	g := queryGit(t, s, repo, true)
	n = gitCommandCount(calls(), "diff")
	require.Thatf(t, n == 2, "line counts ran %d diffs, want staged+unstaged", n)
	// a.txt: index vs HEAD +2 -1 (2b, 4 / 2); worktree vs index +1 (5).
	// b.txt: +1 -1. bin.dat binary. new.txt untracked: excluded.
	require.Thatf(t, g != nil && g.LinesKnown && g.AddedLines == 4 && g.DeletedLines == 2, "lines %+v", g)
	// a.txt counted once although both index and worktree changed.
	require.Thatf(t, g.ChangedFiles == 4 && g.Staged == 1 && g.Modified == 3 && g.Untracked == 1, "counts %+v", g)
}

func TestGitLinesUnknownOnConflict(t *testing.T) {
	s := gitLinesServer(t)
	repo := newRepo(t)
	gitIn(t, repo, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(repo, "a.txt"), "side\n")
	gitIn(t, repo, "commit", "-q", "-am", "side")
	gitIn(t, repo, "checkout", "-q", "main")
	writeFile(t, filepath.Join(repo, "a.txt"), "main\n")
	gitIn(t, repo, "commit", "-q", "-am", "main")
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "side")
	cmd.Dir = repo
	_ = cmd.Run() // conflicts by design
	calls := observeGit(t)
	g := queryGit(t, s, repo, true)
	require.Thatf(t, g != nil && g.Conflicts == 1 && !g.LinesKnown && g.AddedLines == 0 && g.DeletedLines == 0, "conflict %+v", g)
	n := gitCommandCount(calls(), "diff")
	require.Thatf(t, n == 0, "conflicted index ran %d diffs", n)

	// The status cap may fall before the unmerged record. Query from a
	// subdirectory to cover conflicts outside the selected project.
	sub := filepath.Join(repo, "sub")
	require.NoError(t, os.Mkdir(sub, 0700))
	partial := &view.GitStatus{Truncated: true}
	readGitLines(t.Context(), sub, partial)
	require.Thatf(t, !partial.LinesKnown, "counted conflict markers: %+v", partial)

	gitIn(t, repo, "add", "a.txt")
	readGitLines(t.Context(), sub, partial)
	require.Thatf(t, partial.LinesKnown && partial.AddedLines > 0, "missed complete diffs after resolution: %+v", partial)
}

func TestGitNumstatParsing(t *testing.T) {
	t.Parallel()
	var a, d int
	ok := addGitNumstat([]byte("3\t1\tx.go\x00-\t-\tbin\x002\t0\t\x00old\x00new\x00"), &a, &d)
	require.Thatf(t, ok && a == 5 && d == 1, "%v %d %d", ok, a, d)
	a, d = 0, 0
	for _, bad := range []string{"3\t1\tx.go", "x\t1\tf\x00", "1\t\x00", "1\t2\t\x00only\x00"} {
		require.Thatf(t, !addGitNumstat([]byte(bad), &a, &d), "accepted %q", bad)
	}
	// A capped status is marked so its counts read as lower bounds.
	data := "## main\x00 M a\x00?? b\x00 M partial"
	g := parseGitStatus([]byte(data), true)
	require.Thatf(t, g != nil && g.Truncated && g.ChangedFiles == 2, "%+v", g)
	// A rename's source can look like a status record; neither it nor an ignored file counts.
	g = parseGitStatus([]byte("## main...origin/main\x00R  new\x00?? old\x00!! ignored\x00"), false)
	require.Thatf(t, g != nil && g.Branch == "main" && g.Staged == 1 && g.Untracked == 0 && g.ChangedFiles == 1, "%+v", g)
}

func TestGitLinesFlightsAndCache(t *testing.T) {
	s := gitLinesServer(t)
	repo := newRepo(t)
	other := newRepo(t)
	writeFile(t, filepath.Join(repo, "a.txt"), "1\n2\n3\n4\n")
	writeFile(t, filepath.Join(other, "b.txt"), "x\ny\nz\n")
	calls := observeGit(t)

	// Many clients at once for one directory share one running query: a
	// single status and a single numstat (only unstaged changes here).
	const n = 16
	var wg sync.WaitGroup
	results := make([]*view.GitStatus, n)
	for i := range n {
		wg.Add(1)
		s.gitStatusFor(repo, true, func(g *view.GitStatus) { results[i] = g; wg.Done() })
	}
	wg.Wait()
	shared := calls()
	statuses := gitCommandCount(shared, "status")
	diffs := gitCommandCount(shared, "diff")
	require.Thatf(t, statuses == 1 && diffs == 1, "%d requests ran %d status and %d diff queries, want 1 each", n, statuses, diffs)
	for _, g := range results {
		require.Thatf(t, g != nil && g.LinesKnown && g.AddedLines == 1 && g.DeletedLines == 0, "%+v", g)
	}
	// Each caller gets its own copy.
	results[0].AddedLines = 99
	require.That(t, results[1].AddedLines != 99, "results share memory")

	// Within the TTL the result is served from the cache without Git.
	g := queryGit(t, s, repo, true)
	require.Thatf(t, g != nil && g.AddedLines == 1, "cached %+v", g)
	c := calls()
	require.Thatf(t, len(c) == 0, "cached request ran git: %v", c)
	// The plain status never uses the line cache.
	g = queryGit(t, s, repo, false)
	require.Thatf(t, g != nil && !g.LinesKnown, "plain %+v", g)
	c = calls()
	require.Thatf(t, len(c) != 0 && gitCommandCount(c, "diff") == 0, "plain status calls %v", c)
	// Another directory is never served this one's result.
	g = queryGit(t, s, other, true)
	require.Thatf(t, g != nil && g.AddedLines == 2 && g.DeletedLines == 0, "other %+v", g)
	calls()

	// After the TTL a fresh read sees new changes.
	old := gitLinesTTL
	gitLinesTTL = 0
	t.Cleanup(func() { gitLinesTTL = old })
	writeFile(t, filepath.Join(repo, "a.txt"), "1\n")
	g = queryGit(t, s, repo, true)
	require.Thatf(t, g != nil && g.AddedLines == 0 && g.DeletedLines == 2, "fresh %+v", g)
}

func TestGitLinesCacheBounded(t *testing.T) {
	s := gitLinesServer(t)
	oldMax := gitLinesCacheMax
	gitLinesCacheMax = 2
	t.Cleanup(func() { gitLinesCacheMax = oldMax })
	dirs := []string{t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()}
	for _, d := range dirs {
		queryGit(t, s, d, true) // not repositories: nil results are cached too
	}
	s.gitMu.Lock()
	defer s.gitMu.Unlock()
	cached := 0
	for k, f := range s.gitFlights {
		require.Thatf(t, strings.HasSuffix(k, "\x00lines"), "plain flight left behind: %q", k)
		if !f.at.IsZero() {
			cached++
		}
	}
	require.Thatf(t, cached <= 2, "%d cached entries, limit 2", cached)
}
