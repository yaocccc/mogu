package codex

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestHandoffModelWindowFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models_cache.json")
	write := func(body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	}
	window := func() int { return readModelWindow(t.Context(), dir, "selected") }
	write(`{"models":[{"slug":"other","context_window":50000},{"slug":"selected","context_window":10000,"effective_context_window_percent":95}]}`)
	if n := window(); n != 9500 {
		t.Fatal(n)
	}
	old := time.Now().Add(-25 * time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	require.That(t, window() == 0, "used stale catalog")
	for _, s := range []string{`{"models":[{"slug":"other","context_window":1234}]}`, `{"models":[{"slug":"selected","context_window":123},{"slug":"selected","context_window":512}]}`, `{"models":[{"slug":"selected","context_window":10000,"effective_context_window_percent":110}]}`, `{"models":[`} {
		write(s)
		require.That(t, window() == 0, "used unverified window")
	}
	write(`{"models":[{"slug":"selected","context_window":123}]}`)
	dir2 := t.TempDir()
	require.NoError(t, os.Symlink(path, filepath.Join(dir2, "models_cache.json")))
	require.That(t, readModelWindow(t.Context(), dir2, "selected") == 0, "followed link")
}
