package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

// A wide main pane centers a responsive column for the
// transcript and the input box; the rest of the frame keeps its geometry.
func TestMainColumnCappedAndCentered(t *testing.T) { bothSides(t, testMainColumn) }

func testMainColumn(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	focusLive(t, m, d, "a")
	m.update(tea.WindowSizeMsg{Width: 220, Height: 36})
	typeText(t, m, "draft")
	rowsFit(t, m)
	l := m.lay
	if l.paneW != 220-l.sideW || l.mainW != mainColumnWidth(l.paneW) || l.mainX != l.paneX+(l.paneW-l.mainW)/2 {
		t.Fatalf("layout %+v", l)
	}
	rows := rowsOf(m)
	top := -1
	for i, r := range rows {
		if strings.Contains(ansi.Cut(r, l.mainX, l.mainX+l.mainW), "┌") {
			top = i
		}
	}
	require.That(t, top >= 0, "input box not found")
	box := ansi.Cut(rows[top], l.mainX, l.mainX+l.mainW)
	require.Thatf(t, strings.HasPrefix(box, "┌") && strings.HasSuffix(box, "┐"), "input box does not span the column: %q", box)
	for _, x := range []int{l.paneX, l.paneX + l.paneW - 1} {
		if ansi.Cut(rows[top], x, x+1) != " " {
			t.Fatalf("margin cell %d is not blank: %q", x, rows[top])
		}
	}
	c := m.View().Cursor
	require.Thatf(t, c != nil && c.X >= l.mainX && c.X < l.mainX+l.mainW, "cursor %+v outside the column %d+%d", c, l.mainX, l.mainW)
	// Clicking the input box inside the centered column keeps it usable.
	clickAt(t, m, l.mainX+3, top+1)
	typeText(t, m, "!")
	require.That(t, strings.Contains(screen(m), "draft!"), "input lost after clicking the centered box")
}

func TestMainColumnWidth(t *testing.T) {
	for pane, want := range map[int]int{1: 1, 90: 90, 110: 110, 111: 110, 112: 111, 120: 118, 160: 150, 197: 179, 198: 180, 300: 180} {
		if got := mainColumnWidth(pane); got != want {
			t.Errorf("mainColumnWidth(%d) = %d, want %d", pane, got, want)
		}
	}
}

// Panes no wider than the full-width threshold are unchanged.
func TestMainColumnNarrowUnchanged(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	screen(m)
	if l := m.lay; l.mainX != l.paneX || l.mainW != l.paneW || l.paneW != 90 {
		t.Fatalf("layout %+v", l)
	}
}
