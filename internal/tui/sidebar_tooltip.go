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
	archiveLabel        string
	deleteLabel         string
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

func (b sidebarTooltip) actions() (archive, remove hitRect) {
	if b.entry == nil || (b.entry.sum.File == "" && b.entry.sum.LogicalID == "") {
		return
	}
	dx, dy, dw := b.deleteRect()
	remove = hitRect{x: dx, y: dy, w: dw}
	if w := ansi.StringWidth(b.archiveLabel); w > 0 && dx-w-1 > b.x {
		archive = hitRect{x: dx - w - 1, y: dy, w: w}
	}
	return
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
	// A parked workspace's logical rows belong to its daemon, not the active chat.
	if e.sum.LogicalID != "" && (m.workspace != nil || m.logical) {
		box.archiveLabel = m.tr(" Archive ", " 归档 ")
	}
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
	overlay(rows, box.rows, box.x, box.y, m.width)
	if box.contains(s.pointerX, s.pointerY) {
		draw := func(r hitRect, label string) {
			if r.w == 0 || !nearButton(r.x, r.y, r.w, s.pointerX, s.pointerY) {
				return
			}
			// pi-goui's inspector button colours: muted, text while pointed at.
			color := render.Variant(r.contains(s.pointerX, s.pointerY), m.opts.Theme.Text, m.opts.Theme.Muted)
			overlay(rows, []string{paint(label, color)}, r.x, r.y, m.width)
		}
		archive, remove := box.actions()
		draw(archive, box.archiveLabel)
		draw(remove, box.deleteLabel)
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
	archive, remove := box.actions()
	if archive.contains(x, y) || remove.contains(x, y) {
		m.side.tooltip = nil
		return m.editRecent(*box.entry, render.Variant(archive.contains(x, y), m.askArchive, m.askDelete)), true
	}
	return nil, true
}
