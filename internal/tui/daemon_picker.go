package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Layout of the daemon menu box, in rows from its top border:
//
//	0              border
//	1              "DAEMON" and the count
//	2 … 2+2n-1     n two-line cards (scrolled window)
//	2+2n           separator
//	3+2n           "+ Add daemon"
//	4+2n           border
//
// Content starts two cells in (border and padding), as in the project list.
const (
	daemonCardTop   = 2
	daemonBoxChrome = 5 // border, title, separator, add button, border
	daemonMaxCards  = 6
)

// daemonMenuWidth is the box width for an available width.
func daemonMenuWidth(avail int) int { return max(1, min(44, avail)) }

// renderDaemonMenu draws the menu at width w (the whole box) and at most
// avail rows. Geometry is relative to the box; the caller places it.
func (m *Model) renderDaemonMenu(p *popup, w, avail int) ([]string, popupGeom) {
	st, ok := p.stash.(*daemonMenu)
	if !ok || w < 8 || avail < 4 {
		return nil, popupGeom{}
	}
	th := m.opts.Theme
	n := st.entries()
	st.selected = min(max(0, st.selected), n)
	st.inner = max(0, w-4)
	st.count = min(n, daemonMaxCards, max(0, (avail-daemonBoxChrome)/2))
	if st.selected < n {
		if st.selected < st.top {
			st.top = st.selected
		}
		if st.selected >= st.top+st.count {
			st.top = st.selected - st.count + 1
		}
	}
	st.top = min(max(0, st.top), max(0, n-st.count))
	if st.more >= 0 && (st.more < st.top || st.more >= st.top+st.count || render.ProjectMoreWidth(st.inner, true) == 0) {
		st.more = -1
	}
	height := min(avail, daemonBoxChrome+2*st.count)
	b := projBox{width: w, height: height, inner: st.inner}

	count := fmt.Sprint(n)
	title := "\x1b[1m" + paint("DAEMON", th.Text) + "\x1b[22m"
	body := []string{title + strings.Repeat(" ", max(1, st.inner-6-ansi.StringWidth(count))) + paint(count, th.Muted)}
	for i := st.top; i < st.top+st.count; i++ {
		name, detail := m.daemonCard(st, i)
		focused := i == st.selected
		reveal := focused || i == st.hovered || i == st.more
		body = append(body, render.ProjectCard(name, detail, st.inner, i == 0, focused, reveal, i == st.moreHovered || i == st.more, th)...)
	}
	add := render.SidebarHoverText(m.tr("  + Add daemon", "  + 添加 daemon"), th)
	if st.selected == n || st.hovered == n {
		add = "\x1b[1m" + add + "\x1b[22m"
	}
	body = append(body, paint(strings.Repeat("─", st.inner), th.Border), add)
	rows := m.projectFrame(body, b)
	m.paintDaemonMore(st, rows, w)
	return rows, popupGeom{w: w, h: len(rows), active: true}
}

// daemonMoreRect places the ⋯ actions right under the ⋯, inside the box
// (box-relative cells).
func (st *daemonMenu) moreRect(i, actions int) (x, y, width int) {
	if i < st.top || i >= st.top+st.count || render.ProjectMoreWidth(st.inner, true) == 0 {
		return 0, 0, 0
	}
	width = min(11, st.inner)
	return 2 + st.inner - width, daemonCardTop + 2*(i-st.top) + 1, width
}

func (m *Model) paintDaemonMore(st *daemonMenu, rows []string, w int) {
	if st.more < 0 {
		return
	}
	actions := m.daemonActions(st, st.more)
	x, y, width := st.moreRect(st.more, len(actions))
	if width == 0 {
		return
	}
	for i, label := range actions {
		row := y + i
		if row >= len(rows)-1 {
			break
		}
		color := m.opts.Theme.Text
		if i == st.moreAction {
			color = m.opts.Theme.Accent
		}
		l := paint("│"+fit(" "+label, width-1), color)
		rows[row] = backdrop(rows[row], 0, x) + l + backdrop(rows[row], x+width, w)
	}
}

// daemonHit is what a box-relative cell is on.
type daemonHit struct {
	entry  int // card index, entries() for the add button, -1 none
	more   bool
	action int // ⋯ action under the cell, -1 none
}

