package codex

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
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
	data, info, err := fsutil.ReadRootFile(dir, name, limit, func(st os.FileInfo) error {
		if st.Mode().Perm()&0022 != 0 {
			return errors.New("untrusted permissions")
		}
		if age := time.Since(st.ModTime()); age < 0 || age > 24*time.Hour {
			return errors.New("stale cache")
		}
		return nil
	})
	if err != nil || int64(len(data)) != info.Size() {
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
