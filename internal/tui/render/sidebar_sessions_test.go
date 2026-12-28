package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func compactSessionRows(rows []SessionRow, width int, theme config.Theme, frame int) []string {
	v := sidebarView{ctx: SidebarContext{Frame: frame}, theme: theme, colors: sessionPalette(theme), width: width + 1, inner: width, layout: SidebarLayout{HistoryCount: len(rows)}}
	v.history(rows)
	return v.rows
}

func TestSidebarKeycapsDoNotOverflowActions(t *testing.T) {
	theme := testTheme()
	name := strings.Repeat("1️⃣", 20)
	require.That(t, fit(name, 5) == "1️⃣1️⃣…", "keycap clipped by rune")
	checkRowsWidth(t, sidebarRows([]SessionRow{{Kind: "project", Name: name, Add: true}}, theme, 30, 20, SidebarContext{DaemonName: name}), 30)
	for _, width := range []int{10, 16, 30} {
		project := ProjectCard(name, name, width, false, false, true, false, theme)
		checkRowsWidth(t, project, width)
		require.That(t, strings.Contains(ansi.Strip(project[0]), projectMoreLabel), "missing project action")
		session := SessionRow{Name: name, Project: name, Status: "working", Age: "1:00", Hovered: true}
		rows := compactSessionRows([]SessionRow{session}, width, theme, 0)
		checkRowsWidth(t, rows, width)
		require.That(t, strings.HasSuffix(ansi.Strip(rows[0]), " "), "missing status")
		if width > 10 {
			require.That(t, strings.Contains(rows[0], "1️⃣"), "animation inserted SGR inside a keycap")
		}
	}
}

func TestSidebarSessionPalette(t *testing.T) {
	sessions := []SessionRow{{Name: "当前会话", Status: "input"}, {Name: "other"}}
	rows := compactSessionRows(sessions, 28, testTheme(), 0)
	require.That(t, len(rows) == 2, rows)
	for i, want := range []string{"  当前会话" + strings.Repeat(" ", 16) + "●", "  other"} {
		got := strings.TrimRight(ansi.Strip(rows[i]), " ")
		require.Thatf(t, got == want, "row %d: %q, want %q", i, got, want)
	}
	for _, want := range []string{"38;2;" + workbenchColor(testTheme().Text), "38;2;" + workbenchColor(testTheme().Warning)} {
		require.Thatf(t, strings.Contains(strings.Join(rows, "\n"), want), "missing style %q", want)
	}
	for _, row := range append(rows, navLabel(false, false, testTheme())) {
		require.Thatf(t, !strings.Contains(row, "\x1b[48;") && !strings.Contains(row, "\x1b[0m"), "background/global reset: %q", row)
	}
}

func TestSidebarThemeColors(t *testing.T) {
	for _, name := range []string{config.DefaultThemeName, "gradient-amber"} {
		th, err := config.LoadTheme(name)
		require.NoError(t, err)
		check := func(row, label, color string) {
			t.Helper()
			if !strings.Contains(row, workbenchStyle(label, workbenchColor(color), false)) {
				t.Errorf("%s: expected %q in %s: %q", name, label, color, row)
			}
		}
		colors := sessionPalette(th)
		check(colors.sessionRow(SessionRow{Name: "recent", Status: "input"}, 24, 0, 0), "●", th.Warning)
		check(colors.sessionRow(SessionRow{Name: "recent"}, 24, 0, 0), "recent", th.Text)
		sweep := colors.workingTitle("abc", 0)
		check(sweep, "a", th.Muted)
		check(sweep, "b", map[string]string{config.DefaultThemeName: "#aaaaaa", "gradient-amber": "#c2c7cb"}[name])
		check(sweep, "c", th.Text)
		check(navLabel(false, false, th), "+", th.Accent)
		check(navLabel(true, false, th), "+", th.Accent)
		check(navLabel(false, false, th), "New session", th.Text)
		project := ProjectCard("repo", "/repo", 24, false, false, true, false, th)
		check(project[0], "repo", th.Text)
		check(project[1], "/repo", th.Muted)
		for _, tc := range []struct{ state, mark, color string }{{"input", "●", th.Warning}, {"done", "✓", th.Success}, {"working", "", th.Accent}} {
			row := compactSessionRows([]SessionRow{{Name: "title", Status: tc.state}}, 24, th, 19)[0]
			check(row, tc.mark, tc.color)
			check(row, "title", th.Text)
		}
	}
}

