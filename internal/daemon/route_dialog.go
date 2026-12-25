package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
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

// routeTrust owns directory-trust state and bounded approval/decline counters
// for one session actor.
type routeTrust struct {
	trustDir     trustDirectory
	trustPending int               // explicit approvals still in flight
	declining    int               // bounded fallback native cancellations
	steerOp      map[string]string // adapter dialog key ID -> active/next steer operation ID
}

func (h *handle) routeDialogEvent(w *execution.Session, ev driver.Event) {
	r, action := h.interaction.receive(w, ev, h.routes.activeRequestOp(w), h.dialogTrust)
	switch action {
	case dialogWithdraw:
		delete(h.routes.steerOp, r.key.ID)
		h.publish()
		h.pumpRoute()
	case dialogDecline:
		h.declineRouteDialog(w, r.key)
	case dialogApprove:
		h.approveRouteDialog(r)
	case dialogPrompt:
		h.promptRouteDialog(r)
	}
}

func (h *handle) dialogTrust() dialogTrust {
	// TrustAll can apply without a pinned path, so check the active
	// writer's opt-in and scope even when there is no directory to offer.
	scope, ok := h.s.directoryTrustScope(h.routes.writerInstance)
	if !ok {
		return dialogTrust{}
	}
	dir := h.routes.trustDir
	var path string
	if dir.current() && dir.scope == scope {
		path = dir.path
	}
	return dialogTrust{path: path, trusted: dir.trustedFor(h.s.cfg.StateDir, scope), pending: h.routes.trustPending > 0}
}

func (h *handle) approveRouteDialog(r *routeDialog) {
	a := r.key
	a.ApproveOnce = true
	h.submitRouteAnswer(r, a, nil)
}

func (h *handle) promptRouteDialog(r *routeDialog) {
	h.publish()
	if !r.notified && !r.internal {
		r.notified = true
		h.notifyDialog(&r.view, r.approval, r.reason, r.question)
	}
}

// A native resolution may precede the responder callback. Only a successful
// answer on the original writer authorizes the separate, durable change.
func (h *handle) saveRouteTrust(r *routeDialog, reply func(error)) {
	dir := h.routes.trustDir
	h.ops.Go(func() {
		err := dir.save(h.s.cfg.StateDir)
		if !h.post(func() {
			if h.routes.writer == r.writer && h.routes.trustDir.scope == dir.scope && h.routes.trustDir.path == dir.path && h.routes.trustPending > 0 {
				h.routes.trustPending--
				h.recheckTrust(dir.scope, dir.path)
			}
			if err != nil {
				reply(problem(proto.CodeUnknown, "approved once; directory trust not saved"))
			} else {
				reply(nil)
			}
		}) {
			reply(problem(proto.CodeUnknown, "writer closed; check mogud.json before retrying"))
		}
		if err == nil {
			// Already displayed approvals on other sessions sharing this scope
			// and cwd are eligible too. Never wait for another actor from an actor.
			h.s.mu.Lock()
			handles := h.s.handlesLocked()
			h.s.mu.Unlock()
			for _, other := range handles {
				if other != h {
					other.post(func() { other.recheckTrust(dir.scope, dir.path) })
				}
			}
		}
	})
}

func (h *handle) recheckTrust(scope, path string) {
	if path == "" || h.routes.trustDir.scope != scope || h.routes.trustDir.path != path || h.routes.writer == nil || h.routes.releasing(h.routes.writer) || !h.interaction.active() {
		return
	}
	h.expireRouteDialogs(time.Now())
	trust := dialogTrust{path: path, trusted: h.routes.trustDir.trustedFor(h.s.cfg.StateDir, scope), pending: h.routes.trustPending > 0}
	hidden := false
	for r, wasVisible := range h.interaction.recheckTrust(h.routes.writer, trust) {
		if trust.trusted {
			hidden = hidden || wasVisible
			h.approveRouteDialog(r)
		} else {
			h.promptRouteDialog(r)
		}
	}
	if hidden {
		h.publish()
	}
}

