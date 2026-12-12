package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Ported from pi-goui internal/core/ui/sidebar_tooltip.go: hovering a RECENTS
// row shows its full title and time; hovering a Todo step shows its wrapped
// goal and status (scrollable with the wheel). Coordinates are screen cells.

type sidebarTooltip struct {
	x, y, width, height int
	rows                []string
	entry               *sideEntry
	plan                *planTooltip
	deleteLabel         string // the RECENTS delete button in the UI language
}

// planTooltip keeps the wrapped goal while the pointer moves into the pane.
type planTooltip struct {
	tab               int
	index, width      int
	step              view.PlanStep
	lines             []string
	offset, maxOffset int
}

// recentDeleteLabel is the delete button of a RECENTS tooltip.
func (m *Model) recentDeleteLabel() string { return m.tr(" Delete ", " 删除 ") }

func (b sidebarTooltip) contains(x, y int) bool {
	return x >= b.x && x < b.x+b.width && y >= b.y && y < b.y+b.height
}

func (b sidebarTooltip) deleteRect() (x, y, w int) {
	w = ansi.StringWidth(b.deleteLabel)
	return b.x + b.width - 1 - w, b.y + 1, w
}

func nearButton(bx, by, bw, x, y int) bool {
	return x >= bx-2 && x < bx+bw+2 && y >= by-1 && y <= by+1
}

// trackPointer records a pointer motion and keeps a tooltip while the
// pointer travels from its row into the floating pane.
func (m *Model) trackPointer(x, y int) {
	s := &m.side
	if s.pointerKnown && m.inSideContent(s.pointerX) && !m.inSideContent(x) {
		if box, ok := m.sidebarTooltipBox(); ok && box.plan != nil && box.contains(x, y) {
			s.tooltip = &box
		}
	}
	s.pointerKnown, s.pointerX, s.pointerY = true, x, y
	if m.inSideContent(x) || (s.tooltip != nil && s.tooltip.contains(x, y)) {
		if box, ok := m.sidebarTooltipBox(); ok {
			s.tooltip = &box
			return
		}
	}
	s.tooltip = nil
}

// planHoverIndex resolves the hovered step without wrapping text.
func (m *Model) planHoverIndex(ctx render.SidebarContext, layout render.SidebarLayout, x, y int) int {
	if layout.TodoCount == 0 || !m.pointerInteractive() {
		return -1
	}
	index := layout.TodoOffset + y - layout.TodoStart
	tip := m.side.tooltip
	if tip != nil && tip.plan != nil && tip.contains(x, y) {
		p := tip.plan
		index = p.index
		if p.tab != m.cur.id || index < layout.TodoOffset || index >= layout.TodoOffset+layout.TodoCount || p.step != ctx.Todo[index] {
			return -1
		}
	} else if !m.inSideContent(x) || y < layout.TodoStart || y >= layout.TodoStart+layout.TodoCount {
		return -1
	}
	return index
}

// sidebarTooltipBox computes the tooltip for the current pointer, if any.
func (m *Model) sidebarTooltipBox() (sidebarTooltip, bool) {
	if !m.pointerInteractive() || m.lay.sideW <= 0 || m.lay.fullSide || !m.side.pointerKnown {
		return sidebarTooltip{}, false
	}
	s := m.side
	inside := s.tooltip != nil && s.tooltip.contains(s.pointerX, s.pointerY)
	if inside && s.tooltip.plan == nil {
		return *s.tooltip, true
	}
	if !inside && !m.inSideContent(s.pointerX) {
		return sidebarTooltip{}, false
	}
	ctx, entries := m.sidebarContext(m.height)
	layout := render.SidebarGeometry(m.height, ctx)
	if row := s.pointerY - layout.TodoStart; inside || (row >= 0 && row < layout.TodoCount) {
		index := ctx.TodoHovered - 1
		if index < 0 {
			return sidebarTooltip{}, false
		}
		box, ok := m.planTooltipBox(layout.TodoStart+index-layout.TodoOffset, index, ctx.Todo[index])
		return box, ok && (!inside || box.contains(s.pointerX, s.pointerY))
	}
	index := -1
	for i, hovered := range ctx.HistoryHovered {
		if hovered {
			index = i
			break
		}
	}
	if index < 0 || index >= len(entries) {
		return sidebarTooltip{}, false
	}
	e := entries[index]
	stamp := "—"
	if e.sum.Modified > 0 {
		stamp = time.UnixMilli(e.sum.Modified).Local().Format("2006-01-02 15:04:05")
	}
	itemY := layout.HistoryStart + (index-layout.HistoryOffset)*render.SidebarHistoryRows
	box, ok := m.detailTooltip(itemY, line(e.name), stamp)
	box.entry = &e
	return box, ok
}

