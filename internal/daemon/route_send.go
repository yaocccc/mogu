package daemon

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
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
	return c.phase == controlOpening || c.phase == controlCompact
}

// All fields except the controller are confined to the handle's actor. An
// operation keeps the submitted route and thinking, not a pointer to selection.
type routeState struct {
	first                                      string // first operation reserved while publishing a new destination
	questions                                  []asyncQuestion
	cleanupFenced                              bool
	transition                                 atomic.Bool
	aliased                                    atomic.Bool // also read by the background title job
	stream                                     routeStream
	live                                       routeLive
	activity                                   uint64                  // event fence for idle probes and handoff history reads
	dialogs                                    map[string]*routeDialog // public token -> exact native occurrence
	trustDir                                   trustDirectory
	trustPending                               int // explicit approvals still in flight
	declining                                  int // bounded fallback native cancellations
	tail                                       string
	stableN                                    int
	forkEntries                                map[string]string // stable user item -> authenticated native cursor
	forkPrefix                                 driver.Span
	history                                    historyRead
	pending                                    []proto.OperationStatus
	presentation                               presentationCache
	terminalDebt                               *terminalDebt
	acceptedDebt                               *acceptedDebt
	settle                                     *routeSettlement
	close                                      bindingClose
	wasBusy                                    bool
	nativeQueued                               map[string][sha256.Size]byte
	startedInput                               string // last unkeyed steer/follow-up with a Started ACK
	preflightRetry                             *preflightRetry
	notice                                     *turnNotice
	catalog                                    []proto.ModelRoute
	catalogWriter                              *execution.Session
	controller                                 execution.Controller
	writer                                     *execution.Session
	writerInstance                             string
	selected, thinking, active, activeThinking string
	version, epoch                             uint64
	nativeMutationPending                      bool
	paused                                     bool
	stopping                                   bool // transient send fence until StopChecked returns
	control                                    routeControl
	compactions                                []compactRequest
	sending                                    *routeInput
	queue                                      []*routeInput
	turns                                      map[string][]catalog.Operation
	earlyEnd                                   map[string]bool
	unkeyedStarted                             bool
	queueBytes                                 int64
}

const (
	maxQueuedInputs   = 8
	sessionQueueBytes = 16 << 20
	serverQueueBytes  = 64 << 20
)

// A nil sending slot is empty. The actor owns the phase; the ledger state
// alone cannot grant a permit. Pending pre-send reads live in terminalDebt.
type dispatchPhase uint8

const (
	dispatchPreparing dispatchPhase = iota
	dispatchPermitted               // successful CAS, before handing the input to the writer
	dispatchAwaitReceipt
	dispatchRedirected // only the destination can now advance the operation
)

type retryKind uint8

const (
	preflightInitial retryKind = iota
	preflightRequeued
)

type routeInput struct {
	sender           *peer
	dispatch         dispatchPhase
	admitted         chan struct{} // Stop barrier, not evidence of acceptance
	op               catalog.Operation
	member           catalog.Member
	route            proto.ModelRoute
	v                proto.SubmitParams
	publicInput      string // notification text excludes the history sent to a new destination
	bytes            int64
	retry            retryKind
	preflightBackoff time.Duration
	reply            func(any, error)
}

// Only the actor may consume a pending reply. A queued input already
// answered on admission still publishes subsequent changes as events.
func (j *routeInput) respond(result any, err error) {
	if reply := j.reply; reply != nil {
		j.reply = nil
		reply(result, err)
	}
}

