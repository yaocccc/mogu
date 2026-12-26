package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestHelpKeyNames(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	m, _ := modelFixture(t)
	for lang, directions := range map[i18n.Language]map[string]string{
		i18n.Chinese: {"pg↑": "向上", "pg↓": "向下", "^↑": "上一个", "^↓": "下一个"},
		i18n.English: {"pg↑": "up", "pg↓": "down", "^↑": "previous", "^↓": "next"},
	} {
		m.setLanguage(lang)
		labels := make(map[string]string)
		for row := range strings.SplitSeq(m.helpText(), "\n") {
			if label, description, ok := strings.Cut(strings.TrimSpace(row), "  "); ok {
				labels[label] = strings.TrimSpace(description)
			}
		}
		for key, direction := range directions {
			if !strings.Contains(labels[key], direction) {
				t.Errorf("%v: %q shows %q, want direction %q", lang, key, labels[key], direction)
			}
		}
	}
}

func bindSidebarTab(t *testing.T, m *Model) {
	t.Helper()
	path := filepath.Join(m.opts.StateDir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":{"mogu.sidebar.focus":"tab"}}`), 0600))
	_, keys, err := m.stateStore().ReadPreferences().Load()
	require.NoError(t, err)
	m.opts.Keys = keys
}

func TestSidebarFocusHelpLabel(t *testing.T) {
	t.Parallel()
	m, _ := modelFixture(t)
	m.setLanguage(i18n.English)
	check := func(want string) {
		t.Helper()
		for row := range strings.SplitSeq(m.helpText(), "\n") {
			if label, _, ok := strings.Cut(row, "Focus the sidebar"); ok {
				require.That(t, strings.TrimSpace(label) == want, row)
				return
			}
		}
		t.Fatal("missing sidebar focus action")
	}
	check("—")
	bindSidebarTab(t, m)
	check("tab")
}

func TestHelpWrappedColumns(t *testing.T) {
	t.Parallel()
	rows := wrapHelp("  /name [名称]  Rename the current session without closing it", 34)
	require.That(t, len(rows) >= 2 && strings.HasPrefix(rows[0], "  /name [名称]  Rename"), rows)
	for _, row := range rows[1:] {
		require.Thatf(t, strings.HasPrefix(row, strings.Repeat(" ", ansi.StringWidth("  /name [名称]  "))), "continuation is not aligned: %q", row)
	}
	label := "shift+^P / alt++ / F9 / super+f"
	if rows := wrapHelp("  "+label+"  New session", 68); len(rows) != 2 || rows[0] != label || rows[1] != "  New session" {
		t.Fatalf("long binding clipped or misaligned: %q", rows)
	}
}

func TestHelpEffectiveKeyColumns(t *testing.T) {
	t.Parallel()
	m, _ := modelFixture(t)
	path := filepath.Join(m.opts.StateDir, "tui.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"keybindings":{"app.session.new":["ctrl+shift+p","alt++","f9"],"app.model.select":[]}}`), 0600))
	_, keys, err := m.stateStore().ReadPreferences().Load()
	require.NoError(t, err)
	m.opts.Keys = keys
	require.That(t, m.keyLabel("app.session.new") == "shift+^P" && m.compactKey("app.session.new", "alt++") == "alt++" && m.keyLabel("app.model.select") == "—", "first, preferred or unbound key label lost")
	require.That(t, keys.Match("app.session.new", "shift+ctrl+p") && !(keys.Match("app.session.new", "shift+^P")), "display formatting changed the actual binding")
	for _, lang := range []i18n.Language{i18n.Chinese, i18n.English} {
		m.setLanguage(lang)
		help := m.helpText()
		require.Thatf(t, strings.Contains(help, "shift+^P / alt++ / F9") && strings.Contains(help, "shift+⏎ / ^J"), "missing alternative keys:\n%s", help)
		column := -1
		for row := range strings.SplitSeq(help, "\n") {
			if !strings.HasPrefix(row, "  ") {
				continue
			}
			_, rest, ok := strings.Cut(row[2:], "  ")
			pos := ansi.StringWidth(row) - ansi.StringWidth(strings.TrimLeft(rest, " "))
			require.Thatf(t, ok && !(column != -1 && pos != column), "description at %d, want %d: %q", pos, column, row)
			column = pos
		}
		for _, width := range []int{68, 28, 12} {
			rows := wrapHelp(help, width)
			for _, row := range rows {
				require.Thatf(t, ansi.StringWidth(row) <= width, "row wider than %d: %q", width, row)
			}
			require.Thatf(t, strings.Join(strings.Fields(strings.Join(rows, "")), "") == strings.Join(strings.Fields(help), ""), "lost or duplicated help text at width %d", width)
		}
	}
}
