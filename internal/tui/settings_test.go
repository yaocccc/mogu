package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func openSetting(t *testing.T, m *Model) *popup {
	t.Helper()
	typeText(t, m, "/setting")
	press(t, m, key(tea.KeyEnter))
	p := m.findPopup("setting")
	require.That(t, p != nil, "no settings popup")
	return p
}

// openTerminalSetting opens the grouped terminal page from the settings list.
func openTerminalSetting(t *testing.T, m *Model) *popup {
	t.Helper()
	p := m.findPopup("setting")
	if p == nil {
		p = openSetting(t, m)
	}
	p.selectValue("terminal")
	press(t, m, key(tea.KeyEnter))
	_, page := p.stash.(*terminalPage)
	require.That(t, page && m.top() == p && len(m.modals) == 1, "terminal page not opened inside settings")
	return p
}

func TestSettingPanelAdaptsAndHitsOnlyLabels(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m.setLanguage(lang)
		m.refreshSettings(p, "links")
		for _, size := range [][2]int{{120, 32}, {92, 20}, {80, 16}, {70, 24}, {60, 12}, {50, 11}, {32, 9}, {10, 3}} {
			w, h := size[0], size[1]
			p.selectValue("terminal") // scroll to the end on short screens
			m.renderPopup(p, w, h)
			p.selectValue("links")
			box, g := m.renderPopup(p, w, h)
			if g.h != len(box) || g.w > w || g.h > h || p.selected < g.first || p.selected >= g.first+g.rows {
				t.Fatalf("%dx%d: selected row outside visible panel: %+v", w, h, g)
			}
			for _, row := range box {
				require.Thatf(t, ansi.StringWidth(row) == g.w, "%dx%d: wrong cell width: %q", w, h, row)
			}
			if w < 60 {
				require.That(t, g.optionRight == 0, "expected a compact list")
				continue
			}
			require.That(t, g.optionRight > 0 && g.optionStride <= 1, "expected a split panel")
			for i, o := range p.options[g.first : g.first+g.rows] {
				left := ansi.Cut(ansi.Strip(box[g.optionY+i]), 3, g.optionRight)
				if strings.TrimSpace(strings.TrimPrefix(left, "▸ ")) != o.label {
					t.Fatalf("%dx%d: expected only %q in navigation, got %q", w, h, o.label, left)
				}
			}
			o := p.options[p.selected]
			first := ansi.Cut(ansi.Strip(box[g.optionY]), g.optionRight, g.w)
			require.That(t, strings.Contains(first, o.detail), "missing current value", first)
			detail := ansi.Strip(strings.Join(box, "\n"))
			require.That(t, strings.Contains(detail, o.hint) && !strings.Contains(detail, p.options[0].hint), detail)
		}
	}

	p.selectValue("sidebar")
	box, g := m.renderPopup(p, 80, 16)
	require.That(t, strings.Contains(ansi.Strip(box[g.optionY]), "Left"), "sidebar value missing")
	drain(t, m, m.popupClick(p, g, g.optionRight+2, g.optionY+1))
	require.That(t, !m.opts.SidebarRight && p.selected == 1, "click in read-only detail pane changed a preference")
	drain(t, m, m.popupClick(p, g, 5, g.optionY+1))
	box, _ = m.renderPopup(p, 80, 16)
	require.That(t, m.opts.SidebarRight && strings.Contains(ansi.Strip(box[g.optionY]), "Right"), "clicking the label did not update the details")
}

