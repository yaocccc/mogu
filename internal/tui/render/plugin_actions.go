package render

import (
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

// DisplayState is local to a surface; paths include the instance, block and
// (when supplied) stable row or tab keys. No local key is a wire action.
type DisplayState struct {
	Folds map[string]bool
	Tabs  map[string]string
}

// PluginButton records cells of a local display control (fold, tab, or
// summary task row), never a wire action.
type PluginButton struct {
	ChildID        string // local summary navigation only
	Path, Tab      string
	Fold, Expanded bool
	X, Y, Width    int
}

func (s *DisplayState) Activate(b PluginButton) {
	if b.Fold {
		if s.Folds == nil {
			s.Folds = make(map[string]bool)
		}
		s.Folds[b.Path] = !b.Expanded
	} else if b.Tab != "" {
		if s.Tabs == nil {
			s.Tabs = make(map[string]string)
		}
		s.Tabs[b.Path] = b.Tab
	}
}

func (b PluginButton) Contains(x, y int) bool {
	return b.Y == y && x >= b.X && x < b.X+b.Width
}

func (b PluginButton) HoverRow(line string, th config.Theme) string {
	return rowHighlight(line, b.Width, th)
}

func validAction(a *view.DisplayAction) bool {
	return a != nil && a.ID != "" && oneLine(a.Label) != ""
}

// Match the Web checklist even in themes whose success color is blue or gold.
func taskCheckColor(th config.Theme) string {
	if bg, ok := themeRGB(th.Background); ok && luminance(bg) >= 0.5 {
		return "#1f7d48"
	}
	return "#6fcf94"
}

func taskMark(checked bool, th config.Theme) string {
	if checked {
		return paint("✓", taskCheckColor(th))
	}
	return paint("☐", visualDim(th))
}

// Reserve the optional marker before wrapping the task text.
func pluginTaskRows(a view.DisplayRow, width int, th config.Theme, compact bool) []string {
	marker := ""
	if len(a.Marker) > 0 {
		spans := rowMarker(a.Marker, false)
		text := spanText(spans)
		marker = pluginInlineRows(text, spans, []string{text}, th, false)[0] + " "
	}
	style := pluginStyle{theme: th, checked: a.Checked != nil && *a.Checked}
	return taskTextRows(a, marker, width, style, compact)
}

func taskTextRows(a view.DisplayRow, marker string, width int, style pluginStyle, compact bool) []string {
	if marker != "" {
		if ansi.StringWidth(marker) >= width {
			return []string{fit(marker, width)}
		}
		width -= ansi.StringWidth(marker)
	}
	spans := slices.Clip(a.Spans)
	for _, extra := range [][]view.PluginSpan{a.Hint, a.Meta} {
		if len(extra) > 0 {
			spans = append(append(spans, muted("  ")), extra...)
		}
	}
	raw := spanText(spans)
	text := oneLine(raw)
	rows := []string{text}
	if !compact {
		rows = wrap(text, width)
	}
	rows = style.rows(raw, spans, rows)
	for i, line := range rows {
		rows[i] = marker + fit(line, width)
		if i == 0 && marker != "" {
			marker = strings.Repeat(" ", ansi.StringWidth(marker))
		}
	}
	return rows
}

// checkedTaskRows renders a read-only checkbox row.
func checkedTaskRows(a view.DisplayRow, w int, th config.Theme, compact bool) []string {
	mark := taskMark(*a.Checked, th)
	if w <= 2 {
		return []string{fit(mark, w)}
	}
	rows := pluginTaskRows(a, w-2, th, compact)
	for i, line := range rows {
		rows[i] = mark + " " + line
		mark = " "
	}
	return rows
}

// pluginInlineRows decorates the caller's cleaned, wrapped plain rows.
// Layout may fold or discard whitespace but must precede ellipsis clipping.
func pluginInlineRows(text string, spans []view.PluginSpan, rows []string, th config.Theme, heading bool) []string {
	return pluginStyle{theme: th, heading: heading}.rows(text, spans, rows)
}

type pluginStyle struct {
	theme                     config.Theme
	heading, checked, summary bool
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
			if sourceRune(r) != r {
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
		if p.heading && !p.summary || s.Code {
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
	if p.checked && !p.summary {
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
