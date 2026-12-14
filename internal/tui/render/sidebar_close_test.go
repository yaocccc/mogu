package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSidebarSessionHoverKeepsNameAndStatus(t *testing.T) {
	for width := 1; width <= 36; width++ {
		session := SessionRow{Name: "long session title", Status: "working", Hovered: true}
		row := sidebarSessionCards([]SessionRow{session}, width, SidebarSessionRows, testTheme(), 0)[0]
		require.Thatf(t, strings.HasPrefix(row, cardBackground(testTheme())) && ansi.StringWidth(row) == width, "width %d: %q", width, row)
		require.Thatf(t, strings.HasPrefix(ansi.Strip(row), " "), "unselected running title should have an empty gutter: %q", row)
		require.That(t, strings.HasSuffix(ansi.Strip(row), "Close ") == (ActiveSessionCloseStart(width) >= 0), "wrong close label visibility")
	}
}
