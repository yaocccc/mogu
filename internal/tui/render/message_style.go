package render

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// ToolResultGutter reports whether the result uses a guide under its call
// rather than a separate frame.
func ToolResultGutter(theme config.Theme) bool { return toolGutter(theme) }

// MessageColumns reports the transcript columns [left,right) and whether
// their style is borderless. Bordered styles occupy the full width.
func MessageColumns(width int, theme config.Theme) (left, right int, minimal bool) {
	margin := messageMargin(width, theme)
	return margin, margin + messageArea(width, theme), minimalStyle(theme)
}

// toolGutter reports the dim result guide: style1 and style3 draw expanded
// tool results as "│ … └ " rows instead of boxes or padded surfaces.
func toolGutter(theme config.Theme) bool {
	return theme.MessageStyle == config.MessageStyle1 || theme.MessageStyle == config.MessageStyle3
}

// gutterFrame terminates the guide on the last displayed row (after wrapping).
// The marker is decoration, not selectable content.
func gutterFrame(body []string, width int, theme config.Theme) ([]string, []ContentSpan) {
	inner := max(1, width-2)
	out := make([]string, 0, len(body))
	spans := make([]ContentSpan, 0, len(body))
	continuation, end := toolGutterMarker(theme, false), toolGutterMarker(theme, true)
	for i, row := range body {
		parts := frameParts(row, inner)
		for j, part := range parts {
			marker := Variant(i == len(body)-1 && j == len(parts)-1, end, continuation)
			spans = append(spans, contentSpan(part, 2))
			out = append(out, marker+part)
		}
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
	return paint(Variant(last, "└ ", "│ "), visualDim(theme))
}

// minimalStyle reports the borderless layouts. Empty and style1 keep borders.
func minimalStyle(theme config.Theme) bool {
	return theme.MessageStyle == config.MessageStyle2 || theme.MessageStyle == config.MessageStyle3 || theme.MessageStyle == config.MessageStylePane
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

// Role markers share the same gutter in style3.
const roleGutter = "▎ "
const roleGutterWidth = 2

func assistantInset(area int, theme config.Theme) int {
	return Variant(assistantMarker(area, theme), roleGutterWidth, 0)
}

// Only user bubbles have a style3 background. Assistant rows share a
// marker column but keep the terminal's background. Input can be shared
// with a cached Markdown body, including spare capacity after the last row.
func withMargins(rows []string, owner string, width int, theme config.Theme) []string {
	margin := messageMargin(width, theme)
	area := messageArea(width, theme)
	marked := owner == "assistant" && assistantMarker(area, theme)
	if margin == 0 && !marked {
		return slices.Clip(rows)
	}
	left := strings.Repeat(" ", margin)
	if marked {
		left += paint(roleGutter, theme.Accent)
	}
	out := make([]string, len(rows), len(rows)+1) // room for the section gap
	for i, row := range rows {
		if row == "" && i == len(rows)-1 {
			continue // The inter-message gap is not part of the role marker.
		}
		out[i] = left + row
	}
	return out
}

// assistantInner is the Markdown width inside an assistant message. Minimal
// styles have no side borders, so prose uses the full transcript width.
func assistantInner(width int, theme config.Theme) int {
	if assistantMarker(width, theme) {
		return width - roleGutterWidth - 1 // leave one cell on the right
	}
	return max(1, width-Variant(minimalStyle(theme), 0, 4))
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
	userMarker := kind == "user" && theme.MessageStyle == config.MessageStyle3
	systemMarker := kind == "system" && theme.MessageStyle == config.MessageStyle3
	// style2 user bubbles: one cell of padding each side, no closing row.
	snug := kind == "user" && theme.MessageStyle == config.MessageStyle2
	gutter, rpad := "  ", 2
	if userMarker {
		gutter, rpad = paint(roleGutter, theme.Success), 1
	} else if systemMarker {
		gutter = paint(roleGutter, theme.Muted)
	} else if snug {
		gutter, rpad = " ", 1
	}
	lpad := ansi.StringWidth(gutter)
	pad := Variant(right, max(0, available-width), 0)
	prefix := strings.Repeat(" ", pad)
	line := func(s string) string {
		if bg == "" && s == "" {
			return "" // Unpainted padding stays empty; see transcript gaps.
		}
		s += strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
		if bg != "" {
			s = backgroundRow(s, width, bg)
		}
		if userMarker {
			s = rowHighlight(s, width, theme)
		}
		return prefix + s
	}
	head := ""
	if title = fit(oneLine(title), width-lpad-rpad); title != "" {
		color := Variant(kind == "user", theme.Success, theme.Muted)
		head = gutter + paint(title, color)
	}
	out := make([]string, 0, len(body)+2)
	spans := make([]ContentSpan, 0, len(body)+2)
	if !tight {
		out, spans = append(out, line(head)), append(spans, ContentSpan{})
	}
	left := pad + lpad
	for _, row := range body {
		for _, part := range frameParts(row, max(1, width-lpad-rpad)) {
			spans = append(spans, contentSpan(part, left))
			if row != "" || userMarker || systemMarker {
				part = gutter + part
			} // Keep the marker on blank rows.
			out = append(out, line(part))
		}
	}
	if !tight && !snug {
		out, spans = append(out, line("")), append(spans, ContentSpan{})
	}
	return out, spans
}

// userPadding reserves the same cells used by the bubble when drawing it.
func userPadding(theme config.Theme) int {
	switch theme.MessageStyle {
	case config.MessageStyle3:
		return roleGutterWidth + 1
	case config.MessageStyle2:
		return 2
	}
	return 4
}

func userBodyWidth(width int, theme config.Theme) int {
	return max(1, width-userPadding(theme))
}

func messageBubble(body []string, title string, available int, theme config.Theme) ([]string, int) {
	padding := userPadding(theme)
	if !minimalStyle(theme) {
		return compactBubble(body, title, available)
	}
	return fitBubble(body, title, available, padding, padding)
}

// assistantMinimal lays out a heading, full-width body and optional muted
// metrics below. The heading and metrics are excluded from copy selection.
func assistantMinimal(body []string, title, stats string, width int, theme config.Theme) ([]string, []ContentSpan) {
	heading := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Accent)).Bold(true).Render(fit("◈ "+oneLine(title), width))
	rows := make([]string, 0, len(body)+2)
	spans := make([]ContentSpan, 0, len(body)+2)
	rows, spans = append(rows, heading), append(spans, ContentSpan{})
	for _, row := range body {
		rows = append(rows, row)
		spans = append(spans, contentSpan(row, 0))
	}
	if stats != "" {
		for _, row := range wrap(stats, max(1, width)) {
			rows, spans = append(rows, paint(row, theme.Muted)), append(spans, ContentSpan{})
		}
	}
	return rows, spans
}

