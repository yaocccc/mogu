package tui

import (
	"cmp"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func (m *Model) sidebarButton() string {
	return paint("◫", m.opts.Theme.Text)
}

// Keep the toggle by the divider, borrowing space from the header only
// when the gutter is too narrow. Its hit box is relative to the column.
func (m *Model) headerRow(t *tab, w int) string {
	l := &m.lay
	pad := l.mainX - l.paneX
	if pad >= 3 {
		x := 1 - pad
		if !m.sideLeft() {
			x = l.paneW - pad - 2
		}
		l.sideToggle = hitRect{x: x, w: 1}
		return m.messageHeader(t, w)
	}
	l.sideToggle = hitRect{w: min(3, w)}
	if w == 1 {
		return m.sidebarButton()
	}
	button := fit(" "+m.sidebarButton()+" ", l.sideToggle.w)
	content := m.messageHeader(t, w-l.sideToggle.w)
	if !m.sideLeft() {
		l.sideToggle.x = w - l.sideToggle.w
		return content + button
	}
	l.contextStat.x += l.sideToggle.w
	return button + content
}

// messageHeader fits the title and stats into one row. Keep the compact
// context and branch; sacrifice the path, then counts, then title cells.
func (m *Model) messageHeader(t *tab, w int) string {
	if w <= 0 {
		return ""
	}
	th := m.opts.Theme
	title := line(m.tabName(t))
	path := line(m.displayPath(t.cwd))
	context, detail := m.headerContext(t)
	// Reserve two title cells and a two-cell gap before the stats.
	const branchGap = "   "
	branch := m.branchLabel(t, w-ansi.StringWidth(context)-len(branchGap)-4)
	if branch != "" {
		branch = branchGap + branch
	}
	titleWidth := ansi.StringWidth(title)
	if detail != "" {
		if titleWidth+2+ansi.StringWidth(context+" "+detail+branch) <= w {
			context += " " + detail
		} else {
			path = ""
		}
	}
	context = render.Truncate(context, w, "…")
	right := context + branch
	x := w - ansi.StringWidth(right)
	m.lay.contextStat = hitRect{x: x, w: ansi.StringWidth(context)}
	left := paint(render.Truncate(title, x-2, "…"), th.Text)
	if path != "" && titleWidth+4+ansi.StringWidth(path) <= x {
		left += "  " + paint(path, cmp.Or(th.Dim, th.Muted))
	}
	return fit(left, x) + right
}