// Publish only a small display excerpt to session subscribers. Keep original
// inputs and attachments out of operation receipts and the durable catalog.
func (h *handle) queuedPreviews() map[string]proto.QueuedPreview {
	queue := h.routes.queue
	if len(queue) == 0 {
		return nil
	}
	// Queued bodies are immutable per operation ID. A streaming update
	// usually has the same members and can share the published map.
	prev := h.snapshot.Meta.QueuedPreviews
	if len(prev) == len(queue) && !slices.ContainsFunc(queue, func(j *routeInput) bool {
		_, ok := prev[j.op.ID]
		return !ok
	}) {
		return prev
	}
	out := make(map[string]proto.QueuedPreview, len(queue))
	for _, j := range queue {
		if v, ok := prev[j.op.ID]; ok {
			out[j.op.ID] = v
			continue
		}
		text := j.v.Text
		n := 0
		for i := range text {
			if n == 256 {
				text = text[:i] + "…"
				break
			}
			n++
		}
		out[j.op.ID] = proto.QueuedPreview{Text: text, ImageCount: len(j.v.Images)}
	}
	return out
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
	case h.routes.nativeMutationPending:
		return logicalUnavailable("settings_pending")
	case !v.LocalRoute && (*v.ExpectedSelectionVersion != h.routes.version || v.RouteID != h.routes.selected):
		return catalog.ErrSelectionConflict
	}
	if h.file != "" && h.routes.writer == nil && !h.routes.transition.Load() {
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
	queued := j.op.Intent == "next" && (h.routeAdmissionBusy() || len(h.routes.queue) > 0)
	j.op.State = "registered"
	if queued {
		if !h.reserveRouteQueue(j) {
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
				h.s.queueMemory.Add(-j.bytes)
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
			h.s.queueMemory.Add(-j.bytes)
		}
		j.respond(statusOf(o), nil)
		return nil
	}
	j.op = o
	if queued {
		h.routes.queue = append(h.routes.queue, j)
		h.routes.queueBytes += j.bytes
		h.notifyOperation(o)
		h.publish()
		j.respond(statusOf(o), nil)
		return nil
	}
	if j.op.Intent == "next" {
		h.routes.paused = false
	}
	h.sendRoute(j)
	return nil
}

func (r *routeState) fitsQueue(count int, bytes int64) bool {
	return len(r.queue)+count <= maxQueuedInputs && r.queueBytes+bytes <= sessionQueueBytes
}

func (h *handle) reserveRouteQueue(j *routeInput) bool {
	if !h.routes.fitsQueue(1, j.bytes) {
		return false
	}
	if h.s.queueMemory.Add(j.bytes) > serverQueueBytes {
		h.s.queueMemory.Add(-j.bytes)
		return false
	}
	return true
}

func (h *handle) popRoute(n int) *routeInput {
	j := h.routes.queue[n]
	h.routes.queue = slices.Delete(h.routes.queue, n, n+1)
	h.s.queueMemory.Add(-j.bytes)
	h.routes.queueBytes -= j.bytes
	return j
}

// Restore an already reserved input ahead of anything admitted during preflight.
func (h *handle) restoreQueueHead(j *routeInput) {
	r := &h.routes
	r.sending = nil
	r.queue = slices.Insert(r.queue, 0, j)
	r.queueBytes += j.bytes
}

// A failed permit or requeue with unknown outcome can only resume its
// readback. Do not reenter preflight or repeat the CAS in the meantime.
func (r *routeState) preparing(j *routeInput) bool {
	return j != nil && r.sending == j && j.dispatch == dispatchPreparing &&
		!r.terminalDebt.reading(j.op.ID)
}

// pumpRoute temporarily takes the head out of the queue for each retry.
// It remains cancellable until the actor grants the dispatch permit.
func (r *routeState) retryingNext() bool {
	j := r.sending
	return r.preparing(j) && j.retry == preflightRequeued && j.op.State == "queued" && !r.hasDebt() &&
		r.writer != nil && r.writer.Source().Key == j.member.Key && !r.transition.Load()
}

func (h *handle) cancelRoute(id string) (any, error) {
	if r := &h.routes; r.retryingNext() && r.sending.op.ID == id {
		j := r.sending
		if err := h.advance(j, "cancelled", "", ""); err != nil {
			return nil, err
		}
		r.sending = nil
		h.publish()
		h.pumpRoute()
		return statusOf(j.op), nil
	}
	for n, j := range h.routes.queue {
		if j.op.ID == id {
			if e := h.advance(j, "cancelled", "", ""); e != nil {
				return nil, e
			}
			h.popRoute(n)
			h.publish()
			return statusOf(j.op), nil
		}
	}
	return nil, logicalUnavailable("already_dispatched")
}
func (h *handle) pumpRoute() {
	r := &h.routes
	if r.writeFenced() || r.hasDebt() || r.settle != nil ||
		r.paused || r.inFlight() || len(r.queue) == 0 || h.busy() {
		return
	}
	h.sendRoute(h.popRoute(0))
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
		m, e := h.s.index.CurrentMember(h.s.ctx, h.logicalID)
		if e != nil || m.Availability != "available" {
			h.routeNotWritten(j, "binding_changed")
			return
		}
		// A draft may have acquired its permanent native ID since admission.
		j.member = m
	}
	if r.BackendID != j.member.Instance {
		h.startTransfer(j)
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
	h.openRouteWriter(j.member, func(err error) {
		if err != nil {
			h.routeNotWritten(j, "writer_unavailable")
			return
		}
		h.dispatchBound(j)
	})
}

