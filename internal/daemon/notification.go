package daemon

import (
	"cmp"
	"crypto/sha256"
	"path/filepath"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/proto"
)

// Only the primary dispatch owns a notification. Steers share its execution;
// neither an operation receipt nor a transcript replay starts another one.
type turnNotice struct {
	op, input     string
	started       time.Time
	model         notify.Model
	turn, output  string
	ended         bool
	captureOutput bool // subscribed notification target or delegated result
	delegatedAt   int64

	// Compare full messages, not the clipped notification or listing summary.
	lastReport   *[sha256.Size]byte
	outputDigest [sha256.Size]byte
}

func reportDigest(text string) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.TrimSpace(text)))
}

func (h *handle) beginRouteNotice(j *routeInput) {
	if j.op.Intent != "next" {
		return
	}
	h.routes.wakeOperation = ""
	if j.wakeAfter != 0 {
		h.routes.wakeOperation = j.op.ID
	}
	if h.delegatedBy != "" {
		h.routes.delegateOrigin = j.delegatedAt
		if h.routes.delegateOrigin == 0 {
			h.routes.delegateOrigin = time.Now().UnixNano()
		}
	}

	// A turn and its dialogs must never cross a notification configuration change:
	// pin the generation here; the plugin drops events of any other one.
	b := &h.s.plugins
	h.notificationGeneration = b.notificationGeneration()
	capture := b.notificationSubscribed(h.notificationGeneration, "")
	if !j.op.Delegated && !capture && !b.enabled.Load() {
		h.routes.notice = nil
		return
	}
	n := &turnNotice{
		op: j.op.ID, started: time.Now(), delegatedAt: j.delegatedAt,
		model:         notify.Model{Provider: j.route.Provider, ID: j.route.Model, Thinking: j.op.Thinking},
		captureOutput: j.op.Delegated || capture && b.notificationSubscribed(h.notificationGeneration, "turn.completed"),
	}
	if capture && !j.v.Handoff && j.wakeAfter == 0 && !j.op.Delegated {
		n.input = noticeText("user", j.v.Text)
	}
	h.routes.notice = n
}

func (h *handle) dropNotice(op string) {
	if n := h.routes.notice; n != nil && n.op == op {
		h.routes.notice = nil
	}
}

// Observe only the live writer, including events that precede the receipt.
// A display item is merely a candidate reply; only TurnEnded supplies a result.
func (n *turnNotice) observe(e driver.Event) {
	switch e.Kind {
	case driver.TurnStarted:
		n.output, n.turn, n.ended = "", "", false
		n.outputDigest = [sha256.Size]byte{}
	case driver.MessageUpdated:
		if n.captureOutput && e.Display != nil && e.Display.Finished && !e.Display.Failed {
			n.setOutput(e.Text)
		}
	case driver.StatsUpdated:
		if e.Display != nil && e.Display.Model != "" {
			n.model.ID = e.Display.Model
		}
	case driver.TurnEnded:
		n.turn, n.ended = e.TurnID, true
	}
}

func (n *turnNotice) setOutput(text string) {
	n.output = notify.Clip(text)
	if n.delegatedAt != 0 {
		n.outputDigest = reportDigest(text)
	}
}

// This runs once on the actor at settlement, after a successful receipt
// write for delegated turns. Replaying history never emits a notification.
func (h *handle) finishNotice(op *catalog.Operation, turn string, outcome driver.TurnOutcome) {
	n := h.routes.notice
	if n == nil || n.op != op.ID {
		return
	}
	defer h.dropNotice(op.ID)
	if !n.ended || turn != n.turn {
		return
	}
	var e notify.Event
	switch outcome {
	case driver.TurnCompleted:
		e = h.notification("turn.completed")
		e.Turn.Output = noticeText("assistant", n.output)
	case driver.TurnInterrupted:
		e = h.notification("turn.cancelled")
	case driver.TurnFailed:
		e = h.notification("turn.failed")
		e.Error = &notify.Error{Type: "turn_failed", Message: "The backend reported a failed turn."}
	default:
		return
	}
	if n.delegatedAt != 0 {
		h.reportDelegation(n, op.State, op.Reason)
		if outcome == driver.TurnCompleted {
			return // The result belongs to the parent, not a separate user notification.
		}
	}
	h.sendNotice(e)
}

func noticeText(role, text string) string {
	v, _, _, _ := handoff.ExportText(role, notify.Clip(text))
	return v
}

func (h *handle) notification(kind string) notify.Event {
	s := &h.state
	e := notify.Event{Event: kind, Session: notify.Session{LogicalID: h.logicalID, CWD: s.Cwd, Title: noticeText("user", cmp.Or(s.IndexName, s.NativeName))}}
	if s.Cwd != "" {
		e.Session.Project = filepath.Base(s.Cwd)
	}
	if w := h.routes.writer; w != nil {
		e.Backend = w.Source().Key.Kind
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

// Only new, actionable requests reach this hook. In particular an answer
// retry, a snapshot, and restoring a dialog on reconnect are not requests.
func (h *handle) notifyDialog(d *proto.Dialog, approval, reason, question string) {
	if !h.s.plugins.enabled.Load() {
		return
	}
	e := h.notification("input.required")
	switch {
	case d.Method == "confirm" && (approval != "" || h.routes.notice != nil), d.Method == "select" && approval != "":
		e.Event = "approval.required"
		if d.Method == "select" {
			// The native reason may itself name the host or command.
			reason = ""
		} else if approval == "" {
			approval, reason = "confirm", d.Message
		}
		// A native approval's message can be the entire shell command,
		// permission payload, or file list. Send only its safe summary.
		e.Approval = &notify.Approval{Type: approval, Title: noticeText("user", d.Title), Description: noticeText("user", reason)}
	case (d.Method == "input" || d.Method == "select") && (h.routes.notice != nil || question != ""):
		if question == "" {
			question = d.Title
		}
		item := notify.Question{Question: question, Options: d.Options}
		if form := d.Questionnaire; form != nil && form.Active < len(form.Questions) {
			q := form.Questions[form.Active]
			item.Options, item.MultiSelect = q.Options, q.MultiSelect
		}
		e.Questions = []notify.Question{item}
	default:
		return
	}
	for i := range e.Questions {
		q := &e.Questions[i]
		q.Question = noticeText("user", q.Question)
		if strings.TrimSpace(q.Question) == "" || len(q.Options) > 64 {
			return
		}
		options := make([]string, len(q.Options))
		for j, option := range q.Options {
			options[j] = noticeText("user", option)
		}
		q.Options = options
	}
	h.sendNotice(e)
}