func (m *Model) daemonHitAt(st *daemonMenu, col, row int) daemonHit {
	h := daemonHit{entry: -1, action: -1}
	if st.more >= 0 {
		x, y, width := st.moreRect(st.more, len(m.daemonActions(st, st.more)))
		if width > 0 && col >= x && col < x+width && row >= y && row < y+len(m.daemonActions(st, st.more)) {
			h.action = row - y
			return h
		}
	}
	if r := row - daemonCardTop; r >= 0 && r < 2*st.count && col >= 0 {
		h.entry = st.top + r/2
		c := col - 2
		h.more = r%2 == 0 && render.ProjectMoreWidth(st.inner, true) > 0 && c >= st.inner-3 && c < st.inner
		return h
	}
	if row == daemonCardTop+2*st.count+1 {
		h.entry = st.entries()
	}
	return h
}

// trackDaemonHover records the pointer's card and ⋯ for the next frame,
// from the geometry of the last one.
func (m *Model) trackDaemonHover(p *popup) {
	st, ok := p.stash.(*daemonMenu)
	if !ok {
		return
	}
	st.hovered, st.moreHovered = -1, -1
	g, s := st.geom, m.side
	if !s.pointerKnown || !g.active {
		return
	}
	x := s.pointerX
	if !g.screen {
		x -= m.lay.mainX
	}
	if !g.contains(x, s.pointerY) {
		return
	}
	h := m.daemonHitAt(st, x-g.x, s.pointerY-g.y)
	st.hovered = h.entry
	if h.more {
		st.moreHovered = h.entry
	}
}

// daemonMenuClick handles a click at (x, y) in the coordinates of g.
func (m *Model) daemonMenuClick(p *popup, st *daemonMenu, g popupGeom, x, y int) tea.Cmd {
	if !g.contains(x, y) {
		return m.closePopup(p)
	}
	h := m.daemonHitAt(st, x-g.x, y-g.y)
	if st.more >= 0 {
		if h.action >= 0 {
			return m.chooseDaemonAction(st, h.action)
		}
		st.more = -1
		return nil
	}
	switch {
	case h.entry < 0:
		return nil
	case h.more && h.entry < st.entries():
		st.selected, st.more, st.moreAction = h.entry, h.entry, 0
		return nil
	}
	st.selected = h.entry
	return m.chooseDaemon(st, h.entry)
}

// daemonMenuKey: ↑↓ select, → or the ⋯ opens a card's actions, ← or Esc
// closes them, Enter chooses; Esc closes the menu.
func (m *Model) daemonMenuKey(p *popup, st *daemonMenu, ch string) tea.Cmd {
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	n := st.entries()
	if st.more >= 0 {
		actions := len(m.daemonActions(st, st.more))
		switch {
		case match("tui.select.cancel") || ch == "left":
			st.more = -1
		case match("tui.select.up"):
			st.moreAction = (st.moreAction + actions - 1) % actions
		case match("tui.select.down"):
			st.moreAction = (st.moreAction + 1) % actions
		case match("tui.select.confirm"):
			return m.chooseDaemonAction(st, st.moreAction)
		}
		return nil
	}
	switch {
	case match("tui.select.cancel"):
		return m.closePopup(p)
	case ch == "right" && st.selected < n:
		// Before the first frame the width is unknown; the frame drops a
		// menu that cannot show.
		if st.inner == 0 || render.ProjectMoreWidth(st.inner, true) > 0 {
			st.more, st.moreAction = st.selected, 0
		}
	case match("tui.select.confirm"):
		return m.chooseDaemon(st, st.selected)
	case match("tui.select.up"):
		st.selected = (st.selected + n) % (n + 1)
	case match("tui.select.down"):
		st.selected = (st.selected + 1) % (n + 1)
	case match("tui.select.pageUp"):
		st.selected = max(0, st.selected-max(1, st.count))
	case match("tui.select.pageDown"):
		st.selected = min(n, st.selected+max(1, st.count))
	}
	return nil
}

// daemonMenuWheel moves the selection through the cards.
func (st *daemonMenu) wheel(delta int) {
	st.more = -1
	d := 1
	if delta < 0 {
		d = -1
	}
	st.selected = min(max(0, st.selected+d), st.entries()-1)
}
