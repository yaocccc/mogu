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

func TestSidebarCompactSessionOrder(t *testing.T) {
	rows := sidebarRows([]SessionRow{{Name: "first", Short: "A"}, {Name: "second", Short: "A"}}, testTheme(), 36, 18, SidebarContext{DaemonName: "desk"})
	plain := ansi.Strip(strings.Join(rows, "\n"))
	mustHave(t, plain, "A first", "A second")
	first := strings.Index(plain, "first")
	second := strings.Index(plain, "second")
	if !strings.Contains(ansi.Strip(rows[0]), "desk") || first < 0 || second <= first || strings.Count(plain[first:second], "\n") != 1 {
		t.Fatalf("want daemon at top and consecutive session rows:\n%s", plain)
	}
}

func TestSidebarSections(t *testing.T) {
	sessions := []SessionRow{
		{Kind: "heading", Name: "进行中", Expanded: true, Grouping: true},
		{Name: "A", Project: "mogu", Status: "working", Age: "1m"},
		{Name: "B", Project: "mogu", Status: "input"},
		{Kind: "heading", Name: "空闲", Expanded: true},
		{Name: "recent", Project: "mogu", Status: "done", Age: "3h"},
	}
	ctx := SidebarContext{RowCount: len(sessions), DaemonName: "desk", NewKey: "^N", HomeKey: "^H"}
	l := SidebarGeometry(30, ctx)
	require.That(t, l.DaemonRow == 0 && l.NewRow == 2 && l.HomeRow == 3 && l.HistoryStart == 5 && l.HistoryCount == 5, l)
	rows := strings.Split(ansi.Strip(sidebarText(sessions, zhTheme(), 40, 30, ctx)), "\n")
	for y, want := range map[int]string{0: "● desk ›", 2: "^N", 3: "^H", 5: "进行中", 6: "mogu/A", 7: "mogu/B", 8: "空闲", 9: "mogu/recent"} {
		require.That(t, strings.Contains(rows[y], want), y, rows[y])
	}
	for _, expanded := range []bool{true, false} {
		sessions[0].Expanded, sessions[3].Expanded = expanded, expanded
		host := SessionRow{Kind: "heading", Name: "desk", HostHeading: true, Expanded: expanded}
		line := ansi.Strip(compactSessionRows([]SessionRow{host}, 20, testTheme(), 0)[0])
		require.That(t, strings.HasPrefix(line, Variant(expanded, "⌄ ", "› ")+"desk"), line)
		lines := sidebarRows(sessions, zhTheme(), 40, 30, ctx)
		for y, name := range map[int]string{5: "进行中", 8: "空闲"} {
			require.That(t, strings.HasPrefix(ansi.Strip(lines[y]), " "+name), lines[y])
		}
	}
	theme := zhTheme()
	theme.Dim = "#737373"
	raw := sidebarRows(sessions, theme, 40, 30, ctx)
	start, inner := SidebarContentBounds(40)
	for y, key := range map[int]string{l.NewRow: "^N", l.HomeRow: "^H"} {
		require.That(t, strings.HasSuffix(ansi.Cut(rows[y], start, start+inner), key+" "), rows[y])
		require.That(t, strings.Contains(raw[y], workbenchStyle(key, workbenchColor(theme.Dim), false)), raw[y])
	}
	for _, y := range []int{1, 4, 10, 28} {
		require.That(t, strings.Trim(rows[y], " │") == "", rows[y])
	}
	for _, absent := range []string{"Mode", "CTX", "Codex", "Claude", "%"} {
		require.Thatf(t, !strings.Contains(strings.Join(rows, "\n"), absent), "unexpected %s", absent)
	}
	require.That(t, strings.HasSuffix(rows[9], "✓ 3h  │"), rows)
	en := ansi.Strip(sidebarText(sessions, testTheme(), 40, 30, ctx))
	mustHave(t, en, "+ New session", "⌂ Home", "Settings")
	for _, absent := range []string{"Active", "Recents", "Close", " · running", "────"} {
		require.That(t, !strings.Contains(en, absent), en)
	}
	sessions[0].Hovered, sessions[3].Hovered = true, true
	hover := sidebarRows(sessions, theme, 40, 30, ctx)
	for _, y := range []int{5, 8} {
		require.That(t, hover[y] != raw[y] && ansi.Strip(hover[y]) == rows[y], hover[y])
	}
	sessions[1].Project = strings.Repeat("分支👩‍💻", 8)

	for width := 1; width <= 40; width++ {
		checkRowsWidth(t, sidebarRows(sessions, zhTheme(), width, 30, ctx), width)
	}
	short := SidebarGeometry(7, ctx)
	require.That(t, short.HistoryCount == 3 && short.HistoryStart == 3, short)
}

