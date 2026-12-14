package render

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
	"strings"
	"testing"
)

func TestSidebarViewportRows(t *testing.T) {
	sessions := []SessionRow{{ID: "1", Name: "Tab", Project: "agent"}}
	ctx := SidebarContext{OnLeft: true, ProjectCwd: "/project", OpenCount: 1, History: []string{"Old"}}
	for mode := 0; mode < 4; mode++ {
		switch mode {
		case 1:
			for range 12 {
				ctx.History = append(ctx.History, "Old")
			}
			ctx.Todo = make([]view.PlanStep, 4)
		case 2:
			ctx.OnLeft = false
		case 3:
			ctx.Plugins = []view.PluginCard{{Title: "Pinned", Text: "首行\n" + strings.Repeat("宽", 30)}}
		}
		for h := 1; h <= 60; h++ {
			l := SidebarGeometry(h, ctx)
			if len(ctx.Plugins) > 0 {
				base := ctx
				base.Plugins = nil
				before := SidebarGeometry(h, base)
				require.That(t, l.TodoCount == before.TodoCount && l.UsageRow == before.UsageRow && l.OpenCount == before.OpenCount, l)
				if l.PluginCount > 0 {
					require.That(t, l.PluginCount >= 2 && l.PluginStart+l.PluginCount == l.UsageRow-1 && l.TodoStart+l.TodoCount == l.PluginRow, l)
				}
			}
			for _, w := range []int{1, 6, 12, 24, 36} {
				rows := strings.Split(ansi.Strip(Sidebar(sessions, testTheme(), w, h, ctx)), "\n")
				require.That(t, len(rows) == h, h, len(rows))
				for _, row := range rows {
					require.Thatf(t, ansi.StringWidth(row) == w, "w=%d row=%q", w, row)
				}
				if w < 24 {
					continue
				}
				check := func(row int, label string) {
					t.Helper()
					require.Thatf(t, row >= 0 && row < h && strings.Contains(rows[row], label), "%dx%d mode %d row %d want %q: %v %+v", w, h, mode, row, label, rows, l)
				}
				if l.HistoryCount > 0 {
					check(l.HistoryStart, "Old")
					check(l.HistoryStart+l.HistoryCount-1, "Old")
				}
				if l.NewRow >= 0 {
					check(l.NewRow, "+ New")
				}
				if l.OpenCount > 0 {
					check(l.OpenStart, "Tab")
					check(l.OpenStart+1, "agent")
				}
				if l.PluginCount > 0 {
					check(l.PluginStart, "Pinned")
					check(l.PluginStart+1, "首行")
					if l.PluginCount == 3 {
						check(l.PluginStart+2, "…")
					}
				}
				if l.TodoCount > 0 {
					check(l.TodoStart, ".")
				}
			}
		}
	}
}
