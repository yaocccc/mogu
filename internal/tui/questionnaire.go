package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// askQuestionTitle marks the optional ask-question extension's RPC dialog:
// an input request whose placeholder carries {questions, review} and whose
// value is the JSON-encoded {answers, cancelled}. Ported from pi-goui's
// askquestion/hostui so keys, text and encoding stay identical.
const askQuestionTitle = "pi-goui:ask-question:v1"

type question struct {
	Question    string   `json:"question"`
	Label       string   `json:"label"`
	Options     []string `json:"options"`
	MultiSelect bool     `json:"multiSelect"`
}

type answer struct {
	Answers       []string `json:"answers"`
	CustomAnswers []string `json:"customAnswers,omitempty"`
	WasCustom     bool     `json:"wasCustom"`
	Completed     bool     `json:"completed"`
}

type questionnaire struct {
	Questions []question `json:"questions"`
	Review    bool       `json:"review"`
	answers   []answer
	active    int
	input     bool
	note      string
	session   string
	dialog    string
	lang      i18n.Language // UI language of the popup copy
}

func parseQuestionnaire(payload string) (*questionnaire, bool) {
	var q questionnaire
	if json.Unmarshal([]byte(payload), &q) != nil || len(q.Questions) == 0 {
		return nil, false
	}
	for _, x := range q.Questions {
		if strings.TrimSpace(x.Question) == "" {
			return nil, false
		}
	}
	q.answers = make([]answer, len(q.Questions))
	return &q, true
}

// encode returns the dialog value the extension expects.
func (q *questionnaire) encode() string {
	v, _ := json.Marshal(struct {
		Answers   []answer `json:"answers"`
		Cancelled bool     `json:"cancelled"`
	}{Answers: q.answers})
	return string(v)
}

func (q *questionnaire) multi() bool {
	return q.active < len(q.Questions) && q.Questions[q.active].MultiSelect
}

// inputRow is the option index of the free-form entry row.
func (q *questionnaire) inputRow() int {
	n := len(q.Questions[q.active].Options)
	if q.multi() {
		n += len(q.answers[q.active].CustomAnswers)
	}
	return n
}

func (q *questionnaire) tabs(width int) string {
	labels := make([]string, len(q.Questions))
	for i, x := range q.Questions {
		label := x.Label
		if label == "" {
			label = fmt.Sprintf(q.lang.Text("Question %d", "问题 %d"), i+1)
		}
		label = ansi.Truncate(line(label), 14, "…")
		if q.answers[i].Completed {
			label += " ✓"
		}
		labels[i] = label
	}
	if q.Review || len(q.Questions) > 1 {
		labels = append(labels, q.lang.Text("Review", "总结确认"))
	}
	labels[q.active] = "[" + labels[q.active] + "]"
	start := 0
	for start < q.active && ansi.StringWidth(strings.Join(labels[start:q.active+1], " | ")) > width {
		start++
	}
	title := strings.Join(labels[start:], " | ")
	if start > 0 {
		title = "‹ " + title
	}
	return ansi.Truncate(title, max(1, width), "…")
}

func (m *Model) questionnairePopup(session string, d proto.Dialog) *popup {
	q, ok := parseQuestionnaire(d.Placeholder)
	if !ok {
		return nil
	}
	q.session, q.dialog, q.lang = session, d.ID, m.opts.Theme.Language
	p := newPopup(kindList, m.tr("Answer questions", "回答问题"))
	p.quest = q
	p.session, p.dialog, p.tag = session, d.ID, "dialog"
	p.deadline = m.dialogDeadline(d)
	p.edit.Area.Placeholder = m.tr("Type your answer", "请输入你的答案")
	p.cancel = func(m *Model) tea.Cmd { return m.answerCancel(session, d.ID) }
	q.refresh(p)
	return p
}

// refresh rebuilds the popup content from questionnaire state.
func (q *questionnaire) refresh(p *popup) {
	l := q.lang
	p.options = nil
	p.subtitle = q.tabs(60)
	p.kind, p.hasEdit = kindList, false
	if q.active == len(q.Questions) {
		p.message = l.Text("Check your answers; choose a question to change it, or Submit to finish.", "请检查答案；选择问题可返回修改，选择确认提交完成。")
		for i, x := range q.Questions {
			a := strings.Join(q.answers[i].Answers, l.Text(", ", "、"))
			if !q.answers[i].Completed {
				a = l.Text("not submitted", "未提交")
			}
			p.options = append(p.options, option{label: fmt.Sprintf(l.Text("%d. %s: %s", "%d. %s：%s"), i+1, x.Question, a)})
		}
		p.options = append(p.options, option{label: l.Text("Submit", "确认提交")})
		p.help = l.Text("←→ question · ↑↓ select · Enter confirm · Esc cancel", "←→ 切题 · ↑↓ 选择 · Enter 确定 · Esc 取消")
		return
	}
	x := q.Questions[q.active]
	p.message = x.Question
	if q.note != "" {
		p.message += q.note
	}
	if q.input {
		p.kind, p.hasEdit = kindInput, true
		p.help = l.Text("Enter save answer · Esc back", "Enter 保存答案 · Esc 返回")
		return
	}
	for _, v := range x.Options {
		mark := ""
		if x.MultiSelect {
			mark = "[ ] "
			if slices.Contains(q.answers[q.active].Answers, v) {
				mark = "[✓] "
			}
		}
		p.options = append(p.options, option{label: mark + v, value: v})
	}
	custom := l.Text("Type your own…", "自己输入…")
	if x.MultiSelect {
		for _, v := range q.answers[q.active].CustomAnswers {
			p.options = append(p.options, option{label: "[✓] " + v, value: v})
		}
	} else if len(q.answers[q.active].CustomAnswers) > 0 {
		custom += l.Text(" (", "（") + strings.Join(q.answers[q.active].CustomAnswers, l.Text(", ", "、")) + l.Text(")", "）")
	}
	p.options = append(p.options, option{label: custom})
	if x.MultiSelect {
		p.help = l.Text("←→ question · ↑↓ move · Space check · Enter submit", "←→ 切题 · ↑↓ 移动 · 空格勾选 · Enter 提交")
	} else {
		p.help = l.Text("←→ question · ↑↓ select · Enter submit · Esc cancel", "←→ 切题 · ↑↓ 选择 · Enter 提交 · Esc 取消")
	}
}

