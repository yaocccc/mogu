package daemon

import (
	"encoding/json"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/notify"
	"github.com/yaocccc/mogu/internal/proto"
)

// Only new, actionable requests reach this hook. In particular an answer
// retry, a snapshot, and restoring a dialog on reconnect are not requests.
func (h *handle) notifyDialog(d *proto.Dialog, approval, reason string) {
	if !h.s.plugins.enabled.Load() && h.turnNotifier() == nil {
		return
	}
	e := h.notification("input.required")
	switch {
	case d.Title == driver.QuestionnaireTitle:
		var form struct {
			Questions []notify.Question `json:"questions"`
		}
		if d.Method != "input" || len(d.Placeholder) > 16<<10 || json.Unmarshal([]byte(d.Placeholder), &form) != nil || len(form.Questions) == 0 {
			return
		}
		e.Questions = form.Questions
	case strings.HasPrefix(d.Title, "pi-goui:"):
		return // settings and internal extension UI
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
	case (d.Method == "input" || d.Method == "select") && (h.routes.notice != nil || e.Backend == "codex"):
		question := d.Title
		if e.Backend == "codex" && d.Message != "" {
			question = d.Message // Codex's title is only the short header.
		}
		e.Questions = []notify.Question{{Question: question, Options: d.Options}}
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
