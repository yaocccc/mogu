package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func TestInlineDialogLeavesComposerUsable(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	typeText(t, m, "draft")
	withDialogs(t, m, "a", proto.Dialog{ID: "q", Method: "confirm", Title: "Continue?"})
	require.That(t, !tb.askFocus && m.top() == nil, "interrupted a draft")
	press(t, m, key(tea.KeyEscape))
	expect(t, d, proto.MethodSessionAbort, nil) // Esc still belongs to the busy session.
	typeText(t, m, " text")
	press(t, m, key(tea.KeyEnter))
	var msg proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &msg)
	require.That(t, msg.Text == "draft text" && tb.ask != nil, "lost draft or pending question")
	press(t, m, key(tea.KeyEnter), key(tea.KeyTab))
	require.That(t, !tb.askFocus && tb.ask != nil, "Tab should release, not answer")
	press(t, m, key(tea.KeyEnter))
	require.That(t, tb.askFocus, "empty Enter did not return to the card")
	press(t, m, key(tea.KeyEscape))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.Thatf(t, reply.Cancelled && tb.ask == nil, "cancel: %+v", reply)
}

func TestInlineDialogShortcutHints(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	path := filepath.Join(m.opts.StateDir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":{"tui.input.submit":"alt+enter","tui.select.confirm":[],"tui.select.cancel":"ctrl+u"}}`), 0600))
	_, keys, err := m.stateStore().ReadPreferences().Load()
	require.NoError(t, err)
	m.opts.Keys = keys
	tb := focusLive(t, m, d, "a")
	withDialogs(t, m, "a", proto.Dialog{ID: "q", Title: "Editor", Method: "editor"})
	p := tb.ask
	require.Thatf(t, m.askHelp(p, "") == "tab 稍后 · ^U 取消 · ^J 换行 · ^S 确认", "got %q", m.askHelp(p, ""))
	m.setLanguage(i18n.English)
	require.Thatf(t, m.askHelp(p, p.help) == "tab later · ^U cancel · ^J 换行 · ^S 确认", "got %q", m.askHelp(p, p.help))
	tb.askFocus = false
	require.Thatf(t, m.askHelp(p, "") == "alt+⏎ / F6 answer", "got %q", m.askHelp(p, ""))
	press(t, m, key(tea.KeyEnter, tea.ModAlt))
	require.That(t, tb.askFocus, "the displayed submit chord did not focus the dialog")
	press(t, m, key('u', tea.ModCtrl))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Cancelled, "the displayed cancel chord did not cancel")
}

func TestInlineQuestionnaire(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	questions := []view.Question{
		{Label: "Pets", Question: "Which pets?", Options: []string{"cat", "dog"}, OptionDescriptions: []string{"Feline", "Canine"}, MultiSelect: true, Answer: &view.QuestionAnswer{Choices: []string{"dog"}}},
		{Label: "Notes", Question: "Any notes?", Optional: true},
	}
	dialog := proto.Dialog{ID: "multi", Method: "select", Options: []string{"cat", "dog", "Other…"}, Questionnaire: &view.Questionnaire{Questions: questions}}
	withDialogs(t, m, "a", dialog)
	mustContain(t, m, "[Pets", "Which pets?", "[ ] cat — Feline", "[✓] dog — Canine")
	press(t, m, key(' '))
	mustContain(t, m, "[✓] cat", "[✓] dog")
	withDialogs(t, m, "a", dialog)
	_, g := m.renderPopup(tb.ask, 80, 30)
	drain(t, m, m.popupClick(tb.ask, g, 2, g.optionY))
	mustContain(t, m, "[ ] cat", "[✓] dog")
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(' '))
	typeText(t, m, "owl")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "[✓] owl")
	press(t, m, key(tea.KeyEnter))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Answer != nil && strings.Join(reply.Answer.Choices, "|") == "dog" && strings.Join(reply.Answer.Custom, "|") == "owl", reply)

	review := proto.Dialog{ID: "review", Method: "select", Options: []string{"Edit 1", "Edit 2", "Send"}, Questionnaire: &view.Questionnaire{Active: 2, Questions: questions, Submit: "Send"}}
	withDialogs(t, m, "a", review)
	mustContain(t, m, "Which pets?", "dog", "已跳过（可选）")
	press(t, m, key(tea.KeyEnter))
	reply = proto.DialogResponse{}
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Page != nil && *reply.Page == 0 && reply.Value == nil, "Enter must edit, not send", reply)
	review.ID = "next"
	withDialogs(t, m, "a", review)
	press(t, m, key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	reply = proto.DialogResponse{}
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Value != nil && *reply.Value == "Send", reply)

	// Single-question strict enum: no tabs/review, no "Type your own…", submits directly.
	strict := proto.Dialog{ID: "strict", Method: "select", Options: []string{"pg", "sqlite"}, Questionnaire: &view.Questionnaire{
		Questions: []view.Question{{Label: "Engine", Question: "Pick engine?", Options: []string{"pg", "sqlite"}, OptionDescriptions: []string{"Relational", "Embedded"}, NoCustom: true}},
		Problem:   "try again",
	}}
	withDialogs(t, m, "a", strict)
	mustContain(t, m, "Engine", "Pick engine?", "pg — Relational", "try again")
	mustNotContain(t, m, "总结确认", "自己输入")
	press(t, m, key(tea.KeyLeft))
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	reply = proto.DialogResponse{}
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Answer != nil && strings.Join(reply.Answer.Choices, "|") == "sqlite" && len(reply.Answer.Custom) == 0, reply)
}

