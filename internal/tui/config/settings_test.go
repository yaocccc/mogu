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

func loadLanguage(getenv func(string) string) i18n.Language {
	return ReadPreferences().language(getenv)
}

func TestClientPreferencesAreLocal(t *testing.T) {
	dir := bookmarkDir(t)
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	require.NoError(t, os.WriteFile(filepath.Join(agent, "tui.json"), []byte(`invalid`), 0600))
	theme, keys, err := ReadPreferences().Load()
	require.That(t, err == nil && theme.Accent != "" && keys.Match("app.exit", "ctrl+d"), theme, err)
	file := filepath.Join(dir, "tui.json")
	for _, name := range ThemeNames() {
		require.NoError(t, os.WriteFile(file, []byte(`{"theme":"`+name+`","keybindings":{"app.exit":[],"app.session.new":"ctrl+z"}}`), 0600))
		theme, keys, err = ReadPreferences().Load()
		want, e := LoadTheme(name)
		require.That(t, err == nil && e == nil && theme == want && !keys.Match("app.exit", "ctrl+d") && keys.Match("app.session.new", "ctrl+z"), name, err)
	}
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"not-a-theme"}`), 0600))
	if _, _, err := ReadPreferences().Load(); err == nil {
		t.Fatal("invalid theme accepted")
	}
}

func TestThemeAliases(t *testing.T) {
	for _, key := range []string{"", "pi", "claude", "codex"} {
		_, err := LoadTheme(key)
		require.That(t, err != nil, "unexpected theme alias", key)
	}
	require.That(t, CanonicalThemeName("nord") == "gradient-frost", "unrelated theme alias lost")
}

func TestSaveThemePreservesOtherPreferences(t *testing.T) {
	dir := bookmarkDir(t)
	file := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"Theme":"gradient-classic","keybindings":{"app.session.new":"ctrl+z"}}`), 0600))
	require.NoError(t, SaveTheme("solid-jade"))
	theme, keys, err := ReadPreferences().Load()
	want, _ := LoadTheme("solid-jade")
	if err != nil || theme != want || !keys.Match("app.session.new", "ctrl+z") || ReadPreferences().ThemeName() != "solid-jade" {
		t.Fatal(err, ReadPreferences().ThemeName())
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	require.That(t, SaveTheme("no-such-theme") != nil, "invalid theme saved")
}

func checkChoice(t *testing.T, read func(Preferences) (string, error), save func(string) error, fallback, valid, invalid, detail string, cases map[string]string) {
	t.Helper()
	dir := bookmarkDir(t)
	file := filepath.Join(dir, "tui.json")
	check := func(want string) {
		t.Helper()
		v, err := read(ReadPreferences())
		require.That(t, err == nil && v == want, v, err, want)
	}
	check(fallback) // no file
	for body, want := range cases {
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
		check(want)
	}
	require.NoError(t, os.WriteFile(file, []byte(invalid), 0600))
	v, err := read(ReadPreferences())
	require.That(t, v == fallback && err != nil && strings.Contains(err.Error(), detail), v, err)
	require.NoError(t, save(valid))
	check(valid)
	data, err := os.ReadFile(file)
	require.That(t, err == nil && strings.Contains(string(data), `"theme": "gradient-classic"`), err, string(data))
}

func TestLinkClickDefaultsOpenAndSaves(t *testing.T) {
	checkChoice(t, Preferences.LinkClick, SaveLinkClick, LinkClickOpen, LinkClickCopy, `{"linkClick":"run","theme":"gradient-classic"}`, `"open" or "copy"`, map[string]string{
		`{"theme":"gradient-classic"}`: "open", `{"linkClick":"copy"}`: "copy", `{"LinkClick":" Open "}`: "open",
	})
	require.That(t, SaveLinkClick("run") != nil, "saved an unknown mode")
}

func TestMessageStyleDefaultsStyle2AndSaves(t *testing.T) {
	checkChoice(t, Preferences.MessageStyle, SaveMessageStyle, MessageStyle2, MessageStyle3, `{"messageStyle":"fancy","theme":"gradient-classic"}`, "style3", map[string]string{
		`{"theme":"gradient-classic"}`: "style2", `{"messageStyle":"style1"}`: "style1", `{"MessageStyle":" Style3 "}`: "style3",
	})
	require.That(t, SaveMessageStyle("fancy") != nil, "saved an unknown style")
}

