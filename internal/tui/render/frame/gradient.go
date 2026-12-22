package frame

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Gradient changes only the outer border, before any alignment padding.
// Body ANSI styles, terminal-cell geometry and transparent backgrounds survive.
func Gradient(kind string, rows []string, width int, themes ...config.Theme) []string {
	return gradientPadded(kind, rows, nil, 0, width, themes...)
}

func gradientPadded(kind string, rows []string, pads []int, align, width int, themes ...config.Theme) []string {
	preset := ""
	if len(themes) > 0 {
		preset = themes[0].FramePreset
	}
	corners, ok := Palette(preset, kind)
	if !ok || width < 1 || len(rows) == 0 {
		return rows
	}
	wDen := max(1, width-1)
	hDen := max(1, len(rows)-1)
	for y, row := range rows {
		var line strings.Builder
		paintAt := func(text string, x int) {
			// Append SGR directly to the row, without a string per glyph.
			var buf [32]byte
			seq := append(buf[:0], "\x1b[38;2"...)
			for c := range 3 {
				top := corners[0][c] + (corners[1][c]-corners[0][c])*x/wDen
				bottom := corners[2][c] + (corners[3][c]-corners[2][c])*x/wDen
				value := top + (bottom-top)*y/hDen
				seq = strconv.AppendInt(append(seq, ';'), int64(value), 10)
			}
			line.Write(append(seq, 'm'))
			line.WriteString(text)
			line.WriteString("\x1b[39m")
		}
		if y == 0 || y == len(rows)-1 {
			// Keep Unicode labels intact between consecutive border glyphs.
			line.Grow(align + len(row)*9)
			writeSpaces(&line, align)
			text := row
			if strings.Contains(row, "\x1b") {
				text = ansi.Strip(row)
			}
			x, start := 0, 0
			for i, r := range text {
				switch r {
				case '─', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘':
				default:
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
			line.Grow(align + 27)
			writeSpaces(&line, align)
			paintAt("│", 0)
		} else {
			pad := 0
			if pads != nil {
				pad = pads[y]
			}
			extra := 0
			if pads != nil {
				extra = 1 + pad
			}
			line.Grow(align + len(row) + extra + 54)
			writeSpaces(&line, align)
			paintAt("│", 0)
			if pads != nil {
				line.WriteByte(' ')
				line.WriteString(row)
				writeSpaces(&line, pad)
			} else {
				line.WriteString(row)
			}
			paintAt("│", width-1)
		}
		rows[y] = line.String()
	}
	return rows
}
