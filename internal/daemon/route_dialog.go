package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// routeTrust owns directory-trust state and bounded approval/decline counters
// for one session actor.
type routeTrust struct {
	trustDir     trustDirectory
	trustPending int // explicit approvals still in flight
	declining    int // bounded fallback native cancellations
}

func (h *handle) routeDialogEvent(w *execution.Session, ev driver.Event) {
	r, action := h.interaction.receive(w, ev, h.routes.activeRequestOp(w), h.dialogTrust)
	switch action {
	case dialogWithdraw:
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

// handleDialogSteer routes a non-blocking dialog's final answer through the
// normal ledgered steer pipeline pinned to the dialog's original turn.
func (h *handle) handleDialogSteer(p *peer, r *routeDialog, id string, action *driver.SteerAction, reply func(error)) {
	finish := func(consumed bool) {
		if action.Finish != nil {
			action.Finish(consumed)
		}
	}
	sameWriter := h.routes.writer == r.writer && h.routes.epoch == r.key.Source.Epoch
	pending := sameWriter && h.interaction.lookup(id) == r && r.phase == dialogClaimed
	if !pending || p == nil || action.TurnID == "" || action.TurnID != r.key.TurnID || strings.TrimSpace(action.Text) == "" {
		finish(true)
		h.finishDialogResolve(r, id, false, driver.ErrNotFound, reply)
		return
	}
	if h.steerTurn() != action.TurnID {
		finish(true)
		h.finishDialogResolve(r, id, false, driver.ErrNotFound, reply)
		return
	}
	if h.routes.sending != nil || h.routes.hasDebt() || h.routes.mutating() || !validExecutionCWD(h.state.Cwd) {
		finish(false)
		h.finishDialogResolve(r, id, false, driver.ErrAnswerNotWritten, reply)
		return
	}
	member, err := h.routeMember(p)
	if err != nil {
		finish(false)
		h.finishDialogResolve(r, id, false, driver.ErrAnswerNotWritten, reply)
		return
	}
	inst, err := h.s.backends.Writer(member.Instance)
	if err != nil || !inst.Capabilities.Steer {
		finish(true)
		h.finishDialogResolve(r, id, false, driver.ErrNotFound, reply)
		return
	}
	route, err := h.resolveRoute(p.ctx, h.routes.active, h.routes.activeThinking)
	if err != nil || member.Instance != route.BackendID {
		finish(false)
		h.finishDialogResolve(r, id, false, driver.ErrAnswerNotWritten, reply)
		return
	}
	v := proto.SubmitParams{
		OperationID: "dialog:" + r.key.ID,
		Text:        action.Text,
		RouteID:     h.routes.active,
		Thinking:    h.routes.activeThinking,
		Intent:      "steer",
	}
	raw := marshal(v)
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
			if err != nil {
				reply(routeError(err))
				return
			}
			if st, ok := res.(proto.OperationStatus); ok {
				switch st.State {
				case "accepted", "completed":
					reply(nil)
					return
				case "unknown":
					reply(problem(proto.CodeUnknown, "answer outcome uncertain; not retried"))
					return
				case "failed":
					if h.steerTurn() != action.TurnID {
						reply(errDialogNotPending)
						return
					}
					if st.Reason != "" {
						reply(logicalUnavailable(st.Reason))
						return
					}
					reply(errDialogNotPending)
					return
				}
			}
			reply(nil)
		},
	}
	if err := h.registerInput(p.ctx, j, raw); err != nil {
		finish(false)
		h.finishDialogResolve(r, id, false, driver.ErrAnswerNotWritten, reply)
		return
	}
	finish(true)
	h.interaction.resolve(r, id, h.routes.writer == r.writer, nil, time.Now())
	h.publish()
}
