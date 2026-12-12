package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// The answer draft belongs to its tab, not the modal stack. Only the height
// contributes to transcript scrolling; card rows are never document targets.
type inlineDialog struct {
	ask                 *popup
	askFocus            bool
	askExtra, askHeight int
}

func (t *tab) canAnswer() bool {
	return t.ask != nil && t.ready && t.session == t.ask.session && (t.ask.deadline.IsZero() || time.Now().Before(t.ask.deadline))
}
func (t *tab) focusAsk()            { t.askFocus, t.follow = true, true }
func (t *tab) transcriptLines() int { return t.doc.LineCount() + t.askHeight }

func (m *Model) askHit(x, y int) bool {
	l := m.lay
	return m.cur.canAnswer() && y >= l.bodyTop && y < l.bodyTop+l.bodyHeight && l.ask.contains(x, y)
}

func (m *Model) askRows(t *tab, w, h int) []string {
	p := t.ask
	if p == nil {
		return nil
	}
	left := min(2, max(0, w-12))
	rows, g := m.renderPopup(p, w-left, h)
	g.x = left
	m.lay.ask = g
	for i, s := range rows {
		if !t.askFocus || !t.canAnswer() {
			s = paint(ansi.Strip(s), m.opts.Theme.Muted)
		}
		rows[i] = strings.Repeat(" ", left) + s
	}
	return rows
}

func (m *Model) askTitle(p *popup) string {
	s := line(p.title)
	if t := m.cur; t.ask == p && t.askExtra > 0 {
		s += fmt.Sprintf(" +%d", t.askExtra)
	}
	return s
}

// askHint names the way back to the card: Enter only while the editor is
// empty, since it otherwise sends the draft.
func (m *Model) askHint(t *tab) string {
	if t.editor.Value() != "" {
		return m.tr("F6 to answer", "F6 作答")
	}
	return m.tr("↵ / F6 answer", "↵ / F6 作答")
}

func (m *Model) askHelp(p *popup, help string) string {
	if m.cur.ask != p {
		return help
	}
	if !m.cur.askFocus || !m.cur.canAnswer() {
		return m.askHint(m.cur)
	}
	// Reserve the leading cells for the two ways out even on narrow panes.
	actions, _, _ := strings.Cut(help, " · "+m.keyLabel("tui.select.cancel")+" ")
	actions, _, _ = strings.Cut(actions, " · Esc ")
	if p.help == "" {
		actions = m.tr("Enter confirm", "Enter 确定")
	}
	return m.tr("Tab later · ", "Tab 稍后 · ") + m.compactKey("tui.select.cancel", "esc") + m.tr(" cancel", " 取消") + " · " + actions
}
