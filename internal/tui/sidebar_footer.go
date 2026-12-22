package tui

import (
	"cmp"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// The sidebar footer row: the daemon selector on the left and built-in
// quota meters and settings on the right. Its cells come from
// render.SidebarFooterCellsFor so hit tests match the drawing.

const (
	footerDaemon   = "daemon"
	footerUsage    = "usage"
	footerSettings = "settings"
)

// footerTarget names the footer button under screen cell (x, y), or "".
// Gaps between the buttons are not targets.
func (m *Model) footerTarget(x, y int) string {
	if y != m.height-1 || m.lay.sideW <= 0 || !m.inSideContent(x) {
		return ""
	}
	ctx, _, layout := m.sidebarLayout(m.height)
	return m.footerTargetIn(ctx, layout, x, y)
}

func (m *Model) footerTargetIn(ctx render.SidebarContext, layout render.SidebarLayout, x, y int) string {
	if y != m.height-1 || m.lay.sideW <= 0 || !m.inSideContent(x) || y != layout.UsageRow {
		return ""
	}
	start, inner := m.sideContent()
	cells := render.SidebarFooterCellsFor(inner, ctx)
	switch cx := x - start; {
	case cells.Daemon.Contains(cx):
		return footerDaemon
	case cells.Settings.Contains(cx):
		return footerSettings
	case cells.Usage.Contains(cx):
		if f := m.pluginFooter(); f != nil && f.Popover != "none" {
			return footerUsage
		}
	}
	return ""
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
	_, _, layout := m.sidebarLayout(m.height)
	footer := layout.UsageRow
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

// pluginFooter follows the daemon being browsed in the sidebar.
func (m *Model) pluginFooter() *view.PluginFooter {
	ws := m.sidebarScope()
	if m.workspace == nil && m.conn == nil {
		return nil
	}
	if f := ws.info.PluginFooter; f != nil && (len(f.Meters) > 0 || len(f.Details) > 0) {
		return f
	}
	return nil
}

// footerDetails are the footer's hover-only rows, on the browsed daemon's clock.
func (m *Model) footerDetails() []render.PlanDetail {
	f := m.pluginFooter()
	if f == nil {
		return nil
	}
	return render.PluginDetails(f.Details, time.Now().Add(m.sidebarScope().skew))
}

// footerMeters maps the quota footer to render data: the title in the UI
// language, and countdowns on the browsed daemon's clock.
func (m *Model) footerMeters() (string, []render.PlanQuota) {
	f := m.pluginFooter()
	if f == nil {
		return "", nil
	}
	now := time.Now().Add(m.sidebarScope().skew)
	return m.tr(f.Title, cmp.Or(f.TitleZh, f.Title)), render.PluginMeters(f.Meters, now)
}

// usageRowAt excludes the daemon selector and non-interactive summaries.
func (m *Model) usageRowAt(x, y int) bool {
	return y == m.height-1 && m.pointerInteractive() && m.footerTarget(x, y) == footerUsage
}

// usagePopup is also used to mask sidebar buttons under the footer detail.
func (m *Model) usagePopup() (rows []string, x, y int, ok bool) {
	h := &m.usageHover
	if !h.shown || h.target.footer == nil || !m.usageValid() {
		return nil, 0, 0, false
	}
	title, meters := m.footerMeters()
	rows, h.top = render.PlanUsageFrameIn(title, meters, m.lay.sideW-1, h.y, h.top, m.opts.Theme, m.footerDetails()...)
	x = m.sideX()
	if !m.sideLeft() {
		x++
	}
	return rows, x, h.y - len(rows), len(rows) > 0
}
