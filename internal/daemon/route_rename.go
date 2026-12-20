package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Keep the idle probe's admission fence, not the disk lock, across the RPC.
// Only the public alias of this exact writer may be renamed in place.
func (h *handle) renameOwnedFile(ctx context.Context, name string, check func(context.Context) error, finish func(error)) {
	r := &h.routes
	w, epoch, activity := r.writer, r.epoch, r.activity
	id, m, file := h.logicalID, h.coldMember, h.file
	selected := session.SelectedMutationIdentity(file, h.selected)
	current := func() error {
		if h.retired || h.hidden || h.creation != nil || h.phase != proto.PhaseLive || h.logicalID != id ||
			h.file != file || h.coldMember != m || r.writer != w || r.writerInstance != m.Instance || r.epoch != epoch ||
			r.closing != w || !h.ownerCapabilities().LiveRename ||
			r.releasing != nil || !r.nativeMutationPending || !r.transition.Load() || r.activity != activity ||
			h.busy() || r.hasWork() || r.hasDebt() {
			return problem(proto.CodeBusy, "writer busy")
		}
		_, err := h.selectedIdentity(selected)
		return err
	}
	if file == "" || file != h.s.primaryPiPath(m) || !h.matchesPiFile(m.Key) ||
		w.Source() != (driver.Source{Key: m.Key, Epoch: epoch}) || !h.ownerCapabilities().LiveRename {
		r.closing = nil
		finish(logicalUnavailable("native_mutation_unavailable"))
		return
	}
	// A session_info_changed event may precede the command response. Only
	// authenticated readback and a successful catalog commit publish a name.
	aliased := r.aliased.Swap(true)
	h.goWithTimeout(ctx, 2*time.Minute, func(ctx context.Context) {
		err := w.RenameLive(ctx, name, func(ctx context.Context) error {
			if err := check(ctx); err != nil {
				return err
			}
			err, ok := askActor(ctx, h, current)
			if !ok {
				return logicalUnavailable("session_closed")
			}
			return err
		})
		if errors.Is(err, driver.ErrDeliveryUnknown) {
			err = logicalUnavailable("rename_not_confirmed")
		} else if err == nil {
			err = check(ctx)
		}
		h.post(func() {
			if err == nil {
				err = current()
			}
			if err == nil {
				err = h.s.index.RecordScopedPiName(h.s.ctx, id, m.Key, name)
			}
			if err != nil {
				r.aliased.Store(aliased)
			}
			if r.closing == w && r.releasing != w {
				r.closing = nil
			}
			finish(routeError(err))
		})
	})
}
