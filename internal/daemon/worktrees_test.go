package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreesLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	var records strings.Builder
	add := func(path string) {
		require.NoError(t, os.MkdirAll(filepath.Join(path, ".git"), 0o700))
		fmt.Fprintf(&records, "worktree %s\x00HEAD %040d\x00branch refs/heads/main\x00\x00", path, 0)
	}
	for i := range 256 {
		add(filepath.Join(root, fmt.Sprint(i)))
	}
	project := filepath.Join(root, "project")
	add(project)
	p, err := parseWorktrees(project, records.String())
	require.NoError(t, err)
	require.That(t, len(p.Worktrees) == 257 && p.Worktrees[0].Cwd == project, "project plus 256 siblings")
	add(filepath.Join(root, "overflow"))
	_, err = parseWorktrees(project, records.String())
	require.That(t, err != nil && wireErr(err).Code == proto.CodeBadRequest, "must not silently truncate")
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
