package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSessionCardProject(t *testing.T) {
	for width, want := range map[int]string{6: "  ○ T…", 10: "  ○ Title", 14: "  ○ lon… Title", 30: "  ○ long-project Title"} {
		s := SessionRow{Status: "idle", Name: "Title", Project: "long-project"}
		row := sidebarSessionCards([]SessionRow{s}, width, 1, workbenchAccent(testTheme()), "")[0]
		if got := ansi.Strip(row); got != want {
			t.Fatalf("%d: %q, want %q", width, got, want)
		}
		if width == 30 && !strings.Contains(row, workbenchStyle("long-project", workbenchMuted, false)+" "+workbenchStyle("Title", workbenchText, false)) {
			t.Fatalf("project and title styles: %q", row)
		}
	}
}
