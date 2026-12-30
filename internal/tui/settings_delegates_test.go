package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func delegateFixture(t *testing.T, profiles ...proto.DelegateProfile) (*Model, *fakeDaemon) {
	t.Helper()
	m, d := wideFixture(t)
	m.setLanguage(i18n.English)
	m.setInfo(proto.DaemonInfo{Hostname: "box", DefaultCwd: "/fallback"})
	m.cur.cwd = "/project"
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: append([]proto.DelegateProfile{}, profiles...)}, nil))
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "hidden", Model: "offline"},
		{BackendID: "local", Model: "small", Available: true},
		{BackendID: "remote", Provider: "cloud", Model: "large", Available: true, Thinking: []string{"high"}},
	}}, nil))
	typeText(t, m, "/setting delegates")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() != nil && m.top().settings.group == "delegates")
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	mustShowUsage(t, m, "Subagents", "box", "Next process start only")
	return m, d
}

func TestSettingDelegateFormLayout(t *testing.T) {
	v := proto.DelegateProfile{Name: "audit", Backend: "remote", Model: "large", Description: "检查\n测试", Thinking: "high"}
	m, d := delegateFixture(t, proto.DelegateProfile{Name: "first"}, v, proto.DelegateProfile{Name: "last"})
	m.setLanguage(i18n.Chinese)
	p := m.top()
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	press(t, m, key(tea.KeyDown))
	rows, g := m.renderSettings(p, 91, 24)
	require.That(t, g.h == 20 && g.optionY == 3 && g.previewLeft == 32, g)
	for i, name := range []string{"first", "› audit", "last", "+ 添加配置"} {
		x, y := delegateCell(t, rows, name)
		require.That(t, y == g.optionY+1+2*i && x < g.optionRight, name, x, y)
	}
	for _, x := range []int{g.optionLeft, g.previewLeft} {
		drain(t, m, m.popupClick(p, g, x, g.optionY+2))
		require.That(t, p.selected == 1 && p.stash.(*daemonSettingsPage).delegate == nil)
	}
	noQueuedRequest(t, d)
	drain(t, m, m.popupClick(p, g, g.previewLeft, g.optionY+4))
	expect(t, d, proto.MethodModelsPreview, nil)
	require.That(t, p.options[p.selected].value == "description" && p.delegateInput() != nil)
	for _, width := range []int{91, 55, 91} {
		rows, g := m.renderPopup(m.top(), width, 24)
		label, value, nameY, descX := 34, 45, 4, 45
		help := "↑↓ 选择 · tab 分组 · Enter 换行 · Ctrl+S 下一项 · esc 返回"
		if width == 55 {
			label, value, nameY, descX = 5, 15, 3, 5
			help = "tab · Enter 换行 · Ctrl+S 下一项 · esc 返回"
		} else {
			_, y := delegateCell(t, rows, "› audit")
			require.That(t, y == 6)
		}
		require.That(t, g.h == 20 && g.editX == descX && g.editY == 6 && g.editRows == 3 && g.editX+g.editW == g.w-3, g)
		for _, cell := range []struct {
			text string
			x, y int
		}{
			{"名称", label, nameY}, {"audit", value, nameY}, {"描述", label, nameY + 2},
			{"检查", descX, 6}, {"测试", descX, 7}, {"仅供父会话选择，不注入子会话。", descX, 9},
			{"模型", label, 11}, {"remote · large", value, 11}, {"思考档位", label, 13}, {"high", value, 13},
			{"下次启动会话进程时生效", label, 16}, {help, 3, 18},
		} {
			x, y := delegateCell(t, rows, cell.text)
			require.That(t, x == cell.x && y == cell.y, cell, x, y)
		}
		for _, row := range rows[6:9] {
			require.That(t, ansi.Cut(ansi.Strip(row), descX-2, descX) == "│ " && !strings.Contains(row, "\x1b[48;"), row)
		}
		body := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, !strings.Contains(body, "不影响") && strings.Contains(body, "保存") && strings.Contains(body, "删除"), body)
	}
	noQueuedRequest(t, d)
}

func TestSettingDelegateCatalogClicks(t *testing.T) {
	var profiles []proto.DelegateProfile
	for _, ch := range "abcdefghi" {
		profiles = append(profiles, proto.DelegateProfile{Name: "worker-" + string(ch), Backend: "local", Model: "small", Description: "First\nSecond"})
	}
	m, d := delegateFixture(t, profiles...)
	p := m.top()
	m.update(tea.WindowSizeMsg{Width: 121, Height: 34})
	p.selectValue("add")
	rows := strings.Split(screen(m), "\n")
	tabX, tabY := delegateCell(t, rows, "Connection")
	wantShape(t, m, tabX, tabY, pointerHand, "group above preview")
	x, y := delegateCell(t, rows, "worker-h")
	require.That(t, m.lay.popup.first > 0 && m.lay.popup.h == 20)
	wantShape(t, m, x, y-1, pointerText, "profile spacing")
	wantShape(t, m, x, y, pointerHand, "catalog entry")
	clickAt(t, m, x, y-1)
	noQueuedRequest(t, d)
	clickAt(t, m, x, y)
	expect(t, d, proto.MethodModelsPreview, nil)
	wantShape(t, m, x, y, pointerHand, "active profile")
	wantShape(t, m, x, y-1, pointerText, "inactive spacing")
	m.wheel(tea.Mouse{X: x, Y: y, Button: tea.MouseWheelDown})
	require.That(t, p.selected == 0, "wheel over catalog changed the field")
	g := m.lay.popup
	wantShape(t, m, m.lay.mainX+g.x+g.optionLeft-2, y, pointerText, "column divider")
	m.wheel(tea.Mouse{X: m.lay.mainX + g.x + g.optionLeft, Y: y, Button: tea.MouseWheelDown})
	require.That(t, p.selected == 1, "wheel did not move the active field")
	e := p.stash.(*daemonSettingsPage).delegate
	require.That(t, e != nil && e.after == profiles[7])
	m.update(tea.WindowSizeMsg{Width: 55, Height: 34})
	x, y = delegateCell(t, strings.Split(screen(m), "\n"), "Second")
	clickAt(t, m, x, y)
	require.That(t, m.top() == p && p.delegateInput() != nil)
	value := strings.Repeat("Long line with 中文\n", 12) + "final-line"
	replaceDelegateText(t, m, value)
	for _, width := range []int{55, 121, 55} {
		m.update(tea.WindowSizeMsg{Width: width, Height: 34})
		mustContain(t, m, "final-line", "Ctrl+S")
		g := m.lay.popup
		require.That(t, g.editRows == 3 && g.cursor(p, 34) != nil && p.delegateInput().Value() == value, g)
	}
	press(t, m, key('s', tea.ModCtrl))
	require.That(t, m.top() == p && e.after.Description == value)
	noQueuedRequest(t, d)
}

