package render

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/view"
)

// Ported from pi-goui render/dashboard_quota_test.go; these rows are also
// used by the sidebar detail.
func TestPlanUsageRows(t *testing.T) {
	theme := testTheme()
	theme.Warning, theme.Error = "#d75f00", "#d70000"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	codex, claude, low := 62., 94.4, 4.
	quotas := []PlanQuota{
		{Label: "Codex", RemainingPercent: &codex, ResetAt: now.Add(84 * time.Hour), Now: now},
		{Label: "Claude", RemainingPercent: &claude, ResetAt: now.Add(62 * time.Hour), Now: now},
		{Label: "Fable\x1b[31m\n", RemainingPercent: &low, ResetAt: now.Add(30 * time.Minute), Now: now},
		{Label: "Unknown"},
	}
	body := planUsageRows(quotas, 40, theme)
	plain := strings.Split(ansi.Strip(strings.Join(body, "\n")), "\n")
	want := []string{
		"Codex   " + strings.Repeat("━", 13) + strings.Repeat("─", 8) + " 62%  3d12h",
		"Claude  " + strings.Repeat("━", 20) + strings.Repeat("─", 1) + " 94%  2d14h",
		"Fable   " + strings.Repeat("━", 1) + strings.Repeat("─", 20) + "  4%    30m",
		"Unknown " + strings.Repeat("─", 21) + "   —      —",
	}
	if len(plain) != len(want) {
		t.Fatalf("rows: %q", plain)
	}
	for i := range want {
		if plain[i] != want[i] || ansi.StringWidth(plain[i]) != 40 {
			t.Fatalf("row %d:\n%q\n%q", i, plain[i], want[i])
		}
	}
	if !strings.Contains(body[2], paint("━", theme.Error)) || !strings.Contains(body[2], paint("4%", theme.Error)) || strings.Contains(body[0], paint("62%", theme.Warning)) {
		t.Fatalf("low plan not highlighted: %q", body[2])
	}
	for _, tc := range []struct {
		percent float64
		color   string
	}{{100, ""}, {25.1, ""}, {25, theme.Warning}, {10.1, theme.Warning}, {10, theme.Error}, {0, theme.Error}} {
		if got := quotaAlert(&tc.percent, theme); got != tc.color {
			t.Fatalf("%g%%: alert %q", tc.percent, got)
		}
	}
	if quotaAlert(nil, theme) != "" {
		t.Fatal("unknown plan raised an alert")
	}
	if !strings.Contains(body[3], paint("—", theme.Muted)) || strings.Contains(body[3], "━") {
		t.Fatalf("unknown plan drew a value: %q", body[3])
	}
	for width := 1; width <= 60; width++ {
		rows := planUsageRows(quotas, width, theme)
		for _, row := range rows {
			if ansi.StringWidth(row) > width {
				t.Fatalf("width %d overflow: %q", width, ansi.Strip(row))
			}
		}
		if text := ansi.Strip(strings.Join(rows, "")); width >= 12 && (!strings.Contains(text, "62%") || !strings.Contains(text, "3d12h")) {
			t.Fatalf("width %d lost a value: %q", width, text)
		}
	}
	if rows := planUsageRows(nil, 40, theme); len(rows) != 1 || ansi.Strip(rows[0]) != "Not signed in to Codex or Claude" {
		t.Fatalf("signed-out state: %q", rows)
	}
}

