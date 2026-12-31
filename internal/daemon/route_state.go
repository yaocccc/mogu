package daemon

import (
	"cmp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// pendingInputRecovery pins an acknowledged stop that left unprocessed input
// in a writer queue, so a later matching stop can recover or clear it without
// issuing a duplicate native abort or bypassing epoch/operation checks.
type pendingInputRecovery struct {
	writer    *execution.Session
	epoch     uint64
	operation string
	turnSeq   uint64
}

// routeExecution owns active native turns, control-slot operations,
// settlement probes and transient send fences for one session actor.
type routeExecution struct {
	turns           map[string][]catalog.Operation
	earlyEnd        map[string]driver.TurnOutcome
	unkeyedStarted  bool
	beforePrompt    bool   // ignore an independent run observed before the prompt write
	turnSeq         uint64 // last lifecycle edge processed for the watched writer
	lastStartSeq    uint64 // detects a new run even if it also ended during Stop
	requestSeq      uint64 // applied event prefix for a request-terminal writer
	stopping        bool   // transient send fence until StopChecked returns
	stopOperation   string // primary operation while Stop is pending or unanswered
	interrupted     bool   // stopOperation was interrupted before the Stop reply
	control         routeControl
	settle          *routeSettlement
	delegatedSteers map[string]bool       // parent steers dispatched during the active primary turn
	pendingRecovery *pendingInputRecovery // acknowledged stop left unrecovered pending input
	notice          *turnNotice
	delegateOrigin  int64         // caller time for explicit replies, including accepted parent steers
	wakeOperation   string        // retain the primary wake through native settlement
	wakeLookup      bool          // a report is discovering its route before registration
	wakeReady       chan struct{} // broadcast on the next admission opportunity
}

// runningInputOp returns the root operation of a native execution that can
// receive another prompt, including an unkeyed native turn.
func (r *routeState) runningInputOp() catalog.Operation {
	if r.writer == nil || r.settle != nil || r.stopping || r.pendingRecovery != nil {
		return catalog.Operation{}
	}
	if len(r.requests) != 0 {
		return r.requests[0].op
	}
	if len(r.turns) == 1 {
		for _, ops := range r.turns {
			if len(ops) != 0 {
				return ops[0]
			}
		}
	}
	return catalog.Operation{}
}

// runningInput identifies a native execution that can receive another
// prompt. Use its root operation ID even for an unkeyed native turn.
func (r *routeState) runningInput() string {
	return r.runningInputOp().ID
}

func (r *routeState) hasRequest(op string) bool {
	return op != "" && (r.sending != nil && r.sending.dispatch == dispatchAwaitReceipt && r.sending.op.ID == op ||
		slices.ContainsFunc(r.requests, func(j *routeInput) bool { return j.op.ID == op }))
}

// Native work and outstanding receipt writes are separate fences.
func (r *routeState) inFlight() bool {
	return r.stopping || r.control.phase != controlIdle || r.sending != nil || r.opening != "" || len(r.turns) > 0 || len(r.requests) > 0
}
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
	return h.retired || r.mutating() || r.writeFenced() || r.hasDebt() || r.inFlight() || h.busy()
}

// routeDisplayBusy derives the user-facing run/compaction busy flags without
// mutating actor state, shared by lifecycle cleanup and metadata projection.
func (h *handle) routeDisplayBusy() (routeBusy, compacting bool) {
	r := &h.routes
	compacting = r.control.phase == controlCompact
	return r.stopping || r.sending != nil || len(r.turns) != 0 || len(r.requests) != 0 || compacting || h.observingRun(), compacting
}

func (h *handle) routeAdmissionBusy() bool {
	return h.routes.inFlight() || h.dialogOrRunActive()
}

func (h *handle) routePresentation() string {
	r := &h.routes
	if h.logicalID == "" {
		return ""
	}
	if r.acceptedDebt != nil || r.hasUnknown() {
		return "unknown"
	}
	if r.control.phase != controlIdle || r.writeFenced() || r.terminalDebt != nil || r.mutating() || !h.ownerAvailable() || r.presentation.verdict == evidenceBlocked {
		return "blocked"
	}
	if r.sending != nil {
		if r.sending.op.State != "send_attempting" {
			return "preparing"
		}
		return "dispatching"
	}
	return ""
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
