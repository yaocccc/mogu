package render

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"strings"
	"testing"
)

func TestSidebarHistoryHoverPaint(t *testing.T) {
	t.Parallel()
	theme, err := config.LoadTheme(config.DefaultThemeName)
	require.NoError(t, err)
	// Hover adds the active-session background across the whole content
	// width (scrollbar included) and leaves the foreground untouched.
	for _, tc := range []struct {
		width   int
		history []string
	}{{32, []string{"hovered", "plain"}}, {32, []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"}}, {12, []string{"hovered long title", "plain"}}, {4, []string{"x", "y"}}} {
		for hover := -1; hover < 2; hover++ {
			ctx := SidebarContext{History: tc.history}
			idle := strings.Split(sidebarText(nil, theme, tc.width, 20, ctx), "\n")
			ctx.HistoryHovered = hover + 1
			layout := SidebarGeometry(20, ctx)
			rows := strings.Split(sidebarText(nil, theme, tc.width, 20, ctx), "\n")
			start, inner := SidebarContentBounds(tc.width)
			for i := 0; i < layout.HistoryCount; i++ {
				row := rows[layout.HistoryStart+i]
				require.Thatf(t, !strings.Contains(row, "38;2;"+workbenchAccent(theme)) && !strings.Contains(row, "\x1b[1m"), "hover changed the foreground of row %d: %q", i, row)
				require.Thatf(t, ansi.Strip(row) == ansi.Strip(idle[layout.HistoryStart+i]) && ansi.StringWidth(row) == tc.width, "hover changed text or width of row %d", i)
				lit := backgroundCells(row, cardBackground(theme))
				for column := range tc.width {
					want := i+layout.HistoryOffset == hover && column >= start && column < start+inner
					require.Thatf(t, lit[column] == want, "width %d hover %d row %d column %d: background %v", tc.width, hover, i, column, lit[column])
				}
				require.Thatf(t, i+layout.HistoryOffset == hover || row == idle[layout.HistoryStart+i], "row %d restyled without hover", i)
				require.Thatf(t, stripBackground(row, cardBackground(theme)) == idle[layout.HistoryStart+i], "row %d foreground differs apart from background: %q", i, row)
			}
		}
	}
}

// stripBackground removes only the background escapes added by highlighting.
func stripBackground(s, bg string) string {
	return strings.NewReplacer(bg, "", "\x1b[49m", "").Replace(s)
}

// backgroundCells reports, per cell, whether background bg is active.
func backgroundCells(line, bg string) []bool {
	var cells []bool
	on := false
	var state byte
	for len(line) > 0 {
		seq, width, n, next := ansi.DecodeSequence(line, state, nil)
		line, state = line[n:], next
		if seq == bg {
			on = true
		} else if sgrResetsBackground(seq) {
			on = false
		}
		for range width {
			cells = append(cells, on)
		}
	}
	return cells
}

func TestRowHighlightSurvivesResets(t *testing.T) {
	t.Parallel()
	line := paint("a", "#ff0000") + "\x1b[38;2;0;0;0mb\x1b[39m" + "\x1b[0mc\x1b[mdz"
	theme := testTheme()
	got := rowHighlight(line, 8, theme)
	lit := backgroundCells(got, cardBackground(theme))
	require.Thatf(t, ansi.StringWidth(got) == 8 && len(lit) == 8, "width: %q", got)
	for i, on := range lit {
		require.Thatf(t, on, "column %d lost the background: %q", i, got)
	}
	for seq, want := range map[string]bool{"\x1b[m": true, "\x1b[0m": true, "\x1b[49m": true, "\x1b[0;1m": true, "\x1b[38;2;0;0;0m": false, "\x1b[38;5;0m": false, "\x1b[39m": false, "\x1b[1m": false, "x": false} {
		require.Thatf(t, sgrResetsBackground(seq) == want, "%q: want %v", seq, want)
	}
}

func TestSidebarHistoryAgePadding(t *testing.T) {
	t.Parallel()
	for _, count := range []int{1, 40} {
		ctx := SidebarContext{History: make([]string, count), HistoryMeta: []SidebarHistoryMeta{{Age: "12m"}}}
		ctx.History[0] = strings.Repeat("标题", 20)
		l := SidebarGeometry(30, ctx)
		row := ansi.Strip(sidebarRows(nil, testTheme(), 30, 30, ctx)[l.HistoryStart])
		start, inner := SidebarContentBounds(30)
		end := start + inner
		require.That(t, ansi.Cut(row, end-4, end) == "12m " && ansi.StringWidth(row) == 30, row)
		require.That(t, strings.HasSuffix(row, "┃") == (count > l.HistoryCount), row)
		require.That(t, ansi.Cut(row, end, end+1) == " ", row)
	}
}

func TestSidebarRecentWindow(t *testing.T) {
	t.Parallel()
	for _, height := range []int{20, 36, 60} {
		for _, n := range []int{3, 5, 6, 40} {
			ctx := SidebarContext{ProjectCwd: "/project", History: make([]string, n), HistoryOffset: 100}
			ctx.History[n-1] = "last"
			l := SidebarGeometry(height, ctx)
			rows := sidebarRows(nil, zhTheme(), 30, height, ctx)
			require.That(t, l.HistoryCount == min(n, height-15) && l.HistoryOffset == n-l.HistoryCount, l)
			require.That(t, strings.Contains(rows[l.HistoryStart+l.HistoryCount-1], "last"), l)
			require.That(t, strings.Contains(strings.Join(rows, ""), "┃") == (n > l.HistoryCount), l)
			require.That(t, l.HistoryStart == 13 && l.NewRow == 3 && l.UsageRow == height-1, l)
		}
	}
}

func TestSidebarFiveRecentsWithActiveCards(t *testing.T) {
	t.Parallel()
	for _, height := range []int{20, 24, 36} {
		l := SidebarGeometry(height, SidebarContext{ProjectCwd: "/project", OpenCount: 12, History: make([]string, HistoryPreview)})
		require.That(t, l.HistoryCount == 5 && l.OpenCount > 0 && l.HistoryStart+5 <= l.UsageRow, l)
	}
}

func TestSidebarEmptyActiveYieldsToRecents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ height, emptyRows int }{{36, 3}, {15, 3}, {14, 3}, {13, 1}, {12, 1}, {11, 0}, {10, 0}} {
		ctx := SidebarContext{ProjectCwd: "/project", History: []string{"one", "two", "three", "four", "five"}}
		l := SidebarGeometry(tc.height, ctx)
		rows := sidebarRows(nil, zhTheme(), 30, tc.height, ctx)
		require.That(t, l.HistoryCount == 5 && l.UsageRow == tc.height-1 && l.emptyRows == tc.emptyRows, tc, l)
		if tc.emptyRows > 0 {
			require.That(t, strings.Contains(rows[l.OpenStart+tc.emptyRows/2], "暂无活跃会话"), tc, l)
		} else {
			require.That(t, !strings.Contains(strings.Join(rows, ""), "暂无活跃会话"), tc)
		}
	}
}

