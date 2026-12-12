package statefile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	write := WriteOptions{Pattern: ".tmp-*", ExactMode: true, Sync: true}
	require.NoError(t, write.Write(path, []byte("42")))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.That(t, errors.Is(Encode(ctx, path, ".tmp-*", 0), context.Canceled), "published cancelled write")
	require.That(t, Encode(t.Context(), path, ".tmp-*", make(chan int)) != nil, "published invalid JSON")
	files, err := os.ReadDir(dir)
	require.That(t, err == nil && len(files) == 1, "temporary file left behind", err)
	var value int
	ownerOnly := func(mode os.FileMode) bool { return mode.Perm() == 0600 }
	require.NoError(t, ReadJSON(path, 2, ownerOnly, &value))
	require.That(t, value == 42, "previous data lost", value)
	require.That(t, ReadJSON(path, 1, nil, &value) != nil, "accepted oversized file")
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(path, link))
	require.That(t, ReadJSON(link, 2, nil, &value) != nil, "followed a symlink")
	require.NoError(t, write.Write(link, []byte("17")))
	require.NoError(t, ReadJSON(path, 2, ownerOnly, &value))
	require.That(t, value == 42, "replaced symlink target")
}
