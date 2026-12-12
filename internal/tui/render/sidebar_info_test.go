package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSidebarStartsAtProjectSelector(t *testing.T) {
	// Context usage and the Codex mode live in the editor footer, plan usage
	// on the dashboard: nothing precedes the project selector.
	ctx := SidebarContext{History: []string{"recent"}}
	layout := SidebarGeometry(40, ctx)
	rows := strings.Split(ansi.Strip(Sidebar(nil, testTheme(), 36, 40, ctx)), "\n")
	if layout.ProjectRow != 0 || !strings.Contains(rows[0], "Select") || !strings.Contains(rows[layout.NewRow], "+ New") || layout.NewRow != SidebarNewRow+SidebarHistoryRows {
		t.Fatalf("header left a stray row: %+v %q", layout, rows[:4])
	}
	require.That(t, !strings.Contains(rows[layout.HistoryRow], "RECENTS"), "history/action geometry shifted")
	for _, absent := range []string{"Mode", "CTX", "Codex", "Claude", "%"} {
		require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), absent), "unexpected %s", absent)
	}
}

func TestSidebarStatsFitAtEveryHeight(t *testing.T) {
	ctx := SidebarContext{History: []string{"first", "second", "third", "fourth", "fifth"}, Todo: make([]view.PlanStep, 12), OpenCount: 30, OpenOffset: 22, HistoryOffset: 2}
	sessions := make([]SessionRow, 30)
	for i := range sessions {
		sessions[i] = SessionRow{ID: "1", Name: "Open session"}
	}
	for _, height := range []int{1, 2, 3, 4, 5, 6, 7, 8, 16, 24, 40, 60} {
		for _, width := range []int{8, 16, 24, 36} {
			layout := SidebarGeometry(height, ctx)
			raw := Sidebar(sessions, testTheme(), width, height, ctx)
			rows := strings.Split(ansi.Strip(raw), "\n")
			require.Thatf(t, len(rows) == height, "height %d: got %d rows", height, len(rows))
			checkWidth(t, raw, width)
			{
				if layout.ProjectRow != 0 || layout.HistoryCount > 0 && layout.HistoryStart+layout.HistoryCount > height || layout.NewRow >= height || layout.OpenCount > 0 && layout.OpenStart+layout.OpenCount*SidebarSessionRows > height || layout.TodoCount > 0 && layout.TodoStart+layout.TodoCount != layout.UsageRow-1 || height >= 5 && layout.UsageRow != height-1 {
					t.Fatalf("navigation overflows or moved: %+v", layout)
				}
			}
		}
	}
}

func TestSidebarDoesNotDisplayDirectoryOrModel(t *testing.T) {
	ctx := SidebarContext{History: []string{"Selected"}}
	rows := strings.Split(ansi.Strip(Sidebar(nil, testTheme(), 32, 25, ctx)), "\n")
	if strings.Contains(strings.Join(rows, "\n"), "/very/long/") {
		t.Fatalf("directory handling: %q", rows[:5])
	}
	for _, width := range []int{1, 4, 8, 16, 28, 32, 48} {
		checkWidth(t, Sidebar(nil, testTheme(), width, 25), width)
	}
}
