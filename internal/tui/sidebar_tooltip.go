package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Ported from pi-goui internal/core/ui/sidebar_tooltip.go: hovering a RECENTS
// row shows its full title and time. Coordinates are screen cells.

type sidebarTooltip struct {
	x, y, width, height int
	rows                []string
	entry               *sideEntry
	deleteLabel         string // the RECENTS delete button in the UI language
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

// Reveal a button within two cells and one row of its padded label.
func nearButton(bx, by, bw, x, y int) bool {
	return x >= bx-2 && x < bx+bw+2 && y >= by-1 && y <= by+1
}

// trackPointer records a pointer motion and keeps a tooltip while the
// pointer travels from its row into the floating pane.
func (m *Model) trackPointer(x, y int) {
	s := &m.side
	s.pointerKnown, s.pointerX, s.pointerY = true, x, y
	if m.inSideContent(x) || (s.tooltip != nil && s.tooltip.contains(x, y)) {
		if box, ok := m.sidebarTooltipBox(); ok {
			s.tooltip = &box
			return
		}
	}
	s.tooltip = nil
}

// sidebarTooltipBox computes the tooltip for the current pointer, if any.
func (m *Model) sidebarTooltipBox() (sidebarTooltip, bool) {
	if !m.pointerInteractive() || m.lay.sideW <= 0 || m.lay.fullSide || !m.side.pointerKnown {
		return sidebarTooltip{}, false
	}
	s := m.side
	if s.tooltip != nil && s.tooltip.contains(s.pointerX, s.pointerY) {
		return *s.tooltip, true
	}
	if !m.inSideContent(s.pointerX) {
		return sidebarTooltip{}, false
	}
	ctx, choices := m.sidebarContext(m.height)
	entries := choices.recent
	layout := render.SidebarGeometry(m.height, ctx)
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

func (m *Model) detailFrame(itemY, width int, titleRows, detailRows []string) sidebarTooltip {
	rows := render.SidebarDetailFrame(titleRows, detailRows, width, m.opts.Theme)
	x := render.Variant(m.sideLeft(), m.lay.sideW-3, max(0, m.sideX()-width+3))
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
	color := render.Variant(s.pointerY == dy && s.pointerX >= dx && s.pointerX < dx+dw, m.opts.Theme.Text, m.opts.Theme.Muted)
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
		return m.editRecent(*e, false), true
	}
	return nil, true
}
