package daemon

import (
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

// This is a candidate only. A streamed message cannot settle a task. Capture
// before the send receipt (which may arrive after the terminal event), but
// publish only against the committed primary operation. Steers do not own it.
type inboxTurn struct {
	op, turn, answer, failure string
	ended                     bool
	settled                   string // only a bounded preview may outlive the native frame
}

func (v *inboxTurn) observe(e driver.Event, unkeyed bool) {
	if v.op == "" || v.ended || e.OperationID != "" && e.OperationID != v.op {
		return
	}
	if e.Live != nil && e.Live.ParentToolID != "" {
		return
	}
	if !unkeyed && v.turn != "" && e.TurnID != v.turn {
		return
	}
	switch e.Kind {
	case driver.TurnStarted:
		if !unkeyed {
			v.turn = e.TurnID
		}
		v.answer, v.failure = "", ""
	case driver.ToolUpdated, driver.UserUpdated:
		v.answer = "" // text followed by a tool call isn't a final answer
	case driver.MessageUpdated:
		if d := e.Display; d != nil {
			if !unkeyed && e.TurnID == "" {
				return
			}
			if !unkeyed {
				v.turn = e.TurnID
			}
			if !d.Finished {
				return
			}
			if d.Failed {
				// Display frames are already projected for clients. A failed
				// assistant's ordinary Text may just be an incomplete answer.
				if f := e.Live; f != nil && len(f.Items) > 0 {
					if last := f.Items[len(f.Items)-1]; last.Role == "assistant" && last.Error && last.Text != e.Text {
						v.failure = inboxText(last.Text)
					}
				}
			} else if answer := inboxText(e.Text); answer != "" {
				v.answer = answer
			}
		}
	case driver.TurnDiagnostic:
		v.failure = inboxText(e.Text)
	case driver.TurnEnded:
		v.turn, v.ended = e.TurnID, true
	}
	// Request-lifetime drivers publish cumulative frames explicitly bound
	// to an operation. Keep only the last eligible text reference; sanitize
	// it once on settlement, not on every token.
	if f := e.Live; f != nil && e.OperationID == v.op && len(f.Items) > 0 {
		last := f.Items[len(f.Items)-1]
		v.answer = ""
		if last.Role == "assistant" && !last.Error && last.ToolID == "" && (last.OperationID == "" || last.OperationID == v.op) {
			if len(last.Text) <= inboxSourceLimit {
				v.answer = last.Text
			}
		}
	}
}

func (v *inboxTurn) summary(o catalog.Operation) string {
	if v.op != o.ID || v.turn != o.Receipt {
		return ""
	}
	switch o.State {
	case "completed":
		v.settled = inboxText(v.answer)
	case "failed":
		v.settled = v.failure
	default:
		return ""
	}
	v.answer, v.failure, v.ended = "", "", true
	return v.settled
}

// The normal, operation-matched history handoff may strip provisional
// status text from a completed stream. Only shorten an existing answer:
// never infer a result from a transcript tail or unrelated assistant text.
func (v *inboxTurn) confirmRequestAnswer(last view.Item) {
	if v.settled == "" || last.Role != "assistant" || last.Error || last.ToolID != "" {
		return
	}
	if text := inboxText(last.Text); text != "" && strings.HasSuffix(v.settled, text) {
		v.settled = text
	}
}

const inboxExitSummary = "Agent exited during the turn"

func (h *handle) writerLost() {
	r := &h.routes
	if r.stopping || r.closing() || r.settle != nil || h.s.ctx.Err() != nil {
		return
	}
	// Before acceptance the dispatch is still owned by sending. Commit
	// the loss atomically with unknown/writer_closed, not on observation:
	// a successful request outcome may already be racing this callback.
	if j := r.sending; j != nil && j.dispatch == dispatchAwaitReceipt && (j.op.Intent == "next" || r.writer != nil && r.writer.CanStartRequest()) {
		j.inbox = catalog.InboxLost
	}
	for _, j := range r.requests {
		j.inbox = catalog.InboxLost
	}
	id := h.inboxTurn.op
	if id == "" || h.inboxTurn.ended {
		return
	}
	if _, ok := h.operationTurn(id); !ok {
		return
	}
	h.recordWriterExit(id)
}

func (h *handle) recordWriterExit(id string) {
	if h.s.index.InboxExit(h.s.ctx, h.logicalID, id) == nil {
		h.inboxTurn = inboxTurn{op: id, ended: true, settled: inboxExitSummary}
		h.s.refreshInbox(h.logicalID, id, h.inboxTurn.settled)
	}
}
