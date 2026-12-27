package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// routeTrust owns directory-trust binding and bounded approval/decline counters
// for one session actor. In-memory session trust is keyed by logicalID on Server.
type routeTrust struct {
	trustDir     trustDirectory
	trustPending int // explicit session-trust approvals still in flight on current writer
	declining    int // bounded fallback native cancellations
}

func (s *Server) sessionTrusted(logicalID string) bool {
	if logicalID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trustedSessions[logicalID]
}

func (s *Server) trustSession(logicalID string) {
	if logicalID == "" {
		return
	}
	s.mu.Lock()
	maputil.Put(&s.trustedSessions, logicalID, true)
	s.mu.Unlock()
}

func (s *Server) forgetSessionTrust(logicalID string) {
	if logicalID == "" {
		return
	}
	s.mu.Lock()
	delete(s.trustedSessions, logicalID)
	s.mu.Unlock()
}

func (h *handle) writerAcceptsTrust(w *execution.Session) bool {
	return w != nil && h.routes.writer == w && !h.routes.releasing(w) && !h.routes.cleanupFenced && w.Active()
}

func (h *handle) routeDialogEvent(w *execution.Session, ev driver.Event) {
	var op string
	if w.CanStartRequest() && h.routes.hasRequest(ev.OperationID) {
		op = ev.OperationID
	}
	r, action := h.interaction.receive(w, ev, op, h.dialogTrust)
	switch action {
	case dialogWithdraw:
		h.publish()
		h.drainTailHistory()
	case dialogDecline:
		h.declineRouteDialog(w, r.key)
	case dialogApprove:
		h.approveRouteDialog(r)
	case dialogPrompt:
		h.promptRouteDialog(r)
	}
}

func (h *handle) dialogTrust() dialogTrust {
	// Global trustAll, backend trustAll, and in-memory session trust apply even
	// without a pinned directory, so check the active writer's opt-in and scope.
	scope, ok := h.s.directoryTrustScope(h.routes.writerInstance)
	if !ok {
		return dialogTrust{}
	}
	trusted := h.s.sessionTrusted(h.logicalID) || h.routes.trustDir.trustedFor(h.s.cfg.StateDir, scope)
	return dialogTrust{offer: h.logicalID != "", trusted: trusted, pending: h.routes.trustPending > 0}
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

func (h *handle) recheckSessionTrust() {
	if !h.writerAcceptsTrust(h.routes.writer) {
		return
	}
	h.expireRouteDialogs(time.Now())
	if !h.interaction.active() {
		return
	}
	trust := h.dialogTrust()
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
	h.invokeRouteAnswer(w, a, func(error) { h.routes.declining-- }, nil)
}
func (h *handle) invokeRouteAnswer(w *execution.Session, a driver.Answer, done func(error), lost func()) {
	h.goWithTimeout(h.s.ctx, 5*time.Second, func(ctx context.Context) {
		err := w.Answer(ctx, a)
		if !h.post(func() { done(err) }) && lost != nil {
			lost()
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
	a, err := h.interaction.claimReply(r, v)
	if err != nil {
		if err == errDialogNotPending {
			h.expireRouteDialogs(time.Now())
		}
		reply(err)
		return
	}
	h.publish()
	h.submitRouteAnswer(r, a, reply)
}

// Both manual and trusted replies pass through the identical native gate.
// A nil reply marks an automatic answer with no client RPC to complete.
func (h *handle) submitRouteAnswer(r *routeDialog, a driver.Answer, reply func(error)) {
	id := r.view.ID
	grant := reply != nil && a.ApproveOnce
	if reply == nil {
		reply = func(error) {}
	} else if grant {
		h.routes.trustPending++
	}
	h.invokeRouteAnswer(r.writer, a, func(err error) {
		current := h.routes.writer == r.writer
		staleGrant := grant && !h.writerAcceptsTrust(r.writer)
		result, pending := h.interaction.resolve(r, id, current, err, time.Now())
		if grant {
			if current && h.routes.trustPending > 0 {
				h.routes.trustPending--
			}
			if !staleGrant && err == nil {
				h.s.trustSession(h.logicalID)
			}
			if !staleGrant && (err == nil || h.routes.trustPending == 0) {
				h.recheckSessionTrust()
			}
		}
		var replyErr error
		switch result {
		case dialogRetry:
			h.promptRouteDialog(r)
			replyErr = logicalUnavailable("answer_not_written")
		case dialogAccepted, dialogEnded:
			if pending {
				h.publish()
			}
			if result == dialogEnded {
				replyErr = errDialogNotPending
			}
		case dialogExpired:
			h.publish()
			h.declineRouteDialog(r.writer, r.key)
			replyErr = errDialogNotPending
		default:
			replyErr = problem(proto.CodeUnknown, "answer outcome uncertain; not retried")
		}
		if staleGrant {
			replyErr = logicalUnavailable("stale_binding")
		}
		reply(replyErr)
		if !staleGrant && result == dialogAccepted && pending {
			h.drainTailHistory()
		}
	}, func() { reply(problem(proto.CodeUnknown, "writer closed; answer not retried")) })
}
