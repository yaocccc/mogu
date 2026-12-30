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

// Track the immutable footer so a refresh invalidates pending or pinned details.
type usageTarget struct {
	gen    uint64
	tabID  int
	scope  string
	footer *view.QuotaFooter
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
	if !m.pointerInteractive() || m.inspectorFullscreen() || m.cur == nil || m.footerVisible(m.cur) || m.sel.dragging {
		return usageTarget{}, false
	}
	target := usageTarget{gen: m.generation, tabID: m.cur.id}
	if m.usageRowAt(x, y) {
		target.scope, target.footer = m.sidebarScope().key, m.quotaFooter()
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
	// The footer dismisses on leaving its row unless pinned by a click.
	if m.usageValid() && h.pinned {
		m.side.tooltip = nil
		return nil
	}
	target, ok := m.usageAt(x, y)
	if ok && h.on && reflect.DeepEqual(h.target, target) {
		return nil
	}
	m.closeUsage()
	if !ok {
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

// Refresh quota detail countdowns on the daemon minute without a faster animation timer.
func (m *Model) sidebarMeterTick() tea.Cmd {
	if m.meterTickPending || !m.workspaceOnline() {
		return nil
	}
	h := &m.usageHover
	f := h.target.footer
	if !h.shown || f == nil {
		return nil
	}
	now := time.Now().Add(m.sidebarScope().skew)
	minute := now.Truncate(time.Minute).UnixMilli()
	counting := slices.ContainsFunc(f.Meters, func(v view.QuotaMeter) bool { return v.ResetAt > minute }) ||
		slices.ContainsFunc(f.Details, func(v view.QuotaFooterDetail) bool { return v.ResetAt > minute })
	if !counting {
		return nil
	}
	m.meterTickPending = true
	gen := m.generation
	return tea.Tick(now.Truncate(time.Minute).Add(time.Minute).Sub(now), func(time.Time) tea.Msg { return sidebarMeterTick{gen} })
}