func TestSidebarNavLabelsAlignWithSessions(t *testing.T) {
	for _, home := range []bool{true, false} {
		ctx := SidebarContext{RowCount: 2, Draft: true, HomeSelected: home, NewSelected: !home}
		layout := SidebarGeometry(30, ctx)
		rows := sidebarRows([]SessionRow{{Name: "Active title", Selected: true}, {Name: "Recent title"}}, testTheme(), 30, 30, ctx)
		column := func(y int, label string) int {
			row := ansi.Strip(rows[y])
			prefix, _, found := strings.Cut(row, label)
			require.That(t, found, row)
			return ansi.StringWidth(prefix)
		}
		nav := Variant(home, layout.HomeRow, layout.NewRow)
		want := column(layout.HistoryStart, "Active title")
		require.That(t, column(layout.HistoryStart+1, "Recent title") == want)
		require.That(t, column(layout.NewRow, "New session") == want && column(layout.HomeRow, "Home") == want, rows[layout.NewRow], rows[layout.HomeRow])
		require.That(t, column(layout.NewRow, "+") == want-2 && column(layout.HomeRow, "⌂") == want-2)
		require.That(t, !strings.Contains(rows[nav], "▎") && column(layout.HistoryStart, "▎") == want-2, rows[nav])
		require.That(t, strings.Contains(rows[layout.NewRow], "●") && !strings.Contains(rows[layout.NewRow], "^N") && !strings.Contains(rows[layout.HomeRow], "^H"))
	}
}

func TestSidebarNavBackgroundIncludesLeftPadding(t *testing.T) {
	theme := testTheme()
	bg := cardBackground(theme)
	for _, count := range []int{1, 20} {
		for _, hover := range []bool{false, true} {
			ctx := SidebarContext{RowCount: count, NewSelected: !hover, HomeSelected: !hover, NewHover: hover, HomeHover: hover}
			sessions := make([]SessionRow, count)
			sessions[0] = SessionRow{Name: "active", Selected: !hover, Hovered: hover}
			l := SidebarGeometry(30, ctx)
			rows := sidebarRows(sessions, theme, 30, 30, ctx)
			want := backgroundCells(rows[l.HistoryStart], bg)
			start, _ := SidebarContentBounds(30)
			require.That(t, !want[start-1] && want[start], want)
			want[start-1] = true
			for _, y := range []int{l.NewRow, l.HomeRow} {
				if hover {
					focus := SidebarContext{FocusRow: y + 1}
					focused := sidebarRows(sessions, theme, 30, 30, focus)[y]
					require.That(t, slices.Equal(backgroundCells(focused, bg), want), focused)
				}
				got := backgroundCells(rows[y], bg)
				require.Thatf(t, slices.Equal(got, want), "count=%d hover=%t row=%d: %v want %v", count, hover, y, got, want)
			}
		}
	}
}

