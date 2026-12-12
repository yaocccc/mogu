package codex

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// An unusable project path is not evidence that a trusted main thread is
// missing. Keep identity validation separate from writer/resume validation.
// A non-string, unsafe or noncanonical absolute path must never become an
// executable project via the index's normal filepath.Clean grouping.
type listedThread struct{ thread }

func (r *listedThread) UnmarshalJSON(raw []byte) error {
	var v struct {
		thread
		Path json.RawMessage `json:"cwd"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	r.thread = v.thread
	var path string
	if json.Unmarshal(v.Path, &path) == nil && len(path) <= 32768 && strings.IndexFunc(path, unicode.IsControl) < 0 && (!filepath.IsAbs(path) || filepath.Clean(path) == path) {
		r.Cwd = path
	}
	return nil
}
func (d *Driver) discovered(t thread) (driver.Metadata, error) {
	if !valid(t.ID) || !valid(t.SessionID) {
		return driver.Metadata{}, driver.ErrHistory
	}
	k, e := d.scope.Key(t.ID)
	return driver.Metadata{Key: k, CWD: t.Cwd}, e
}

// Use one metadata process and one continuation chain per scanner pass.
// Keep preview/turn text out of the scan cache and index. A fork reference
// must resolve in this physical namespace and the same project.
func (d *Driver) NewMetadataWalk() func(context.Context, func(driver.Metadata, int64, *driver.NativeKey) error) error {
	return func(ctx context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
		_, err := meta(ctx, d, "", func(ctx context.Context, c *rpc.Client) (struct{}, error) {
			type row struct {
				m      driver.Metadata
				at     int64
				parent string
			}
			seen := map[string]string{}
			var forks []row
			err := pages(ctx, c, "thread/list", listFilter(false), func(t listedThread) error {
				if !t.main() {
					return nil
				}
				m, e := d.discovered(t.thread)
				if e != nil {
					return e
				}
				if _, ok := seen[t.ID]; ok || len(seen) >= 100000 || t.UpdatedAt < 0 || t.UpdatedAt > math.MaxInt64/1000 {
					return driver.ErrHistory
				}
				seen[t.ID] = t.Cwd
				r := row{m, t.UpdatedAt * 1000, t.ForkedFromID}
				if r.parent != "" {
					forks = append(forks, r)
					return nil
				}
				return visit(r.m, r.at, nil)
			})
			if err != nil {
				return struct{}{}, err
			}
			for _, r := range forks {
				var parent *driver.NativeKey
				if filepath.IsAbs(r.m.CWD) && r.parent != r.m.Key.ID && seen[r.parent] == r.m.CWD {
					k, e := d.scope.Key(r.parent)
					if e != nil {
						return struct{}{}, e
					}
					parent = &k
				}
				if e := visit(r.m, r.at, parent); e != nil {
					return struct{}{}, e
				}
			}
			return struct{}{}, nil
		})
		return err
	}
}
func (d *Driver) ProbeMetadata(ctx context.Context, k driver.NativeKey) error {
	if e := d.scope.Check(k); e != nil {
		return e
	}
	_, e := meta(ctx, d, "", func(ctx context.Context, c *rpc.Client) (struct{}, error) {
		_, _, e := readThread(ctx, c, k.ID, "", false)
		return struct{}{}, e
	})
	return e
}
