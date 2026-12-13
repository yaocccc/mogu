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
	return gradient(kind, rows, width, true, themes)
}

func gradient(kind string, rows []string, width int, framed bool, themes []config.Theme) []string {
	preset := ""
	if len(themes) > 0 {
		preset = themes[0].FramePreset
	}
	corners, ok := Palette(preset, kind)
	if !ok || width < 1 || len(rows) == 0 {
		return rows
	}
	paintAt := func(text string, x, y int) string {
		var rgb [3]int
		for c := range rgb {
			top := corners[0][c] + (corners[1][c]-corners[0][c])*x/max(1, width-1)
			bottom := corners[2][c] + (corners[3][c]-corners[2][c])*x/max(1, width-1)
			rgb[c] = top + (bottom-top)*y/max(1, len(rows)-1)
		}
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", rgb[0], rgb[1], rgb[2], text)
	}
	for y, row := range rows {
		if y == 0 || y == len(rows)-1 {
			// Keep Unicode labels intact between consecutive border glyphs.
			var line strings.Builder
			line.Grow(len(row) * 8)
			text := ansi.Strip(row)
			x, start := 0, 0
			for i, r := range text {
				if !strings.ContainsRune("─╭╮╰╯┌┐└┘", r) {
					continue
				}
				if i > start {
					line.WriteString(paintAt(text[start:i], x, y))
					x += ansi.StringWidth(text[start:i])
				}
				line.WriteString(paintAt(string(r), x, y))
				start = i + len(string(r))
				x++
			}
			if start < len(text) {
				line.WriteString(paintAt(text[start:], x, y))
			}
			rows[y] = line.String()
		} else if width == 1 {
			rows[y] = paintAt("│", 0, y)
		} else {
			if framed {
				row = ansi.Cut(row, 1, width-1)
			}
			rows[y] = paintAt("│", 0, y) + row + paintAt("│", width-1, y)
		}
	}
	return rows
}
