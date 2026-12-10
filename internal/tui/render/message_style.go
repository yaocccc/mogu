package render

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// toolGutter reports the dim result guide: style1 and style3 draw expanded
// tool results as "│ … └ " rows instead of boxes or padded surfaces.
func toolGutter(theme config.Theme) bool {
	return theme.MessageStyle == config.MessageStyle1 || theme.MessageStyle == config.MessageStyle3
}

// gutterFrame terminates the guide on the last displayed row (after wrapping).
// The marker is decoration, not selectable content.
func gutterFrame(body []string, width int, theme config.Theme) ([]string, []ContentSpan) {
	inner := max(1, width-2)
	var parts []string
	for _, row := range body {
		parts = append(parts, wrap(row, inner)...)
		if row == "" {
			parts = append(parts, "")
		}
	}
	out := make([]string, 0, len(parts))
	spans := make([]ContentSpan, 0, len(parts))
	continuation, end := toolGutterMarker(theme, false), toolGutterMarker(theme, true)
	for i, part := range parts {
		marker := continuation
		if i == len(parts)-1 {
			marker = end
		}
		spans = append(spans, ContentSpan{Start: 2, End: 2 + ansi.StringWidth(strings.TrimRight(ansi.Strip(part), " ")), Content: true})
		out = append(out, marker+part)
	}
	return out, spans
}

// skipToolGutters keeps the decorative result guide out of copy selection.
// Body row n is section row n+1: both assistant layouts add one heading row.
func skipToolGutters(spans []ContentSpan, rows []int, indent int) {
	for _, n := range rows {
		if n+1 < len(spans) && spans[n+1].Content {
			s := &spans[n+1]
			s.Start += indent + 2 // "│ " and "└ " are two cells
			s.End = max(s.End, s.Start)
		}
	}
}

// toolGutterMarker is the dim tree guide for a style1 tool result row: "│ "
// on continuing rows and "└ " on the last displayed row.
func toolGutterMarker(theme config.Theme, last bool) string {
	if last {
		return paint("└ ", visualDim(theme))
	}
	return paint("│ ", visualDim(theme))
}

// minimalStyle reports the borderless message styles (style2/style3). Empty
// and style1 keep the bordered layout.
func minimalStyle(theme config.Theme) bool {
	return theme.MessageStyle == config.MessageStyle2 || theme.MessageStyle == config.MessageStyle3
}

func themeMinimal(themes []config.Theme) (config.Theme, bool) {
	if len(themes) == 0 || !minimalStyle(themes[0]) {
		return config.Theme{}, false
	}
	return themes[0], true
}

// messageMargins returns the blank columns left and right of the message
// area. style2 is symmetric. style3 is not: its left column sits under the
// input frame's left border, so markers start one cell inside it, while the
// right edge stays aligned with the input frame's right border.
func messageMargins(width int, theme config.Theme) (left, right int) {
	switch theme.MessageStyle {
	case config.MessageStyle2:
		switch {
		case width < 16:
			return 0, 0
		case width < 40:
			return 1, 1
		}
		return 2, 2
	case config.MessageStyle3:
		if width >= 2 { // keep at least one usable column
			return 1, 0
		}
	}
	return 0, 0
}

// messageMargin is the left margin: every message coordinate is shifted by it.
func messageMargin(width int, theme config.Theme) int {
	left, _ := messageMargins(width, theme)
	return left
}

// messageArea is the width messages are laid out in, inside the margins.
func messageArea(width int, theme config.Theme) int {
	left, right := messageMargins(width, theme)
	return max(1, width-left-right)
}

// assistantMarker reports whether the pane can fit the style3 role marker
// and a right padding cell.
func assistantMarker(area int, theme config.Theme) bool {
	return theme.MessageStyle == config.MessageStyle3 && area >= 8
}

// Use the same gutter and wrap budget for both roles in style3.
const roleGutter = "▎ "
const roleGutterWidth = 2

func assistantInset(area int, theme config.Theme) int {
	if assistantMarker(area, theme) {
		return roleGutterWidth
	}
	return 0
}

// Only user bubbles have a style3 background. Assistant rows share a
// marker column but keep the terminal's background.
func withMargins(rows []string, owner string, width int, theme config.Theme) []string {
	margin := messageMargin(width, theme)
	area := messageArea(width, theme)
	marked := owner == "assistant" && assistantMarker(area, theme)
	if margin == 0 && !marked {
		return rows
	}
	left := strings.Repeat(" ", margin)
	if marked {
		left += paint(roleGutter, theme.Accent)
	}
	for i, row := range rows {
		if row == "" && i == len(rows)-1 {
			continue // The inter-message gap is not part of the role marker.
		}
		rows[i] = left + row
	}
	return rows
}

// assistantInner is the Markdown width inside an assistant message. Minimal
// styles have no side borders, so prose uses the full transcript width.
func assistantInner(width int, theme config.Theme) int {
	if assistantMarker(width, theme) {
		return width - roleGutterWidth - 1 // leave one cell on the right
	}
	if minimalStyle(theme) {
		return max(1, width)
	}
	return max(1, width-4)
}

