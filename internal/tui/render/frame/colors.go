// Package frame owns border palettes and transparent, cell-preserving frames.
package frame

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

const (
	spaces256 = "                                                                                                                                                                                                                                                                "
	rules256  = "────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────"
)

func repeatSpaces(n int) string {
	if n <= 0 {
		return ""
	}
	if n <= len(spaces256) {
		return spaces256[:n]
	}
	return strings.Repeat(" ", n)
}

func writeSpaces(b *strings.Builder, n int) {
	for n > 0 {
		chunk := min(n, len(spaces256))
		b.WriteString(spaces256[:chunk])
		n -= chunk
	}
}

func repeatRule(n int) string {
	if n <= 0 {
		return ""
	}
	if n*3 <= len(rules256) {
		return rules256[:n*3]
	}
	return strings.Repeat("─", n)
}

// Copied from extensions/ui/utils.ts FRAME_COLORS. Variation is by frame edge,
// not message-body text. System has no source palette, so it shares input purple.
var framePalettes = map[string][8]uint32{
	"user":      {0x68d3ae, 0x6ed8b4, 0x79dcbc, 0x87dec3, 0x7bd4b8, 0x6ccdaf, 0x5fc6a5, 0x62ccaa},
	"assistant": {0x78b5ef, 0x80bff5, 0x8ac7f6, 0x91c8ef, 0x85bbe8, 0x77afe0, 0x6ea6dc, 0x71afe6},
	"tool":      {0x71899f, 0x71899f, 0x71899f, 0x71899f, 0x71899f, 0x71899f, 0x71899f, 0x71899f},
	"input":     {0xb6a0e8, 0xbca8ee, 0xc4b0f2, 0xc8b5ef, 0xbda9e7, 0xb19ddd, 0xa892d8, 0xad97df},
}
var frameEdges = map[string]int{"topLeft": 0, "top": 1, "topRight": 2, "right": 3, "bottomRight": 4, "bottom": 5, "bottomLeft": 6, "left": 7}

// Border colors trusted border text with the reference edge palette and
// resets only foreground. Unknown kinds/edges fall back to neutral tool/top.
func Border(kind, edge, text string) string {
	if text == "" {
		return ""
	}
	if kind == "system" {
		kind = "input"
	}
	colors, ok := framePalettes[kind]
	if !ok {
		colors = framePalettes["tool"]
	}
	index, ok := frameEdges[edge]
	if !ok {
		index = frameEdges["top"]
	}
	rgb := colors[index]
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", rgb>>16, rgb>>8&255, rgb&255, text)
}

// Outline adds a border to rows already padded to width-2 cells. Callers
// reserve the first and last row and supply a sanitized, fitted title.
func Outline(kind string, rows []string, width int, rounded bool, title string, themes ...config.Theme) []string {
	return OutlinePadded(kind, rows, nil, 0, width, rounded, title, themes...)
}

// OutlinePadded fuses leading alignment, left/right padding and outer borders
// into one string per row. When pads is non-nil, interior rows hold unpadded
// content that receives one leading space and pads[i] trailing spaces.
func OutlinePadded(kind string, rows []string, pads []int, align, width int, rounded bool, title string, themes ...config.Theme) []string {
	tl, tr, bl, br := "┌", "┐", "└", "┘"
	if rounded {
		tl, tr, bl, br = "╭", "╮", "╰", "╯"
	}
	if width == 1 {
		tr, br = "", ""
	}
	rule := repeatRule(width - 2)
	top := rule
	if title != "" {
		top = "─ " + title + " " + repeatRule(width-5-ansi.StringWidth(title))
	}
	rows[0], rows[len(rows)-1] = tl+top+tr, bl+rule+br
	if _, ok := roles[kind]; !ok {
		// Unknown card kinds keep the reference neutral edge palette.
		left, right := Border(kind, "left", "│"), Border(kind, "right", "│")
		if width == 1 {
			right = ""
		}
		prefix := repeatSpaces(align)
		for i := 1; i < len(rows)-1; i++ {
			if pads != nil {
				var b strings.Builder
				b.Grow(align + len(left) + 1 + len(rows[i]) + pads[i] + len(right))
				b.WriteString(prefix)
				b.WriteString(left)
				b.WriteByte(' ')
				b.WriteString(rows[i])
				writeSpaces(&b, pads[i])
				b.WriteString(right)
				rows[i] = b.String()
			} else {
				rows[i] = prefix + left + rows[i] + right
			}
		}
		rows[0] = prefix + Border(kind, "top", rows[0])
		rows[len(rows)-1] = prefix + Border(kind, "bottom", rows[len(rows)-1])
		return rows
	}
	return gradientPadded(kind, rows, pads, align, width, themes...)
}

// Panel fits the body to a fixed rectangle. Height includes both borders.
// Style is applied to each fitted row, excluding the padding.
type Panel struct {
	Kind          string
	Width, Height int
	Rounded       bool
	Ellipsis      string
	Style         func(int, string) string
}

func (p Panel) Rows(body []string, themes ...config.Theme) []string {
	if p.Width < 1 {
		return nil
	}
	pad := ""
	if p.Width >= 4 {
		pad = " "
	}
	inner := max(0, p.Width-2-2*len(pad))
	rows := make([]string, max(2, p.Height))
	for i := range len(rows) - 2 {
		line := ""
		if i < len(body) && inner > 0 {
			line = ansi.Truncate(body[i], inner, p.Ellipsis)
		}
		line += strings.Repeat(" ", max(0, inner-ansi.StringWidth(line)))
		if p.Style != nil {
			line = p.Style(i, line)
		}
		rows[i+1] = pad + line + pad
	}
	return Outline(p.Kind, rows, p.Width, p.Rounded, "", themes...)
}

// Box frames the editor without changing the viewport geometry.
func Box(kind string, body []string, width int, themes ...config.Theme) []string {
	return Panel{Kind: kind, Width: width, Height: len(body) + 2}.Rows(body, themes...)
}
