package daemon

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// Opening a cold commands writer and compacting reserve the same slot.
// Listing commands on an existing writer is a read, not a reservation.
type controlPhase uint8

const (
	controlIdle controlPhase = iota
	controlOpening
	controlCompact
)

type routeControl struct {
	phase   controlPhase
	compact *compactRequest
}

// routeDelivery owns dispatch, active native requests and ledger retries for one actor.
type routeDelivery struct {
	sending      *routeInput
	requests     []*routeInput // written requests awaiting independent terminal RPC results
	pending      []proto.OperationStatus
	terminalDebt *terminalDebt
	acceptedDebt *acceptedDebt
}

// routeState composes one session actor's cohesive domain sub-states.
// Only controller (mutex) and nativeMutation (atomic) are read off-actor.
type routeState struct {
	sessionBinding
	routeModels
	routeExecution
	routeDelivery
	routeHistory
	routeTrust
	routeDisplay
	handoffCancel context.CancelFunc
}

// A nil sending slot is empty. The actor tracks preflight on routeInput.
// After an uncertain send_attempting CAS, terminalDebt can retry the
// readback, but reading the ledger never grants a write permit.
type dispatchPhase uint8

const (
	dispatchPreparing dispatchPhase = iota
	dispatchAwaitReceipt
	dispatchAwaitRequest // request-terminal prompt written; awaiting terminal verdict
	dispatchInterrupted  // admission fence only; the ledger retry owns the operation
)

// preflightAttempt identifies one asynchronous preflight operation (writer open,
// LiveModels, or CheckNext) for a routeInput. Pointer identity isolates later
// preflights of the same operation even on the same writer and epoch.
type preflightAttempt struct {
	cancel context.CancelFunc
}