func TestQuestionnaireInitialSelectionForDefaultsAndSaved(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")

	// Boolean default:false (Options: Yes/No, Answer: No) -> pressing Enter directly submits No.
	boolDlg := proto.Dialog{
		ID: "bool-default", Method: "select", Options: []string{"Yes", "No"},
		Questionnaire: &view.Questionnaire{
			Active: 0,
			Questions: []view.Question{{
				Label: "Copy", Question: "Copy current data?",
				Options: []string{"Yes", "No"}, NoCustom: true,
				Answer: &view.QuestionAnswer{Choices: []string{"No"}},
			}},
		},
	}
	withDialogs(t, m, "a", boolDlg)
	require.Thatf(t, tb.ask.selected == 1, "expected initial selection on No (1), got %d", tb.ask.selected)
	press(t, m, key(tea.KeyEnter))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.Thatf(t, reply.Answer != nil && strings.Join(reply.Answer.Choices, "|") == "No", "Enter submitted wrong choice: %+v", reply)

	// Returning to edit a saved custom answer highlights the "Type your own…" row.
	editCustom := proto.Dialog{
		ID: "edit-custom", Method: "select", Options: []string{"alpha", "beta", "Other…"},
		Questionnaire: &view.Questionnaire{
			Active: 0,
			Questions: []view.Question{
				{Label: "First", Question: "Pick one", Options: []string{"alpha", "beta"}, Answer: &view.QuestionAnswer{Custom: []string{"gamma"}}},
				{Label: "Second", Question: "Why?"},
			},
		},
	}
	withDialogs(t, m, "a", editCustom)
	require.Thatf(t, tb.ask.selected == 2, "expected initial selection on custom row (2), got %d", tb.ask.selected)

	// Multi-select keeps selection at 0, and Review never defaults to Submit.
	multiDlg := proto.Dialog{
		ID: "multi-saved", Method: "select", Options: []string{"cat", "dog", "Other…"},
		Questionnaire: &view.Questionnaire{
			Active: 0,
			Questions: []view.Question{{
				Label: "Pets", Question: "Which pets?", Options: []string{"cat", "dog"}, MultiSelect: true,
				Answer: &view.QuestionAnswer{Choices: []string{"dog"}},
			}},
		},
	}
	withDialogs(t, m, "a", multiDlg)
	require.Thatf(t, tb.ask.selected == 0, "multi-select should stay at 0, got %d", tb.ask.selected)

	reviewDlg := proto.Dialog{
		ID: "review-saved", Method: "select", Options: []string{"Edit 1", "Edit 2", "Send"},
		Questionnaire: &view.Questionnaire{
			Message: "仅针对预发布数据库",
			Active:  2, Submit: "Send",
			Questions: []view.Question{
				{Question: "Q1", Answer: &view.QuestionAnswer{Choices: []string{"a"}}},
				{Question: "Q2", Answer: &view.QuestionAnswer{Choices: []string{"b"}}},
			},
		},
	}
	withDialogs(t, m, "a", reviewDlg)
	require.Thatf(t, tb.ask.selected == 0, "review must never preselect submit, got %d", tb.ask.selected)
	mustContain(t, m, "仅针对预发布数据库")
}