func TestSettingDelegateSplit(t *testing.T) {
	first := proto.DelegateProfile{Name: "one", Backend: "local", Model: "small", Description: "First: inspect the proposed changes and report any regressions."}
	second := proto.DelegateProfile{Name: "two", Backend: "remote", Model: "large", Description: "Second: 检查代码和测试，并报告潜在的问题。", Thinking: "high"}
	m, d := delegateFixture(t, first, second)
	p := m.top()
	page := p.stash.(*daemonSettingsPage)
	_, old := m.renderSettings(p, 100, 20)
	require.That(t, old.previewLeft > old.optionRight)
	press(t, m, key(tea.KeyDown))
	drain(t, m, m.popupClick(p, old, old.previewLeft, old.optionY+1))
	mustShowUsage(t, m, "Description Second:", "remote · large", "high")
	// A long description can wrap within the shared detail column.
	rows, layout := m.renderSettings(p, 90, 20)
	var detail strings.Builder
	for _, row := range rows {
		detail.WriteString(strings.TrimSpace(ansi.Cut(ansi.Strip(row), layout.previewLeft, layout.w-3)))
	}
	require.That(t, strings.Contains(detail.String(), strings.ReplaceAll(second.Description, " ", "")), detail.String())
	mustNotContain(t, m, "First", "small")
	_, g := m.renderSettings(p, 100, 20)
	require.That(t, page.delegate == nil && g.previewEntry == &p.options[1])
	noQueuedRequest(t, d)
	drain(t, m, m.popupClick(p, g, g.previewLeft, g.optionY+3))
	expect(t, d, proto.MethodModelsPreview, nil)
	e := page.delegate
	require.That(t, e != nil && e.after == second && p.options[p.selected].value == "description")
	replaceDelegateText(t, m, "draft")
	_, narrow := m.renderSettings(p, 50, 20)
	_, wide := m.renderSettings(p, 100, 20)
	require.That(t, narrow.optionLeft == g.optionLeft && wide.optionLeft == g.previewLeft)
	drain(t, m, m.popupClick(p, wide, g.optionLeft, g.optionY+1))
	require.That(t, m.top().kind == kindConfirm && m.top().selected == 1)
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() == p && page.delegate == e && p.options[p.selected].value == "description")
	mustShowUsage(t, m, "draft")
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{first}}, nil))
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	mustShowUsage(t, m, "draft", "changed")
	mustNotContain(t, m, "› one")
	// A refresh invalidates the old click, even when the row index still exists.
	drain(t, m, m.popupClick(p, wide, g.optionLeft, g.optionY+1))
	require.That(t, m.top() == p && page.delegate == e)
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.top().kind == kindConfirm && m.top().selected == 1)
	press(t, m, key('y'))
	mustShowUsage(t, m, "First", "regressions.")
	_, single := m.renderSettings(p, 50, 20)
	require.That(t, single.previewEntry == nil && single.optionLeft == g.optionLeft)
	press(t, m, key(tea.KeyDown))
	_, add := m.renderSettings(p, 100, 20)
	require.That(t, add.previewLeft == g.previewLeft && p.options[p.selected].value == "add")
	// No Save target in preview. Only clicking an actual field opens a draft.
	drain(t, m, m.popupClick(p, add, add.previewLeft, add.optionY+12))
	require.That(t, page.delegate == nil)
	noQueuedRequest(t, d)
	drain(t, m, m.popupClick(p, add, add.previewLeft, add.optionY+1))
	expect(t, d, proto.MethodModelsPreview, nil)
	require.That(t, page.delegate != nil && page.delegate.before == nil && p.options[p.selected].value == "name")
	noQueuedRequest(t, d)
}

