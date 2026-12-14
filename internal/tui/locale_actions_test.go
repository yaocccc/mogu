package tui

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// Bilingual copy of commands, help, pickers, sessions, projects, dialogs and
// the questionnaire. The fixtures start in Chinese; these tests switch.

var han = regexp.MustCompile(`\p{Han}`)

func noHan(t *testing.T, what string, parts ...string) {
	t.Helper()
	for _, s := range parts {
		require.Thatf(t, !han.MatchString(s), "%s has Chinese copy in English: %q", what, s)
	}
}

// popupText is everything a popup shows of its own.
func popupText(p *popup) []string {
	out := []string{p.title, p.subtitle, p.message, p.help, p.edit.Area.Placeholder}
	for _, o := range p.options {
		out = append(out, o.label, o.detail)
	}
	return out
}

func TestCommandAndKeyCopyIsComplete(t *testing.T) {
	for _, c := range builtins {
		require.Thatf(t, c.help.en != "" && c.help.zh != "" && (c.args.en == "") == (c.args.zh == ""), "/%s lacks a translation: %+v %+v", c.name, c.help, c.args)
		noHan(t, "/"+c.name, c.help.en, c.args.en)
	}
	for _, k := range keymap {
		require.Thatf(t, k.help.en != "" && k.help.zh != "" && k.scope.en != "" && k.scope.zh != "", "%s lacks a translation", k.action)
		noHan(t, k.action, k.help.en, k.scope.en)
	}
	for _, a := range projectActions {
		require.That(t, a.en != "" && a.zh != "", "project action lacks a translation", a)
	}
}

// The help, the slash completion and the command list follow a language
// switch at once: they are picked when shown, not when built.
func TestHelpAndCompletionFollowLanguage(t *testing.T) {
	m, _ := modelFixture(t)
	zh := m.helpText()
	require.That(t, strings.Contains(zh, "【斜杠命令】") && strings.Contains(zh, "在当前项目新建会话"), "Chinese help", zh)
	m.setLanguage(i18n.English)
	en := m.helpText()
	noHan(t, "help", en)
	for _, want := range []string{"[Input]", "[Slash commands]", "New session in the current project", "/name [name]", "Browse and resume past sessions", "^N"} {
		require.Thatf(t, strings.Contains(en, want), "English help lacks %q:\n%s", want, en)
	}
	typeText(t, m, "/")
	items := m.cur.comp.items
	require.That(t, len(items) != 0, "no completion")
	for _, it := range items {
		noHan(t, "completion", it.detail)
	}
	press(t, m, key(tea.KeyEscape))
	m.cur.editor.SetValue("")
	press(t, m, key('/'))
	typeText(t, m, "help")
	press(t, m, key(tea.KeyEnter))
	p := m.findPopup("help")
	require.That(t, p != nil && p.title == "Key bindings and commands", "help popup", p)
	noHan(t, "help popup", popupText(p)...)

	m.setLanguage(i18n.Chinese)
	if d := m.slashItems(m.cur, "name")[0].detail; !strings.Contains(d, "[名称]") || !strings.Contains(d, "重命名") {
		t.Fatalf("Chinese completion %q", d)
	}
	if d := m.slashItems(m.cur, "new")[0].detail; d != "新建会话（本地草稿，首次发送时才创建会话文件）" {
		t.Fatalf("Chinese completion %q", d)
	}
}

func TestToastsFollowLanguage(t *testing.T) {
	m, _ := modelFixture(t)
	m.requireSession()
	if !strings.Contains(m.toast.text, "请先发送一条消息") {
		t.Fatal(m.toast.text)
	}
	m.setLanguage(i18n.English)
	m.requireSession()
	if m.toast.text != "Send a message to create a session first, or choose an existing one" {
		t.Fatal(m.toast.text)
	}
	m.sidebarCommand("right")
	if m.toast.text != "Sidebar position saved: right" {
		t.Fatal(m.toast.text)
	}
	m.cur.editor.SetValue("")
	m.lastClear = time.Time{}
	press(t, m, key('c', tea.ModCtrl))
	noHan(t, "clear toast", m.toast.text)
	if !strings.Contains(m.toast.text, "again to quit the client") {
		t.Fatal(m.toast.text)
	}
}

