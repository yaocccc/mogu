package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func (d *Driver) ReserveCreatePath(cwd string) (string, error) {
	p, e := rpc.NewSessionPath(d.cfg.AgentDir, cwd)
	if e != nil {
		return "", e
	}
	return filepath.Rel(d.root, p)
}
func (d *Driver) CreatedLease(k driver.NativeKey, cwd, rel string) (string, error) {
	p, e := d.relative(k)
	if e != nil || p != rel {
		return "", driver.ErrHistory
	}
	if v, ok := d.leased.Load(k); ok {
		b := v.(*liveBinding)
		if b.cwd != cwd || b.check(context.Background()) != nil || b.verify(context.Background()) != nil {
			return "", driver.ErrHistory
		}
		if info, e := os.Lstat(b.guard.path); e == nil && b.reserved && info.Size() == 0 && d.matches(k, rel, k.ID, info) {
			tag, _, _ := strings.Cut(k.Discriminator, ":")
			return tag, nil
		}
	}
	hdr, st, e := d.inspect(p)
	if e != nil || !d.matches(k, rel, hdr.ID, st) || filepath.Clean(hdr.Cwd) != cwd {
		return "", driver.ErrHistory
	}
	tag, _, _ := strings.Cut(k.Discriminator, ":")
	return tag, nil
}

// An exact, still-empty creation inode may be abandoned after an explicit
// negative receipt. This is not a header, an idle proof or resume authority.
func (d *Driver) UnpersistedCandidate(ctx context.Context, k driver.NativeKey, fingerprint string) bool {
	q, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	v, ok := d.leased.Load(k)
	if !ok {
		return false
	}
	b := v.(*liveBinding)
	if !b.reserved || b.verify(q) != nil || b.check(ctx) != nil {
		return false
	}
	cwd := b.cwd
	rel, e := d.relative(k)
	return e == nil && fingerprint == session.RootFingerprint(session.Header{ID: k.ID, Cwd: cwd}) && d.emptyInode(k, rel)
}

// EmptyCreationCheck authenticates the reserved path, Pi identity and locked
// empty inode before release. The returned disk-only recheck can revoke that
// proof if Close flushed a header or the file was replaced; it cannot create it.
func (d *Driver) EmptyCreationCheck(ctx context.Context, k driver.NativeKey, cwd, path string) func() bool {
	rel, err := d.relative(k)
	if err != nil || rel != path || !d.UnpersistedCandidate(ctx, k, session.RootFingerprint(session.Header{ID: k.ID, Cwd: cwd})) {
		return nil
	}
	return func() bool { return d.emptyInode(k, rel) }
}

func (d *Driver) emptyInode(k driver.NativeKey, rel string) bool {
	f, info, e := d.openFile(rel)
	if e != nil {
		return false
	}
	defer f.Close()
	return info.Size() == 0 && d.matches(k, rel, k.ID, info)
}
func (d *Driver) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return k.Kind == "pi" && k.Namespace == d.root && (r.Role == "user" || r.Role == "assistant")
}

func (d *Driver) ExportRecord(k driver.NativeKey, r driver.Record) (bool, bool) {
	a, req, _ := d.ExportRecordReason(k, r)
	return a, req
}

// ExportRecordReason adds a body-free explanation to the legacy two-bit policy.
func (d *Driver) ExportRecordReason(k driver.NativeKey, r driver.Record) (bool, bool, error) {
	if !d.PublicRecord(k, r) {
		return false, false, nil
	}
	_, allowed, required, reason := handoff.LegacyExportText(r.Role, r.Text)
	return allowed, required, reason
}

// The local model list is a planning hint. A new built-in model may not
// have a cached window yet. In that case plan a small prefix and require
// checkPrefix to verify the selected Pi's live capacity before any prompt.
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

