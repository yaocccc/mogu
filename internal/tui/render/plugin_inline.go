package render

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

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
		case "", "default", "muted", "accent", "success", "warning", "danger":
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