func TestLegacySidebarPreferencesIgnored(t *testing.T) {
	dir := bookmarkDir(t)
	file := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"todosPosition":"topRight","hiddenPluginSidebar":["todo.tasks"],"linkClick":"copy"}`), 0600))
	mode, err := ReadPreferences().LinkClick()
	require.That(t, err == nil && mode == LinkClickCopy, mode, err)
	require.NoError(t, SaveLinkClick(LinkClickOpen))
	var saved struct {
		TodosPosition       string
		HiddenPluginSidebar []string
	}
	require.NoError(t, readPrefs(&saved))
	require.That(t, saved.TodosPosition == "topRight" && len(saved.HiddenPluginSidebar) == 1 && saved.HiddenPluginSidebar[0] == "todo.tasks", saved)
}

func TestLanguagePreferenceWinsOverLocaleAndSaves(t *testing.T) {
	dir := bookmarkDir(t)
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
	require.NoError(t, os.WriteFile(file, []byte(`{"theme":"gradient-classic","Language":"en","keybindings":{"app.session.new":"ctrl+z"},"linkClick":"copy"}`), 0600))
	require.NoError(t, SaveLanguage(i18n.Chinese))
	_, keys, err := ReadPreferences().Load()
	if p, _ := ReadPreferences().LinkClick(); loadLanguage(en) != i18n.Chinese || err != nil || p != LinkClickCopy || ReadPreferences().ThemeName() != DefaultThemeName || !keys.Match("app.session.new", "ctrl+z") {
		t.Fatal(p, err, ReadPreferences().ThemeName())
	}
	data, _ := os.ReadFile(file)
	require.Thatf(t, strings.Count(strings.ToLower(string(data)), `"language"`) == 1, "duplicate language keys: %s", data)
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	require.That(t, SaveLanguage("fr") != nil, "invalid language saved")
}

func TestPreferencesAndRouteChoicesIsolateInvalidFields(t *testing.T) {
	dir := bookmarkDir(t)
	file := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"LinkClick":"copy","messageStyle":42,"routeSpeed":true}`), 0600))
	a := ReadPreferences()
	require.NoError(t, SaveLinkClick("open"))
	v, err := a.LinkClick()
	require.That(t, v == "copy" && err == nil, "startup settings were read from different versions")
	v, err = a.MessageStyle()
	require.That(t, v == MessageStyle2 && err != nil, "invalid optional setting did not report fallback")
	var thinking, speed map[string]string
	require.NoError(t, RouteThinking.Save(&thinking, "k", "high"))
	require.That(t, RouteSpeed.Save(&speed, "k", "fast") != nil && speed["k"] == "fast", "failed save must preserve the local choice")
	var saved struct {
		RouteSpeed    bool
		RouteThinking map[string]string
	}
	require.NoError(t, readPrefs(&saved))
	require.That(t, saved.RouteSpeed && saved.RouteThinking["k"] == "high", "saving an unrelated choice rewrote malformed data")
}

func TestEditorActionUsesEffectiveBindingsInNameOrder(t *testing.T) {
	t.Setenv(proto.EnvStateDir, t.TempDir())
	require.NoError(t, savePref("keybindings", map[string]any{
		"tui.editor.zz": "ctrl+f10", "tui.editor.aa": "CTRL+F10",
		"tui.input.newLine": []string{"ctrl+f10", "ctrl+f11", ""},
	}))
	_, keys, err := ReadPreferences().Load()
	require.NoError(t, err)
	for _, multiline := range []bool{true, false} {
		require.That(t, keys.EditorAction("ctrl+f10", multiline) == "tui.editor.aa", "wrong action priority")
		require.That(t, keys.EditorAction("", multiline) == "", "empty chord matched")
	}
	require.That(t, keys.EditorAction("ctrl+f11", true) == "tui.input.newLine" && keys.EditorAction("ctrl+f11", false) == "", "modal newline")
	require.That(t, DefaultBindings().EditorAction("ctrl+f10", true) == "", "override changed defaults")
}

func TestRepeatedPreferenceKeysPreserveBindingsAndRoutes(t *testing.T) {
	dir := bookmarkDir(t)
	path := filepath.Join(dir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"theme":"gradient-amber","Theme":null,
		"keybindings":{"app.exit":[]},"Keybindings":{"app.session.new":"ctrl+t"},
		"routeSpeed":{"one":"fast"},"RouteSpeed":{"two":"normal"},
		"linkClick":3,"LinkClick":"copy"
	}`), 0600))
	p := ReadPreferences()
	_, keys, err := p.Load()
	require.NoError(t, err)
	require.That(t, !keys.Match("app.exit", "ctrl+d") && keys.Match("app.session.new", "ctrl+t"), "lost a key binding")
	require.That(t, p.ThemeName() == "gradient-amber", "null erased the selected theme")
	_, err = p.LinkClick()
	require.That(t, err != nil, "later spelling hid an invalid field")
	var saved map[string]string
	require.NoError(t, RouteSpeed.Save(&saved, "three", "fast"))
	levels, err := RouteSpeed.read()
	require.NoError(t, err)
	require.That(t, levels["one"] == "fast" && levels["two"] == "normal" && levels["three"] == "fast", "saving lost another route")
	const bad = `{"routeThinking":42,"RouteThinking":{"one":"high"}}`
	require.NoError(t, os.WriteFile(path, []byte(bad), 0600))
	require.That(t, RouteThinking.Save(new(map[string]string), "two", "low") != nil, "malformed map was overwritten")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, string(data) == bad, "invalid preference file changed")
}
