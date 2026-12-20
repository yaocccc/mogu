package daemon

import (
	"database/sql"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// seq is nonzero only for a complete model and thinking level from get_state.
type piObservation struct {
	seq                       uint64
	provider, model, thinking string
}

func (h *handle) actualPiRoute(provider, model string) string {
	i, _, ok := h.s.primaryPiInstance()
	if !ok {
		return ""
	}
	return actualRoute(i, provider, model)
}

func actualRoute(i driver.Instance, provider, model string) string {
	rows, e := instanceRoutes(i, []driver.RouteModel{{Model: driver.Model{Provider: provider, ID: model}}})
	if e != nil || len(rows) != 1 {
		return ""
	}
	return rows[0].RouteID
}

// A certificate survives an actor restart, but cannot override the state of
// the newly opened process. Revoke it before releasing the start waiters.
func (h *handle) checkAppliedPi(snapshot *session.PreparedSnapshot) error {
	if h.logicalID == "" || h.routes.selected == "" || h.creation != nil || h.routes.nativeMutationPending || h.routes.sending != nil {
		return nil
	}
	ms, e := h.s.index.Members(h.s.ctx, h.logicalID)
	if e != nil || len(ms) != 1 {
		return e
	}
	route, thinking, e := h.s.index.AppliedSettings(h.s.ctx, h.logicalID, h.routes.version, ms[0].Key)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	provider, model, level, ok := snapshot.LiveSettings()
	if !ok || h.actualPiRoute(provider, model) != route || level != thinking {
		if e = h.s.index.FenceSettings(h.s.ctx, h.logicalID, ms[0].Key); e != nil {
			return e
		}
		h.routes.active, h.routes.activeThinking = "", ""
		h.routes.presentation.applied = false
	}
	return nil
}
