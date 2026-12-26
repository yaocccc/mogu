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
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	f := newWireDaemon(t)
	a := f.connect(t)
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n2\n"), 0o600))
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n3\n4\n"), 0o600))

	g := callResult[proto.FSGitResult](a, proto.MethodFSGit, proto.FSGitParams{Cwd: repo}).Git
	require.Thatf(t, g != nil && g.Modified == 1 && !g.LinesKnown && g.AddedLines == 0 && g.ChangedFiles == 0, "plain %+v", g)
	g = callResult[proto.FSGitResult](a, proto.MethodFSGit, proto.FSGitParams{Cwd: repo, WithLines: true}).Git
	require.Thatf(t, g != nil && g.Branch == "main" && g.LinesKnown && g.AddedLines == 2 && g.DeletedLines == 1 && g.ChangedFiles == 1, "withLines %+v", g)
	// Another directory is answered for itself.
	none := callResult[proto.FSGitResult](a, proto.MethodFSGit, proto.FSGitParams{Cwd: t.TempDir(), WithLines: true})
	require.Thatf(t, none.Git == nil, "non-repository %+v", none.Git)
}
