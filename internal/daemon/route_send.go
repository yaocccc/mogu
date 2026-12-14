package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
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
	if len(h.routes.queue) == 0 {
		return nil
	}
	out := make(map[string]proto.QueuedPreview, len(h.routes.queue))
	for _, j := range h.routes.queue {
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

func (h *handle) cacheOperation(o catalog.Operation) {
	h.routes.deliveryChecked = false
	switch o.State {
	case "creating", "create_unknown", "registered", "queued", "send_attempting", "accepted", "unknown":
		out := slices.Clone(h.routes.pending)
		if n := slices.IndexFunc(out, func(v proto.OperationStatus) bool { return v.OperationID == o.ID }); n >= 0 {
			out[n] = statusOf(o)
		} else {
			out = append(out, statusOf(o))
		}
		h.routes.pending = out
	default:
		h.forgetPending(o.ID)
	}
}
func (h *handle) notifyOperation(o catalog.Operation) {
	h.cacheOperation(o)
	if !h.usesController() && h.logicalID != "" {
		h.updateLegacyView()
	}
	h.emitOperation(statusOf(o), nil)
}
func (h *handle) advance(j *routeInput, to, receipt, reason string) error {
	o, e := h.s.ledger.AdvanceOperation(h.s.ctx, j.op.ID, j.op.State, to, receipt, reason)
	if e == nil {
		j.op = o
		h.notifyOperation(o)
		if o.State != "send_attempting" {
			h.notifySubmitter(j)
		}
	}
	return e
}

// Usually the tab stays on the source until acceptance. A native request
// before ACK is the exception: the submitter needs the target handle now.
func (h *handle) notifySubmitter(j *routeInput) {
	if j == nil || j.sender == nil || j.op.OriginID == "" && j.op.State != "cancelled" {
		return
	}
	if j.op.State == "send_attempting" && j.sender.ctx.Err() != nil {
		if source := h.s.recoveryHandle(j.op.OriginID); source != nil {
			sender, status := j.sender, statusOf(j.op)
			h.ops.Go(func() { source.post(func() { source.notifyReconnected(sender, status) }) })
		}
		return
	}
	if _, subscribed := h.subs[j.sender]; !subscribed {
		j.sender.send(event(proto.EventSessionOperationChanged, statusOf(j.op)))
	}
}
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
	raw, _ := json.Marshal(v)
	j := &routeInput{sender: p, v: v, publicInput: v.Text, bytes: int64(len(raw)), op: catalog.Operation{ID: v.OperationID, LogicalID: h.logicalID, Route: v.RouteID, Thinking: h.routes.thinking, Version: *v.ExpectedSelectionVersion, Intent: v.Intent, Kind: "submit"}, reply: reply}
	if v.LocalRoute {
		j.op.LocalRoute = true
		j.op.Thinking = v.Thinking
	}
	if prev, e := h.s.index.Operation(p.ctx, v.OperationID); e == nil {
		j.op.Thinking = prev.Thinking
		o, _, e := h.s.index.RegisterOperation(p.ctx, j.op, raw)
		if e != nil {
			return e
		}
		j.respond(statusOf(o), nil)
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
	busy := h.routeAdmissionBusy()
	if v.Intent != "next" {
		if !h.activeIntentAvailable(v.RouteID, j.op.Thinking) {
			return logicalUnavailable("active_route_mismatch")
		}
		if v.Intent == "steer" && !inst.Capabilities.Steer || v.Intent == "followUp" && !inst.Capabilities.FollowUp {
			return logicalUnavailable("unsupported_intent")
		}
	}
	queued := v.Intent == "next" && (busy || len(h.routes.queue) > 0)
	if queued {
		if !h.reserveRouteQueue(j) {
			return logicalUnavailable("queue_limit")
		}
		j.op.State = "queued"
	}
	o, fresh, e := h.s.ledger.RegisterOperation(p.ctx, j.op, raw)
	if e != nil || !fresh {
		if queued {
			h.s.queueMemory.Add(-j.bytes)
		}
		if e != nil {
			return e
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
	if v.Intent == "next" {
		h.routes.paused = false
	}
	h.sendRoute(j)
	return nil
}

func (h *handle) reserveRouteQueue(j *routeInput) bool {
	if len(h.routes.queue) >= maxQueuedInputs || h.routes.queueBytes+j.bytes > sessionQueueBytes {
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

// Callers reserve the actor's write slot until the open completes.
func (h *handle) openRouteWriter(m catalog.Member, then func(error)) {
	h.routes.epoch++
	id, segmented := h.logicalID, h.segmented()
	req := driver.OpenRequest{CWD: h.state.Cwd, Epoch: h.routes.epoch, Resume: &m.Key}
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		dir := h.s.bindTrustDirectory(m.Key.Kind, req.CWD)
		w, e := h.routes.controller.Open(ctx, h.s.backends, m.Instance, req)
		if e == nil && segmented {
			g, b, end, err := h.s.currentProgress(ctx, id, w)
			if err != nil || g.Tail != b || g.SeqEnd != end {
				e = driver.ErrHistory
				if h.releaseRouteInstance(w, m.Instance) == nil {
					w = nil
				}
			}
		}
		if !h.post(func() {
			if w != nil {
				h.routes.writer = w
				h.routes.writerInstance = m.Instance
			}
			if e == nil {
				h.source = m.Instance
				h.state.ID = m.Key.ID
				h.phase = proto.PhaseLive
				h.routes.trustDir = dir
				h.watchRoute(w)
			}
			then(e)
		}) && w != nil {
			h.releaseRouteInstance(w, m.Instance)
		}
	})
}
func (h *handle) dispatchBound(j *routeInput) {
	w := h.routes.writer
	if w.Source().Key != j.member.Key {
		h.routeNotWritten(j, "binding_changed")
		return
	}
	h.checkRouteModel(j, j.op.Thinking, func() { h.writeBound(j, w) })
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
		h.post(func() { h.finishRoute(j, receipt, "") })
	})
}
func (h *handle) attemptRoute(j *routeInput) bool {
	if h.routes.sending != j {
		return false
	}
	if e := h.advance(j, "send_attempting", "", ""); e != nil {
		h.routes.paused = true
		h.routes.sending = nil
		j.respond(nil, e)
		h.publish()
		return false
	}
	h.beginRouteNotice(j)
	h.publish()
	return true
}

const (
	piRefreshAttempts    = 3
	piRefreshRetryWindow = 2 * time.Second
)

func (h *handle) sendPiRoute(j *routeInput) {
	h.ensureLive(func(e error) {
		if e != nil {
			h.routeNotWritten(j, "writer_unavailable")
			return
		}
		h.fastReady(true, func(e error) {
			if e != nil {
				h.routeNotWritten(j, "preparation_failed")
				return
			}
			h.checkRouteModel(j, "", func() {
				h.refreshPiRoute(j, piRefreshAttempts, time.Now().Add(piRefreshRetryWindow))
			})
		})
	})
}

func (obs piObservation) matchesRoute(j *routeInput) bool {
	return obs.provider == j.route.Provider && obs.model == j.route.Model && (j.op.Thinking == "" || obs.thinking == j.op.Thinking)
}

// A next input can lose its idle slot while the preflight read is in
// progress. Keep the original operation ahead of later inputs. This is only
// safe before any setter or prompt has been attempted.
func (h *handle) requeuePiRoute(j *routeInput, reason string) {
	r := &h.routes
	if j.op.Intent != "next" || j.op.State != "registered" && j.op.State != "queued" ||
		j.redirected || j.op.OriginID != "" || r.transition.Load() || h.creation != nil || j.member.Key.ID == "" {
		h.routeNotWritten(j, reason)
		return
	}
	if !h.reserveRouteQueue(j) {
		h.routeNotWritten(j, reason) // a known not-written reason clients restore
		return
	}
	if j.op.State == "registered" && h.advance(j, "queued", "", "") != nil {
		h.s.queueMemory.Add(-j.bytes)
		h.routeNotWritten(j, reason)
		return
	}
	r.sending = nil
	r.queue = slices.Insert(r.queue, 0, j)
	r.queueBytes += j.bytes
	if r.piSettlement == nil {
		p := &piSettlement{client: h.client, queueOnly: true, delay: j.piBackoff}
		r.piSettlement = p
		h.deferPiSettlement(p, true)
		j.piBackoff = p.delay
	}
	h.publish()
	j.respond(statusOf(j.op), nil)
}

func (h *handle) refreshPiRoute(j *routeInput, remaining int, deadline time.Time) {
	c, seq := h.client, h.refreshSeq+1
	h.requestRefresh(func() {
		if c == nil || c != h.client || h.phase != proto.PhaseLive {
			h.routeNotWritten(j, "writer_unavailable")
			return
		}
		h.applyPiRoute(j, seq, remaining, deadline)
	})
}

func (h *handle) applyPiRoute(j *routeInput, seq uint64, remaining int, deadline time.Time) {
	if h.routes.sending != j {
		return
	}
	var settings []pirpc.Command
	switchModel := h.state.Model.Provider != j.route.Provider || h.state.Model.ID != j.route.Model
	if switchModel {
		settings = append(settings, pirpc.SetModel(j.route.Provider, j.route.Model))
	}
	// Pi re-derives the level when the model changes, so the previous level
	// says nothing about the level after set_model.
	if j.op.Thinking != "" && (switchModel || j.op.Thinking != h.state.Thinking) {
		settings = append(settings, pirpc.SetThinking(j.op.Thinking))
	}
	// Events can overtake the history refresh even though get_state verified
	// this client's settings. Only steer/followUp without setters can use
	// that observation alone. Retry only the read, never a setter or prompt.
	needsIdle := len(settings) > 0 || j.v.Intent == "next"
	obs := h.routes.piObservation
	if j.v.Intent == "next" && obs.seq >= seq && h.busy() {
		h.requeuePiRoute(j, "writer_busy")
		return
	}
	canUseObservation := !needsIdle && obs.seq >= seq && obs.matchesRoute(j)
	if h.routes.lastVerified < seq && !canUseObservation {
		switch {
		case obs.seq < seq:
			h.routeNotWritten(j, "writer_unavailable")
		case remaining > 1 && j.piBackoff == 0 && time.Now().Before(deadline):
			h.refreshPiRoute(j, remaining-1, deadline)
		default:
			h.requeuePiRoute(j, "writer_unavailable")
		}
		return
	}
	if needsIdle && h.busy() {
		h.routeNotWritten(j, "writer_busy")
		return
	}
	if j.member.Key.ID != "" {
		if err := h.s.index.FencePiSettings(h.s.ctx, h.logicalID, j.member.Key, false, j.op.Version); err != nil {
			h.routeNotWritten(j, "binding_changed")
			return
		}
	}
	c := h.client
	h.applySettings(settings, func(e error) {
		if e != nil || h.client != c || h.phase != proto.PhaseLive || h.state.Model.Provider != j.route.Provider || h.state.Model.ID != j.route.Model || j.op.Thinking != "" && h.state.Thinking != j.op.Thinking {
			h.routeNotWritten(j, "settings_unconfirmed")
			return
		}
		if j.op.Thinking != "" {
			h.fetchRouteModels(func(v proto.ModelsResult, e error) {
				if _, err := findInRoutes(v.Routes, j.op.Route, j.op.Thinking); err != nil || e != nil {
					h.routeNotWritten(j, modelCheckReason(e, "unsupported_thinking"))
					return
				}
				h.writePiRoute(j, seq, len(settings) > 0)
			})
			return
		}
		h.writePiRoute(j, seq, len(settings) > 0)
	}, func() {
		if j.reply != nil {
			j.reply(nil, logicalUnavailable("writer_closed"))
		}
	})
}

func (h *handle) writePiRoute(j *routeInput, seq uint64, appliedSettings bool) {
	if h.routes.sending != j {
		return
	}
	needsIdle := appliedSettings || j.v.Intent == "next"
	obs := h.routes.piObservation
	if h.phase != proto.PhaseLive || obs.seq < seq || (needsIdle && obs.seq != h.routes.lastVerified) || !obs.matchesRoute(j) || h.state.Thinking != obs.thinking {
		h.routeNotWritten(j, "settings_unconfirmed")
		return
	}
	if j.member.Key.ID != "" && (j.v.LocalRoute || h.routes.version == j.op.Version) {
		if _, e := h.s.index.ConfirmPi(h.s.ctx, h.logicalID, j.member.Key, j.route.RouteID, obs.thinking, h.routes.version, false); e != nil {
			h.routeNotWritten(j, "settings_unconfirmed")
			return
		}
	}
	// The asynchronous model check can race with a new run or dialog too.
	if needsIdle && h.busy() {
		if appliedSettings {
			h.routeNotWritten(j, "writer_busy")
		} else {
			h.requeuePiRoute(j, "writer_busy")
		}
		return
	}
	if !h.attemptRoute(j) {
		return
	}
	v := proto.PromptParams{Text: j.v.Text, Images: j.v.Images}
	if j.v.Intent == proto.BehaviorSteer || j.v.Intent == proto.BehaviorFollowUp {
		v.Behavior = j.v.Intent
	}
	h.piRoutePrompt(j, pirpc.RoutedPrompt(v))
}
func (h *handle) piRoutePrompt(j *routeInput, cmd pirpc.Command) {
	if j.op.Intent == "next" {
		h.clearPiSettlement() // an earlier run cannot certify this write
	}
	c, settled := h.client, h.settled
	h.writePi(2*time.Minute, cmd.Write, func(raw json.RawMessage, e error) {
		r := driver.Receipt{}
		var rejected *rpc.ResponseError
		if c == h.client {
			if e == nil {
				r.State = driver.Accepted
				if j.op.Intent != "next" && pirpc.Disposition(raw) == "queued" {
					maputil.Put(&h.routes.piQueued, j.op.ID, sha256.Sum256([]byte(j.v.Text)))
				}
				if pirpc.PromptHandled(raw) && h.settled == settled && !h.state.Busy {
					h.dropNotice(j.op.ID)
				}
				if pirpc.PromptStarted(raw) && h.settled == settled {
					h.pendingRun = true
				}
			} else if errors.As(e, &rejected) {
				r.State = driver.Rejected
			}
		}
		h.finishRoute(j, r, "")
		if c == h.client && e == nil && h.settled == settled && pirpc.PromptHandled(raw) && (len(h.routes.turns[""]) > 0 || h.routes.acceptedDebt != nil) && h.routes.piSettlement == nil {
			h.routes.piSettlement = &piSettlement{client: c}
			h.checkPiSettlement()
		}
		if h.settled > settled {
			h.checkPiSettlement()
		}
	}, nil)
}

func (h *handle) routeNotWritten(j *routeInput, reason string) {
	h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, reason)
}

