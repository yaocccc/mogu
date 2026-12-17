package daemon

import (
	"os"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// Go's TempDir follows the process umask; the index deliberately requires a
// private state root even on machines whose default umask permits group read.
func privateStateDir(t *testing.T) string {
	t.Helper()
	p := t.TempDir()
	require.NoError(t, os.Chmod(p, 0700))
	return p
}
