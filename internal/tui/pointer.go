package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// OSC 22 asks the terminal for a pointer over click targets and a text
// cursor elsewhere.
// Terminals without OSC 22 ignore the sequence and keep their usual cursor.
// The rules mirror the click handlers (mouse.go, sidebar.go, projects.go,
// sidebar_tooltip.go) and the plugin meter row that opens details on hover.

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
// the terminal is never left showing a hand.
func (m *Model) quit() tea.Cmd {
	m.quitting = true // no later shape may race past the reset
	if m.pointerShape == "" || m.pointerShape == pointerDefault {
		return tea.Quit
	}
	m.pointerShape = pointerDefault
	return tea.Sequence(tea.Raw(ansi.SetPointerShape(pointerDefault)), tea.Quit)
}

func targetPointer(active bool) string { return render.Variant(active, pointerHand, pointerText) }

// pointerShapeAt is the shape for screen cell (x, y), in the precedence of
// the global toast followed by the pane targets in click().
func (m *Model) pointerShapeAt(x, y int) string {
	if m.toastAt(x, y) {
		return pointerHand
	}
	if m.preview != nil || x < 0 || x >= m.width || y < 0 || y >= m.height {
		return pointerText
	}
	if m.top() == nil && m.form != nil {
		return targetPointer(m.formActionAt(m.formBox(), x, y) != "")
	}
	if m.top() == nil && m.picker != nil {
		// Rows, ⋯ and its actions (rename, pin, delete) and "+ Add".
		return targetPointer(m.pickerBox().contains(x, y))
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
	if box, ok := m.sidebarTooltipBox(); ok && box.contains(x, y) {
		archive, remove := box.actions()
		return targetPointer(archive.contains(x, y) || remove.contains(x, y))
	}
	l := m.lay
	if m.top() != nil && l.popup.screen {
		return targetPointer(l.popup.contains(x, y) || m.footerTarget(x, y) == footerDaemon)
	}
	if _, ok := m.pluginButtonAt(x, y); ok {
		return pointerHand
	}
	if l.fullSide || m.inSide(x) {
		return m.sidebarPointer(x, y)
	}
	mx := x - l.mainX
	if m.top() != nil {
		return targetPointer(l.popup.contains(mx, y))
	}
	// The tool inspector: its buttons and, in a recording, its blocks.
	if m.inspectorContains(x, y) {
		return targetPointer(m.inspectorPointer(x, y))
	}
	if g := l.summary; m.summary != nil && g.contains(mx, y) {
		if l.summaryPin.contains(mx, y) {
			return pointerHand
		}
		_, _, ok := m.summary.popup.panel.controlAt(g, mx-g.x, y-g.y)
		return targetPointer(ok)
	}
	switch {
	case m.askHit(mx, y):
		return pointerHand
	case l.draftProject.contains(mx, y), l.sideToggle.contains(mx, y), l.sessionActions.contains(mx, y),
		l.contextStat.contains(mx, y), l.gitStat.contains(mx, y), l.summaryStat.contains(mx, y):
		return pointerHand
	case l.model.contains(mx, y) && (!m.current().meta().ReadOnly || m.canSelectUnbound(m.current())):
		return pointerHand
	case l.latest.contains(mx, y):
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
	if _, ok := m.attachmentAt(x, y); ok {
		return targetPointer(m.canPreviewImage(x, y, false))
	}
	// Files and links: no disk access while hovering, so every target shows
	// the hand; a click previews an image or opens the file, and copies a
	// missing one.
	if _, ok := m.transcriptTargetAt(x, y); ok {
		return pointerHand
	}
	if t := m.current(); m.showDashboard(t) {
		// Show the tooltip for the hovered heatmap day.
		_, ok := m.activityHoverAt(t, mx, y)
		return targetPointer(ok)
	}
	_, fold := m.transcriptFold(y)
	return targetPointer(fold)
}

// sidebarPointer shows a hand over the project selector, open
// session cards (including their close button), history rows and "+ New session".
func (m *Model) sidebarPointer(x, y int) string {
	ctx, _ := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	if !m.inSidebarRow(layout, x, y) {
		return pointerText
	}
	if y == layout.UsageRow {
		return targetPointer(m.pointerInteractive() && m.footerTarget(x, y) != "")
	}
	if y >= 0 && y == layout.HistoryActionRow {
		start, width := m.sideContent()
		return targetPointer(render.HistoryActionAt(ctx, width, x-start) != 0)
	}
	if y == layout.ProjectRow || (y == layout.ProjectRow+1 && ctx.ProjectCwd != "") {
		return pointerHand
	}
	open := y >= layout.OpenStart && y < layout.OpenStart+layout.OpenCount*render.SidebarSessionRows
	history := y >= layout.HistoryStart && y < layout.HistoryStart+layout.HistoryCount*render.SidebarHistoryRows
	return targetPointer((open || history) && y < m.height-1 || layout.NewHit(y) || layout.HomeHit(y) || y >= 0 && y == layout.HistoryHeader)
}
