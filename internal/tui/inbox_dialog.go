package tui

import (
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// The enclosing previewKey identifies the host and task. The daemon assigns
// a fresh ID per dialog occurrence (including questionnaire page changes).
// Never keep the old popup, its callbacks, or a transcript across selections.
type previewDialogID struct {
	pid                  int
	started, created     int64
	session, id, method  string
	binding, dialogEpoch uint64
	page                 int
}

type previewDialogDraft struct {
	owner           previewDialogID
	text            string
	choices, custom []string
	input           bool
	selected        int
}

func (m *Model) previewDialogID() (previewDialogID, string) {
	t := m.cur
	p := t.ask
	if p == nil || p.session != t.session || t.meta().Hidden || !p.deadline.IsZero() && !time.Now().Before(p.deadline) {
		return previewDialogID{}, ""
	}
	for _, d := range t.meta().Dialogs {
		if d.ID == "" || d.ID != p.dialog {
			continue
		}
		id := previewDialogID{
			pid: m.info.PID, started: m.info.StartedAt, session: t.session,
			binding: t.meta().BindingEpoch, dialogEpoch: d.BindingEpoch,
			id: d.ID, method: d.Method, created: d.Created, page: -1,
		}
		if q := p.quest; q != nil {
			id.page = q.Active
		}
		return id, d.Prefill
	}
	return previewDialogID{}, ""
}

func (m *Model) previewAnswer() *previewDialogDraft {
	owner, prefill := m.previewDialogID()
	if owner.id == "" {
		return nil
	}
	p := m.cur.ask
	a := &previewDialogDraft{owner: owner, text: p.edit.Value()}
	if q := p.quest; q != nil && !q.reviewing() {
		var initial view.QuestionAnswer
		x := q.Questions[q.Active]
		if x.Answer != nil {
			initial = *x.Answer
		}
		prefill = ""
		if len(x.Options) == 0 && !x.MultiSelect && len(initial.Custom) != 0 {
			prefill = initial.Custom[0]
		}
		a.choices, a.custom, a.input, a.selected = q.choices, q.custom, q.input, p.selected
		if !slices.Equal(q.choices, initial.Choices) || !slices.Equal(q.custom, initial.Custom) {
			return a
		}
	}
	if p.hasEdit && a.text != render.Clean(prefill) {
		return a
	}
	return nil
}

// Consume once, only after the new subscription has established which
// dialog is still actionable. An absent or replaced occurrence retires it.
func (a *previewDialogDraft) restore(m *Model) {
	if owner, _ := m.previewDialogID(); owner != a.owner {
		return
	}
	p := m.cur.ask
	p.edit.SetValue(a.text)
	if q := p.quest; q != nil {
		q.choices, q.custom, q.input = a.choices, a.custom, a.input
		q.refresh(m, p)
		p.selected = a.selected
	} else if p.change != nil {
		p.change(m, p)
	}
}