func (h *handle) dropRouteDialogs(w *execution.Session) {
	if h.routes.writer == w {
		h.routes.trustPending = 0
		h.routes.trustDir = trustDirectory{}
		clear(h.routes.steerOp)
	}
	if h.interaction.drop(w) {
		h.publish()
	}
}

func (h *handle) expireRouteDialogs(now time.Time) {
	for r := range h.interaction.expire(now) {
		h.publish()
		h.declineRouteDialog(r.writer, r.key)
	}
}

func (h *handle) declineRouteDialog(w *execution.Session, a driver.Answer) {
	// Bound fallback cancellations even if a broken adapter floods requests.
	// The adapter remains responsible for native expiry; silence is not assent.
	if h.routes.declining >= 16 {
		return
	}
	h.routes.declining++
	a.Cancelled = true
	h.invokeRouteAnswer(w, a, func(*driver.SteerAction, error) { h.routes.declining-- }, nil)
}
func (h *handle) invokeRouteAnswer(w *execution.Session, a driver.Answer, done func(*driver.SteerAction, error), lost func()) {
	h.goWithTimeout(h.s.ctx, 5*time.Second, func(ctx context.Context) {
		action, err := w.AnswerAction(ctx, a)
		if !h.post(func() { done(action, err) }) {
			if action != nil && action.Finish != nil {
				action.Finish(true)
			}
			if lost != nil {
				lost()
			}
		}
	})
}
func (h *handle) answerRouteDialog(p *peer, id uint64, v proto.DialogResponse, r *routeDialog) {
	reply := func(err error) { p.reply(id, nil, err) }
	if _, sub := h.subs[p]; !sub {
		reply(logicalUnavailable("subscription_required"))
		return
	}
	if v.BindingEpoch == nil || *v.BindingEpoch != r.key.Source.Epoch || h.routes.writer != r.writer {
		reply(logicalUnavailable("stale_binding"))
		return
	}
	a, err := h.interaction.claimReply(r, v, h.routes.trustDir)
	if err != nil {
		if err == errDialogNotPending {
			h.expireRouteDialogs(time.Now())
		}
		reply(err)
		return
	}
	h.publish()
	h.submitRouteAnswerFor(p, r, a, reply)
}

// Both manual and trusted replies pass through the identical native gate.
// A nil reply marks an automatic answer with no client RPC to complete.
func (h *handle) submitRouteAnswer(r *routeDialog, a driver.Answer, reply func(error)) {
	h.submitRouteAnswerFor(nil, r, a, reply)
}

func (h *handle) submitRouteAnswerFor(p *peer, r *routeDialog, a driver.Answer, reply func(error)) {
	id := r.view.ID
	automatic := reply == nil
	grant := !automatic && a.ApproveOnce
	if automatic {
		reply = func(error) {}
	} else if grant {
		h.routes.trustPending++
	}
	h.invokeRouteAnswer(r.writer, a, func(action *driver.SteerAction, err error) {
		if err == nil && action != nil {
			if grant || automatic {
				if action.Finish != nil {
					action.Finish(false)
				}
				err = driver.ErrAnswerNotWritten
			} else {
				h.handleDialogSteer(p, r, id, action, reply)
				return
			}
		}
		if errors.Is(err, driver.ErrAnswerNotWritten) && action != nil && action.Retry != nil &&
			h.routes.writer == r.writer && h.interaction.lookup(id) == r && r.phase == dialogClaimed {
			applyDialogRetry(r, action.Retry)
		}
		if grant {
			if h.routes.writer != r.writer || h.routes.releasing(r.writer) || h.routes.trustDir.path != r.view.TrustDirectory {
				if h.routes.writer == r.writer && h.routes.trustDir.path == r.view.TrustDirectory && h.routes.trustPending > 0 {
					h.routes.trustPending--
					h.recheckTrust(h.routes.trustDir.scope, r.view.TrustDirectory)
				}
				result, pending := h.interaction.resolve(r, id, h.routes.writer == r.writer, err, time.Now())
				if pending {
					switch result {
					case dialogRetry:
						h.promptRouteDialog(r)
					case dialogExpired:
						h.declineRouteDialog(r.writer, r.key)
					case dialogAccepted:
						h.publish()
						h.pumpRoute()
					case dialogEnded:
						h.publish()
					}
				}
				reply(logicalUnavailable("stale_binding"))
				return
			}
			if err == nil {
				h.saveRouteTrust(r, reply)
			} else if h.routes.trustPending > 0 {
				h.routes.trustPending--
				h.recheckTrust(h.routes.trustDir.scope, r.view.TrustDirectory)
			}
		}
		h.finishDialogResolve(r, id, grant, err, reply)
	}, func() { reply(problem(proto.CodeUnknown, "writer closed; answer not retried")) })
}

