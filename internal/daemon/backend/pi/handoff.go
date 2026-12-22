package pi

import (
	"context"
	"os"
	"path/filepath"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
)

func (d *Driver) ReserveCreatePath(cwd string) (string, error) {
	p, e := rpc.NewSessionPath(d.cfg.AgentDir, cwd)
	if e != nil {
		return "", e
	}
	return filepath.Rel(d.root, p)
}

// CreatedLease returns the native creation identity tag, not a file lock.
func (d *Driver) CreatedLease(k driver.NativeKey, cwd, rel string) (string, error) {
	tag, p, e := d.locator(k)
	if e != nil || p != rel {
		return "", driver.ErrHistory
	}
	if v, ok := d.active.Load(k); ok {
		b := v.(*binding)
		if b.cwd != cwd || b.check(context.Background()) != nil || b.verify(context.Background()) != nil {
			return "", driver.ErrHistory
		}
		if info, e := os.Lstat(b.guard.path); e == nil && b.reserved && info.Size() == 0 && d.matches(k, rel, k.ID, info) {
			return tag, nil
		}
	}
	hdr, st, e := d.inspect(p)
	if e != nil || !d.matches(k, rel, hdr.ID, st) || !driver.ValidMetadataCWD(hdr.Cwd) {
		return "", driver.ErrHistory
	}
	headerCWD := hdr.Cwd
	if filepath.IsAbs(headerCWD) {
		headerCWD = filepath.Clean(headerCWD)
	}
	if headerCWD != cwd {
		return "", driver.ErrHistory
	}
	return tag, nil
}

func (d *Driver) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return k.Kind == "pi" && k.Namespace == d.root && (r.Role == "user" || r.Role == "assistant")
}

// The local model list is a planning hint. Use the default Markdown budget
// when the selected model has no cached window yet.
func (d *Driver) PrefixBudget(ctx context.Context, cwd string, in driver.Input) (int, error) {
	if len(in.Images) > 0 {
		return 0, handoff.Reason("handoff_image_readback_unsupported")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	cfg := ReadPreviewConfig(d.cfg.AgentDir, cwd)
	_, models := cfg.routePreview()
	for _, m := range models {
		if m.Provider != in.Provider || m.ID != in.Model {
			continue
		}
		if m.ContextWindow <= 0 {
			return handoff.DefaultBudget, nil
		}
		room := m.ContextWindow/2 - len(in.Text)
		if room <= 0 {
			return 0, handoff.ErrBudget
		}
		return room, nil
	}
	return 0, handoff.Reason("handoff_model_unconfirmed")
}
