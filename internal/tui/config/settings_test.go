package config

import (
	"github.com/yaocccc/mogu/internal/proto"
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
	if err := os.WriteFile(filepath.Join(agent, "goui.json"), []byte(`invalid`), 0600); err != nil {
		t.Fatal(err)
	}
	theme, keys, err := Load()
	if err != nil || theme.Accent == "" || !keys.Match("app.exit", "ctrl+d") {
		t.Fatal(theme, err)
	}
	file := filepath.Join(dir, "tui.json")
	for _, name := range ThemeNames() {
		if err := os.WriteFile(file, []byte(`{"theme":"`+name+`","keybindings":{"app.exit":[],"app.session.new":"ctrl+z"}}`), 0600); err != nil {
			t.Fatal(err)
		}
		theme, keys, err = Load()
		want, e := LoadTheme(name)
		if err != nil || e != nil || theme != want || keys.Match("app.exit", "ctrl+d") || !keys.Match("app.session.new", "ctrl+z") {
			t.Fatal(name, err)
		}
	}
	if err := os.WriteFile(file, []byte(`{"theme":"not-a-theme"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(); err == nil {
		t.Fatal("invalid theme accepted")
	}
}

func TestSaveThemePreservesOtherPreferences(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	if err := os.WriteFile(file, []byte(`{"Theme":"pi","keybindings":{"app.session.new":"ctrl+z"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme("solid-jade"); err != nil {
		t.Fatal(err)
	}
	theme, keys, err := Load()
	want, _ := LoadTheme("solid-jade")
	if err != nil || theme != want || !keys.Match("app.session.new", "ctrl+z") || ThemeName() != "solid-jade" {
		t.Fatal(err, ThemeName())
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	if SaveTheme("no-such-theme") == nil {
		t.Fatal("invalid theme saved")
	}
}

func TestLinkClickDefaultsOpenAndSaves(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	file := filepath.Join(dir, "tui.json")
	if v, err := LinkClick(); v != LinkClickOpen || err != nil {
		t.Fatal(v, err) // no file
	}
	for body, want := range map[string]string{`{"theme":"pi"}`: "open", `{"linkClick":"copy"}`: "copy", `{"LinkClick":" Open "}`: "open"} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if v, err := LinkClick(); v != want || err != nil {
			t.Fatal(body, v, err)
		}
	}
	if err := os.WriteFile(file, []byte(`{"linkClick":"run","theme":"pi"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if v, err := LinkClick(); v != LinkClickOpen || err == nil || !strings.Contains(err.Error(), `"open" or "copy"`) {
		t.Fatal(v, err)
	}
	if err := SaveLinkClick("run"); err == nil {
		t.Fatal("saved an unknown mode")
	}
	if err := SaveLinkClick(LinkClickCopy); err != nil {
		t.Fatal(err)
	}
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
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if v, err := MessageStyle(); v != want || err != nil {
			t.Fatal(body, v, err)
		}
	}
	if err := os.WriteFile(file, []byte(`{"messageStyle":"fancy","theme":"pi"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if v, err := MessageStyle(); v != MessageStyle2 || err == nil || !strings.Contains(err.Error(), "style3") {
		t.Fatal(v, err)
	}
	if err := SaveMessageStyle("fancy"); err == nil {
		t.Fatal("saved an unknown style")
	}
	if err := SaveMessageStyle(MessageStyle3); err != nil {
		t.Fatal(err)
	}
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
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if p, err := SidebarPosition(); p != want || err != nil {
			t.Fatal(body, p, err)
		}
	}
	if err := os.WriteFile(file, []byte(`{"sidebarPosition":"top"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if p, err := SidebarPosition(); p != "left" || err == nil || !strings.Contains(err.Error(), `"left" or "right"`) {
		t.Fatal(p, err)
	}
	// Saving keeps every other preference, and the theme save keeps it.
	if err := os.WriteFile(file, []byte(`{"theme":"pi","keybindings":{"app.session.new":"ctrl+z"},"sidebarPosition":"left"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveSidebarPosition("right"); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme("solid-jade"); err != nil {
		t.Fatal(err)
	}
	_, keys, err := Load()
	if p, _ := SidebarPosition(); p != "right" || err != nil || ThemeName() != "solid-jade" || !keys.Match("app.session.new", "ctrl+z") {
		t.Fatal(p, err, ThemeName())
	}
	if SaveSidebarPosition("middle") == nil {
		t.Fatal("invalid position saved")
	}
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
	if loadLanguage(zh) != i18n.Chinese || loadLanguage(en) != i18n.English || loadLanguage(env(nil)) != i18n.English {
		t.Fatal("locale default")
	}
	// LC_ALL overrides LANG, as POSIX message lookup does.
	if loadLanguage(env(map[string]string{"LC_ALL": "C", "LANG": "zh_CN.UTF-8"})) != i18n.English {
		t.Fatal("LC_ALL ignored")
	}
	for body, want := range map[string]i18n.Language{`{"language":"en"}`: i18n.English, `{"Language":" ZH "}`: i18n.Chinese} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if loadLanguage(zh) != want || loadLanguage(en) != want {
			t.Fatal(body, "saved preference must win over the locale")
		}
	}
	// Invalid values and unreadable files fall back to the locale.
	for _, body := range []string{`{"language":"fr"}`, `{"language":1}`, `not json`} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if loadLanguage(zh) != i18n.Chinese || loadLanguage(en) != i18n.English {
			t.Fatal(body)
		}
	}
	// Saving keeps every other preference and replaces any spelling of the key.
	if err := os.WriteFile(file, []byte(`{"theme":"pi","Language":"en","keybindings":{"app.session.new":"ctrl+z"},"sidebarPosition":"right"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveLanguage(i18n.Chinese); err != nil {
		t.Fatal(err)
	}
	_, keys, err := Load()
	if p, _ := SidebarPosition(); loadLanguage(en) != i18n.Chinese || err != nil || p != "right" || ThemeName() != CanonicalThemeName("pi") || !keys.Match("app.session.new", "ctrl+z") {
		t.Fatal(p, err, ThemeName())
	}
	data, _ := os.ReadFile(file)
	if strings.Count(strings.ToLower(string(data)), `"language"`) != 1 {
		t.Fatalf("duplicate language keys: %s", data)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	if SaveLanguage("fr") == nil {
		t.Fatal("invalid language saved")
	}
}
