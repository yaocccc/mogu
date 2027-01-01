package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestWorktreesLimit(t *testing.T) {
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
	require.That(t, len(p.entries) == 257 && p.entries[0].Cwd == project, "project plus 256 siblings")
	add(filepath.Join(root, "overflow"))
	runner := Runner{Git: func(_ context.Context, cwd string, args ...string) (string, error) {
		if cwd == project && args[0] == "rev-parse" {
			return "true\n\n" + filepath.Join(project, ".git") + "\n", nil
		}
		if cwd == project && args[0] == "worktree" && args[1] == "list" {
			return records.String(), nil
		}
		t.Fatalf("probed a candidate before enforcing the limit: %s %v", cwd, args)
		return "", nil
	}}
	entries, err := runner.List(t.Context(), project)
	e, ok := errors.AsType[*Error](err)
	require.That(t, ok && e.Kind == Invalid, "must not silently truncate")
	require.That(t, len(entries) == 0, "returned unverified candidates on error", len(entries))
}
