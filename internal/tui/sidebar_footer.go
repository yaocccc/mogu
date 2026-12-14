package tui

import (
	"cmp"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// The sidebar footer row: the daemon selector on the left and a plugin's
// meters (for example plan usage) after it. Its cells come from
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
	cells := render.SidebarFooterCellsFor(inner, ctx)
	switch cx := x - start; {
	case cells.Daemon.Contains(cx):
		return footerDaemon
	case cells.Usage.Contains(cx):
		return footerUsage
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

// Plan usage follows pi-goui internal/core/ui/sidebar_usage.go: a status row
// pinned to the sidebar's last row and a framed detail that opens upward once
// the pointer has rested on it. Only a plugin footer provides this row.

// The plugin meter row itself never changes on hover; its detail opens once the
// pointer has rested there.
const usageHoverDelay = 200 * time.Millisecond

type usageHoverState struct {
	seq       uint64
	on, shown bool
	top       int // first detail row shown when the frame overflows
}
type usageHoverMsg struct{ seq uint64 }

// pluginFooter follows the daemon being browsed in the sidebar.
func (m *Model) pluginFooter() *view.PluginFooter {
	ws := m.sidebarScope()
	if (m.workspace == nil && m.conn == nil) || !slices.Contains(ws.info.Features, proto.FeaturePlugins) {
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

// footerMeters maps the plugin footer to render data: the title in the UI
// language, and countdowns on the browsed daemon's clock.
func (m *Model) footerMeters() (string, []render.PlanQuota) {
	f := m.pluginFooter()
	if f == nil {
		return "", nil
	}
	now := time.Now().Add(m.sidebarScope().skew)
	return m.tr(f.Title, cmp.Or(f.TitleZh, f.Title)), render.PluginMeters(f.Meters, now)
}

// usageRowAt reports whether screen cell (x, y) is on the plugin meter cells
// of the sidebar footer (not its daemon selector).
func (m *Model) usageRowAt(x, y int) bool {
	return m.pluginFooter() != nil && m.pointerInteractive() && m.footerTarget(x, y) == footerUsage
}

// trackUsageHover restarts the delay whenever the pointer enters or leaves the
// row, so a stale timer can never open the detail.
func (m *Model) trackUsageHover(x, y int) tea.Cmd {
	h := &m.usageHover
	on := m.usageRowAt(x, y)
	if on == h.on {
		return nil
	}
	h.seq++
	h.on, h.shown, h.top = on, false, 0
	if !on {
		return nil
	}
	seq := h.seq
	return tea.Tick(usageHoverDelay, func(time.Time) tea.Msg { return usageHoverMsg{seq} })
}

func (m *Model) receiveUsageHover(v usageHoverMsg) {
	if h := &m.usageHover; v.seq == h.seq && h.on {
		h.shown = true
	}
}

// usagePopup is the framed detail and its screen position: it opens upward
// from the row and covers the sidebar's columns except its divider.
func (m *Model) usagePopup() (rows []string, x, y int, ok bool) {
	s := m.side
	if !m.usageHover.shown || !s.pointerKnown || !m.usageRowAt(s.pointerX, s.pointerY) {
		return nil, 0, 0, false
	}
	title, meters := m.footerMeters()
	// Above the pointer's row; a taller detail scrolls with the wheel.
	rows, m.usageHover.top = render.PlanUsageFrameIn(title, meters, m.lay.sideW-1, s.pointerY,
		m.usageHover.top, m.opts.Theme, m.footerDetails()...)
	if len(rows) == 0 {
		return nil, 0, 0, false
	}
	y = s.pointerY - len(rows)
	// The full-screen sidebar has keyboard focus, so this is the side-by-side
	// layout: on the right the divider is the sidebar's first column.
	x = m.sideX()
	if !m.sideLeft() {
		x++
	}
	return rows, x, y, true
}

// scrollUsagePopup moves an open detail by delta rows while the pointer
// rests on the footer target; false when no detail is open there.
func (m *Model) scrollUsagePopup(delta int) bool {
	if !m.usageHover.shown || !m.usageRowAt(m.side.pointerX, m.side.pointerY) {
		return false
	}
	m.usageHover.top = max(0, m.usageHover.top+delta)
	m.usagePopup() // clamps top to the rows that exist
	return true
}

func (m *Model) overlayUsagePopup(rows []string) {
	box, x, y, ok := m.usagePopup()
	if ok {
		overlayAtWidth(rows, box, x, y, m.width, ansi.StringWidth(box[0]))
	}
}
