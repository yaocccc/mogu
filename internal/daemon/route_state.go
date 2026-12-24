package daemon

import (
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// routeExecution owns active native turns, control-slot operations,
// settlement probes and transient send fences for one session actor.
type routeExecution struct {
	turns          map[string][]catalog.Operation
	earlyEnd       map[string]driver.TurnOutcome
	unkeyedStarted bool
	stopping       bool // transient send fence until StopChecked returns
	control        routeControl
	settle         *routeSettlement
	wasBusy        bool
	preflightRetry *preflightRetry
	notice         *turnNotice
}

// activeRequestOp returns the operation ID of an in-flight request-terminal
// prompt on w once it has crossed the dispatch permit boundary.
func (r *routeState) activeRequestOp(w *execution.Session) string {
	if w == nil || r.writer != w || !w.CanStartRequest() || r.sending == nil {
		return ""
	}
	if r.sending.dispatch != dispatchAwaitReceipt && r.sending.dispatch != dispatchAwaitRequest {
		return ""
	}
	return r.sending.op.ID
}

// Keep native work separate from receipt writes. A finished turn may
// still have a pending ledger update, and a queue can outlive the writer.
func (r *routeState) inFlight() bool {
	return r.stopping || r.control.phase != controlIdle || r.sending != nil || r.opening != "" || len(r.turns) > 0
}
func (r *routeState) hasWork() bool { return r.inFlight() || r.queue.len() > 0 }
func (d *routeDelivery) hasDebt() bool {
	return d.acceptedDebt != nil || d.terminalDebt != nil
}
func (r *routeState) awaitingReceipt() bool {
	return r.sending != nil || r.acceptedDebt != nil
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
func (h *handle) routeDisplayBusy() (routeBusy, compacting bool) {
	r := &h.routes
	compacting = r.control.phase == controlCompact
	return r.stopping || r.sending != nil || len(r.turns) != 0 || compacting || h.observingRun(), compacting
}

func (h *handle) routeAdmissionBusy() bool {
	return h.routes.inFlight() || h.dialogOrRunActive()
}

// nextMustQueue reports whether an incoming ordinary next submission must join
// the per-session FIFO instead of dispatching immediately.
func (h *handle) nextMustQueue() bool {
	return h.routeAdmissionBusy() || h.routes.settle != nil || h.routes.preflightProbes.Load() > 0 || h.routes.queue.len() > 0 || h.inflight > 0
}

// Steering requires one identified native turn. Never start a writer or
// reinterpret an unkeyed prompt as an in-turn operation.
func (h *handle) steerTurn() string {
	r := &h.routes
	if r.writer == nil || len(r.turns) != 1 || r.active == "" || r.settle != nil ||
		r.control.phase != controlIdle || r.stopping || r.writeFenced() || h.observingRun() {
		return ""
	}
	for turn := range r.turns {
		return turn
	}
	return ""
}

func (h *handle) canSteer() bool {
	return h.routes.sending == nil && h.routes.queue.len() == 0 && h.steerTurn() != ""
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
	// asserting that a transient lookup is blocked.
	if cache.verdict == evidenceUnknown {
		return sw, nil
	}
	if cache.verdict == evidenceBlocked {
		return "blocked", nil
	}
	source := h.ownerInstance()
	if source == "" || h.s.backends == nil {
		return sw, nil
	}
	owner, err := h.s.backends.Writer(source)
	if err != nil {
		return "blocked", nil
	}
	var intents []string
	if !h.nextMustQueue() || r.queue.hasRoom() {
		intents = append(intents, "next")
	}
	if owner.Capabilities.Steer && h.canSteer() {
		intents = append(intents, "steer")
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
		ref, err := s.index.NativeRef(s.ctx, k.id)
		applied = err == nil && ref.Present() && s.index.SettingsVerified(s.ctx, k.id, ref.Key)
	}
	return
}

// A cold open already runs outside the actor. Deliver its initial actions
// with the first revision, not in the middle of a windowed transcript read.
func (h *handle) primePresentation() {
	r := &h.routes
	k := presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: r.epoch}
	ok, blocked, applied := h.s.readPresentation(k, h.ownerCapabilities().RequireVerifiedSettings)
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
		requireProof := h.creation == nil && h.ownerCapabilities().RequireVerifiedSettings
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

func driverMatchesKey(i driver.Instance, key driver.NativeKey) bool {
	if i.Kind != key.Kind || i.Driver == nil {
		return false
	}
	ns := i.Driver.Namespace()
	return ns != "" && ns == key.Namespace
}

func (h *handle) writerMatchesRef(ref catalog.NativeRef) bool {
	r := &h.routes
	w := r.writer
	return w != nil && w.Source() == (driver.Source{Key: ref.Key, Epoch: r.epoch}) && cmp.Or(r.writerInstance, h.source) == ref.Instance
}

func (h *handle) presentationWriterAvailable() bool {
	if h.routes.writer != nil {
		return true
	}
	ref := h.nativeRef
	if !ref.Present() || ref.Availability != "available" {
		return false
	}
	i, e := h.s.backends.Writer(ref.Instance)
	return e == nil && driverMatchesKey(i, ref.Key)
}
