package daemon

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// Keep native work separate from receipt writes. A finished turn may
// still have a pending ledger update, and a queue can outlive the writer.
func (r *routeState) inFlight() bool {
	return r.stopping || r.compact != nil || r.sending != nil || len(r.turns) > 0
}
func (r *routeState) hasWork() bool         { return r.inFlight() || len(r.queue) > 0 }
func (r *routeState) hasDebt() bool         { return r.acceptedDebt != nil || len(r.terminalDebt) > 0 }
func (r *routeState) awaitingReceipt() bool { return r.sending != nil || r.acceptedDebt != nil }
func (r *routeState) bindingClosing() bool {
	return r.closing != nil || r.piClosing != nil || r.cleanupFenced
}
func (r *routeState) unresolved() bool {
	return slices.ContainsFunc(r.pending, func(o proto.OperationStatus) bool {
		return o.State == "unknown" || o.Reason == "terminal_unknown"
	})
}

func (h *handle) logicalTransition() bool {
	j := h.routes.sending
	return h.routes.transition.Load() && j != nil && j.op.LogicalID == h.logicalID && h.logicalID != "" && h.creation == nil
}
func (h *handle) routeAdmissionBusy() bool {
	return h.routes.inFlight() || h.dialogOrRunActive()
}

// Pi has no turn ID. The first accepted operation identifies the run even
// when more steers join it. A terminal run stays in turns until idle is proven.
func (r *routeState) piSteerTarget() string {
	ops := r.turns[""]
	if len(ops) == 0 || r.settle != nil || r.stopping || r.bindingClosing() {
		return ""
	}
	return ops[0].ID
}

func (h *handle) activeIntentAvailable(route, thinking string) bool {
	r := &h.routes
	if r.writer != nil && r.writer.Source().Key.Kind == "pi" && r.piSteerTarget() == "" {
		return false
	}
	return !r.stopping && !r.piSettlement.stopped() && len(r.queue) == 0 && r.sending == nil && h.routeAdmissionBusy() && r.active == route && r.activeThinking == thinking
}

func (h *handle) routeCapabilities(i driver.Instance) driver.Capabilities {
	caps := i.Capabilities
	// Pi can retain a follow-up after abort. Only the primary Pi alias
	// can withdraw it with clear_queue and reconcile the queued receipt.
	if h.usesController() && i.Kind == "pi" {
		caps.FollowUp = false
	}
	return caps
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

	if r.compact != nil || r.bindingClosing() || r.checkpoint != nil || len(r.terminalDebt) > 0 || r.legacySetting || r.historyGap || h.usesController() && h.availability != "available" {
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
	if h.creation != nil && h.phase == proto.PhaseLive {
		// Pi can be live before the first turn binds h.source. Use the
		// reserved instance for presentation, just as routeMember does.
		source = h.creation.instance
	} else if h.timelineMembers != nil && r.writer == nil {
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
	if !h.routeAdmissionBusy() && len(r.queue) == 0 || len(r.queue) < maxQueuedInputs && r.queueBytes < sessionQueueBytes && h.s.queueMemory.Load() < serverQueueBytes {
		intents = append(intents, "next")
	}
	if h.activeIntentAvailable(r.selected, r.thinking) {
		if i, e := h.s.backends.Writer(source); e == nil {
			caps := h.routeCapabilities(i)
			if caps.Steer {
				intents = append(intents, "steer")
			}
			if caps.FollowUp {
				intents = append(intents, "followUp")
			}
		}
	}
	return sw, intents
}

// Presentation is advisory. Never consult the filesystem or the delivery ledger
// on a stream patch. Dispatch still performs its own authorization checks.
type presentationKey struct {
	id, cwd string
	epoch   uint64
}
type presentationCache struct {
	key                   presentationKey
	ready, loading, cwdOK bool
	reads                 uint64
}

func (h *handle) presentationEvidence() *presentationCache {
	r := &h.routes
	c := &r.presentation
	k := presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: r.epoch}
	if c.key != k {
		c.key = k
		c.ready = false
		r.deliveryChecked = false
	}
	if !c.loading && !r.deliveryChecked && k.id != "" {
		r.deliveryChecked = true
		c.loading = true
		c.reads++
		h.ops.Go(func() {
			ok := validExecutionCWD(k.cwd)
			blocked := h.s.index.CheckDelivery(h.s.ctx, k.id) != nil
			h.post(func() {
				h.loadedEvidence(k, ok, blocked)
				h.publish()
			})
		})
	}
	return c
}

// A read started before invalidateDelivery is dropped: invalidation leaves
// deliveryChecked false, and no new read starts while one is loading.
func (h *handle) loadedEvidence(k presentationKey, ok, blocked bool) {
	r := &h.routes
	c := &r.presentation
	c.loading = false
	if c.key == k && r.deliveryChecked {
		c.ready, c.cwdOK, r.deliveryBlocked = true, ok, blocked
	}
}

// A recorded client create result changes CheckDelivery. Withhold both the
// old blocked state and intents until a fresh read completes.
func (h *handle) invalidateDelivery() {
	h.routes.deliveryChecked = false
	h.routes.presentation.ready = false
}

// A timeline reader has no coldMember. Its verified open segment identifies
// the owning instance; a reader alias must not imply write authority.
func (h *handle) presentationMember() catalog.Member {
	if h.timelineMembers != nil {
		for _, m := range h.timelineMembership() {
			if m.Key == h.routes.displayKey {
				return m
			}
		}
		return catalog.Member{}
	}
	return h.coldMember
}
func (h *handle) presentationWriterAvailable() bool {
	if h.routes.writer != nil || h.routes.membership.Load() != nil {
		return true
	}
	m := h.presentationMember()
	if m.Key.ID == "" || m.Availability != "available" {
		return false
	}
	i, e := h.s.backends.Writer(m.Instance)
	if e != nil || i.Kind != m.Key.Kind {
		return false
	}
	if d, ok := i.Driver.(interface{ DiscoveryNamespace() string }); ok && d.DiscoveryNamespace() != m.Key.Namespace {
		return false
	}
	return true
}
