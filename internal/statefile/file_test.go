package statefile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestWriteJSONLimitIncludesLineEnding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	w := WriteOptions{Pattern: ".tmp-*"}
	require.NoError(t, w.WriteJSON(path, 3, 42))
	require.That(t, errors.Is(w.WriteJSON(path, 3, 123), ErrTooLarge), "accepted one extra byte")
	data, err := os.ReadFile(path)
	require.That(t, err == nil && string(data) == "42\n", "lost prior data", err)
}

func TestSyncOpensParentBeforeReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	require.NoError(t, os.WriteFile(path, []byte("previous"), 0600))
	require.NoError(t, os.Chmod(dir, 0300))
	defer os.Chmod(dir, 0700)
	// Directory search and write permissions alone permit rename. If we
	// cannot open the parent for syncing, fail before publishing anything.
	f, openErr := os.Open(dir)
	if openErr == nil {
		require.NoError(t, f.Close())
	}
	err := (WriteOptions{Pattern: ".tmp-*", Sync: true}).Write(path, []byte("updated"))
	want := "updated"
	if errors.Is(openErr, os.ErrPermission) {
		require.That(t, errors.Is(err, os.ErrPermission), "unreadable parent was not checked", err)
		want = "previous"
	} else {
		require.NoError(t, openErr)
		require.NoError(t, err)
	}
	data, err := os.ReadFile(path)
	require.That(t, err == nil && string(data) == want, "unexpected contents after replace", err)
}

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