func TestSettingDetailsFollowPreferences(t *testing.T) {
	m, _ := wideFixture(t)
	m.opts.Dashboard = config.DashboardLayout{{ID: "today", Hidden: true}}
	m.opts.TerminalWidth, m.opts.TerminalHeight = 90, 65
	p := openSetting(t, m)
	details := func(value string) string {
		p.selectValue(value)
		box, g := m.renderPopup(p, 70, 16)
		var lines []string
		for _, row := range box[g.optionY : g.h-3] { // the pane may run below the list
			lines = append(lines, ansi.Cut(ansi.Strip(row), g.optionRight, g.w))
		}
		return strings.Join(lines, "\n")
	}
	require.That(t, strings.Contains(details("theme"), "✓ 就绪"), "missing theme sample")
	widgets := details("dashboard")
	require.That(t, strings.Contains(widgets, m.dashboardWidgetName("activity")) && !strings.Contains(widgets, m.dashboardWidgetName("today")), widgets)
	info := details("terminal")
	require.That(t, strings.Contains(info, "悬浮") && strings.Contains(info, "90% × 65%") && strings.Contains(info, "ctrl+t"), info)
}

// The terminal's three preferences share one page: every value is shown
// at once, changes save immediately and Esc returns to the list row.
func TestSettingTerminalPage(t *testing.T) {
	m, d := wideFixture(t)
	p := openSetting(t, m)
	labels := make([]string, len(p.options))
	for i, o := range p.options {
		labels[i] = o.value
	}
	require.That(t, len(p.options) == 8 && strings.Count(strings.Join(labels, " "), "terminal") == 1, labels)
	p = openTerminalSetting(t, m)
	for _, size := range [][2]int{{92, 20}, {60, 12}, {50, 11}} {
		box, g := m.renderPopup(p, size[0], size[1])
		text := ansi.Strip(strings.Join(box, "\n"))
		require.That(t, g.rows == 3 && g.optionLeft >= 3 && g.optionRight <= g.w-3, size, g)
		for _, s := range []string{"设置", "终端", "类型", "悬浮", "宽度", "高度", "85%", "替换消息区和输入框", "返回"} {
			require.That(t, strings.Contains(text, s), size, s, text)
		}
		for _, row := range box {
			require.Thatf(t, ansi.StringWidth(row) == g.w, "%v: wrong cell width: %q", size, row)
		}
	}

	compact, _ := m.renderPopup(p, 44, 9)
	require.That(t, strings.Contains(ansi.Strip(strings.Join(compact, "\n")), "返回"), "compact help must show the way back")

	// Enter flips the mode in place and saves it.
	press(t, m, key(tea.KeyEnter))
	mode, err := config.ReadPreferences().TerminalMode()
	require.That(t, err == nil && mode == config.TerminalPane && m.top() == p, mode, err)
	if o, _ := p.chosen(); o.value != "terminalMode" || o.detail != "替换消息区" {
		t.Fatalf("row %+v", o)
	}
	// Sizes show their range and bounds; a click selects and steps a row.
	p.selectValue("terminalHeight")
	box, g := m.renderPopup(p, 92, 20)
	text := ansi.Strip(strings.Join(box, "\n"))
	require.That(t, strings.Contains(text, "40–100%") && strings.Contains(text, "[ ] -/+5%"), text)
	drain(t, m, m.popupClick(p, g, g.optionLeft+1, g.optionY+1))
	w, h, err := config.ReadPreferences().TerminalSize()
	require.That(t, err == nil && w == 90 && h == 85 && m.top() == p, w, h, err)

	press(t, m, key(tea.KeyEscape))
	m.setLanguage(i18n.English)
	m.refreshSettings(p, "terminal")
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	box, _ = m.renderPopup(p, 92, 20)
	text = ansi.Strip(strings.Join(box, "\n"))
	require.That(t, strings.Contains(text, "Settings") && strings.Contains(text, "Terminal") && strings.Contains(text, "Replace message area") && strings.Contains(text, "90%"), text)

	press(t, m, key(tea.KeyEscape))
	if o, _ := p.chosen(); m.top() != p || p.stash != nil || o.value != "terminal" || o.detail != "Replace message area" {
		t.Fatalf("esc did not return to the terminal row: %+v", o)
	}
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.top() == nil, "second esc did not close settings")
	noRequest(t, d)
}

