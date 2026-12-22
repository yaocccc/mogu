package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDraftPalette(t *testing.T) {
	m, _ := modelFixture(t)
	check := func(accent string) {
		t.Helper()
		rows := m.mushroom()
		require.That(t, rows[0] == paint("▄▄████▄▄", accent))
		require.That(t, rows[4] == paint("▀██▀██▀██▀", "#f4e2c6"))
		require.That(t, strings.Contains(rows[1], "48;2;"), "half-block spots must have a filled background")
	}
	check("#f4bc76")
	m.opts.ThemeName, m.opts.Theme.Accent = "custom", "#77aabb"
	check(m.opts.Theme.Accent)
}

func TestDraftMainArea(t *testing.T) {
	m, _ := modelFixture(t)
	m.setLanguage("en")
	m.sideHidden = true
	checkGeometry(t, m, 80, 36)
	mustContain(t, m, "Home · project")
	press(t, m, key('n', tea.ModCtrl))
	m.git.cwd, m.git.status = m.cur.cwd, &view.GitStatus{Branch: "main"}
	rows := rowsOf(m)
	require.That(t, strings.Contains(rows[0], "New session · project") && !strings.Contains(rows[0], "/project"), rows[0])
	mustContain(t, m, "▄████▄", "main · Clean")
	top := m.lay.editorTop
	for _, y := range []int{top, top + 1 + m.lay.editorRows} {
		require.That(t, strings.TrimSpace(rows[y]) == strings.Repeat("─", m.lay.mainW), rows[y])
	}
	c := m.View().Cursor
	require.That(t, c != nil && c.Y == top+1 && c.X == m.lay.mainX+2 && strings.HasPrefix(strings.TrimSpace(rows[c.Y]), "❯"), rows[top+1])
	m.git.status.Modified = 1
	mustContain(t, m, "main · Changes")
	m.git.status.Conflicts = 1
	mustContain(t, m, "main · Conflicts")
	typeText(t, m, "界")
	require.That(t, m.View().Cursor.X == c.X+2)
	mustNotContain(t, m, "▄████▄")
}
