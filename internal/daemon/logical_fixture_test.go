package daemon

import (
	"os"
	"testing"
)

// Go's TempDir follows the process umask; the index deliberately requires a
// private state root even on machines whose default umask permits group read.
func privateStateDir(t *testing.T) string {
	t.Helper()
	p := t.TempDir()
	if err := os.Chmod(p, 0700); err != nil {
		t.Fatal(err)
	}
	return p
}