func TestSettingDelegateDescriptionRows(t *testing.T) {
	v := proto.DelegateProfile{Name: "check", Backend: "local", Model: "small", Description: "Inspect\nTests\a"}
	m, d := delegateFixture(t, v)
	p := m.top()
	for _, width := range []int{100, 100, 60, 50} {
		rows, g := m.renderSettings(p, width, 20)
		label, labelY := delegateCell(t, rows, "Description")
		x, firstY := delegateCell(t, rows, "Inspect")
		x2, secondY := delegateCell(t, rows, "Tests")
		if width < 60 {
			require.That(t, firstY == labelY+1 && x == label, rows)
		} else {
			gap := 3
			if width == 60 {
				gap = 2
			}
			require.That(t, firstY == labelY && x == label+len("Description")+gap, rows)
		}
		require.That(t, secondY == firstY+1 && x2 == x, rows)
		second := rows[secondY]
		require.That(t, !strings.Contains(second, "\a") && strings.Count(strings.Join(rows, "\n"), "Tests") == 1)
		if g.previewEntry != nil {
			drain(t, m, m.popupClick(p, g, x2, secondY))
			expect(t, d, proto.MethodModelsPreview, nil)
			require.That(t, p.options[p.selected].value == "description")
			continue
		}
		_, y := delegateCell(t, rows, "Delete")
		require.That(t, g.editable && ansi.Cut(ansi.Strip(second), x2-2, x2) == "│ " && strings.Contains(rows[y], "Save"), rows)
		require.That(t, strings.Contains(strings.Join(rows, "\n"), "not sent to child"), rows)
		drain(t, m, m.popupClick(p, g, x2, secondY))
		require.That(t, m.top() == p && p.delegateInput() != nil)
		typeText(t, m, "discard")
		press(t, m, key(tea.KeyEsc))
		require.That(t, m.top().kind == kindConfirm && m.top().selected == 1)
		press(t, m, key('y'), key(tea.KeyEnter))
		expect(t, d, proto.MethodModelsPreview, nil)
		require.That(t, p.stash.(*daemonSettingsPage).delegate.after == v)
		rows, g = m.renderSettings(p, width, 20)
		del, y := delegateCell(t, rows, "Delete")
		drain(t, m, m.popupClick(p, g, del, y))
		require.That(t, m.top().kind == kindConfirm && p.options[p.selected].value == "delete")
		press(t, m, key(tea.KeyEsc))
		p.selectValue("description")
	}
	press(t, m, key(tea.KeyEsc))
	rows, preview := m.renderSettings(p, 100, 20)
	x, y := delegateCell(t, rows, "Model")
	drain(t, m, m.popupClick(p, preview, x, y))
	expect(t, d, proto.MethodModelsPreview, nil)
	require.That(t, m.top() == p && p.options[p.selected].value == "model")
	noQueuedRequest(t, d)
}

func delegateCell(t *testing.T, rows []string, value string) (int, int) {
	t.Helper()
	for y, row := range rows {
		row = ansi.Strip(row)
		if i := strings.LastIndex(row, value); i >= 0 {
			return ansi.StringWidth(row[:i]), y
		}
	}
	t.Fatalf("missing %q in %v", value, rows)
	return 0, 0
}

func TestSettingDelegateColumns(t *testing.T) {
	v := proto.DelegateProfile{Name: "audit", Description: "检查\nTests", Backend: "remote", Model: "large", Thinking: "high"}
	m, d := delegateFixture(t, v)
	p := m.top()
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese} {
		m.setLanguage(lang)
		for _, width := range []int{100, 100, 50} {
			rows, g := m.renderSettings(p, width, 20)
			label, _ := delegateCell(t, rows, m.tr("Description", "描述"))
			for _, s := range []string{m.tr("Name", "名称"), m.tr("Model", "模型"), m.tr("Thinking", "思考档位")} {
				x, _ := delegateCell(t, rows, s)
				require.That(t, x == label, s, rows)
			}
			for _, s := range []string{"audit", "检查", "Tests", "remote · large", "high"} {
				x, _ := delegateCell(t, rows, s)
				want := label + ansi.StringWidth(m.tr("Description", "思考档位")) + 3
				if width == 50 {
					want--
					if s == "检查" || s == "Tests" {
						want = label
					}
				}
				require.That(t, x == want, s, rows)
			}
			body := ansi.Strip(strings.Join(rows, "\n"))
			names := 1
			if width == 100 {
				names++ // catalog anchor
			}
			require.That(t, strings.Count(body, "remote · large") == 1 && strings.Count(body, "audit") == names, body)
			if g.previewEntry != nil {
				press(t, m, key(tea.KeyEnter))
				expect(t, d, proto.MethodModelsPreview, nil)
			}
		}
		press(t, m, key(tea.KeyEsc))
	}
	noQueuedRequest(t, d)
}

func TestSettingDelegateClippedRoute(t *testing.T) {
	v := proto.DelegateProfile{Name: "audit", Description: "One\nTwo\nThree\nFour", Backend: "worker", Model: "cloud/code-review-2026-large"}
	m, d := delegateFixture(t, v)
	p := m.top()
	for range 2 {
		rows, g := m.renderSettings(p, 60, 20)
		body := ansi.Strip(strings.Join(rows, "\n"))
		for _, want := range []string{"Three…", "worker", "large", "Next process start only"} {
			require.That(t, strings.Contains(body, want), body)
		}
		if g.previewEntry != nil {
			_, y := delegateCell(t, rows, "Model")
			drain(t, m, m.popupClick(p, g, g.previewLeft, y))
			expect(t, d, proto.MethodModelsPreview, nil)
			require.That(t, p.options[p.selected].value == "model")
		}
	}
	noQueuedRequest(t, d)
}

// Replace a field from its initial end position through the real input path.
func replaceDelegateText(t *testing.T, m *Model, text string) {
	t.Helper()
	field := m.top().delegateInput()
	require.That(t, field != nil)
	for range 1 + 2*strings.Count(field.Value(), "\n") {
		press(t, m, key('u', tea.ModCtrl))
	}
	require.That(t, field.Value() == "", field.Value())
	drain(t, m, m.update(tea.PasteMsg{Content: text}))
}

func TestSettingDelegateFocusEditsImmediately(t *testing.T) {
	v := proto.DelegateProfile{Name: "audit", Description: "Check", Backend: "local", Model: "small"}
	m, d := delegateFixture(t, v)
	p := m.top()
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	e := p.stash.(*daemonSettingsPage).delegate
	typeText(t, m, "or") // r in a text field must not refresh the catalog
	require.That(t, e.after.Name == "auditor" && p.selected == 0 && m.top() == p, e.after)
	press(t, m, key(tea.KeyLeft), key('-'), key(tea.KeyRight), key(tea.KeyDown))
	require.That(t, e.after.Name == "audito-r" && p.selected == 1, e.after)
	press(t, m, key(tea.KeyEnter))
	drain(t, m, m.update(tea.PasteMsg{Content: "回归测试"}))
	press(t, m, key(tea.KeyUp), key(tea.KeyEnd), key('!'))
	require.That(t, p.selected == 1 && e.after.Description == "Check!\n回归测试", e.after)
	press(t, m, key(tea.KeyUp), key('s'))
	require.That(t, p.selected == 0 && e.after.Name == "audito-rs", e.after)
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	x, y := delegateCell(t, strings.Split(screen(m), "\n"), "Description")
	clickAt(t, m, x, y)
	typeText(t, m, "r")
	require.That(t, p.selected == 1 && e.after.Description == "Check!r\n回归测试", e.after)
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	require.That(t, p.selected == 2 && m.top() == p)
	mustShowUsage(t, m, "audito-rs", "Check!r", "回归测试", "Save")
	noQueuedRequest(t, d)
}

