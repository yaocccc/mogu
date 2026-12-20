package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// Native actions belong to the history owner, not the model a tab has
// selected for a future turn. A draft has no published source yet.
func (h *handle) ownerCapabilities() driver.Capabilities {
	source := h.source
	if c := h.creation; c != nil {
		source = c.instance
	}
	if source == "" || h.s.backends == nil {
		return driver.Capabilities{}
	}
	i, err := h.s.backends.Writer(source)
	if err != nil {
		return driver.Capabilities{}
	}
	c := i.Capabilities
	if h.usesController() {
		if w := h.routes.writer; w != nil {
			return w.Actions(c)
		}
		_, fork := i.Driver.(driver.Forker)
		c.Fork = c.Fork && fork
	}
	return c
}

// Eligibility is computed from actor state and cached evidence only. It
// never starts a writer or probes the filesystem on a stream update.
func (h *handle) sessionActions(m proto.SessionMeta) proto.SessionActions {
	r := &h.routes
	c := &r.presentation
	live := h.phase == proto.PhaseLive
	draft := h.creation != nil
	if m.ReadOnly || h.logicalID == "" || !live && h.phase != proto.PhaseCold ||
		!c.ready || !c.cwdOK || r.deliveryBlocked || r.bindingClosing() || r.transition.Load() ||
		r.nativeMutationPending || r.hasDebt() || r.unresolved() || r.releasing != nil || h.retired ||
		draft && !live || !draft && h.availability != "available" || !h.usesController() && h.hidden {
		return proto.SessionActions{}
	}
	caps := h.ownerCapabilities()
	// A pending selection is not the setting of the native writer. Fork
	// and recording reads use the current history, never that selection.
	// SelectionApplied excludes hidden histories, even if the cached
	// certificate predates the hide. Other owners need no such certificate.
	settings := draft || !caps.RequireAppliedSelection || !h.hidden && c.applied && !r.hasWork()
	compact := caps.Compact && settings && !h.compactBusy()
	return proto.SessionActions{
		Fork:                caps.Fork && !draft && !h.hidden && r.sending == nil && r.compact == nil,
		Commands:            caps.Commands && settings && !r.openingCommands,
		Compact:             compact,
		CompactInstructions: compact && caps.CompactInstructions,
		Dequeue:             caps.Dequeue && live && !h.hidden && !r.stopping && !r.awaitingReceipt() && len(m.Steering)+len(m.FollowUp) > 0,
		WorkerTranscript:    caps.WorkerTranscript && live && !h.hidden,
	}
}

func (h *handle) compactBusy() bool {
	r := &h.routes
	return r.hasWork() || r.settle != nil || r.nativeMutationPending || h.busy() || len(r.questions) != 0
}

func checkCompact(c driver.Capabilities, v proto.CompactParams) error {
	if !c.Compact {
		return logicalUnavailable("read_only")
	}
	if v.Instructions != "" && !c.CompactInstructions {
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
	if v.SelectionVersion != h.routes.version {
		return logicalUnavailable("selection_conflict")
	}
	return nil
}