func TestResumeAndSessionDialogsFollowLanguage(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{{File: "/s/one.jsonl", Name: "会话一", Cwd: "/project", Modified: time.Now().UnixMilli()}}}, nil
	})
	m.setLanguage(i18n.English)
	typeText(t, m, "/resume")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodSessionsList, nil)
	p := m.findPopup("resume")
	if p == nil || p.title != "Resume session" || p.resumeFilter() != "project" || !strings.HasPrefix(p.help, "⏎ open   tab scope") {
		t.Fatalf("resume popup %+v", p)
	}
	// The session name is user data and stays as it is.
	if p.options[0].label != "会话一" {
		t.Fatal(p.options[0].label)
	}
	noHan(t, "resume", p.title, p.help, p.edit.Area.Placeholder)
	mustContain(t, m, "Current project", "All projects")
	mustNotContain(t, m, "Archived")
	press(t, m, key(tea.KeyTab))
	var scope proto.SessionsListParams
	expect(t, d, proto.MethodSessionsList, &scope)
	require.That(t, p.resumeFilter() == "all" && scope.Cwd == "" && !scope.Hidden, scope)
	press(t, m, key('d', tea.ModCtrl))
	c := m.top()
	if c == nil || c.title != "Delete session" || !strings.Contains(c.message, `"会话一"`) || c.options[0].label != "OK" || c.options[1].label != "Cancel" {
		t.Fatalf("delete confirmation %+v", c)
	}
	press(t, m, key('n'))
	press(t, m, key(tea.KeyEscape))

	// A popup built in Chinese keeps working; one built after the switch is
	// Chinese again.
	m.setLanguage(i18n.Chinese)
	m.askDelete(target{session: "x", file: "/s/x.jsonl", title: "X"})
	if c := m.top(); c.title != "删除会话" || c.options[0].label != "确定" || !strings.Contains(c.message, "永久删除「X」") {
		t.Fatalf("Chinese confirmation %+v", c)
	}
}

func TestExtensionDialogsFollowLanguage(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	now := time.Now().UnixMilli()
	m.setLanguage(i18n.English)
	withDialogs(t, m, "a", proto.Dialog{ID: "c", Method: "confirm", Created: now, TimeoutMS: 30000})
	p := m.cur.ask
	require.Thatf(t, p != nil && p.title == "Extension request" && p.options[0].label == "No" && p.options[1].label == "Yes", "English confirm %+v", p)
	mustContain(t, m, "s left")
	mustNotContain(t, m, "剩余")
	withDialogs(t, m, "a")
	m.setLanguage(i18n.Chinese)
	withDialogs(t, m, "a", proto.Dialog{ID: "c2", Method: "confirm", Title: "Sure?", Created: now})
	if p := m.cur.ask; p == nil || p.title != "Sure?" || p.options[0].label != "否" || p.options[1].label != "是" {
		t.Fatalf("Chinese confirm %+v", p)
	}
	press(t, m, key('y')) // the shortcuts do not depend on the labels
	var r proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &r)
	require.That(t, r.Confirmed != nil && *r.Confirmed, r)

	// Editor help, and the default filter hint of a long select.
	m.setLanguage(i18n.English)
	opts := []string{"1", "2", "3", "4", "5", "6", "7"}
	withDialogs(t, m, "a", proto.Dialog{ID: "s", Method: "select", Title: "Pick", Options: opts, Created: now})
	screen(m)
	if p := m.cur.ask; p.edit.Area.Placeholder != "Type to filter…" {
		t.Fatal(p.edit.Area.Placeholder)
	}
	m.setLanguage(i18n.Chinese)
	screen(m)
	if p := m.cur.ask; p.edit.Area.Placeholder != "输入以筛选…" {
		t.Fatal("the default filter hint did not follow the language:", p.edit.Area.Placeholder)
	}
	typeText(t, m, "zz")
	mustContain(t, m, "无匹配项")
	withDialogs(t, m, "a")
	m.setLanguage(i18n.English)
	withDialogs(t, m, "a", proto.Dialog{ID: "e", Method: "editor", Title: "Notes", Created: now})
	if p := m.cur.ask; !strings.Contains(p.help, " new line · ^S confirm · ") || !strings.HasSuffix(p.help, " cancel") {
		t.Fatal(p.help)
	}
}