func TestSettingDelegatePrintableBindings(t *testing.T) {
	m, d := delegateFixture(t)
	p := m.top()
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	setSettingKeys(t, m, `{
		"tui.select.down":"j", "tui.select.up":"k", "tui.select.cancel":"q",
		"tui.select.confirm":"y", "tui.input.submit":"s", "tui.editor.cursorLeft":"h"
	}`)
	typeText(t, m, "job")
	e := p.stash.(*daemonSettingsPage).delegate
	require.That(t, p.selected == 0 && e.after.Name == "job", e.after)
	mustShowUsage(t, m, "↑↓ select", "⏎ next", "esc back")
	press(t, m, key(tea.KeyDown))
	typeText(t, m, "jk qysh")
	require.That(t, p.selected == 1 && e.after.Description == "jk qysh", e.after)
	press(t, m, key(tea.KeyUp))
	require.That(t, p.selected == 0)
	noQueuedRequest(t, d)
}

func TestSettingDelegateSubmitBinding(t *testing.T) {
	m, d := delegateFixture(t)
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	setSettingKeys(t, m, `{"tui.input.submit":"ctrl+s"}`)
	typeText(t, m, "job")
	press(t, m, key(tea.KeyEnter))
	mustShowUsage(t, m, "Enter newline", "Ctrl+S next")
	p := m.top()
	e := p.stash.(*daemonSettingsPage).delegate
	typeText(t, m, "one")
	press(t, m, key(tea.KeyEnter))
	require.That(t, p.selected == 1 && e.after.Description == "one\n", p.selected, e.after)
	typeText(t, m, "two")
	press(t, m, key('s', tea.ModCtrl))
	require.That(t, m.top() == p && p.options[p.selected].value == "model" && e.after.Description == "one\ntwo", p.selected, e.after)
	noQueuedRequest(t, d)
}

func TestSettingDelegateHiddenHostname(t *testing.T) {
	v := proto.DelegateProfile{Name: "job", Description: "Review", Backend: "local", Model: "small"}
	m, d := delegateFixture(t, v)
	host := strings.Repeat("a", 32)
	m.setInfo(proto.DaemonInfo{Hostname: host})
	mustShowUsage(t, m, host)
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	checkGeometry(t, m, 32, 18)
	mustShowUsage(t, m, "Enlarge for daemon name")
	p := m.top()
	require.That(t, m.lay.popup.editable)
	typeText(t, m, "-ac")
	press(t, m, key(tea.KeyLeft))
	drain(t, m, m.update(tea.PasteMsg{Content: "b"}))
	require.That(t, p.delegateInput().Value() == "job-abc", p.delegateInput().Value())
	p.selectValue("save")
	press(t, m, key(tea.KeyEnter))
	noQueuedRequest(t, d)
	checkGeometry(t, m, 90, 24)
	mustShowUsage(t, m, host, "job-abc")
}

func TestSettingDelegateShortScreen(t *testing.T) {
	m, d := delegateFixture(t)
	p := m.top()
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	typeText(t, m, "review")
	for _, h := range []int{13, 10, 9} {
		checkGeometry(t, m, 42, h)
		g := m.lay.popup
		require.That(t, g.editable && g.cursor(p, h) != nil)
		wantShape(t, m, m.lay.mainX+g.x+g.editX, g.y+g.editY, pointerText, "inline input")
		press(t, m, key(tea.KeyEsc))
		mustShowUsage(t, m, "Discard profile changes?", "Discard", "Cancel")
		press(t, m, key(tea.KeyEnter))
		mustShowUsage(t, m, "review")
	}
	noQueuedRequest(t, d)
}

func TestSettingDelegateRefreshWhileTyping(t *testing.T) {
	m, d := delegateFixture(t)
	p := m.top()
	preview := m.update(key(tea.KeyEnter))
	typeText(t, m, "rev")
	drain(t, m, preview)
	expect(t, d, proto.MethodModelsPreview, nil)
	refresh := event(m, proto.EventDelegatesChanged, struct{}{})
	typeText(t, m, "ie")
	drain(t, m, m.update(tea.PasteMsg{Content: "w"}))
	drain(t, m, refresh)
	expect(t, d, proto.MethodDelegatesList, nil)
	e := p.stash.(*daemonSettingsPage).delegate
	require.That(t, e.after.Name == "review" && p.delegateInput().Value() == "review", e.after)
	noQueuedRequest(t, d)
}

func TestSettingDelegateRetryWhileTyping(t *testing.T) {
	m, d := delegateFixture(t)
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	d.on(proto.MethodDelegatesList, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	mustShowUsage(t, m, "Load failed · F5 retry")
	typeText(t, m, "review")
	noQueuedRequest(t, d)
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{}}, nil))
	press(t, m, key(tea.KeyF5))
	expect(t, d, proto.MethodDelegatesList, nil)
	mustNotContain(t, m, "Load failed")
	require.That(t, m.top().delegateInput().Value() == "review")
	noQueuedRequest(t, d)
}

