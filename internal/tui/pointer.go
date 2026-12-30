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
	if x < 0 || x >= m.width || y < 0 || y >= m.height {
		return pointerText
	}
	if m.top() == nil && m.form != nil {
		return targetPointer(!m.form.busy && m.formActionAt(m.formBox(), x, y) != "")
	}
	if m.top() == nil && m.picker != nil {
		// Rows, ⋯ and its actions (rename, pin, delete) and "+ Add".
		b := m.pickerBox()
		if b.actionsOnly {
			return targetPointer(b.moreActionAt(m.picker.more, x, y) >= 0)
		}
		return targetPointer(b.contains(x, y))
	}
	// The model panel and its open dropdown.
	if m.footerPointer(m.cur, x-m.lay.mainX, y) {
		return pointerHand
	}
	// A divider being dragged keeps its shape off the column.
	if m.resizing() {
		return pointerResize
	}
	l := m.lay
	if p := m.top(); p != nil {
		if p.tag == sidebarGroupingTag {
			g := l.popup
			row := y - g.y - g.optionY
			return targetPointer(g.contains(x, y) && g.inOptionColumn(x) && row >= 0 && row < g.rows)
		}
		if l.popup.screen {
			return targetPointer(l.popup.contains(x, y) || p.tag == "daemon" && m.daemonHit(x, y))
		}
		g, mx := l.popup, x-l.mainX
		if len(g.settingTabs) > 0 && g.contains(mx, y) {
			if g.editable && mx-g.x >= g.editX && mx-g.x < g.editX+g.editW && y-g.y >= g.editY && y-g.y < g.editY+g.editRows {
				return pointerText
			}
			if group, entry := g.settingNavAt(mx, y); group != "" || entry != nil {
				return pointerHand
			}
			if g.inSettingPreview(mx) {
				row := y - g.y - g.optionY
				return targetPointer(row >= 0 && row < len(g.pluginRows) && g.pluginRows[row].value != "")
			}
			return targetPointer(g.optionAt(mx, y) >= 0)
		}
		return targetPointer(g.contains(mx, y))
	}
	if _, ok := m.resizeEdge(x, y); ok {
		return pointerResize
	}
	if box, ok := m.sidebarTooltipBox(); ok && box.contains(x, y) {
		archive, remove := box.actions()
		return targetPointer(archive.contains(x, y) || remove.contains(x, y))
	}
	if _, ok := m.pluginButtonAt(x, y); ok {
		return pointerHand
	}
	if l.fullSide || m.inSide(x) {
		return m.sidebarPointer(x, y)
	}
	mx := x - l.mainX
	// The tool inspector: its buttons and, in a recording, its blocks.
	if m.inspectorContains(x, y) {
		return targetPointer(m.inspectorPointer(x, y))
	}
	if g := l.summary; m.summary != nil && g.contains(mx, y) {
		_, _, ok := m.summary.popup.panel.controlAt(g, mx-g.x, y-g.y)
		return targetPointer(ok)
	}
	switch {
	case m.askHit(mx, y):
		return pointerHand
	case l.draftProject.contains(mx, y), l.draftWorktree.contains(mx, y),
		l.sideToggle.contains(mx, y), l.sessionActions.contains(mx, y), l.contextStat.contains(mx, y),
		l.gitStat.contains(mx, y), l.summaryStat.contains(mx, y), l.parentSession.contains(mx, y):
		return pointerHand
	case l.model.contains(mx, y) && !m.cur.meta().ReadOnly:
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
	// Files and links: no disk access while hovering, so every target shows
	// the hand; a click opens the file or copies a missing one.
	if _, ok := m.transcriptTargetAt(x, y); ok {
		return pointerHand
	}
	_, fold := m.transcriptFold(y)
	return targetPointer(fold)
}

func (m *Model) daemonHit(x, y int) bool {
	start, inner := m.sideContent()
	return y == 0 && x >= start && x < start+render.SidebarSearchStart(inner)
}

func (m *Model) sidebarPointer(x, y int) string {
	ctx, s, l := m.sidebarLayout(m.height)
	if y == l.UsageRow {
		return targetPointer(m.footerTargetIn(ctx, l, x, y) != "")
	}
	choice, _ := m.sideHit(s, l, x, y)
	return targetPointer(choice >= 0)
}