// In style2, tool results (including cards) share the selected session's
// background. User and system surfaces keep their theme-derived colors.
func messageBackground(kind string, theme config.Theme) string {
	if theme.MessageStyle != config.MessageStyle2 || kind == "assistant" {
		return ""
	}
	if kind == "user" || kind == "system" {
		return surfaceSGR(surfaceColor(kind, theme))
	}
	return cardBackground(theme)
}

func surfaceSGR(c [3]int) string {
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c[0], c[1], c[2])
}

func surfaceColor(kind string, theme config.Theme) [3]int {
	text, ok := themeRGB(theme.Text)
	if !ok {
		text = [3]float64{192, 192, 192}
	}
	base, ok := themeRGB(theme.Background)
	if !ok {
		if luminance(text) > 0.5 {
			base = [3]float64{24, 24, 28} // light text: assume a dark terminal
		} else {
			base = [3]float64{250, 250, 250}
		}
	}
	dark := luminance(base) < 0.5
	tint, amount := text, 0.07
	if kind == "code" {
		amount = 0.15
	} else if kind == "user" {
		amount = 0.14
		if accent, ok := themeRGB(theme.Accent); ok {
			tint = accent
		}
	}
	if !dark {
		amount *= 0.8 // light themes show tints more strongly
	}
	var c [3]int
	for i := range c {
		c[i] = int(base[i] + (tint[i]-base[i])*amount + 0.5)
	}
	return c
}

func themeRGB(color string) ([3]float64, bool) {
	if len(color) != 7 || color[0] != '#' {
		return [3]float64{}, false
	}
	r, g, b, _ := lipgloss.Color(color).RGBA()
	return [3]float64{float64(r >> 8), float64(g >> 8), float64(b >> 8)}, true
}

func luminance(c [3]float64) float64 {
	return (0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2]) / 255
}