func TestSidebarPlanUsageStatusRow(t *testing.T) {
	theme := testTheme()
	theme.Warning, theme.Error, theme.Dim = "#d75f00", "#d70000", "#667788"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	codex, claude, fable := 56., 25., 9.5
	quotas := []PlanQuota{
		{Label: "Codex", Short: "Cx", RemainingPercent: &codex, ResetAt: now.Add(74 * time.Hour), Now: now},
		{Label: "Claude", Short: "Cl", RemainingPercent: &claude, ResetAt: now.Add(45 * time.Hour), Now: now},
		{Label: "Fable", RemainingPercent: &fable, ResetAt: now.Add(45 * time.Hour), Now: now},
		{Label: "Opus"},
	}
	line := PlanUsageLine(quotas, 40, theme)
	if got := ansi.Strip(line); got != "󰑐"+strings.Repeat(" ", 11)+"Cx 56%  Cl 25%  Fb 10%  Op —" || ansi.StringWidth(got) != 40 {
		t.Fatalf("status line %q", got)
	}
	for _, want := range []string{paint("󰑐", theme.Dim), paint("Cx ", theme.Muted) + paint("56%", theme.Text), paint("25%", theme.Warning), paint("10%", theme.Error), paint("Op ", theme.Muted) + paint("—", theme.Muted)} {
		if !strings.Contains(line, want) {
			t.Fatalf("status line lacks %q in %q", want, line)
		}
	}
	wide := "󰑐 Cx 56%  Cl 25%  Fb 10%  Op —"
	cutoff := ansi.StringWidth(wide)
	compact := "Cx 56% Cl 25% Fb 10% Op —"
	for width, want := range map[int]string{cutoff: wide, cutoff - 1: "󰑐   " + compact, cutoff - 3: "󰑐 " + compact} {
		if got := ansi.Strip(PlanUsageLine(quotas, width, theme)); got != want {
			t.Fatalf("width %d: got %q, want %q", width, got, want)
		}
	}
	for width := 0; width <= 40; width++ {
		if ansi.StringWidth(PlanUsageLine(quotas, width, theme)) > width {
			t.Fatalf("width %d overflow", width)
		}
	}
	// Pinned to the last row; plan steps above are divided from it.
	ctx := SidebarContext{History: []string{"a", "b", "c"}, Todo: make([]view.PlanStep, 4), OpenCount: 3}
	plain := SidebarGeometry(30, ctx)
	ctx.Usage = quotas
	with := SidebarGeometry(30, ctx)
	if plain.UsageRow != -1 || with.UsageRow != 29 || with.TodoStart+with.TodoCount != 28 || plain.TodoStart+plain.TodoCount != 30 || with.NewRow != plain.NewRow || with.HistoryStart != plain.HistoryStart {
		t.Fatalf("usage row geometry: %+v / %+v", plain, with)
	}
	for _, left := range []bool{true, false} {
		ctx.OnLeft = left
		raw := strings.Split(Sidebar(make([]SessionRow, 3), theme, 36, 30, ctx), "\n")
		if !strings.Contains(ansi.Strip(raw[29]), "Cx 56%  Cl 25%  Fb 10%  Op — ") || strings.Contains(raw[29], "\x1b[48;") || len(raw) != 30 {
			t.Fatalf("left=%v usage row %q", left, raw[29])
		}
		if !strings.Contains(ansi.Strip(raw[28]), strings.Repeat("─", 30)) {
			t.Fatalf("missing separator between the steps and the usage row: %q", raw[28])
		}
		checkWidth(t, strings.Join(raw, "\n"), 36)
	}
	ctx.Todo = nil
	with = SidebarGeometry(30, ctx)
	raw := strings.Split(Sidebar(make([]SessionRow, 3), theme, 36, 30, ctx), "\n")
	if with.UsageRow != 29 || with.TodoCount != 0 || strings.Contains(ansi.Strip(raw[28]), "─") || !strings.Contains(ansi.Strip(raw[29]), "Cx 56%") {
		t.Fatalf("usage row without steps: %+v, %q", with, raw[28])
	}
	if SidebarGeometry(4, ctx).UsageRow != -1 {
		t.Fatal("tiny sidebar kept the usage row")
	}
	frame := PlanUsageFrame(quotas, 32, theme)
	text := ansi.Strip(strings.Join(frame, "\n"))
	for _, want := range []string{"╭", "󰑐 PLAN USAGE", "Codex  ━━━━━━──── 56%   3d2h", "Claude ━━━─────── 25%  1d21h", "Fable  ━───────── 10%  1d21h", "Opus   ──────────   —      —", "╰"} {
		if !strings.Contains(text, want) {
			t.Fatalf("detail lacks %q:\n%s", want, text)
		}
	}
	for _, width := range []int{80, 32, 24, 12, 5} {
		for _, row := range PlanUsageFrame(quotas, width, theme) {
			if w := ansi.StringWidth(row); w != width {
				t.Fatalf("width %d: detail row is %d wide: %q", width, w, ansi.Strip(row))
			}
		}
	}
}