func TestQuestionnaireFollowsLanguage(t *testing.T) {
	m, d := modelFixture(t)
	focusLive(t, m, d, "a")
	m.setLanguage(i18n.English)
	payload, _ := json.Marshal(map[string]any{"questions": []map[string]any{
		{"question": "颜色？", "options": []string{"红", "蓝"}},
		{"label": "Pets", "question": "Which pets?", "options": []string{"cat", "dog"}, "multiSelect": true},
	}})
	withDialogs(t, m, "a", proto.Dialog{ID: "qq", Method: "input", Title: askQuestionTitle, Placeholder: string(payload), Created: time.Now().UnixMilli()})
	p := m.cur.ask
	require.Thatf(t, p != nil && p.quest != nil && p.title == "Answer questions", "questionnaire %+v", p)
	// The question and options are the extension's data and stay as given.
	mustContain(t, m, "[Question 1]", "颜色？", "红", "Type your own…", "Review")
	if !strings.Contains(p.help, "⏎ submit") {
		t.Fatal(p.help)
	}
	press(t, m, key(tea.KeyRight), key(tea.KeyRight)) // the review tab
	if p.options[0].label != "1. 颜色？: not submitted" || p.options[len(p.options)-1].label != "Submit" {
		t.Fatalf("review %+v", p.options)
	}
	press(t, m, key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyDown), key(tea.KeyDown), key(tea.KeyEnter))
	if !strings.Contains(p.message, "(submit this question first)") {
		t.Fatal(p.message)
	}
	press(t, m, key(tea.KeyRight)) // Pets
	press(t, m, key(tea.KeyEnter))
	if !strings.Contains(p.message, "(choose at least one)") {
		t.Fatal(p.message)
	}
	noHan(t, "questionnaire", p.title, p.subtitle, p.help, p.edit.Area.Placeholder)
}

func TestProjectCopyFollowsLanguage(t *testing.T) {
	m, d := wideFixture(t)
	projectDaemon(d, []proto.Project{{Name: "project", Cwd: "/project", LastUsed: 2}, {Name: "alpha", Cwd: "/home/u/alpha", Pinned: true, LastUsed: 1}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	expect(t, d, proto.MethodProjectsList, nil)
	m.setLanguage(i18n.English)
	drain(t, m, m.openProjectPicker())
	mustContain(t, m, "+ Add Project…")
	mustNotContain(t, m, "添加项目")
	i := 0
	for j, p := range m.projects {
		if p.Name == "alpha" {
			i = j
		}
	}
	m.picker.selected = i
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "Unpin", "Rename", "Delete")
	press(t, m, key(tea.KeyUp)) // Delete
	press(t, m, key(tea.KeyEnter))
	c := m.top()
	if c == nil || c.title != "Delete project?" || !strings.Contains(c.message, "Only removes alpha from the list") || c.options[0].label != "Delete" || c.options[1].label != "Cancel" {
		t.Fatalf("delete project %+v", c)
	}
	press(t, m, key(tea.KeyEnter)) // default Cancel
	require.That(t, m.top() == nil, "confirmation stayed")

	// The add form: labels, hint and its clickable action labels.
	m.picker = nil
	m.openProjectForm(false, nil)
	b := m.formBox()
	rows := strings.Join(m.formRows(b), "\n")
	for _, want := range []string{"Name", "Path", "+ Add", "Close"} {
		if !strings.Contains(ansi.Strip(rows), want) {
			t.Fatalf("form lacks %q:\n%s", want, ansi.Strip(rows))
		}
	}
	noHan(t, "project form", ansi.Strip(rows))
	m.setLanguage(i18n.Chinese)
	b = m.formBox()
	rows = ansi.Strip(strings.Join(m.formRows(b), "\n"))
	for _, want := range []string{"名称", "路径", "+ 添加", "关闭", "tab 切换 · esc 关闭"} {
		require.Thatf(t, strings.Contains(rows, want), "Chinese form lacks %q:\n%s", want, rows)
	}
	// The wider Chinese labels stay clickable: find 关闭 on the action row.
	for y := b.y; y < b.y+b.height; y++ {
		for x := b.x; x < b.x+b.width; x++ {
			if m.formActionAt(b, x, y) == projectCloseLabel {
				drain(t, m, m.formClick(x, y))
				require.That(t, m.form == nil, "关闭 did not close the form")
				return
			}
		}
	}
	t.Fatal("no Close target on the Chinese form")
}

func TestPickersFollowLanguageAndThemesKeepIt(t *testing.T) {
	m, _ := modelFixture(t)
	m.setLanguage(i18n.English)
	original := m.opts.ThemeName
	p := openSetting(t, m)
	press(t, m, key(tea.KeyEnter))
	require.Thatf(t, m.top() == p && p.title == "Settings / Theme" && strings.Contains(p.help, "apply") && strings.Contains(p.help, "back"), "theme picker %+v", p)
	press(t, m, key(tea.KeyDown)) // preview a theme loaded from disk
	if m.opts.ThemeName == original || m.opts.Theme.Language != i18n.English {
		t.Fatal("preview lost the language", m.opts.ThemeName, m.opts.Theme.Language)
	}
	press(t, m, key(tea.KeyEscape)) // restore
	if m.opts.ThemeName != original || m.opts.Theme.Language != i18n.English {
		t.Fatal("restore lost the language", m.opts.Theme.Language)
	}
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown), key(tea.KeyEnter))
	if m.opts.Theme.Language != i18n.English || !strings.HasPrefix(m.toast.text, "Theme saved: ") {
		t.Fatal("save", m.opts.Theme.Language, m.toast.text)
	}
	if th, err := config.LoadTheme(m.opts.ThemeName); err != nil || th.Language == i18n.English {
		t.Fatal("a theme from disk should not carry a language", err)
	}
	if m.language != i18n.English {
		t.Fatal(m.language)
	}
}

