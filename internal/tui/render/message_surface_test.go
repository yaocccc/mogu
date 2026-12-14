package render

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func surfaceRGB(t *testing.T, sgr string) [3]float64 {
	t.Helper()
	var r, g, b int
	if _, err := fmt.Sscanf(sgr, "\x1b[48;2;%d;%d;%dm", &r, &g, &b); err != nil {
		t.Fatalf("bad SGR %q", sgr)
	}
	return [3]float64{float64(r), float64(g), float64(b)}
}

func TestMessageBackgroundAdaptsToTheme(t *testing.T) {
	for _, bg := range []string{"#1e1e2e", "#fafafa", ""} {
		theme := config.Theme{MessageStyle: config.MessageStyle2, Background: bg, Text: "#c0c0c0", Accent: "#5fd7ff"}
		if bg == "#fafafa" {
			theme.Text = "#303030"
		}
		for _, kind := range []string{"tool", "edit", "worker"} {
			require.Thatf(t, messageBackground(kind, theme) == cardBackground(theme), "bg %q: %s should match the selected session", bg, kind)
		}
		require.That(t, messageBackground("assistant", theme) == "", "assistant painted")
		base, ok := themeRGB(bg)
		if !ok {
			base = [3]float64{24, 24, 28}
		}
		for _, kind := range []string{"user", "system"} {
			c := surfaceRGB(t, messageBackground(kind, theme))
			for i := range c {
				if d := c[i] - base[i]; d > 40 || d < -40 {
					t.Fatalf("bg %q: surface %v too far from %v", bg, c, base)
				}
			}
		}
	}
	for _, style := range []string{"", config.MessageStyle1, config.MessageStyle3, config.MessageStylePane} {
		theme := config.Theme{MessageStyle: style, Text: "#ffffff"}
		require.Thatf(t, messageBackground("user", theme) == "" && messageBackground("tool", theme) == "", "%q painted", style)
	}
}

func TestMinimalTokenBadgeBesideSummary(t *testing.T) {
	item := view.Item{ID: "t", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls"}`), HasResult: true, EstimatedTokens: 1200}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		theme := testTheme()
		theme.MessageStyle = style
		row := ansi.Strip(toolCallHeader(item, false, theme, 70))
		require.Thatf(t, strings.HasSuffix(row, "Empty result ≈1.2k tok") && !strings.HasSuffix(row, "  "), "%s call %q", style, row)
		group := ansi.Strip(toolGroupHeader([]view.Item{item, item}, false, theme, 70))
		require.Thatf(t, strings.HasSuffix(group, "2 bash ≈2.4k"), "%s group %q", style, group)
		checkWidth(t, toolCallHeader(item, false, theme, 20), 20)
	}
	theme := testTheme()
	theme.MessageStyle = config.MessageStyle1
	if row := ansi.Strip(toolCallHeader(item, false, theme, 70)); strings.Contains(row, "tok") {
		t.Fatalf("style1 changed: %q", row)
	}
}