func (h *handle) finishDialogResolve(r *routeDialog, id string, grant bool, err error, reply func(error)) {
	result, pending := h.interaction.resolve(r, id, h.routes.writer == r.writer, err, time.Now())
	switch result {
	case dialogRetry:
		h.promptRouteDialog(r)
		reply(logicalUnavailable("answer_not_written"))
	case dialogAccepted:
		if pending {
			h.publish()
		}
		if !grant {
			reply(nil)
		}
		if pending {
			h.pumpRoute()
		}
	case dialogEnded:
		if pending {
			h.publish()
		}
		reply(errDialogNotPending)
	case dialogExpired:
		h.declineRouteDialog(r.writer, r.key)
		reply(errDialogNotPending)
	default:
		reply(problem(proto.CodeUnknown, "answer outcome uncertain; not retried"))
	}
}

func applyDialogRetry(r *routeDialog, d *driver.Dialog) {
	if r == nil || d == nil || !representable(d) {
		return
	}
	r.internal = d.Internal
	r.question = d.Question
	r.view.Method = d.Method
	r.view.Title = d.Title
	r.view.Message = d.Message
	r.view.Options = slices.Clone(d.Options)
	r.view.Questionnaire = d.Questionnaire
	r.view.Placeholder = d.Placeholder
	r.view.Prefill = d.Prefill
	r.view.TimeoutMS = d.TimeoutMS
	r.view.Raw = slices.Clone(d.Display)
}

// dialogTurnAlive reports whether the dialog's original writer, epoch, claimed
// occurrence and native turn are still live (as opposed to merely blocked by a
// temporary fence such as stopping, sending, closeProbing or ledger debt).
func (h *handle) dialogTurnAlive(r *routeDialog, id, turnID string) bool {
	if h.routes.writer != r.writer || h.routes.epoch != r.key.Source.Epoch || h.routes.releasing(r.writer) {
		return false
	}
	if h.interaction.lookup(id) != r || r.phase != dialogClaimed {
		return false
	}
	if turnID == "" || turnID != r.key.TurnID {
		return false
	}
	if _, ended := h.routes.earlyEnd[turnID]; ended {
		return false
	}
	return len(h.routes.turns[turnID]) > 0 || h.routes.acceptedFor(r.writer, turnID)
}

func (h *handle) dialogSteerOpID(keyID string) string {
	if id := h.routes.steerOp[keyID]; id != "" {
		return id
	}
	id := "dialog:" + keyID
	maputil.Put(&h.routes.steerOp, keyID, id)
	return id
}

