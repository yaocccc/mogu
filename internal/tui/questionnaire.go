package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Adapted from pi-goui's askquestion/hostui (MIT, Copyright (c) 2026 cavaldos).
// The current occurrence owns the draft. Saving a page or changing tabs
// yields a fresh shared snapshot, never a final answer to the tool.
type questionnaire struct {
	*view.Questionnaire
	choices, custom []string
	input           bool
	note            string
	lang            i18n.Language
}

func (q *questionnaire) hasReview() bool {
	return q != nil && len(q.Questions) > 1
}

func (q *questionnaire) reviewing() bool {
	return q.hasReview() && q.Active == len(q.Questions)
}

func (q *questionnaire) multi() bool {
	return q.Active < len(q.Questions) && q.Questions[q.Active].MultiSelect
}

func (q *questionnaire) canCustom() bool {
	if q.Active >= len(q.Questions) {
		return false
	}
	x := q.Questions[q.Active]
	return !x.NoCustom || len(x.Options) == 0
}

// inputRow is the option index of the free-form entry row, or -1 if custom text is forbidden.
func (q *questionnaire) inputRow() int {
	if !q.canCustom() {
		return -1
	}
	n := len(q.Questions[q.Active].Options)
	if q.multi() {
		n += len(q.custom)
	}
	return n
}

// skipRow is the option index of the optional skip row, or -1 if required.
func (q *questionnaire) skipRow() int {
	if q.reviewing() || q.Active >= len(q.Questions) || !q.Questions[q.Active].Optional {
		return -1
	}
	n := len(q.Questions[q.Active].Options)
	if q.multi() {
		n += len(q.custom)
	}
	if q.canCustom() {
		n++
	}
	return n
}

func (q *questionnaire) initialSelected() int {
	if q.reviewing() || q.multi() || q.Active >= len(q.Questions) {
		return 0
	}
	x := q.Questions[q.Active]
	if len(x.Options) == 0 {
		return 0
	}
	if len(q.choices) == 1 {
		if i := slices.Index(x.Options, q.choices[0]); i >= 0 {
			return i
		}
	}
	if len(q.custom) > 0 && q.inputRow() >= 0 {
		return q.inputRow()
	}
	return 0
}

func (q *questionnaire) tabs(width int) string {
	if !q.hasReview() {
		return ""
	}
	labels := make([]string, len(q.Questions))
	for i, x := range q.Questions {
		label := line(cmp.Or(x.Label, fmt.Sprintf(q.lang.Text("Question %d", "问题 %d"), i+1)))
		if x.Answer != nil {
			label += " ✓"
		}
		labels[i] = label
	}
	labels = append(labels, q.lang.Text("Review", "总结确认"))
	labels[q.Active] = "[" + labels[q.Active] + "]"
	tabs := strings.Join(labels, " | ")
	if ansi.StringWidth(tabs) > width {
		// Keep the active page visible even with sixteen long labels.
		return clip(fmt.Sprintf("%d/%d %s", q.Active+1, len(labels), labels[q.Active]), width)
	}
	return tabs
}

func (m *Model) questionnairePopup(session string, d proto.Dialog) *popup {
	q := &questionnaire{Questionnaire: d.Questionnaire, lang: m.opts.Theme.Language}
	if q.Active < len(q.Questions) {
		x := q.Questions[q.Active]
		if x.Answer != nil {
			q.choices = slices.Clone(x.Answer.Choices)
			q.custom = slices.Clone(x.Answer.Custom)
		}
	}
	title := m.tr("Answer questions", "回答问题")
	if !q.hasReview() {
		title = cmp.Or(q.Questions[0].Label, m.tr("Answer question", "回答问题"))
	}
	p := newPopup(kindList, title)
	p.quest = q
	p.session, p.dialog, p.tag = session, d.ID, "dialog"
	p.deadline = m.dialogDeadline(d)
	p.edit.Area.Placeholder = m.tr("Type your answer", "请输入你的答案")
	p.cancel = func(m *Model) tea.Cmd { return m.answerCancel(session, d.ID) }
	if !q.reviewing() && len(q.Questions[q.Active].Options) == 0 && !q.multi() {
		q.input = true
		if len(q.custom) != 0 {
			p.edit.SetValue(render.Clean(q.custom[0]))
		}
	}
	q.refresh(m, p)
	p.selected = q.initialSelected()
	return p
}