func (h *handle) finishRoute(j *routeInput, r driver.Receipt, reason string) {
	if h.routes.sending != j {
		return
	}
	h.routes.sending = nil
	if r.State != driver.Accepted || pi.PromptHandled(r) {
		h.dropNotice(j.op.ID)
	}
	state := "unknown"
	switch r.State {
	case driver.NotWritten, driver.Rejected:
		state = "failed"
		reason = cmp.Or(reason, "not_accepted")
	case driver.Accepted:
		h.routes.active, h.routes.activeThinking = j.op.Route, j.op.Thinking
		state = "accepted"
	}
	var e error
	if state == "accepted" {
		e = h.advance(j, state, r.TurnID, reason)
	} else {
		e = h.writeTerminal(j, state, r.TurnID, reason)
	}
	if e != nil && state == "accepted" {
		h.routes.acceptedDebt = &acceptedDebt{op: j.op, key: j.member.Key, writer: h.routes.writer, epoch: h.routes.epoch, receipt: r}
		h.routes.acceptedRetry = time.After(time.Second)
		e = catalog.ErrUnresolved
	}
	if e != nil || state != "accepted" {
		h.routes.paused = true
	} else if h.usesController() && pi.PromptHandled(r) {
		e = h.writeTerminal(j, "completed", "", "")
		if e == nil {
			h.pumpRoute()
		} else {
			h.routes.paused = true
		}
	} else {
		if h.usesController() {
			if j.op.Intent == "next" {
				// A turn ACK does not attest the effective model. A reroute
				// reported for the previous turn cannot label this one.
				h.state.Model = session.ModelInfo{}
			}
			h.readRouteThrough(r.MessageID)
		}
		if h.trackAccepted(j.op, r.TurnID) {
			if n, err := h.s.index.Operation(h.s.ctx, j.op.ID); err == nil {
				j.op = n
			} else {
				e = err
			}
		}
	}
	if e != nil {
		e = catalog.ErrUnresolved
	}
	j.respond(statusOf(j.op), e)
	h.publish()
}
func (h *handle) finishTurn(turn string, ok bool) {
	ops := h.routes.turns[turn]
	if len(ops) == 0 {
		return
	}
	h.finishRouteOps(turn, ok, ops, nil)
}
func (h *handle) finishRouteOps(turn string, ok bool, ops, remaining []catalog.Operation) {
	reason := ""
	if !ok {
		reason = "turn_failed"
		h.routes.paused = true
	}
	for _, op := range ops {
		h.finishNotice(op.ID, turn, ok)
	}
	h.settleRouteOps(turn, reason, ops, remaining)
}
func (h *handle) settleRouteOps(turn, reason string, ops, remaining []catalog.Operation) {
	if len(remaining) == 0 {
		delete(h.routes.turns, turn)
		if len(h.routes.turns) == 0 {
			h.endRouteWork()
		}
	} else {
		h.routes.turns[turn] = remaining
	}
	to := "completed"
	if reason != "" {
		to = "failed"
	}
	for _, o := range ops {
		delete(h.routes.piQueued, o.ID)
		if e := h.writeTerminal(&routeInput{op: o}, to, o.Receipt, reason); e != nil {
			h.routes.paused = true
		}
	}
	if h.segmented() {
		h.reloadTransferTimeline()
	}
	h.publish()
	h.pumpRoute()
}