func TestSidebarNewAccent(t *testing.T) {
	classic, err := config.LoadTheme(config.DefaultThemeName)
	require.NoError(t, err)
	classic.Language = zhTheme().Language
	for _, th := range []config.Theme{classic, zhTheme()} {
		want := th.Accent
		ctx := SidebarContext{NewSelected: true}
		l := SidebarGeometry(30, ctx)
		rows := sidebarRows(nil, th, 30, 30, ctx)
		row := rows[l.NewRow]
		require.That(t, strings.Contains(row, "新会话") && strings.Contains(row, "38;2;"+workbenchColor(want)+"m"), row)
	}
}

func TestSidebarActionsAndHoverFollowTheme(t *testing.T) {
	for _, tc := range []struct{ accent, sgr string }{{"#248259", "\x1b[38;2;36;130;89m"}, {"#e39940", "\x1b[38;2;227;153;64m"}} {
		theme := testTheme()
		theme.Accent = tc.accent
		for _, line := range []string{
			navLabel(false, true, theme), SidebarHoverText("+ Add Project…", theme),
			ProjectCard("Project", "/project", 24, true, false, false, false, theme)[0],
		} {
			require.Thatf(t, strings.Contains(line, tc.sgr), "missing theme accent %s on %q", tc.accent, line)
		}
	}
}

func TestCardBackgroundFollowsTheme(t *testing.T) {
	seen := make(map[string]string)
	for _, name := range config.ThemeNames() {
		theme, err := config.LoadTheme(name)
		require.NoError(t, err)
		theme.MessageStyle = config.MessageStyle2
		color := theme.CardBackground
		_, ok := themeRGB(color)
		require.Thatf(t, ok && color != theme.Background && seen[color] == "", "%s: invalid or duplicate card color %q (also %s)", name, color, seen[color])
		seen[color] = name
		want := "\x1b[48;2;" + workbenchColor(color) + "m"
		rows := compactSessionRows([]SessionRow{{Name: "Session", Selected: true}}, 24, theme, 0)
		for _, row := range []string{rows[0], ActiveSessionRow("selected", 24, theme), SidebarHoverRow("hovered", 24, theme), messageBackground("tool", theme)} {
			require.Thatf(t, strings.HasPrefix(row, want), "%s: expected %q, got %q", name, want, row)
		}
	}
}

func TestCardFocus(t *testing.T) {
	theme := testTheme()
	for _, state := range []struct {
		selected, hovered bool
		bg                string
	}{{false, false, ""}, {false, true, "57;64;66"}, {true, false, "57;64;66"}, {true, true, "57;64;66"}} {
		s := SessionRow{Name: "Chat", Selected: state.selected, Hovered: state.hovered}
		for _, rows := range [][]string{
			compactSessionRows([]SessionRow{s}, 24, theme, 0),
			ProjectCard("Project", "/project", 24, state.selected, false, state.hovered, false, theme),
		} {
			for _, row := range rows {
				bg := state.bg
				require.Thatf(t, !(bg == "" && strings.Contains(row, "\x1b[48;") || bg != "" && !strings.HasPrefix(row, "\x1b[48;2;"+bg+"m")), "card state %+v, row %q", state, row)
			}
		}
	}
}

func TestSidebarSessionCapacityAndWidth(t *testing.T) {
	for _, tc := range []struct{ height, want int }{{0, 0}, {4, 2}, {5, 2}, {6, 3}, {7, 4}, {8, 5}, {9, 5}, {11, 5}, {16, 10}, {36, 30}} {
		got := SidebarGeometry(tc.height, SidebarContext{RowCount: 40}).HistoryCount
		require.Thatf(t, got == tc.want, "capacity(%d)=%d, want %d", tc.height, got, tc.want)
	}
	sessions := []SessionRow{{Name: "长名称 👩‍💻 session", Project: "项目名称 👩‍💻", Age: "12m2s", Status: "working"}, {Name: "other", Status: "input"}}
	for _, width := range []int{1, 12, 28} {
		for height := 0; height <= 5; height++ {
			rows := sidebarRows(sessions, testTheme(), width, height, SidebarContext{})
			require.That(t, len(rows) == height, rows)
			checkRowsWidth(t, rows, width)
		}
	}
}

