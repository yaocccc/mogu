package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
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
				require.That(t, l.UsageRow == before.UsageRow && l.OpenCount == before.OpenCount, l)
				if l.PluginCount > 0 {
					require.That(t, l.PluginCount >= 2 && l.PluginStart+l.PluginCount == l.UsageRow-1 && l.OpenStart+l.OpenCount*SidebarSessionRows <= l.PluginRow, l)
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
			}
		}
	}
}

func BenchmarkSidebar(b *testing.B) {
	theme := zhTheme()
	ctx := SidebarContext{ProjectName: "mogu", ProjectCwd: "~/workspace/mogu", DaemonName: "local"}
	var tabs []SessionRow
	for range 12 {
		ctx.History = append(ctx.History, "优化 sidebar")
		tabs = append(tabs, SessionRow{ID: "1", Name: "检查布局"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.Frame = i
		Sidebar(tabs, theme, 32, 40, ctx)
	}
}

func TestSidebarStartsAtProjectSelector(t *testing.T) {
	// Context usage and the Codex mode live in the editor footer, plan usage
	// on the dashboard: nothing precedes the project selector.
	ctx := SidebarContext{History: []string{"recent"}}
	layout := SidebarGeometry(40, ctx)
	rows := strings.Split(ansi.Strip(Sidebar(nil, testTheme(), 36, 40, ctx)), "\n")
	require.Thatf(t, layout.ProjectRow == 0 && strings.Contains(rows[0], "Select") && strings.Contains(rows[layout.NewRow], "+ New") && layout.NewRow == SidebarNewRow, "header left a stray row: %+v %q", layout, rows[:4])
	require.That(t, strings.Trim(rows[1], " │") == "" && strings.Contains(rows[layout.HomeRow], "Home") && strings.Contains(rows[layout.HistoryStart], "recent"), "expected a blank row below the project selector")
	for _, absent := range []string{"Mode", "CTX", "Codex", "Claude", "%"} {
		require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), absent), "unexpected %s", absent)
	}
}

func TestSidebarStatsFitAtEveryHeight(t *testing.T) {
	ctx := SidebarContext{History: []string{"first", "second", "third", "fourth", "fifth"}, OpenCount: 30, OpenOffset: 22, HistoryOffset: 2}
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
				require.Thatf(t, !(layout.ProjectRow != 0 || layout.HistoryCount > 0 && layout.HistoryStart+layout.HistoryCount > height || layout.NewRow >= height || layout.OpenCount > 0 && layout.OpenStart+layout.OpenCount*SidebarSessionRows > height || height >= 5 && layout.UsageRow != height-1), "navigation overflows or moved: %+v", layout)
			}
		}
	}
}

func TestSidebarDoesNotDisplayDirectoryOrModel(t *testing.T) {
	ctx := SidebarContext{History: []string{"Selected"}}
	rows := strings.Split(ansi.Strip(Sidebar(nil, testTheme(), 32, 25, ctx)), "\n")
	require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), "/very/long/"), "directory handling: %q", rows[:5])
	for _, width := range []int{1, 4, 8, 16, 28, 32, 48} {
		checkWidth(t, Sidebar(nil, testTheme(), width, 25), width)
	}
}
