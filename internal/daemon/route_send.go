package daemon

import (
	"context"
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
	declining                                  int                     // bounded fallback native cancellations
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
	settleNext                                 []*routeSettlement
	settleRetry                                <-chan time.Time
	closing, releasing                         *execution.Session
	deliveryChecked, deliveryBlocked           bool
	piRunFailed, wasBusy                       bool
	piSettlement                               *piSettlement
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
	sending                                    *routeInput
	queue                                      []*routeInput
	turns                                      map[string][]catalog.Operation
	earlyEnd                                   map[string]bool
	unkeyedStarted                             bool
	unverifiedTurn                             string // verification pause does not negate a genuine terminal event
	queueBytes                                 int64
}
type routeInput struct {
	sender     *peer
	redirected bool
	admitted   chan struct{}
	op         catalog.Operation
	member     catalog.Member
	route      proto.ModelRoute
	v          proto.SubmitParams
	bytes      int64
	reply      func(any, error)
}

func (h *handle) routePending() []proto.OperationStatus {
	return h.routes.pending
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
	out := slices.Clone(h.routes.pending)
	n := slices.IndexFunc(out, func(v proto.OperationStatus) bool { return v.OperationID == o.ID })
	switch o.State {
	case "creating", "create_unknown", "registered", "queued", "send_attempting", "accepted", "unknown":
		if n < 0 {
			out = append(out, statusOf(o))
		} else {
			out[n] = statusOf(o)
		}
	default:
		if n >= 0 {
			out = slices.Delete(out, n, n+1)
		}
	}
	h.routes.pending = out
}
func (h *handle) notifyOperation(o catalog.Operation) {
	h.cacheOperation(o)
	if !h.usesController() && h.logicalID != "" {
		h.updateLegacyView()
	}
	for p := range h.subs {
		if p.routes.Load() {
			p.send(event(proto.EventSessionOperationChanged, statusOf(o)))
		}
	}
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
func (h *handle) submitRoute(p *peer, f proto.Frame) error {
	var v proto.SubmitParams
	if e := decode(f.Params, &v); e != nil {
		return e
	}
	return h.submitInput(p, f, v, func(a any, e error) { p.reply(f.ID, a, routeError(e)) })
}

func (h *handle) submitInput(p *peer, f proto.Frame, v proto.SubmitParams, reply func(any, error)) error {
	if v.ExpectedSelectionVersion == nil || v.OperationID == "" || v.RouteID == "" || strings.TrimSpace(v.Text) == "" && len(v.Images) == 0 || v.Intent != "next" && v.Intent != "steer" && v.Intent != "followUp" {
		return problem(proto.CodeBadRequest, "invalid submit parameters")
	}
	for _, img := range v.Images {
		if !strings.HasPrefix(img.MimeType, "image/") || img.Data == "" {
			return problem(proto.CodeBadRequest, "invalid image")
		}
		if _, e := base64.StdEncoding.DecodeString(img.Data); e != nil {
			return problem(proto.CodeBadRequest, "invalid image encoding")
		}
	}
	// Handle IDs are transient; they are excluded from the durable fingerprint.
	v.Session = ""
	raw, _ := json.Marshal(v)
	j := &routeInput{sender: p, v: v, bytes: int64(len(raw)), op: catalog.Operation{ID: v.OperationID, LogicalID: h.logicalID, Route: v.RouteID, Thinking: h.routes.thinking, Version: *v.ExpectedSelectionVersion, Intent: v.Intent, Kind: "submit"}, reply: reply}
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
		j.reply(statusOf(o), nil)
		return nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if h.routes.acceptedDebt != nil || len(h.routes.terminalDebt) != 0 {
		return catalog.ErrUnresolved
	}
	if h.routes.piClosing != nil || h.routes.closing != nil || h.routes.cleanupFenced {
		return logicalUnavailable("binding_closing")
	}
	if h.routes.checkpoint != nil {
		h.verifyCheckpoint(p, f)
		return nil
	}
	if h.routes.legacySetting {
		return logicalUnavailable("settings_pending")
	}
	if !v.LocalRoute && (*v.ExpectedSelectionVersion != h.routes.version || v.RouteID != h.routes.selected) {
		return catalog.ErrSelectionConflict
	}
	if h.file != "" && h.client == nil && h.routes.writer == nil && !h.routes.transition.Load() {
		if err := h.s.index.CheckTail(p.ctx, h.logicalID); err != nil {
			return err
		}
	}
	if h.owner != "" {
		return problem(proto.CodeReadOnly, "session owned by another writer")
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
		if len(h.routes.queue) >= 8 || h.routes.queueBytes+j.bytes > 16<<20 {
			return logicalUnavailable("queue_limit")
		}
		if h.s.queueMemory.Add(j.bytes) > 64<<20 {
			h.s.queueMemory.Add(-j.bytes)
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
		j.reply(statusOf(o), nil)
		return nil
	}
	j.op = o
	if queued {
		h.routes.queue = append(h.routes.queue, j)
		h.routes.queueBytes += j.bytes
		h.notifyOperation(o)
		h.publish()
		j.reply(statusOf(o), nil)
		j.reply = nil
		return nil
	}
	if v.Intent == "next" {
		h.routes.paused = false
	}
	h.sendRoute(j)
	return nil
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
	if h.routes.transferCleaning || h.routes.cleanupFenced || h.routes.checkpoint != nil || len(h.routes.terminalDebt) != 0 || h.routes.settle != nil || h.routes.acceptedDebt != nil || h.routes.closing != nil || h.routes.paused || h.routes.sending != nil || len(h.routes.turns) > 0 || len(h.routes.queue) == 0 || h.busy() {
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
		h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "route_unavailable")
		return
	}
	if h.creation == nil {
		ms, me := h.s.index.Members(h.s.ctx, h.logicalID)
		m, e := h.s.index.CurrentMember(h.s.ctx, h.logicalID)
		if e != nil || me != nil || m.Availability != "available" || len(ms) != 1 && (!h.segmented() || !h.sameColdMember(ms)) {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "binding_changed")
			return
		}
		if h.segmented() && h.routes.historyGap {
			// A projection taken during an append can contain a temporary gap
			// even after a correlated terminal event. It is neither evidence
			// of an ownership change nor permission to send past the gap.
			if j.v.Intent != "next" {
				h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "history_unavailable")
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
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "settings_unconfirmed")
			return
		}
		h.setSelection(row)
		h.publish()
	}
	if !h.usesController() {
		h.sendPiRoute(j)
		return
	}
	if h.routes.writer == nil {
		if h.s.blockedRouteWriter(j.member.Instance, j.member.Key) {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "cleanup_pending")
			return
		}
		h.routes.epoch++
		req := driver.OpenRequest{CWD: h.state.Cwd, Epoch: h.routes.epoch, Resume: &j.member.Key}
		h.ops.Go(func() {
			ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
			defer cancel()
			w, e := h.routes.controller.Open(ctx, h.s.backends, j.member.Instance, req)
			if e == nil && h.segmented() {
				g, b, end, err := h.s.currentProgress(ctx, j.op.LogicalID, w)
				if err != nil || g.Tail != b || g.SeqEnd != end {
					e = driver.ErrHistory
					if h.releaseRouteInstance(w, j.member.Instance) == nil {
						w = nil
					}
				}
			}
			if !h.post(func() {
				if w != nil {
					h.routes.writer = w
					h.routes.writerInstance = j.member.Instance
				}
				if e != nil {
					h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "writer_unavailable")
					return
				}
				h.source = j.member.Instance
				h.state.ID = j.member.Key.ID
				h.phase = proto.PhaseLive
				h.watchRoute(w)
				h.dispatchBound(j)
			}) && w != nil {
				h.releaseRouteInstance(w, j.member.Instance)
			}
		})
		return
	}
	h.dispatchBound(j)
}
func (h *handle) dispatchBound(j *routeInput) {
	w := h.routes.writer
	if w.Source().Key != j.member.Key {
		h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "binding_changed")
		return
	}
	h.fetchRouteModels(func(models proto.ModelsResult, e error) {
		checked, err := findInRoutes(models.Routes, j.op.Route, j.op.Thinking)
		if e != nil || err != nil || checked.BackendID != j.member.Instance {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, modelCheckReason(e, "route_unavailable"))
			return
		}
		if len(j.v.Images) > 0 && !checked.Images {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "unsupported_images")
			return
		}
		h.writeBound(j, w)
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
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 2*time.Minute)
		defer cancel()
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
		if j.reply != nil {
			j.reply(nil, e)
		}
		h.publish()
		return false
	}
	h.publish()
	return true
}
func (h *handle) sendPiRoute(j *routeInput) {
	h.ensureLive(func(e error) {
		if e != nil {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "writer_unavailable")
			return
		}
		h.fastReady(true, func(e error) {
			if e != nil {
				h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "preparation_failed")
				return
			}
			h.fetchRouteModels(func(models proto.ModelsResult, e error) {
				r, err := findInRoutes(models.Routes, j.op.Route, "")
				if e != nil || err != nil || r.BackendID != j.member.Instance {
					h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, modelCheckReason(e, "route_unavailable"))
					return
				}
				if len(j.v.Images) > 0 && !r.Images {
					h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "unsupported_images")
					return
				}
				c := h.client
				seq := h.refreshSeq + 1
				h.requestRefresh(func() {
					if c == nil || c != h.client || h.phase != proto.PhaseLive || h.routes.lastVerified < seq {
						h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "writer_unavailable")
						return
					}
					h.applyPiRoute(j)
				})
			})
		})
	})
}
func (h *handle) applyPiRoute(j *routeInput) {
	if h.routes.sending != j {
		return
	}
	var settings []pirpc.Command
	if h.state.Model.Provider != j.route.Provider || h.state.Model.ID != j.route.Model {
		settings = append(settings, pirpc.SetModel(j.route.Provider, j.route.Model))
	}
	if j.op.Thinking != "" && j.op.Thinking != h.state.Thinking {
		settings = append(settings, pirpc.SetThinking(j.op.Thinking))
	}
	if (len(settings) > 0 || j.v.Intent == "next") && h.busy() {
		h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "writer_busy")
		return
	}
	if j.member.Key.ID != "" {
		if err := h.s.index.FencePiSettings(h.s.ctx, h.logicalID, j.member.Key, false, j.op.Version); err != nil {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "binding_changed")
			return
		}
	}
	h.applySettings(settings, func(e error) {
		if e != nil || h.client == nil || h.state.Model.Provider != j.route.Provider || h.state.Model.ID != j.route.Model || j.op.Thinking != "" && h.state.Thinking != j.op.Thinking {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "settings_unconfirmed")
			return
		}
		if j.op.Thinking != "" {
			h.fetchRouteModels(func(v proto.ModelsResult, e error) {
				if _, err := findInRoutes(v.Routes, j.op.Route, j.op.Thinking); err != nil || e != nil {
					h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, modelCheckReason(e, "unsupported_thinking"))
					return
				}
				h.writePiRoute(j)
			})
			return
		}
		h.writePiRoute(j)
	}, func() {
		if j.reply != nil {
			j.reply(nil, logicalUnavailable("writer_closed"))
		}
	})
}
func (h *handle) writePiRoute(j *routeInput) {
	obs := h.routes.piObservation
	if obs.seq != h.routes.lastVerified || obs.seq == 0 || obs.provider != j.route.Provider || obs.model != j.route.Model || j.op.Thinking != "" && obs.thinking != j.op.Thinking {
		h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "settings_unconfirmed")
		return
	}
	if j.member.Key.ID != "" && (j.v.LocalRoute || h.routes.version == j.op.Version) {
		if _, e := h.s.index.ConfirmPi(h.s.ctx, h.logicalID, j.member.Key, j.route.RouteID, h.state.Thinking, h.routes.version, false); e != nil {
			h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, "settings_unconfirmed")
			return
		}
	}
	if !h.attemptRoute(j) {
		return
	}
	v := proto.PromptParams{Text: j.v.Text, Images: j.v.Images}
	if j.v.Intent == "steer" {
		v.Behavior = proto.BehaviorSteer
	}
	if j.v.Intent == "followUp" {
		v.Behavior = proto.BehaviorFollowUp
	}
	h.piRoutePrompt(j, pirpc.RoutedPrompt(v))
}
func (h *handle) piRoutePrompt(j *routeInput, cmd pirpc.Command) {
	if j.op.Intent == "next" {
		h.clearPiSettlement() // an earlier run cannot certify this write
	}
	c, settled := h.client, h.settled
	prev, written := h.lastWrite, make(chan struct{})
	h.lastWrite = written
	h.inflight++
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 2*time.Minute)
		defer cancel()
		if prev != nil {
			<-prev
		}
		raw, e := cmd.Write(ctx, c, written)
		h.post(func() {
			h.inflight--
			r := driver.Receipt{}
			var rejected *rpc.ResponseError
			if c == h.client {
				if e == nil {
					r.State = driver.Accepted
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
		})
	})
}
func (h *handle) finishRoute(j *routeInput, r driver.Receipt, reason string) {
	if h.routes.sending != j {
		return
	}
	h.routes.sending = nil
	state := "unknown"
	switch r.State {
	case driver.NotWritten, driver.Rejected:
		state = "failed"
		if reason == "" {
			reason = "not_accepted"
		}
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
		if h.routes.turns == nil {
			h.routes.turns = map[string][]catalog.Operation{}
		}
		h.routes.turns[r.TurnID] = append(h.routes.turns[r.TurnID], j.op)
		h.beginRouteWork(r.TurnID)
		h.replayDisplay()
		if ok, seen := h.routes.earlyEnd[r.TurnID]; seen {
			delete(h.routes.earlyEnd, r.TurnID)
			h.settleRouteTurn(h.routes.writer, r.TurnID, ok)
			if n, err := h.s.index.Operation(h.s.ctx, j.op.ID); err == nil {
				j.op = n
			} else {
				e = err
			}
		}
	}
	if j.reply != nil {
		if e != nil {
			e = catalog.ErrUnresolved
		}
		j.reply(statusOf(j.op), e)
		j.reply = nil
	}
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
	if len(remaining) == 0 {
		delete(h.routes.turns, turn)
		if len(h.routes.turns) == 0 {
			h.endRouteWork()
		}
	} else {
		h.routes.turns[turn] = remaining
	}
	for _, o := range ops {
		to, reason := "completed", ""
		if !ok {
			to, reason = "failed", "turn_failed"
			h.routes.paused = true
		}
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
	if p.client != h.client || h.client == nil || h.routes.acceptedDebt == nil && h.routes.sending == nil && len(h.routes.turns)+len(h.routes.queue) == 0 {
		h.clearPiSettlement()
		return
	}
	if h.routes.acceptedDebt != nil || h.routes.sending != nil || h.pendingRun || h.state.Busy || len(h.state.Steering)+len(h.state.FollowUp) > 0 {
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
			if h.busy() || !h.drainBeforeStop() {
				if h.routes.piSettlement == p {
					h.deferPiSettlement(p, true)
				}
				return
			}
			if h.routes.piSettlement != p {
				return
			}
			if h.routes.sending != nil || h.routes.acceptedDebt != nil {
				h.deferPiSettlement(p, true)
				return
			}
			h.clearPiSettlement()
			h.detachLegacyRouteReaders()
			if !p.queueOnly {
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
				if ev.Kind != driver.IdentityReady {
					h.routes.activity++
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
					if (h.routes.sending != nil || h.routes.acceptedDebt != nil) && (ev.TurnID != "" || w.Source().Key.Kind == "pi" && len(h.routes.turns[""]) == 0) {
						if h.routes.earlyEnd == nil {
							h.routes.earlyEnd = map[string]bool{}
						}
						if len(h.routes.earlyEnd) < 16 {
							h.routes.earlyEnd[ev.TurnID] = ev.Text == ""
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
	h.clearRouteSettlement()
	if d := h.routes.acceptedDebt; d != nil {
		d.lost = true
		h.retryAccepted()
		if h.routes.acceptedDebt != nil {
			return catalog.ErrUnresolved
		}
	}
	if len(h.routes.turns) > 0 || h.routes.sending != nil {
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
		if j.reply != nil {
			j.reply(statusOf(j.op), e)
			j.reply = nil
		}
		if e != nil {
			return e
		}
		h.routes.sending = nil
		h.routes.transition.Store(false)
	}
	return nil
}
func (h *handle) releaseRoute(w *execution.Session) error {
	instance := h.source
	if h.routes.writerInstance != "" {
		instance = h.routes.writerInstance
	}
	return h.releaseRouteInstance(w, instance)
}
func (h *handle) releaseRouteInstance(w *execution.Session, instance string) error {
	e := w.Close()
	h.s.mu.Lock()
	if e != nil {
		if h.s.routeCleanup == nil {
			h.s.routeCleanup = map[*execution.Session]string{}
		}
		h.s.routeCleanup[w] = instance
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
	return len(h.routes.questions) == 0 && len(h.routes.terminalDebt) == 0 && h.routes.checkpoint == nil && !h.busy() && len(h.routes.dialogs) == 0 && h.routes.writer != nil && h.routes.writer.CanConfirmIdle() && h.phase == proto.PhaseLive && !h.checking && len(h.subs) == 0 && h.routes.sending == nil && len(h.routes.turns)+len(h.routes.queue) == 0 && h.routes.closing == nil && h.routes.acceptedDebt == nil
}
func (h *handle) confirmNeutralIdle() {
	if !h.neutralIdleCandidate() {
		return
	}
	w, stamp, epoch, activity := h.routes.writer, h.last, h.routes.epoch, h.routes.activity
	h.checking = true
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 5*time.Second)
		defer cancel()
		ok, e := w.ConfirmIdle(ctx)
		h.post(func() {
			h.checking = false
			if w == h.routes.writer && epoch == h.routes.epoch && activity == h.routes.activity && h.neutralIdleCandidate() && stamp == h.last && e == nil && ok {
				h.releaseClosedRoute(nil)
			}
			h.touch()
		})
	})
}
func (h *handle) closeRoute(force bool) error {
	if h.routes.transferCleaning {
		return logicalUnavailable("binding_closing")
	}
	if !force && slices.ContainsFunc(h.routes.pending, func(op proto.OperationStatus) bool { return op.State == "unknown" || op.Reason == "terminal_unknown" }) {
		return logicalUnavailable("reconciliation_required")
	}
	if h.routes.writer == nil {
		return nil
	}
	if h.routes.sending != nil || len(h.routes.turns)+len(h.routes.queue) > 0 {
		return problem(proto.CodeBusy, "writer busy")
	}
	if !force && len(h.routes.dialogs) != 0 {
		return problem(proto.CodeBusy, "native request pending")
	}
	h.dropRouteDialogs(h.routes.writer)
	if e := h.releaseRoute(h.routes.writer); e != nil {
		return e
	}
	h.routes.writer = nil
	h.phase = proto.PhaseCold
	h.reconcilePiTail()
	h.publish()
	return nil
}
