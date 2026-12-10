package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// The sidebar footer row: the daemon selector on the left and plan usage
// after it. Its cells come from
// render.SidebarFooterGeometry so hit tests match the drawing.

const (
	footerDaemon = "daemon"
	footerUsage  = "usage"
)

// footerTarget names the footer button under screen cell (x, y), or "".
// Gaps between the buttons are not targets.
func (m *Model) footerTarget(x, y int) string {
	if y != m.height-1 || m.lay.sideW <= 0 || !m.inSideContent(x) {
		return ""
	}
	ctx, _ := m.sidebarContext(m.height)
	if y != render.SidebarGeometry(m.height, ctx).UsageRow {
		return ""
	}
	start, inner := m.sideContent()
	cells := render.SidebarFooterGeometry(inner, ctx.Usage, ctx.DaemonName)
	switch cx := x - start; {
	case cells.Daemon.Contains(cx):
		return footerDaemon
	case cells.Usage.Contains(cx):
		return footerUsage
	}
	return ""
}

// footerButtonClick acts on a footer button; it reports false off the buttons. A
// pending extension dialog is never covered by a footer popup.
func (m *Model) footerButtonClick(x, y int) (tea.Cmd, bool) {
	switch m.footerTarget(x, y) {
	case footerDaemon:
		if !m.dialogPending() {
			m.openDaemonMenu()
		}
		return nil, true
	}
	return nil, false
}

// anchoredPopup reports whether the top popup is the daemon menu drawn above
// the visible sidebar's footer, like the web client's bottom-left switcher.
// Without a visible sidebar (narrow terminals) it is an ordinary popup.
func (m *Model) anchoredPopup() bool {
	p := m.top()
	return p != nil && p.tag == "daemon" && m.lay.sideW > 0 && !m.lay.fullSide
}

// overlayAnchoredPopup draws the daemon menu just above the footer row, on
// the selector's side; it may extend past the sidebar but never the screen.
func (m *Model) overlayAnchoredPopup(rows []string) {
	if !m.anchoredPopup() {
		return
	}
	p := m.top()
	m.trackDaemonHover(p)
	ctx, _ := m.sidebarContext(m.height)
	footer := render.SidebarGeometry(m.height, ctx).UsageRow
	if footer < 0 {
		footer = m.height
	}
	// At least the sidebar's width, a little wider when it is narrow.
	box, g := m.renderDaemonMenu(p, min(daemonMenuWidth(max(m.lay.sideW, 34)), m.width), max(1, footer))
	if len(box) == 0 {
		return
	}
	bw := ansi.StringWidth(box[0])
	start, _ := m.sideContent()
	x := start - 1
	if !m.sideLeft() {
		x = m.sideX() + m.lay.sideW - bw
	}
	x = max(0, min(x, m.width-bw))
	y := max(0, footer-len(box))
	overlay(rows, box, x, y, m.width)
	g.x, g.y, g.w, g.h, g.screen = x, y, bw, len(box), true
	m.lay.popup = g
	if st, ok := p.stash.(*daemonMenu); ok {
		st.geom = g
	}
}
