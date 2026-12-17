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
	h := &handle{s: s}
	h.installTimeline(timelineProjection{activeKey: k, activeSegment: "now", activeFingerprint: "private-history"})
	v := h.state.Stats
	require.That(t, v.ContextPercent != nil && *v.ContextPercent == 75 && *v.ContextTokens == 75 && v.ContextWindow == 100, v)
	for _, fp := range []string{"old", "other", ""} {
		h.installTimeline(timelineProjection{activeKey: k, activeSegment: "now", activeFingerprint: fp})
		require.That(t, h.state.Stats.ContextTokens == nil, "stale context", fp)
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
