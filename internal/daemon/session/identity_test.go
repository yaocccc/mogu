package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestCaptureMutationIdentityUsesOwnerSelectedFormat(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "history.session")
	require.NoError(t, os.WriteFile(path, []byte("native history"), 0600))
	info, err := os.Lstat(path)
	require.NoError(t, err)
	selected, err := CaptureMutationIdentity(path)
	require.NoError(t, err)
	if !selected.CapturedFor(path) || !selected.Matches(info) {
		t.Fatal("selection did not bind the owner's path and file")
	}
}
