package daemon

import (
	"context"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

func (h *handle) segmented() bool {
	return h.timelineMembers != nil || h.routes.membership.Load() != nil
}
func (h *handle) usesController() bool { return h.logicalOnly || h.routes.membership.Load() != nil }
func (h *handle) canTransfer(j *routeInput) bool {
	a, ok := h.s.backends.Lookup(j.member.Instance)
	if !ok {
		return false
	}
	b, e := h.s.backends.Writer(j.route.BackendID)
	if e != nil {
		return false
	}
	_, export := a.Driver.(driver.PublicHistory)
	_, target := b.Driver.(historyBudget)
	_, legacy := a.Driver.(ownedBranchReader)
	return export && target && (h.usesController() || legacy)
}
func (h *handle) transferFailed(j *routeInput, reason string) {
	if h.routes.sending != j {
		return
	}
	h.routes.transition.Store(false)
	h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, reason)
}

type pathCreation interface {
	ReserveCreatePath(string) (string, error)
	CreatedLease(driver.NativeKey, string, string) (string, error)
}

// Both fresh drafts and new handoff targets must reserve a Pi path before
// opening the writer. Other backends allocate their own identities.
func reserveNativePath(i driver.Instance, cwd string) (string, error) {
	if i.Kind != "pi" {
		return "", nil
	}
	d, ok := i.Driver.(pathCreation)
	if !ok {
		return "", driver.ErrUnavailable
	}
	path, err := d.ReserveCreatePath(cwd)
	if path == "" && err == nil {
		return "", driver.ErrHistory
	}
	return path, err
}

func (s *Server) recordNativeLease(ctx context.Context, i driver.Instance, op, cwd, path string, key driver.NativeKey) error {
	if i.Kind != "pi" {
		return nil
	}
	d, ok := i.Driver.(pathCreation)
	if !ok || path == "" {
		return driver.ErrHistory
	}
	lease, err := d.CreatedLease(key, cwd, path)
	if err != nil {
		return err
	}
	return s.index.RecordCreateLease(ctx, op, path, lease)
}

type ownedBranchReader interface {
	ReadOwnedBranch(context.Context, *rpc.Client, driver.NativeKey, string, string) (driver.History, error)
}

func transferReason(err error) string {
	if errors.Is(err, handoff.ErrBudget) {
		return "handoff_budget"
	}
	for _, r := range []handoff.Reason{handoff.UnsafeCredentials, handoff.UnsafeText, "source_tail_unverified", "handoff_model_unconfirmed", "handoff_model_window_unconfirmed", "handoff_model_text_input_unconfirmed", "handoff_image_readback_unsupported"} {
		if errors.Is(err, r) {
			return string(r)
		}
	}
	return "handoff_unverified"
}
func checkWriterIdle(ctx context.Context, w *execution.Session) error {
	ok, e := w.ConfirmIdle(ctx)
	if e == nil && !ok {
		return driver.ErrBusy
	}
	return e
}

func (h *handle) reloadTransferTimeline() {
	if h.routes.transition.Load() {
		return
	}
	id := h.logicalID
	w := h.routes.writer
	if h.routes.timelineLoading {
		h.routes.timelineAgain = true
		return
	}
	h.routes.timelineLoading = true
	cache, version, epoch := h.routes.prefix, h.routes.timelineVersion, h.routes.epoch
	wait := h.routes.checkHistoryFor
	h.routes.checkHistoryFor = nil
	if wait != nil && cache != nil && hasHistoryGap(cache.items) {
		cache = nil // a cached missing sealed span is not independent evidence
	}
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
		defer cancel()
		ms, e := h.s.index.Members(ctx, id)
		var proj timelineProjection
		var plan timelineEvidence
		if e == nil {
			plan, e = h.s.timelineEvidence(ctx, id)
		}
		if e == nil && len(plan.segments) > 0 {
			proj, e = h.s.loadTimelineUsing(ctx, id, ms, plan, cache)
		}
		h.post(func() {
			h.routes.timelineLoading = false
			again := h.routes.timelineAgain
			h.routes.timelineAgain = false
			if again {
				defer h.reloadTransferTimeline()
			}
			current := e == nil && len(plan.segments) > 0 && version == h.routes.timelineVersion && epoch == h.routes.epoch && w == h.routes.writer && !h.routes.transition.Load() && h.sameColdMember(ms)
			if current {
				h.installTimeline(proj)
				h.publish()
			}
			if wait != nil && h.routes.sending == wait {
				if h.routes.paused {
					h.finishRoute(wait, driver.Receipt{State: driver.NotWritten}, "dispatch_paused")
					return
				}
				if !current || h.routes.historyGap || proj.activeKey != plan.segments[len(plan.segments)-1].Key {
					h.finishRoute(wait, driver.Receipt{State: driver.NotWritten}, "history_unavailable")
					return
				}
				// Still before send_attempting: repeat normal ownership and route
				// admission, not registration or a previous native dispatch.
				h.sendRoute(wait)
			}
		})
	})
}
