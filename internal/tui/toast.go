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
)

type toast struct {
	text, level string
	until       time.Time
	creationTab int // zero for ordinary, global notifications
}

func (m *Model) notify(level, text string) tea.Cmd {
	text = strings.TrimSpace(strings.Join(wrapText(text, 1<<16), "\n"))
	if len(text) > 4096 {
		text = ansi.Truncate(text, 4096, "…")
	}
	life := render.Variant(level == levelError, 9*time.Second, 5*time.Second)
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
	return m.toast.text != "" && now.Before(m.toast.until) &&
		(m.toast.creationTab == 0 || m.cur != nil && m.cur.id == m.toast.creationTab)
}

// Overlays are positioned relative to the main pane or fullscreen inspector.
func (m *Model) overlayToast(rows []string, w, h int) {
	if box := m.toastBox(w, h); len(box) > 0 && len(m.modals) == 0 {
		bw := ansi.StringWidth(box[0])
		y := m.lay.bodyTop
		if g := m.lay.summary; g.active && g.y+g.h+len(box) <= y+h {
			y = g.y + g.h
		}
		m.lay.toast = popupGeom{x: w - bw - 1, y: y, w: bw, h: len(box), active: true}
		overlay(rows, box, m.lay.toast.x, m.lay.toast.y, w)
	}
}

// toastBox renders pi-goui's framed notification for the top right of the
// main pane (internal/core/ui/toast.go); Mogu tints warnings and errors.
func (m *Model) toastBox(width, height int) []string {
	if !m.toastActive(time.Now()) || height < 3 {
		return nil
	}
	width = min(42, width-2)
	if width < 6 {
		return nil
	}
	color := m.opts.Theme.Accent
	switch m.toast.level {
	case levelWarning:
		color = m.opts.Theme.Warning
	case levelError:
		color = m.opts.Theme.Error
	}
	inner := width - 4
	lines := strings.Split(ansi.Wrap(m.toast.text, inner, ""), "\n")
	if len(lines) > height-2 {
		lines = lines[:height-2]
		last := len(lines) - 1
		lines[last] = ansi.Truncate(lines[last]+"…", inner, "…")
	}
	cw := 0
	for _, l := range lines {
		cw = max(cw, ansi.StringWidth(l))
	}
	width = cw + 4
	rows := []string{paint("╭"+strings.Repeat("─", width-2)+"╮", color)}
	for _, l := range lines {
		rows = append(rows, paint("│", color)+" "+paint(fit(l, cw), color)+" "+paint("│", color))
	}
	return append(rows, paint("╰"+strings.Repeat("─", width-2)+"╯", color))
}
