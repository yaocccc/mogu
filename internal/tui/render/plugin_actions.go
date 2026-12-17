package render

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// PluginButton records the cells of a button or an actionable checklist row.
// The adjacent scroll gutter is never part of its target.
type PluginButton struct {
	CardID, ActionID string
	X, Y, Width      int
	DeleteActionID   string // optional trailing control, revealed on hover
}

func (b PluginButton) Contains(x, y int) bool {
	return b.Y == y && x >= b.X && x < b.X+b.Width
}

const taskDeletePadding = 1 // one cell on either side of ✗

// The right padding stays inside the highlight but outside both targets.
func (b PluginButton) AppendTargets(dst []PluginButton, hover bool) []PluginButton {
	if b.DeleteActionID != "" {
		b.Width -= taskDeletePadding
		if hover {
			b.Width--
			dst = append(dst, PluginButton{CardID: b.CardID, ActionID: b.DeleteActionID, X: b.X + b.Width, Y: b.Y, Width: 1})
		}
	}
	if b.ActionID != "" && b.Width > 0 {
		dst = append(dst, b)
	}
	return dst
}

// HoverRow styles just the task's cells, excluding the scrollbar and any
// adjacent Dashboard widget. The cross is outside the text's strikethrough.
func (b PluginButton) HoverRow(line string, x int, th config.Theme) string {
	if b.DeleteActionID != "" {
		col := b.Width - taskDeletePadding - 1
		line = ansi.Truncate(line, col-taskDeletePadding, "")
		color := Variant(x == b.X+col, th.Text, th.Muted)
		line += strings.Repeat(" ", max(0, col-ansi.StringWidth(line))) + paint("✗", color)
	}
	return rowHighlight(line, b.Width, th)
}

// InteractiveRows returns only fully actionable, well-formed cards.
func InteractiveRows(c view.PluginCard, enabled bool) []view.PluginAction {
	if !enabled || c.ID == "" || len(c.Actions) > 10 {
		return nil
	}
	for _, a := range c.Actions {
		if a.ID == "" || oneLine(a.Label) == "" || oneLine(a.Text) == "" || (c.Checklist || a.CanUncheck || a.DeleteActionID != "") && a.Checked == nil ||
			a.DeleteActionID == a.ID || len(a.DeleteActionID) > 64 {
			return nil
		}
	}
	return c.Actions
}

func checklist(actions []view.PluginAction) bool {
	return len(actions) > 0 && !slices.ContainsFunc(actions, func(a view.PluginAction) bool { return a.Checked == nil })
}

// Match the Web checklist even in themes whose success color is blue or gold.
func taskCheckColor(th config.Theme) string {
	if bg, ok := themeRGB(th.Background); ok && luminance(bg) >= 0.5 {
		return "#1f7d48"
	}
	return "#6fcf94"
}

// Lay out only the task text. Markers, button labels and hit targets are
// independent of both span boundaries and terminal escape lengths.
func pluginTaskRows(a view.PluginAction, width int, th config.Theme, compact bool) []string {
	text := oneLine(a.Text)
	rows := []string{text}
	if !compact {
		rows = wrap(text, width)
	}
	style := pluginStyle{theme: th, checked: a.Checked != nil && *a.Checked}
	rows = style.rows(a.Text, a.Spans, rows)
	for i, line := range rows {
		rows[i] = fit(line, width)
	}
	return rows
}

// Only strike task text. Reset before the gutter, adjacent widget or next row.
func pluginCheckRows(id string, a view.PluginAction, w int, th config.Theme, compact bool) ([]string, PluginButton) {
	mark := paint("☐", visualDim(th))
	checked := *a.Checked
	if checked {
		mark = paint("✓", taskCheckColor(th))
	}
	var button PluginButton
	if (!checked || a.CanUncheck) && w > 0 {
		button = PluginButton{CardID: id, ActionID: a.ID, Width: w}
	}
	// Reserve " ✗ " before wrapping so hovering never moves rows.
	if a.DeleteActionID != "" && w >= 6 {
		button.CardID, button.Width, button.DeleteActionID = id, w, a.DeleteActionID
		w -= 1 + 2*taskDeletePadding
	}
	if w <= 2 {
		return []string{fit(mark, w)}, button
	}
	rows := pluginTaskRows(a, w-2, th, compact)
	for i, line := range rows {
		rows[i] = mark + " " + line
		mark = " "
	}
	return rows, button
}

// The sidebar clips the task to a single line. The wider Dashboard wraps it.
func pluginActionRows(id string, a view.PluginAction, w int, th config.Theme, compact bool) ([]string, PluginButton) {
	if a.Checked != nil {
		return pluginCheckRows(id, a, w, th, compact)
	}
	label := "[" + oneLine(a.Label) + "]"
	bw := ansi.StringWidth(label)
	col := w - bw
	if col < 6 {
		return pluginTaskRows(a, w, th, true), PluginButton{}
	}
	rows := pluginTaskRows(a, col-1, th, compact)
	if len(rows) == 0 {
		return nil, PluginButton{}
	}
	rows[0] += strings.Repeat(" ", col-ansi.StringWidth(rows[0])) + paint(label, th.Accent)
	return rows, PluginButton{CardID: id, ActionID: a.ID, X: col, Width: bw}
}

func pluginWidget(c view.PluginCard, enabled bool) dashboardWidget {
	actions := InteractiveRows(c, enabled)
	icon, scope := "◇ ", ""
	// The heading and rows always describe the same validated snapshot.
	if enabled && c.Checklist && len(actions) == len(c.Actions) {
		done := 0
		for _, a := range actions {
			if *a.Checked {
				done++
			}
		}
		icon, scope = "☑ ", fmt.Sprintf("%d/%d", done, len(actions))
	}
	title := icon + oneLine(c.Title)
	return dashboardWidget{
		title: title, titleZh: title, scope: scope, scopeZh: scope,
		body: func(_ Dashboard, w int, t config.Theme) widgetBody {
			return pluginWidgetBody(c, actions, w, t)
		},
	}
}

