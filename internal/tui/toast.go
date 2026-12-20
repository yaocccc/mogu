package tui

import (
	"cmp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

const (
	levelInfo    = "info"
	levelWarning = "warning"
	levelError   = "error"

	minToastHeight = 3 // one line between two borders
)

type toast struct {
	text, level string
	until       time.Time
	remaining   time.Duration // positive only while hovered
	creationTab int           // zero for ordinary, global notifications
}

func (m *Model) notify(level, text string) tea.Cmd {
	text = strings.TrimSpace(strings.Join(wrapText(text, 1<<16), "\n"))
	if len(text) > 4096 {
		text = ansi.Truncate(text, 4096, "…")
	}
	life := render.Variant(level == levelError, 9*time.Second, 5*time.Second)
	m.lay.toast, m.lay.toastCopy = popupGeom{}, hitRect{}
	m.toast = toast{text: text, level: level, until: time.Now().Add(life)}
	return nil
}
func (m *Model) notice(s string) tea.Cmd { return m.notify(levelInfo, s) }
func (m *Model) warn(s string) tea.Cmd   { return m.notify(levelWarning, s) }
func (m *Model) fail(s string) tea.Cmd   { return m.notify(levelError, s) }

// A background receipt supersedes the lookup hint, not the focused tab's
// toast. Start its normal lifetime only when the owner becomes visible.
func (m *Model) notifyCreation(t *tab, level, text string) tea.Cmd {
	if t != m.cur {
		t.pendingCreation = &toast{level: level, text: text}
		return nil
	}
	t.pendingCreation = nil
	m.notify(level, text)
	m.toast.creationTab = t.id
	return nil
}

func (m *Model) toastActive(now time.Time) bool {
	return m.toast.text != "" && (m.toast.remaining > 0 || now.Before(m.toast.until)) &&
		(m.toast.creationTab == 0 || m.cur != nil && m.cur.id == m.toast.creationTab)
}

func (m *Model) toastAt(x, y int) bool {
	return m.lay.toast.contains(x-m.lay.mainX, y) && m.top() == nil &&
		m.preview == nil && !m.terminalVisible() && m.toastActive(time.Now())
}

func (m *Model) toastHovered() bool {
	s := &m.side
	return s.pointerKnown && m.pointerInteractive() && !m.sel.dragging &&
		m.toastAt(s.pointerX, s.pointerY) && (s.tooltip == nil || !s.tooltip.contains(s.pointerX, s.pointerY))
}

// Only motion over an already drawn toast starts a pause. A replacement
// under a stationary pointer gets its own normal lifetime.
func (m *Model) trackToast() {
	if m.toast.remaining == 0 && m.toastHovered() {
		m.toast.remaining = max(0, time.Until(m.toast.until))
	}
}

func (m *Model) resumeToast() {
	if m.toast.remaining > 0 {
		m.toast.until = time.Now().Add(m.toast.remaining)
		m.toast.remaining = 0
		m.lay.toastCopy = hitRect{}
	}
}

func (m *Model) canShowToast(width, height int) bool {
	return width >= 8 && height >= minToastHeight && len(m.modals) == 0 && m.toastActive(time.Now())
}

// Paint in screen coordinates, but keep the hit target relative to mainX.
func (m *Model) overlayToast(rows []string, inspectFull bool) {
	l := &m.lay
	right, y, bottom := l.paneX+l.paneW, 1, l.bodyTop+l.bodyHeight
	if inspectFull {
		right, y, bottom = m.width-1, 0, len(rows)
	} else if g := l.summary; g.active {
		y = g.y + g.h
	}
	box := m.toastBox(l.paneW, bottom-y)
	if len(box) == 0 {
		return
	}
	bw := ansi.StringWidth(box[0])
	x := right - bw
	l.toast = popupGeom{x: x - l.mainX, y: y, w: bw, h: len(box), active: true}
	if m.toast.remaining > 0 && m.toastHovered() {
		label := render.Variant(bw >= 8, " copy ", "copy")
		n := len(label)
		l.toastCopy = hitRect{x: l.toast.x + bw - n - 1, y: y, w: n}
		th := m.opts.Theme
		dim := cmp.Or(th.Dim, th.Muted)
		box[0] = paint("╭"+strings.Repeat("─", bw-2-n), dim) + paint(label, th.Accent) + paint("╮", dim)
	}
	overlay(rows, box, x, y, m.width)
}

// toastBox renders pi-goui's framed notification (internal/core/ui/toast.go).
func (m *Model) toastBox(width, height int) []string {
	if !m.canShowToast(width, height) {
		return nil
	}
	width = min(42, width-2)
	th := m.opts.Theme
	color := cmp.Or(th.Dim, th.Muted)
	inner := width - 4
	lines := strings.Split(ansi.Wrap(m.toast.text, inner, ""), "\n")
	if len(lines) > height-2 {
		lines = lines[:height-2]
		last := len(lines) - 1
		lines[last] = ansi.Truncate(lines[last]+"…", inner, "…")
	}
	cw := min(inner, 4) // reserve space for copy before hover, even for a single glyph
	for _, l := range lines {
		cw = max(cw, ansi.StringWidth(l))
	}
	width = cw + 4
	rows := []string{paint("╭"+strings.Repeat("─", width-2)+"╮", color)}
	for _, l := range lines {
		rows = append(rows, paint("│", color)+" "+paint(fit(l, cw), th.Text)+" "+paint("│", color))
	}
	return append(rows, paint("╰"+strings.Repeat("─", width-2)+"╯", color))
}