type routeInput struct {
	dispatch               dispatchPhase
	stableTurn             *string                // HistoryStable overtook this dispatch's ACK
	result                 *driver.RequestOutcome // terminal callback ahead of writer events
	admitted               chan struct{}          // Stop barrier, not evidence of acceptance
	op                     catalog.Operation
	member                 catalog.NativeRef
	route                  proto.ModelRoute
	v                      proto.SubmitParams
	preflight              *preflightAttempt // active read-only preflight or open attempt owned by this input
	wakeAfter, delegatedAt int64
	reply                  func(any, error)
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

// Only the actor may consume a pending reply.
func (j *routeInput) respond(result any, err error) {
	if reply := j.reply; reply != nil {
		j.reply = nil
		// Only local delegated submissions need the recorded intent, including on replay.
		if op, ok := result.(catalog.Operation); ok && !op.Delegated {
			result = statusOf(op)
		}
		reply(result, err)
	}
}

// submitInput admits a submission to the actor or returns its existing receipt.
func (h *handle) submitInput(p *peer, f sessionCall, reply func(any, error)) error {
	v := *f.submit
	if v.OperationID == "" || v.RouteID == "" || strings.TrimSpace(v.Text) == "" && len(v.Images) == 0 {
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
	if f.wakeAfter != 0 {
		// A public submission cannot replay a private report, even with
		// identical operation, route and input. Keep existing public digests.
		raw = append([]byte("report\x00"), raw...)
	}
	j := &routeInput{v: v, reply: reply, wakeAfter: f.wakeAfter, delegatedAt: f.delegatedAt,
		op: catalog.Operation{Delegated: f.delegatedAt != 0, ID: v.OperationID, LogicalID: h.logicalID, Route: v.RouteID, Thinking: v.Thinking, Intent: "next", Kind: "submit"},
	}
	if prev, e := h.s.index.LookupSubmission(p.ctx, j.op, raw); e == nil {
		j.respond(prev, nil)
		return nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	switch {
	case h.routes.writeFenced():
		return logicalUnavailable("binding_closing")
	case h.routes.hasDebt():
		return catalog.ErrUnresolved
	// A live command listing pins the writer for cleanup, but unlike opening
	// a cold writer it need not block submission or preflight.
	case h.inputBusy():
		return driver.ErrBusy
	case h.routes.mutating():
		return logicalUnavailable("settings_pending")
	}
	if owner := h.ownerInstance(); owner != "" && h.s.scanner != nil {
		if inst := h.s.scanner.RouteInstance(v.RouteID); inst != "" && inst != owner {
			return logicalUnavailable(proto.HandoffRequired)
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
	inst, e := h.s.backends.Writer(j.member.Instance)
	if e != nil {
		return e
	}
	// Select the native operation only after the idempotency lookup. An
	// already delivered operation may be replayed when the writer is idle.
	if root := h.routes.runningInputOp(); root.ID != "" {
		// Parents can steer only their own primary dispatch, never an independent request.
		if j.op.Delegated && (h.delegatedBy == "" || p.delegateParent != h.delegatedBy ||
			len(h.routes.requests) != 0 || !root.Delegated || root.Intent != "next") {
			return driver.ErrBusy
		}
		// Steering skips idle preflight. Never inject again after a lost receipt.
		if h.routes.verifyIdle || !inst.Capabilities.Steer || len(h.routes.requests) > 1 {
			return driver.ErrBusy
		}
		if v.RouteID != h.routes.active || v.Thinking != h.routes.activeThinking {
			return logicalUnavailable("active_route_mismatch")
		}
		j.op.Intent = "steer"
		j.v.Speed = "" // An active turn inherits its original settings.
	} else if h.routes.inFlight() {
		return driver.ErrBusy
	}
	j.route, e = h.resolveRoute(p.ctx, v.RouteID, j.op.Thinking)
	if e != nil {
		return e
	}
	if j.member.Instance != j.route.BackendID {
		return logicalUnavailable(proto.HandoffRequired)
	}
	if j.v.Speed != "" && !slices.Contains(j.route.Speeds, j.v.Speed) {
		return problem(proto.CodeBadRequest, "unsupported speed for this route")
	}
	if len(v.Images) > 0 && !j.route.Images {
		return logicalUnavailable("unsupported_images")
	}
	return h.registerInput(p.ctx, j, raw)
}

func (h *handle) registerInput(ctx context.Context, j *routeInput, raw []byte) error {
	j.op.State = "registered"
	o, fresh, err := h.s.ledger.RegisterOperation(ctx, j.op, raw)
	if err != nil {
		// Readback after a lost commit never authorizes a native send.
		row, readErr := h.s.index.LookupSubmission(h.s.ctx, j.op, raw)
		if readErr != nil || row.LogicalID != j.op.LogicalID || row.State != j.op.State {
			return err
		}
		j.op, h.routes.sending = row, j
		h.routeNotWritten(j, "dispatch_fenced")
		return nil
	}
	if !fresh {
		j.respond(o, nil)
		return nil
	}
	j.op = o
	// Registration puts an archived child back in filtered task lists,
	// even if the writer exits before it can acknowledge the submission.
	if h.hidden && h.delegatedBy != "" {
		h.s.notifyIndexedSessions()
	}
	h.sendRoute(j)
	return nil
}

// A failed permit with unknown outcome can only resume its
// readback. Do not reenter preflight or repeat the CAS in the meantime.
func (d *routeDelivery) preparing(j *routeInput) bool {
	return j != nil && d.sending == j && j.dispatch == dispatchPreparing &&
		!d.terminalDebt.pending(j.op.ID, readPermit)
}

func (d *routeDelivery) activePreflight(j *routeInput, a *preflightAttempt) bool {
	return d.preparing(j) && a != nil && j.preflight == a
}

// A rejected start must not let a late frame borrow the next ACK.
// Steers share the accepted run; published settled frames await history.
func (r *routeState) discardUnacceptedDisplay() {
	if len(r.turns) != 0 || len(r.requests) != 0 || r.acceptedFor(r.writer, "") {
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
	// Registration and dispatch are synchronous on the actor. Reuse the
	// admitted route and native reference; verify the actual writer below.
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
			return
		}
		if err != nil {
			h.routeNotWritten(j, "writer_unavailable")
			return
		}
		h.dispatchBound(j)
	})
}

func (h *handle) dispatchBound(j *routeInput) {
	if !h.writerMatchesRef(j.member) {
		h.routeNotWritten(j, "binding_changed")
		return
	}
	w := h.routes.writer
	// An active turn always has a writer. Nothing can change the admitted
	// turn on the actor before this write; do not probe the busy backend.
	if j.op.Intent == "steer" {
		h.writeBound(j, w)
		return
	}
	h.checkRouteModel(j, w)
}

func (h *handle) checkBoundNext(j *routeInput, w *execution.Session) {
	verifyIdle := h.routes.verifyIdle
	attempt, preflightCtx := j.beginPreflight(h.s.ctx)
	h.goWithTimeout(preflightCtx, startTimeout, func(ctx context.Context) {
		err := w.CheckNext(ctx)
		if err == nil && verifyIdle {
			var idle bool
			idle, err = w.ConfirmIdle(ctx)
			if err == nil && !idle {
				err = driver.ErrBusy
			}
		}
		h.post(func() {
			r := &h.routes
			if !r.activePreflight(j, attempt) || !r.matchesWriter(w, w.Source().Epoch) {
				return
			}
			switch {
			case writerIdentityLost(err):
				h.routeNotWritten(j, "writer_unavailable")
				h.failRouteIdentity(w, nil)
			case err != nil && !errors.Is(err, driver.ErrBusy):
				h.routeNotWritten(j, "writer_unavailable")
			case err != nil || h.dialogOrRunActive() || r.stopping:
				h.routeNotWritten(j, "writer_busy")
			default:
				r.verifyIdle = false
				h.writeBound(j, w)
			}
		})
	})
}

func (h *handle) checkRouteModel(j *routeInput, w *execution.Session) {
	epoch := h.routes.epoch
	attempt, preflightCtx := j.beginPreflight(h.s.ctx)
	done := func(models proto.ModelsResult, probeErr error) {
		if !h.routes.activePreflight(j, attempt) || !h.routes.matchesWriter(w, epoch) {
			return
		}
		checked, err := findInRoutes(models.Routes, j.op.Route, j.op.Thinking)
		if probeErr != nil || checked.BackendID != j.member.Instance {
			h.routeNotWritten(j, routeReason(probeErr, "route_unavailable"))
			if writerIdentityLost(probeErr) {
				h.failRouteIdentity(w, nil)
			}
			return
		}
		if err != nil {
			h.routeNotWritten(j, routeReason(err, "route_unavailable"))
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
		j.route = checked
		h.routes.runModel = checked
		h.checkBoundNext(j, w)
	}
	h.fetchModelDirectory(preflightCtx, j.route.BackendID, nil, done)
}
func nativeInput(j *routeInput) driver.Input {
	in := driver.Input{Speed: j.v.Speed, OperationID: j.op.ID, Text: j.v.Text, Model: j.route.Model, Provider: j.route.Provider, Thinking: j.op.Thinking, Intent: j.op.Intent}
	for _, i := range j.v.Images {
		in.Images = append(in.Images, driver.Image{Data: i.Data, MIMEType: i.MimeType})
	}
	return in
}

func (h *handle) writeBound(j *routeInput, w *execution.Session) {
	if h.routes.writer != w || !h.routes.preparing(j) {
		return
	}
	if h.wakeStopped(j.wakeAfter) {
		h.routeNotWritten(j, "interrupted")
		return
	}
	in := nativeInput(j)
	if j.op.Intent == "next" && h.creation == nil && h.ownerCapabilities().RequireVerifiedSettings {
		id, key, route := h.logicalID, j.member.Key, j.op.Route
		// Fence before any setter. Only the driver's checked readback can
		// certify the actual level, including when no override was requested.
		h.invalidateDelivery()
		if err := h.s.index.FenceSettings(h.s.ctx, id, key); err != nil {
			h.routeNotWritten(j, "binding_changed")
			return
		}
		in.ConfirmSettings = func(ctx context.Context, thinking string) error {
			return h.s.index.ConfirmSettings(ctx, id, key, route, thinking)
		}
	}
	// Only a successful registered → send_attempting CAS grants a write.
	// Neither reading that state back nor retrying a receipt grants one.
	if err := h.advance(j, "send_attempting", "", ""); err != nil {
		h.dispatchWriteFailed(j, err)
		return
	}
	j.endPreflight()
	j.dispatch, j.admitted = dispatchAwaitReceipt, make(chan struct{})
	h.routes.users.dispatch(w, j.op, h.routes.stableN)
	if j.wakeAfter != 0 {
		maputil.Put(&h.quiet.reports, j.op.ID, true)
	}
	if j.op.Delegated && j.op.Intent == "steer" {
		maputil.Put(&h.routes.delegatedSteers, j.op.ID, true)
	}
	h.beginRouteNotice(j)
	j.v = proto.SubmitParams{} // The driver input now owns the payload; receipt handling needs only metadata.
	h.publish()
	if w.CanStartRequest() {
		h.goWithTimeout(h.s.ctx, 30*time.Second, func(ctx context.Context) {
			sub, err := w.StartRequestAdmitted(ctx, in, j.admitted)
			h.post(func() { h.handleRequestStarted(j, w, sub, err) })
		})
		return
	}
	h.goWithTimeout(h.s.ctx, 2*time.Minute, func(ctx context.Context) {
		receipt, err := w.SendAdmitted(ctx, in, j.admitted)
		h.post(func() { h.finishBound(j, w, receipt, err) })
	})
}

// A failed permit never authorizes a native write. Read back an uncertain
// commit only to find the CAS state for a definite non-delivery receipt.
func (h *handle) dispatchWriteFailed(j *routeInput, cause error) {
	if errors.Is(cause, catalog.ErrConflict) {
		h.routeNotWritten(j, "dispatch_fenced")
		return
	}
	h.readFailedTransition(j)
}

func (h *handle) readFailedTransition(j *routeInput) {
	row, err := h.s.index.Operation(h.s.ctx, j.op.ID)
	if err != nil {
		h.deferReceipt(j.op.ID, terminalWrite{kind: readPermit})
		h.publish()
		return
	}
	if row.LogicalID == j.op.LogicalID && row.State == "send_attempting" {
		j.op = row
	}
	h.routeNotWritten(j, "dispatch_fenced")
}