func TestQuestionnaireNavigationAndLiteralInput(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	const literal = `"a\u200d"`
	questions := []view.Question{{Question: "Choose?", Options: []string{literal}, Label: strings.Repeat("long", 25)}, {Question: "Why?", Label: "Reason"}}
	for i := range 10 {
		questions = append(questions, view.Question{Question: "Another?", Label: strings.Repeat("long", i+7)})
	}
	withDialogs(t, m, "a", proto.Dialog{ID: "why", Method: "input", Questionnaire: &view.Questionnaire{Questions: questions, Active: 1}})
	rows, _ := m.renderPopup(tb.ask, 57, 9)
	card := ansi.Strip(strings.Join(rows, "\n"))
	require.That(t, strings.Contains(card, "Why?") && strings.Contains(card, "[Reason]"), card)
	press(t, m, key(tea.KeyEscape), key(tea.KeyLeft))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Page != nil && *reply.Page == 0 && !reply.Cancelled, "leaving input cancelled questionnaire", reply)
	withDialogs(t, m, "a", proto.Dialog{ID: "choose", Method: "select", Questionnaire: &view.Questionnaire{Questions: questions}})
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	typeText(t, m, literal)
	press(t, m, key(tea.KeyEnter))
	reply = proto.DialogResponse{}
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Answer != nil && len(reply.Answer.Choices) == 0 && strings.Join(reply.Answer.Custom, "") == literal, "custom text was interpreted as an escaped choice", reply)
}

func TestQuestionnaireReadLongReview(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	q := view.Question{Question: "Notes?", Answer: &view.QuestionAnswer{Custom: []string{strings.Repeat("word ", 430) + "FINISH"}}}
	q2 := view.Question{Question: "Confirm?", Answer: &view.QuestionAnswer{Custom: []string{"yes"}}}
	withDialogs(t, m, "a", proto.Dialog{ID: "review", Method: "select", Questionnaire: &view.Questionnaire{Questions: []view.Question{q, q2}, Active: 2, Submit: "Send"}})
	mustContain(t, m, "Notes?")
	mustNotContain(t, m, "FINISH")
	for range 52 {
		press(t, m, key(tea.KeyDown, tea.ModShift))
	}
	mustContain(t, m, "FINISH")
	_, g := m.renderPopup(tb.ask, 70, 8)
	require.That(t, g.rows > 0, "short pane lost selection")
	press(t, m, key(tea.KeyEnter))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Page != nil && *reply.Page == 0 && reply.Value == nil, "reading sent the review", reply)
}

func TestInlineDialogReviewScroll(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	withDialogs(t, m, "a", proto.Dialog{ID: "review", Method: "select", Title: "Review", Message: "First answer\n" + strings.Repeat("Another\n", 40) + "Last answer", Options: []string{"Edit", "Send"}})
	mustContain(t, m, "First answer")
	mustNotContain(t, m, "Last answer")
	for range 42 {
		press(t, m, key(tea.KeyDown, tea.ModShift))
	}
	mustContain(t, m, "Last answer")
	for range 42 {
		press(t, m, key(tea.KeyDown, tea.ModShift))
	}
	rows, _ := m.renderPopup(tb.ask, 55, 6)
	require.That(t, strings.Contains(ansi.Strip(strings.Join(rows, "")), "Last answer"), "short pane hid the review", rows)
	press(t, m, key(tea.KeyEnter))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Value != nil && *reply.Value == "Edit", "reading changed the selected action", reply)
}

