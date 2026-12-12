package daemon

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

func (h *handle) logicalTransition() bool {
	j := h.routes.sending
	return h.routes.transition.Load() && j != nil && j.op.LogicalID == h.logicalID && h.logicalID != "" && h.creation == nil
}
func (h *handle) routeAdmissionBusy() bool {
	return h.routes.sending != nil || len(h.routes.turns) > 0 || h.pendingRun || h.state.Busy || h.state.Compacting || len(h.routes.dialogs)+len(h.dialogs)+len(h.state.Steering)+len(h.state.FollowUp) > 0
}
func (h *handle) activeIntentAvailable(route, thinking string) bool {
	return len(h.routes.queue) == 0 && h.routes.sending == nil && h.routeAdmissionBusy() && h.routes.active == route && h.routes.activeThinking == thinking
}
func (h *handle) routePresentation() (string, []string) {
	r := &h.routes
	if h.logicalID == "" {
		return "", nil
	}
	cache := h.presentationEvidence()
	if r.acceptedDebt != nil || slices.ContainsFunc(r.pending, func(o proto.OperationStatus) bool {
		return o.State == "unknown" || o.State == "create_unknown" || o.Reason == "terminal_unknown"
	}) {
		return "unknown", nil
	}
	sw := ""
	switch {
	case r.transition.Load():
		sw = "transferring"
	case r.sending != nil:
		sw = "dispatching"
		if r.sending.op.State != "send_attempting" {
			sw = "preparing"
		}
	case r.paused && len(r.queue) > 0:
		sw = "blocked"
	case len(r.queue) > 0:
		sw = "waiting"
	}

	if r.piClosing != nil || r.checkpoint != nil || len(r.terminalDebt) > 0 || r.cleanupFenced || h.owner != "" || r.closing != nil || r.legacySetting || r.historyGap || h.usesController() && h.availability != "available" {
		return "blocked", nil
	}
	// Until this binding's checks complete, withhold intents without
	// asserting that a transient lookup is a blocked transfer.
	if !cache.ready {
		return sw, nil
	}
	if r.deliveryBlocked || !cache.cwdOK {
		return "blocked", nil
	}
	if r.selected == "" {
		return sw, nil
	}
	var intents []string
	source := h.source
	if h.timelineMembers != nil && r.writer == nil {
		source = h.presentationMember().Instance
	}
	if !h.logicalTransition() {
		if _, e := h.s.backends.Writer(source); e != nil {
			return "blocked", nil
		}
		// Missing picker metadata is unknown, not authority for a steer or handoff.
		route, e := h.resolveRoute(h.s.ctx, r.selected, r.thinking)
		if e != nil {
			return sw, nil
		}
		if _, e := h.s.backends.Writer(route.BackendID); e != nil {
			return "blocked", nil
		}
		if route.BackendID != source && (h.creation != nil || !h.canTransfer(&routeInput{member: catalog.Member{Instance: source}, route: route})) {
			return "blocked", nil
		}
	}
	if !h.routeAdmissionBusy() && len(r.queue) == 0 || len(r.queue) < 8 && r.queueBytes < 16<<20 && h.s.queueMemory.Load() < 64<<20 {
		intents = append(intents, "next")
	}
	if h.activeIntentAvailable(r.selected, r.thinking) {
		if i, e := h.s.backends.Writer(h.source); e == nil {
			if i.Capabilities.Steer {
				intents = append(intents, "steer")
			}
			if i.Capabilities.FollowUp {
				intents = append(intents, "followUp")
			}
		}
	}
	return sw, intents
}
