package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func sidebarSessionCards(sessions []SessionRow, width, height int, theme config.Theme, frame int) []string {
	v := sidebarView{ctx: SidebarContext{Frame: frame}, theme: theme, colors: sessionPalette(theme)}
	return v.sessionCards(sessions, width, height)
}

func TestSidebarKeycapsDoNotOverflowActions(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	name := strings.Repeat("1️⃣", 20)
	require.That(t, fit(name, 5) == "1️⃣1️⃣…", "keycap clipped by rune")
	checkRowsWidth(t, sidebarRows(nil, theme, 30, 20, SidebarContext{ProjectName: name, ProjectCwd: "/path/" + name}), 30)
	for _, width := range []int{10, 16, 30} {
		project := ProjectCard(name, name, width, false, false, true, false, theme)
		checkRowsWidth(t, project, width)
		require.That(t, strings.Contains(ansi.Strip(project[0]), projectMoreLabel), "missing project action")
		session := SessionRow{Name: name, Project: name, Status: "working", Elapsed: "1:00", Hovered: true}
		rows := sidebarSessionCards([]SessionRow{session}, width, 2, theme, 0)
		checkRowsWidth(t, rows, width)
		require.That(t, strings.Contains(ansi.Strip(rows[0]), sessionCloseLabel(theme.Language)), "missing close action")
		if width > 10 {
			require.That(t, strings.Contains(rows[0], "1️⃣"), "animation inserted SGR inside a keycap")
		}
	}
}

func TestSidebarSessionCardsPalette(t *testing.T) {
	t.Parallel()
	sessions := []SessionRow{{Name: "当前会话", Status: "input +2"}, {Name: "other", Status: "idle"}}
	rows := sidebarSessionCards(sessions, 28, 5, testTheme(), 0)
	require.Thatf(t, len(rows) == 4, "expected two complete cards, got %d rows", len(rows))
	for i, want := range []string{"? 当前会话 +2", "  other"} {
		got := ansi.Strip(rows[i*SidebarSessionRows])
		require.Thatf(t, got == want, "row %d: %q, want %q", i, got, want)
	}
	for _, want := range []string{"38;2;" + workbenchColor(testTheme().Text), "38;2;" + workbenchColor(testTheme().Warning)} {
		require.Thatf(t, strings.Contains(strings.Join(rows, "\n"), want), "missing style %q", want)
	}
	for _, row := range append(rows, navLabel(false, false, false, testTheme())) {
		require.Thatf(t, !strings.Contains(row, "\x1b[48;") && !strings.Contains(row, "\x1b[0m"), "background/global reset: %q", row)
	}
}

func TestSidebarThemeColors(t *testing.T) {
	t.Parallel()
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
		check(colors.historyRow("recent", 24, SidebarHistoryMeta{Status: "input"}, 0), "?", th.Warning)
		check(colors.historyRow("recent", 24, SidebarHistoryMeta{}, 0), "recent", th.Text)
		sweep := colors.workingTitle("abc", 0)
		check(sweep, "a", th.Muted)
		check(sweep, "b", map[string]string{config.DefaultThemeName: "#aaaaaa", "gradient-amber": "#c2c7cb"}[name])
		check(sweep, "c", th.Text)
		check(navLabel(false, false, false, th), "+", th.Accent)
		check(navLabel(false, true, false, th), "+", th.Accent)
		check(navLabel(false, false, false, th), "New session", th.Text)
		home := navLabel(true, false, false, th)
		check(home, "⌂", th.Text)
		check(home, "Home", th.Text)
		project := ProjectCard("repo", "/repo", 24, false, false, true, false, th)
		check(project[0], "repo", th.Text)
		check(project[1], "/repo", th.Muted)
		for _, tc := range []struct{ state, mark, color string }{{"input", "?", th.Warning}, {"done", "✓", th.Success}, {"error", "●", th.Error}} {
			row := sidebarSessionCards([]SessionRow{{Name: "title", Status: tc.state}}, 24, 2, th, 19)[0]
			check(row, tc.mark, tc.color)
			check(row, "title", th.Text)
		}
	}
}

func TestSidebarNewAccent(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	for _, tc := range []struct{ accent, sgr string }{{"#248259", "\x1b[38;2;36;130;89m"}, {"#e39940", "\x1b[38;2;227;153;64m"}} {
		theme := testTheme()
		theme.Accent = tc.accent
		for _, line := range []string{
			navLabel(false, false, true, theme), SidebarHoverText("+ Add Project…", theme),
			ProjectCard("Project", "/project", 24, true, false, false, false, theme)[0],
		} {
			require.Thatf(t, strings.Contains(line, tc.sgr), "missing theme accent %s on %q", tc.accent, line)
		}
	}
}

