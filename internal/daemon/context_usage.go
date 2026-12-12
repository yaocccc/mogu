package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Keep each observation self-contained. A missing window must not reuse a
// previous model's limit. A reported zero is different from no reading.
func setContextUsage(stats *session.Stats, used, window int) {
	stats.ContextTokens, stats.ContextWindow, stats.ContextPercent = &used, window, nil
	if window > 0 {
		pct := float64(used) * 100 / float64(window)
		stats.ContextPercent = &pct
	}
}

// Codex thread/read has no token usage. Keep the last verified reading for
// recent threads, keyed by native identity AND the full projected history
// fingerprint. This is display metadata only, never a handoff budget.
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
	if k.Kind != "codex" || fingerprint == "" || used < 0 || window < 0 {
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
	if k.Kind != "codex" || fingerprint == "" {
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
	info, err := os.Lstat(path)
	const limit = 256 << 10
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(st, info) {
		return
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	var rows []contextReading
	if err == nil && len(b) <= limit && json.Unmarshal(b, &rows) == nil && len(rows) <= contextCacheMax {
		c.rows = rows
	}
}

func (c *contextCache) save(dir string) {
	if dir == "" || !c.dirty {
		return
	}
	f, err := os.CreateTemp(dir, ".context-*.tmp")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(c.rows)
	if f.Close() == nil && err == nil {
		_ = os.Rename(f.Name(), filepath.Join(dir, contextCacheFile))
	}
}
