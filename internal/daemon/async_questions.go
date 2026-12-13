package daemon

import (
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// Codex async messages have no server request to resolve. Keep their cards
// separate from blocking approvals so running work and the queue can proceed.
type asyncQuestion struct {
	source driver.Source
	turn   string
	form   driver.Questions
	view   proto.Dialog
}

func (h *handle) flushQuestions() {
	s := &h.routes.stream
	for _, form := range s.questions {
		if len(h.routes.questions) >= 16 {
			break
		}
		payload := form.Payload()
		if len(payload) > 16<<10 {
			continue
		}
		d := proto.Dialog{ID: rand.Text(), BindingEpoch: s.source.Epoch, Method: "input", Title: driver.QuestionnaireTitle, Placeholder: payload, Created: time.Now().UnixMilli()}
		h.routes.questions = append(h.routes.questions, asyncQuestion{source: s.source, turn: s.turn, form: form, view: d})
		h.notifyDialog(&d, "", "")
	}
	s.questions = nil
}

func (h *handle) asyncIndex(id string) int {
	return slices.IndexFunc(h.routes.questions, func(q asyncQuestion) bool { return q.view.ID == id })
}

func (q asyncQuestion) answer(value string) (string, bool) {
	values, ok := q.form.Answers(value)
	if !ok {
		return "", false
	}
	if len(values) == 1 {
		return values[0], true
	}
	for i, v := range values {
		values[i] = fmt.Sprintf("%d. %s", i+1, v)
	}
	return strings.Join(values, "\n"), true
}

func (h *handle) answerAsync(p *peer, id uint64, v proto.DialogResponse, index int) {
	q := h.routes.questions[index]
	reply := func(err error) { p.reply(id, nil, routeError(err)) }
	if _, sub := h.subs[p]; !sub || !p.nativeDialogsEnabled() {
		reply(logicalUnavailable("negotiated_subscription_required"))
		return
	}
	r := &h.routes
	if v.BindingEpoch == nil || *v.BindingEpoch != q.source.Epoch || r.writer == nil || r.writer.Source() != q.source || r.epoch != q.source.Epoch {
		reply(logicalUnavailable("stale_binding"))
		return
	}
	remove := func() {
		if i := h.asyncIndex(q.view.ID); i >= 0 {
			r.questions = slices.Delete(r.questions, i, i+1)
			h.publish()
		}
	}
	if v.Cancelled && v.Value == nil && v.Confirmed == nil {
		remove()
		reply(nil)
		return
	}
	if v.Cancelled || v.Value == nil || v.Confirmed != nil {
		reply(problem(proto.CodeBadRequest, "invalid questionnaire response"))
		return
	}
	text, ok := q.answer(*v.Value)
	if !ok {
		reply(problem(proto.CodeBadRequest, "incomplete questionnaire"))
		return
	}
	// Never deliver a response to another model, thread or newly started run.
	if r.active == "" || r.selected != r.active || r.thinking != r.activeThinking || r.transition.Load() || r.sending != nil || len(r.queue) > 0 || r.checkpoint != nil || len(r.dialogs) > 0 {
		reply(logicalUnavailable("active_route_mismatch"))
		return
	}
	intent := "next"
	if len(r.turns[q.turn]) > 0 {
		intent = "steer"
	} else if h.routeAdmissionBusy() {
		reply(logicalUnavailable("writer_busy"))
		return
	}
	version := r.version
	input := proto.SubmitParams{Session: h.id, OperationID: rand.Text(), RouteID: r.active, ExpectedSelectionVersion: &version, Intent: intent, Text: text}
	// The actor serializes admission and removal. All native writes still go
	// through the normal receipt ledger, selection checks and writer fence.
	err := h.submitInput(p, sessionCall{Frame: proto.Frame{ID: id, Method: proto.MethodSessionDialog}, submit: &input}, func(result any, err error) {
		if op, ok := result.(proto.OperationStatus); ok && err == nil {
			switch op.State {
			case "accepted", "completed", "settled":
			case "failed", "cancelled", "interrupted_unsent":
				err = logicalUnavailable("answer_failed")
			default:
				err = problem(proto.CodeUnknown, "answer outcome uncertain")
			}
		}
		reply(err)
	})
	if err != nil {
		reply(err)
		return
	}
	remove()
}
