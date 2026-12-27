package tui

import (
	"reflect"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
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
}

type usageHoverState struct {
	seq               uint64
	on, shown, pinned bool
	target            usageTarget
	x, y, top         int // trigger cell and scroll offset
	box               popupGeom
}

func (m *Model) usageAt(x, y int) (usageTarget, bool) {
	if y != m.height-1 {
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
	if m.usageValid() && (h.pinned || h.box.contains(x, y) && h.target.footer.Popover == "hover") {
		m.side.tooltip = nil
		return nil
	}
	target, ok := m.usageAt(x, y)
	if ok && h.on && reflect.DeepEqual(h.target, target) {
		return nil
	}
	m.closeUsage()
	if !ok || target.footer.Popover == "click" {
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

func (m *Model) overlayUsagePopup(rows []string) {
	h := &m.usageHover
	if !h.shown {
		return
	}
	box, y, ok := m.usagePopup()
	if !ok {
		m.closeUsage()
		return
	}
	w := ansi.StringWidth(box[0])
	h.box = popupGeom{y: y, w: w, h: len(box), active: true}
	overlayAtWidth(rows, box, 0, y, m.width, w)
}

type sidebarMeterTick struct{ gen uint64 }

// Refresh sidebar countdowns on the daemon minute without a faster animation timer.
func (m *Model) sidebarMeterTick() tea.Cmd {
	if m.meterTickPending || m.pluginConnection() == nil {
		return nil
	}
	tick := func(now time.Time) tea.Cmd {
		m.meterTickPending = true
		gen := m.generation
		return tea.Tick(now.Truncate(time.Minute).Add(time.Minute).Sub(now), func(time.Time) tea.Msg { return sidebarMeterTick{gen} })
	}
	counting := func(now time.Time, meters []view.PluginMeter, details []view.PluginFooterDetail) bool {
		minute := now.Truncate(time.Minute).UnixMilli()
		return slices.ContainsFunc(meters, func(v view.PluginMeter) bool { return v.ResetAt > minute }) ||
			slices.ContainsFunc(details, func(v view.PluginFooterDetail) bool { return v.ResetAt > minute })
	}
	h := &m.usageHover
	if f := h.target.footer; h.shown && f != nil {
		now := time.Now().Add(m.sidebarScope().skew)
		if counting(now, f.Meters, f.Details) {
			return tick(now)
		}
	}
	if m.lay.sideW > 0 {
		ws := m.sidebarScope()
		now := time.Now().Add(ws.skew)
		if cardsCounting(m.visibleSidebarCards(ws.info.PluginSidebar), now) {
			return tick(now)
		}
	}
	return nil
}

func cardsCounting(cards []view.PluginCard, now time.Time) bool {
	minute := now.Truncate(time.Minute).UnixMilli()
	var counting func([]view.DisplayBlock) bool
	counting = func(blocks []view.DisplayBlock) bool {
		for _, b := range blocks {
			if b.Kind == "meter" && b.ResetAt > minute || counting(b.Blocks) {
				return true
			}
			for _, r := range b.Rows {
				if counting(r.Blocks) {
					return true
				}
			}
			for _, tab := range b.Tabs {
				if counting(tab.Blocks) {
					return true
				}
			}
		}
		return false
	}
	return slices.ContainsFunc(cards, func(c view.PluginCard) bool { return counting(c.Blocks) })
}
