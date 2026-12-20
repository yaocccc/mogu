package tui

import (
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

	maxToastWidth = 72 // including borders and one cell of padding on each side
)

type toast struct {
	text, level string
	until       time.Time
	remaining   time.Duration // positive only while hovered
	creationTab int           // zero for ordinary, global notifications
}

func (m *Model) notify(level, text string) tea.Cmd {
	text = strings.Join(wrapText(text, 1<<16), "\n")
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	if len(text) > 4096 {
		text = ansi.Truncate(text, 4096, "…")
	}
	life := render.Variant(level == levelError, 9*time.Second, 5*time.Second)
	m.lay.toast = popupGeom{}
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
	return m.lay.toast.contains(x-m.lay.mainX, y) && m.toastActive(time.Now())
}

// Intercept mouse input before even the image viewer and terminal pane.
// A drag started elsewhere still belongs to its original target.
func (m *Model) toastMouse(msg tea.MouseMsg) bool {
	v := msg.Mouse()
	if !m.toastAt(v.X, v.Y) {
		m.resumeToast()
		return false
	}
	switch msg.(type) {
	case tea.MouseClickMsg:
		if v.Button == tea.MouseLeft {
			m.toast = toast{}
			m.lay.toast = popupGeom{}
		}
	case tea.MouseMotionMsg:
		if m.resizing() || m.sel.dragging {
			return false
		}
		m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, v.X, v.Y
		m.side.tooltip = nil
		// Only motion over a drawn toast pauses it. A replacement under
		// a stationary pointer gets its own normal lifetime.
		if m.toast.remaining == 0 {
			m.toast.remaining = max(0, time.Until(m.toast.until))
		}
	default:
		return false
	}
	return true
}

func (m *Model) resumeToast() {
	if m.toast.remaining > 0 {
		m.toast.until = time.Now().Add(m.toast.remaining)
		m.toast.remaining = 0
	}
}

// Like pi-goui's internal/core/ui/toast.go, paint over the finished frame.
func (m *Model) overlayToast(rows []string) {
	l := &m.lay
	l.toast = popupGeom{}
	if !m.toastActive(time.Now()) {
		return
	}
	// The full-screen sidebar has no message column. Views without
	// transcript rows still leave the top line free for their header.
	w, top := l.mainW, max(1, l.bodyTop)
	if l.fullSide {
		w = m.width
	}
	inner := min(maxToastWidth, w) - 4
	if inner < 1 || len(rows)-top < 3 {
		return
	}
	lines := strings.Split(ansi.Hardwrap(m.toast.text, inner, true), "\n")
	lines = lines[:min(len(lines), len(rows)-top-2)]
	width := 0
	for _, line := range lines {
		width = max(width, ansi.StringWidth(line))
	}
	if width == 0 || width > inner { // a wide glyph cannot fit a one-cell interior
		return
	}
	th := m.opts.Theme
	rule, edge := strings.Repeat("─", width+2), paint("│", th.Dim)
	box := make([]string, len(lines)+2)
	box[0] = paint("╭"+rule+"╮", th.Dim)
	for i, line := range lines {
		box[i+1] = edge + " " + paint(fit(line, width), th.Text) + " " + edge
	}
	box[len(box)-1] = paint("╰"+rule+"╯", th.Dim)
	x := (w - width - 4) / 2
	l.toast = popupGeom{x: x, y: top, w: width + 4, h: len(box), active: true}
	overlay(rows, box, l.mainX+x, top, m.width)
}
