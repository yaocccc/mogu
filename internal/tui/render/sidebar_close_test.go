package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSidebarSessionHoverKeepsNameAndStatus(t *testing.T) {
	for width := 1; width <= 36; width++ {
		session := SessionRow{Name: "long session title", Project: "mogu", Status: "working", Hovered: true}
		row := sidebarSessionCards([]SessionRow{session}, width, 1, workbenchAccent(testTheme()), "")[0]
		if !strings.HasPrefix(row, cardBackground) || ansi.StringWidth(row) != width {
			t.Fatalf("width %d: %q", width, row)
		}
		if width >= 3 && !strings.Contains(row, workbenchStyle("●", workbenchAccent(testTheme()), false)) {
			t.Fatalf("missing working marker: %q", row)
		}
		if strings.HasSuffix(ansi.Strip(row), "Close") != (ActiveSessionCloseStart(width) >= 0) {
			t.Fatal("wrong close label visibility")
		}
	}
}
