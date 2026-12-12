// Package quota handles private, best-effort usage caches. Each provider
// determines the account key, eligibility, freshness and response limits.
package quota

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yaocccc/mogu/internal/statefile"
)

// PrivateMode accepts the user profile ACL on Windows.
func PrivateMode(mode os.FileMode) bool {
	return runtime.GOOS == "windows" || mode.Perm()&0077 == 0
}

func privateDir(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() && PrivateMode(info.Mode())
}

func Load(path string, limit int64, dst any) bool {
	return path != "" && privateDir(filepath.Dir(path)) && statefile.ReadJSON(path, limit, PrivateMode, dst) == nil
}

func Save(ctx context.Context, path string, v any) {
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) == nil && privateDir(dir) {
		_ = statefile.Encode(ctx, path, ".quota-*.tmp", v)
	}
}

func Remove(path string) {
	if path != "" && privateDir(filepath.Dir(path)) {
		_ = os.Remove(path)
	}
}
