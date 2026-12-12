package daemon

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func TestCodexContextCache(t *testing.T) {
	dir := t.TempDir()
	k := driver.NativeKey{Kind: "codex", Namespace: "private-store", ID: "private-thread"}
	var c contextCache
	c.remember(k, "old", 2, 10)
	c.remember(k, "private-history", 75, 100)
	c.save(dir)
	path := filepath.Join(dir, contextCacheFile)
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("private-")) {
		t.Fatal("missing or unsafe context cache", err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("incorrect cache mode", err)
	}
	s := &Server{}
	s.contexts.load(dir)
	h := &handle{s: s}
	h.installTimeline(timelineProjection{activeKey: k, activeSegment: "now", activeFingerprint: "private-history"})
	if v := h.state.Stats; v.ContextPercent == nil || *v.ContextPercent != 75 || *v.ContextTokens != 75 || v.ContextWindow != 100 {
		t.Fatal(v)
	}
	for _, fp := range []string{"old", "other", ""} {
		h.installTimeline(timelineProjection{activeKey: k, activeSegment: "now", activeFingerprint: fp})
		if h.state.Stats.ContextTokens != nil {
			t.Fatal("stale context", fp)
		}
	}
	k.Namespace = "different-store"
	var st session.Stats
	s.contexts.restore(&st, k, "private-history")
	if st.ContextTokens != nil {
		t.Fatal("cross-store usage")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	var bad contextCache
	bad.load(dir)
	if len(bad.rows) != 0 {
		t.Fatal("accepted corrupt cache")
	}
}