func (m *Model) detailTooltip(itemY int, title, detail string) (sidebarTooltip, bool) {
	width := min(40, m.lay.sideW-2)
	if width < 12 {
		return sidebarTooltip{}, false
	}
	inner := width - 4
	titleRows := strings.Split(ansi.Hardwrap(title, inner, false), "\n")
	detailRows := strings.Split(ansi.Hardwrap(detail, inner, false), "\n")
	maxTitleRows := m.height - 2 - len(detailRows) - 3 // frame and blank separator
	if maxTitleRows < 1 {
		return sidebarTooltip{}, false
	}
	if len(titleRows) > maxTitleRows {
		titleRows = titleRows[:maxTitleRows]
		titleRows[maxTitleRows-1] = ansi.Truncate(titleRows[maxTitleRows-1], inner-1, "") + "…"
	}
	return m.detailFrame(itemY, width, titleRows, detailRows), true
}

func (m *Model) planTooltipBox(itemY, index int, step view.PlanStep) (sidebarTooltip, bool) {
	width := min(40, m.lay.sideW-2)
	capacity := m.height - 6 // margins, frame, spacer and one status line
	if width < 12 || capacity < 1 {
		return sidebarTooltip{}, false
	}
	p := planTooltip{tab: m.cur.id, index: index, width: width, step: step}
	if old := m.side.tooltip; old != nil && old.plan != nil {
		if o := old.plan; o.tab == p.tab && o.index == index && o.step == step && o.width == width {
			p = *o
		}
	}
	if p.lines == nil {
		p.lines = strings.Split(ansi.Hardwrap(render.Clean(step.Goal), width-4, true), "\n")
	}
	p.maxOffset = max(0, len(p.lines)-capacity)
	p.offset = min(p.offset, p.maxOffset)
	status := line(step.Status)
	if p.maxOffset > 0 {
		status = "↕ " + status
	}
	box := m.detailFrame(itemY, width, p.lines[p.offset:min(len(p.lines), p.offset+capacity)], []string{status})
	box.plan = &p
	return box, true
}

func (m *Model) detailFrame(itemY, width int, titleRows, detailRows []string) sidebarTooltip {
	rows := render.SidebarDetailFrame(titleRows, detailRows, width, m.opts.Theme)
	x := max(0, m.sideX()-width+3)
	if m.sideLeft() {
		x = m.lay.sideW - 3
	}
	return sidebarTooltip{x: x, y: min(max(1, itemY-1), m.height-1-len(rows)), width: width, height: len(rows), rows: rows, deleteLabel: m.recentDeleteLabel()}
}

// overlayTooltip draws the tooltip over the composed screen rows.
func (m *Model) overlayTooltip(rows []string) sidebarTooltip {
	box, ok := m.sidebarTooltipBox()
	if !ok {
		return sidebarTooltip{}
	}
	s := m.side
	dx, dy, dw := box.deleteRect()
	showDelete := box.entry != nil && (box.entry.sum.File != "" || box.entry.sum.LogicalID != "") && box.contains(s.pointerX, s.pointerY) && nearButton(dx, dy, dw, s.pointerX, s.pointerY)
	// pi-goui's inspector button colours: muted, text while pointed at.
	color := m.opts.Theme.Muted
	if s.pointerY == dy && s.pointerX >= dx && s.pointerX < dx+dw {
		color = m.opts.Theme.Text
	}
	for i, l := range box.rows {
		if box.y+i == dy && showDelete {
			at := dx - box.x
			l = backdrop(l, 0, at) + paint(box.deleteLabel, color) + backdrop(l, at+dw, box.width)
		}
		y := box.y + i
		if y < 0 || y >= len(rows) {
			continue
		}
		rows[y] = backdrop(rows[y], 0, box.x) + l + backdrop(rows[y], box.x+box.width, m.width)
	}
	return box
}

// tooltipClick handles a click while a tooltip is shown; handled reports
// whether the click landed inside it (clicks there never reach the sidebar).
func (m *Model) tooltipClick(x, y int) (tea.Cmd, bool) {
	box, ok := m.sidebarTooltipBox()
	if !ok || !box.contains(x, y) {
		return nil, false
	}
	dx, dy, dw := box.deleteRect()
	if box.entry != nil && (box.entry.sum.File != "" || box.entry.sum.LogicalID != "") && y == dy && x >= dx && x < dx+dw {
		m.side.tooltip = nil
		e := box.entry
		return m.askDelete(target{nativeDelete: e.sum.NativeDelete, deleteAll: e.sum.DeleteAll, logicalID: e.sum.LogicalID, session: e.session, file: e.sum.File, title: e.name}), true
	}
	return nil, true
}

// tooltipWheel scrolls a plan step's detail; ok reports it was handled.
func (m *Model) tooltipWheel(x, y, delta int) bool {
	box, ok := m.sidebarTooltipBox()
	if !ok || box.plan == nil || !box.contains(x, y) {
		return false
	}
	p := box.plan
	p.offset = min(max(0, p.offset+delta), p.maxOffset)
	m.side.tooltip = &box
	m.side.pointerX, m.side.pointerY = x, y
	return true
}