func (m *Model) questKey(p *popup, k tea.KeyPressMsg) tea.Cmd {
	q := p.quest
	ch := config.KeyChord(k)
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	submit := match("tui.select.confirm") || match("tui.input.submit")
	if match("tui.select.cancel") {
		if q.input {
			q.input = false
			p.edit.SetValue("")
			q.refresh(p)
			return nil
		}
		return m.closePopup(p)
	}
	if q.input {
		if submit {
			return m.questSubmit(p)
		}
		for _, a := range m.opts.Keys.Actions() {
			if (strings.HasPrefix(a, "tui.editor.") || a == "tui.input.newLine") && match(a) {
				return p.edit.Update(a, k)
			}
		}
		return p.edit.Update("", k)
	}
	switch {
	case match("tui.select.up"):
		p.selected = max(0, p.selected-1)
	case match("tui.select.down"):
		p.selected = min(len(p.options)-1, p.selected+1)
	case submit:
		return m.questSubmit(p)
	case ch == "left" || ch == "right":
		count := len(q.Questions)
		if q.Review || count > 1 {
			count++
		}
		d := 1
		if ch == "left" {
			d = -1
		}
		q.active = (q.active + d + count) % count
		q.note = ""
		p.selected, p.top = 0, 0
		q.refresh(p)
	case ch == "space":
		m.questToggle(p)
	}
	return nil
}

func (m *Model) questToggle(p *popup) {
	q := p.quest
	if !q.multi() {
		return
	}
	x := q.Questions[q.active]
	if p.selected == q.inputRow() {
		q.input = true
		q.refresh(p)
		return
	}
	a := &q.answers[q.active]
	if p.selected >= len(x.Options) {
		// Unchecking a custom answer removes it; a replacement is typed anew.
		v := a.CustomAnswers[p.selected-len(x.Options)]
		a.Answers = slices.DeleteFunc(a.Answers, func(s string) bool { return s == v })
		a.CustomAnswers = slices.DeleteFunc(a.CustomAnswers, func(s string) bool { return s == v })
	} else if v := x.Options[p.selected]; slices.Contains(a.Answers, v) {
		a.Answers = slices.DeleteFunc(a.Answers, func(s string) bool { return s == v })
		a.CustomAnswers = slices.DeleteFunc(a.CustomAnswers, func(s string) bool { return s == v })
	} else {
		a.Answers = append(a.Answers, v)
	}
	a.Completed = false
	q.refresh(p)
	p.selected = min(p.selected, len(p.options)-1)
}

func (m *Model) questSubmit(p *popup) tea.Cmd {
	q := p.quest
	q.note = ""
	if q.active == len(q.Questions) {
		if p.selected < len(q.Questions) {
			q.active, p.selected = p.selected, 0
			q.refresh(p)
			return nil
		}
		for i, a := range q.answers {
			if !a.Completed {
				q.active, p.selected = i, 0
				q.note = q.lang.Text(" (submit this question first)", "（请先提交本题）")
				q.refresh(p)
				return nil
			}
		}
		return m.questFinish(p)
	}
	x := q.Questions[q.active]
	a := &q.answers[q.active]
	if q.input {
		v := strings.TrimSpace(p.edit.Value())
		if v == "" {
			return nil
		}
		if !x.MultiSelect {
			a.Answers, a.CustomAnswers = nil, nil
		}
		if !slices.Contains(a.Answers, v) {
			a.Answers = append(a.Answers, v)
			a.CustomAnswers = append(a.CustomAnswers, v)
		}
		q.input = false
		p.edit.SetValue("")
		if x.MultiSelect {
			p.selected = 0
			a.Completed = false
			q.refresh(p)
			return nil
		}
	} else if p.selected == q.inputRow() {
		q.input = true
		q.refresh(p)
		return nil
	} else if !x.MultiSelect {
		a.Answers = []string{x.Options[p.selected]}
		a.CustomAnswers = nil
	}
	if len(a.Answers) == 0 {
		q.note = q.lang.Text(" (choose at least one)", "（请至少选择一项）")
		q.refresh(p)
		return nil
	}
	a.Completed = true
	a.WasCustom = len(a.CustomAnswers) > 0 && len(a.CustomAnswers) == len(a.Answers)
	if len(q.Questions) == 1 && !q.Review {
		return m.questFinish(p)
	}
	// Submit one question at a time, then review the entire questionnaire.
	next := len(q.Questions)
	for i := 1; i <= len(q.Questions); i++ {
		j := (q.active + i) % len(q.Questions)
		if !q.answers[j].Completed {
			next = j
			break
		}
	}
	q.active, p.selected, p.top = next, 0, 0
	if next == len(q.Questions) {
		p.selected = next
	}
	q.refresh(p)
	return nil
}

func (m *Model) questFinish(p *popup) tea.Cmd {
	m.pop(p)
	return m.answerValue(p.quest.session, p.quest.dialog, p.quest.encode())
}