func pluginWidgetBody(c view.PluginCard, actions []view.PluginAction, w int, th config.Theme) widgetBody {
	var b widgetBody
	if len(actions) > 0 {
		for _, a := range actions {
			rows, btn := pluginActionRows(c.ID, a, w, th, false)
			if btn.Width > 0 {
				count := 1
				if a.Checked != nil {
					count = len(rows)
				}
				for i := 0; i < count; i++ {
					btn.Y = len(b.rows) + i
					b.buttons = append(b.buttons, btn)
				}
			}
			b.rows = append(b.rows, rows...)
		}
		return b
	}
	b.rows = PluginInlineRows(c.Text, c.Spans, wrap(Clean(c.Text), w), th, false)
	for i, row := range b.rows {
		b.rows[i] = fit(row, w)
	}
	return b
}

// PluginInline renders literal plugin text, closing all styles on each line.
// It does not truncate: use ansi.Truncate on a single rendered line, or lay
// out the plain text first and use PluginInlineRows for wrapping.
func PluginInline(text string, spans []view.PluginSpan, th config.Theme) string {
	rows := strings.Split(Clean(text), "\n")
	return strings.Join(PluginInlineRows(text, spans, rows, th, false), "\n")
}

// PluginInlineRows decorates the caller's cleaned, wrapped plain rows.
// Layout may fold or discard whitespace but must precede ellipsis clipping.
func PluginInlineRows(text string, spans []view.PluginSpan, rows []string, th config.Theme, heading bool) []string {
	return pluginStyle{theme: th, heading: heading}.rows(text, spans, rows)
}

type pluginStyle struct {
	theme            config.Theme
	heading, checked bool
}

// Validate the whole projection before applying even the first style. In
// particular, never clean fragments separately: an escape can straddle them.
func validPluginSpans(text string, spans []view.PluginSpan) bool {
	// The largest field that can carry spans is a panel text block.
	if len(spans) == 0 || len(spans) > 64 || len(text) > 8192 {
		return false
	}
	for _, s := range spans {
		if s.Text == "" || !strings.HasPrefix(text, s.Text) || !utf8.ValidString(s.Text) {
			return false
		}
		for _, r := range s.Text {
			if r != '\t' && cleanRune(r) != r {
				return false
			}
		}
		switch s.Tone {
		case "", "default", "muted", "dim", "accent", "success", "warning", "danger":
		default:
			return false
		}
		text = text[len(s.Text):]
	}
	return text == ""
}

func (p pluginStyle) paint(text string, s view.PluginSpan) string {
	th := p.theme
	color := th.Text
	switch s.Tone {
	case "muted":
		color = th.Muted
	case "dim":
		color = visualDim(th)
	case "accent":
		color = th.Accent
	case "success":
		color = th.Success
	case "warning":
		color = th.Warning
	case "danger":
		color = th.Error
	default:
		if p.heading || s.Code {
			color = th.Accent
		}
	}
	if p.checked {
		color = visualDim(th)
	}
	st := lipgloss.NewStyle().Bold(p.heading || s.Bold).Italic(s.Italic).Underline(s.Underline).Strikethrough(s.Strike && !p.checked)
	if color != "" {
		st = st.Foreground(lipgloss.Color(color))
	}
	if s.Code {
		st = st.Background(lipgloss.Color(cardColor(th)))
	}
	out := st.Render(text)
	if p.checked {
		out = "\x1b[9m" + out + "\x1b[29m"
	}
	return out
}

func (p pluginStyle) rows(text string, spans []view.PluginSpan, rows []string) []string {
	var span view.PluginSpan
	if validPluginSpans(text, spans) {
		if len(spans) == 1 {
			span = spans[0]
		} else if styled := p.project(text, spans, rows); styled != nil {
			return styled
		}
	}
	for i, row := range rows {
		rows[i] = p.paint(row, span)
	}
	return rows
}

// Walk the original and the layout together. Use the style of the first
// rune of each grapheme, even if a span splits the cluster. If the layout
// changed more than whitespace, discard the entire style projection.
func (p pluginStyle) project(text string, spans []view.PluginSpan, rows []string) []string {
	styled := make([]string, len(rows))
	text = strings.ReplaceAll(text, "\t", " ")
	offset, end, index := 0, len(spans[0].Text), 0
	for i, row := range rows {
		var out strings.Builder
		start := 0
		g := uniseg.NewGraphemes(row)
		for g.Next() {
			skip, size := pluginCluster(text[offset:], g.Str())
			if size == 0 {
				return nil
			}
			offset += skip
			from, _ := g.Positions()
			for offset >= end && index+1 < len(spans) {
				if start < from {
					out.WriteString(p.paint(row[start:from], spans[index]))
				}
				start = from
				index++
				end += len(spans[index].Text)
			}
			offset += size
		}
		if start < len(row) {
			out.WriteString(p.paint(row[start:], spans[index]))
		}
		styled[i] = out.String()
	}
	return styled
}

// Word wrapping may drop spaces and newlines. Clean expands a tab to a
// space and oneLine can fold a run of Unicode whitespace into one space.
func pluginCluster(text, cluster string) (skip, size int) {
	for i, r := range text {
		if strings.HasPrefix(text[i:], cluster) {
			return i, len(cluster)
		}
		if !unicode.IsSpace(r) {
			break
		}
		if cluster == " " && r != '\n' {
			return i, utf8.RuneLen(r)
		}
	}
	return 0, 0
}
