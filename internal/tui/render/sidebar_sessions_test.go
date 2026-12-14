package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func TestSidebarSessionCardsWorkbenchPalette(t *testing.T) {
	sessions := []SessionRow{{ID: "1", Name: "当前会话", Status: "input +2"}, {ID: "2", Name: "other", Status: "idle"}}
	rows := sidebarSessionCards(sessions, 28, 5, testTheme(), 0)
	require.Thatf(t, len(rows) == 4, "expected two complete cards, got %d rows", len(rows))
	for i, want := range []string{"? 当前会话 +2", "  other"} {
		if got := ansi.Strip(rows[i*SidebarSessionRows]); got != want {
			t.Fatalf("row %d: %q, want %q", i, got, want)
		}
	}
	for _, want := range []string{"38;2;200;200;204", "38;2;221;190;112"} {
		if !strings.Contains(strings.Join(rows, "\n"), want) {
			t.Errorf("missing style %q", want)
		}
	}
	for _, row := range append(rows, SessionSectionTitle(), NewSessionLabel(testTheme())) {
		require.Thatf(t, !strings.Contains(row, "\x1b[48;") && !strings.Contains(row, "\x1b[0m"), "background/global reset: %q", row)
	}
	if !strings.Contains(SessionSectionTitle(), "38;2;200;200;204") || !strings.Contains(NewSessionLabel(testTheme()), "38;2;183;145;95") {
		t.Fatal("section labels do not match workbench palette")
	}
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
		if _, ok := themeRGB(color); !ok || color == theme.Background || seen[color] != "" {
			t.Fatalf("%s: invalid or duplicate card color %q (also %s)", name, color, seen[color])
		}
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
				if bg == "" && strings.Contains(row, "\x1b[48;") || bg != "" && !strings.HasPrefix(row, "\x1b[48;2;"+bg+"m") {
					t.Fatalf("card state %+v, row %q", state, row)
				}
			}
		}
	}
}

func TestSidebarSessionCapacityAndWidth(t *testing.T) {
	for _, tc := range []struct{ height, want int }{{0, 0}, {6, 0}, {7, 0}, {8, 1}, {9, 1}, {10, 2}, {11, 2}, {36, 10}} { // one row for the footer
		if got := SidebarSessionCapacity(tc.height); got != tc.want {
			t.Errorf("capacity(%d)=%d, want %d", tc.height, got, tc.want)
		}
	}
	sessions := []SessionRow{{ID: "1", Name: "长名称 👩‍💻 session", Project: "项目名称 👩‍💻", Elapsed: "12m2s", Status: "working +12"}, {ID: "2", Name: "other", Status: "error"}}
	for _, width := range []int{1, 12, 28} {
		for _, height := range []int{0, 1, 2, 3, 4, 5} {
			rows := sidebarSessionCards(sessions, width, height, testTheme(), 0)
			if len(rows) != min(len(sessions), height/SidebarSessionRows)*SidebarSessionRows {
				t.Fatalf("width=%d height=%d: unexpected rows %d", width, height, len(rows))
			}
			for _, row := range rows {
				require.Thatf(t, ansi.StringWidth(row) <= width, "width %d exceeded: %q", width, row)
			}
		}
	}
	if got := ansi.Strip(sidebarSessionCards(sessions, 28, 2, testTheme(), 0)[0]); got != "  长名称 👩‍💻 session +12" {
		t.Fatalf("unexpected working row: %q", got)
	}
}

func TestSelectedSessionCard(t *testing.T) {
	theme := testTheme()
	rows := sidebarSessionCards([]SessionRow{{Name: "会话故障修复", Status: "idle", Selected: true}}, 26, 2, theme, 0)
	if len(rows) != 2 || strings.TrimRight(ansi.Strip(rows[0]), " ") != "▎ 会话故障修复" ||
		!strings.HasPrefix(rows[0], cardBackground(theme)) || ansi.StringWidth(rows[0]) != 26 ||
		!strings.Contains(rows[0], workbenchStyle("▎", workbenchAccent(theme), false)) ||
		!strings.HasPrefix(rows[1], cardBackground(theme)+workbenchStyle("▎ ", workbenchAccent(theme), false)) {
		t.Fatalf("wrong selected row: %q", rows)
	}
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