// minimalFrame keeps frameContent's geometry contract (one title row, the
// wrapped body with two cells of padding each side, one closing row) without
// drawing any lines. Hierarchy comes from color, weight and spacing; style2
// distinguishes user/tool surfaces by a faint background.
//
// Tool results (every non-message kind, including card kinds) sit directly under their call row: they
// have no title row and no closing row. Callers that offset child blocks by
// the bordered title row must check minimalStyle.
func minimalFrame(body []string, title string, width int, kind string, right bool, available int, theme config.Theme) ([]string, []ContentSpan) {
	width = max(4, width)
	tight := kind != "user" && kind != "assistant" && kind != "system"
	bg := messageBackground(kind, theme)
	marked := kind == "user" && theme.MessageStyle == config.MessageStyle3
	// style2 user bubbles: one cell of padding each side, no closing row.
	snug := kind == "user" && theme.MessageStyle == config.MessageStyle2
	gutter, rpad := "  ", 2
	if marked {
		gutter, rpad = paint(roleGutter, theme.Success), 1
	} else if snug {
		gutter, rpad = " ", 1
	}
	lpad := ansi.StringWidth(gutter)
	pad := 0
	if right {
		pad = max(0, available-width)
	}
	prefix := strings.Repeat(" ", pad)
	line := func(s string) string {
		if bg == "" && s == "" {
			return "" // Unpainted padding stays empty; see transcript gaps.
		}
		s += strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
		if bg != "" {
			s = backgroundRow(s, width, bg)
		}
		if marked {
			s = rowHighlight(s, width)
		}
		return prefix + s
	}
	head := ""
	if title = fit(oneLine(title), width-lpad-rpad); title != "" {
		color := theme.Muted
		if kind == "user" {
			color = theme.Success
		}
		head = gutter + paint(title, color)
	}
	out := make([]string, 0, len(body)+2)
	spans := make([]ContentSpan, 0, len(body)+2)
	if !tight {
		out, spans = append(out, line(head)), append(spans, ContentSpan{})
	}
	left := pad + lpad
	for _, row := range body {
		for _, part := range wrap(row, max(1, width-lpad-rpad)) {
			spans = append(spans, ContentSpan{Start: left, End: left + ansi.StringWidth(strings.TrimRight(ansi.Strip(part), " ")), Content: true})
			out = append(out, line(gutter+part))
		}
		if row == "" {
			spans = append(spans, ContentSpan{Start: left, End: left, Content: true})
			blank := ""
			if marked {
				blank = gutter // Keep the marker on blank body rows, not the closing gap.
			}
			out = append(out, line(blank))
		}
	}
	if !tight && !snug {
		out, spans = append(out, line("")), append(spans, ContentSpan{})
	}
	return out, spans
}

// userBodyWidth reserves the same cells used by the bubble when drawing it.
func userBodyWidth(width int, theme config.Theme) int {
	switch theme.MessageStyle {
	case config.MessageStyle3:
		return max(1, width-roleGutterWidth-1)
	case config.MessageStyle2:
		return max(1, width-2)
	}
	return max(1, width-4)
}

// messageBubble sizes a user bubble. style2/style3 bubbles fit their widest
// row or title plus their side padding (style2: one cell each side; style3:
// the gutter and one right cell); style1 keeps compactBubble's sizing.
func messageBubble(body []string, title string, available int, theme config.Theme) ([]string, int) {
	rows, width := compactBubble(body, title, available)
	padding := 2
	switch theme.MessageStyle {
	case config.MessageStyle3:
		padding = roleGutterWidth + 1
	case config.MessageStyle2:
	default:
		return rows, width
	}
	cells := ansi.StringWidth(title)
	for _, row := range rows {
		cells = max(cells, ansi.StringWidth(row))
	}
	return rows, min(available, max(4, cells+padding))
}

// assistantMinimal lays out a borderless assistant message: a heading row,
// the body at full width and, when the turn has metrics beyond its duration
// (or the heading cannot show the duration), a muted metrics row below. The
// heading and metrics rows are decoration, excluded from copy selection.
func assistantMinimal(body []string, title, stats string, width int, theme config.Theme) ([]string, []ContentSpan) {
	heading, shown := assistantHeading(title, stats, width, theme)
	rows := make([]string, 0, len(body)+2)
	spans := make([]ContentSpan, 0, len(body)+2)
	rows, spans = append(rows, heading), append(spans, ContentSpan{})
	for _, row := range body {
		rows = append(rows, row)
		spans = append(spans, ContentSpan{End: ansi.StringWidth(strings.TrimRight(ansi.Strip(row), " ")), Content: true})
	}
	if stats != "" && (!shown || strings.Contains(stats, " · ")) {
		for _, row := range wrap(stats, max(1, width)) {
			rows, spans = append(rows, paint(row, theme.Muted)), append(spans, ContentSpan{})
		}
	}
	return rows, spans
}

// statsDuration is the duration part of the working metrics, always their
// last " · " segment (see the TUI's workingText).
func statsDuration(stats string) string {
	if i := strings.LastIndex(stats, " · "); i >= 0 {
		return stats[i+len(" · "):]
	}
	return stats
}

// assistantHeading is the minimal assistant title row: the model name in the
// accent color and bold, with the turn duration right-aligned and muted. It
// reports whether the duration fit.
func assistantHeading(title, stats string, width int, theme config.Theme) (string, bool) {
	head := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Accent)).Bold(true).Render(fit("◈ "+oneLine(title), width))
	if duration := statsDuration(oneLine(stats)); duration != "" {
		badge := paint(duration, theme.Muted)
		if gap := width - ansi.StringWidth(head) - ansi.StringWidth(badge); gap >= 2 {
			return head + strings.Repeat(" ", gap) + badge, true
		}
		return head, false
	}
	return head, true
}
