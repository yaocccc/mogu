package render

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestSidebarSections(t *testing.T) {
	ctx := SidebarContext{ProjectCwd: "/mogu", OpenCount: 3, History: []string{"recent"}, NewKey: "^N", HomeKey: "^H", ResumeKey: "^R"}
	sessions := []SessionRow{
		{Project: "mogu", Status: "working", Elapsed: "1m"},
		{Project: "mogu", Status: "input"},
		{Project: "mogu", Status: "done", Elapsed: "3h"},
	}
	l := SidebarGeometry(30, ctx)
	require.That(t, l.NewRow == 3 && l.HomeRow == 4 && l.OpenHeader == 6 && l.OpenStart == 8 && l.HistoryHeader == 15 && l.HistoryStart == 17, l)
	rows := strings.Split(ansi.Strip(sidebarText(sessions, zhTheme(), 40, 30, ctx)), "\n")
	for y, want := range map[int]string{3: "^N", 4: "^H", 6: "活跃会话", 9: "mogu", 11: "mogu", 13: "mogu", 15: "最近会话", 17: "recent"} {
		require.That(t, strings.Contains(rows[y], want), y, rows[y])
	}
	theme := zhTheme()
	theme.Dim = "#737373"
	raw := sidebarRows(sessions, theme, 40, 30, ctx)
	start, inner := SidebarContentBounds(40, ctx.OnLeft)
	for y, key := range map[int]string{l.NewRow: "^N", l.HomeRow: "^H", l.HistoryHeader: "^R"} {
		require.That(t, strings.HasSuffix(ansi.Cut(rows[y], start, start+inner), key+" "), rows[y])
		require.That(t, strings.Contains(raw[y], workbenchStyle(key, workbenchColor(theme.Dim), false)), raw[y])
	}
	for _, y := range []int{2, 5, 7, 14, 16, 28} {
		require.That(t, strings.Trim(rows[y], " │") == "", rows[y])
	}
	require.That(t, strings.Trim(rows[6], " │") == "活跃会话" && strings.TrimSpace(strings.TrimSuffix(strings.Trim(rows[15], " │"), "^R")) == "最近会话" && strings.HasSuffix(rows[13], "3h  "), rows)
	en := ansi.Strip(sidebarText(sessions, testTheme(), 40, 30, ctx))
	mustHave(t, en, "Active", "Recents", "^R")
	for _, absent := range []string{"Active 3", "Active (", "Recents (", "Recents 1", " · running", "────"} {
		require.That(t, !strings.Contains(en, absent), en)
	}
	ctx.ResumeHover, ctx.OpenHover = true, true
	hover := sidebarRows(sessions, theme, 40, 30, ctx)
	for _, y := range []int{l.OpenHeader, l.HistoryHeader} {
		require.That(t, hover[y] != raw[y] && ansi.Strip(hover[y]) == rows[y], hover[y])
	}
	sessions[0].Project = strings.Repeat("分支👩‍💻", 8)
	for _, left := range []bool{false, true} {
		ctx.OnLeft = left
		for width := 1; width <= 40; width++ {
			checkRowsWidth(t, sidebarRows(sessions, zhTheme(), width, 30, ctx), width)
		}
	}
	ctx.OpenCount = 1
	ctx.History = make([]string, 6)
	short := SidebarGeometry(7, ctx)
	require.That(t, short.OpenCount == 1 && short.OpenHeader == -1 && short.HistoryHeader == -1, short)
}

func TestSidebarNavLabelsAlignWithSessions(t *testing.T) {
	for _, left := range []bool{true, false} {
		for _, home := range []bool{true, false} {
			ctx := SidebarContext{OnLeft: left, OpenCount: 1, History: []string{"Recent title"}, Draft: true, HomeSelected: home, NewSelected: !home}
			layout := SidebarGeometry(30, ctx)
			rows := sidebarRows([]SessionRow{{Name: "Active title", Selected: true}}, testTheme(), 30, 30, ctx)
			column := func(y int, label string) int {
				row := ansi.Strip(rows[y])
				prefix, _, found := strings.Cut(row, label)
				require.That(t, found, row)
				return ansi.StringWidth(prefix)
			}
			nav := Variant(home, layout.HomeRow, layout.NewRow)
			want := column(layout.OpenStart, "Active title")
			require.That(t, column(layout.HistoryStart, "Recent title") == want)
			require.That(t, column(layout.NewRow, "New session") == want && column(layout.HomeRow, "Home") == want, rows[layout.NewRow], rows[layout.HomeRow])
			require.That(t, column(layout.NewRow, "+") == want-2 && column(layout.HomeRow, "⌂") == want-2)
			require.That(t, !strings.Contains(rows[nav], "▎") && column(layout.OpenStart, "▎") == want-2, rows[nav])
			require.That(t, strings.Contains(rows[layout.NewRow], "●") && !strings.Contains(rows[layout.NewRow], "^N") && !strings.Contains(rows[layout.HomeRow], "^H"))
		}
	}
}

