package render

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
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
		{Label: "Codex", RemainingPercent: codex, ResetAt: now.Add(84 * time.Hour), Now: now},
		{Label: "Claude", RemainingPercent: claude, Tone: "warning", ResetAt: now.Add(62 * time.Hour), Now: now},
		{Label: "Fable\x1b[31m\n", RemainingPercent: low, Tone: "danger", ResetAt: now.Add(30 * time.Minute), Now: now},
		{Label: "NoReset", RemainingPercent: 0},
	}
	body := meterRows(quotas, 40, theme)
	plain := strings.Split(ansi.Strip(strings.Join(body, "\n")), "\n")
	want := []string{
		"Codex   " + strings.Repeat("━", 13) + strings.Repeat("─", 8) + " 62%  3d12h",
		"Claude  " + strings.Repeat("━", 20) + strings.Repeat("─", 1) + " 94%  2d14h",
		"Fable   " + strings.Repeat("━", 1) + strings.Repeat("─", 20) + "  4%    30m",
		"NoReset " + strings.Repeat("─", 21) + "  0%       ",
	}
	require.Thatf(t, len(plain) == len(want), "rows: %q", plain)
	for i := range want {
		if plain[i] != want[i] || ansi.StringWidth(plain[i]) != 40 {
			t.Fatalf("row %d:\n%q\n%q", i, plain[i], want[i])
		}
	}
	if !strings.Contains(body[2], paint("━", theme.Error)) || !strings.Contains(body[2], paint("4%", theme.Error)) || strings.Contains(body[0], paint("62%", theme.Warning)) {
		t.Fatalf("low plan not highlighted: %q", body[2])
	}
	if !strings.Contains(body[1], paint("94%", theme.Warning)) || !strings.Contains(body[3], paint("0%", theme.Text)) {
		t.Fatalf("plugin tones overridden by local thresholds: %q", body)
	}
	for width := 1; width <= 60; width++ {
		rows := meterRows(quotas, width, theme)
		for _, row := range rows {
			if ansi.StringWidth(row) > width {
				t.Fatalf("width %d overflow: %q", width, ansi.Strip(row))
			}
		}
		if text := ansi.Strip(strings.Join(rows, "")); width >= 12 && (!strings.Contains(text, "62%") || !strings.Contains(text, "3d12h")) {
			t.Fatalf("width %d lost a value: %q", width, text)
		}
	}
	if rows := meterRows(nil, 40, theme); len(rows) != 0 {
		t.Fatalf("signed-out state: %q", rows)
	}
}

func TestMeterPresetsAndStyledDetails(t *testing.T) {
	th := testTheme()
	th.Error = "#d70000"
	now := time.Unix(12345, 0)
	q := PlanQuota{Label: "测试服务", RemainingPercent: 65, Tone: "danger", Now: now, ResetAt: now.Add(5 * time.Minute)}
	for width := 1; width <= 44; width++ {
		rows := compactMeterRows([]PlanQuota{q}, width, th)
		require.That(t, len(rows) == 1 && ansi.StringWidth(rows[0]) <= width, rows)
		if width >= 18 {
			s := ansi.Strip(rows[0])
			require.That(t, strings.Contains(s, q.Label) && strings.HasSuffix(s, "65% 5m") && !strings.ContainsAny(s, "━─"), s)
			require.That(t, strings.Contains(rows[0], paint("65%", th.Error)), rows)
		}
	}
	q.More = 12
	for w, want := range map[int]string{2: "", 3: "65%", 6: "65%", 7: "65% +12"} {
		require.That(t, ansi.Strip(PlanUsageLine([]PlanQuota{q}, w, th)) == want, w)
	}

	detail := view.PluginFooterDetail{Label: "Jobs", Value: "ok busy", ResetAt: now.Add(time.Hour).UnixMilli(),
		Spans: []view.PluginSpan{{Text: "ok ", Bold: true}, {Text: "busy", Tone: "danger"}}}
	for width := 5; width <= 36; width++ {
		rows := PlanUsageFrame("Build", nil, width, th, PluginDetails([]view.PluginFooterDetail{detail}, now)...)
		for _, row := range rows {
			require.That(t, ansi.StringWidth(row) == width, row)
		}
		if width >= 8 {
			s := strings.Join(rows, "\n")
			require.That(t, strings.Contains(s, paint("busy", th.Error)) && strings.Contains(ansi.Strip(s), "1h0m"), s)
		}
	}
}

