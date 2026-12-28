package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDraftPalette(t *testing.T) {
	m, _ := modelFixture(t)

	for _, tc := range []struct{ name, capColor, capRGB string }{
		{config.DefaultThemeName, "#4ea2be", "78;162;190"},
		{"gradient-amber", "#bc9a56", "188;154;86"},
		{config.DefaultThemeName, "#4ea2be", "78;162;190"},
	} {
		name := tc.name
		th, err := config.LoadTheme(name)
		require.NoError(t, err)
		m.setTheme(th, name)
		th = m.opts.Theme

		require.That(t, strings.Contains(m.headerRow(m.cur, 90), paint(m.projectTitle(m.cur), th.Accent)), name+": project")
		rows := m.mushroom()
		widths := []int{10, 14, 16, 16, 10, 8}
		require.That(t, len(rows) == len(widths), len(rows))
		for i, w := range widths {
			require.Thatf(t, ansi.StringWidth(rows[i]) == w, "mushroom row %d: %q", i, rows[i])
		}
		require.That(t, rows[0] == paint("▄▄▄████▄▄▄", tc.capColor), name+": cap")
		require.That(t, rows[4] == paint("███ ██ ███", th.Muted), name+": stem")
		require.That(t, strings.Contains(rows[1], "48;2;"+tc.capRGB), name+": spots must use the same cap color")
	}
}

func TestDraftMainArea(t *testing.T) {
	m, _ := modelFixture(t)
	m.setLanguage("en")
	m.sideHidden = true
	checkGeometry(t, m, 80, 36)

	m.git.cwd, m.git.status = m.cur.cwd, &view.GitStatus{Branch: "main"}
	rows := rowsOf(m)
	require.That(t, strings.Contains(rows[0], "New session · project") && !strings.Contains(rows[0], "/project"), rows[0])
	mustContain(t, m, "▄████▄", "Main workspace ⌄")
	mustNotContain(t, m, "Clean")
	top := m.lay.editorTop
	project, tree := m.lay.draftProject, m.lay.draftWorktree
	require.That(t, project.w > 0 && tree.w > 0 && project.y < tree.y && tree.y < top-2, project, tree, top)
	// From the first mushroom row through the worktree, the block is centered in the body.
	first := project.y - len(m.mushroom()) - 1
	above := first - m.lay.bodyTop
	below := m.lay.bodyTop + m.lay.bodyHeight - tree.y - 1
	require.That(t, above > 0 && below >= above && below <= above+1, above, below)
	bottom := top + m.lay.editorRows + 3
	require.That(t, strings.HasPrefix(strings.TrimSpace(rows[top]), "┌─") && strings.HasSuffix(strings.TrimSpace(rows[bottom]), "─┘"), rows[top], rows[bottom])
	require.That(t, strings.Contains(rows[bottom-1], "↵ send  ^J newline"), rows[bottom-1])
	c := m.View().Cursor
	require.That(t, c != nil && c.Y == top+1 && c.X == m.lay.mainX+2 && strings.HasPrefix(strings.TrimSpace(rows[c.Y]), "│ "), rows[top+1])
	m.git.status.Modified = 1
	m.git.status.LinesKnown, m.git.status.AddedLines = true, 12
	require.That(t, rowsOf(m)[tree.y] == rows[tree.y], "changes should not alter the worktree picker")
	m.git.status.Conflicts = 1
	require.That(t, rowsOf(m)[tree.y] == rows[tree.y], "conflicts should not alter the worktree picker")
	typeText(t, m, "界")
	require.That(t, m.View().Cursor.X == c.X+2)
	mustContain(t, m, "▄████▄", "project ⌄", "/project", "Main workspace ⌄")
}