// Plugins come last. Right opens only rows with their own page; left goes
// back one level like Esc and never closes the top-level menu.
func TestSettingArrowNavigation(t *testing.T) {
	m, d := wideFixture(t)
	p := openSetting(t, m)
	values := make([]string, len(p.options))
	for i, o := range p.options {
		values[i] = o.value
	}
	require.That(t, values[len(values)-2] == "terminal" && values[len(values)-1] == "plugins", values)

	// Leaves at the top level: neither right nor left changes anything.
	style, links := m.opts.Theme.MessageStyle, m.opts.LinkClick
	for _, v := range []string{"sidebar", "language", "messages", "links"} {
		p.selectValue(v)
		press(t, m, key(tea.KeyRight), key(tea.KeyLeft))
		o, _ := p.chosen()
		require.That(t, m.top() == p && p.stash == nil && o.value == v, v)
	}
	require.That(t, m.opts.Theme.MessageStyle == style && m.opts.LinkClick == links && m.language == i18n.Chinese && !m.opts.SidebarRight)

	// Theme: right opens, right on a theme does not apply it, left restores.
	original := m.opts.ThemeName
	p.selectValue("theme")
	press(t, m, key(tea.KeyRight))
	require.That(t, p.settingsNav != nil && p.stash != nil, "right did not open themes")
	press(t, m, key(tea.KeyDown), key(tea.KeyRight))
	require.That(t, p.settingsNav != nil && m.top() == p, "right applied a theme")
	press(t, m, key(tea.KeyLeft))
	if o, _ := p.chosen(); p.settingsNav != nil || o.value != "theme" || m.opts.ThemeName != original || m.themePreview != nil {
		t.Fatalf("left did not restore the theme menu: %+v %s", o, m.opts.ThemeName)
	}

	// Terminal: right enters, its rows are leaves, left returns.
	p.selectValue("terminal")
	press(t, m, key(tea.KeyRight))
	_, ok := p.stash.(*terminalPage)
	require.That(t, ok, "right did not open the terminal page")
	w, h, _ := config.ReadPreferences().TerminalSize()
	mode, _ := config.ReadPreferences().TerminalMode()
	for range p.options {
		press(t, m, key(tea.KeyRight), key(tea.KeyDown))
	}
	w2, h2, _ := config.ReadPreferences().TerminalSize()
	mode2, _ := config.ReadPreferences().TerminalMode()
	require.That(t, w == w2 && h == h2 && mode == mode2, "right changed a terminal setting")
	press(t, m, key(tea.KeyLeft))
	if o, _ := p.chosen(); p.stash != nil || o.value != "terminal" {
		t.Fatalf("left did not return to the terminal row: %+v", o)
	}

	// Dashboard: switches and actions are leaves; the welcome editor opens.
	layout := m.opts.Dashboard.Normalized()
	p.selectValue("dashboard")
	press(t, m, key(tea.KeyRight))
	d0, ok := p.stash.(*dashboardPage)
	require.That(t, ok, "right did not open the dashboard page")
	for _, v := range []string{layout[0].ID, dashboardRestoreID, dashboardApplyID} {
		p.selectValue(v)
		press(t, m, key(tea.KeyRight))
		require.That(t, m.top() == p && p.stash == d0, v)
	}
	require.That(t, d0.layout[0].Hidden == layout[0].Hidden && m.opts.Dashboard.Normalized()[0] == layout[0])
	p.selectValue(dashboardWelcomeID)
	press(t, m, key(tea.KeyRight))
	editor := m.top()
	require.That(t, editor != p && editor.kind == kindEditor, "right did not open the welcome editor")
	// Inside the editor, arrows move the cursor rather than leaving it.
	press(t, m, key(tea.KeyLeft), key(tea.KeyRight))
	require.That(t, m.top() == editor)
	press(t, m, key(tea.KeyEscape), key(tea.KeyLeft))
	if o, _ := p.chosen(); m.top() != p || p.stash != nil || o.value != "dashboard" {
		t.Fatalf("left did not return to the dashboard row: %+v", o)
	}

	// Left at the top level keeps the menu open.
	press(t, m, key(tea.KeyLeft))
	require.That(t, m.top() == p, "left closed the settings")
	noRequest(t, d)
}

