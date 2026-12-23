package daemon

import (
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// routeExecution owns active native turns, control-slot operations,
// settlement probes and transient send fences for one session actor.
type routeExecution struct {
	turns          map[string][]catalog.Operation
	earlyEnd       map[string]bool
	unkeyedStarted bool
	stopping       bool // transient send fence until StopChecked returns
	control        routeControl
	compactions    []compactRequest
	settle         *routeSettlement
	wasBusy        bool
	startedInput   string // last unkeyed steer/follow-up with a Started ACK
	preflightRetry *preflightRetry
	notice         *turnNotice
}

// Keep native work separate from receipt writes. A finished turn may
// still have a pending ledger update, and a queue can outlive the writer.
func (r *routeState) inFlight() bool {
	return r.stopping || r.control.phase != controlIdle || r.sending != nil || len(r.turns) > 0
}
func (r *routeState) hasWork() bool { return r.inFlight() || r.queue.len() > 0 }
func (d *routeDelivery) hasDebt() bool {
	return d.acceptedDebt != nil || d.terminalDebt != nil
}
func (r *routeState) awaitingReceipt() bool {
	return r.sending != nil || r.acceptedDebt != nil || r.control.phase == controlWithdrawal
}
func (d *routeDelivery) unresolved() bool {
	return slices.ContainsFunc(d.pending, func(o proto.OperationStatus) bool {
		return o.State == "unknown" || o.Reason == "terminal_unknown"
	})
}
func (d *routeDelivery) hasUnknown() bool {
	return d.unresolved() || slices.ContainsFunc(d.pending, func(o proto.OperationStatus) bool {
		return o.State == "create_unknown"
	})
}
func (r *routeState) ownerBlocked() bool {
	return r.writeFenced() || r.mutating() || r.hasDebt() || r.unresolved()
}

// mutationBlocked reports actor-local activity or fences that preclude idle
// release or starting a native deletion transaction.
func (h *handle) mutationBlocked() bool {
	r := &h.routes
	return h.retired || r.mutating() || r.writeFenced() || r.hasDebt() || r.hasWork() || h.busy()
}

// routeDisplayBusy derives the user-facing run/compaction busy flags without
// mutating actor state, shared by lifecycle cleanup and metadata projection.
func (h *handle) routeDisplayBusy() (routeBusy, turnCompact, stopped bool) {
	r := &h.routes
	turnCompact = r.control.phase == controlCompact && !r.control.compact.inPlace
	routeBusy = r.stopping || r.sending != nil || len(r.turns) != 0 || turnCompact
	if p := r.settle; p != nil && p.retained && !r.unkeyedStarted && p.next == nil {
		// Only the terminated run is idle. Its receipts still fence admission.
		stopped = true
		routeBusy = r.stopping || r.sending != nil || turnCompact
	}
	routeBusy = routeBusy || h.observingRun()
	return routeBusy, turnCompact, stopped
}

func (h *handle) routeAdmissionBusy() bool {
	return h.routes.inFlight() || h.dialogOrRunActive()
}

// nextMustQueue reports whether an incoming ordinary next submission must join
// the per-session FIFO instead of dispatching immediately.
func (h *handle) nextMustQueue() bool {
	return h.routeAdmissionBusy() || h.routes.settle != nil || h.routes.queue.len() > 0 || h.inflight > 0
}

// Without a turn ID the first accepted operation identifies the run even
// when more steers join it. A terminal run stays in turns until idle is proven.
func (r *routeState) unkeyedSteerTarget() string {
	ops := r.turns[""]
	if !r.stopping && !r.writeFenced() {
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
	if h.observingRun() || r.writer == nil || len(r.turns) == 0 ||
		r.control.phase != controlIdle || r.stopping || r.writeFenced() {
		return false
	}
	if r.writer.ExecutionPolicy().UnkeyedTurns && r.unkeyedSteerTarget() == "" {
		return false
	}
	return r.queue.len() == 0 && r.sending == nil && r.active == route && r.activeThinking == thinking
}

func (h *handle) routePresentation() (string, []string) {
	r := &h.routes
	if h.logicalID == "" {
		return "", nil
	}
	cache := &r.presentation
	if r.acceptedDebt != nil || r.hasUnknown() {
		return "unknown", nil
	}
	sw := ""
	switch {
	case r.sending != nil:
		sw = "dispatching"
		if r.sending.op.State != "send_attempting" {
			sw = "preparing"
		}
	case r.paused && r.queue.len() > 0:
		sw = "blocked"
	case r.queue.len() > 0:
		sw = "waiting"
	}

	if r.control.phase != controlIdle || r.writeFenced() || r.terminalDebt != nil || r.mutating() || !h.ownerAvailable() {
		return "blocked", nil
	}
	// Until this binding's checks complete, withhold intents without
	// asserting that a transient lookup is a blocked transfer.
	if cache.verdict == evidenceUnknown {
		return sw, nil
	}
	if cache.verdict == evidenceBlocked {
		return "blocked", nil
	}
	if r.selected == "" {
		return sw, nil
	}
	var intents []string
	source := h.source
	if h.creation != nil && h.phase == proto.PhaseLive {
		// A draft may be live before the first turn binds h.source. Use the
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
	extraCount, extraBytes := r.preflightHeadroom()
	if !h.nextMustQueue() || r.queue.hasRoomWithHeadroom(extraCount, extraBytes) {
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

type evidenceRead uint8

const (
	evidenceDirty evidenceRead = iota
	evidenceLoading
	evidenceInvalidated // drain the current read, then refresh
	evidenceCurrent
)

type evidenceVerdict uint8

const (
	evidenceUnknown evidenceVerdict = iota
	evidenceAllowed
	evidenceBlocked
)

type presentationCache struct {
	key     presentationKey
	read    evidenceRead
	verdict evidenceVerdict
	applied bool
	reads   uint64
}

// A routine refresh keeps the last verdict. A change of identity or an
// explicit revocation must also withhold it until the new read completes.
func (c *presentationCache) refresh() {
	switch c.read {
	case evidenceLoading, evidenceInvalidated:
		c.read = evidenceInvalidated
	default:
		c.read = evidenceDirty
	}
}

func (c *presentationCache) record(cwdOK, blocked, applied bool) {
	c.read, c.verdict, c.applied = evidenceCurrent, evidenceAllowed, applied
	if !cwdOK || blocked {
		c.verdict = evidenceBlocked
	}
}

func (s *Server) readPresentation(k presentationKey, requireProof bool) (ok, blocked, applied bool) {
	ok = validExecutionCWD(k.cwd)
	blocked = s.index.CheckTail(s.ctx, k.id) != nil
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
	r.presentation = presentationCache{key: k, reads: 1}
	r.presentation.record(ok, blocked, applied)
}

func (h *handle) schedulePresentationEvidence() {
	if h.logicalID == "" {
		return
	}
	c := &h.routes.presentation
	k := presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: h.routes.epoch}
	if c.key != k {
		c.key = k
		h.invalidateDelivery()
	}
	if c.read == evidenceDirty {
		c.read = evidenceLoading
		c.reads++
		requireProof := h.creation == nil && h.ownerCapabilities().RequireAppliedSelection
		h.ops.Go(func() {
			ok, blocked, applied := h.s.readPresentation(k, requireProof)
			h.post(func() {
				c.loaded(k, ok, blocked, applied)
				h.refreshPresentation()
			})
		})
	}
}

// Even an A -> B -> A change invalidates the sole outstanding read.
func (c *presentationCache) loaded(k presentationKey, ok, blocked, applied bool) {
	if c.read == evidenceInvalidated || c.key != k {
		c.read = evidenceDirty
	} else if c.read == evidenceLoading {
		c.record(ok, blocked, applied)
	}
}

func (h *handle) invalidateDelivery() {
	c := &h.routes.presentation
	c.refresh()
	c.verdict, c.applied = evidenceUnknown, false
}

// Private drafts have a verified writer, but no published member yet.
// The subscription projection restricts those actions to the creator.
func (h *handle) ownerAvailable() bool {
	return h.availability == "available" || h.creation != nil && h.routes.writer != nil && h.phase == proto.PhaseLive
}

type discoveryScoper interface {
	DiscoveryNamespace() string
}

func driverMatchesKey(i driver.Instance, key driver.NativeKey, requireScope bool) bool {
	if i.Kind != key.Kind || i.Driver == nil {
		return false
	}
	ns, scoped := i.Driver.(discoveryScoper)
	if scoped {
		return ns.DiscoveryNamespace() == key.Namespace
	}
	return !requireScope
}

func (h *handle) writerMatchesMember(m catalog.Member) bool {
	r := &h.routes
	w := r.writer
	return w != nil && w.Source() == (driver.Source{Key: m.Key, Epoch: r.epoch}) && cmp.Or(r.writerInstance, h.source) == m.Instance
}

func (h *handle) presentationWriterAvailable() bool {
	if h.routes.writer != nil {
		return true
	}
	m := h.nativeRef
	if m.Key.ID == "" || m.Availability != "available" {
		return false
	}
	i, e := h.s.backends.Writer(m.Instance)
	return e == nil && driverMatchesKey(i, m.Key, false)
}