// A settled event is a reason to check for idle, not proof of idle. Keep
// its identity across a late abort ACK or a temporarily busy activity bridge.
type piSettlement struct {
	client                *rpc.Client
	failed, queueOnly     bool
	probing, waitingLocal bool
	delay                 time.Duration
}

func (h *handle) clearPiSettlement() {
	h.routes.piSettlement, h.routes.piRetry = nil, nil
}

func (h *handle) deferPiSettlement(p *piSettlement, local bool) {
	p.waitingLocal = local
	p.delay = min(max(100*time.Millisecond, p.delay*2), 10*time.Second)
	h.routes.piRetry = time.After(p.delay)
}

func (h *handle) checkPiSettlement() {
	p := h.routes.piSettlement
	if p == nil || p.probing {
		return
	}
	h.routes.piRetry = nil
	// If the waiting input was cancelled or paused, its preflight won't
	// refresh the display on our behalf.
	if h.refreshAgain && h.refreshing == 0 && !h.runActive() && (len(h.routes.queue) == 0 || h.routes.paused) {
		h.requestRefresh(nil)
	}
	if p.client != h.client || h.client == nil || h.routes.acceptedDebt == nil && !h.routes.hasWork() && h.routes.notice == nil {
		h.clearPiSettlement()
		return
	}
	if h.routes.awaitingReceipt() || h.pendingRun || h.state.Busy || len(h.state.Steering)+len(h.state.FollowUp) > 0 {
		h.deferPiSettlement(p, true)
		return
	}
	p.probing, p.waitingLocal = true, false
	h.ops.Go(func() {
		ok, err := h.confirmIdle(p.client)
		h.post(func() {
			if h.routes.piSettlement != p || h.client != p.client {
				return
			}
			p.probing = false
			if !ok || err != nil {
				h.deferPiSettlement(p, false)
				return
			}
			idle := !h.busy() && h.drainBeforeStop()
			if h.routes.piSettlement != p {
				return
			}
			if !idle || h.routes.awaitingReceipt() {
				h.deferPiSettlement(p, true)
				return
			}
			h.clearPiSettlement()
			h.detachLegacyRouteReaders()
			if !p.queueOnly {
				h.finishNotice("", "", !p.failed) // legacy prompt has no operation receipt
				h.finishTurn("", !p.failed)
			}
			h.pumpRoute()
		})
	})
}
func (h *handle) watchRoute(w *execution.Session) {
	h.clearRouteSettlement()
	h.routes.earlyEnd = nil
	h.routes.unkeyedStarted = false
	h.routes.stream = routeStream{}
	h.routes.questions = nil
	// Do not display the outgoing writer's actual model or context usage as
	// evidence about the replacement. Selection is carried separately.
	h.state.Model = session.ModelInfo{}
	key := w.Source().Key
	h.routes.trustPending = 0
	if !h.routes.trustDir.current() || h.routes.trustDir.path != h.state.Cwd {
		h.routes.trustDir = trustDirectory{}
	}
	sameThread := key == h.coldMember.Key
	if h.segmented() {
		sameThread = key == h.routes.displayKey
	}
	if key.Kind != "codex" || !sameThread || h.routes.transition.Load() {
		h.state.Stats = session.Stats{}
	}
	h.ops.Go(func() {
		for ev := range w.Events() {
			if !h.post(func() {
				if h.routes.writer != w || h.routes.releasing == w || ev.Source != w.Source() {
					return
				}
				if ev.Kind == driver.IdentityReady || ev.Kind == driver.NameUpdated {
					if ev.Text != "" && ev.Text != h.state.Name && !h.routes.aliased.Load() && !h.segmented() {
						h.state.Name = ev.Text
						h.publish()
						h.s.broadcast(proto.EventSessionsChanged, struct{}{})
					}
					return
				}
				h.routes.activity++
				if n := h.routes.notice; n != nil {
					n.observe(ev)
				}
				if ev.Display != nil {
					h.displayUpdate(w, ev)
					return
				}
				switch ev.Kind {
				case driver.ApprovalRequested, driver.ApprovalEnded:
					h.routeDialogEvent(w, ev)
				case driver.TurnStarted:
					if ev.TurnID == "" && w.Source().Key.Kind == "pi" && (h.routes.sending != nil || len(h.routes.turns[""]) > 0) {
						h.routes.unkeyedStarted = true
					}
				case driver.TurnEnded:
					h.finishDisplay(ev)
					if ev.TurnID == "" && !h.routes.unkeyedStarted {
						return
					}
					if ev.TurnID == "" {
						h.routes.unkeyedStarted = false
					}
					// A keyed end may cover both already accepted operations and
					// a steer still awaiting its receipt. Correlate the latter by ACK.
					if h.routes.awaitingReceipt() && (ev.TurnID != "" || w.Source().Key.Kind == "pi" && len(h.routes.turns[""]) == 0) {
						if len(h.routes.earlyEnd) < 16 {
							maputil.Put(&h.routes.earlyEnd, ev.TurnID, ev.Text == "")
						}
					}
					if len(h.routes.turns[ev.TurnID]) > 0 {
						h.settleRouteTurn(w, ev.TurnID, ev.Text == "")
					}
				case driver.HistoryStable:
					h.finishDisplay(ev)
					h.readRouteThrough(ev.ItemID)
				case driver.MessageUpdated:
					if h.segmented() || h.routes.transition.Load() {
						return
					} // never publish a raw transfer echo
					if ev.ItemID != "" && ev.TurnID != "" && len(h.routes.turns[ev.TurnID]) > 0 {
						n := slices.IndexFunc(h.state.Items, func(i session.Item) bool { return i.ID == ev.ItemID })
						if n < 0 {
							h.state.Items = append(h.state.Items, session.Item{ID: ev.ItemID, Role: "assistant", Text: ev.Text})
						} else {
							if n < h.routes.stableN || h.state.Items[n].Role != "assistant" {
								return
							}
							h.state.Items = slices.Clone(h.state.Items)
							h.state.Items[n].Text = ev.Text
						}
						h.publish()
					}
				case driver.BindingExited, driver.BindingError:
					h.dropRouteDialogs(w)
					h.interruptRouteOperations()
					h.routes.paused = true
					h.publish()
				}
			}) {
				return
			}
		}
		h.post(func() {
			if h.routes.writer == w && h.routes.releasing != w {
				h.dropRouteDialogs(w)
				_ = h.interruptRouteOperations()
				h.routes.paused = true
				h.phase = proto.PhaseFailed
				if h.routes.closing != w && w.Source().Key.Kind == "codex" {
					h.releaseClosedRoute(nil)
				}
				h.failure = "writer exited"
				h.publish()
			}
		})
	})
}

