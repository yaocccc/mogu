package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// Native actions belong to the history owner. A draft has no published source yet.
func (h *handle) ownerCapabilities() driver.Capabilities {
	source := h.ownerInstance()
	if source == "" || h.s.backends == nil {
		return driver.Capabilities{}
	}
	i, err := h.s.backends.Writer(source)
	if err != nil {
		return driver.Capabilities{}
	}
	c := i.Capabilities
	if w := h.routes.writer; w != nil {
		return w.Actions(c)
	}
	_, fork := i.Driver.(driver.Forker)
	c.Fork = c.Fork && fork
	return c
}

// An accepted route on this live writer is sufficient for read-only
// discovery, even during a turn. A cold open still needs the durable proof;
// settings drift or hiding the session revokes this shortcut as well.
func (h *handle) liveCommandOwner() bool {
	r := &h.routes
	return !h.hidden && h.phase == proto.PhaseLive && r.writer != nil && r.acceptedEpoch != 0 && r.acceptedEpoch == r.epoch
}

// Eligibility is computed from actor state and cached evidence only. It
// never starts a writer or probes the filesystem on a stream update.
func (h *handle) sessionActions(m proto.SessionMeta) proto.SessionActions {
	r := &h.routes
	c := &r.presentation
	live := h.phase == proto.PhaseLive
	draft := h.creation != nil
	if m.ReadOnly || h.logicalID == "" || !live && h.phase != proto.PhaseCold ||
		c.verdict != evidenceAllowed || r.ownerBlocked() || h.retired ||
		draft && !live || !draft && h.availability != "available" {
		return proto.SessionActions{}
	}
	caps := h.ownerCapabilities()
	// A cached certificate may predate a hide.
	settings := draft || !caps.RequireVerifiedSettings || !h.hidden && c.applied && !r.inFlight()
	compact := live && !draft && r.writer != nil && caps.Compact && settings && !h.compactBusy()
	return proto.SessionActions{
		Fork:                caps.Fork && !draft && !h.hidden && r.sending == nil && len(r.requests) == 0 && r.control.phase == controlIdle,
		Commands:            caps.Commands && (settings || h.liveCommandOwner()) && r.control.phase == controlIdle,
		Compact:             compact,
		CompactInstructions: compact && caps.CompactInstructions,
		Handoff:             !draft && !h.hidden && !h.routeAdmissionBusy() && r.settle == nil && h.canHandoffSource(),
	}
}

func (h *handle) compactBusy() bool {
	r := &h.routes
	return r.inFlight() || r.settle != nil || r.mutating() || h.busy() || r.live.compacting()
}

func checkCompact(c driver.Capabilities, instructions string) error {
	if !c.Compact {
		return logicalUnavailable("read_only")
	}
	if instructions != "" && !c.CompactInstructions {
		return problem(proto.CodeBadRequest, "custom compaction instructions are unavailable; use /compact without arguments")
	}
	return nil
}

// Check the observed owner on its actor, before even a cold writer can open.
// A target never grants permission; the operation must still be admissible.
func (h *handle) checkActionTarget(v *proto.ActionTarget) error {
	if v == nil {
		return nil
	}
	if v.BindingEpoch != h.routes.epoch || v.Phase != h.phase {
		return logicalUnavailable("stale_binding")
	}
	return nil
}
