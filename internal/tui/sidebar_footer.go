package tui

import (
	"math"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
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
// the pointer has rested on it. The quotas belong to the daemon host's
// logins; they arrive through usage.plans and usage.changed only, and an
// older daemon without them simply shows no row.

// The plan-usage row itself never changes on hover; its detail opens once the
// pointer has rested there.
const usageHoverDelay = 200 * time.Millisecond

type usageHoverState struct {
	seq       uint64
	on, shown bool
}
type usageHoverMsg struct{ seq uint64 }

func (m *Model) requestUsage() tea.Cmd {
	return m.call(request{method: proto.MethodUsagePlans}, nil)
}

// usageReady replaces the whole list (response or usage.changed).
func (m *Model) usageReady(v proto.UsagePlans) {
	m.usage = v.Plans
}

// displayQuota maps the wire quotas to render data on the daemon's clock, so
// reset countdowns are right even when the two clocks differ.
func (m *Model) displayQuota() []render.PlanQuota {
	ws := m.sidebarScope()
	if len(ws.usage) == 0 {
		return nil
	}
	now := time.Now().Add(ws.skew)
	var out []render.PlanQuota
	for _, q := range ws.usage {
		p := q.RemainingPercent
		if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
			continue
		}
		plan := render.PlanQuota{Label: q.Label, Short: q.Short, RemainingPercent: *p,
			Credits: q.Credits, UnlimitedCredits: q.UnlimitedCredits, Now: now}
		if q.ResetAt > 0 {
			plan.ResetAt = time.UnixMilli(q.ResetAt)
		}
		out = append(out, plan)
	}
	return out
}

// usageRowAt reports whether screen cell (x, y) is on the plan-usage cells
// of the sidebar footer (not its daemon selector).
func (m *Model) usageRowAt(x, y int) bool {
	return len(m.sidebarScope().usage) > 0 && m.pointerInteractive() && m.footerTarget(x, y) == footerUsage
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
	h.on, h.shown = on, false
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
	rows = render.PlanUsageFrame(m.displayQuota(), m.lay.sideW-1, m.opts.Theme)
	y = s.pointerY - len(rows)
	if y < 0 {
		return nil, 0, 0, false
	}
	// The full-screen sidebar has keyboard focus, so this is the side-by-side
	// layout: on the right the divider is the sidebar's first column.
	x = m.sideX()
	if !m.sideLeft() {
		x++
	}
	return rows, x, y, true
}

func (m *Model) overlayUsagePopup(rows []string) {
	box, x, y, ok := m.usagePopup()
	if ok {
		overlayAtWidth(rows, box, x, y, m.width, ansi.StringWidth(box[0]))
	}
}
