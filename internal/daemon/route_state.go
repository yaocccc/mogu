package daemon

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

// Keep native work separate from receipt writes. A finished turn may
// still have a pending ledger update, and a queue can outlive the writer.
func (r *routeState) inFlight() bool {
	return r.stopping || r.withdrawal != nil || r.compact != nil || r.openingCommands || r.sending != nil || len(r.turns) > 0
}
func (r *routeState) hasWork() bool { return r.inFlight() || len(r.queue) > 0 }
func (r *routeState) hasDebt() bool { return r.acceptedDebt != nil || r.terminalDebt != nil }
func (r *routeState) awaitingReceipt() bool {
	return r.sending != nil || r.acceptedDebt != nil || r.withdrawal != nil
}
func (r *routeState) bindingClosing() bool {
	return r.closing != nil || r.piClosing != nil || r.cleanupFenced
}
func (r *routeState) unresolved() bool {
	return slices.ContainsFunc(r.pending, func(o proto.OperationStatus) bool {
		return o.State == "unknown" || o.Reason == "terminal_unknown"
	})
}

func (h *handle) routeAdmissionBusy() bool {
	return h.routes.inFlight() || h.dialogOrRunActive()
}

// Pi has no turn ID. The first accepted operation identifies the run even
// when more steers join it. A terminal run stays in turns until idle is proven.
func (r *routeState) piSteerTarget() string {
	ops := r.turns[""]
	if !r.stopping && !r.bindingClosing() {
		for _, op := range ops {
			if !r.endedOperation(op.ID) {
				return op.ID
			}
		}
	}
	return ""
}

func (h *handle) activeIntentAvailable(route, thinking string) bool {
	r := &h.routes
	if r.writer != nil && r.writer.Source().Key.Kind == "pi" && r.piSteerTarget() == "" {
		return false
	}
	return r.withdrawal == nil && !r.stopping && !r.piSettlement.stopped() && len(r.queue) == 0 && r.sending == nil && h.routeAdmissionBusy() && r.active == route && r.activeThinking == thinking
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

	if r.compact != nil || r.openingCommands || r.withdrawal != nil || r.bindingClosing() || r.terminalDebt != nil || r.nativeMutationPending || h.usesController() && !h.ownerAvailable() {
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
	}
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
	if !h.routeAdmissionBusy() && len(r.queue) == 0 || r.fitsQueue(1, 1) && h.s.queueMemory.Load() < serverQueueBytes {
		intents = append(intents, "next")
	}
	if h.activeIntentAvailable(r.selected, r.thinking) {
		if i, e := h.s.backends.Writer(source); e == nil {
			caps := i.Capabilities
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
	applied               bool
	reads                 uint64
}

func (s *Server) readPresentation(k presentationKey, requireProof bool) (ok, blocked, applied bool) {
	ok = validExecutionCWD(k.cwd)
	blocked = s.index.CheckDelivery(s.ctx, k.id) != nil
	if requireProof && !blocked {
		member, err := s.index.CurrentMember(s.ctx, k.id)
		applied = err == nil && s.index.SelectionApplied(s.ctx, k.id, member.Key)
	}
	return
}

// A cold open already runs outside the actor. Deliver its initial actions
// with the first revision, not in the middle of a windowed transcript read.
func (h *handle) primePresentation() {
	r := &h.routes
	k := presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: r.epoch}
	ok, blocked, applied := h.s.readPresentation(k, h.ownerCapabilities().RequireAppliedSelection)
	r.deliveryChecked, r.deliveryBlocked = true, blocked
	r.presentation = presentationCache{key: k, ready: true, cwdOK: ok, applied: applied, reads: 1}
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
		requireProof := h.creation == nil && h.ownerCapabilities().RequireAppliedSelection
		h.ops.Go(func() {
			ok, blocked, applied := h.s.readPresentation(k, requireProof)
			h.post(func() {
				if c.key == k && r.deliveryChecked {
					c.applied = applied
				}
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

// Private drafts have a verified writer, but no published member yet.
// The subscription projection restricts those actions to the creator.
func (h *handle) ownerAvailable() bool {
	return h.availability == "available" || h.creation != nil && h.routes.writer != nil && h.phase == proto.PhaseLive
}

func (h *handle) presentationWriterAvailable() bool {
	if h.routes.writer != nil {
		return true
	}
	m := h.coldMember
	if m.Key.ID == "" || m.Availability != "available" {
		return false
	}
	i, e := h.s.backends.Writer(m.Instance)
	if e != nil || i.Kind != m.Key.Kind {
		return false
	}
	d, scoped := i.Driver.(interface{ DiscoveryNamespace() string })
	return !scoped || d.DiscoveryNamespace() == m.Key.Namespace
}
