package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/statefile"
)

// Keep each observation self-contained. A missing window must not reuse a
// previous model's limit. A reported zero is different from no reading.
func setContextUsage(stats *session.Stats, used, window int) {
	stats.ContextTokens, stats.ContextWindow, stats.ContextPercent = &used, window, nil
	if window > 0 {
		stats.ContextPercent = new(float64(used) * 100 / float64(window))
	}
}

// When history omits token usage, keep the last verified live reading
// keyed by native identity AND the full projected history fingerprint.
// This is display metadata only, never a handoff budget.
type contextReading struct {
	Thread, Version [32]byte
	Used, Window    int
}

type contextCache struct {
	mu    sync.Mutex
	rows  []contextReading
	dirty bool
}

const (
	contextCacheFile = "context-v1.json"
	contextCacheMax  = 512
)

func threadDigest(k driver.NativeKey) [32]byte {
	b, _ := json.Marshal(k)
	return sha256.Sum256(b)
}

func (c *contextCache) remember(k driver.NativeKey, fingerprint string, used, window int) {
	if !backend.ProjectionFor(k.Kind).LiveContext || fingerprint == "" || used < 0 || window < 0 {
		return
	}
	r := contextReading{threadDigest(k), sha256.Sum256([]byte(fingerprint)), used, window}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rows = slices.DeleteFunc(c.rows, func(old contextReading) bool { return old.Thread == r.Thread })
	if len(c.rows) >= contextCacheMax {
		c.rows = slices.Delete(c.rows, 0, 1)
	}
	c.rows = append(c.rows, r)
	c.dirty = true
}

func (c *contextCache) restore(stats *session.Stats, k driver.NativeKey, fingerprint string) {
	if !backend.ProjectionFor(k.Kind).LiveContext || fingerprint == "" {
		return
	}
	thread, version := threadDigest(k), sha256.Sum256([]byte(fingerprint))
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.rows {
		if r.Thread == thread && r.Version == version && r.Used >= 0 && r.Window >= 0 {
			setContextUsage(stats, r.Used, r.Window)
			return
		}
	}
}

// Disk IO happens only at daemon startup and orderly shutdown. A missing
// or unusable cache must not affect whether a session can be opened.
func (c *contextCache) load(dir string) {
	if dir == "" {
		return
	}
	path := filepath.Join(dir, contextCacheFile)
	var rows []contextReading
	private := func(mode os.FileMode) bool { return mode.Perm()&0077 == 0 }
	if statefile.ReadJSON(path, 256<<10, private, &rows) == nil && len(rows) <= contextCacheMax {
		c.rows = rows
	}
}

func (c *contextCache) save(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if dir == "" || !c.dirty {
		return
	}
	if statefile.Encode(context.Background(), filepath.Join(dir, contextCacheFile), ".context-*.tmp", c.rows) == nil {
		c.dirty = false
	}
}