// Editing never moves the outer frame, even when the two columns have
// independent scroll positions. Only the right-hand list accepts clicks.
func TestSettingSectionsStayInPlace(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m.setLanguage(lang)
		for _, size := range [][2]int{{100, 24}, {70, 16}, {60, 12}, {50, 11}, {44, 9}, {32, 12}} {
			for _, id := range []string{"terminal", "dashboard", "theme", "plugins"} {
				m.refreshSettings(p, id)
				before, root := m.renderPopup(p, size[0], size[1])
				press(t, m, key(tea.KeyEnter))
				check := func() popupGeom {
					t.Helper()
					rows, g := m.renderPopup(p, size[0], size[1])
					require.That(t, g.w == root.w && g.h == root.h && g.optionY == root.optionY, size, id, root, g)
					require.That(t, strings.Count(ansi.Strip(strings.Join(rows, "\n")), "╭") == 1, "nested settings frame", size, id)
					require.That(t, p.selected >= g.first && p.selected < g.first+g.rows, size, id, p.selected, g)
					for i, row := range rows {
						require.That(t, ansi.StringWidth(row) == root.w, size, id, row)
						if root.optionRight > 0 && i > 0 && i < root.h-2 {
							left := func(s string) string { return ansi.Cut(ansi.Strip(s), 1, root.optionRight+2) }
							require.That(t, left(row) == left(before[i]), size, id, row, before[i])
						}
					}
					return g
				}
				g := check()
				if root.optionRight > 0 {
					require.That(t, g.optionLeft == root.optionRight+3, id, root, g)
					selected := p.selected
					for _, x := range []int{4, g.optionLeft - 2} {
						drain(t, m, m.popupClick(p, g, x, g.optionY+1))
						require.That(t, m.top() == p && p.selected == selected, id, g, x)
					}
				}
				if id == "theme" {
					drain(t, m, m.popupClick(p, g, g.optionLeft+1, g.optionY+1))
					require.That(t, p.selected == g.first+1 && m.opts.ThemeName == p.options[p.selected].value, "theme click did not preview")
				}
				p.moveTo(m, len(p.options)-1)
				check()
				press(t, m, key(tea.KeyEscape))
				back := check()
				require.That(t, back.first == root.first && p.options[p.selected].value == id, size, id, root, back)
			}
		}
	}
}

func TestSettingPanelActionFollowsFocus(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	for _, tc := range []struct{ value, action, hint string }{
		{"theme", "打开", "浏览配色方案"}, {"sidebar", "切换", "切换侧栏停靠方向"},
		{"plugins", "打开", "启停影响所有客户端"},
	} {
		p.selectValue(tc.value)
		rows, g := m.renderPopup(p, 92, 20)
		text := ansi.Strip(strings.Join(rows, "\n"))
		if len(rows) > 20 || g.rows != len(p.options) || !strings.Contains(text, tc.hint) || !strings.Contains(ansi.Strip(rows[g.h-2]), tc.action) {
			t.Fatalf("detail or action missing for %s:\n%s", tc.value, text)
		}
	}
}

