package daemon

import (
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/proto"
)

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