func TestSettingDelegateInlineEdit(t *testing.T) {
	v := proto.DelegateProfile{Name: "audit", Description: "检查\nTests", Backend: "remote", Model: "large"}
	m, d := delegateFixture(t, v)
	p := m.top()
	enter := key(tea.KeyEnter)
	m.View()
	frame := m.lay.popup
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	for _, field := range []string{"Name", "Description"} {
		rows, _ := m.renderSettings(p, 100, 20)
		label, y := delegateCell(t, rows, field)
		m.View()
		editing := m.lay.popup
		require.That(t, m.top() == p && p.delegateInput() != nil && editing.editable)
		if field == "Name" {
			drain(t, m, m.update(tea.PasteMsg{Content: "one\ntwo"}))
			require.That(t, p.delegateInput().Value() == v.Name, "multiline paste changed the single-line name")
		}
		require.That(t, editing.x == frame.x && editing.y == frame.y && editing.w == frame.w && editing.h == frame.h)
		for _, width := range []int{100, 50, 60, 32, 100} {
			rows, g := m.renderPopup(p, width, 20)
			body := ansi.Strip(strings.Join(rows, "\n"))
			require.That(t, strings.Contains(body, "box") && strings.Contains(body, "Subagents") && strings.Contains(body, field), body)
			if width == 100 {
				require.That(t, g.editX == label+14 && g.editY == y && strings.Contains(body, "remote · large"), body, g)
			}
			if field == "Description" {
				require.That(t, g.editRows == 3 && strings.Contains(body, "Ctrl+S"), body)
			} else {
				require.That(t, g.editRows == 1, body)
			}
			c := g.cursor(p, 20)
			require.That(t, c != nil && c.X >= g.editX && c.X < g.editX+g.editW && c.Y >= g.editY && c.Y < g.editY+g.editRows, c, g)
			// Padding and empty rows must not dismiss an in-progress field.
			drain(t, m, m.popupClick(p, g, 2, 1))
			drain(t, m, m.popupClick(p, g, 2, 3))
			require.That(t, m.top() == p && p.settings.group == "delegates" && p.options[p.selected].label == field)
			typeText(t, m, "rrrr")
		}
		require.That(t, strings.HasSuffix(p.delegateInput().Value(), strings.Repeat("r", 20)))
		for _, height := range []int{9, 12, 16} {
			_, g := m.renderPopup(p, 50, height)
			require.That(t, g.cursor(p, height) != nil && g.editY+g.editRows <= g.h-3, g)
		}
		replaceDelegateText(t, m, "")
		if field == "Name" {
			press(t, m, enter)
			mustShowUsage(t, m, "Subagents", "Use 1–128")
		} else {
			press(t, m, key('s', tea.ModCtrl))
			mustShowUsage(t, m, "Subagents", "Description required")
		}
		press(t, m, key(tea.KeyEsc))
		require.That(t, m.top().kind == kindConfirm && m.top().selected == 1)
		press(t, m, enter)
		require.That(t, m.top() == p && p.delegateInput().Value() == "")
		press(t, m, key(tea.KeyDown))
	}
	noQueuedRequest(t, d)
}

func TestSettingDelegateActions(t *testing.T) {
	v := proto.DelegateProfile{Name: "audit", Description: "Inspect", Backend: "local", Model: "small"}
	m, d := delegateFixture(t, v)
	p := m.top()
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	rows, g := m.renderSettings(p, 100, 20)
	save, y := delegateCell(t, rows, "Save")
	del, dy := delegateCell(t, rows, "Delete")
	require.That(t, y == dy && del > save+5, rows)
	drain(t, m, m.popupClick(p, g, (save+4+del)/2, y))
	require.That(t, m.top() == p && p.selected == 0)
	noQueuedRequest(t, d)
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	drain(t, m, m.popupClick(p, g, del, dy))
	require.That(t, m.top() == p && p.selected == 0)
	_, g = m.renderSettings(p, 100, 20)
	d.on(proto.MethodDelegatesUpdate, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{v}}, nil))
	drain(t, m, m.popupClick(p, g, save, y))
	expect(t, d, proto.MethodDelegatesUpdate, nil)
	noQueuedRequest(t, d)
}

