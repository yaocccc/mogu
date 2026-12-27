package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestHeaderProjectWorktree(t *testing.T) {
	m, _, tb := wideLiveFixture(t)
	m.update(tea.WindowSizeMsg{Width: 300, Height: 36})
	m.projects = []proto.Project{{Name: "研发组", Cwd: "/repo"}}
	tb.cwd, tb.snapshot.Meta.ProjectCwd = "/trees/feature", "/repo"
	header := rowsOf(m)[0]
	require.That(t, strings.Contains(header, "Title a 研发组 ›") && !strings.Contains(header, tb.cwd), header)
	x, y := cellOf(t, m, "研发组")
	for _, col := range []int{x, x + ansi.StringWidth("研发组") - 1} {
		m.update(tea.MouseMotionMsg{X: col, Y: y})
		require.That(t, strings.Contains(rowsOf(m)[2], tb.cwd))
	}
	m.update(tea.MouseMotionMsg{X: x - 1, Y: y})
	require.That(t, !strings.Contains(rowsOf(m)[2], tb.cwd))
}

func TestHeaderProjectDraftAndHome(t *testing.T) {
	m, _ := wideFixture(t)
	m.projects = []proto.Project{{Name: "Default", Cwd: "/repo"}, {Name: "Studio", Cwd: "/repo"}}
	m.selected = refOf(m.projects[1])
	m.cur.cwd, m.cur.projectCwd = "/trees/feature", "/repo"
	for _, home := range []bool{true, false} {
		m.cur.home = home
		header := rowsOf(m)[0]
		require.That(t, strings.Count(header, "Studio") == 1 && !strings.Contains(header, m.cur.cwd), header)
		x, y := cellOf(t, m, "Studio")
		m.update(tea.MouseMotionMsg{X: x, Y: y})
		require.That(t, strings.Contains(rowsOf(m)[2], m.cur.cwd))
	}
	m.update(tea.WindowSizeMsg{Width: 22, Height: 24})
	rowsFit(t, m)
	header := rowsOf(m)[0]
	require.That(t, strings.Count(header, "Studio") == 1 && !strings.Contains(header, "新会话"), header)
	x, y := cellOf(t, m, "Studio")
	m.update(tea.MouseMotionMsg{X: x, Y: y})
	require.That(t, strings.Contains(rowsOf(m)[2], m.cur.cwd))
}
