package runtime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestCanonicalAgentDirIsPureIdentity(t *testing.T) {
	if _, err := CanonicalAgentDir(""); err == nil {
		t.Fatal("empty agent accepted")
	}
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	if _, err := CanonicalAgentDir(missing); err == nil {
		t.Fatal("missing agent accepted")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("normalization created a directory")
	}
	expected, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	actual, err := CanonicalAgentDir(filepath.Join(root, "."))
	require.That(t, err == nil && actual == expected, actual, err)
	alias := filepath.Join(t.TempDir(), "alias")
	if err = os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	actual, err = CanonicalAgentDir(alias)
	require.That(t, err == nil && actual == expected, actual, err)
}
