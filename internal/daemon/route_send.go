package daemon

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// Opening a cold commands writer, compacting and clearing the native
// queue reserve the same control slot. Listing commands on an existing
// writer is a read, not a reservation. Stop fences either kind separately.
type controlPhase uint8

const (
	controlIdle controlPhase = iota
	controlOpening
	controlCompact
	controlWithdrawal
)

type routeControl struct {
	phase      controlPhase
	compact    *compactRequest
	withdrawal *nativeWithdrawal
}

func (c routeControl) opensWriter() bool {
	return c.phase == controlOpening
}

func (c routeControl) blocksControl() bool {
	return c.phase == controlOpening || c.phase == controlCompact
}

// routeDelivery owns in-flight dispatch, Mogu's pending input queue,
// ledger retry debt and isolated native-queue withdrawal tracking for one actor.
type routeDelivery struct {
	first           string // first operation reserved while publishing a new destination
	sending         *routeInput
	queue           InputQueue
	paused          bool
	pending         []proto.OperationStatus
	terminalDebt    *terminalDebt
	acceptedDebt    *acceptedDebt
	nativeQueue     nativeQueue
	preflightProbes atomic.Int32 // live background model probes launched on behalf of preflight inputs
	preflightWake   atomic.Bool  // pumpRoute waiting for an abandoned preflight probe to exit
}

// routeState composes one session actor's cohesive domain sub-states.
// Only controller (mutex), nativeMutation and aliased (atomic) are read off-actor.
// An operation keeps the submitted route and thinking, not a pointer to selection.
type routeState struct {
	sessionBinding
	routeSelection
	routeExecution
	routeDelivery
	routeHistory
	routeTrust
	routeDisplay
}

// A nil sending slot is empty. The actor owns the phase; the ledger state
// alone cannot grant a permit. Pending pre-send reads live in terminalDebt.
type dispatchPhase uint8

const (
	dispatchPreparing dispatchPhase = iota
	dispatchPermitted               // successful CAS, before handing the input to the writer
	dispatchAwaitReceipt
	dispatchRedirected // only the destination can now advance the operation
)

// preflightAttempt identifies one asynchronous preflight operation (writer open,
// LiveModels, or CheckNext) for a routeInput. Pointer identity isolates later
// preflights of the same operation even on the same writer and epoch.
type preflightAttempt struct {
	cancel context.CancelFunc
}

type routeInput struct {
	sender             *peer
	dispatch           dispatchPhase
	admitted           chan struct{} // Stop barrier, not evidence of acceptance
	op                 catalog.Operation
	member             catalog.NativeRef
	route              proto.ModelRoute
	v                  proto.SubmitParams
	publicInput        string // notification text excludes the history sent to a new destination
	bytes              int64
	handoffLeader      bool // first cross-instance send owing a Redirect reply to source actor
	selectionPublished bool // shared selection already published for this operation
	selectionVersion   uint64
	preflightBackoff   time.Duration
	preflight          *preflightAttempt // active read-only preflight or open attempt owned by this input
	reply              func(any, error)
}

func (j *routeInput) beginPreflight(parent context.Context) (*preflightAttempt, context.Context) {
	j.endPreflight()
	ctx, cancel := context.WithCancel(parent)
	a := &preflightAttempt{cancel: cancel}
	j.preflight = a
	return a, ctx
}

// beginOpenAttempt tracks an asynchronous writer open without attaching a
// context cancel, because the shared writer open must finish cleanly.
func (j *routeInput) beginOpenAttempt() *preflightAttempt {
	j.endPreflight()
	a := &preflightAttempt{}
	j.preflight = a
	return a
}

func (j *routeInput) endPreflight() {
	if a := j.preflight; a != nil {
		j.preflight = nil
		if a.cancel != nil {
			a.cancel()
		}
	}
}

// Only the actor may consume a pending reply. A queued input already
// answered on admission still publishes subsequent changes as events.
func (j *routeInput) respond(result any, err error) {
	if reply := j.reply; reply != nil {
		j.reply = nil
		reply(result, err)
	}
}