// refresh rebuilds the popup content from questionnaire state.
func (q *questionnaire) refresh(m *Model, p *popup) {
	l := q.lang
	confirm := m.popupConfirmKey()
	cancel := m.keyLabel("tui.select.cancel") + l.Text(" cancel", " 取消")
	navigate := m.selectionMoveKeys()
	if q.hasReview() {
		navigate = l.Text("←→ question · ", "←→ 切题 · ") + navigate
	}
	p.options = nil
	p.kind, p.hasEdit = kindList, false
	if q.reviewing() {
		p.message = l.Text("Check your answers; choose a question to change it, or Submit to finish.", "请检查答案；选择问题可返回修改，选择确认提交完成。")
		if q.Submit == "" {
			p.message = cmp.Or(q.Problem, l.Text("Complete the remaining questions before submitting.", "请先回答剩余问题。"))
		}
		if q.Message != "" {
			p.message = q.Message + "\n\n" + p.message
		}
		for i, x := range q.Questions {
			a := l.Text("not submitted", "未提交")
			if x.Answer == nil && x.Optional {
				a = l.Text("skipped (optional)", "已跳过（可选）")
			} else if x.Answer != nil {
				values := slices.Concat(x.Answer.Choices, x.Answer.Custom)
				a = strings.Join(values, "\n   • ")
				if len(values) > 1 {
					a = "\n   • " + a
				}
			}
			p.options = append(p.options, option{label: fmt.Sprintf(l.Text("%d. %s: %s", "%d. %s：%s"), i+1, x.Question, a)})
		}
		if q.Submit != "" {
			p.options = append(p.options, option{label: l.Text("Submit", "确认提交")})
		}
		p.help = navigate + l.Text(" select · ", " 选择 · ") + confirm + l.Text(" confirm · ", " 确定 · ") + cancel
		return
	}
	x := q.Questions[q.Active]
	p.message = x.Question + q.note
	if q.Message != "" {
		p.message = q.Message + "\n\n" + p.message
	}
	if q.Problem != "" {
		p.message += "\n" + q.Problem
	}
	if q.input {
		p.kind, p.hasEdit = kindInput, true
		if x.Optional {
			p.help = confirm + l.Text(" save/skip · ", " 保存/留空跳过 · ") + cancel
		} else {
			p.help = confirm + l.Text(" save answer · ", " 保存答案 · ") + cancel
		}
		return
	}
	for i, v := range x.Options {
		mark := ""
		if x.MultiSelect {
			mark = render.Variant(slices.Contains(q.choices, v), "[✓] ", "[ ] ")
		}
		label := mark + v
		if i < len(x.OptionDescriptions) && x.OptionDescriptions[i] != "" {
			label += " — " + x.OptionDescriptions[i]
		}
		p.options = append(p.options, option{label: label, value: v, current: !x.MultiSelect && slices.Contains(q.choices, v)})
	}
	if x.MultiSelect && q.canCustom() {
		for _, v := range q.custom {
			p.options = append(p.options, option{label: "[✓] " + v, value: v})
		}
	}
	if q.canCustom() {
		custom := l.Text("Type your own…", "自己输入…")
		if !x.MultiSelect && len(q.custom) > 0 {
			custom += l.Text(" (", "（") + strings.Join(q.custom, l.Text(", ", "、")) + l.Text(")", "）")
		}
		p.options = append(p.options, option{label: custom})
	}
	if x.Optional {
		p.options = append(p.options, option{label: l.Text("Skip (optional)", "跳过（可选）")})
	}
	if x.MultiSelect {
		p.help = navigate + l.Text(" move · space check · ", " 移动 · space 勾选 · ") + confirm + l.Text(" submit", " 提交")
	} else {
		p.help = navigate + l.Text(" select · ", " 选择 · ") + confirm + l.Text(" submit · ", " 提交 · ") + cancel
	}
}

