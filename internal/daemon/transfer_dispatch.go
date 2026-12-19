package daemon

import (
	"context"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

func (h *handle) usesController() bool { return h.logicalOnly }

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
	_, direct := a.Driver.(ownedBranchReader)
	return export && target && (h.usesController() || direct)
}
func (h *handle) transferFailed(j *routeInput, reason string) {
	if h.routes.sending != j {
		return
	}
	h.routeNotWritten(j, reason)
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
	for _, r := range []handoff.Reason{handoff.UnsafeCredentials, handoff.UnsafeText, "handoff_model_unconfirmed", "handoff_model_window_unconfirmed", "handoff_model_text_input_unconfirmed", "handoff_image_readback_unsupported"} {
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