// submitInput admits a submission to the actor or returns its existing receipt.
func (h *handle) submitInput(p *peer, f sessionCall, reply func(any, error)) error {
	v := *f.submit
	if v.ExpectedSelectionVersion == nil || v.OperationID == "" || v.RouteID == "" || strings.TrimSpace(v.Text) == "" && len(v.Images) == 0 || v.Intent != "next" && v.Intent != "steer" && v.Intent != "followUp" {
		return problem(proto.CodeBadRequest, "invalid submit parameters")
	}
	for _, img := range v.Images {
		if !strings.HasPrefix(img.MimeType, "image/") || img.Data == "" {
			return problem(proto.CodeBadRequest, "invalid image")
		}
		if !driver.ValidImageData(img.Data, base64.StdEncoding) {
			return problem(proto.CodeBadRequest, "invalid image encoding")
		}
	}
	// Handle IDs are transient; they are excluded from the durable fingerprint.
	v.Session = ""
	raw := marshal(v)
	j := &routeInput{sender: p, v: v, publicInput: v.Text, bytes: int64(len(raw)), op: catalog.Operation{ID: v.OperationID, LogicalID: h.logicalID, Route: v.RouteID, Thinking: h.routes.thinking, Version: *v.ExpectedSelectionVersion, Intent: v.Intent, Kind: "submit"}, reply: reply}
	if v.LocalRoute {
		j.op.LocalRoute = true
		j.op.Thinking = v.Thinking
	}
	if prev, e := h.s.index.LookupSubmission(p.ctx, j.op, raw); e == nil {
		j.respond(statusOf(prev), nil)
		return nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	switch {
	case h.routes.hasDebt():
		return catalog.ErrUnresolved
	case h.routes.writeFenced():
		return logicalUnavailable("binding_closing")
	case h.routes.control.phase != controlIdle:
		return driver.ErrBusy
	case h.routes.mutating():
		return logicalUnavailable("settings_pending")
	case !v.LocalRoute && (*v.ExpectedSelectionVersion != h.routes.version || v.RouteID != h.routes.selected):
		return catalog.ErrSelectionConflict
	}
	if h.file != "" && h.routes.writer == nil {
		if err := h.s.index.CheckTail(p.ctx, h.logicalID); err != nil {
			return err
		}
	}
	if !validExecutionCWD(h.state.Cwd) {
		return logicalUnavailable("unlocated_cwd")
	}
	var e error
	j.member, e = h.routeMember(p)
	if e != nil {
		return e
	}
	j.route, e = h.resolveRoute(p.ctx, v.RouteID, j.op.Thinking)
	if e != nil {
		return e
	}
	if j.member.Instance != j.route.BackendID && (v.Intent != "next" || h.creation != nil && !h.routeAdmissionBusy() || !h.canTransfer(j)) {
		return logicalUnavailable("handoff_required")
	}
	if v.Speed != "" && (v.Intent != "next" || !slices.Contains(j.route.Speeds, v.Speed)) {
		return problem(proto.CodeBadRequest, "unsupported speed for this route or intent")
	}
	if len(v.Images) > 0 && !j.route.Images {
		return logicalUnavailable("unsupported_images")
	}
	inst, e := h.s.backends.Writer(j.member.Instance)
	if e != nil {
		return e
	}
	if v.Intent != "next" {
		if !h.activeIntentAvailable(v.RouteID, j.op.Thinking) {
			return logicalUnavailable("active_route_mismatch")
		}
		caps := inst.Capabilities
		if v.Intent == "steer" && !caps.Steer || v.Intent == "followUp" && !caps.FollowUp {
			return logicalUnavailable("unsupported_intent")
		}
	}
	return h.registerInput(p.ctx, j, raw)
}

func (h *handle) registerInput(ctx context.Context, j *routeInput, raw []byte) error {
	queued := j.op.Intent == "next" && h.nextMustQueue()
	j.op.State = "registered"
	if queued {
		if !h.routes.queue.reserve(j) {
			return logicalUnavailable("queue_limit")
		}
		j.op.State = "queued"
	}
	o, fresh, err := h.s.ledger.RegisterOperation(ctx, j.op, raw)
	if err != nil {
		// This actor found no such ID before admission. If the commit
		// succeeded despite the error, preserve the exact queued input for
		// explicit recovery. A readback never authorizes a native send.
		row, readErr := h.s.index.LookupSubmission(h.s.ctx, j.op, raw)
		if readErr != nil || row.LogicalID != j.op.LogicalID || row.State != j.op.State {
			if queued {
				h.routes.queue.release(j)
			}
			return err
		}
		if !queued {
			j.op, h.routes.sending = row, j
			h.routeNotWritten(j, "dispatch_fenced")
			return nil
		}
		o, h.routes.paused = row, true
	} else if !fresh {
		if queued {
			h.routes.queue.release(j)
		}
		j.respond(statusOf(o), nil)
		return nil
	}
	j.op = o
	if queued {
		h.routes.queue.appendReserved(j)
		h.notifyOperation(o)
		h.publish()
		j.respond(statusOf(o), nil)
		// If this input queued only behind an exiting preflight probe (no
		// backoff timer pending), arm the wakeup or dispatch immediately.
		if h.routes.preflightRetry == nil {
			h.pumpRoute()
		}
		return nil
	}
	if j.op.Intent == "next" {
		h.routes.paused = false
	}
	h.sendRoute(j)
	return nil
}

// A failed permit or requeue with unknown outcome can only resume its
// readback. Do not reenter preflight or repeat the CAS in the meantime.
func (d *routeDelivery) preparing(j *routeInput) bool {
	return j != nil && d.sending == j && j.dispatch == dispatchPreparing &&
		!d.terminalDebt.reading(j.op.ID)
}

func (d *routeDelivery) activePreflight(j *routeInput, a *preflightAttempt) bool {
	return d.preparing(j) && a != nil && j.preflight == a
}

// queuedHeadPreparing reports whether r.sending holds a queued same-instance
// next head still before the dispatch permit boundary (including while a
// replacement writer is opening). Until send_attempting, it remains owned by
// Mogu: cancellable without dispatching a native prompt and preserved on the
// paused queue if the writer closes while only reading.
func (r *routeState) queuedHeadPreparing() bool {
	j := r.sending
	return r.preparing(j) && j.op.Intent == "next" && j.op.State == "queued" &&
		!j.handoffLeader && j.reply == nil &&
		(j.route.BackendID == "" || j.route.BackendID == j.member.Instance) && !r.hasDebt() &&
		!r.mutating() && (r.writer == nil || r.writer.Source().Key == j.member.Key)
}

func (h *handle) cancelRoute(id string) (any, error) {
	if r := &h.routes; r.queuedHeadPreparing() && r.sending.op.ID == id {
		j := r.sending
		if err := h.advance(j, "cancelled", "", ""); err != nil {
			return nil, err
		}
		j.endPreflight()
		r.sending = nil
		r.queue.releaseHeld(j)
		if r.queue.len() == 0 {
			h.clearPreflightRetry()
		}
		h.publish()
		h.pumpRoute()
		return statusOf(j.op), nil
	}
	j := h.routes.queue.find(id)
	if j == nil {
		return nil, logicalUnavailable("already_dispatched")
	}
	if err := h.advance(j, "cancelled", "", ""); err != nil {
		return nil, err
	}
	h.routes.queue.remove(j)
	if h.routes.queue.len() == 0 {
		h.clearPreflightRetry()
	}
	h.publish()
	return statusOf(j.op), nil
}

func (h *handle) pumpRoute() {
	r := &h.routes
	if r.writeFenced() || r.hasDebt() || r.settle != nil ||
		r.paused || r.inFlight() || r.queue.len() == 0 || h.busy() {
		return
	}
	if r.preflightProbes.Load() > 0 {
		r.preflightWake.Store(true)
		if r.preflightProbes.Load() > 0 {
			return
		}
		r.preflightWake.Store(false)
	}
	h.sendRoute(r.queue.takeHead())
}

// A rejected start must not let a late frame borrow the next ACK.
// Steers share the accepted run; published settled frames await history.
func (r *routeState) discardUnacceptedDisplay() {
	if len(r.turns) != 0 || r.acceptedFor(r.writer, "") {
		return
	}
	r.unkeyedStarted = false
	if s := &r.stream; s.live != nil && (!s.ended() || !s.live.shown) {
		*s = routeStream{}
	}
}

func (h *handle) sendRoute(j *routeInput) {
	clear(h.routes.earlyEnd) // early evidence belongs only to this in-flight send
	h.routes.discardUnacceptedDisplay()
	h.routes.sending = j
	h.touch()
	h.publish()
	r, e := h.resolveRoute(h.s.ctx, j.op.Route, j.op.Thinking)
	if e != nil || !validExecutionCWD(h.state.Cwd) {
		h.routeNotWritten(j, "route_unavailable")
		return
	}
	if h.creation == nil {
		m, e := h.s.index.NativeRef(h.s.ctx, h.logicalID)
		if e != nil || !m.Present() || m.Availability != "available" {
			h.routeNotWritten(j, "binding_changed")
			return
		}
		// A draft may have acquired its permanent native ID since admission.
		j.member = m
	}
	if r.BackendID != j.member.Instance {
		h.proveTransfer(j, time.Now().Add(startTimeout), true)
		return
	}
	// A retryable preflight can still return this input to the queue.
	// Other writers publish settings even if opening subsequently fails.
	var policy driver.ExecutionPolicy
	if w := h.routes.writer; w != nil {
		policy = w.ExecutionPolicy()
	} else {
		instance, _ := h.s.backends.Lookup(j.member.Instance)
		policy = instance.ExecutionPolicy()
	}
	if !policy.DeferNextSelection && !h.selectDispatchRoute(j) {
		return
	}
	if h.routes.writer != nil {
		h.dispatchBound(j)
		return
	}
	if h.s.blockedRouteWriter(j.member.Instance, j.member.Key) {
		h.routeNotWritten(j, "cleanup_pending")
		return
	}
	openAttempt := j.beginOpenAttempt()
	h.openRouteWriter(j.member, func(err error) {
		if !h.routes.activePreflight(j, openAttempt) {
			if err != nil && h.routes.writer != nil {
				h.routes.paused = true
			}
			h.publish()
			h.pumpRoute()
			return
		}
		if err != nil {
			if h.routes.paused && h.routes.queuedHeadPreparing() && h.routes.writer == nil &&
				!writerIdentityLost(err) && !h.routes.writeFenced() &&
				(errors.Is(err, driver.ErrClosed) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
				h.requeueBeforeDispatch(j, "dispatch_paused")
				return
			}
			h.routeNotWritten(j, "writer_unavailable")
			return
		}
		if j.op.Intent == "next" && h.routes.paused {
			h.requeueBeforeDispatch(j, "dispatch_paused")
			return
		}
		h.dispatchBound(j)
	})
}

// Publish same-instance settings at most once per operation, after queueing. A
// cross-instance choice never changes the source session's selection, and
// resuming a paused input never overwrites a later explicit selection.
func (h *handle) selectDispatchRoute(j *routeInput) bool {
	if j.selectionPublished {
		return true
	}
	if j.v.LocalRoute && j.op.Intent == "next" {
		if h.routes.selected != j.op.Route || h.routes.thinking != j.op.Thinking {
			row, err := h.s.index.SelectRoute(h.s.ctx, h.logicalID, j.op.Route, j.op.Thinking, h.routes.version)
			if err != nil {
				h.routeNotWritten(j, "settings_unconfirmed")
				return false
			}
			h.setSelection(row)
			h.publish()
		}
		j.selectionPublished = true
		j.selectionVersion = h.routes.version
	}
	return true
}

func (h *handle) dispatchBound(j *routeInput) {
	w := h.routes.writer
	if w.Source().Key != j.member.Key {
		h.routeNotWritten(j, "binding_changed")
		return
	}
	_, unkeyed := h.routes.turns[""]
	target := h.routes.unkeyedSteerTarget()
	h.checkRouteModel(j, j.op.Thinking, func() {
		// A live model result fences the writer and epoch, not the run.
		if j.v.Intent != "next" && unkeyed && (target == "" || h.routes.unkeyedSteerTarget() != target) {
			h.routeNotWritten(j, "active_route_mismatch")
			return
		}
		if j.op.Intent == "next" && h.routes.paused {
			h.requeueBeforeDispatch(j, "dispatch_paused")
			return
		}
		if j.op.Intent != "next" || !w.ExecutionPolicy().DeferNextSelection {
			h.writeBound(j, w)
			return
		}
		h.checkBoundNext(j, w)
	})
}

func (h *handle) checkBoundNext(j *routeInput, w *execution.Session) {
	attempt, preflightCtx := j.beginPreflight(h.s.ctx)
	h.goWithTimeout(preflightCtx, startTimeout, func(ctx context.Context) {
		err := w.CheckNext(ctx)
		h.post(func() {
			r := &h.routes
			if !r.activePreflight(j, attempt) || !r.matchesWriter(w, w.Source().Epoch) {
				return
			}
			switch {
			case writerIdentityLost(err):
				h.routeNotWritten(j, "writer_unavailable")
				h.failRouteIdentity(w, nil)
			case errors.Is(err, driver.ErrClosed) && r.queuedHeadPreparing():
				// The read can report closure before stream EOF. Preserve
				// the paused head just as interruptRouteOperations does.
				r.paused = true
				h.requeueBeforeDispatch(j, "writer_closed")
			case r.paused && r.queuedHeadPreparing() && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)):
				h.requeueBeforeDispatch(j, "dispatch_paused")
			case err != nil && !errors.Is(err, driver.ErrBusy):
				h.routeNotWritten(j, "writer_unavailable")
			case err != nil || r.paused || h.busy():
				reason := "writer_busy"
				if r.paused {
					reason = "dispatch_paused"
				}
				h.requeueBeforeDispatch(j, reason)
			case h.selectDispatchRoute(j):
				h.writeBound(j, w)
			}
		})
	})
}