func (m *Model) questKey(p *popup, k tea.KeyPressMsg) tea.Cmd {
	q := p.quest
	ch := config.KeyChord(k)
	match := m.opts.Keys.Matcher(ch)
	submit := match("tui.select.confirm") || match("tui.input.submit")
	if q.input {
		if submit {
			return m.questSubmit(p)
		}
		return p.edit.Update(m.opts.Keys.EditorAction(ch, true), k)
	}
	switch delta := selectionDelta(match, m.lay.ask.rows-1); {
	case delta != 0:
		p.moveTo(m, p.selected+delta)
	case submit:
		return m.questSubmit(p)
	case (ch == "left" || ch == "right") && q.hasReview():
		count := len(q.Questions) + 1
		page := (q.Active + render.Variant(ch == "left", -1, 1) + count) % count
		return m.answer(p.session, p.dialog, proto.DialogResponse{Page: &page})
	case ch == "space" && q.multi():
		if p.selected == q.skipRow() {
			return m.questSubmit(p)
		}
		m.questToggle(p)
	}
	return nil
}

func (m *Model) questToggle(p *popup) {
	q := p.quest
	switch {
	case q.inputRow() >= 0 && p.selected == q.inputRow():
		q.input = true
	case p.selected >= len(q.Questions[q.Active].Options):
		if !q.canCustom() {
			return
		}
		i := p.selected - len(q.Questions[q.Active].Options)
		if i >= 0 && i < len(q.custom) {
			q.custom = slices.Delete(q.custom, i, i+1)
		}
	default:
		v := p.options[p.selected].value
		if i := slices.Index(q.choices, v); i >= 0 {
			q.choices = slices.Delete(q.choices, i, i+1)
		} else {
			q.choices = append(q.choices, v)
		}
	}
	q.note = ""
	q.refresh(m, p)
}

func (m *Model) questSubmit(p *popup) tea.Cmd {
	q := p.quest
	if q.reviewing() {
		if p.selected < len(q.Questions) {
			return m.answer(p.session, p.dialog, proto.DialogResponse{Page: new(p.selected)})
		}
		if q.Submit != "" {
			return m.answerValue(p.session, p.dialog, q.Submit)
		}
		return nil
	}
	x := q.Questions[q.Active]
	switch {
	case q.input:
		v := p.edit.Value()
		if strings.TrimSpace(v) == "" {
			if x.Optional && !x.MultiSelect {
				return m.answer(p.session, p.dialog, proto.DialogResponse{Answer: &view.QuestionAnswer{}})
			}
			return nil
		}
		if !x.MultiSelect {
			q.choices, q.custom = nil, nil
		}
		if !slices.Contains(q.choices, v) && !slices.Contains(q.custom, v) {
			// An option may be an escaped display label, not the typed value.
			q.custom = append(q.custom, v)
		}
		if x.MultiSelect {
			q.input, q.note = false, ""
			p.edit.SetValue("")
			p.selected, p.top = 0, 0
			q.refresh(m, p)
			return nil
		}
	case q.skipRow() >= 0 && p.selected == q.skipRow():
		return m.answer(p.session, p.dialog, proto.DialogResponse{Answer: &view.QuestionAnswer{}})
	case q.inputRow() >= 0 && p.selected == q.inputRow():
		q.input = true
		if !x.MultiSelect && len(q.custom) > 0 {
			p.edit.SetValue(render.Clean(q.custom[0]))
		}
		q.refresh(m, p)
		return nil
	case !x.MultiSelect:
		q.choices, q.custom = []string{x.Options[p.selected]}, nil
	}
	if len(q.choices)+len(q.custom) == 0 {
		if x.Optional {
			return m.answer(p.session, p.dialog, proto.DialogResponse{Answer: &view.QuestionAnswer{}})
		}
		q.note = q.lang.Text(" (choose at least one)", "（请至少选择一项）")
		q.refresh(m, p)
		return nil
	}
	return m.answer(p.session, p.dialog, proto.DialogResponse{Answer: &view.QuestionAnswer{Choices: q.choices, Custom: q.custom}})
}