func TestSelectedSessionRow(t *testing.T) {
	theme := testTheme()
	rows := compactSessionRows([]SessionRow{{Name: "会话故障修复", Selected: true}}, 26, theme, 0)
	require.That(t, len(rows) == 1 && strings.TrimRight(ansi.Strip(rows[0]), " ") == "▎ 会话故障修复" && strings.HasPrefix(rows[0], cardBackground(theme)+workbenchStyle("▎ ", workbenchAccent(theme), false)) && ansi.StringWidth(rows[0]) == 26, rows)
}

func TestSidebarSessionPrefix(t *testing.T) {
	row := SessionRow{Name: "Save", Host: "desk", Project: "repo", Short: "中", Age: "2m"}
	exact := SessionRow{Name: "Title", Host: "box", Project: "repo", Short: "A"}
	require.That(t, ansi.Strip(compactSessionRows([]SessionRow{exact}, 18, testTheme(), 0)[0]) == "  A box repo/Title", "a fitting path was abbreviated")
	longHost := SessionRow{Name: "Save", Host: "very-long-hostname.example", Project: "mogu", Short: "A"}
	line := ansi.Strip(compactSessionRows([]SessionRow{longHost}, 22, testTheme(), 0)[0])
	require.That(t, strings.HasPrefix(line, "  A very-… mogu/Save"), line)
	for width := 1; width <= 48; width++ {
		got := compactSessionRows([]SessionRow{row}, width, testTheme(), 0)[0]
		require.That(t, ansi.StringWidth(got) == width, got)
		if width == 48 {
			require.That(t, strings.HasPrefix(ansi.Strip(got), "  中 desk repo/Save") && strings.HasSuffix(ansi.Strip(got), "2m "), got)
		}
	}
}

func TestSidebarDelegatePrefix(t *testing.T) {
	theme := testTheme()
	rows := []SessionRow{
		{Name: "First", Delegated: true, Short: "π", Selected: true},
		{Name: "Last", Delegated: true, Short: "中", Hovered: true, Status: "input"},
	}
	for width := 1; width <= 28; width++ {
		lines := compactSessionRows(rows, width, theme, 0)
		checkRowsWidth(t, lines, width)
		for i, line := range lines {
			plain := ansi.Strip(line)
			require.That(t, !strings.ContainsAny(plain, "↳├└─"), plain)
			if width == 28 {
				want := []string{"▎   π  First", "    中 Last"}[i]
				require.That(t, strings.HasPrefix(plain, want), plain)
			}
		}
	}
}

func TestSidebarSessionHoverKeepsNameAndStatus(t *testing.T) {
	for width := 1; width <= 36; width++ {
		s := SessionRow{Name: "long session title", Status: "working"}
		idle := compactSessionRows([]SessionRow{s}, width, testTheme(), 0)[0]
		s.Hovered = true
		row := compactSessionRows([]SessionRow{s}, width, testTheme(), 0)[0]
		require.That(t, strings.HasPrefix(row, cardBackground(testTheme())) && ansi.StringWidth(row) == width, row)
		require.That(t, ansi.Strip(idle) == ansi.Strip(row) && strings.HasSuffix(strings.TrimRight(ansi.Strip(row), " "), "") && !strings.Contains(row, "Close"), row)
	}
}

func TestSidebarNewRowActionsMatchHits(t *testing.T) {
	for width := 1; width <= 48; width++ {
		idle := navRow(width, false, false, testTheme(), false)
		plain := ansi.Strip(idle)
		require.That(t, width < 3 || strings.HasPrefix(plain, "+ "), plain)
		require.That(t, !strings.Contains(plain, projectMoreLabel), plain)
		row := navRow(width, false, true, testTheme(), false)
		require.That(t, ansi.StringWidth(row) == width && ansi.Strip(row) == plain && !strings.Contains(row, "\x1b[48;"), row)
		if width >= 3 {
			require.That(t, row != idle, "missing hover")
		}
	}
}

