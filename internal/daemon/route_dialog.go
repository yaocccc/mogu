package daemon

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// Only the actor mutates occurrences. The random public id is never used as a
// native request id; it also separates reconnect/reopen and retry generations.
type routeDialog struct {
	writer           *execution.Session
	key              driver.Answer // immutable identity only
	view             proto.Dialog
	approval, reason string
	claimed, waiting bool
	notified         bool // approval webhook already sent for this occurrence
}

// A native resolution may precede the responder callback. Track explicit
// trust attempts independently of the lifetime of the initiating dialogs.
type routeTrust struct {
	writer  *execution.Session
	pending int
	granted bool
}

func dialogText(s string) bool {
	return len(s) <= 16<<10 && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' && r != '\t'
	})
}

func representable(d *driver.Dialog) bool {
	if d.Title == "" && d.Message == "" || !dialogText(d.Title) || !dialogText(d.Message) || !dialogText(d.Placeholder) || !dialogText(d.Prefill) || d.TimeoutMS < 0 || int64(d.TimeoutMS) > int64(30*24*time.Hour/time.Millisecond) {
		return false
	}
	switch d.Method {
	case "confirm", "input", "editor":
		return len(d.Options) == 0
	case "select":
		if len(d.Options) == 0 || len(d.Options) > 64 {
			return false
		}
		for i, opt := range d.Options {
			if opt == "" || len(opt) > 1024 || !dialogText(opt) || slices.Contains(d.Options[:i], opt) {
				return false
			}
		}
		return true
	}
	return false
}

func (h *handle) routeDialogEvent(w *execution.Session, ev driver.Event) {
	d := ev.Dialog
	if d == nil || d.ID == "" {
		return
	}
	key := driver.Answer{ID: d.ID, Source: ev.Source, TurnID: ev.TurnID, ItemID: ev.ItemID}
	for id, r := range h.routes.dialogs {
		if r.writer == w && r.key.ID == key.ID {
			if ev.Kind == driver.ApprovalEnded && r.key.TurnID == key.TurnID && r.key.ItemID == key.ItemID {
				h.removeRouteDialog(id)
				h.publish()
				h.pumpRoute()
			}
			return
		}
	}
	if ev.Kind == driver.ApprovalEnded {
		return
	}
	if !representable(d) || ev.TurnID == "" || len(h.routes.dialogs) >= 16 {
		// Do not transform an unrepresentable approval into a blanket grant.
		h.declineRouteDialog(w, key)
		return
	}
	if h.routes.dialogs == nil {
		h.routes.dialogs = make(map[string]*routeDialog)
	}
	r := &routeDialog{writer: w, key: key, approval: d.ApprovalType, reason: d.Reason, view: proto.Dialog{
		ID: rand.Text(), BindingEpoch: ev.Source.Epoch, Method: d.Method, Title: d.Title, Message: d.Message,
		CanTrustSession: d.CanTrustSession && (d.Method == "confirm" || d.Method == "select"),
		Options:         slices.Clone(d.Options), Placeholder: d.Placeholder, Prefill: d.Prefill,
		TimeoutMS: d.TimeoutMS, Created: time.Now().UnixMilli(),
	}}
	h.routes.dialogs[r.view.ID] = r
	h.dispatchRouteDialog(r)
}

func (h *handle) dispatchRouteDialog(r *routeDialog) {
	if t := h.routes.trust; r.view.CanTrustSession && t != nil && t.writer == r.writer {
		if !t.granted {
			// This request raced the reply. Keep it subject to withdrawal
			// and expiry, but neither grant nor notify before the outcome.
			r.waiting = true
			return
		}
		a := r.key
		a.ApproveOnce = true
		h.submitRouteAnswer(r, a, nil)
		return
	}
	h.showRouteDialog(r)
	r.notified = true
	h.notifyDialog(&r.view, r.approval, r.reason)
}

func (h *handle) finishRouteTrust(t *routeTrust, success bool) {
	if h.routes.trust != t || h.routes.writer != t.writer {
		return // dropped or replaced while the answer was in flight
	}
	t.pending--
	if t.granted || !success && t.pending > 0 {
		return
	}
	t.granted = success
	if !success {
		h.routes.trust = nil
	}
	h.expireRouteDialogs(time.Now())
	hidden := false
	for _, r := range h.routes.dialogs {
		if r.writer != t.writer {
			continue
		}
		switch {
		case r.waiting:
			r.waiting = false
			h.dispatchRouteDialog(r)
		case success && r.view.CanTrustSession && !r.claimed:
			// Trust covers approvals already on screen, whatever their
			// type. Claimed ones (including refusals) keep their answer.
			h.hideRouteDialog(r.view.ID)
			hidden = true
			h.dispatchRouteDialog(r)
		}
	}
	if hidden {
		h.publish()
	}
}

func (h *handle) showRouteDialog(r *routeDialog) {
	h.dialogs = append(h.dialogs, r.view)
	h.notifySubmitter(h.routes.sending)
	h.publish()
}

