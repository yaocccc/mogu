package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Panel resizing is ported from pi-goui internal/core/ui/panel_resize.go
// (MIT, Copyright (c) 2026 cavaldos): pressing the left button on the
// sidebar's divider or on the left border of the details pane and dragging
// changes that pane's width. The conversation keeps at least 40 columns,
// the sidebar at least 24 and the details at least 20. The widths belong to
// this running client only; they are not saved, and a smaller terminal
// clamps them without forgetting them.
//
// The details pane is a split pane beside the conversation (not an
// overlay); below 60 columns it fills the screen and has no divider. The
// full-screen sidebar of small terminals has none either. A press with
// Shift is left to the terminal, and popups, dialogs and the project forms
// keep the mouse. A resize gesture never starts or extends a text selection,
// so releasing it copies nothing. While the button is held the transcript
// and the details are clipped or padded rather than rebuilt; they reflow on
// release.

const (
	pointerResize = "ew-resize"
	minSidebar    = 24
	minDetail     = 20
	minMain       = 40
)

type panelResize struct {
	sidebar, detail int // preferred widths; zero keeps the default
	dragging        bool
	isDetail        bool // dragging the details pane's border, else the sidebar's
	tab             int  // the gesture ends if another tab takes the screen
}

// sidebarPreferred is the sidebar width before the terminal clamps it.
func (m *Model) sidebarPreferred() int {
	if m.resize.sidebar > 0 {
		return m.resize.sidebar
	}
	return 30
}

// detailPreferred is the details width before the terminal clamps it.
func (m *Model) detailPreferred(w int) int {
	if m.resize.detail > 0 {
		return m.resize.detail
	}
	return min(60, w/3)
}

// paneWidths is the current split of the terminal, computed afresh.
func (m *Model) paneWidths() (main, detail, side int, full bool) {
	side, full = m.sideWidth(m.width, m.height)
	if full {
		return 0, 0, side, true
	}
	detail = m.detailWidth(m.width, side)
	return max(1, m.width-side-detail), detail, side, false
}

// resizeEdge reports whether screen cell (x, y) is on a divider that can be
// dragged, and whether it is the details pane's.
func (m *Model) resizeEdge(x, y int) (detail, ok bool) {
	l := m.lay
	if m.cur == nil || y < 0 || y >= m.height || !m.resizeAllowed() {
		return false, false
	}
	if box, shown := m.sidebarTooltipBox(); shown && box.contains(x, y) {
		return false, false
	}
	if l.detailW > 0 && x == l.detailX {
		return true, true
	}
	if l.sideW > 0 {
		// A right sidebar's divider is its first column.
		edge := render.Variant(m.sideLeft(), l.sideW-1, m.sideX())
		if x == edge {
			return false, true
		}
	}
	return false, false
}

// resizeAllowed: no popup, dialog or project form owns the mouse and no
// pane fills the screen.
func (m *Model) resizeAllowed() bool {
	return len(m.modals) == 0 && m.picker == nil && m.form == nil && !m.lay.fullSide && !m.inspectorFullscreen()
}

// beginResize starts a gesture on a divider; it reports false elsewhere.
func (m *Model) beginResize(v tea.Mouse) bool {
	if v.Button != tea.MouseLeft || v.Mod&tea.ModShift != 0 {
		return false
	}
	detail, ok := m.resizeEdge(v.X, v.Y)
	if !ok {
		return false
	}
	m.resize.dragging, m.resize.isDetail, m.resize.tab = true, detail, m.cur.id
	m.sel = mouseSelection{}
	m.side.tooltip = nil
	m.sideFocus = false
	return true
}

// moveResize follows the held button; it reports whether the event belonged
// to a resize gesture.
func (m *Model) moveResize(v tea.Mouse) bool {
	r := &m.resize
	if !r.dragging {
		return false
	}
	if v.Button != tea.MouseLeft || !m.resizeValid() {
		m.finishResize()
		return true
	}
	main, detail, side, _ := m.paneWidths()
	minimum, current := minSidebar, side
	var width int
	switch {
	case r.isDetail:
		minimum, current = minDetail, detail
		right := main + detail // the details pane's right edge
		if m.sideLeft() {
			right += side
		}
		width = right - v.X
	case m.sideLeft():
		width = v.X + 1
	default:
		width = m.width - v.X
	}
	width = min(max(minimum, width), main+current-minMain)
	if width <= 0 {
		return true
	}
	if r.isDetail {
		r.detail = width
	} else {
		r.sidebar = width
	}
	return true
}

// resizeValid reports whether the dragged pane is still on screen and free.
func (m *Model) resizeValid() bool {
	r := &m.resize
	if m.cur == nil || m.cur.id != r.tab || !m.resizeAllowed() {
		return false
	}
	_, detail, side, full := m.paneWidths()
	if full {
		return false
	}
	return render.Variant(r.isDetail, detail, side) > 0
}

// finishResize ends the gesture; the next frame reflows at the new widths.
func (m *Model) finishResize() {
	m.resize.dragging, m.resize.tab = false, 0
}

// resizing reports whether a divider is being dragged.
func (m *Model) resizing() bool { return m.resize.dragging }