func TestSidebarViewportRows(t *testing.T) {
	sessions := []SessionRow{{Name: "Tab", Project: "agent"}}
	ctx := SidebarContext{RowCount: 1}
	for mode := 0; mode < 3; mode++ {
		switch mode {
		case 1:
			for range 12 {
				sessions = append(sessions, SessionRow{Name: "Old"})
				ctx.RowCount++
			}
		case 2:
			ctx.Plugins = []view.PluginCard{{Title: "Pinned", Text: "首行\n" + strings.Repeat("宽", 30)}}
		}
		for h := 1; h <= 60; h++ {
			l := SidebarGeometry(h, ctx)
			if len(ctx.Plugins) > 0 {
				base := ctx
				base.Plugins = nil
				before := SidebarGeometry(h, base)
				require.That(t, l.UsageRow == before.UsageRow && l.HistoryStart == before.HistoryStart, l)
				if l.PluginCount > 0 {
					require.That(t, l.PluginCount >= 2 && l.PluginStart+l.PluginCount == l.UsageRow-1 && l.HistoryStart+l.HistoryCount <= l.PluginRow, l)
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
					check(l.HistoryStart, "agent/Tab")
					check(l.HistoryStart+l.HistoryCount-1, sessions[l.HistoryCount-1].Name)
				}
				if l.NewRow >= 0 {
					check(l.NewRow, "+ New")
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

func TestSidebarPluginScrollIndependentOfHistory(t *testing.T) {
	th := testTheme()
	list := view.DisplayBlock{Kind: "list"}
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		list.Rows = append(list.Rows, view.DisplayRow{Key: name, Spans: []view.PluginSpan{{Text: name}}, Action: &view.DisplayAction{ID: name, Label: "Open"}, Checked: new(true)})
	}
	ctx := SidebarContext{RowCount: 40, HistoryOffset: 3, PluginScroll: 100, PluginState: &DisplayState{}, Plugins: []view.PluginCard{{ID: "demo.tasks", Blocks: []view.DisplayBlock{list}}}}
	ctx.LayoutPlugins(27, 24, th)
	l := SidebarGeometry(24, ctx)
	sessions := make([]SessionRow, ctx.RowCount)
	sessions[3].Name = "visible"
	rows, buttons := SidebarRowsWithButtons(sessions, th, 30, 24, ctx)
	require.That(t, l.PluginOffset == 2 && l.PluginCount == 6 && l.HistoryOffset == 3 && strings.Contains(rows[l.HistoryStart], "visible"), l)
	require.That(t, len(buttons) == 6 && buttons[0].Y == l.PluginStart && buttons[0].ActionID == "c" && buttons[5].ActionID == "h", buttons)
	require.That(t, strings.Contains(ansi.Strip(rows[l.PluginStart+5]), "✓ h") && strings.Contains(rows[l.PluginStart+5], "┃"), rows)
}

func TestSidebarCompactHits(t *testing.T) {
	for _, count := range []int{0, 5, 30} {
		for height := 1; height <= 24; height++ {
			l := SidebarGeometry(height, SidebarContext{RowCount: count})
			if height >= 12 {
				require.That(t, l.HistoryCount >= min(5, count), l)
			}
			if height >= 20 && count == 0 {
				require.That(t, l.NewRow == 2 && l.HomeRow == 3 && l.HistoryStart == 5, l)
			}
			for y := 0; y < height; y++ {
				if y == l.DaemonRow || y == l.UsageRow || y >= l.HistoryStart && y < l.HistoryStart+l.HistoryCount {
					require.That(t, !l.NewHit(y) && !l.HomeHit(y), l, y)
				}
				require.That(t, !l.NewHit(y) || !l.HomeHit(y), l, y)
			}
		}
	}
}

func TestSidebarStatsFitAtEveryHeight(t *testing.T) {
	ctx := SidebarContext{RowCount: 30, HistoryOffset: 2}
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
			require.Thatf(t, !(layout.DaemonRow != 0 || layout.HistoryCount > 0 && layout.HistoryStart+layout.HistoryCount > height || layout.NewRow >= height || height >= 5 && layout.UsageRow != height-1), "navigation overflows or moved: %+v", layout)
		}
	}
}

func TestSidebarDoesNotDisplayDirectoryOrModel(t *testing.T) {
	rows := strings.Split(ansi.Strip(sidebarText([]SessionRow{{Name: "Selected"}}, testTheme(), 32, 25)), "\n")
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