func TestSettingDelegateCreate(t *testing.T) {
	m, d := delegateFixture(t)
	mustShowUsage(t, m, "No profiles", "Add profile")
	enter := key(tea.KeyEnter)
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodModelsPreview, `{"cwd":"/project"}`)
	p := m.top()
	require.That(t, p.delegateInput() != nil)
	for _, bad := range []string{"", " a", "a ", "_a", "a/b", "é", strings.Repeat("a", 129)} {
		replaceDelegateText(t, m, bad)
		press(t, m, enter)
		require.That(t, m.top() == p && p.selected == 0 && p.delegateInput().Value() == bad, bad)
		mustShowUsage(t, m, "Use 1–128")
	}
	replaceDelegateText(t, m, "R.1_a-b")
	press(t, m, enter)
	require.That(t, p.selected == 1 && p.delegateInput() != nil)
	confirm := key('s', tea.ModCtrl)
	press(t, m, confirm)
	require.That(t, p.selected == 1, "accepted an empty description")
	replaceDelegateText(t, m, "  \n ")
	press(t, m, confirm)
	require.That(t, p.selected == 1, "accepted a blank description")
	replaceDelegateText(t, m, "Review changes")
	press(t, m, enter)
	drain(t, m, m.update(tea.PasteMsg{Content: "Check tests\nReport issues"}))
	press(t, m, confirm, enter)
	mustShowUsage(t, m, "remote", "cloud/large", "local", "small")
	mustNotContain(t, m, "offline")
	typeText(t, m, "cloud")
	press(t, m, enter)
	mustShowUsage(t, m, "Model remote · cloud/large")
	press(t, m, key(tea.KeyDown), enter)
	mustShowUsage(t, m, "Default", "high")
	press(t, m, key(tea.KeyDown), enter)
	mustShowUsage(t, m, "Thinking high")
	press(t, m, key(tea.KeyDown))
	mustShowUsage(t, m, "Save", "high")
	noQueuedRequest(t, d)
	profile := proto.DelegateProfile{Name: "R.1_a-b", Backend: "remote", Model: "cloud/large", Description: "Review changes\nCheck tests\nReport issues", Thinking: "high"}
	d.on(proto.MethodDelegatesUpdate, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{profile}}, nil))
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"after":{"name":"R.1_a-b","backend":"remote","model":"cloud/large","thinking":"high","description":"Review changes\nCheck tests\nReport issues"},"cwd":"/project"}`)
	mustShowUsage(t, m, "R.1_a-b", "Review changes")
	noQueuedRequest(t, d)
}

func TestSettingDelegateRenameDelete(t *testing.T) {
	v := proto.DelegateProfile{Name: "old", Backend: "remote", Model: "large", Description: "Review", Thinking: "high"}
	m, d := delegateFixture(t, v)
	enter := key(tea.KeyEnter)
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodModelsPreview, `{"cwd":"/project"}`)
	mustShowUsage(t, m, "large", "remote", "high")
	replaceDelegateText(t, m, "new")
	press(t, m, enter)
	p := m.top()
	p.selectValue("model")
	press(t, m, enter, enter)
	p.selectValue("thinking")
	press(t, m, enter)
	require.That(t, m.top() != p && m.top().selected == 1, "bare model did not match the route")
	press(t, m, key(tea.KeyUp), enter)
	p.selectValue("save")
	v.Name, v.Thinking = "new", ""
	d.on(proto.MethodDelegatesUpdate, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{v}}, nil))
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"before":{"name":"old","backend":"remote","model":"large","thinking":"high","description":"Review"},"after":{"name":"new","backend":"remote","model":"large","description":"Review"},"cwd":"/project"}`)
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	p.selectValue("delete")
	press(t, m, enter)
	require.That(t, m.top().kind == kindConfirm && m.top().selected == 1)
	press(t, m, enter)
	noQueuedRequest(t, d)
	d.on(proto.MethodDelegatesUpdate, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{}}, nil))
	press(t, m, enter, key(tea.KeyUp), enter)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"before":{"name":"new","backend":"remote","model":"large","description":"Review"}}`)
	mustShowUsage(t, m, "No profiles")
}

func TestSettingDelegateDeleteDuringPreview(t *testing.T) {
	v := proto.DelegateProfile{Name: "old", Backend: "local", Model: "gone", Description: "Old model"}
	m, d := delegateFixture(t, v)
	d.on(proto.MethodDelegatesUpdate, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{}}, nil))
	preview := m.update(key(tea.KeyEnter))
	m.top().selectValue("delete")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top().kind == kindConfirm, "model preview blocked delete")
	write := m.update(key('y'))
	press(t, m, key(tea.KeyTab))
	require.That(t, m.top().settings.group == "delegates", "Tab hid a pending deletion")
	drain(t, m, write)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"before":{"name":"old","backend":"local","model":"gone","description":"Old model"}}`)
	drain(t, m, preview)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustShowUsage(t, m, "No profiles")
	noQueuedRequest(t, d)
}

func TestSettingDelegateNarrowPicker(t *testing.T) {
	m, d := delegateFixture(t)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "worker", Provider: "cloud", Model: "code-review-2026-small", Available: true},
		{BackendID: "worker", Provider: "cloud", Model: "code-review-2026-large", Available: true},
	}}, nil))
	press(t, m, key(tea.KeyEnter))
	m.top().selectValue("model")
	press(t, m, key(tea.KeyEnter))
	for _, suffix := range []string{"small", "large"} {
		rows, _ := m.renderPopup(m.top(), 40, 18)
		require.That(t, strings.Contains(strings.Join(rows, "\n"), suffix), suffix, rows)
		press(t, m, key(tea.KeyDown))
	}
}

func TestSettingDelegateSlashCollision(t *testing.T) {
	v := proto.DelegateProfile{Name: "check", Backend: "local", Model: "b/c", Thinking: "high", Description: "Review"}
	m, d := delegateFixture(t, v)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{RouteID: "first", BackendID: "local", Provider: "a", Model: "b/c", Thinking: []string{"high"}, Available: true},
		{RouteID: "second", BackendID: "local", Provider: "a/b", Model: "c", Thinking: []string{"low"}, Available: true},
		{RouteID: "literal", BackendID: "local", Model: "a · b/c", Available: true},
	}}, nil))
	p := m.top()
	enter, down := key(tea.KeyEnter), key(tea.KeyDown)
	press(t, m, enter, down, down, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustShowUsage(t, m, "1. local · b/c (a)", "2. local · c (a/b)", "3. local · a · b/c")
	press(t, m, enter)
	require.That(t, p.stash.(*daemonSettingsPage).delegate.after == v, "confirming the current route changed the model or thinking")
	p.selectValue("save")
	d.on(proto.MethodDelegatesUpdate, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{v}}, nil))
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"before":{"name":"check","backend":"local","model":"b/c","thinking":"high","description":"Review"},"after":{"name":"check","backend":"local","model":"b/c","thinking":"high","description":"Review"},"cwd":"/project"}`)

	press(t, m, enter, down, down, enter, down, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustShowUsage(t, m, "Model local · c", "Thinking Default")
	press(t, m, down, enter)
	mustShowUsage(t, m, "low")
	mustNotContain(t, m, "high")
	v.Model, v.Thinking = "c", "low"
	d.on(proto.MethodDelegatesUpdate, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{v}}, nil))
	press(t, m, down, enter, down)
	mustShowUsage(t, m, "Thinking low")
	require.That(t, m.top() == p && p.options[p.selected].value == "save", screen(m))
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"before":{"name":"check","backend":"local","model":"b/c","thinking":"high","description":"Review"},"after":{"name":"check","backend":"local","model":"c","thinking":"low","description":"Review"},"cwd":"/project"}`)
	noQueuedRequest(t, d)
}

