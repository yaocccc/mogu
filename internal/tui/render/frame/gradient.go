package frame

import (
	"strconv"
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
	for y, row := range rows {
		var line strings.Builder
		paintAt := func(text string, x int) {
			// Append SGR directly to the row, without a string per glyph.
			var buf [32]byte
			seq := append(buf[:0], "\x1b[38;2"...)
			for c := range 3 {
				top := corners[0][c] + (corners[1][c]-corners[0][c])*x/max(1, width-1)
				bottom := corners[2][c] + (corners[3][c]-corners[2][c])*x/max(1, width-1)
				value := top + (bottom-top)*y/max(1, len(rows)-1)
				seq = strconv.AppendInt(append(seq, ';'), int64(value), 10)
			}
			line.Write(append(seq, 'm'))
			line.WriteString(text)
			line.WriteString("\x1b[39m")
		}
		if y == 0 || y == len(rows)-1 {
			// Keep Unicode labels intact between consecutive border glyphs.
			line.Grow(len(row) * 9)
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
				paintAt(string(r), x)
				start = i + len(string(r))
				x++
			}
			if start < len(text) {
				paintAt(text[start:], x)
			}
		} else if width == 1 {
			line.Grow(27)
			paintAt("│", 0)
		} else {
			if framed {
				row = ansi.Cut(row, 1, width-1)
			}
			line.Grow(len(row) + 54)
			paintAt("│", 0)
			line.WriteString(row)
			paintAt("│", width-1)
		}
		rows[y] = line.String()
	}
	return rows
}