// handleDialogSteer routes a non-blocking dialog's final answer through the
// normal ledgered steer pipeline pinned to the dialog's original turn.
func (h *handle) handleDialogSteer(p *peer, r *routeDialog, id string, action *driver.SteerAction, reply func(error)) {
	finished := false
	finish := func(consumed bool) {
		if finished {
			return
		}
		finished = true
		if action.Finish != nil {
			action.Finish(consumed)
		}
	}
	accept := func() {
		finish(true)
		delete(h.routes.steerOp, r.key.ID)
		if _, pending := h.interaction.resolve(r, id, h.routes.writer == r.writer, nil, time.Now()); pending {
			h.publish()
			h.pumpRoute()
		}
		reply(nil)
	}
	retire := func(rpcErr error) {
		finish(true)
		delete(h.routes.steerOp, r.key.ID)
		if _, pending := h.interaction.resolve(r, id, h.routes.writer == r.writer, driver.ErrNotFound, time.Now()); pending {
			h.publish()
			h.pumpRoute()
		}
		reply(rpcErr)
	}
	retryManual := func(reason string, rotateOp bool) {
		now := time.Now()
		if !h.dialogTurnAlive(r, id, action.TurnID) || r.expired(now) {
			retire(errDialogNotPending)
			return
		}
		if rotateOp {
			maputil.Put(&h.routes.steerOp, r.key.ID, "dialog:"+r.key.ID+":"+rand.Text())
		}
		finish(false)
		applyDialogRetry(r, action.Retry)
		result, pending := h.interaction.resolve(r, id, true, driver.ErrAnswerNotWritten, now)
		switch result {
		case dialogRetry:
			h.promptRouteDialog(r)
			reply(logicalUnavailable(cmp.Or(reason, "answer_not_written")))
		case dialogExpired:
			delete(h.routes.steerOp, r.key.ID)
			h.declineRouteDialog(r.writer, r.key)
			reply(errDialogNotPending)
		default:
			if pending {
				h.publish()
			}
			delete(h.routes.steerOp, r.key.ID)
			reply(errDialogNotPending)
		}
	}
	uncertainErr := problem(proto.CodeUnknown, "answer outcome uncertain; not retried")

	if !h.dialogTurnAlive(r, id, action.TurnID) || p == nil || strings.TrimSpace(action.Text) == "" {
		retire(errDialogNotPending)
		return
	}
	if h.steerTurn() != action.TurnID || h.routes.sending != nil || h.routes.hasDebt() || h.routes.mutating() || !validExecutionCWD(h.state.Cwd) {
		retryManual("", false)
		return
	}
	member, err := h.routeMember(p)
	if err != nil {
		retryManual("", false)
		return
	}
	inst, err := h.s.backends.Writer(member.Instance)
	if err != nil || !inst.Capabilities.Steer {
		retire(errDialogNotPending)
		return
	}
	route, err := h.resolveRoute(p.ctx, h.routes.active, h.routes.activeThinking)
	if err != nil || member.Instance != route.BackendID {
		retryManual("", false)
		return
	}
	v := proto.SubmitParams{
		OperationID: h.dialogSteerOpID(r.key.ID),
		Text:        action.Text,
		RouteID:     h.routes.active,
		Thinking:    h.routes.activeThinking,
		Intent:      "steer",
	}
	raw := marshal(v)
	settle := func(st proto.OperationStatus, ok bool, err error) {
		// Native receipt proves acceptance into action.TurnID even if the turn
		// settled as completed, failed, or interrupted before the steer ACK.
		accepted := ok && st.NativeReceipt != "" && st.NativeReceipt == action.TurnID &&
			(st.State == "accepted" || st.State == "completed" || st.State == "failed")
		if err != nil {
			if accepted {
				accept()
				return
			}
			retire(uncertainErr)
			return
		}
		if accepted {
			accept()
			return
		}
		if ok && st.State == "failed" && st.NativeReceipt == "" {
			retryManual(st.Reason, true)
			return
		}
		// Non-terminal or unknown states (registered, queued, send_attempting,
		// unknown) lack native acceptance evidence and must never report
		// success or reopen as a normal manual retry.
		retire(uncertainErr)
	}
	j := &routeInput{
		sender: p,
		v:      v,
		route:  route,
		member: member,
		bytes:  int64(len(raw)),
		op: catalog.Operation{
			ID:        v.OperationID,
			LogicalID: h.logicalID,
			Route:     v.RouteID,
			Thinking:  v.Thinking,
			Intent:    v.Intent,
			Kind:      "submit",
		},
		reply: func(res any, err error) {
			st, ok := res.(proto.OperationStatus)
			settle(st, ok, err)
		},
	}
	if err := h.registerInput(p.ctx, j, raw); err != nil {
		row, readErr := h.s.index.LookupSubmission(h.s.ctx, j.op, raw)
		if errors.Is(readErr, sql.ErrNoRows) {
			reason := ""
			if errors.Is(err, catalog.ErrUnresolved) {
				reason = "reconciliation_required"
			}
			retryManual(reason, false)
			return
		}
		if readErr == nil {
			settle(statusOf(row), true, nil)
			return
		}
		retire(uncertainErr)
		return
	}
}
