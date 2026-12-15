package codex

import (
	"context"
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CachedTitle answers from memory for the thread's catalog update time.
// It never starts a metadata process or touches the storage root: only the
// immutable scope namespace is compared. ReadTitles verifies the scope.
func (d *Driver) CachedTitle(req driver.TitleRequest) (driver.Title, bool) {
	k := req.Key
	if req.CWD == "" || k.Kind != "codex" || k.Namespace == "" || k.Namespace != d.scope.Namespace() || k.Discriminator != "" || !valid(k.ID) || !utf8.ValidString(k.ID) {
		return driver.Title{}, false
	}
	return d.titles.Cached(req)
}

var _ driver.CachedTitleReader = (*Driver)(nil)

// For a cold page share one read-only metadata process; never resume a
// thread, request turns, or scan the native catalog to construct a title.
func (d *Driver) ReadTitles(ctx context.Context, page []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	found := make(map[driver.NativeKey]driver.Title)
	var missing []driver.TitleRequest
	for _, req := range page {
		if req.CWD == "" || d.scope.Check(req.Key) != nil {
			continue
		}
		if t, ok := d.titles.Get(req, req.Modified, 0); ok {
			found[req.Key] = t
		} else {
			missing = append(missing, req)
		}
	}
	if len(missing) == 0 {
		return found
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, _ = meta(ctx, d, "", func(ctx context.Context, c *rpc.Client) (struct{}, error) {
		for _, req := range missing {
			if ctx.Err() != nil {
				break
			}
			var raw json.RawMessage
			var r struct {
				Thread struct {
					thread
					Preview string
				}
			}
			if _, e := c.Call(ctx, "thread/read", map[string]any{"threadId": req.Key.ID, "includeTurns": false}, &raw); e != nil || native.DecodeUnique(ctx, raw, &r) != nil || r.Thread.check(req.Key.ID, req.CWD) != nil {
				continue
			}
			if r.Thread.ForkedFromID != "" {
				r.Thread.Preview = ""
			}
			t := driver.DisplayTitle(r.Thread.Name, r.Thread.Preview)
			d.titles.Put(req, req.Modified, 0, t)
			found[req.Key] = t
		}
		return struct{}{}, nil
	})
	return found
}