// The writer verifies the thinking level after applying the selected model.
func (h *handle) checkRouteModel(j *routeInput, thinking string, ready func()) {
	// A paused retry can resume with the same input on a new writer.
	w, epoch := h.routes.writer, h.routes.epoch
	if h.routes.sending != j || j.route.BackendID == "" {
		h.routeNotWritten(j, "route_unavailable")
		return
	}
	attempt, preflightCtx := j.beginPreflight(h.s.ctx)
	done := func(models proto.ModelsResult, e error) {
		if !h.routes.activePreflight(j, attempt) || !h.routes.matchesWriter(w, epoch) {
			return
		}
		if e != nil && h.routes.queuedHeadPreparing() && !writerIdentityLost(e) {
			switch {
			case errors.Is(e, driver.ErrClosed):
				h.routes.paused = true
				h.requeueBeforeDispatch(j, "writer_closed")
				return
			case h.routes.paused && (errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) || modelCheckReason(e, "") == "model_catalog_timeout"):
				h.requeueBeforeDispatch(j, "dispatch_paused")
				return
			}
		}
		checked, err := findInRoutes(models.Routes, j.op.Route, thinking)
		if e != nil || err != nil || checked.BackendID != j.member.Instance {
			h.routeNotWritten(j, modelCheckReason(e, "route_unavailable"))
			if writerIdentityLost(e) {
				h.failRouteIdentity(w, nil)
			}
			return
		}
		if j.v.Speed != "" && !slices.Contains(checked.Speeds, j.v.Speed) {
			h.routeNotWritten(j, "unsupported_speed")
			return
		}
		if len(j.v.Images) > 0 && !checked.Images {
			h.routeNotWritten(j, "unsupported_images")
			return
		}
		ready()
	}
	// Register preflight worker ownership synchronously on the actor BEFORE
	// spawning background work so concurrent cancellations cannot pile up probes.
	h.routes.preflightProbes.Add(1)
	doneProbe := sync.OnceFunc(func() {
		if h.routes.preflightProbes.Add(-1) == 0 && h.routes.preflightWake.Swap(false) {
			h.post(func() { h.pumpRoute() })
		}
	})
	h.fetchModelDirectoryCtx(preflightCtx, j.route.BackendID, doneProbe, nil, done)
}
func nativeInput(j *routeInput) driver.Input {
	in := driver.Input{Speed: j.v.Speed, OperationID: j.op.ID, Text: j.v.Text, Model: j.route.Model, Provider: j.route.Provider, Thinking: j.op.Thinking, Intent: j.v.Intent}
	for _, i := range j.v.Images {
		in.Images = append(in.Images, driver.Image{Data: i.Data, MIMEType: i.MimeType})
	}
	return in
}

