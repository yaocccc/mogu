package render

import (
	"fmt"

	"charm.land/lipgloss/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// messageBackground returns the style2 background SGR for a message kind, or
// "" when nothing is painted (style1/style3, or the assistant). The surface
// is derived from the theme: the panel background (or, without one, a dark
// or light base inferred from the text color) slightly tinted toward the
// accent for user messages and toward the text color for tool results, so it
// stays soft on dark, light and transparent themes alike.
func messageBackground(kind string, theme config.Theme) string {
	if theme.MessageStyle != config.MessageStyle2 || kind == "assistant" {
		return ""
	}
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
	if kind == "user" {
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
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c[0], c[1], c[2])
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
