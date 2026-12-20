package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestLongDraftRedraw(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	motion := func() {
		m.Update(tea.MouseMotionMsg{X: 45, Y: 10})
		m.View()
	}
	move := func() {
		m.Update(key(tea.KeyLeft))
		m.View()
		m.Update(key(tea.KeyRight))
		m.View()
	}
	tb.setDraft("tail")
	motion()
	short := testing.AllocsPerRun(5, motion)

	var draft strings.Builder
	for i := range 120 {
		draft.WriteRune(rune('人' + i))
		draft.WriteString("，这是用户的长文本，包含多个句子。请按以下步骤定位问题，针对性地给出解决方案。\n")
	}
	draft.WriteString("tail")
	tb.setDraft(draft.String())
	v := m.View()
	require.That(t, v.Cursor != nil && strings.Contains(ansi.Strip(v.Content), "tail") && m.lay.editorRows == 5)
	// An unrelated mouse move should not lay out the off-screen draft again.
	long := testing.AllocsPerRun(5, motion)
	if long > short*2 {
		t.Errorf("allocations per mouse redraw: short %.0f, long %.0f", short, long)
	}

	// Bubbles still calculates the cursor relative to earlier lines, but
	// moving within the viewport shouldn't repaint every line.
	// Allow headroom over the ~6k allocations with -race (29k+ on repaint).
	if allocs := testing.AllocsPerRun(5, move); allocs > 12000 {
		t.Errorf("allocations per caret round trip: %.0f", allocs)
	}
	m.Update(key(tea.KeyLeft))
	c := m.View().Cursor
	require.That(t, c != nil && c.X == v.Cursor.X-1 && c.Y == v.Cursor.Y, "stale caret")
	m.Update(key('X'))
	require.That(t, strings.Contains(screen(m), "taiXl"), "stale draft after edit")
	wheel := tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: c.X, Y: c.Y}
	m.Update(wheel)
	scrolled := screen(m)
	require.That(t, !strings.Contains(scrolled, "taiXl") && strings.Contains(scrolled, "长文本"), "stale draft after scrolling up")
	wheel.Button = tea.MouseWheelDown
	m.Update(wheel)
	require.That(t, strings.Contains(screen(m), "taiXl"), "missing draft tail after scrolling back")
	tb.setDraft("done")
	require.That(t, strings.Contains(screen(m), "done") && m.lay.editorRows == 1, "stale viewport after replacement")
}
