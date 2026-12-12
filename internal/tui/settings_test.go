package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func openSetting(t *testing.T, m *Model) *popup {
	t.Helper()
	typeText(t, m, "/setting")
	press(t, m, key(tea.KeyEnter))
	p := m.findPopup("setting")
	require.That(t, p != nil, "no settings popup")
	return p
}

func TestSettingPanelAdaptsAndHitsBothLines(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	for _, size := range [][2]int{{120, 32}, {80, 16}, {50, 11}, {32, 9}, {10, 3}} {
		w, h := size[0], size[1]
		p.selectValue("links")
		box, g := m.renderPopup(p, w, h)
		if g.h != len(box) || g.w > w || g.h > h || p.selected < g.first || p.selected >= g.first+g.rows {
			t.Fatalf("%dx%d: selected row outside visible panel: %+v", w, h, g)
		}
		for _, row := range box {
			require.Thatf(t, ansi.StringWidth(row) == g.w, "%dx%d: wrong cell width: %q", w, h, row)
		}
		text := ansi.Strip(strings.Join(box, "\n"))
		if w == 120 && (g.optionRight == 0 || g.optionStride != 2 || !strings.Contains(text, "所选设置") || !strings.Contains(text, "选择单击时打开还是复制") || strings.Contains(text, "浏览配色方案")) {
			t.Fatal("wide settings did not show the selected item's detail pane")
		}
		if w == 80 && (g.optionRight != 0 || strings.Contains(text, "所选设置") || !strings.Contains(text, "当前值")) {
			t.Fatal("medium terminal did not keep values inline")
		}
	}
	box, g := m.renderPopup(p, 120, 32)
	require.That(t, strings.Contains(ansi.Strip(box[g.optionY+3]), "左侧"), "sidebar current value missing")
	before := m.opts.SidebarRight
	drain(t, m, m.popupClick(p, g, g.optionRight+2, g.optionY+3))
	require.That(t, m.opts.SidebarRight == before && p.selected == 5, "click in read-only detail pane changed a preference")
	drain(t, m, m.popupClick(p, g, 5, g.optionY+3))
	require.That(t, m.opts.SidebarRight != before && p.selected == 1, "clicking the value did not activate the sidebar setting")
}

func TestSettingPanelActionFollowsFocus(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	for _, tc := range []struct{ value, action, hint string }{
		{"theme", "打开", "浏览配色方案"}, {"sidebar", "切换", "切换侧栏停靠方向"},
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
	mustContain(t, m, "设置", "主题", "侧栏位置", "左侧", "Dashboard")

	// The sidebar row flips and saves in place, keeping the same row.
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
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