func (d *Driver) CheckTransferCapacity(ctx context.Context, k driver.NativeKey, cwd string, in driver.Input) error {
	v, ok := d.leased.Load(k)
	if !ok {
		return driver.ErrHistory
	}
	b := v.(*liveBinding)
	if b.cwd != cwd {
		return driver.ErrHistory
	}
	st, e := b.runState(ctx)
	if e != nil {
		return safeBindingError(e)
	}
	// Stats for another model are not evidence that the selected one is full.
	if st.Model.ID != in.Model || st.Model.Provider != in.Provider {
		return nil
	}
	return b.checkPrefix(ctx, in)
}
func (b *liveBinding) checkPrefix(ctx context.Context, in driver.Input) error {
	if in.Intent != "next" || in.PrefixStart == nil || in.PrefixStart.Fingerprint == "" || len(in.Images) > 0 {
		return driver.ErrUnavailable
	}
	idle, e := b.ConfirmIdle(ctx)
	if e != nil || !idle {
		return driver.ErrBusy
	}
	hist, e := b.ReadLiveHistory(ctx, in.PrefixStart.Through)
	if e != nil || !hist.AtStart(in.PrefixStart.Through, in.PrefixStart.Fingerprint) {
		return driver.ErrHistory
	}
	raw, e := b.c.Call(ctx, map[string]any{"type": "get_session_stats"})
	if e != nil {
		return e
	}
	var stats struct {
		ContextUsage struct {
			Tokens        *int
			ContextWindow int
		}
	}
	if json.Unmarshal(raw, &stats) != nil || stats.ContextUsage.Tokens == nil || *stats.ContextUsage.Tokens < 0 || stats.ContextUsage.ContextWindow <= 0 {
		return handoff.Reason("handoff_model_window_unconfirmed")
	}
	if stats.ContextUsage.ContextWindow/2-*stats.ContextUsage.Tokens < len(in.Text) {
		return handoff.ErrBudget
	}
	return nil
}

// Only verified model/thinking changes may intervene between the anchor and
// this single acknowledged user input. Ambiguity leaves it unverified.
func (b *liveBinding) prefixID(ctx context.Context, in driver.Input) string {
	var h driver.History
	err := driver.AwaitReadback(ctx, func() error {
		var e error
		h, e = b.ReadLiveHistory(ctx, in.PrefixStart.Through)
		if e == nil && len(h.Records) == 0 {
			return driver.ErrNotFound
		}
		return e
	})
	if err != nil {
		return ""
	}
	r := h.Records[0]
	if !h.FirstUserAt(in.PrefixStart.Through, in.PrefixStart.Fingerprint) || r.Text != in.Text {
		return ""
	}
	for _, n := range h.Records[1:] {
		if n.Role == "user" {
			return ""
		}
	}
	return r.ID
}
func (d *Driver) ReadAcceptedInput(ctx context.Context, k driver.NativeKey, r driver.Receipt) (driver.History, driver.Record, error) {
	var zero driver.Record
	if r.State != driver.Accepted || r.AckID == "" || r.MessageID == "" {
		return driver.History{}, zero, driver.ErrHistory
	}
	h, e := d.ReadHistory(ctx, k, driver.Span{Through: r.MessageID})
	if e != nil {
		return driver.History{}, zero, e
	}
	if len(h.Records) == 0 {
		return driver.History{}, zero, driver.ErrHistory
	}
	rec := h.Records[len(h.Records)-1]
	if rec.ID != r.MessageID || rec.Role != "user" {
		return driver.History{}, zero, driver.ErrHistory
	}
	if rec.Parent == "" {
		rel, e := d.relative(k)
		if e != nil {
			return driver.History{}, zero, e
		}
		hdr, st, e := d.inspect(rel)
		if e != nil || !d.matches(k, rel, hdr.ID, st) {
			return driver.History{}, zero, driver.ErrHistory
		}
		return driver.History{Fingerprint: session.RootFingerprint(hdr)}, rec, nil
	}
	prior, e := d.ReadHistory(ctx, k, driver.Span{Through: rec.Parent})
	return prior, rec, e
}