// A logical-history-only peer may still receive revisions and waiting status,
// but not the actionable request (including its command, scope and token).
func (h *handle) withoutRouteDialogs(meta proto.SessionMeta) proto.SessionMeta {
	if len(h.routes.dialogs) != 0 || len(h.routes.questions) > 0 {
		meta.Dialogs = slices.DeleteFunc(slices.Clone(meta.Dialogs), func(d proto.Dialog) bool { return h.routes.dialogs[d.ID] != nil || h.asyncIndex(d.ID) >= 0 })
	}
	return meta
}
func (h *handle) hideRouteDialog(id string) {
	h.dialogs = slices.DeleteFunc(h.dialogs, func(d proto.Dialog) bool { return d.ID == id })
}
func (h *handle) removeRouteDialog(id string) {
	delete(h.routes.dialogs, id)
	h.hideRouteDialog(id)
}
func (h *handle) dropRouteDialogs(w *execution.Session) {
	if t := h.routes.trust; t != nil && t.writer == w {
		h.routes.trust = nil
	}
	changed := false
	if w != nil && len(h.routes.questions) > 0 && h.routes.questions[0].source == w.Source() {
		h.routes.questions = nil
		changed = true
	}
	for id, r := range h.routes.dialogs {
		if r.writer == w {
			h.removeRouteDialog(id)
			changed = true
		}
	}
	if changed {
		h.publish()
	}
}
func (r *routeDialog) expired(now time.Time) bool {
	return r.view.TimeoutMS > 0 && now.UnixMilli() >= r.view.Created+int64(r.view.TimeoutMS)
}
func (h *handle) expireRouteDialogs(now time.Time) {
	for id, r := range h.routes.dialogs {
		if !r.claimed && r.expired(now) {
			h.removeRouteDialog(id)
			h.publish()
			h.declineRouteDialog(r.writer, r.key)
		}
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
func (p *peer) nativeDialogsEnabled() bool { return p.routes.Load() && p.logical.Load() }
func (h *handle) answerRouteDialog(p *peer, id uint64, v proto.DialogResponse, r *routeDialog) {
	reply := func(err error) { p.reply(id, nil, err) }
	if _, sub := h.subs[p]; !sub || !p.nativeDialogsEnabled() {
		reply(logicalUnavailable("negotiated_subscription_required"))
		return
	}
	if v.BindingEpoch == nil || *v.BindingEpoch != r.key.Source.Epoch || h.routes.writer != r.writer {
		reply(logicalUnavailable("stale_binding"))
		return
	}
	if r.claimed || r.waiting || r.expired(time.Now()) {
		h.expireRouteDialogs(time.Now())
		reply(problem(proto.CodeNotFound, "dialog no longer pending"))
		return
	}
	a := r.key
	switch {
	case v.TrustSession:
		if !r.view.CanTrustSession || v.Cancelled || v.Confirmed != nil || v.Value != nil {
			reply(problem(proto.CodeBadRequest, "invalid trust response"))
			return
		}
		a.ApproveOnce = true
	case v.Cancelled && v.Confirmed == nil && v.Value == nil:
		a.Cancelled = true
	case !v.Cancelled && v.Confirmed != nil && v.Value == nil && r.view.Method == "confirm":
		a.Confirmed = v.Confirmed
	case !v.Cancelled && v.Confirmed == nil && v.Value != nil && (r.view.Method == "input" || r.view.Method == "editor" || r.view.Method == "select" && slices.Contains(r.view.Options, *v.Value)) && len(*v.Value) <= 64<<10:
		a.Value = v.Value
	default:
		reply(problem(proto.CodeBadRequest, "invalid dialog response"))
		return
	}
	h.hideRouteDialog(v.Dialog)
	h.publish()
	h.submitRouteAnswer(r, a, reply)
}

// Both manual and trusted replies pass through the identical native gate.
// A nil reply marks an automatic answer with no client RPC to complete.
func (h *handle) submitRouteAnswer(r *routeDialog, a driver.Answer, reply func(error)) {
	r.claimed = true
	id := r.view.ID
	automatic := reply == nil
	var attempt *routeTrust
	if automatic {
		reply = func(error) {}
	} else if a.ApproveOnce {
		if h.routes.trust == nil || h.routes.trust.writer != r.writer {
			h.routes.trust = &routeTrust{writer: r.writer}
		}
		attempt = h.routes.trust
		attempt.pending++
	}
	h.invokeRouteAnswer(r.writer, a, func(err error) {
		if attempt != nil {
			h.finishRouteTrust(attempt, err == nil)
		}
		pending := h.routes.dialogs[id] == r && h.routes.writer == r.writer
		unknown := errors.Is(err, driver.ErrDeliveryUnknown)
		notWritten := !unknown && errors.Is(err, driver.ErrAnswerNotWritten)
		expired := r.expired(time.Now())
		ended := !unknown && (errors.Is(err, driver.ErrClosed) || errors.Is(err, driver.ErrNotFound))
		// An uncertain reply is no longer actionable but the request may
		// still hold the native tool. Keep it busy until exact withdrawal or
		// writer loss; a turn-level notification is not request resolution.
		if pending && (err == nil || notWritten || ended) {
			delete(h.routes.dialogs, id)
			if !notWritten {
				h.publish()
			}
		}
		switch {
		case pending && notWritten && !expired:
			r.claimed = false
			r.view.ID = rand.Text()
			h.routes.dialogs[r.view.ID] = r
			h.showRouteDialog(r)
			if automatic && !r.notified {
				r.notified = true
				h.notifyDialog(&r.view, r.approval, r.reason)
			}
			reply(logicalUnavailable("answer_not_written"))
		case err == nil:
			reply(nil)
			if pending {
				h.pumpRoute()
			}
		case notWritten || ended:
			if pending && notWritten && expired {
				h.declineRouteDialog(r.writer, r.key)
			}
			reply(problem(proto.CodeNotFound, "dialog no longer pending"))
		default:
			reply(problem(proto.CodeUnknown, "answer outcome uncertain; not retried"))
		}
	}, func() { reply(problem(proto.CodeUnknown, "writer closed; answer not retried")) })
}
