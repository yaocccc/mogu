package frame

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func writeTrueColor(b *strings.Builder, rgb [3]int, text string) {
	var buf [32]byte
	p := append(buf[:0], "\x1b[38;2;"...)
	p = strconv.AppendInt(p, int64(rgb[0]), 10)
	p = append(p, ';')
	p = strconv.AppendInt(p, int64(rgb[1]), 10)
	p = append(p, ';')
	p = strconv.AppendInt(p, int64(rgb[2]), 10)
	p = append(p, 'm')
	b.Write(p)
	b.WriteString(text)
	b.WriteString("\x1b[39m")
}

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
	denomX := max(1, width-1)
	denomY := max(1, len(rows)-1)
	for y, row := range rows {
		var line strings.Builder
		paintAt := func(text string, x int) {
			var rgb [3]int
			for c := range 3 {
				top := corners[0][c] + (corners[1][c]-corners[0][c])*x/denomX
				bottom := corners[2][c] + (corners[3][c]-corners[2][c])*x/denomX
				rgb[c] = top + (bottom-top)*y/denomY
			}
			writeTrueColor(&line, rgb, text)
		}
		if y == 0 || y == len(rows)-1 {
			// Keep Unicode labels intact between consecutive border glyphs.
			text := ansi.Strip(row)
			line.Grow(len(text) * 8)
			x, start := 0, 0
			for i, r := range text {
				if !strings.ContainsRune("─╭╮╰╯┌┐└┘", r) {
					continue
				}
				if i > start {
					paintAt(text[start:i], x)
					x += ansi.StringWidth(text[start:i])
				}
				n := utf8.RuneLen(r)
				paintAt(text[i:i+n], x)
				start = i + n
				x++
			}
			if start < len(text) {
				paintAt(text[start:], x)
			}
		} else if width == 1 {
			paintAt("│", 0)
		} else {
			line.Grow(len(row) + 64)
			paintAt("│", 0)
			line.WriteString(row)
			paintAt("│", width-1)
		}
		rows[y] = line.String()
	}
	return rows
}
