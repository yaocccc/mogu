package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

// routeTrust owns directory-trust binding, in-memory session trust, and bounded
// approval/decline counters for one session actor.
type routeTrust struct {
	trustDir       trustDirectory
	sessionTrusted bool // survives writer release for this logical session; cleared on daemon restart
	trustPending   int  // explicit session-trust approvals still in flight on current writer
	declining      int  // bounded fallback native cancellations
}

func (s *Server) sessionTrusted(logicalID string) bool {
	if s == nil || logicalID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trustedSessions[logicalID]
}

func (s *Server) trustSession(logicalID string) {
	if s == nil || logicalID == "" {
		return
	}
	s.mu.Lock()
	maputil.Put(&s.trustedSessions, logicalID, true)
	s.mu.Unlock()
}

func (s *Server) forgetSessionTrust(logicalID string) {
	if s == nil || logicalID == "" {
		return
	}
	s.mu.Lock()
	delete(s.trustedSessions, logicalID)
	s.mu.Unlock()
}

func (h *handle) isSessionTrusted() bool {
	return h.routes.sessionTrusted || h.s.sessionTrusted(h.logicalID)
}

func (h *handle) grantSessionTrust() {
	h.routes.sessionTrusted = true
	h.s.trustSession(h.logicalID)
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
	// Global trustAll, backend trustAll, and in-memory session trust apply even
	// without a pinned directory, so check the active writer's opt-in and scope.
	scope, ok := h.s.directoryTrustScope(h.routes.writerInstance)
	if !ok {
		return dialogTrust{}
	}
	trusted := h.isSessionTrusted() || h.routes.trustDir.trustedFor(h.s.cfg.StateDir, scope)
	return dialogTrust{offer: true, trusted: trusted, pending: h.routes.trustPending > 0}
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
	if h.routes.writer == nil || h.routes.releasing(h.routes.writer) || !h.interaction.active() {
		return
	}
	h.expireRouteDialogs(time.Now())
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
	automatic := reply == nil
	grant := !automatic && a.ApproveOnce
	if automatic {
		reply = func(error) {}
	} else if grant {
		h.routes.trustPending++
	}
	h.invokeRouteAnswer(r.writer, a, func(err error) {
		if grant && (h.routes.writer != r.writer || h.routes.releasing(r.writer)) {
			if h.routes.writer == r.writer && h.routes.trustPending > 0 {
				h.routes.trustPending--
				h.recheckSessionTrust()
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
		result, pending := h.interaction.resolve(r, id, h.routes.writer == r.writer, err, time.Now())
		if grant {
			if h.routes.writer == r.writer && h.routes.trustPending > 0 {
				h.routes.trustPending--
			}
			if err == nil {
				h.grantSessionTrust()
			}
			h.recheckSessionTrust()
		}
		switch result {
		case dialogRetry:
			h.promptRouteDialog(r)
			reply(logicalUnavailable("answer_not_written"))
		case dialogAccepted:
			if pending {
				h.publish()
			}
			reply(nil)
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
	}, func() { reply(problem(proto.CodeUnknown, "writer closed; answer not retried")) })
}
