package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func openSetting(t *testing.T, m *Model) *popup {
	t.Helper()
	typeText(t, m, "/setting")
	press(t, m, key(tea.KeyEnter))
	p := m.findPopup("setting")
	if p == nil {
		t.Fatal("no settings popup")
	}
	return p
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
	if m.findPopup("setting") != p || len(m.modals) != 1 {
		t.Fatal("settings did not stay open once")
	}
	if o, _ := p.chosen(); o.value != "sidebar" || o.detail != "右侧" {
		t.Fatalf("row %+v", o)
	}

	// Dashboard opens its panel; Esc returns to the settings list.
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	if m.findPopup("dashboard") == nil || m.findPopup("setting") != nil {
		t.Fatal("dashboard panel not opened")
	}
	press(t, m, key(tea.KeyEscape))
	if q := m.findPopup("setting"); q == nil || len(m.modals) != 1 {
		t.Fatal("esc did not return to settings")
	} else if o, _ := q.chosen(); o.value != "dashboard" {
		t.Fatalf("row %+v", o)
	}

	// Theme: Esc restores the theme and returns too.
	original := m.opts.ThemeName
	press(t, m, key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyEnter), key(tea.KeyDown))
	if m.findPopup("theme") == nil || m.opts.ThemeName == original {
		t.Fatal("theme preview not opened")
	}
	press(t, m, key(tea.KeyEscape))
	if m.opts.ThemeName != original || m.findPopup("setting") == nil || len(m.modals) != 1 {
		t.Fatal("theme esc did not restore and return")
	}
	press(t, m, key(tea.KeyEscape))
	if len(m.modals) != 0 {
		t.Fatal("settings not closed")
	}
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
			if !tab.dirty {
				t.Fatal("tab not invalidated")
			}
		}
		if o, _ := p.chosen(); o.value != "messages" || o.detail != "style "+want[len("style"):] || m.findPopup("setting") != p || len(m.modals) != 1 {
			t.Fatalf("row %+v", o)
		}
	}
	th, _ := config.LoadTheme("pi")
	m.setTheme(th, "pi")
	if m.opts.Theme.MessageStyle != config.MessageStyle2 {
		t.Fatal("theme switch dropped the message style")
	}
	noRequest(t, d)
}

// The standalone commands keep closing on Esc, not opening /setting.
func TestStandaloneSettingCommandsUnchanged(t *testing.T) {
	m, _ := modelFixture(t)
	for _, c := range []string{"/theme", "/dashboard"} {
		typeText(t, m, c)
		press(t, m, key(tea.KeyEnter), key(tea.KeyEscape))
		if len(m.modals) != 0 {
			t.Fatal(c, "esc left a popup")
		}
	}
}