func TestRequestFailuresFollowLanguage(t *testing.T) {
	m, _ := modelFixture(t)
	m.setLanguage(i18n.English)
	cases := []struct {
		r    request
		e    proto.Error
		want string
	}{
		{request{method: proto.MethodSessionPrompt}, proto.Error{Code: proto.CodeUnknown, Message: "lost"}, "Input outcome unknown · not resent · alt+r · lost"},
		{request{method: proto.MethodSessionNew}, proto.Error{Code: "internal", Message: "boom"}, "Creating the session failed (internal): boom · draft restored"},
		{request{method: proto.MethodSessionDialog}, proto.Error{Code: "internal", Message: "x"}, "Reply failed: x"},
		{request{method: proto.MethodSessionOpen}, proto.Error{Code: "internal", Message: "x"}, "Opening the session failed (internal): x"},
		{request{method: "fs.custom"}, proto.Error{Code: proto.CodeReadOnly, Message: "x"}, "Read-only: x"},
		{request{method: "fs.custom"}, proto.Error{Code: "internal", Message: "x"}, "fs.custom failed (internal): x"},
	}
	for _, c := range cases {
		e := c.e
		m.failed(c.r, nil, &e)
		if m.toast.text != c.want {
			t.Fatalf("%s: %q", c.r.method, m.toast.text)
		}
	}
	e := proto.Error{Code: proto.CodeBusy}
	m.failed(request{method: proto.MethodSessionsDelete, session: "s", file: "/project/session.jsonl"}, nil, &e)
	c := m.top()
	require.Thatf(t, c != nil && c.title == "Session is running" && c.message == "Deleting stops the running task first. Force delete?", "busy delete %+v", c)
	noHan(t, "busy delete", popupText(c)...)
	press(t, m, key(tea.KeyEscape))

	m.setLanguage(i18n.Chinese)
	e = proto.Error{Code: "internal", Message: "boom"}
	m.failed(request{method: proto.MethodSessionPrompt}, nil, &e)
	if m.toast.text != "输入结果未知 · 未自动重发 · alt+r · boom" {
		t.Fatal(m.toast.text)
	}
}
