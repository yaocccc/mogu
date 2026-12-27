package daemon

import (
	"crypto/rand"
	"errors"
	"iter"
	"maps"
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

// sessionInteraction belongs to the session actor. All native occurrences
// fence idle and dispatch, but only visible prompts contribute to waiting.
type sessionInteraction struct {
	dialogs  map[string]*routeDialog // public token -> exact native occurrence
	visible  []proto.Dialog          // presentation order
	statuses map[string]string
	widgets  []proto.Widget

	dialogChanged bool // includes resolution of a hidden claim
}

func (s *sessionInteraction) active() bool { return len(s.dialogs) != 0 }

func (s *sessionInteraction) project(m *proto.SessionMeta) {
	if len(s.visible) > 0 {
		m.Status = proto.StatusWaiting
	}
	m.Dialogs = slices.Clone(s.visible)
	m.Statuses = maps.Clone(s.statuses)
	m.Widgets = slices.Clone(s.widgets)
}

func (s *sessionInteraction) clearPanels() {
	s.statuses, s.widgets = nil, nil
}

func (s *sessionInteraction) updatePanel(u *driver.PanelUpdate) bool {
	switch u.Kind {
	case "status":
		if s.statuses == nil {
			s.statuses = map[string]string{}
		}
		if u.Text == "" {
			delete(s.statuses, u.Key)
		} else {
			s.statuses[u.Key] = u.Text
		}
	case "widget":
		w := proto.Widget{Key: u.Key, Lines: u.Lines, Placement: u.Placement}
		i := slices.IndexFunc(s.widgets, func(v proto.Widget) bool { return v.Key == w.Key })
		if w.Lines == nil {
			if i >= 0 {
				s.widgets = slices.Delete(s.widgets, i, i+1)
			}
		} else if i < 0 {
			s.widgets = append(s.widgets, w)
		} else {
			s.widgets[i] = w
		}
	default:
		return false
	}
	return true
}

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
	expiresAt        time.Time // monotonic deadline; prevents sub-ms truncation preceding adapter expiry
	approval, reason string
	question         string
	internal         bool
	phase            dialogPhase
	manualReply      bool // claimed by a client, not a session-trust grant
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
	if q := d.Questionnaire; q != nil {
		maxActive := len(q.Questions)
		if len(q.Questions) == 1 {
			maxActive = 0
		}
		if !form || (d.Method != "select" && d.Method != "input") || len(q.Questions) == 0 || q.Active < 0 || q.Active > maxActive || len(q.Message) > 4<<10 || !validDialogText(q.Message) || !dialogText(q.Problem) || !dialogText(q.Submit) {
			return false
		}
		for _, item := range q.Questions {
			if item.Question == "" || !dialogText(item.Question) || !dialogText(item.Label) || len(item.Options) > 64 || item.NoCustom && len(item.Options) == 0 {
				return false
			}
			if len(item.OptionDescriptions) != 0 && len(item.OptionDescriptions) != len(item.Options) {
				return false
			}
			for i, opt := range item.Options {
				if opt == "" || len(opt) > 4<<10 || !dialogText(opt) || slices.Contains(item.Options[:i], opt) {
					return false
				}
			}
			for _, desc := range item.OptionDescriptions {
				if len(desc) > 4<<10 || !dialogText(desc) {
					return false
				}
			}
		}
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

type dialogAction uint8

const (
	dialogIgnore dialogAction = iota
	dialogWithdraw
	dialogDecline
	dialogPrompt
	dialogApprove
)

// The actor owns in-memory session trust, directory binding, and any
// session-trust grant in flight. Only eligible approvals consult that policy,
// never questions or forms.
type dialogTrust struct {
	offer   bool
	trusted bool
	pending bool
}

func (s *sessionInteraction) receive(w *execution.Session, ev driver.Event, activeOp string, checkTrust func() dialogTrust) (*routeDialog, dialogAction) {
	d := ev.Dialog
	if d == nil || d.ID == "" {
		return nil, dialogIgnore
	}
	key := driver.Answer{ID: d.ID, Source: ev.Source, TurnID: ev.TurnID, OperationID: ev.OperationID, ItemID: ev.ItemID}
	for id, r := range s.dialogs {
		if r.writer == w && r.key.ID == key.ID {
			if ev.Kind == driver.ApprovalEnded && r.key.TurnID == key.TurnID && r.key.OperationID == key.OperationID && r.key.ItemID == key.ItemID {
				s.remove(id)
				return r, dialogWithdraw
			}
			return nil, dialogIgnore
		}
	}
	if ev.Kind == driver.ApprovalEnded {
		return nil, dialogIgnore
	}
	correlated := ev.TurnID != "" || ev.OperationID != "" && ev.OperationID == activeOp
	if !representable(d) || !correlated || len(s.dialogs) >= 16 {
		// Do not transform an unrepresentable approval into a blanket grant.
		return &routeDialog{writer: w, key: key}, dialogDecline
	}
	now := time.Now()
	var expiresAt time.Time
	if d.TimeoutMS > 0 {
		expiresAt = now.Add(time.Duration(d.TimeoutMS) * time.Millisecond)
	}
	r := &routeDialog{writer: w, key: key, approval: d.ApprovalType, reason: d.Reason, internal: d.Internal, question: d.Question, expiresAt: expiresAt, view: proto.Dialog{
		ID: rand.Text(), BindingEpoch: ev.Source.Epoch, Method: d.Method, Title: d.Title, Message: d.Message,
		Options: slices.Clone(d.Options), Questionnaire: d.Questionnaire,
		Placeholder: d.Placeholder, Prefill: d.Prefill,
		TimeoutMS: d.TimeoutMS, Created: now.UnixMilli(), Raw: slices.Clone(d.Display),
	}}
	maputil.Put(&s.dialogs, r.view.ID, r)
	if ev.Kind == driver.ApprovalRequested && d.CanApproveOnce && !d.Form && !d.Internal &&
		(d.Method == "confirm" || d.Method == "select") {
		trust := checkTrust()
		r.view.TrustSession = trust.offer
		if trust.trusted {
			s.claim(r)
			return r, dialogApprove
		}
		if trust.pending && trust.offer {
			r.phase = dialogWaitingTrust
			return r, dialogIgnore
		}
	}
	s.show(r, dialogPromptable)
	return r, dialogPrompt
}

func (s *sessionInteraction) show(r *routeDialog, phase dialogPhase) {
	r.phase = phase
	s.dialogChanged = true
	s.visible = append(s.visible, r.view)
}

func (s *sessionInteraction) hide(id string) {
	s.dialogChanged = true
	s.visible = slices.DeleteFunc(s.visible, func(d proto.Dialog) bool { return d.ID == id })
}

func (s *sessionInteraction) claim(r *routeDialog) {
	s.hide(r.view.ID)
	r.phase = dialogClaimed
}

func (s *sessionInteraction) remove(id string) {
	delete(s.dialogs, id)
	s.hide(id)
}

func (s *sessionInteraction) drop(w *execution.Session) bool {
	changed := false
	for id, r := range s.dialogs {
		if r.writer == w {
			s.remove(id)
			changed = true
		}
	}
	return changed
}

// Yield each transition in place so the actor can publish each new prompt,
// but batch the removal of previously visible approvals. A manual retry
// cannot be claimed by a subsequent trust grant.
func (s *sessionInteraction) recheckTrust(w *execution.Session, trust dialogTrust) iter.Seq2[*routeDialog, bool] {
	return func(yield func(*routeDialog, bool) bool) {
		for _, r := range s.dialogs {
			if r.writer != w || !r.view.TrustSession || (r.phase != dialogPromptable && r.phase != dialogWaitingTrust) {
				continue
			}
			visible := r.phase == dialogPromptable
			if trust.trusted {
				s.claim(r)
			} else if !visible && !trust.pending {
				s.show(r, dialogPromptable)
			} else {
				continue
			}
			if !yield(r, visible) {
				return
			}
		}
	}
}

func (r *routeDialog) deadline() time.Time {
	if r.view.TimeoutMS <= 0 {
		return time.Time{}
	}
	if !r.expiresAt.IsZero() {
		return r.expiresAt
	}
	return time.UnixMilli(r.view.Created + int64(r.view.TimeoutMS))
}

func (r *routeDialog) expired(now time.Time) bool {
	at := r.deadline()
	return !at.IsZero() && !now.Before(at)
}

// Hidden approvals retain their original deadline. A claimed answer may
// already have reached the backend, so never cancel it on a local timer.
func (s *sessionInteraction) nextDeadline() time.Time {
	var next time.Time
	for _, r := range s.dialogs {
		if r.phase != dialogClaimed {
			if at := r.deadline(); !at.IsZero() && (next.IsZero() || at.Before(next)) {
				next = at
			}
		}
	}
	return next
}

func (s *sessionInteraction) expire(now time.Time) iter.Seq[*routeDialog] {
	return func(yield func(*routeDialog) bool) {
		for id, r := range s.dialogs {
			if r.phase != dialogClaimed && r.expired(now) {
				s.remove(id)
				if !yield(r) {
					return
				}
			}
		}
	}
}

func (s *sessionInteraction) lookup(id string) *routeDialog { return s.dialogs[id] }

var errDialogNotPending = problem(proto.CodeNotFound, "dialog no longer pending")

func (s *sessionInteraction) claimReply(r *routeDialog, v proto.DialogResponse) (driver.Answer, error) {
	if s.dialogs[v.Dialog] != r || (r.phase != dialogPromptable && r.phase != dialogManualRetry) || r.expired(time.Now()) {
		return driver.Answer{}, errDialogNotPending
	}
	a := r.key
	switch {
	case v.Answer != nil || v.Page != nil:
		if v.Value != nil || v.Confirmed != nil || v.Cancelled || v.TrustSession || !driver.ValidQuestionReply(r.view.Questionnaire, v.Page, v.Answer) {
			return driver.Answer{}, problem(proto.CodeBadRequest, "invalid questionnaire response")
		}
		a.Answer, a.Page = v.Answer, v.Page
	case v.TrustSession:
		if !r.view.TrustSession || v.Cancelled || v.Confirmed != nil || v.Value != nil {
			return driver.Answer{}, problem(proto.CodeBadRequest, "invalid trust response")
		}
		a.ApproveOnce = true
	case v.Cancelled && v.Confirmed == nil && v.Value == nil:
		a.Cancelled = true
	case !v.Cancelled && v.Confirmed != nil && v.Value == nil && r.view.Method == "confirm":
		a.Confirmed = v.Confirmed
	case !v.Cancelled && v.Confirmed == nil && v.Value != nil && (r.view.Method == "input" || r.view.Method == "editor" || r.view.Method == "select" && slices.Contains(r.view.Options, *v.Value)) && len(*v.Value) <= 64<<10:
		a.Value = v.Value
	default:
		return driver.Answer{}, problem(proto.CodeBadRequest, "invalid dialog response")
	}
	s.claim(r)
	r.manualReply = true
	return a, nil
}

type dialogResolution uint8

const (
	dialogUncertain dialogResolution = iota
	dialogAccepted
	dialogEnded
	dialogRetry
	dialogExpired
)

// A late completion still answers the original RPC, but only a matching
// writer, occurrence and public token may change the session. The bool
// reports whether this claim was still pending.
func (s *sessionInteraction) resolve(r *routeDialog, id string, current bool, err error, now time.Time) (dialogResolution, bool) {
	pending := current && s.dialogs[id] == r && r.phase == dialogClaimed
	unknown := errors.Is(err, driver.ErrDeliveryUnknown)
	notWritten := !unknown && errors.Is(err, driver.ErrAnswerNotWritten)
	ended := !unknown && (errors.Is(err, driver.ErrClosed) || errors.Is(err, driver.ErrNotFound))
	if err != nil && !notWritten && !ended {
		// A turn end is not request resolution: keep the hidden claim
		// until exact withdrawal or writer loss.
		return dialogUncertain, pending
	}
	if pending {
		s.remove(id)
	}
	switch {
	case err == nil:
		return dialogAccepted, pending
	case !pending || !notWritten:
		return dialogEnded, pending
	case r.expired(now):
		return dialogExpired, true
	default:
		r.view.ID = rand.Text()
		s.dialogs[r.view.ID] = r
		s.show(r, dialogManualRetry)
		return dialogRetry, true
	}
}
