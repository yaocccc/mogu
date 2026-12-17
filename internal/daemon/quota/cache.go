// Package quota handles private, best-effort usage caches. Each provider
// determines the account key, eligibility, freshness and response limits.
package quota

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yaocccc/mogu/internal/statefile"
)

// CachePath partitions snapshots by provider, agent and login. Persist
// only a digest of the provider's account or credential scope.
func CachePath(root, version, agentDir, scope string) string {
	if !filepath.IsAbs(root) {
		return ""
	}
	agent, err := filepath.Abs(agentDir)
	if err != nil {
		return ""
	}
	key := sha256.Sum256([]byte(agent + "\x00" + scope))
	return filepath.Join(root, version, fmt.Sprintf("%x.json", key))
}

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

// UpdateCache serializes publication with supersession. A nil snapshot
// invalidates the cache after a definitive refusal. Storage is best effort.
func (r *Request) UpdateCache(path string, snapshot any) bool {
	q := r.owner
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.active != r || q.closed || r.Err() != nil {
		return false
	}
	if path != "" {
		dir := filepath.Dir(path)
		if snapshot == nil {
			if privateDir(dir) {
				_ = os.Remove(path)
			}
		} else if os.MkdirAll(dir, 0700) == nil && privateDir(dir) {
			_ = statefile.Encode(r.Context, path, ".quota-*.tmp", snapshot)
		}
	}
	return true
}
