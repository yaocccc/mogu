package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

// chooseLanguageRow selects the language row of /setting and toggles it.
func chooseLanguageRow(t *testing.T, m *Model, p *popup) {
	t.Helper()
	p.selected = 0
	press(t, m, key(tea.KeyDown), key(tea.KeyDown))
	o, _ := p.chosen()
	require.Thatf(t, o.value == "language", "row %+v", o)
	press(t, m, key(tea.KeyEnter))
}

func TestLanguageSettingSwitchesInPlaceAndPersists(t *testing.T) {
	m, _ := wideFixture(t)
	background := m.addTab("/elsewhere") // a tab not on screen
	p := openSetting(t, m)
	p.selectValue("language")
	mustContain(t, m, "外观", "语言", "简体中文")
	for _, tb := range m.tabs {
		tb.dirty = false
	}

	chooseLanguageRow(t, m, p)
	require.That(t, m.language == i18n.English && m.opts.Theme.Language == i18n.English && m.tr("en", "zh") == "en", "language not applied", m.language, m.opts.Theme.Language)
	require.That(t, background.dirty && m.cur.dirty, "tabs not invalidated; a reopened tab would keep the old language")
	require.That(t, m.findPopup("setting") == p && len(m.modals) == 1 && m.top() == p, "settings did not stay open and focused")
	if o, _ := p.chosen(); o.value != "language" || o.detail != "English" {
		t.Fatalf("row %+v", o)
	}
	mustContain(t, m, "Appearance", "Theme", "Sidebar position", "Language", "English")
	press(t, m, key(tea.KeyUp))
	mustContain(t, m, "Dashboard", "Dock the sidebar")
	press(t, m, key(tea.KeyDown))
	got := config.LoadLanguage()
	require.That(t, got == i18n.English, "not saved", got)
	require.Thatf(t, m.toast.level == levelInfo && strings.Contains(m.toast.text, "Language saved: English"), "toast %+v", m.toast)

	// Toggling again returns to Chinese on the same row.
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.language == i18n.Chinese && config.LoadLanguage() == i18n.Chinese, "not switched back")
	if o, _ := p.chosen(); o.value != "language" || o.detail != "简体中文" || p.title != "设置 / 外观" {
		t.Fatalf("row %+v title %q", o, p.title)
	}
}

// Previewing, saving or restoring a theme keeps the UI language.
func TestThemeChangesKeepLanguage(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	chooseLanguageRow(t, m, p)
	original := m.opts.ThemeName

	press(t, m, key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyEnter), key(tea.KeyDown))
	require.That(t, m.top() == p && p.title == "Settings / Theme" && strings.Contains(p.help, "apply") && strings.Contains(p.help, "back") && m.opts.ThemeName != original && m.opts.Theme.Language == i18n.English, "preview lost the language", p.help, m.opts.ThemeName, m.opts.Theme.Language)
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.opts.ThemeName == original && m.opts.Theme.Language == i18n.English && m.findPopup("setting") != nil, "restore lost the language")
	o, _ := m.findPopup("setting").chosen()
	require.Thatf(t, o.value == "theme", "returned to row %+v", o)
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, m.opts.ThemeName != original && m.opts.Theme.Language == i18n.English && m.language == i18n.English, "saving a theme lost the language")
	require.That(t, config.LoadLanguage() == i18n.English && strings.HasPrefix(m.toast.text, "Theme saved: "), "theme save dropped the language preference", m.toast.text)
	if th, err := config.LoadTheme(m.opts.ThemeName); err != nil || th.Language == i18n.English {
		t.Fatal("a theme from disk should not carry a language", err)
	}

	// setTheme is the helper for theme changes: it never takes a language
	// from the loaded theme.
	th, _ := config.LoadTheme(original)
	th.Language = i18n.Chinese
	m.setTheme(th, original)
	require.That(t, m.opts.Theme.Language == i18n.English && m.opts.ThemeName == original, "setTheme changed the language")
}

// Two clients in one process keep their own language.
func TestLanguageIsPerModel(t *testing.T) {
	a, _ := wideFixture(t)
	b, _ := wideFixture(t)
	chooseLanguageRow(t, a, openSetting(t, a))
	require.That(t, a.tr("en", "zh") == "en" && b.tr("en", "zh") == "zh" && b.opts.Theme.Language == i18n.Chinese, "language leaked between models")
	mustContain(t, a, "Appearance", "Language")
}

// A failed save keeps the switch and says so in the new language.
func TestLanguageSaveFailureIsReported(t *testing.T) {
	m, _ := wideFixture(t)
	p := openSetting(t, m)
	file := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	t.Setenv(proto.EnvStateDir, file)
	chooseLanguageRow(t, m, p)
	require.Thatf(t, m.language == i18n.English && m.toast.level == levelError && strings.Contains(m.toast.text, "Language switched, but saving failed"), "language %s toast %+v", m.language, m.toast)
	require.That(t, m.findPopup("setting") == p, "settings closed after a failed save")
}

// An unset language in Options means English, never the zero value.
func TestNewDefaultsToEnglish(t *testing.T) {
	m, _ := modelFixture(t)
	require.That(t, m.language == i18n.Chinese, "fixture language", m.language)
	m2 := New(m.ctx, nil, m.info, nil, Options{Theme: config.Theme{Language: "fr"}})
	require.That(t, m2.language == i18n.English && m2.opts.Theme.Language == i18n.English, "invalid language not normalized", m2.language)
}