func TestSidebarPlanUsageStatusRow(t *testing.T) {
	theme := testTheme()
	theme.Warning, theme.Error, theme.Dim = "#d75f00", "#d70000", "#667788"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	codex, claude, fable := 56., 25., 9.5
	// Colors come only from the plugin's tone: Opus at 0% stays neutral.
	quotas := []PlanQuota{
		{Label: "Codex", Short: "Cx", RemainingPercent: codex, ResetAt: now.Add(74 * time.Hour), Now: now},
		{Label: "Claude", Short: "Cl", RemainingPercent: claude, ResetAt: now.Add(45 * time.Hour), Now: now, Tone: "warning"},
		{Label: "Fable", RemainingPercent: fable, ResetAt: now.Add(45 * time.Hour), Now: now, Tone: "danger"},
		{Label: "Opus", RemainingPercent: 0},
	}
	line := PlanUsageLine(quotas, 40, theme)
	full := "56% | 25% | 10% | 0%"
	if got := ansi.Strip(line); got != full {
		t.Fatalf("status line %q", got)
	}
	for _, want := range []string{paint("56%", theme.Text), paint("25%", theme.Warning), paint("10%", theme.Error), paint("0%", theme.Text), paint(" | ", theme.Dim)} {
		require.Thatf(t, strings.Contains(line, want), "status line lacks %q in %q", want, line)
	}
	require.That(t, !strings.Contains(PlanUsageLine([]PlanQuota{{RemainingPercent: 5}}, 10, theme), theme.Error), "untoned meter used a threshold color")
	cutoff := ansi.StringWidth(full)
	for width, want := range map[int]string{cutoff: full, cutoff - 1: "56% | 25% | 10% | …", 15: "56% | 25% | …", 12: "56% | …", 7: "56% | …", 6: "56%", 2: ""} {
		if got := ansi.Strip(PlanUsageLine(quotas, width, theme)); got != want {
			t.Fatalf("width %d: got %q, want %q", width, got, want)
		}
	}
	for width := 0; width <= 40; width++ {
		require.Thatf(t, ansi.StringWidth(PlanUsageLine(quotas, width, theme)) <= width, "width %d overflow", width)
	}
	// Pinned to the last row, with no separator when there is no plugin panel.
	ctx := SidebarContext{History: []string{"a", "b", "c"}, OpenCount: 3}
	plain := SidebarGeometry(30, ctx)
	ctx.Usage = quotas
	with := SidebarGeometry(30, ctx)
	if plain.UsageRow != 29 || with.UsageRow != 29 || with.NewRow != plain.NewRow || with.HistoryStart != plain.HistoryStart {
		t.Fatalf("usage row geometry: %+v / %+v", plain, with)
	}
	for _, left := range []bool{true, false} {
		ctx.OnLeft = left
		raw := strings.Split(Sidebar(make([]SessionRow, 3), theme, 36, 30, ctx), "\n")
		if !strings.HasSuffix(strings.TrimRight(ansi.Strip(raw[29]), " │"), full) || strings.Contains(raw[29], "\x1b[48;") || len(raw) != 30 {
			t.Fatalf("left=%v usage row %q", left, raw[29])
		}
		if strings.Contains(ansi.Strip(raw[28]), "─") {
			t.Fatalf("unexpected separator above the usage row: %q", raw[28])
		}
		checkWidth(t, strings.Join(raw, "\n"), 36)
	}
	require.That(t, SidebarGeometry(4, ctx).UsageRow == -1, "tiny sidebar kept the footer row")
	frame := PlanUsageFrame("Quota\x1b[31m\n now", quotas, 32, theme)
	text := ansi.Strip(strings.Join(frame, "\n"))
	require.Thatf(t, strings.Contains(strings.Join(frame, ""), paint("10%", theme.Error)) && strings.Contains(strings.Join(frame, ""), paint("0%", theme.Text)) && !strings.Contains(strings.Join(frame, ""), "\x1b[31m"), "detail tones: %q", frame)
	for _, want := range []string{"╭", "Quota now", "Codex  ━━━━━━──── 56%   3d2h", "Claude ━━━─────── 25%  1d21h", "Fable  ━───────── 10%  1d21h", "Opus   ──────────  0%", "╰"} {
		require.Thatf(t, strings.Contains(text, want), "detail lacks %q:\n%s", want, text)
	}
	for _, width := range []int{80, 32, 24, 12, 5} {
		for _, row := range PlanUsageFrame("Plan usage", quotas, width, theme) {
			if w := ansi.StringWidth(row); w != width {
				t.Fatalf("width %d: detail row is %d wide: %q", width, w, ansi.Strip(row))
			}
		}
	}
}
