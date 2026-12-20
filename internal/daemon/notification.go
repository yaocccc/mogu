package daemon

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
)

// Only the primary dispatch owns a notification. Steers share its execution;
// neither an operation receipt nor a transcript replay starts another one.
type turnNotice struct {
	op, input     string
	started       time.Time
	model         notify.Model
	turn, output  string
	outcome       driver.TurnOutcome
	captureOutput bool // only for a subscribed notification target
}

func (h *handle) beginRouteNotice(j *routeInput) {
	if j.op.Intent != "next" {
		return
	}
	h.routes.notice = h.newNotice(j.publicInput)
	if n := h.routes.notice; n != nil {
		n.op = j.op.ID
		n.model = notify.Model{Provider: j.route.Provider, ID: j.route.Model, Thinking: j.op.Thinking}
	}
}

func (h *handle) newNotice(input string) *turnNotice {
	// A turn and its dialogs must never cross a notification configuration change:
	// pin the generation here; the plugin drops events of any other one.
	b := &h.s.plugins
	h.notificationGeneration = b.notificationGeneration()
	capture := b.notificationSubscribed(h.notificationGeneration, "")
	if !capture && !b.enabled.Load() {
		return nil
	}
	n := &turnNotice{started: time.Now()}
	if capture { // only the configured notification callback can see the payload
		n.input = noticeText("user", input)
		n.captureOutput = b.notificationSubscribed(h.notificationGeneration, "turn.completed")
	}
	return n
}

func (h *handle) dropNotice(op string) {
	if n := h.routes.notice; n != nil && n.op == op {
		h.routes.notice = nil
	}
}

// Direct Pi reports settlement without a turn ID.
func (n *turnNotice) observePi(e pirpc.Event, raw json.RawMessage) {
	switch {
	case e.RunStarted || e.RetryStarted:
		n.output, n.outcome = "", driver.NoTurnEvidence
	case e.AssistantEnded && n.outcome != driver.TurnFailed && n.outcome != driver.TurnInterrupted:
		n.output, n.outcome = "", e.Outcome
		if n.captureOutput && e.Outcome == driver.TurnCompleted {
			n.output = notify.Clip(pi.AssistantText(raw))
		}
	case e.Settled && e.RunFailed:
		n.outcome = e.Outcome
	}
}

// Observe only the live writer, including events that precede the receipt.
// A display item is merely a candidate reply; only TurnEnded supplies a result.
func (n *turnNotice) observe(e driver.Event) {
	switch e.Kind {
	case driver.TurnStarted:
		n.output, n.outcome = "", driver.NoTurnEvidence
	case driver.MessageUpdated:
		if n.captureOutput && e.Display != nil && e.Display.Finished && !e.Display.Failed {
			n.output = notify.Clip(e.Text)
		}
	case driver.StatsUpdated:
		if e.Display != nil && e.Display.Model != "" {
			n.model.ID = e.Display.Model
		}
	case driver.TurnEnded:
		n.turn, n.outcome = e.TurnID, e.Outcome
	}
}

// This runs on the actor, once at the existing settlement boundary. Replayed
// history, interrupted bindings and retries of receipt writes never enter it.
func (h *handle) finishNotice(op, turn string, ok bool) {
	n := h.routes.notice
	if n == nil || n.op != op {
		return
	}
	defer h.dropNotice(op)
	if turn != n.turn {
		return
	}
	var e notify.Event
	switch {
	case ok && n.outcome == driver.TurnCompleted:
		e = h.notification("turn.completed")
		e.Turn.Output = noticeText("assistant", n.output)
	case !ok && n.outcome == driver.TurnInterrupted:
		e = h.notification("turn.cancelled")
	case !ok && n.outcome == driver.TurnFailed:
		e = h.notification("turn.failed")
		e.Error = &notify.Error{Type: "turn_failed", Message: "The backend reported a failed turn."}
	default:
		return
	}
	h.sendNotice(e)
}

func noticeText(role, text string) string {
	v, _, _, _ := handoff.ExportText(role, notify.Clip(text))
	return v
}

func (h *handle) notification(kind string) notify.Event {
	s := &h.state
	e := notify.Event{Event: kind, Session: notify.Session{LogicalID: h.logicalID, CWD: s.Cwd, Title: noticeText("user", s.Name)}}
	if s.Cwd != "" {
		e.Session.Project = filepath.Base(s.Cwd)
	}
	if w := h.routes.writer; w != nil {
		e.Backend = w.Source().Key.Kind
	} else if h.client != nil {
		e.Backend = "pi"
	}
	model := notify.Model{Provider: s.Model.Provider, ID: s.Model.ID, Thinking: s.Thinking}
	if n := h.routes.notice; n != nil {
		e.Turn = &notify.Turn{Input: n.input, DurationMs: time.Since(n.started).Milliseconds()}
		if n.model.ID != "" {
			model = n.model
			if model.Thinking == "" && model.ID == s.Model.ID && model.Provider == s.Model.Provider {
				model.Thinking = s.Thinking
			}
		}
	}
	if model != (notify.Model{}) {
		e.Model = &model
	}
	return e
}
