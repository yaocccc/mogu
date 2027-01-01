package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Hovering a session row shows its full title and time.
// Coordinates are screen cells.

type sidebarTooltip struct {
	x, y, width, height int
	rows                []string
	item                *sideItem
	archiveLabel        string
	deleteLabel         string
}

// recentDeleteLabel is the delete button of a session tooltip.
func (m *Model) recentDeleteLabel() string { return m.tr("Delete", "删除") }

func (b sidebarTooltip) contains(x, y int) bool {
	return x >= b.x && x < b.x+b.width && y >= b.y && y < b.y+b.height
}

func (b sidebarTooltip) deleteRect() (x, y, w int) {
	w = ansi.StringWidth(b.deleteLabel)
	return b.x + b.width - 2 - w, b.y + 1, w
}

func (b sidebarTooltip) actions() (archive, remove hitRect) {
	if b.item == nil || (b.item.entry.sum.File == "" && b.item.entry.sum.LogicalID == "") {
		return
	}
	dx, dy, dw := b.deleteRect()
	remove = hitRect{x: dx, y: dy, w: dw}
	if w := ansi.StringWidth(b.archiveLabel); w > 0 && dx-w-1 >= b.x+2 {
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
	_, choices, layout := m.sidebarLayout(m.height)
	choice, _ := m.sideHit(choices, layout, s.pointerX, s.pointerY)
	if choice < sideList {
		return sidebarTooltip{}, false
	}
	item := choices.items[choice-sideList]
	if item.row.Kind != "" || item.hidden || item.scope != m.sidebarScope() && item.scope != &m.daemonScope {
		return sidebarTooltip{}, false
	}
	entry := item.entry
	detail := "—"
	if entry.sum.Modified > 0 {
		detail = time.UnixMilli(entry.sum.Modified).Local().Format("2006-01-02 15:04:05")
	}
	if entry.backend != "" {
		label := line(item.scope.backendIdentity(entry.backend).Name)
		if label == "" && item.tab != nil {
			if item.scope == &m.daemonScope {
				label = m.cardBackendLabel(item.tab, entry.backend)
			} else {
				label = item.scope.cards[item.tab].backendLabel
			}
		}
		if label == "" {
			label = entry.backend
		}
		if item.row.Short != "" {
			label += " · " + item.row.Short
		}
		detail += "\n" + label
	}
	if item.activity.WaitingChild != "" {
		detail += m.tr("\n→ Open waiting subagent", "\n→ 打开待处理的子会话")
	}
	itemY := s.pointerY
	width := min(40, m.lay.sideW-2)
	if width < 12 {
		return sidebarTooltip{}, false
	}
	box := sidebarTooltip{
		x:     m.lay.sideW - 3,
		width: width, item: &item, deleteLabel: m.recentDeleteLabel(),
	}
	// A parked workspace's logical rows belong to its daemon, not the active chat.
	if entry.sum.LogicalID != "" {
		box.archiveLabel = m.tr("Archive", "归档")
	}
	// Reserve the actions even while hidden. Only the first title line is
	// narrower, and moving the pointer cannot cover text or move the frame.
	inner := width - 4
	firstWidth := inner
	if a, d := box.actions(); d.w > 0 {
		firstWidth = max(0, render.Variant(a.w > 0, a.x, d.x)-box.x-3)
	}
	title := line(item.row.Name)
	first := ansi.Truncate(title, firstWidth, "")
	titleRows := []string{first}
	if rest := strings.TrimSpace(strings.TrimPrefix(title, first)); rest != "" {
		titleRows = append(titleRows, strings.Split(ansi.Hardwrap(rest, inner, false), "\n")...)
	}
	detailRows := strings.Split(ansi.Hardwrap(detail, inner, false), "\n")
	maxTitleRows := m.height - 2 - len(detailRows) - 3 // frame and blank separator
	if maxTitleRows < 1 {
		return sidebarTooltip{}, false
	}
	if len(titleRows) > maxTitleRows {
		titleRows = titleRows[:maxTitleRows]
		lastWidth := render.Variant(maxTitleRows == 1, firstWidth, inner)
		titleRows[maxTitleRows-1] = ansi.Truncate(titleRows[maxTitleRows-1]+"…", lastWidth, "…")
	}
	box.rows = render.SidebarDetailFrame(titleRows, detailRows, width, m.opts.Theme)
	box.height = len(box.rows)
	box.y = min(max(1, itemY-1), m.height-1-box.height)
	return box, true
}

// overlayTooltip draws the tooltip over the composed screen rows.
func (m *Model) overlayTooltip(rows []string) sidebarTooltip {
	box, ok := m.sidebarTooltipBox()
	if !ok {
		return sidebarTooltip{}
	}
	s := m.side
	overlay(rows, box.rows, box.x, box.y, m.width)
	archive, remove := box.actions()
	if !box.contains(s.pointerX, s.pointerY) || remove.w == 0 {
		return box
	}
	// Paint the pair together so the title never shows through the gap.
	// Only the label cells belong to the corresponding click target.
	left := render.Variant(archive.w > 0, archive.x, remove.x)
	if nearButton(left, remove.y, remove.x+remove.w-left, s.pointerX, s.pointerY) {
		label := func(r hitRect, text string) string {
			return paint(text, render.Variant(r.contains(s.pointerX, s.pointerY), m.opts.Theme.Text, m.opts.Theme.Muted))
		}
		line := label(remove, box.deleteLabel)
		if archive.w > 0 {
			line = label(archive, box.archiveLabel) + " " + line
		}
		overlay(rows, []string{" " + line + " "}, left-1, remove.y, m.width)
	}
	return box
}

func (s *sideState) validateTooltip(choices sideChoices) {
	if tip := s.tooltip; tip != nil && choices.tooltipTarget(tip.item) == nil {
		s.tooltip = nil
	}
}

// A waiting child can keep a row with the same identity after its parent
// was archived. That placeholder is not a target for session management.
func (s sideChoices) tooltipTarget(item *sideItem) *sideItem {
	for n := range s.items {
		i := &s.items[n]
		if item.same(*i) {
			if i.hidden {
				return nil
			}
			return i
		}
	}
	return nil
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
		// The list may have regrouped while the pointer crossed the tooltip.
		if i := m.sideChoices().tooltipTarget(box.item); i != nil {
			return m.editSide(*i, render.Variant(archive.contains(x, y), m.askArchive, m.askDelete)), true
		}
		return nil, true
	}
	return nil, true
}
