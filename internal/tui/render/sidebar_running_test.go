package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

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
		if got != want {
			t.Errorf("row %d: %q, want %q", i, got, want)
		}
		if i%2 == 1 && !strings.Contains(rows[i], workbenchStyle(strings.TrimLeft(want, "▎ "), workbenchColor(theme.Dim), false)) {
			t.Errorf("detail should be dim: %q", rows[i])
		}
	}
}

func TestActiveBackendAlignment(t *testing.T) {
	sessions := []SessionRow{
		{Project: "agent", Backend: "Pi"},
		{Project: "很长的项目名称", Backend: "Codex", Elapsed: "12m2s"},
	}
	rows := sidebarSessionCards(sessions, 21, 4, testTheme(), 0)
	if got := ansi.Strip(rows[1]); got != "  agent · Pi" {
		t.Fatalf("project and backend: %q", got)
	}
	if got := ansi.Strip(rows[3]); !strings.Contains(got, " · Codex ") || !strings.HasSuffix(got, " 12m2s ") || ansi.StringWidth(got) != 21 {
		t.Fatalf("long project displaced backend or time: %q", got)
	}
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
			if ansi.Strip(got) != ansi.Strip(base) || ansi.StringWidth(got) != width {
				t.Fatalf("working title shifted at width %d frame %d: %q", width, frame, got)
			}
			if width == 36 && !strings.Contains(got, workingTitle(title, frame)) {
				t.Fatalf("ACTIVE title differs from RECENTS at frame %d", frame)
			}
		}
		if width == 36 {
			for _, fixed := range []string{workbenchStyle("+2", workbenchAccent(theme), false), workbenchStyle("Close", workbenchMuted, false)} {
				if !strings.Contains(row(0), fixed) || !strings.Contains(base, fixed) {
					t.Fatalf("non-title cells changed: %q", fixed)
				}
			}
		}
	}
}
