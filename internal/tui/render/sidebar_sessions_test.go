package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func TestSidebarKeycapsDoNotOverflowActions(t *testing.T) {
	theme := testTheme()
	name := strings.Repeat("1️⃣", 20)
	require.That(t, fit(name, 5) == "1️⃣1️⃣…", "keycap clipped by rune")
	checkRowsWidth(t, SidebarRows(nil, theme, 30, 20, SidebarContext{ProjectName: name, ProjectCwd: "/path/" + name}), 30)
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

func TestSidebarSessionCardsWorkbenchPalette(t *testing.T) {
	sessions := []SessionRow{{ID: "1", Name: "当前会话", Status: "input +2"}, {ID: "2", Name: "other", Status: "idle"}}
	rows := sidebarSessionCards(sessions, 28, 5, testTheme(), 0)
	require.Thatf(t, len(rows) == 4, "expected two complete cards, got %d rows", len(rows))
	for i, want := range []string{"? 当前会话 +2", "  other"} {
		got := ansi.Strip(rows[i*SidebarSessionRows])
		require.Thatf(t, got == want, "row %d: %q, want %q", i, got, want)
	}
	for _, want := range []string{"38;2;200;200;204", "38;2;221;190;112"} {
		require.Thatf(t, strings.Contains(strings.Join(rows, "\n"), want), "missing style %q", want)
	}
	for _, row := range append(rows, NewSessionLabel(testTheme())) {
		require.Thatf(t, !strings.Contains(row, "\x1b[48;") && !strings.Contains(row, "\x1b[0m"), "background/global reset: %q", row)
	}
	require.That(t, strings.Contains(NewSessionLabel(testTheme()), "38;2;183;145;95"), "section labels do not match workbench palette")
}

func TestSidebarActionsAndHoverFollowTheme(t *testing.T) {
	for _, tc := range []struct{ accent, sgr string }{{"#248259", "\x1b[38;2;36;130;89m"}, {"#e39940", "\x1b[38;2;227;153;64m"}} {
		theme := testTheme()
		theme.Accent = tc.accent
		for _, line := range []string{
			NewSessionLabel(theme), SidebarHoverText("+ Add Project…", theme),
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
		rows := sidebarSessionCards([]SessionRow{{Name: "Session", Selected: true}}, 24, 2, theme, 0)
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
		s := SessionRow{ID: "1", Name: "Chat", Selected: state.selected, Hovered: state.hovered}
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
	for _, tc := range []struct{ height, want int }{{0, 0}, {6, 0}, {7, 0}, {8, 1}, {9, 1}, {10, 2}, {11, 2}, {36, 10}} { // one row for the footer
		// Measure the viewport without limiting it to existing tabs.
		got := SidebarGeometry(tc.height, SidebarContext{OpenCount: 10}).OpenCount
		require.Thatf(t, got == tc.want, "capacity(%d)=%d, want %d", tc.height, got, tc.want)
	}
	sessions := []SessionRow{{ID: "1", Name: "长名称 👩‍💻 session", Project: "项目名称 👩‍💻", Elapsed: "12m2s", Status: "working +12"}, {ID: "2", Name: "other", Status: "error"}}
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
	theme := testTheme()
	rows := sidebarSessionCards([]SessionRow{{Name: "会话故障修复", Status: "idle", Selected: true}}, 26, 2, theme, 0)
	require.Thatf(t, len(rows) == 2 && strings.TrimRight(ansi.Strip(rows[0]), " ") == "▎ 会话故障修复" && strings.HasPrefix(rows[0], cardBackground(theme)) && ansi.StringWidth(rows[0]) == 26 && strings.Contains(rows[0], workbenchStyle("▎", workbenchAccent(theme), false)) && strings.HasPrefix(rows[1], cardBackground(theme)+workbenchStyle("▎ ", workbenchAccent(theme), false)), "wrong selected row: %q", rows)
}

func TestCardDetailHostProjectBackend(t *testing.T) {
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
	for width := 1; width <= 36; width++ {
		session := SessionRow{Name: "long session title", Status: "working", Hovered: true}
		row := sidebarSessionCards([]SessionRow{session}, width, SidebarSessionRows, testTheme(), 0)[0]
		require.Thatf(t, strings.HasPrefix(row, cardBackground(testTheme())) && ansi.StringWidth(row) == width, "width %d: %q", width, row)
		require.Thatf(t, strings.HasPrefix(ansi.Strip(row), " "), "unselected running title should have an empty gutter: %q", row)
		require.That(t, strings.HasSuffix(ansi.Strip(row), "Close ") == (ActiveSessionCloseStart(width) >= 0), "wrong close label visibility")
	}
}

func TestSidebarNewRowActionsMatchHits(t *testing.T) {
	theme := testTheme()
	for width := 0; width <= 40; width++ {
		idle := sidebarNewRow(width, "", theme)
		got := ansi.StringWidth(idle)
		require.Thatf(t, got == width, "width %d: idle row is %d wide", width, got)
		plain := ansi.Strip(idle)
		hasMore := width >= sidebarNewActionsWidth
		require.Thatf(t, !strings.Contains(plain, projectMoreLabel) && !strings.Contains(plain, ">_"), "width %d: idle row shows an action: %q", width, plain)
		require.Thatf(t, width < 18 || strings.HasPrefix(plain, "+ New session"), "width %d: label lost: %q", width, plain)
		require.Thatf(t, width < 3 || strings.HasPrefix(plain, "+ "), "width %d: chat label must lead: %q", width, plain)
		// Hovering the label changes nothing; only the trailing area reveals ⋯.
		if chat := sidebarNewRow(width, SidebarNewChat, theme); chat != idle {
			t.Fatalf("width %d: chat hover restyled the row: %q", width, chat)
		}
		more := sidebarNewRow(width, SidebarNewMore, theme)
		got = ansi.StringWidth(more)
		require.Thatf(t, got == width, "width %d: hovered row is %d wide", width, got)
		mplain := ansi.Strip(more)
		require.Thatf(t, !(hasMore != strings.HasSuffix(mplain, projectMoreLabel) || strings.Contains(mplain, ">_") || hasMore && ansi.Cut(mplain, 0, width-sidebarNewMoreCells) != ansi.Cut(plain, 0, width-sidebarNewMoreCells)), "width %d: more hover %q (idle %q)", width, mplain, plain)
		for _, row := range []string{idle, more} {
			require.Thatf(t, !strings.Contains(row, "\x1b[48;") && !strings.Contains(row, "\x1b[49m"), "width %d: background painted: %q", width, row)
		}
		require.Thatf(t, !hasMore || ansi.Cut(mplain, width-1, width) == projectMoreLabel, "width %d: ⋯ must sit inside its hit area: %q", width, mplain)
	}
}

// Revealing ⋯ keeps the original New session row and its neighbors.
func TestSidebarNewRowKeepsLayout(t *testing.T) {
	sessions := []SessionRow{{ID: "1", Name: "Main", Status: "idle"}}
	for _, onLeft := range []bool{true, false} {
		ctx := SidebarContext{OnLeft: onLeft, History: []string{"recent"}}
		layout := SidebarGeometry(30, ctx)
		idle := strings.Split(Sidebar(sessions, testTheme(), 36, 30, ctx), "\n")
		ctx.NewHover = SidebarNewChat
		chat := strings.Split(Sidebar(sessions, testTheme(), 36, 30, ctx), "\n")
		ctx.NewHover = SidebarNewMore
		hovered := strings.Split(Sidebar(sessions, testTheme(), 36, 30, ctx), "\n")
		require.Thatf(t, layout == SidebarGeometry(30, ctx) && layout.ProjectRow == 0 && layout.NewRow == SidebarNewRow+SidebarHistoryRows && layout.OpenStart == layout.NewRow+2, "hover moved the layout: %+v", layout)
		for i := range idle {
			require.Thatf(t, chat[i] == idle[i] && (i == layout.NewRow || idle[i] == hovered[i]), "hover changed row %d: %q", i, ansi.Strip(hovered[i]))
			require.Thatf(t, ansi.StringWidth(hovered[i]) == 36, "row %d is %d wide", i, ansi.StringWidth(hovered[i]))
		}
		start, inner := SidebarContentBounds(36, onLeft)
		plain := ansi.Strip(idle[layout.NewRow])
		require.Thatf(t, ansi.Cut(plain, start, start+13) == "+ New session" && !strings.Contains(plain, projectMoreLabel), "idle New session row %q", plain)
		got := ansi.Cut(ansi.Strip(hovered[layout.NewRow]), start+inner-1, start+inner)
		require.Thatf(t, got == projectMoreLabel && !strings.Contains(hovered[layout.NewRow], "\x1b[48;"), "hovered New session row %q", ansi.Strip(hovered[layout.NewRow]))
		for _, row := range []int{layout.NewRow - 1, layout.NewRow + 1} {
			require.Thatf(t, strings.Trim(ansi.Strip(idle[row]), "│ ") == "", "row %d next to New session must stay blank: %q", row, ansi.Strip(idle[row]))
		}
		require.That(t, !strings.Contains(strings.Join(idle, "\n"), "WORKSPACE") && !strings.Contains(ansi.Strip(idle[layout.NewRow+1]), "─"), "toolbar or divider returned")
	}
}

func TestActiveProjectAndStatusColumn(t *testing.T) {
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
			require.Thatf(t, width != 36 || strings.Contains(got, workingTitle(title, frame)), "ACTIVE title differs from RECENTS at frame %d", frame)
		}
		if width == 36 {
			for _, fixed := range []string{workbenchStyle("+2", workbenchAccent(theme), false), workbenchStyle("Close", workbenchMuted, false)} {
				require.Thatf(t, strings.Contains(row(0), fixed) && strings.Contains(base, fixed), "non-title cells changed: %q", fixed)
			}
		}
	}
}
