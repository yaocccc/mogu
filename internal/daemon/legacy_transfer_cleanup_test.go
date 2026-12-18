// Test-only pre-v8 writer cleanup for a segmented session switching
// members. Production handoff does not retire the source this way.

package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

// Discovery may already see the provisional sibling. Keep the original
// member current, including when setup stops between claim and send permit.
func (h *handle) rememberTransferMembers(j *routeInput, ms []catalog.Member) {
	if !h.usesController() {
		h.source, h.availability = j.member.Instance, "available"
	}
	h.routes.membership.Store(&ms)
}
func (h *handle) releaseTransfer(w *execution.Session, c *rpc.Client, instance string, done func(error)) {
	h.releaseTransferWith(w, c, func() error { return h.releaseRouteInstance(w, instance) }, done)
}

// Called off-actor. File identity alone never authorizes retirement: close
// and the catalog CAS must agree. A header flushed on close is resumable.
func (h *handle) closeClaimedPi(w *execution.Session, inst driver.Instance, create, logicalID, cwd, path string) error {
	key := w.Source().Key
	var empty func() bool
	if d, ok := inst.Driver.(interface {
		EmptyCreationCheck(context.Context, driver.NativeKey, string, string) func() bool
	}); ok {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(h.s.ctx), 2*time.Second)
		empty = d.EmptyCreationCheck(ctx, key, cwd, path)
		cancel()
	}
	if err := h.releaseRouteInstance(w, inst.ID); err != nil {
		return err
	}
	if empty != nil && empty() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(h.s.ctx), 5*time.Second)
		defer cancel()
		return h.s.index.RetireUnpermittedPi(ctx, logicalID, create, key)
	}
	return nil
}

// Called on the actor. The writer stays reserved until Close finishes. A failed
// cleanup never hands a dispatch permit to a continuation.
func (h *handle) releaseTransferWith(w *execution.Session, c *rpc.Client, closeWriter func() error, done func(error)) {
	if w == nil && c == nil {
		done(nil)
		return
	}
	epoch, owner := h.routes.epoch, h.routes.writer
	h.routes.transferCleaning = true
	h.routes.releasing = w
	if w != nil {
		h.dropRouteDialogs(w)
	}
	if c != nil {
		h.batches = nil
	}
	h.phase = proto.PhaseStopping
	h.publish()
	h.ops.Go(func() {
		var err error
		if c != nil {
			err = c.Close()
		} else {
			err = closeWriter()
		}
		h.post(func() {
			if h.routes.epoch != epoch || h.routes.writer != owner || c != nil && c != h.client {
				done(driver.ErrClosed)
				return
			}
			if err != nil {
				h.phase = proto.PhaseFailed
				h.failure = "cleanup_pending"
				h.routes.cleanupFenced = true
			} else {
				if w != nil && owner == w {
					h.routes.writer = nil
				}
				if c != nil {
					h.client = nil
					h.refreshClosedFile()
					j := h.routes.sending
					h.routes.sending = nil
					h.resetLive()
					h.routes.sending = j
				}
				h.phase = proto.PhaseCold
			}
			h.routes.releasing = nil
			h.routes.transferCleaning = false
			done(err)
		})
	})
}
