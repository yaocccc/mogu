package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSidebarSessionHoverKeepsNameAndStatus(t *testing.T) {
	for width := 1; width <= 36; width++ {
		session := SessionRow{Name: "long session title", Project: "mogu", Status: "working", Hovered: true}
		row := sidebarSessionCards([]SessionRow{session}, width, 1, workbenchAccent(testTheme()), "")[0]
		require.Thatf(t, strings.HasPrefix(row, cardBackground) && ansi.StringWidth(row) == width, "width %d: %q", width, row)
		require.Thatf(t, width < 3 || strings.Contains(row, workbenchStyle("●", workbenchAccent(testTheme()), false)), "missing working marker: %q", row)
		require.That(t, strings.HasSuffix(ansi.Strip(row), "Close") == (ActiveSessionCloseStart(width) >= 0), "wrong close label visibility")
	}
}
