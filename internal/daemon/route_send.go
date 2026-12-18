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
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

// All fields except the controller are confined to the handle's actor. An
// operation keeps the submitted route and thinking, not a pointer to selection.
type routeState struct {
	first                                      string // first operation reserved while publishing a new destination
	questions                                  []asyncQuestion
	transferCleaning, cleanupFenced            bool
	membership                                 atomic.Pointer[[]catalog.Member] // immutable snapshots for concurrent opens
	transition                                 atomic.Bool
	aliased                                    atomic.Bool // also read by the background title job
	timelineLoading, timelineAgain             bool
	checkHistoryFor                            *routeInput // resume only this not-yet-dispatched input after a fresh read
	prefix                                     *sealedProjection
	displayKey                                 driver.NativeKey
	displaySegment                             string
	stream                                     routeStream
	historyGap                                 bool
	timelineVersion                            uint64
	activity                                   uint64                  // event fence for an in-progress live seal
	dialogs                                    map[string]*routeDialog // public token -> exact native occurrence
	trustDir                                   trustDirectory
	trustPending                               int // explicit approvals still in flight
	declining                                  int // bounded fallback native cancellations
	tail, readNext                             string
	stableN                                    int
	reading                                    bool
	pending                                    []proto.OperationStatus
	presentation                               presentationCache
	piClosing                                  *rpc.Client
	piExit                                     *piExit // set together with piClosing
	terminalDebt                               map[string]terminalWrite
	terminalRetry                              <-chan time.Time
	checkpoint                                 *checkpointBarrier
	acceptedDebt                               *acceptedDebt
	acceptedRetry                              <-chan time.Time
	settle                                     *routeSettlement
	settleRetry                                <-chan time.Time
	closing, releasing                         *execution.Session
	deliveryChecked, deliveryBlocked           bool
	piRunFailed, wasBusy                       bool
	piQueued                                   map[string][sha256.Size]byte
	piSettlement                               *piSettlement
	notice                                     *turnNotice
	piRetry                                    <-chan time.Time
	catalog                                    []proto.ModelRoute
	catalogClient                              *rpc.Client
	catalogWriter                              *execution.Session
	controller                                 execution.Controller
	writer                                     *execution.Session
	writerInstance                             string
	selected, thinking, active, activeThinking string
	version, epoch, lastVerified               uint64
	legacySetting                              bool
	legacyWait                                 []func()
	piObservation                              piObservation
	failedSetter                               *peer
	paused                                     bool
	stopping                                   bool // transient send fence until StopChecked returns
	compact                                    *compactRequest
	sending                                    *routeInput
	queue                                      []*routeInput
	turns                                      map[string][]catalog.Operation
	earlyEnd                                   map[string]bool
	unkeyedStarted                             bool
	unverifiedTurn                             string // verification pause does not negate a genuine terminal event
	queueBytes                                 int64
}

const (
	maxQueuedInputs   = 8
	sessionQueueBytes = 16 << 20
	serverQueueBytes  = 64 << 20
)

