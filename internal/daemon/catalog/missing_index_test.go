package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMissingIndexWithBackupRefused(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	s := testStore(t, root)
	s.Close()
	dir := filepath.Join(root, "sessions")
	index := filepath.Join(dir, "index.sqlite")
	require.NoError(t, os.Rename(index, filepath.Join(dir, "backup-v6-123456789.sqlite")))
	if s, err := Open(root, testFormat.IndexFormat); err == nil {
		s.Close()
		t.Fatal("recreated empty index")
	} else if !strings.Contains(err.Error(), "backup") {
		t.Fatal(err)
	}
	if _, err := os.Stat(index); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