// Losing a binding after the dispatch boundary is never a negative receipt.
func (h *handle) interruptRouteOperations() error {
	defer h.endRouteWork()
	h.routes.notice = nil
	h.routes.piQueued = nil
	h.clearRouteSettlement()
	if d := h.routes.acceptedDebt; d != nil {
		d.lost = true
		h.retryAccepted()
		if h.routes.acceptedDebt != nil {
			return catalog.ErrUnresolved
		}
	}
	if h.routes.inFlight() {
		h.routes.paused = true
	}
	for turn, ops := range h.routes.turns {
		for _, op := range ops {
			_ = h.writeTerminal(&routeInput{op: op}, "accepted", "", "terminal_unknown")
		}
		delete(h.routes.turns, turn)
	}
	if len(h.routes.terminalDebt) > 0 {
		return catalog.ErrUnresolved
	}
	if j := h.routes.sending; j != nil && !j.redirected {
		to := "failed"
		if j.op.State == "send_attempting" {
			to = "unknown"
		}
		var e error
		if h.routes.transition.Load() && j.op.State == "send_attempting" {
			e = h.s.index.FailTransfer(h.s.ctx, j.op.ID, false, "writer_closed")
			if e == nil {
				j.op, e = h.s.index.Operation(h.s.ctx, j.op.ID)
				if e == nil {
					h.notifyOperation(j.op)
				}
			}
		} else {
			e = h.advance(j, to, "", "writer_closed")
		}
		j.respond(statusOf(j.op), e)
		if e != nil {
			return e
		}
		h.routes.sending = nil
		h.routes.transition.Store(false)
	}
	return nil
}
func (h *handle) releaseRoute(w *execution.Session) error {
	return h.releaseRouteInstance(w, cmp.Or(h.routes.writerInstance, h.source))
}
func (h *handle) releaseRouteInstance(w *execution.Session, instance string) error {
	e := w.Close()
	h.s.mu.Lock()
	if e != nil {
		maputil.Put(&h.s.routeCleanup, w, instance)
	} else {
		delete(h.s.routeCleanup, w)
	}
	h.s.mu.Unlock()
	return e
}
func (s *Server) blockedRouteWriter(instance string, key driver.NativeKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for w, i := range s.routeCleanup {
		old := w.Source().Key
		if old == key || i == instance && (key.ID == "" || old.ID == "") {
			return true
		}
	}
	return false
}
func (h *handle) endRoutes() {
	if h.routes.writer != nil {
		h.releaseRoute(h.routes.writer)
	}
	if h.routes.queueBytes > 0 {
		h.s.queueMemory.Add(-h.routes.queueBytes)
	}
}
func (h *handle) neutralIdleCandidate() bool {
	r := &h.routes
	return r.writer != nil && r.writer.CanConfirmIdle() && r.closing == nil &&
		h.phase == proto.PhaseLive && !h.checking && len(h.subs) == 0 && !h.busy() &&
		!r.hasWork() && !r.hasDebt() && r.checkpoint == nil && len(r.questions)+len(r.dialogs) == 0
}
func (h *handle) confirmNeutralIdle() {
	if !h.neutralIdleCandidate() {
		return
	}
	stamp := h.last
	h.checking = true
	h.probeRouteIdle(h.s.ctx, nil, func(idle bool) {
		h.checking = false
		if idle && h.last == stamp && h.neutralIdleCandidate() {
			h.releaseClosedRoute(nil)
		}
		h.touch()
	})
}
