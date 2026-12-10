package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Pointer shapes follow pi-goui internal/core/ui/pointer.go: OSC 22 asks the
// terminal for a pointer over click targets and a text cursor elsewhere.
// Terminals without OSC 22 ignore the sequence and keep their usual cursor.
// The rules mirror the click handlers (mouse.go, sidebar.go, projects.go,
// sidebar_tooltip.go) and the plan-usage row that opens details on hover.

const (
	pointerHand    = "pointer"
	pointerText    = "text"
	pointerDefault = "default"
)

// updatePointer emits OSC 22 when the shape under the last known pointer
// position changes. Nothing is sent before the first mouse event.
func (m *Model) updatePointer() tea.Cmd {
	if !m.side.pointerKnown || m.quitting {
		return nil
	}
	shape := m.pointerShapeAt(m.side.pointerX, m.side.pointerY)
	if shape == m.pointerShape {
		return nil
	}
	m.pointerShape = shape
	return tea.Raw(ansi.SetPointerShape(shape))
}

// quit restores the terminal's default pointer before the program exits, so
// the terminal is never left showing a hand (pi-goui does the same on exit).
func (m *Model) quit() tea.Cmd {
	m.quitting = true // no later shape may race past the reset
	if m.pointerShape == "" || m.pointerShape == pointerDefault {
		return tea.Quit
	}
	m.pointerShape = pointerDefault
	return tea.Sequence(tea.Raw(ansi.SetPointerShape(pointerDefault)), tea.Quit)
}

// dialogPending reports whether an extension dialog popup is open; like
// pi-goui, the project selector is then not a target.
func (m *Model) dialogPending() bool {
	for _, p := range m.modals {
		if p.dialog != "" {
			return true
		}
	}
	return false
}

// pointerShapeAt is the shape for screen cell (x, y), in the precedence of
// click(): project form, project dropdown, sidebar tooltip, sidebar, popup,
// then the main pane's toast, footer, status, completion and folds.
func (m *Model) pointerShapeAt(x, y int) string {
	if x < 0 || x >= m.width || y < 0 || y >= m.height {
		return pointerText
	}
	if m.top() == nil && m.form != nil {
		if m.formActionAt(m.formBox(), x, y) != "" {
			return pointerHand
		}
		return pointerText
	}
	if m.top() == nil && m.picker != nil {
		// Rows, ⋯ and its actions (rename, pin, delete) and "+ Add".
		if m.pickerBox().contains(x, y) {
			return pointerHand
		}
		return pointerText
	}
	// The model panel and its open dropdown.
	if m.footerPointer(m.current(), x-m.lay.mainX, y) {
		return pointerHand
	}
	// A divider being dragged keeps its shape off the column.
	if m.resizing() {
		return pointerResize
	}
	if _, ok := m.resizeEdge(x, y); ok {
		return pointerResize
	}
	// The whole tooltip is a target in pi-goui; its " 删除 " button deletes.
	if box, ok := m.sidebarTooltipBox(); ok && box.contains(x, y) {
		return pointerHand
	}
	l := m.lay
	if m.top() != nil && l.popup.screen {
		if l.popup.contains(x, y) || m.footerTarget(x, y) == footerDaemon {
			return pointerHand
		}
		return pointerText
	}
	if l.fullSide || m.inSide(x) {
		return m.sidebarPointer(x, y)
	}
	mx := x - l.mainX
	if m.top() != nil {
		if l.popup.contains(mx, y) {
			return pointerHand
		}
		return pointerText
	}
	// The tool inspector: its buttons and, in a recording, its blocks.
	if m.inspectorContains(x, y) {
		if m.inspectorPointer(x, y) {
			return pointerHand
		}
		return pointerText
	}
	switch {
	case l.model.contains(mx, y) && !m.current().meta().ReadOnly:
		return pointerHand
	case l.toast.contains(mx, y), l.latest.contains(mx, y):
		return pointerHand
	case l.compRows > 0 && y >= l.compY && y < l.compY+l.compRows:
		return pointerHand
	}
	if _, rect, ok := m.forkTarget(x, y); ok && rect.contains(x, y) {
		return pointerHand
	}
	if _, rect, ok := m.toolInspectBlock(x, y); ok && rect.contains(x, y) {
		return pointerHand
	}
	if _, ok := m.taskRowAt(x, y); ok {
		return pointerHand
	}
	// Files and links: no disk access while hovering, so every target shows
	// the hand; a click on a missing file copies it.
	if _, ok := m.transcriptTargetAt(x, y); ok {
		return pointerHand
	}
	if t := m.current(); m.showDashboard(t) {
		// A heatmap day shows its tooltip (pi-goui activityHoverAt).
		if _, ok := m.activityHoverAt(t, mx, y); ok {
			return pointerHand
		}
		return pointerText
	}
	if t := m.current(); y >= l.bodyTop && y < l.bodyTop+l.bodyHeight {
		row := t.offset + y - l.bodyTop
		for _, b := range t.doc.Blocks {
			if b.Foldable && row >= b.Start && row < b.End {
				return pointerHand
			}
		}
	}
	return pointerText
}

// sidebarPointer applies pi-goui's sidebar rules: the project selector, open
// session cards (including their close button), history rows, "+ New
// session", and a plan step exactly while its detail would show.
func (m *Model) sidebarPointer(x, y int) string {
	if !m.inSideContent(x) {
		return pointerText
	}
	ctx, _ := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	if y == layout.UsageRow {
		if m.pointerInteractive() && m.footerTarget(x, y) != "" {
			return pointerHand
		}
		return pointerText
	}
	if !m.dialogPending() && (y == layout.ProjectRow || (y == layout.ProjectRow+1 && ctx.ProjectCwd != "")) {
		return pointerHand
	}
	open := y >= layout.OpenStart && y < layout.OpenStart+layout.OpenCount*render.SidebarSessionRows
	history := y >= layout.HistoryStart && y < layout.HistoryStart+layout.HistoryCount*render.SidebarHistoryRows
	if (open || history) && y < m.height-1 {
		return pointerHand
	}
	if layout.NewRow >= 0 && y == layout.NewRow {
		return pointerHand
	}
	if m.planHoverIndex(ctx, layout, x, y) >= 0 {
		return pointerHand
	}
	return pointerText
}