func (h *handle) writeBound(j *routeInput, w *execution.Session) {
	if h.routes.writer != w || !h.routes.preparing(j) {
		return
	}
	in := nativeInput(j)
	if h.creation == nil && h.ownerCapabilities().RequireAppliedSelection {
		id, key, route, version := h.logicalID, j.member.Key, j.route.RouteID, h.routes.version
		if err := h.s.index.FenceSettings(h.s.ctx, id, key); err != nil {
			h.routeNotWritten(j, "binding_changed")
			return
		}
		h.routes.presentation.applied = false
		// An admitted input keeps its frozen settings, but cannot certify
		// a later choice. ConfirmSettings also checks the version at commit.
		current := j.v.LocalRoute && (!j.selectionPublished || j.selectionVersion == version) ||
			!j.v.LocalRoute && j.op.Version == version
		in.ConfirmSettings = func(ctx context.Context, thinking string) error {
			if !current {
				return nil
			}
			_, err := h.s.index.ConfirmSettings(ctx, id, key, route, thinking, version)
			if errors.Is(err, catalog.ErrSelectionConflict) {
				return nil
			}
			return err
		}
	}
	if !h.attemptRoute(j) {
		return
	}
	j.dispatch, j.admitted = dispatchAwaitReceipt, make(chan struct{})
	h.goWithTimeout(h.s.ctx, 2*time.Minute, func(ctx context.Context) {
		receipt, err := w.SendAdmitted(ctx, in, j.admitted)
		h.post(func() { h.finishBound(j, w, receipt, err) })
	})
}

