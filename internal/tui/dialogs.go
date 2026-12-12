package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

func dialogKey(session, id string) string { return session + "\x00" + id }

// dialogDeadline converts the daemon-clock deadline of a dialog to the local
// clock using the offset measured from DaemonInfo.Now.
func (m *Model) dialogDeadline(d proto.Dialog) time.Time {
	if d.TimeoutMS <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(d.Created + int64(d.TimeoutMS)).Add(-m.skew)
}

// Each tab keeps its own answer draft until the daemon removes the request.
func (m *Model) syncDialogs() {
	now := time.Now()
	for _, t := range m.tabs {
		if p := t.ask; p != nil && (p.session != t.session || (!p.deadline.IsZero() && !now.Before(p.deadline))) {
			t.inlineDialog = inlineDialog{}
		}
		if t.session == "" || !t.ready {
			continue
		}
		var first *proto.Dialog
		dialogs := t.meta().Dialogs
		pending := make(map[string]bool, len(dialogs))
		count := 0
		for i, d := range dialogs {
			pending[d.ID] = true
			dl := m.dialogDeadline(d)
			if m.answered[dialogKey(t.session, d.ID)] || (!dl.IsZero() && !now.Before(dl)) {
				continue
			}
			if first == nil || d.Created < first.Created {
				first = &dialogs[i]
			}
			count++
		}
		for k := range m.answered {
			if id, ok := strings.CutPrefix(k, t.session+"\x00"); ok && !pending[id] {
				delete(m.answered, k)
			}
		}
		if first == nil {
			t.inlineDialog = inlineDialog{}
			continue
		}
		if t.ask == nil || t.ask.dialog != first.ID {
			t.inlineDialog = inlineDialog{ask: m.dialogPopup(t.session, *first)}
			if t.editor.Value() == "" {
				t.focusAsk()
			}
		}
		t.askExtra = count - 1
	}
}

func (m *Model) expireDialogs() tea.Cmd {
	m.syncDialogs()
	return nil
}

func (m *Model) answer(session, id string, r proto.DialogResponse) tea.Cmd {
	if t := m.byHandle(session); t != nil {
		for _, d := range t.meta().Dialogs {
			if d.ID == id && d.BindingEpoch != 0 {
				epoch := d.BindingEpoch
				r.BindingEpoch = &epoch
				break
			}
		}
	}
	m.answered[dialogKey(session, id)] = true
	m.syncDialogs()
	r.Session, r.Dialog = session, id
	return m.call(request{method: proto.MethodSessionDialog, session: session, file: id}, r)
}

func (m *Model) answerValue(session, id, v string) tea.Cmd {
	return m.answer(session, id, proto.DialogResponse{Value: &v})
}

func (m *Model) answerCancel(session, id string) tea.Cmd {
	return m.answer(session, id, proto.DialogResponse{Cancelled: true})
}

// dialogPopup renders a Pi extension_ui_request; unknown enhanced titles
// fall back to the standard method view.
func (m *Model) dialogPopup(session string, d proto.Dialog) *popup {
	if d.Method == "input" && d.Title == askQuestionTitle {
		if p := m.questionnairePopup(session, d); p != nil {
			return p
		}
	}
	title := d.Title
	if title == "" {
		title = m.tr("Extension request", "扩展请求")
	}
	var p *popup
	switch d.Method {
	case "select":
		p = newPopup(kindList, title)
		for _, o := range d.Options {
			p.options = append(p.options, option{label: o, value: o})
		}
		if len(d.Options) > 6 {
			p.hasEdit, p.filter = true, true // pi-goui: "Type to filter…"
		}
		p.choose = func(m *Model, o option) tea.Cmd { return m.answerValue(session, d.ID, o.value) }
	case "confirm":
		p = newPopup(kindConfirm, title)
		// pi-goui's order and labels; y/n remain shortcuts.
		p.options = []option{{label: m.tr("No", "否"), value: "no"}, {label: m.tr("Yes", "是"), value: "yes"}}
		p.choose = func(m *Model, o option) tea.Cmd {
			ok := o.value == "yes"
			return m.answer(session, d.ID, proto.DialogResponse{Confirmed: &ok})
		}
	case "editor":
		p = newPopup(kindEditor, title)
		p.hasEdit = true
		p.edit.SetValue(d.Prefill)
		p.help = m.compactKey("tui.input.newLine", "ctrl+j") + m.tr(" new line · ^s confirm · ", " 换行 · ^s 确认 · ") + m.keyLabel("tui.select.cancel") + m.tr(" cancel", " 取消")
		p.submit = func(m *Model, text string) tea.Cmd { return m.answerValue(session, d.ID, text) }
	default: // input
		p = newPopup(kindInput, title)
		p.hasEdit = true
		p.edit.Area.Placeholder = line(d.Placeholder)
		p.edit.SetValue(d.Prefill)
		p.submit = func(m *Model, text string) tea.Cmd { return m.answerValue(session, d.ID, text) }
	}
	p.message = d.Message
	p.session, p.dialog, p.tag = session, d.ID, "dialog"
	p.deadline = m.dialogDeadline(d)
	p.cancel = func(m *Model) tea.Cmd { return m.answerCancel(session, d.ID) }
	return p
}
