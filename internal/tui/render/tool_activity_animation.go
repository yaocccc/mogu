package render

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
)

var activityCallLabel = regexp.MustCompile(`[›⌄⋯] [0-9]+ calls`)

// AnimateToolActivity overlays a highlight on the original foreground colors.
// It never dims semantic colors or changes the cached, selectable document.
func AnimateToolActivity(row string, theme config.Theme, frame int) string {
	plain := ansi.Strip(row)
	location := activityCallLabel.FindStringIndex(plain)
	if location == nil {
		return row
	}
	start := ansi.StringWidth(plain[:location[0]]) + 2 // Keep the status marker in its original color.
	end := ansi.StringWidth(strings.TrimRight(plain, " │"))
	return animateForeground(row, theme, frame, start, end)
}

// AnimateWorkingLine sweeps a soft dim band across normal text. Unlike tool
// activity it never adds a highlight or borrows the input border palette.
func AnimateWorkingLine(row string, theme config.Theme, frame int) string {
	plain := ansi.Strip(row)
	normal, ok := themeRGB(theme.Text)
	dim, hasDim := themeRGB(visualDim(theme))
	if !ok || !hasDim || plain == "" {
		return paint(plain, theme.Text)
	}
	sweep := highlightSweep(frame, ansi.StringWidth(plain))
	var out strings.Builder
	var previous [3]int
	column := 0
	for seq, cells := range sequences(plain) {
		blend := sweep(column)
		var color [3]int
		for c := range color {
			color[c] = int(math.Round(normal[c] + (dim[c]-normal[c])*blend))
		}
		if out.Len() == 0 || color != previous {
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm", color[0], color[1], color[2])
			previous = color
		}
		out.WriteString(seq)
		column += cells
	}
	out.WriteString("\x1b[39m")
	return out.String()
}

func animateForeground(row string, theme config.Theme, frame, start, end int) string {
	sweep := highlightSweep(frame, end-start)
	palette, _ := frames.Palette(theme.FramePreset, "assistant")
	if palette[0] == palette[1] {
		return row
	}
	baseColor, _ := strconv.ParseUint(strings.TrimPrefix(theme.Text, "#"), 16, 24)
	if len(theme.Text) != 7 {
		baseColor = 0xc8c8cc
	}
	defaultRGB := [3]int{int(baseColor >> 16), int(baseColor >> 8 & 255), int(baseColor & 255)}
	rgb, restore := defaultRGB, "\x1b[39m"
	var out strings.Builder
	column := 0
	for seq, width := range sequences(row) {
		if width == 0 {
			// Track foreground changes while leaving all original ANSI attributes intact.
			if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
				params := strings.Split(seq[2:len(seq)-1], ";")
				for i := 0; i < len(params); i++ {
					code, _ := strconv.Atoi(params[i])
					switch {
					case code == 0 || code == 39:
						rgb, restore = defaultRGB, "\x1b[39m"
					case code == 38 && i+4 < len(params) && params[i+1] == "2":
						for c := range rgb {
							rgb[c], _ = strconv.Atoi(params[i+2+c])
						}
						restore = "\x1b[" + strings.Join(params[i:i+5], ";") + "m"
						i += 4
					case code == 38 && i+2 < len(params) && params[i+1] == "5":
						index, _ := strconv.Atoi(params[i+2])
						r, g, b, _ := ansi.IndexedColor(index).RGBA()
						rgb = [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
						restore = "\x1b[" + strings.Join(params[i:i+3], ";") + "m"
						i += 2
					case (code == 48 || code == 58) && i+4 < len(params) && params[i+1] == "2":
						i += 4
					case (code == 48 || code == 58) && i+2 < len(params) && params[i+1] == "5":
						i += 2
					case code >= 30 && code <= 37 || code >= 90 && code <= 97:
						index := Variant(code >= 90, code-90+8, code-30)
						r, g, b, _ := ansi.BasicColor(index).RGBA()
						rgb = [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
						restore = fmt.Sprintf("\x1b[%dm", code)
					}
				}
			}
			out.WriteString(seq)
			continue
		}
		if blend := sweep(column - start); column >= start && column < end && blend > 0 {
			var highlight [3]int
			for c := range highlight {
				// Tint toward a pale assistant accent, but never darken the base color.
				target := math.Max(float64(rgb[c]), float64(palette[1][c])*0.5+127.5)
				highlight[c] = int(math.Round(float64(rgb[c]) + (target-float64(rgb[c]))*blend))
			}
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm%s%s", highlight[0], highlight[1], highlight[2], seq, restore)
		} else {
			out.WriteString(seq)
		}
		column += width
	}
	return out.String()
}

// Match the working message's 15 shared 80ms ticks (1.2s including its pause).
const todoSweepPeriod = 15

func highlightSweep(frame, width int) func(int) float64 {
	phase := (frame % todoSweepPeriod) * 20 / 15
	center := -2 + float64(width+3)*float64(phase)/16
	return func(column int) float64 {
		if phase < 17 {
			distance := (float64(column) - center) / 2.0
			if blend := math.Exp(-0.5*distance*distance) * 0.9; blend > 0.01 {
				return blend
			}
		}
		return 0
	}
}

// animateTodoText uses the working message's sweep with a lower neutral-gray
// highlight. Only the task text is passed to this sweep.
func animateTodoText(content string, frame int) string {
	plain := ansi.Strip(content)
	sweep := highlightSweep(frame, ansi.StringWidth(plain))
	var out strings.Builder
	column := 0
	for seq, cells := range sequences(plain) {
		gray := 136 + int(math.Round((190-136)*sweep(column)))
		fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%dm%s\x1b[39m", gray, gray, gray, seq)
		column += cells
	}
	return out.String()
}
