package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestInlineDialogLeavesComposerUsable(t *testing.T) {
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
	m, d := modelFixture(t)
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":{"tui.input.submit":"alt+enter","tui.select.confirm":[],"tui.select.cancel":"ctrl+u"}}`), 0600))
	_, keys, err := config.ReadPreferences().Load()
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

func TestInlineDialogWrappedOptions(t *testing.T) {
	long := strings.Repeat("保留完整的 mixed文字", 8) + "末尾"
	question := strings.Repeat("请仔细比较不同方案。", 10) + "选哪个？"
	for _, questionnaire := range []bool{false, true} {
		m, d := modelFixture(t)
		tb := focusLive(t, m, d, "a")
		dialog := proto.Dialog{ID: "q", Title: "Choose", Method: "select", Options: []string{long, "another"}}
		if questionnaire {
			payload, _ := json.Marshal(map[string]any{"questions": []map[string]any{{"label": strings.Repeat("超长标题", 10), "question": question, "options": dialog.Options, "multiSelect": true}}})
			dialog.Method, dialog.Title, dialog.Placeholder = "input", askQuestionTitle, string(payload)
		}
		withDialogs(t, m, "a", dialog)
		p := tb.ask
		rows, g := m.renderPopup(p, 80, 30)
		for i, s := range rows {
			rows[i] = ansi.Strip(s)
			require.Thatf(t, ansi.StringWidth(s) == g.w, "row width: %q", s)
		}
		if questionnaire {
			t.Log("\n" + strings.Join(rows, "\n"))
		}
		flat := strings.NewReplacer(" ", "", "│", "").Replace(strings.Join(rows, ""))
		require.That(t, strings.Contains(flat, strings.ReplaceAll(long, " ", "")) && !(questionnaire && (!strings.Contains(flat, question) || !strings.Contains(flat, strings.Repeat("超长标题", 10)))), rows)
		m.popupKey(p, key(tea.KeyDown))
		require.That(t, p.selected == 1, "down did not advance one option")
		m.popupKey(p, key(tea.KeyUp))
		cmd := m.popupClick(p, g, 2, g.optionY+1)
		if !questionnaire {
			drain(t, m, cmd)
			var reply proto.DialogResponse
			expect(t, d, proto.MethodSessionDialog, &reply)
			require.That(t, reply.Value != nil && *reply.Value == long, reply)
		} else {
			if a := p.quest.answers[0].Answers; len(a) != 1 || a[0] != long {
				t.Fatal(a)
			}
			rows, g = m.renderPopup(p, 80, 30)
			for i, s := range rows {
				if strings.Contains(ansi.Strip(s), "another") {
					m.popupClick(p, g, 2, i)
					break
				}
			}
			if a := p.quest.answers[0].Answers; len(a) != 2 || a[1] != "another" {
				t.Fatal(a)
			}
		}
		plain := newPopup(kindList, "List")
		plain.options = []option{{label: long}}
		rows, g = m.renderPopup(plain, 110, 30)
		require.That(t, g.w == 72 && strings.Contains(ansi.Strip(rows[g.optionY]), "…"), rows)
	}
}

func TestInlineDialogQueueSurvivesResubscribe(t *testing.T) {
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
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items[0].Text = strings.Repeat("earlier message\n\n", 100)
	tb.snapshot.Meta.FollowUp = []string{"waiting in queue"}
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