func TestSidebarScrollUsesDividerColor(t *testing.T) {
	t.Parallel()
	const height = 36
	for _, name := range []string{config.DefaultThemeName, "gradient-amber", "solid-jade"} {
		theme, err := config.LoadTheme(name)
		require.NoError(t, err)
		divider := sidebarDividerLines(height, theme)
		ctx := SidebarContext{History: make([]string, 40), OpenCount: 15}
		l := SidebarGeometry(height, ctx)
		rows := sidebarRows(make([]SessionRow, ctx.OpenCount), theme, 32, height, ctx)
		for _, y := range []int{l.OpenStart, l.OpenStart + 1, l.HistoryStart} {
			want := strings.Replace(divider[y], "│", "┃", 1)
			require.Thatf(t, strings.Contains(rows[y], want), "%s row %d: expected %q in %q", name, y, want, rows[y])
		}
		y := l.HistoryStart + l.HistoryVisible - 1
		require.Thatf(t, strings.HasSuffix(rows[y], divider[y]), "%s track: %q", name, rows[y])
	}
}

func TestSidebarHistoryViewport(t *testing.T) {
	t.Parallel()
	theme, err := config.LoadTheme(config.DefaultThemeName)
	require.NoError(t, err)
	ctx := SidebarContext{History: []string{"first", "second", "third", "fourth", "fifth", "sixth long session name"}, HistoryOffset: 99, HistoryHovered: 6}
	for _, width := range []int{1, 4, 12, 32} {
		layout := SidebarGeometry(8, ctx)
		if layout.HistoryOffset != 2 || layout.HistoryCount != 4 { // the footer takes the last row
			t.Fatal("offset not clamped")
		}
		raw := sidebarText(nil, theme, width, 8, ctx)
		rows := strings.Split(ansi.Strip(raw), "\n")
		for _, row := range rows {
			require.Thatf(t, ansi.StringWidth(row) == width, "width %d: %q", width, row)
		}
		if width == 32 {
			painted := strings.Split(raw, "\n")
			for i := range layout.HistoryCount {
				lit := strings.Contains(painted[layout.HistoryStart+i*SidebarHistoryRows], cardBackground(theme))
				require.Thatf(t, lit == (i == 3), "unexpected hover at viewport row %d", i)
			}
			require.That(t, strings.HasPrefix(rows[layout.HistoryStart], "   third") && strings.HasPrefix(rows[layout.HistoryStart+3*SidebarHistoryRows], "   sixth") && !strings.Contains(ansi.Strip(raw), "second"), "viewport ordinal or offset mismatch")
			require.That(t, strings.HasSuffix(rows[layout.HistoryStart], "│") && strings.HasSuffix(rows[layout.HistoryStart+3*SidebarHistoryRows], "┃"), "scrollbar does not indicate bottom position")
		}
		require.That(t, width != 12 || strings.Contains(rows[layout.HistoryStart+3*SidebarHistoryRows], "…"), "long history name not truncated")
	}
}