func TestSettingDelegateNoUniqueSpelling(t *testing.T) {
	v := proto.DelegateProfile{Name: "check", Backend: "local", Model: "b/c", Description: "Review"}
	m, d := delegateFixture(t, v)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "local", Provider: "a", Model: "b/c", Available: true},
		{BackendID: "local", Provider: "a/b", Model: "c", Available: true},
		{BackendID: "local", Provider: "other", Model: "b/c", Available: false},
	}}, nil))
	p := m.top()
	enter := key(tea.KeyEnter)
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	p.selectValue("save")
	press(t, m, enter)
	noQueuedRequest(t, d)
	require.That(t, p.options[p.selected].value == "model")
	press(t, m, enter, enter)
	mustShowUsage(t, m, "Ambiguous", "another model")
	picker := m.top()
	require.That(t, picker != p && len(picker.options) == 2)
	_, g := m.renderPopup(picker, 40, 18)
	drain(t, m, m.popupClick(picker, g, 3, g.optionY))
	require.That(t, m.top() == picker)
	drain(t, m, m.popupClick(picker, g, 3, g.optionY+1))
	require.That(t, m.top() == p)
	mustShowUsage(t, m, "Model local · c")
	noQueuedRequest(t, d)
}

func TestSettingDelegateQualifiedCollision(t *testing.T) {
	m, d := delegateFixture(t)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "local", Provider: "q", Model: "other", Available: true},
		{BackendID: "local", Provider: "p", Model: "q/other", Available: true},
	}}, nil))
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodModelsPreview, nil)
	p := m.top()
	p.selectValue("model")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEnter))
	e := p.stash.(*daemonSettingsPage).delegate
	r, ok := e.route()
	require.That(t, ok && r.Provider == "q" && e.after.Model == "other", e.after)
}

