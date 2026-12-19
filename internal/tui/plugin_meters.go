package tui

import (
	"cmp"
	"reflect"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

const usageHoverDelay = 200 * time.Millisecond

type usageHoverMsg struct{ seq uint64 }

// Keep the immutable group, not just its position: a refresh can put another
// plugin under the same cell while a timer or a pinned detail is live.
type usageTarget struct {
	gen    uint64
	tabID  int
	scope  string
	footer *view.PluginFooter
	meter  *render.DashboardMeter
	offset int
}

func (t usageTarget) popover() string {
	if t.footer != nil {
		return t.footer.Popover
	}
	return t.meter.Card.Popover
}

type usageHoverState struct {
	seq               uint64
	on, shown, pinned bool
	target            usageTarget
	x, y, top         int // trigger cell and scroll offset
	box               popupGeom
}

func (m *Model) usageAt(x, y int) (usageTarget, bool) {
	l, d := &m.lay, &m.dash
	if y != m.height-1 && len(d.doc.Meters) == 0 {
		return usageTarget{}, false
	}
	if !m.pointerInteractive() || !m.pluginPointerActive() || m.cur == nil || m.footerVisible(m.cur) || m.sel.dragging {
		return usageTarget{}, false
	}
	target := usageTarget{gen: m.generation, tabID: m.cur.id}
	if m.usageRowAt(x, y) {
		target.scope, target.footer = m.sidebarScope().key, m.pluginFooter()
		return target, target.footer != nil
	}
	if s := m.side.tooltip; s != nil && s.contains(x, y) {
		return usageTarget{}, false
	}
	x -= l.mainX
	if !d.built || len(d.doc.Meters) == 0 || d.data == nil || d.docTab != m.cur.id || !m.showDashboard(m.cur) ||
		y < l.bodyTop || y >= l.bodyTop+l.bodyHeight-m.cur.askHeight || l.toast.contains(x, y) || l.activityTip.contains(x, y) {
		return usageTarget{}, false
	}
	target.offset = m.cur.dashOffset
	y += target.offset - l.bodyTop
	for i := range d.doc.Meters {
		r := &d.doc.Meters[i]
		if x < r.X || x >= r.X+r.Width || y < r.Y || y >= r.Y+r.Height {
			continue
		}
		// The next frame may not yet have laid out a replacement snapshot.
		if m.opts.Dashboard.Enabled(config.MeterPrefix+r.Card.ID) && m.registeredWidget("meter", r.Card.ID) &&
			slices.ContainsFunc(d.data.PluginMeters, func(c view.PluginMeterCard) bool { return reflect.DeepEqual(c, r.Card) }) {
			target.meter = r
			return target, true
		}
	}
	return usageTarget{}, false
}

func (m *Model) closeUsage() {
	if m.usageHover.on {
		m.usageHover = usageHoverState{seq: m.usageHover.seq}
	}
}

func (m *Model) usageValid() bool {
	h := &m.usageHover
	if !h.on {
		return false
	}
	if target, ok := m.usageAt(h.x, h.y); !ok || !reflect.DeepEqual(target, h.target) {
		m.closeUsage()
		return false
	}
	return true
}

func (m *Model) trackUsageHover(x, y int) tea.Cmd {
	h := &m.usageHover
	// The default footer dismisses on leaving its row. Explicit hover
	// popovers let the pointer enter the frame to scroll it.
	if m.usageValid() && (h.pinned || h.box.contains(x, y) && h.target.popover() == "hover") {
		m.side.tooltip = nil
		return nil
	}
	target, ok := m.usageAt(x, y)
	if ok && h.on && reflect.DeepEqual(h.target, target) {
		return nil
	}
	m.closeUsage()
	if !ok || target.popover() == "click" {
		return nil
	}
	h.on, h.target, h.x, h.y = true, target, x, y
	h.seq++
	seq := h.seq
	return tea.Tick(usageHoverDelay, func(time.Time) tea.Msg { return usageHoverMsg{seq} })
}

func (m *Model) receiveUsageHover(v usageHoverMsg) {
	if h := &m.usageHover; v.seq == h.seq && !h.pinned && m.usageValid() {
		h.shown = true
	}
}

func (m *Model) clickUsage(x, y int) bool {
	h := &m.usageHover
	if m.usageValid() && h.box.contains(x, y) {
		return true // never activate an obscured control
	}
	target, ok := m.usageAt(x, y)
	if ok && h.on && reflect.DeepEqual(target, h.target) {
		if h.pinned {
			m.closeUsage()
		} else {
			h.shown, h.pinned = true, true
		}
		return true
	}
	m.closeUsage()
	if ok {
		h.target, h.x, h.y = target, x, y
		h.on, h.shown, h.pinned = true, true, true
		m.side.tooltip = nil
	}
	return ok // outside clicks still go to their own control
}

func (m *Model) scrollUsagePopup(delta int) bool {
	h := &m.usageHover
	if !h.shown {
		m.closeUsage()
		return false
	}
	if !m.usageValid() {
		return false
	}
	x, y := m.side.pointerX, m.side.pointerY
	if !h.box.contains(x, y) {
		if target, ok := m.usageAt(x, y); !ok || !reflect.DeepEqual(h.target, target) {
			m.closeUsage()
			return false
		}
	}
	h.top = max(0, h.top+delta)
	return true
}

// Prefer the larger free side of the group. On a very tall card, keep at
// least the trigger row exposed so the same click can unpin it.
func (m *Model) dashboardMeterPopup(r *render.DashboardMeter) (rows []string, x, y int, ok bool) {
	h, l := &m.usageHover, &m.lay
	bottom := l.bodyTop + l.bodyHeight - m.cur.askHeight
	start := l.bodyTop + r.Y - h.target.offset
	end := start + r.Height
	if max(start-l.bodyTop, bottom-end) < 5 {
		start, end = h.y, h.y+1
	}
	above, below := start-l.bodyTop, bottom-end
	width := min(l.mainW, max(40, r.Width))
	if width < 5 || max(above, below) < 5 {
		return nil, 0, 0, false
	}
	c := r.Card
	now := m.dash.model.MeterTime
	rows, h.top = render.PlanUsageFrameIn(m.tr(c.Title, cmp.Or(c.TitleZh, c.Title)), render.PluginMeters(c.Meters, now),
		width, max(above, below), h.top, m.opts.Theme, render.PluginDetails(c.Details, now)...)
	x = l.mainX + min(r.X, l.mainW-width)
	y = render.Variant(above > below, start-len(rows), end)
	return rows, x, y, len(rows) != 0
}

func (m *Model) overlayUsagePopup(rows []string) {
	h := &m.usageHover
	if !h.shown {
		return
	}
	var box []string
	var x, y int
	var ok bool
	if r := h.target.meter; r != nil {
		if !m.usageValid() {
			return
		}
		box, x, y, ok = m.dashboardMeterPopup(r)
	} else {
		box, x, y, ok = m.usagePopup()
	}
	if !ok {
		m.closeUsage()
		return
	}
	w := ansi.StringWidth(box[0])
	if t := m.lay.toast; t.active && x < m.lay.mainX+t.x+t.w && x+w > m.lay.mainX+t.x && y < t.y+t.h && y+len(box) > t.y {
		m.closeUsage()
		return
	}
	h.box = popupGeom{x: x, y: y, w: w, h: len(box), active: true}
	if h.target.meter != nil {
		// The same occlusion mask as the heatmap keeps underlying plugin
		// buttons out of the last frame's hit tests.
		m.lay.activityTip = h.box
		m.lay.activityTip.x -= m.lay.mainX
	}
	overlayAtWidth(rows, box, x, y, m.width, w)
}
