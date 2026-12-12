package config

import (
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientPreferencesAreLocal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	require.NoError(t, os.WriteFile(filepath.Join(agent, "goui.json"), []byte(`invalid`), 0600))
	theme, keys, err := Load()
	require.That(t, err == nil && theme.Accent != "" && keys.Match("app.exit", "ctrl+d"), theme, err)
	file := filepath.Join(dir, "tui.json")
	for _, name := range ThemeNames() {
		require.NoError(t, os.WriteFile(file, []byte(`{"theme":"`+name+`","keybindings":{"app.exit":[],"app.session.new":"ctrl+z"}}`), 0600))
		theme, keys, err = Load()
		want, e := LoadTheme(name)
		require.That(t, err == nil && e == nil && theme == want && !keys.Match("app.exit", "ctrl+d") && keys.Match("app.session.new", "ctrl+z"), name, err)
	}
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"not-a-theme"}`), 0600))
	if _, _, err := Load(); err == nil {
		t.Fatal("invalid theme accepted")
	}
}

func TestSaveThemePreservesOtherPreferences(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"Theme":"pi","keybindings":{"app.session.new":"ctrl+z"}}`), 0600))
	require.NoError(t, SaveTheme("solid-jade"))
	theme, keys, err := Load()
	want, _ := LoadTheme("solid-jade")
	if err != nil || theme != want || !keys.Match("app.session.new", "ctrl+z") || ThemeName() != "solid-jade" {
		t.Fatal(err, ThemeName())
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	require.That(t, SaveTheme("no-such-theme") != nil, "invalid theme saved")
}

func TestLinkClickDefaultsOpenAndSaves(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	if v, err := LinkClick(); v != LinkClickOpen || err != nil {
		t.Fatal(v, err) // no file
	}
	for body, want := range map[string]string{`{"theme":"pi"}`: "open", `{"linkClick":"copy"}`: "copy", `{"LinkClick":" Open "}`: "open"} {
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
		if v, err := LinkClick(); v != want || err != nil {
			t.Fatal(body, v, err)
		}
	}
	require.NoError(t, os.WriteFile(file, []byte(`{"linkClick":"run","theme":"pi"}`), 0600))
	if v, err := LinkClick(); v != LinkClickOpen || err == nil || !strings.Contains(err.Error(), `"open" or "copy"`) {
		t.Fatal(v, err)
	}
	if err := SaveLinkClick("run"); err == nil {
		t.Fatal("saved an unknown mode")
	}
	require.NoError(t, SaveLinkClick(LinkClickCopy))
	data, _ := os.ReadFile(file)
	if v, err := LinkClick(); v != LinkClickCopy || err != nil || !strings.Contains(string(data), `"theme": "pi"`) {
		t.Fatal(v, err, string(data))
	}
}

func TestMessageStyleDefaultsStyle2AndSaves(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	if v, err := MessageStyle(); v != MessageStyle2 || err != nil {
		t.Fatal(v, err) // no file
	}
	for body, want := range map[string]string{`{"theme":"pi"}`: "style2", `{"messageStyle":"style1"}`: "style1", `{"MessageStyle":" Style3 "}`: "style3"} {
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
		if v, err := MessageStyle(); v != want || err != nil {
			t.Fatal(body, v, err)
		}
	}
	require.NoError(t, os.WriteFile(file, []byte(`{"messageStyle":"fancy","theme":"pi"}`), 0600))
	if v, err := MessageStyle(); v != MessageStyle2 || err == nil || !strings.Contains(err.Error(), "style3") {
		t.Fatal(v, err)
	}
	if err := SaveMessageStyle("fancy"); err == nil {
		t.Fatal("saved an unknown style")
	}
	require.NoError(t, SaveMessageStyle(MessageStyle3))
	data, _ := os.ReadFile(file)
	if v, err := MessageStyle(); v != MessageStyle3 || err != nil || !strings.Contains(string(data), `"theme": "pi"`) {
		t.Fatal(v, err, string(data))
	}
}

func TestSidebarPositionDefaultsLeftAndSaves(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	if p, err := SidebarPosition(); p != "left" || err != nil {
		t.Fatal(p, err) // no file
	}
	for body, want := range map[string]string{`{"theme":"pi"}`: "left", `{"sidebarPosition":"right"}`: "right", `{"SidebarPosition":" Left "}`: "left"} {
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
		if p, err := SidebarPosition(); p != want || err != nil {
			t.Fatal(body, p, err)
		}
	}
	require.NoError(t, os.WriteFile(file, []byte(`{"sidebarPosition":"top"}`), 0600))
	if p, err := SidebarPosition(); p != "left" || err == nil || !strings.Contains(err.Error(), `"left" or "right"`) {
		t.Fatal(p, err)
	}
	// Saving keeps every other preference, and the theme save keeps it.
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"pi","keybindings":{"app.session.new":"ctrl+z"},"sidebarPosition":"left"}`), 0600))
	require.NoError(t, SaveSidebarPosition("right"))
	require.NoError(t, SaveTheme("solid-jade"))
	_, keys, err := Load()
	if p, _ := SidebarPosition(); p != "right" || err != nil || ThemeName() != "solid-jade" || !keys.Match("app.session.new", "ctrl+z") {
		t.Fatal(p, err, ThemeName())
	}
	require.That(t, SaveSidebarPosition("middle") != nil, "invalid position saved")
}

func TestLanguagePreferenceWinsOverLocaleAndSaves(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	zh, en := env(map[string]string{"LANG": "zh_CN.UTF-8"}), env(map[string]string{"LANG": "en_US.UTF-8"})
	// No file: the client's locale decides; English is the fallback.
	require.That(t, loadLanguage(zh) == i18n.Chinese && loadLanguage(en) == i18n.English && loadLanguage(env(nil)) == i18n.English, "locale default")
	// LC_ALL overrides LANG, as POSIX message lookup does.
	require.That(t, loadLanguage(env(map[string]string{"LC_ALL": "C", "LANG": "zh_CN.UTF-8"})) == i18n.English, "LC_ALL ignored")
	for body, want := range map[string]i18n.Language{`{"language":"en"}`: i18n.English, `{"Language":" ZH "}`: i18n.Chinese} {
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
		require.That(t, loadLanguage(zh) == want && loadLanguage(en) == want, body, "saved preference must win over the locale")
	}
	// Invalid values and unreadable files fall back to the locale.
	for _, body := range []string{`{"language":"fr"}`, `{"language":1}`, `not json`} {
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
		require.That(t, loadLanguage(zh) == i18n.Chinese && loadLanguage(en) == i18n.English, body)
	}
	// Saving keeps every other preference and replaces any spelling of the key.
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"pi","Language":"en","keybindings":{"app.session.new":"ctrl+z"},"sidebarPosition":"right"}`), 0600))
	require.NoError(t, SaveLanguage(i18n.Chinese))
	_, keys, err := Load()
	if p, _ := SidebarPosition(); loadLanguage(en) != i18n.Chinese || err != nil || p != "right" || ThemeName() != CanonicalThemeName("pi") || !keys.Match("app.session.new", "ctrl+z") {
		t.Fatal(p, err, ThemeName())
	}
	data, _ := os.ReadFile(file)
	require.Thatf(t, strings.Count(strings.ToLower(string(data)), `"language"`) == 1, "duplicate language keys: %s", data)
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	require.That(t, SaveLanguage("fr") != nil, "invalid language saved")
}