func TestCardBackgroundFollowsTheme(t *testing.T) {
	t.Parallel()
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
		rows := sidebarSessionCards([]SessionRow{{Name: "Session", Selected: true}}, 24, 2, theme, 0)
		for _, row := range []string{rows[0], ActiveSessionRow("selected", 24, theme), SidebarHoverRow("hovered", 24, theme), messageBackground("tool", theme)} {
			require.Thatf(t, strings.HasPrefix(row, want), "%s: expected %q, got %q", name, want, row)
		}
	}
}

func TestCardFocus(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	for _, state := range []struct {
		selected, hovered bool
		bg                string
	}{{false, false, ""}, {false, true, "57;64;66"}, {true, false, "57;64;66"}, {true, true, "57;64;66"}} {
		s := SessionRow{Name: "Chat", Selected: state.selected, Hovered: state.hovered}
		for _, rows := range [][]string{
			sidebarSessionCards([]SessionRow{s}, 24, 2, theme, 0),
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
	t.Parallel()
	for _, tc := range []struct{ height, want int }{{0, 0}, {6, 1}, {7, 1}, {8, 1}, {9, 1}, {10, 1}, {11, 1}, {16, 2}, {36, 10}} { // one row for the footer
		// Measure the viewport without limiting it to existing tabs.
		got := SidebarGeometry(tc.height, SidebarContext{OpenCount: 10}).OpenCount
		require.Thatf(t, got == tc.want, "capacity(%d)=%d, want %d", tc.height, got, tc.want)
	}
	sessions := []SessionRow{{Name: "长名称 👩‍💻 session", Project: "项目名称 👩‍💻", Elapsed: "12m2s", Status: "working +12"}, {Name: "other", Status: "error"}}
	for _, width := range []int{1, 12, 28} {
		for _, height := range []int{0, 1, 2, 3, 4, 5} {
			rows := sidebarSessionCards(sessions, width, height, testTheme(), 0)
			require.Thatf(t, len(rows) == min(len(sessions), height/SidebarSessionRows)*SidebarSessionRows, "width=%d height=%d: unexpected rows %d", width, height, len(rows))
			checkRowsWidth(t, rows, width)
		}
	}
	got := ansi.Strip(sidebarSessionCards(sessions, 28, 2, testTheme(), 0)[0])
	require.Thatf(t, got == "  长名称 👩‍💻 session +12", "unexpected working row: %q", got)
}

func TestSelectedSessionCard(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	rows := sidebarSessionCards([]SessionRow{{Name: "会话故障修复", Status: "idle", Selected: true}}, 26, 2, theme, 0)
	require.Thatf(t, len(rows) == 2 && strings.TrimRight(ansi.Strip(rows[0]), " ") == "▎ 会话故障修复" && strings.HasPrefix(rows[0], cardBackground(theme)) && ansi.StringWidth(rows[0]) == 26 && strings.Contains(rows[0], workbenchStyle("▎", workbenchAccent(theme), false)) && strings.HasPrefix(rows[1], cardBackground(theme)+workbenchStyle("▎ ", workbenchAccent(theme), false)), "wrong selected row: %q", rows)
}

func TestCardDetailHostProjectBackend(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		host, project, backend string
		room                   int
		want                   string
	}{
		{"box", "mogu", "", 40, "box · mogu"},
		{"box", "mogu", "Codex", 40, "box · mogu · Codex"},
		{"", "mogu", "Codex", 40, "mogu · Codex"},
		{"box", "", "", 40, "box"},
		// A long host gives way; the project keeps at least half.
		{"very-long-hostname.example", "mogu", "", 16, "very-lon… · mogu"},
		{"very-long-hostname.example", "project-name-long", "Pi", 22, "very-l… · projec… · Pi"},
		{"box", "mogu", "Codex", 6, "Codex"},
	} {
		got := cardDetail(c.host, c.project, c.backend, c.room)
		require.Thatf(t, got == c.want && ansi.StringWidth(got) <= c.room, "%+v: %q", c, got)
	}
	rows := sidebarSessionCards([]SessionRow{{Name: "s", Host: "box", Project: "mogu", Backend: "Pi", Status: "idle"}}, 30, 2, testTheme(), 0)
	require.That(t, strings.Contains(ansi.Strip(rows[1]), "box · mogu · Pi"))
}

func TestSidebarSessionHoverKeepsNameAndStatus(t *testing.T) {
	t.Parallel()
	for width := 1; width <= 36; width++ {
		session := SessionRow{Name: "long session title", Status: "working", Hovered: true}
		row := sidebarSessionCards([]SessionRow{session}, width, SidebarSessionRows, testTheme(), 0)[0]
		require.Thatf(t, strings.HasPrefix(row, cardBackground(testTheme())) && ansi.StringWidth(row) == width, "width %d: %q", width, row)
		require.Thatf(t, strings.HasPrefix(ansi.Strip(row), " "), "unselected running title should have an empty gutter: %q", row)
		showClose := ActiveSessionCloseStart(width) >= 0
		require.That(t, strings.HasSuffix(ansi.Strip(row), "Close ") == showClose, "wrong close label visibility")
		require.That(t, !strings.Contains(row, ""), row)
	}
}

func TestSidebarActiveHeightFollowsCards(t *testing.T) {
	t.Parallel()
	for _, height := range []int{24, 36} {
		ctx := SidebarContext{ProjectCwd: "/project", History: make([]string, 12)}
		ctx.History[0] = "recent"
		for count := 0; count <= 3; count++ {
			ctx.OpenCount = count
			l := SidebarGeometry(height, ctx)
			rows := sidebarRows(make([]SessionRow, count), zhTheme(), 30, height, ctx)
			require.That(t, l.OpenCount == count && l.OpenStart == l.HomeRow+Variant(count == 0, 3, 4), l)
			if count == 0 {
				require.That(t, strings.Contains(rows[l.OpenStart+1], "暂无活跃会话"), rows[l.OpenStart+1])
			}
			require.That(t, strings.Contains(rows[l.HistoryStart], "recent") && l.UsageRow == height-1, l)
			require.That(t, strings.Contains(strings.Join(rows, ""), "暂无活跃会话") == (count == 0), rows)
		}
	}
	short := SidebarGeometry(14, SidebarContext{History: []string{"a", "b", "c", "d"}})
	require.That(t, short.HistoryCount == 4 && short.UsageRow == 13, short)
}

func TestSidebarActiveRecentsGap(t *testing.T) {
	t.Parallel()
	for _, height := range []int{20, 30, 36} {
		for _, count := range []int{2, 3, 6, 15} {
			ctx := SidebarContext{OpenCount: count, History: []string{"recent"}}
			layout := SidebarGeometry(height, ctx)
			rows := sidebarRows(make([]SessionRow, count), testTheme(), 36, height, ctx)
			require.That(t, layout.HistoryStart == 10+2*layout.OpenCount && layout.NewRow == 2 && layout.HomeRow == 3 && layout.OpenStart == 7, layout)
			require.That(t, layout.HistoryCount == 1 && strings.Contains(rows[layout.HistoryStart], "recent"), layout)
			for _, y := range []int{1, 4, 6, layout.HistoryHeader + 1} {
				require.That(t, strings.Trim(ansi.Strip(rows[y]), " │") == "", rows[y])
			}
			require.That(t, strings.Contains(rows[layout.OpenHeader], "Active") && strings.Contains(rows[layout.HistoryHeader], "Recents"), layout)
			for _, label := range []string{"^R", "⌕"} {
				require.That(t, !strings.Contains(strings.Join(rows, ""), label), label)
			}
		}
	}
}

func TestSidebarNewRowActionsMatchHits(t *testing.T) {
	t.Parallel()
	for width := 1; width <= 48; width++ {
		idle := navRow(width, false, false, false, testTheme(), false)
		plain := ansi.Strip(idle)
		require.That(t, width < 3 || strings.HasPrefix(plain, "+ "), plain)
		require.That(t, !strings.Contains(plain, projectMoreLabel), plain)
		row := navRow(width, false, false, true, testTheme(), false)
		require.That(t, ansi.StringWidth(row) == width && ansi.Strip(row) == plain && !strings.Contains(row, "\x1b[48;"), row)
		if width >= 3 {
			require.That(t, row != idle, "missing hover")
		}
	}
}

func TestSidebarNewRowKeepsLayout(t *testing.T) {
	t.Parallel()
	ctx := SidebarContext{History: []string{"recent"}}
	layout := SidebarGeometry(30, ctx)
	rows := sidebarRows(nil, testTheme(), 36, 30, ctx)
	require.That(t, layout.HistoryStart == 12 && layout.NewRow == 2 && layout.HomeRow == layout.NewRow+1, layout)
	require.That(t, strings.Contains(ansi.Strip(rows[layout.NewRow]), "+ New session") && !strings.Contains(rows[layout.NewRow], "^N") && strings.Contains(rows[layout.HomeRow], "Home"))
	checkSelected := func(y int, row string) {
		t.Helper()
		require.That(t, !strings.Contains(row, "▎") && strings.Contains(row, cardBackground(testTheme())), row)
		require.That(t, ansi.Strip(row) == ansi.Strip(rows[y]) && ansi.StringWidth(row) == 36, row)
	}
	ctx.NewSelected = true
	checkSelected(layout.NewRow, sidebarRows(nil, testTheme(), 36, 30, ctx)[layout.NewRow])
	ctx.NewSelected = false
	ctx.HomeHover = true
	hovered := sidebarRows(nil, testTheme(), 36, 30, ctx)
	ctx.HomeHover, ctx.HomeSelected = false, true
	selected := sidebarRows(nil, testTheme(), 36, 30, ctx)
	for i, row := range rows {
		home := i == layout.HomeRow
		require.That(t, (row != hovered[i]) == home && (row != selected[i]) == home, i)
		require.That(t, ansi.Strip(row) == ansi.Strip(hovered[i]), i)
		if home {
			checkSelected(i, selected[i])
			require.That(t, strings.Contains(hovered[i], cardBackground(testTheme())), i)
		}
		require.That(t, ansi.StringWidth(row) == 36 && layout.NewHit(i) == (i >= layout.NewRow-1 && i <= layout.NewRow), i)
		require.That(t, layout.HomeHit(i) == (i == layout.HomeRow || i == layout.HomeRow+1), i)
		if layout.NewHit(i) && i != layout.NewRow {
			require.That(t, strings.Trim(ansi.Strip(row), "│ ") == "", row)
		}
	}
}

func TestActiveProjectAndStatusColumn(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	theme.Dim = "#757575"
	sessions := []SessionRow{
		{Name: "缓存", Project: "agent", Status: "working", Selected: true, Elapsed: "3s"},
		{Name: "修复", Project: "agent", Status: "input", Elapsed: "12m2s"},
		{Name: "优化", Project: "mogu", Status: "done"},
		{Name: "空闲", Project: "mogu", Status: "idle"},
		{Name: "错误", Project: "mogu", Status: "error"},
		{Name: "等待", Project: "mogu", Status: "input", Selected: true},
	}
	rows := sidebarSessionCards(sessions, 16, 12, theme, 0)
	for i, want := range []string{
		"▎ 缓存", "▎ agent      3s ",
		"? 修复", "  agent   12m2s ",
		"✓ 优化", "  mogu",
		"  空闲", "  mogu",
		"● 错误", "  mogu",
		"? 等待", "  mogu",
	} {
		got := ansi.Strip(rows[i])
		if !strings.HasSuffix(want, " ") {
			got = strings.TrimRight(got, " ")
		}
		require.Thatf(t, got == want, "row %d: %q, want %q", i, got, want)
		require.Thatf(t, i%2 != 1 || strings.Contains(rows[i], workbenchStyle(strings.TrimLeft(want, "▎ "), workbenchColor(theme.Dim), false)), "detail should be dim: %q", rows[i])
	}
}

func TestActiveBackendAlignment(t *testing.T) {
	t.Parallel()
	sessions := []SessionRow{
		{Project: "agent", Backend: "Pi"},
		{Project: "很长的项目名称", Backend: "Codex", Elapsed: "12m2s"},
	}
	rows := sidebarSessionCards(sessions, 21, 4, testTheme(), 0)
	got := ansi.Strip(rows[1])
	require.Thatf(t, got == "  agent · Pi", "project and backend: %q", got)
	got = ansi.Strip(rows[3])
	require.Thatf(t, strings.Contains(got, " · Codex ") && strings.HasSuffix(got, " 12m2s ") && ansi.StringWidth(got) == 21, "long project displaced backend or time: %q", got)
}

func TestActiveTitleSweepMatchesRecents(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	const title = "修复 👩‍💻 café 登录"
	for _, width := range []int{1, 7, 12, 36} {
		s := SessionRow{Name: title, Status: "working +2", Hovered: true}
		row := func(frame int) string {
			return sidebarSessionCards([]SessionRow{s}, width, SidebarSessionRows, theme, frame)[0]
		}
		base := row(19)
		for frame := 0; frame <= 26; frame++ {
			got := row(frame)
			require.Thatf(t, ansi.Strip(got) == ansi.Strip(base) && ansi.StringWidth(got) == width, "working title shifted at width %d frame %d: %q", width, frame, got)
			require.Thatf(t, width != 36 || strings.Contains(got, sessionPalette(theme).workingTitle(title, frame)), "ACTIVE title differs from RECENTS at frame %d", frame)
		}
		if width == 36 {
			for _, fixed := range []string{workbenchStyle("+2", workbenchAccent(theme), false), workbenchStyle("Close", workbenchColor(theme.Muted), false)} {
				require.Thatf(t, strings.Contains(row(0), fixed) && strings.Contains(base, fixed), "non-title cells changed: %q", fixed)
			}
		}
	}
}