func (h *handle) attemptRoute(j *routeInput) bool {
	if !h.routes.preparing(j) {
		return false
	}
	if err := h.advance(j, "send_attempting", "", ""); err != nil {
		h.dispatchWriteFailed(j, err)
	} else {
		j.endPreflight()
		h.routes.queue.releaseHeld(j)
		j.dispatch = dispatchPermitted
		h.beginRouteNotice(j)
		h.publish()
	}
	return j.dispatch == dispatchPermitted
}

// No native send has started. Read back the permit before deciding whether
// this input can return to the queue. Never treat a read as a send permit.
func (h *handle) dispatchWriteFailed(j *routeInput, cause error) {
	if !errors.Is(cause, catalog.ErrConflict) {
		h.readFailedTransition(j, readPermit, "dispatch_fenced")
		return
	}
	// A rejected CAS cannot claim someone else's permit. Only immediate
	// confirmation of our queued head can restore it.
	row, err := h.s.index.Operation(h.s.ctx, j.op.ID)
	if err != nil || !h.restoreReadback(j, row, h.routes.queue.isHeld(j)) {
		h.routeNotWritten(j, "dispatch_fenced")
	}
}

// Neither a failed preflight requeue nor a failed permit has touched the
// backend. Only retry the read while SQLite is unavailable. Keep the input
// on the actor and block later sends until its durable state is known.
func (h *handle) readFailedTransition(j *routeInput, kind terminalKind, reason string) {
	row, err := h.s.index.Operation(h.s.ctx, j.op.ID)
	if err != nil {
		h.routes.paused = true
		h.deferReceipt(j.op.ID, terminalWrite{kind: kind, reason: reason})
		h.publish()
		return
	}
	held := h.routes.queue.isHeld(j)
	reserved := kind == readRequeue || held
	if h.restoreReadback(j, row, reserved) {
		return
	}
	// A commit despite an I/O error supplies the CAS state for the
	// failure receipt, never a permit.
	if kind == readPermit && row.LogicalID == j.op.LogicalID && row.State == "send_attempting" {
		j.op = row
	}
	if kind == readRequeue && !held {
		h.routes.queue.release(j)
	}
	h.routeNotWritten(j, reason)
}

func (h *handle) restoreReadback(j *routeInput, row catalog.Operation, reserved bool) bool {
	if row.LogicalID != j.op.LogicalID || row.State != "queued" {
		return false
	}
	held := h.routes.queue.isHeld(j)
	// A handoff's first send still owes a reply to the source actor.
	if !held && !reserved && (j.op.State != "queued" || j.handoffLeader || j.reply != nil || !h.routes.queue.reserve(j)) {
		return false
	}
	j.endPreflight()
	j.op = row
	h.routes.sending = nil
	if held {
		h.routes.queue.restoreHeld(j)
	} else {
		h.routes.queue.restoreReserved(j)
	}
	h.routes.paused = true
	if reserved && !held {
		h.notifyOperation(row)
	}
	h.publish()
	j.respond(statusOf(row), nil)
	return true
}