func TestSettingDelegateAmbiguousModel(t *testing.T) {
	v := proto.DelegateProfile{Name: "check", Backend: "remote", Model: "large", Description: "Review"}
	m, d := delegateFixture(t, v)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "remote", Provider: "one", Model: "large", Available: true},
		{BackendID: "remote", Provider: "two", Model: "large", Available: true},
		{BackendID: "local", Model: "small", Available: true},
	}}, nil))
	enter := key(tea.KeyEnter)
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	p := m.top()
	p.selectValue("save")
	press(t, m, enter)
	noQueuedRequest(t, d)
	mustShowUsage(t, m, "▎ Model")
	press(t, m, enter, key(tea.KeyUp), enter)
	mustShowUsage(t, m, "local · small")
	p.selectValue("save")
	after := v
	after.Backend, after.Model = "local", "small"
	result := proto.DelegateList{Profiles: []proto.DelegateProfile{after}}
	d.on(proto.MethodDelegatesUpdate, fixedReply(result, nil))
	d.on(proto.MethodDelegatesList, fixedReply(result, nil))
	write := m.update(enter)
	// Neither catalog clicks nor dismissal may tear down an in-flight save.
	rows, g := m.renderSettings(p, 100, 20)
	x, y := delegateCell(t, rows, "+ Add profile")
	drain(t, m, m.popupClick(p, g, x, y))
	press(t, m, key(tea.KeyTab), key(tea.KeyEsc))
	require.That(t, m.top() == p && settingDetail(p) && p.settings.group == "delegates")
	p.selectValue("name")
	typeText(t, m, "ignored")
	drain(t, m, m.update(tea.PasteMsg{Content: "-ignored"}))
	require.That(t, p.stash.(*daemonSettingsPage).delegate.after == after)
	for range 2 {
		drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	}
	drain(t, m, write)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"before":{"name":"check","backend":"remote","model":"large","description":"Review"},"after":{"name":"check","backend":"local","model":"small","description":"Review"},"cwd":"/project"}`)
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	mustShowUsage(t, m, "Name check", "Model local · small")
	noQueuedRequest(t, d)
}

func TestSettingDelegateParentClicks(t *testing.T) {
	a := proto.DelegateProfile{Name: "alpha", Description: "First", Backend: "local", Model: "small"}
	b := proto.DelegateProfile{Name: "beta", Description: "Second", Backend: "remote", Model: "large"}
	m, d := delegateFixture(t, a, b)
	p := m.top()
	page := p.stash.(*daemonSettingsPage)
	click := func(label string, width int) {
		t.Helper()
		m.update(tea.WindowSizeMsg{Width: width, Height: 28})
		x, y := delegateCell(t, strings.Split(screen(m), "\n"), label)
		clickAt(t, m, x, y)
	}
	enter := key(tea.KeyEnter)
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	click("beta", 100)
	expect(t, d, proto.MethodModelsPreview, nil)
	require.That(t, page.delegate != nil && page.delegate.after == b && page.list.selected == 1)
	click("› beta", 100)
	require.That(t, page.delegate == nil && p.selected == 1)
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	replaceDelegateText(t, m, "draft")
	press(t, m, key(tea.KeyLeft), key(tea.KeyRight))
	// Neither a gap nor an outside click may silently throw the draft away.
	m.View()
	g := m.lay.popup
	drain(t, m, m.popupClick(p, g, g.x+4, g.y+g.optionY))
	require.That(t, m.top() == p)
	drain(t, m, m.popupClick(p, g, g.x-1, g.y))
	require.That(t, m.top().kind == kindConfirm && m.top().selected == 1)
	press(t, m, enter)
	draft := b
	draft.Name = "draft"
	require.That(t, m.top() == p && page.delegate.after == draft)
	for _, label := range []string{"alpha", "Subagents", "Connection"} {
		click(label, 100)
		require.That(t, m.top().kind == kindConfirm && m.top().selected == 1, label)
		press(t, m, enter)
		require.That(t, m.top() == p && p.delegateInput().Value() == "draft" && page.delegate.after == draft)
		noQueuedRequest(t, d)
	}
	click("alpha", 100)
	mustContain(t, m, "Discard profile changes?")
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	press(t, m, key('y'))
	require.That(t, m.top() == p && p.delegateInput().Value() == "draft" && page.delegate.after == draft)
	noQueuedRequest(t, d)
	click("+ Add profile", 100)
	mustContain(t, m, "Discard profile changes?")
	press(t, m, key('y'))
	expect(t, d, proto.MethodModelsPreview, nil)
	require.That(t, m.top() == p && page.delegate != nil && page.delegate.before == nil)
	click("Subagents", 48)
	require.That(t, m.top() == p && page.delegate == nil && p.options[p.selected].value == "add")
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	click("Connection", 100)
	require.That(t, m.top() == p && p.settings.group == "connection")
	press(t, m, key(tea.KeyEsc))
	require.That(t, m.top() == nil)
	noQueuedRequest(t, d)
}

func TestSettingDelegateSwitchGroup(t *testing.T) {
	m, d := delegateFixture(t)
	p := m.top()
	enter := key(tea.KeyEnter)
	press(t, m, enter, key(tea.KeyDown))
	expect(t, d, proto.MethodModelsPreview, nil)
	typeText(t, m, "keep this draft")
	press(t, m, key(tea.KeyTab))
	require.That(t, m.top().kind == kindConfirm && m.top().selected == 1, "Tab discarded the draft")
	press(t, m, enter)
	require.That(t, m.top() == p && p.settings.group == "delegates")
	mustShowUsage(t, m, "keep this draft")

	rows, g := m.renderSettings(p, 100, 20)
	x, y := delegateCell(t, rows, "Connection")
	drain(t, m, m.popupClick(p, g, x, y))
	require.That(t, m.top().kind == kindConfirm)
	press(t, m, key('y'))
	require.That(t, m.top() == p && p.settings.group == "connection")
	noQueuedRequest(t, d)
}

func TestSettingDelegateConcurrentEdit(t *testing.T) {
	v := proto.DelegateProfile{Name: "review", Backend: "local", Model: "small", Description: "old"}
	m, d := delegateFixture(t, v)
	enter := key(tea.KeyEnter)
	press(t, m, enter, key(tea.KeyDown))
	expect(t, d, proto.MethodModelsPreview, nil)
	replaceDelegateText(t, m, "mine")
	v.Description = "theirs"
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{v}}, nil))
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	press(t, m, key('s', tea.ModCtrl))
	m.top().selectValue("save")
	press(t, m, enter)
	mustShowUsage(t, m, "mine", "changed")
	press(t, m, key(tea.KeyLeft))
	require.That(t, m.top().kind == kindConfirm && m.top().selected == 1)
	press(t, m, key('y'))
	mustShowUsage(t, m, "theirs")
	noQueuedRequest(t, d)
}

func TestSettingDelegatePreviewAndWriteFailures(t *testing.T) {
	m, d := delegateFixture(t, proto.DelegateProfile{Name: "check", Description: "Read\nonly\a", Backend: "local", Model: "small"})
	m.cur.cwd = ""
	p := m.top()
	enter := key(tea.KeyEnter)
	failure := fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Message: "secret"})
	d.on(proto.MethodModelsPreview, failure)
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodModelsPreview, `{"cwd":"/fallback"}`)
	mustShowUsage(t, m, "Model list failed")
	mustNotContain(t, m, "secret")
	p.selectValue("save")
	press(t, m, enter)
	noQueuedRequest(t, d)
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{}, nil))
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustShowUsage(t, m, "mogud doctor")
	rows, _ := m.renderSettings(p, 60, 20)
	delegateCell(t, rows, "retry")
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: []proto.ModelRoute{
		{BackendID: "local", Model: "small", Available: true},
	}}, nil))
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	p.selectValue("save")
	d.on(proto.MethodDelegatesUpdate, failure)
	press(t, m, enter)
	expectUsageRequest(t, d, proto.MethodDelegatesUpdate, `{"before":{"name":"check","backend":"local","model":"small","description":"Read\nonly\u0007"},"after":{"name":"check","backend":"local","model":"small","description":"Read\nonly\u0007"},"cwd":"/fallback"}`)
	mustShowUsage(t, m, "Change unconfirmed")
	mustNotContain(t, m, "secret")
	press(t, m, enter, key('r'))
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	mustNotContain(t, m, "Change unconfirmed")
	noQueuedRequest(t, d)
}

func TestSettingDelegateVisitOwnership(t *testing.T) {
	m, d := delegateFixture(t, proto.DelegateProfile{Name: "check", Description: "Checks", Backend: "local", Model: "small"})
	enter := key(tea.KeyEnter)
	preview := m.update(enter)
	press(t, m, key(tea.KeyTab))
	list := m.update(key(tea.KeyTab, tea.ModShift))
	drain(t, m, preview)
	expect(t, d, proto.MethodModelsPreview, nil)
	mustShowUsage(t, m, "Loading")
	drain(t, m, list)
	expect(t, d, proto.MethodDelegatesList, nil)
	mustShowUsage(t, m, "Checks")
	press(t, m, enter)
	expect(t, d, proto.MethodModelsPreview, nil)
	m.top().selectValue("delete")
	press(t, m, enter)
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	expect(t, d, proto.MethodDelegatesList, nil)
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	mustShowUsage(t, m, "Delete")
	press(t, m, enter)
	m.setInfo(proto.DaemonInfo{Hostname: "different"})
	press(t, m, key('y'))
	noQueuedRequest(t, d)
	m.dropConnection()
	require.That(t, m.top() == nil)
	drain(t, m, event(m, proto.EventDelegatesChanged, struct{}{}))
	noQueuedRequest(t, d)
}