func TestSidebarHistoryGeometry(t *testing.T) {
	t.Parallel()
	theme, err := config.LoadTheme(config.DefaultThemeName)
	require.NoError(t, err)
	for _, height := range []int{1, 12, 17, 20, 24, 36, 38} {
		ctx := SidebarContext{History: []string{"recent", "second", "third", "fourth", "fifth", "sixth"}}
		layout := SidebarGeometry(height, ctx)
		rows := strings.Split(ansi.Strip(sidebarText(nil, theme, 32, height, ctx)), "\n")
		require.Thatf(t, len(rows) == height, "height %d: %d rows", height, len(rows))
		for _, row := range rows {
			require.Thatf(t, ansi.StringWidth(row) == 32, "bad width: %q", row)
		}
		require.That(t, layout.HistoryCount == Variant(height == 1, 0, Variant(height < 18, 5, 6)), layout)
		require.That(t, strings.Contains(strings.Join(rows, "\n"), "sixth") == (layout.HistoryCount == 6), "expanded recent viewport")
		if layout.NewRow >= 0 && layout.NewRow < height-1 {
			require.That(t, layout.HomeRow < layout.HistoryStart && strings.Contains(rows[layout.NewRow], "+ New"), "geometry differs from rendering")
			for i := 0; i < layout.HistoryCount; i++ {
				require.That(t, strings.Contains(rows[layout.HistoryStart+i*SidebarHistoryRows], ctx.History[i]), "history row mismatch")
			}
			require.That(t, layout.HomeRow == layout.NewRow+1 && strings.Contains(rows[layout.HomeRow], "Home"), "navigation must precede history")
		}
		require.That(t, !strings.Contains(strings.Join(rows, "\n"), "open card"), "offscreen open session rendered in a separate block")
	}
}

func TestSidebarWorkingTitleAndWaitingMark(t *testing.T) {
	t.Parallel()
	colors := sessionPalette(testTheme())
	const title = "修复 👩‍💻 café 登录"
	for _, width := range []int{1, 7, 12, 30} {
		row := func(state string, frame int) string {
			return colors.historyRow(title, width, SidebarHistoryMeta{Depth: 2, Status: state}, frame)
		}
		idle := ansi.Strip(row("", 0))
		for frame := 0; frame <= 32; frame++ {
			got := ansi.Strip(row("working", frame))
			require.Thatf(t, got == idle, "working title shifted at width %d frame %d: %q", width, frame, got)
			require.That(t, width < 4 || row("input", frame) == row("input", 0) && ansi.Strip(row("input", frame)) == "?"+idle[1:], "waiting marker moved or changed the title")
		}
	}
	got := colors.workingTitle(title, 0)
	require.That(t, strings.HasPrefix(got, workbenchStyle("修", workbenchColor(testTheme().Muted), false)) && got != colors.workingTitle(title, 12), "dim band did not move")
	require.That(t, colors.workingTitle(title, 19) == workbenchStyle(title, workbenchColor(testTheme().Text), false) && colors.workingTitle(title, 26) == colors.workingTitle(title, 0), "sweep did not pause at normal brightness and repeat")
}

func TestSidebarCheckoutPrefix(t *testing.T) {
	t.Parallel()
	colors := sessionPalette(testTheme())
	meta := SidebarHistoryMeta{Depth: 2, Checkout: "fix-PR2", Status: "working"}
	for _, frame := range []int{0, 12, 19} {
		row := colors.historyRow("Saved", 30, meta, frame)
		require.That(t, strings.Contains(row, workbenchStyle("fix-PR2/", colors.muted, false)+colors.workingTitle("Saved", frame)), row)
	}
	meta.Checkout = strings.Repeat("界", 50)
	meta.Status = "input"
	row := ansi.Strip(colors.historyRow("Saved", 22, meta, 0))
	require.That(t, strings.HasPrefix(row, "?") && strings.Contains(row, "↳ ") && strings.HasSuffix(row, "界…/Saved") && ansi.StringWidth(row) <= 22, row)
}

func TestSidebarThreadIndentationBounded(t *testing.T) {
	t.Parallel()
	colors := sessionPalette(testTheme())
	if got := ansi.Strip(colors.historyRow("child", 30, SidebarHistoryMeta{Depth: 2}, 0)); !strings.Contains(got, "  ↳ child") {
		t.Fatalf("lost indentation: %q", got)
	}
	for width := 0; width <= 32; width++ {
		for _, depth := range []int{0, 1, 4, 5000} {
			got := colors.historyRow("a long child title", width, SidebarHistoryMeta{Depth: depth}, 0)
			require.Thatf(t, ansi.StringWidth(got) <= width, "width %d depth %d: %q", width, depth, got)
		}
	}
}
