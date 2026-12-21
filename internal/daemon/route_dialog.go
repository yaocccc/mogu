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
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

type dialogPhase uint8

const (
	dialogPromptable   dialogPhase = iota
	dialogWaitingTrust             // hidden, but still subject to withdrawal and timeout
	dialogClaimed                  // includes uncertain delivery until exact withdrawal or writer loss
	dialogManualRetry              // definitely unwritten; a fresh token requires an explicit answer
)

// Only the actor mutates occurrences. The random public id is never used as a
// native request id; it also separates reconnect/reopen and retry generations.
type routeDialog struct {
	writer           *execution.Session
	key              driver.Answer // immutable identity only
	view             proto.Dialog
	approval, reason string
	question         string
	internal         bool
	phase            dialogPhase
	notified         bool // approval notification already sent for this occurrence
}

func dialogText(s string) bool {
	return len(s) <= 16<<10 && validDialogText(s)
}

func validDialogText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' && r != '\t'
	})
}

func representable(d *driver.Dialog) bool {
	form := d.Form && d.Method != "confirm" && d.ApprovalType == "" && !d.CanApproveOnce
	if q := d.Questionnaire; q != nil && (!form || (d.Method != "select" && d.Method != "input") || len(q.Questions) == 0 || q.Active < 0 || q.Active > len(q.Questions)) {
		return false
	}
	// A form can escape invisible characters in option labels. An internal
	// review may also include an entire batch of escaped answers.
	messageLimit, optionLimit := 16<<10, 1024
	if form {
		optionLimit = 4 << 10
		if d.Internal {
			messageLimit = 256 << 10
		}
	}
	if !form && d.Title == "" && d.Message == "" || !dialogText(d.Title) || len(d.Message) > messageLimit || !validDialogText(d.Message) || !dialogText(d.Placeholder) || !dialogText(d.Prefill) || d.TimeoutMS < 0 || int64(d.TimeoutMS) > int64(30*24*time.Hour/time.Millisecond) {
		return false
	}
	switch d.Method {
	case "confirm", "editor":
		return len(d.Options) == 0
	case "select", "input":
		if d.Method == "select" && len(d.Options) == 0 || len(d.Options) > 64 {
			return false
		}
		for i, opt := range d.Options {
			if opt == "" || len(opt) > optionLimit || !dialogText(opt) || slices.Contains(d.Options[:i], opt) {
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
	r := &routeDialog{writer: w, key: key, approval: d.ApprovalType, reason: d.Reason, internal: d.Internal, question: d.Question, view: proto.Dialog{
		ID: rand.Text(), BindingEpoch: ev.Source.Epoch, Method: d.Method, Title: d.Title, Message: d.Message,
		Options: slices.Clone(d.Options), Questionnaire: d.Questionnaire,
		Placeholder: d.Placeholder, Prefill: d.Prefill,
		TimeoutMS: d.TimeoutMS, Created: time.Now().UnixMilli(), Raw: slices.Clone(d.Display),
	}}
	maputil.Put(&h.routes.dialogs, r.view.ID, r)
	// TrustAll can apply without a pinned path, so check the active writer's
	// opt-in here too. A question or internal form is never a grant.
	if ev.Kind == driver.ApprovalRequested && d.CanApproveOnce && !d.Form && !d.Internal &&
		(d.Method == "confirm" || d.Method == "select") && h.s.supportsDirectoryTrust(h.routes.writerInstance) {
		dir := h.routes.trustDir
		if dir.current() {
			r.view.TrustDirectory = dir.path
		}
		if dir.trusted(h.s.cfg.StateDir) {
			h.approveRouteDialog(r)
			return
		}
		if h.routes.trustPending > 0 && r.view.TrustDirectory != "" {
			r.phase = dialogWaitingTrust
			return
		}
	}
	h.promptRouteDialog(r)
}

func (h *handle) approveRouteDialog(r *routeDialog) {
	a := r.key
	a.ApproveOnce = true
	h.submitRouteAnswer(r, a, nil)
}

func (h *handle) promptRouteDialog(r *routeDialog) {
	h.showRouteDialog(r)
	r.notified = true
	if !r.internal {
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
			if h.routes.writer == r.writer && h.routes.trustDir.path == dir.path {
				h.routes.trustPending--
				h.recheckTrust(dir.path)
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
			// Already displayed approvals on other sessions sharing this cwd
			// are eligible too. Never wait for another actor from an actor.
			h.s.mu.Lock()
			handles := h.s.handlesLocked()
			h.s.mu.Unlock()
			for _, other := range handles {
				if other != h {
					other.post(func() { other.recheckTrust(dir.path) })
				}
			}
		}
	})
}

func (h *handle) recheckTrust(path string) {
	if path == "" || h.routes.trustDir.path != path || h.routes.writer == nil || h.routes.releasing(h.routes.writer) || len(h.routes.dialogs) == 0 {
		return
	}
	h.expireRouteDialogs(time.Now())
	trusted := h.routes.trustDir.trusted(h.s.cfg.StateDir)
	hidden := false
	for _, r := range h.routes.dialogs {
		if r.view.TrustDirectory != path || (r.phase != dialogPromptable && r.phase != dialogWaitingTrust) || r.writer != h.routes.writer {
			continue
		}
		if trusted {
			if r.phase == dialogPromptable {
				h.hideRouteDialog(r.view.ID)
				hidden = true
			}
			h.approveRouteDialog(r)
		} else if r.phase == dialogWaitingTrust && h.routes.trustPending == 0 {
			r.phase = dialogPromptable
			h.promptRouteDialog(r)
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

func (h *handle) hideRouteDialog(id string) {
	h.dialogs = slices.DeleteFunc(h.dialogs, func(d proto.Dialog) bool { return d.ID == id })
}
func (h *handle) removeRouteDialog(id string) {
	delete(h.routes.dialogs, id)
	h.hideRouteDialog(id)
}
func (h *handle) dropRouteDialogs(w *execution.Session) {
	if h.routes.writer == w {
		h.routes.trustPending = 0
		h.routes.trustDir = trustDirectory{}
	}
	changed := false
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
		if r.phase != dialogClaimed && r.expired(now) {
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
	if (r.phase != dialogPromptable && r.phase != dialogManualRetry) || r.expired(time.Now()) {
		h.expireRouteDialogs(time.Now())
		reply(problem(proto.CodeNotFound, "dialog no longer pending"))
		return
	}
	a := r.key
	switch {
	case v.Answer != nil || v.Page != nil:
		if v.Value != nil || v.Confirmed != nil || v.Cancelled || v.TrustDirectory || !driver.ValidQuestionReply(r.view.Questionnaire, v.Page, v.Answer) {
			reply(problem(proto.CodeBadRequest, "invalid questionnaire response"))
			return
		}
		a.Answer, a.Page = v.Answer, v.Page
	case v.TrustDirectory:
		if r.view.TrustDirectory == "" || r.view.TrustDirectory != h.routes.trustDir.path || !h.routes.trustDir.current() || v.Cancelled || v.Confirmed != nil || v.Value != nil {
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
	r.phase = dialogClaimed
	id := r.view.ID
	automatic := reply == nil
	grant := !automatic && a.ApproveOnce
	if automatic {
		reply = func(error) {}
	} else if grant {
		h.routes.trustPending++
	}
	h.invokeRouteAnswer(r.writer, a, func(err error) {
		if grant {
			if h.routes.writer != r.writer || h.routes.releasing(r.writer) || h.routes.trustDir.path != r.view.TrustDirectory {
				reply(logicalUnavailable("stale_binding"))
				return
			}
			if err == nil {
				h.saveRouteTrust(r, reply)
			} else {
				h.routes.trustPending--
				h.recheckTrust(r.view.TrustDirectory)
			}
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
			r.phase = dialogManualRetry
			r.view.ID = rand.Text()
			h.routes.dialogs[r.view.ID] = r
			h.showRouteDialog(r)
			if automatic && !r.notified && !r.internal {
				r.notified = true
				h.notifyDialog(&r.view, r.approval, r.reason, r.question)
			}
			reply(logicalUnavailable("answer_not_written"))
		case err == nil:
			if !grant {
				reply(nil)
			}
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
