package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPlanTooltipOccludesOnlyCoveredInputCursor(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		focusLive(t, m, d, "a")
		planInSidebar(m)
		patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
			meta.Plan = []view.PlanStep{{ID: "long", Goal: strings.Repeat("line\n", m.height), Status: "pending"}}
		})
		_, layout := sideLayout(m)
		// Choose a screen cell near the sidebar on either side. The same
		// cursor should reappear when the overlay is dismissed.
		if right {
			m.cur.editor.Area.SetValue(strings.Repeat("x", m.lay.mainW-10))
		}
		before := m.View().Cursor
		require.That(t, before != nil, "expected visible editor cursor before hover")
		hover := tea.MouseMotionMsg{X: m.sideX() + 3, Y: layout.TodoStart}
		m.update(hover)
		box, ok := m.sidebarTooltipBox()
		require.Thatf(t, ok && box.contains(before.X, before.Y), "fixture did not cover cursor %v; box (%d,%d) %dx%d", before, box.x, box.y, box.width, box.height)
		require.That(t, m.View().Cursor == nil, "input cursor painted above plan tooltip")
		m.update(tea.MouseMotionMsg{X: m.lay.mainX + m.lay.mainW/2, Y: 0})
		after := m.View().Cursor
		require.Thatf(t, after != nil && after.X == before.X && after.Y == before.Y, "cursor not restored: %v -> %v", before, after)
		m.cur.editor.Area.SetValue(strings.Repeat("x", m.lay.mainW/2))
		m.update(hover)
		if c := m.View().Cursor; c == nil || box.contains(c.X, c.Y) {
			t.Fatal("tooltip hid an uncovered cursor")
		}
	})
}
