package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMissingIndexWithBackupRefused(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	s := testStore(t, root)
	s.Close()
	dir := filepath.Join(root, "sessions")
	index := filepath.Join(dir, "index.sqlite")
	if err := os.Rename(index, filepath.Join(dir, "backup-v6-123456789.sqlite")); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(root); err == nil {
		s.Close()
		t.Fatal("recreated empty index")
	} else if !strings.Contains(err.Error(), "backup") {
		t.Fatal(err)
	}
	if _, err := os.Stat(index); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