func TestSettingMenuSidebarAndBack(t *testing.T) {
	m, d := wideFixture(t)
	p := openSetting(t, m)
	mustContain(t, m, "设置", "主题", "侧栏位置", "Dashboard")
	press(t, m, key(tea.KeyDown))
	mustContain(t, m, "左侧", "切换侧栏停靠方向")

	// The sidebar row flips and saves in place, keeping the same row.
	press(t, m, key(tea.KeyEnter))
	if pos, err := config.SidebarPosition(); !m.opts.SidebarRight || pos != "right" || err != nil {
		t.Fatal("sidebar not saved right", pos, err)
	}
	require.That(t, m.findPopup("setting") == p && len(m.modals) == 1, "settings did not stay open once")
	if o, _ := p.chosen(); o.value != "sidebar" || o.detail != "右侧" {
		t.Fatalf("row %+v", o)
	}

	// Dashboard opens its panel; Esc returns to the settings list.
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	if m.findPopup("dashboard") != nil || m.top() != p || p.title != "设置 / Dashboard" || len(m.modals) != 1 {
		t.Fatal("dashboard page not opened inside settings")
	}
	press(t, m, key(tea.KeyEscape))
	if q := m.findPopup("setting"); q == nil || len(m.modals) != 1 {
		t.Fatal("esc did not return to settings")
	} else if o, _ := q.chosen(); o.value != "dashboard" {
		t.Fatalf("row %+v", o)
	}

	// Theme: moving previews the palette on the whole client; Esc restores it and returns.
	original, accent := m.opts.ThemeName, m.opts.Theme.Accent
	press(t, m, key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyEnter), key(tea.KeyDown))
	if m.top().tag != "setting" || m.top().title != "设置 / 主题" || m.opts.ThemeName == original || m.opts.Theme.Accent == accent {
		t.Fatal("theme preview not applied to the client")
	}
	require.That(t, config.ThemeName() != m.opts.ThemeName, "preview saved the theme")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.opts.ThemeName == original && m.findPopup("setting") != nil && len(m.modals) == 1, "theme esc did not restore and return")
	// Leaving the page any other way restores the theme too.
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	m.modals = nil
	m.update(nil)
	require.That(t, m.opts.ThemeName == original && m.themePreview == nil, "a dropped theme page left its preview")
	typeText(t, m, "/setting")
	press(t, m, key(tea.KeyEnter))
	press(t, m, key(tea.KeyEscape))
	require.That(t, len(m.modals) == 0, "settings not closed")
	noRequest(t, d)
}

// The message style row cycles style1 → style2 → style3, saves, and survives
// a theme switch.
func TestSettingMessageStyleCyclesAndSaves(t *testing.T) {
	m, d := wideFixture(t)
	m.opts.Theme.MessageStyle = config.MessageStyle1
	p := openSetting(t, m)
	p.selectValue("messages")
	for _, want := range []string{config.MessageStyle2, config.MessageStyle3, config.MessageStyle1, config.MessageStyle2} {
		for _, tab := range m.tabs {
			tab.dirty = false
		}
		press(t, m, key(tea.KeyEnter))
		if got, err := config.MessageStyle(); m.opts.Theme.MessageStyle != want || got != want || err != nil {
			t.Fatal(want, m.opts.Theme.MessageStyle, got, err)
		}
		for _, tab := range m.tabs {
			require.That(t, tab.dirty, "tab not invalidated")
		}
		if o, _ := p.chosen(); o.value != "messages" || o.detail != "style "+want[len("style"):] || m.findPopup("setting") != p || len(m.modals) != 1 {
			t.Fatalf("row %+v", o)
		}
	}
	th, _ := config.LoadTheme("pi")
	m.setTheme(th, "pi")
	require.That(t, m.opts.Theme.MessageStyle == config.MessageStyle2, "theme switch dropped the message style")
	noRequest(t, d)
}

func TestSettingsOnlyPreferenceCommand(t *testing.T) {
	m, _ := modelFixture(t)
	for _, name := range []string{"theme", "dashboard", "sidebar", "setting"} {
		want := name == "setting"
		if _, ok := findBuiltin(name); ok != want {
			t.Fatalf("builtin %s: %v", name, ok)
		}
		found := false
		for _, item := range m.slashItems(m.cur, name) {
			if item.label == "/"+name {
				found = true
			}
		}
		require.Thatf(t, found == want, "completion %s: %v", name, found)
	}
}
