package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestHelpKeyNames(t *testing.T) {
	for chord, want := range map[string]string{
		"ctrl+n": "^N", "shift+ctrl+p": "shift+^P", "ctrl+alt+]": "alt+^]",
		"enter": "⏎", "shift+enter": "shift+⏎", "alt+return": "alt+⏎",
		"escape": "esc", "tab": "tab", "shift+tab": "shift+tab", " ": "space",
		"f6": "F6", "ctrl+f12": "^F12",
		"up": "↑", "down": "↓", "left": "←", "right": "→",
		"ctrl+up": "^↑", "ctrl+down": "^↓", "alt+left": "alt+←", "shift+ctrl+right": "shift+^→",
		"pageup": "pg↑", "PageDown": "pg↓", "shift+pgup": "shift+pg↑", "ctrl+pgdn": "^pg↓",
		"+": "+", "ctrl++": "^+", "ctrl+-": "^-", "n": "n", "alt+n": "alt+n",
		"key+enter": "key+enter", "shift+custom": "shift+custom",
	} {
		if got := keyName(config.CanonicalKey(chord)); got != want {
			t.Errorf("%q: got %q, want %q", chord, got, want)
		}
	}
}

func TestHelpDefaultDirectionLabels(t *testing.T) {
	m, _ := modelFixture(t)
	for _, tc := range []struct {
		lang                 i18n.Language
		up, down, prev, next string
	}{
		{i18n.Chinese, "向上翻页", "向下翻页", "切换到上一个已打开会话", "切换到下一个已打开会话"},
		{i18n.English, "Page up", "Page down", "Switch to the previous open session", "Switch to the next open session"},
	} {
		m.setLanguage(tc.lang)
		labels := make(map[string]string)
		for row := range strings.SplitSeq(m.helpText(), "\n") {
			if strings.HasPrefix(row, "  ") {
				label, description, _ := strings.Cut(row[2:], "  ")
				labels[strings.TrimSpace(description)] = label
			}
		}
		for desc, want := range map[string]string{tc.up: "pg↑", tc.down: "pg↓", tc.prev: "^↑", tc.next: "^↓"} {
			if got := labels[desc]; got != want {
				t.Errorf("%v: %q has label %q, want %q", tc.lang, desc, got, want)
			}
		}
	}
}

func TestHelpWrappedColumns(t *testing.T) {
	rows := wrapHelp("  /name [名称]  Rename the current session without closing it", 34)
	if len(rows) < 2 || !strings.HasPrefix(rows[0], "  /name [名称]  Rename") {
		t.Fatal(rows)
	}
	for _, row := range rows[1:] {
		if !strings.HasPrefix(row, strings.Repeat(" ", ansi.StringWidth("  /name [名称]  "))) {
			t.Fatalf("continuation is not aligned: %q", row)
		}
	}
	label := "shift+^P / alt++ / F9 / super+f"
	if rows := wrapHelp("  "+label+"  New session", 68); len(rows) != 2 || rows[0] != label || rows[1] != "  New session" {
		t.Fatalf("long binding clipped or misaligned: %q", rows)
	}
}

func TestHelpEffectiveKeyColumns(t *testing.T) {
	m, _ := modelFixture(t)
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":{"app.session.new":["ctrl+shift+p","alt++","f9"],"app.model.select":[]}}`), 0600))
	_, keys, err := config.Load()
	require.NoError(t, err)
	m.opts.Keys = keys
	if m.keyLabel("app.session.new") != "shift+^P" || m.compactKey("app.session.new", "alt++") != "alt++" || m.keyLabel("app.model.select") != "—" {
		t.Fatal("first, preferred or unbound key label lost")
	}
	if !keys.Match("app.session.new", "shift+ctrl+p") || keys.Match("app.session.new", "shift+^P") {
		t.Fatal("display formatting changed the actual binding")
	}
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m.setLanguage(lang)
		help := m.helpText()
		if !strings.Contains(help, "shift+^P / alt++ / F9") || !strings.Contains(help, "shift+⏎ / ^J") {
			t.Fatalf("missing alternative keys:\n%s", help)
		}
		column := -1
		for row := range strings.SplitSeq(help, "\n") {
			if !strings.HasPrefix(row, "  ") {
				continue
			}
			_, rest, ok := strings.Cut(row[2:], "  ")
			pos := ansi.StringWidth(row) - ansi.StringWidth(strings.TrimLeft(rest, " "))
			if !ok || column != -1 && pos != column {
				t.Fatalf("description at %d, want %d: %q", pos, column, row)
			}
			column = pos
		}
		for _, width := range []int{68, 28, 12} {
			rows := wrapHelp(help, width)
			for _, row := range rows {
				if ansi.StringWidth(row) > width {
					t.Fatalf("row wider than %d: %q", width, row)
				}
			}
			if strings.Join(strings.Fields(strings.Join(rows, "")), "") != strings.Join(strings.Fields(help), "") {
				t.Fatalf("lost or duplicated help text at width %d", width)
			}
		}
	}
}