func TestInlineDialogWrappedOptions(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("保留完整的 mixed文字", 8) + "末尾"
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	dialog := proto.Dialog{ID: "q", Title: "Choose", Method: "select", Options: []string{long, "another"}}
	withDialogs(t, m, "a", dialog)
	p := tb.ask
	rows, g := m.renderPopup(p, 80, 30)
	for i, s := range rows {
		rows[i] = ansi.Strip(s)
		require.Thatf(t, ansi.StringWidth(s) == g.w, "row width: %q", s)
	}
	flat := strings.NewReplacer(" ", "", "│", "").Replace(strings.Join(rows, ""))
	require.That(t, strings.Contains(flat, strings.ReplaceAll(long, " ", "")), rows)
	m.popupKey(p, key(tea.KeyDown))
	require.That(t, p.selected == 1, "down did not advance one option")
	m.popupKey(p, key(tea.KeyUp))
	cmd := m.popupClick(p, g, 2, g.optionY+1)
	drain(t, m, cmd)
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Value != nil && *reply.Value == long, reply)
	plain := newPopup(kindList, "List")
	plain.options = []option{{label: long}}
	rows, g = m.renderPopup(plain, 110, 30)
	require.That(t, g.w == 72 && strings.Contains(ansi.Strip(rows[g.optionY]), "…"), rows)
}

func TestInputWithSuggestions(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"second", "sec"} {
		t.Run(value, func(t *testing.T) {
			m, d := modelFixture(t)
			focusLive(t, m, d, "a")
			withDialogs(t, m, "a", proto.Dialog{ID: "one", Method: "input", Title: "Pick", Options: []string{"first", "second"}})
			mustContain(t, m, "second")
			if value == "second" {
				press(t, m, key(tea.KeyDown))
			} else {
				typeText(t, m, value)
				mustNotContain(t, m, "No matches", "无匹配项")
			}
			press(t, m, key(tea.KeyEnter))
			var reply proto.DialogResponse
			expect(t, d, proto.MethodSessionDialog, &reply)
			require.That(t, reply.Value != nil && *reply.Value == value, reply)
		})
	}
}

func TestInlineDialogQueueSurvivesResubscribe(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	first := proto.Dialog{ID: "one", Method: "input", Title: "First", Created: 1}
	second := proto.Dialog{ID: "two", Method: "confirm", Title: "Second", Created: 2}
	withDialogs(t, m, "a", second, first)
	mustContain(t, m, "First +1")
	typeText(t, m, "my answer")
	p := tb.ask
	tb.ready = false
	m.syncDialogs()
	require.That(t, !tb.canAnswer() && tb.ask == p, "unsynced card should be retained but disabled")
	tb.ready = true
	withDialogs(t, m, "a", second, first)
	require.That(t, tb.ask == p && p.edit.Value() == "my answer", "answer draft lost on resubscribe")
	press(t, m, key(tea.KeyEnter))
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.That(t, reply.Dialog == "one" && reply.Value != nil && *reply.Value == "my answer", reply)
	mustContain(t, m, "Second")
	mustNotContain(t, m, "First +1")
}

func TestInlineDialogScrollAndClick(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items[0].Text = strings.Repeat("earlier message\n\n", 100)
	queueFixture(&tb.snapshot.Meta, "waiting in queue")
	tb.dirty = true
	withDialogs(t, m, "a", proto.Dialog{ID: "q", Method: "select", Title: "Choose one", Options: []string{"alpha", "beta"}})
	mustContain(t, m, "Choose one", "waiting in queue")
	g := m.lay.ask
	require.That(t, g.y == m.lay.bodyTop+tb.doc.LineCount()+tb.queueHeight-tb.offset && g.y+tb.askHeight == m.lay.bodyTop+m.lay.bodyHeight, g)
	x := m.lay.mainX + g.x + 2
	y := g.y + g.optionY + 1
	require.That(t, !m.beginSelection(tea.Mouse{X: x, Y: y}, selTranscript), "card row was selectable as transcript text")
	press(t, m, key(tea.KeyTab))
	for i := 0; i < 6; i++ {
		m.wheel(tea.Mouse{X: x, Y: 1, Button: tea.MouseWheelUp})
	}
	mustNotContain(t, m, "Choose one", "waiting in queue")
	mustContain(t, m, "待答提问", "earlier message")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "Choose one")
	clickAt(t, m, x, y)
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	require.Thatf(t, reply.Value != nil && *reply.Value == "beta", "clicked option: %+v", reply)
}
