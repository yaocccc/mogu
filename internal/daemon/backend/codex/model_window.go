package codex

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
)

// Some App Server versions advertise a model but omit its window. Only use
// recent metadata for that exact slug from the pinned Codex installation.
// This never adds selectable models or borrows the default model's limit.
func (d *Driver) cachedWindow(ctx context.Context, model string) int {
	if _, err := d.scope.Key("probe"); err != nil {
		return 0
	}
	n := readModelWindow(ctx, d.scope.Root(), model)
	if _, err := d.scope.Key("probe"); err != nil {
		return 0
	}
	return n
}

func readModelWindow(ctx context.Context, dir, model string) int {
	const name = "models_cache.json"
	const limit = 4 << 20
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0
	}
	defer root.Close()
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Size() > limit {
		return 0
	}
	if age := time.Since(st.ModTime()); age < 0 || age > 24*time.Hour {
		return 0
	}
	f, err := root.Open(name)
	if err != nil {
		return 0
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(st, info) || !info.Mode().IsRegular() {
		return 0
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != st.Size() {
		return 0
	}
	var cache struct {
		Models []struct {
			Slug    string
			Window  int  `json:"context_window"`
			Percent *int `json:"effective_context_window_percent"`
		}
	}
	if native.DecodeUnique(ctx, data, &cache) != nil {
		return 0
	}
	window := 0
	for _, row := range cache.Models {
		if row.Slug != model {
			continue
		}
		if window != 0 || row.Window <= 0 {
			return 0
		}
		window = min(row.Window, 16<<20)
		if p := row.Percent; p != nil {
			if *p < 1 || *p > 100 {
				return 0
			}
			window = int(int64(window) * int64(*p) / 100)
			if window == 0 {
				return 0
			}
		}
	}
	return window
}