type routeInput struct {
	sender      *peer
	redirected  bool
	admitted    chan struct{}
	op          catalog.Operation
	member      catalog.Member
	route       proto.ModelRoute
	v           proto.SubmitParams
	publicInput string // original input before any handoff prefix
	bytes       int64
	piBackoff   time.Duration
	reply       func(any, error)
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
	case h.routes.bindingClosing():
		return logicalUnavailable("binding_closing")
	case h.routes.checkpoint != nil:
		h.verifyCheckpoint(p, f)
		return nil
	case h.routes.compact != nil:
		return driver.ErrBusy
	case h.routes.legacySetting:
		return logicalUnavailable("settings_pending")
	case !v.LocalRoute && (*v.ExpectedSelectionVersion != h.routes.version || v.RouteID != h.routes.selected):
		return catalog.ErrSelectionConflict
	}
	if h.file != "" && h.client == nil && h.routes.writer == nil && !h.routes.transition.Load() {
		if err := h.s.index.CheckTail(p.ctx, h.logicalID); err != nil {
			return err
		}
	}
	if !validExecutionCWD(h.state.Cwd) {
		return logicalUnavailable("unlocated_cwd")
	}
	var e error
	transition := h.logicalTransition()
	if transition {
		if v.Intent != "next" {
			return logicalUnavailable("active_route_mismatch")
		}
		j.member = h.routes.sending.member
	} else {
		j.member, e = h.routeMember(p)
	}
	if e != nil {
		return e
	}
	j.route, e = h.resolveRoute(p.ctx, v.RouteID, j.op.Thinking)
	if e != nil {
		return e
	}
	if !transition && j.member.Instance != j.route.BackendID && (v.Intent != "next" || h.creation != nil && !h.routeAdmissionBusy() || !h.canTransfer(j)) {
		return logicalUnavailable("handoff_required")
	}
	if v.Speed != "" && (v.Intent != "next" || !slices.Contains(j.route.Speeds, v.Speed)) {
		return problem(proto.CodeBadRequest, "unsupported speed for this route or intent")
	}
	if len(v.Images) > 0 && !j.route.Images {
		return logicalUnavailable("unsupported_images")
	}
	inst, e := h.s.backends.Writer(j.member.Instance)
	if e != nil && !transition {
		return e
	}
	if v.Intent != "next" {
		if !h.activeIntentAvailable(v.RouteID, j.op.Thinking) {
			return logicalUnavailable("active_route_mismatch")
		}
		caps := h.routeCapabilities(inst)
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

func (h *handle) cancelRoute(id string) (any, error) {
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
	if r.transferCleaning || r.cleanupFenced || r.checkpoint != nil || r.hasDebt() || r.settle != nil ||
		r.closing != nil || r.paused || r.inFlight() || len(r.queue) == 0 || h.busy() {
		return
	}
	h.sendRoute(h.popRoute(0))
}
func (h *handle) sendRoute(j *routeInput) {
	clear(h.routes.earlyEnd) // early evidence belongs only to this in-flight send
	h.routes.sending = j
	h.touch()
	h.publish()
	r, e := h.resolveRoute(h.s.ctx, j.op.Route, j.op.Thinking)
	if e != nil || !validExecutionCWD(h.state.Cwd) {
		h.routeNotWritten(j, "route_unavailable")
		return
	}
	if h.creation == nil {
		ms, me := h.s.index.Members(h.s.ctx, h.logicalID)
		m, e := h.s.index.CurrentMember(h.s.ctx, h.logicalID)
		if e != nil || me != nil || m.Availability != "available" || len(ms) != 1 && (!h.segmented() || !h.sameColdMember(ms)) {
			h.routeNotWritten(j, "binding_changed")
			return
		}
		if h.segmented() && h.routes.historyGap {
			// A projection taken during an append can contain a temporary gap
			// even after a correlated terminal event. It is neither evidence
			// of an ownership change nor permission to send past the gap.
			if j.v.Intent != "next" {
				h.routeNotWritten(j, "history_unavailable")
				return
			}
			h.routes.checkHistoryFor = j
			h.reloadTransferTimeline()
			return
		}
		// A draft may have acquired its permanent native ID since admission.
		j.member = m
	}
	if r.BackendID != j.member.Instance {
		h.startTransfer(j)
		if h.routes.transition.Load() {
			h.publish()
		}
		return
	}
	// Publish same-instance settings only at dispatch, after queueing. A
	// cross-instance choice never changes the source session's selection.
	if j.v.LocalRoute && j.op.Intent == "next" && (h.routes.selected != r.RouteID || h.routes.thinking != j.op.Thinking) {
		row, err := h.s.index.SelectRoute(h.s.ctx, h.logicalID, r.RouteID, j.op.Thinking, h.routes.version)
		if err != nil {
			h.routeNotWritten(j, "settings_unconfirmed")
			return
		}
		h.setSelection(row)
		h.publish()
	}
	if !h.usesController() {
		h.sendPiRoute(j)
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

func (h *handle) dispatchBound(j *routeInput) {
	w := h.routes.writer
	if w.Source().Key != j.member.Key {
		h.routeNotWritten(j, "binding_changed")
		return
	}
	steer := j.v.Intent == "steer" && w.Source().Key.Kind == "pi"
	target := h.routes.piSteerTarget()
	h.checkRouteModel(j, j.op.Thinking, func() {
		// A live model result fences the writer and epoch, not the run.
		if steer && (target == "" || h.routes.piSteerTarget() != target) {
			h.routeNotWritten(j, "active_route_mismatch")
			return
		}
		h.writeBound(j, w)
	})
}

// Pi verifies the thinking level after applying the selected model.
func (h *handle) checkRouteModel(j *routeInput, thinking string, ready func()) {
	h.fetchRouteModels(func(models proto.ModelsResult, e error) {
		checked, err := findInRoutes(models.Routes, j.op.Route, thinking)
		if e != nil || err != nil || checked.BackendID != j.member.Instance {
			h.routeNotWritten(j, modelCheckReason(e, "route_unavailable"))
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
	if h.routes.writer != w || !h.attemptRoute(j) {
		return
	}
	j.admitted = make(chan struct{})
	in := nativeInput(j)
	h.goWithTimeout(h.s.ctx, 2*time.Minute, func(ctx context.Context) {
		receipt, _ := w.SendAdmitted(ctx, in, j.admitted)
		h.post(func() { h.finishBound(j, w, receipt) })
	})
}
func (h *handle) attemptRoute(j *routeInput) bool {
	if h.routes.sending != j {
		return false
	}
	if err := h.advance(j, "send_attempting", "", ""); err != nil {
		h.dispatchWriteFailed(j, err)
		return false
	}
	h.beginRouteNotice(j)
	h.publish()
	return true
}

// No native send has started. Read back the permit before deciding whether
// this input can return to the queue. Never treat a read as a send permit.
func (h *handle) dispatchWriteFailed(j *routeInput, cause error) {
	transition := "send_attempting"
	if errors.Is(cause, catalog.ErrConflict) {
		transition = "" // A rejected CAS cannot claim someone else's permit.
	}
	h.readFailedTransition(j, transition, "dispatch_fenced")
}

// Neither a failed preflight requeue nor a failed permit has touched the
// backend. Only retry the read while SQLite is unavailable. Keep the input
// on the actor and block later sends until its durable state is known.
func (h *handle) readFailedTransition(j *routeInput, transition, reason string) {
	row, err := h.s.index.Operation(h.s.ctx, j.op.ID)
	if err != nil && transition != "" {
		h.routes.paused = true
		h.deferReceipt(terminalWrite{op: j.op, reason: reason, readback: transition})
		h.publish()
		return
	}
	reserved := transition == "queued"
	if reserved {
		h.routes.queueBytes -= j.bytes
	}
	if err == nil && row.LogicalID == j.op.LogicalID {
		// A handoff's first send still owes a reply to the source actor.
		restore := reserved || j.op.State == "queued" && j.reply == nil
		if row.State == "queued" && restore && (reserved || h.reserveRouteQueue(j)) {
			j.op = row
			h.restoreQueueHead(j)
			h.routes.paused = true
			if reserved {
				h.notifyOperation(row)
			}
			h.publish()
			j.respond(statusOf(row), nil)
			return
		}
		// The commit may have succeeded despite an I/O error. Use the
		// committed state for the failure receipt, never for a retry.
		if row.State == transition {
			j.op = row
		}
	}
	if reserved {
		h.s.queueMemory.Add(-j.bytes)
	}
	h.routeNotWritten(j, reason)
}
