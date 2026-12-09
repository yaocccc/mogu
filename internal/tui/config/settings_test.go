package config

import (
	"github.com/yaocccc/mogu/internal/proto"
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