func TestSidebarNavBackgroundIncludesLeftPadding(t *testing.T) {
	theme := testTheme()
	bg := cardBackground(theme)
	for _, left := range []bool{true, false} {
		for _, count := range []int{1, 20} {
			for _, hover := range []bool{false, true} {
				ctx := SidebarContext{OnLeft: left, OpenCount: count, NewSelected: !hover, HomeSelected: !hover, NewHover: hover, HomeHover: hover}
				ctx.OpenHover, ctx.ResumeHover = hover, hover
				ctx.NewKey, ctx.HomeKey, ctx.ResumeKey = "^N", "^H", "^R"
				sessions := make([]SessionRow, count)
				sessions[0] = SessionRow{Name: "active", Selected: !hover, Hovered: hover}
				l := SidebarGeometry(30, ctx)
				rows := sidebarRows(sessions, theme, 30, 30, ctx)
				want := backgroundCells(rows[l.OpenStart], bg)
				start, _ := SidebarContentBounds(30, left)
				require.That(t, !want[start-1] && want[start], want)
				want[start-1] = true
				if hover {
					for _, y := range []int{l.OpenHeader, l.HistoryHeader} {
						require.That(t, slices.Equal(backgroundCells(rows[y], bg), want), rows[y])
					}
				}
				for _, y := range []int{l.NewRow, l.HomeRow} {
					if hover {
						focus := SidebarContext{OnLeft: left, FocusRow: y + 1}
						focused := sidebarRows(sessions, theme, 30, 30, focus)[y]
						require.That(t, slices.Equal(backgroundCells(focused, bg), want), focused)
					}
					got := backgroundCells(rows[y], bg)
					require.Thatf(t, slices.Equal(got, want), "left=%t count=%d hover=%t row=%d: %v want %v", left, count, hover, y, got, want)
				}
			}
		}
	}
}

func TestSidebarViewportRows(t *testing.T) {
	sessions := []SessionRow{{Name: "Tab", Project: "agent"}}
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
				rows := strings.Split(ansi.Strip(sidebarText(sessions, testTheme(), w, h, ctx)), "\n")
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
		tabs = append(tabs, SessionRow{Name: "检查布局"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.Frame = i
		sidebarText(tabs, theme, 32, 40, ctx)
	}
}

func TestSidebarStartsAtProjectSelector(t *testing.T) {
	// Context usage and the Codex mode live in the editor footer, plan usage
	// on the dashboard: nothing precedes the project selector.
	ctx := SidebarContext{History: []string{"recent"}}
	layout := SidebarGeometry(40, ctx)
	rows := strings.Split(ansi.Strip(sidebarText(nil, testTheme(), 36, 40, ctx)), "\n")
	require.Thatf(t, layout.ProjectRow == 0 && strings.Contains(rows[0], "Select") && strings.Contains(rows[layout.NewRow], "+ New") && layout.NewRow == 2, "header left a stray row: %+v %q", layout, rows[:4])
	require.That(t, strings.Trim(rows[1], " │") == "" && strings.Contains(rows[layout.HomeRow], "Home") && strings.Contains(rows[layout.HistoryStart], "recent"), "expected a blank row below the project selector")
	for _, absent := range []string{"Mode", "CTX", "Codex", "Claude", "%"} {
		require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), absent), "unexpected %s", absent)
	}
}

func TestSidebarCompactHits(t *testing.T) {
	for _, history := range [][]string{nil, {"one", "two", "three", "four", "five"}} {
		for height := 1; height <= 24; height++ {
			l := SidebarGeometry(height, SidebarContext{ProjectCwd: "/project", History: history, OpenCount: 8})
			if height >= 12 {
				require.That(t, l.HistoryCount == len(history) && l.OpenCount >= 1, l)
			}
			if height >= 20 && len(history) == 0 {
				require.That(t, l.NewRow == 3 && l.HomeRow == 4 && l.OpenStart == 8, l)
			}
			for y := 0; y < height; y++ {
				if y < 2 || y == l.UsageRow || y >= l.HistoryStart && y < l.HistoryStart+l.HistoryCount || y >= l.OpenStart && y < l.OpenStart+l.OpenCount*SidebarSessionRows {
					require.That(t, !l.NewHit(y) && !l.HomeHit(y), l, y)
				}
				require.That(t, !l.NewHit(y) || !l.HomeHit(y), l, y)
			}
		}
	}
}

func TestSidebarStatsFitAtEveryHeight(t *testing.T) {
	ctx := SidebarContext{History: []string{"first", "second", "third", "fourth", "fifth"}, OpenCount: 30, OpenOffset: 22, HistoryOffset: 2}
	sessions := make([]SessionRow, 30)
	for i := range sessions {
		sessions[i] = SessionRow{Name: "Open session"}
	}
	for _, height := range []int{1, 2, 3, 4, 5, 6, 7, 8, 16, 24, 40, 60} {
		for _, width := range []int{8, 16, 24, 36} {
			layout := SidebarGeometry(height, ctx)
			raw := sidebarText(sessions, testTheme(), width, height, ctx)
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
	rows := strings.Split(ansi.Strip(sidebarText(nil, testTheme(), 32, 25, ctx)), "\n")
	require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), "/very/long/"), "directory handling: %q", rows[:5])
	for _, width := range []int{1, 4, 8, 16, 28, 32, 48} {
		checkWidth(t, sidebarText(nil, testTheme(), width, 25), width)
	}
}

func sidebarRows(sessions []SessionRow, theme config.Theme, width, height int, ctx SidebarContext) []string {
	rows, _ := SidebarRowsWithButtons(sessions, theme, width, height, ctx)
	return rows
}

func sidebarText(sessions []SessionRow, theme config.Theme, width, height int, contexts ...SidebarContext) string {
	return strings.Join(sidebarRows(sessions, theme, width, height, at(contexts, 0)), "\n")
}