// Publish same-instance settings only at dispatch, after queueing. A
// cross-instance choice never changes the source session's selection.
func (h *handle) selectDispatchRoute(j *routeInput) bool {
	if j.v.LocalRoute && j.op.Intent == "next" && (h.routes.selected != j.op.Route || h.routes.thinking != j.op.Thinking) {
		row, err := h.s.index.SelectRoute(h.s.ctx, h.logicalID, j.op.Route, j.op.Thinking, h.routes.version)
		if err != nil {
			h.routeNotWritten(j, "settings_unconfirmed")
			return false
		}
		h.setSelection(row)
		h.publish()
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
		if j.op.Intent != "next" || !w.ExecutionPolicy().DeferNextSelection {
			h.writeBound(j, w)
			return
		}
		h.checkBoundNext(j, w)
	})
}

func (h *handle) checkBoundNext(j *routeInput, w *execution.Session) {
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		err := w.CheckNext(ctx)
		h.post(func() {
			r := &h.routes
			if !r.preparing(j) || r.writer != w || r.epoch != w.Source().Epoch {
				return
			}
			switch {
			case errors.Is(err, driver.ErrClosed) && r.retryingNext():
				// The read can report closure before stream EOF. Preserve
				// the paused head just as interruptRouteOperations does.
				r.paused = true
				h.requeueBeforeDispatch(j, "writer_closed")
			case err != nil && !errors.Is(err, driver.ErrBusy):
				h.routeNotWritten(j, "writer_unavailable")
				if writerIdentityLost(err) {
					h.failRouteIdentity(w, nil)
				}
			case err != nil || r.paused || h.busy():
				h.requeueBeforeDispatch(j, "writer_busy")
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
	h.fetchRouteModels(func(models proto.ModelsResult, e error) {
		if !h.routes.preparing(j) || h.routes.writer != w || h.routes.epoch != epoch {
			return
		}
		checked, err := findInRoutes(models.Routes, j.op.Route, thinking)
		if e != nil || err != nil || checked.BackendID != j.member.Instance {
			h.routeNotWritten(j, modelCheckReason(e, "route_unavailable"))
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
	})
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
		current := j.v.LocalRoute || j.op.Version == version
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
	if err != nil || !h.restoreReadback(j, row, false) {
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
	reserved := kind == readRequeue
	if reserved {
		h.routes.queueBytes -= j.bytes
	}
	if h.restoreReadback(j, row, reserved) {
		return
	}
	// A commit despite an I/O error supplies the CAS state for the
	// failure receipt, never a permit.
	if kind == readPermit && row.LogicalID == j.op.LogicalID && row.State == "send_attempting" {
		j.op = row
	}
	if reserved {
		h.s.queueMemory.Add(-j.bytes)
	}
	h.routeNotWritten(j, reason)
}

func (h *handle) restoreReadback(j *routeInput, row catalog.Operation, reserved bool) bool {
	if row.LogicalID != j.op.LogicalID || row.State != "queued" {
		return false
	}
	// A handoff's first send still owes a reply to the source actor.
	if !reserved && (j.op.State != "queued" || j.reply != nil || !h.reserveRouteQueue(j)) {
		return false
	}
	j.op = row
	h.restoreQueueHead(j)
	h.routes.paused = true
	if reserved {
		h.notifyOperation(row)
	}
	h.publish()
	j.respond(statusOf(row), nil)
	return true
}
