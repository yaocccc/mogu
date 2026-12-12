package daemon_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// fs.git over the WebSocket: withLines adds the Dashboard line counts; the
// default stays the cheap status without them.
func TestGitWithLinesRoute(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	f := setup(t, 0)
	a := f.connect(t)
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n2\n"), 0o600))
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n3\n4\n"), 0o600))

	var plain proto.FSGitResult
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: repo}, &plain)
	if g := plain.Git; g == nil || g.Modified != 1 || g.LinesKnown || g.AddedLines != 0 || g.ChangedFiles != 0 {
		t.Fatalf("plain %+v", plain.Git)
	}
	var lines proto.FSGitResult
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: repo, WithLines: true}, &lines)
	if g := lines.Git; g == nil || g.Branch != "main" || !g.LinesKnown || g.AddedLines != 2 || g.DeletedLines != 1 || g.ChangedFiles != 1 {
		t.Fatalf("withLines %+v", lines.Git)
	}
	// Another directory is answered for itself.
	var none proto.FSGitResult
	a.call(proto.MethodFSGit, proto.FSGitParams{Cwd: t.TempDir(), WithLines: true}, &none)
	require.Thatf(t, none.Git == nil, "non-repository %+v", none.Git)
}
