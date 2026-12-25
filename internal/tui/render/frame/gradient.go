package frame

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Gradient changes only the outer border, before any alignment padding.
// Body ANSI styles, terminal-cell geometry and transparent backgrounds survive.
func Gradient(kind string, rows []string, width int, themes ...config.Theme) []string {
	preset := ""
	if len(themes) > 0 {
		preset = themes[0].FramePreset
	}
	corners, ok := Palette(preset, kind)
	if !ok || width < 1 || len(rows) == 0 {
		return rows
	}
	for y, row := range rows {
		var line strings.Builder
		paintAt := func(text string, x int) {
			var rgb [3]int
			for c := range 3 {
				top := corners[0][c] + (corners[1][c]-corners[0][c])*x/max(1, width-1)
				bottom := corners[2][c] + (corners[3][c]-corners[2][c])*x/max(1, width-1)
				rgb[c] = top + (bottom-top)*y/max(1, len(rows)-1)
			}
			fmt.Fprintf(&line, "\x1b[38;2;%d;%d;%dm%s\x1b[39m", rgb[0], rgb[1], rgb[2], text)
		}
		if y == 0 || y == len(rows)-1 {
			// Keep Unicode labels intact between consecutive border glyphs.
			text := ansi.Strip(row)
			x, start := 0, 0
			for i, r := range text {
				if !strings.ContainsRune("─╭╮╰╯┌┐└┘", r) {
					continue
				}
				if i > start {
					paintAt(text[start:i], x)
					x += ansi.StringWidth(text[start:i])
				}
				glyph := string(r)
				paintAt(glyph, x)
				start = i + len(glyph)
				x++
			}
			if start < len(text) {
				paintAt(text[start:], x)
			}
		} else if width == 1 {
			paintAt("│", 0)
		} else {
			paintAt("│", 0)
			line.WriteString(row)
			paintAt("│", width-1)
		}
		rows[y] = line.String()
	}
	return rows
}
