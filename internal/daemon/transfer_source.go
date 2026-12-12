package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/execution"
)

// Pi has unkeyed terminal notifications. Require the same owned generation,
// observed native run/settle pair and an independent idle certificate.
func (h *handle) settleRouteTurn(w *execution.Session, turn string, ok bool) {
	unkeyed := turn == "" && w != nil && w.Source().Key.Kind == "pi"
	segmented := h.segmented()
	if w == nil || !unkeyed && !segmented {
		h.finishTurn(turn, ok)
		return
	}
	h.beginRouteSettlement(w, turn, ok, unkeyed, segmented)
}