func TestSidebarNewRowKeepsLayout(t *testing.T) {
	ctx := SidebarContext{}
	layout := SidebarGeometry(30, ctx)
	rows := sidebarRows(nil, testTheme(), 36, 30, ctx)
	require.That(t, layout.HistoryStart == 4 && layout.NewRow == 2, layout)
	require.That(t, strings.Contains(ansi.Strip(rows[layout.NewRow]), "+ New session") && !strings.Contains(rows[layout.NewRow], "^N"))
	checkSelected := func(y int, row string) {
		t.Helper()
		require.That(t, !strings.Contains(row, "▎") && strings.Contains(row, cardBackground(testTheme())), row)
		require.That(t, ansi.Strip(row) == ansi.Strip(rows[y]) && ansi.StringWidth(row) == 36, row)
	}
	ctx.NewHover = true
	hovered := sidebarRows(nil, testTheme(), 36, 30, ctx)
	ctx.NewHover, ctx.NewSelected = false, true
	selected := sidebarRows(nil, testTheme(), 36, 30, ctx)
	for i, row := range rows {
		nav := i == layout.NewRow
		require.That(t, (row != hovered[i]) == nav && (row != selected[i]) == nav, i)
		require.That(t, ansi.Strip(row) == ansi.Strip(hovered[i]), i)
		if nav {
			checkSelected(i, selected[i])
			require.That(t, strings.Contains(hovered[i], cardBackground(testTheme())), i)
		}
		require.That(t, ansi.StringWidth(row) == 36 && layout.NewHit(i) == (i >= layout.NewRow-1 && i <= layout.NewRow+1), i)
		if layout.NewHit(i) && i != layout.NewRow {
			require.That(t, strings.Trim(ansi.Strip(row), "│ ") == "", row)
		}
	}
}

func TestSidebarStatusAndAge(t *testing.T) {
	theme := testTheme()
	theme.Dim = "#757575"
	sessions := []SessionRow{
		{Name: "缓存", Project: "agent", Status: "working", Selected: true, Age: "3s"},
		{Name: "修复", Project: "agent", Status: "input", Age: "12m"},
		{Name: "优化", Project: "mogu", Status: "done", Age: "4h"},
		{Name: "空闲", Project: "mogu", Age: "刚刚"},
	}
	rows := compactSessionRows(sessions, 24, theme, 0)
	for i, want := range []string{"▎ agent/缓存 ", "agent/修复 ●", "mogu/优化 ✓ 4h", "mogu/空闲 刚刚"} {
		require.That(t, strings.Join(strings.Fields(ansi.Strip(rows[i])), " ") == want, rows[i])
		require.That(t, ansi.StringWidth(rows[i]) == 24, rows[i])
	}
	require.That(t, strings.Contains(rows[3], workbenchStyle("刚刚", workbenchColor(theme.Dim), false)), rows[3])
}

func TestSidebarProjectSessionIndent(t *testing.T) {
	for _, short := range []string{"", "π"} {
		row := SessionRow{Name: "Saved", Short: short, Indented: true, Age: "2m"}
		got := ansi.Strip(compactSessionRows([]SessionRow{row}, 24, testTheme(), 0)[0])
		require.That(t, strings.HasPrefix(got, Variant(short == "", "    Saved", "  π Saved")) && strings.HasSuffix(got, "2m "), got)
	}
}

func TestSidebarTitleSweepAndLoadingGlyph(t *testing.T) {
	theme := testTheme()
	const title = "修复 👩‍💻 café 登录"
	for _, width := range []int{1, 7, 12, 36} {
		s := SessionRow{Name: title, Status: "working", Hovered: true}
		row := func(frame int) string {
			return compactSessionRows([]SessionRow{s}, width, theme, frame)[0]
		}
		base := row(19)
		for frame := 0; frame <= 26; frame++ {
			got := row(frame)
			require.Thatf(t, ansi.Cut(ansi.Strip(got), 0, max(0, width-2)) == ansi.Cut(ansi.Strip(base), 0, max(0, width-2)) && ansi.StringWidth(got) == width, "working title shifted at width %d frame %d: %q", width, frame, got)
			require.Thatf(t, width != 36 || strings.Contains(got, sessionPalette(theme).workingTitle(title, frame)), "title differs from sweep at frame %d", frame)
		}
		require.That(t, strings.Contains(row(0), loadingGlyph) && strings.Contains(base, loadingGlyph), "working marker changed during the title sweep")
	}
}
