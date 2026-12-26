package daemon

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestContextCacheOnlyRewritesChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var c contextCache
	c.remember(driver.NativeKey{Kind: "codex", ID: "one"}, "version", 2, 10)
	c.save(filepath.Join(dir, "absent"))
	require.That(t, c.dirty, "failed save lost pending data")
	c.save(dir)
	path := filepath.Join(dir, contextCacheFile)
	before, err := os.Stat(path)
	require.NoError(t, err)
	c.save(dir)
	after, err := os.Stat(path)
	require.That(t, err == nil && os.SameFile(before, after) && !c.dirty, "unchanged cache was replaced", err)
}

func TestCodexContextCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	k := driver.NativeKey{Kind: "codex", Namespace: "private-store", ID: "private-thread"}
	var c contextCache
	c.remember(k, "old", 2, 10)
	c.remember(k, "private-history", 75, 100)
	c.save(dir)
	path := filepath.Join(dir, contextCacheFile)
	data, err := os.ReadFile(path)
	require.That(t, err == nil && !bytes.Contains(data, []byte("private-")), "missing or unsafe context cache", err)
	info, err := os.Stat(path)
	require.That(t, err == nil && info.Mode().Perm() == 0600, "incorrect cache mode", err)
	s := &Server{}
	s.contexts.load(dir)
	var v session.Stats
	s.contexts.restore(&v, k, "private-history")
	require.That(t, v.ContextPercent != nil && *v.ContextPercent == 75 && *v.ContextTokens == 75 && v.ContextWindow == 100, v)
	for _, fp := range []string{"old", "other", ""} {
		var st session.Stats
		s.contexts.restore(&st, k, fp)
		require.That(t, st.ContextTokens == nil, "stale context", fp)
	}
	k.Namespace = "different-store"
	var st session.Stats
	s.contexts.restore(&st, k, "private-history")
	require.That(t, st.ContextTokens == nil, "cross-store usage")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0600))
	var bad contextCache
	bad.load(dir)
	require.That(t, len(bad.rows) == 0, "accepted corrupt cache")
}
