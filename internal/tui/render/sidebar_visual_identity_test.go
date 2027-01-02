package render

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPlanUsageFooterPreservesShortRegression(t *testing.T) {
	theme := testTheme()
	theme.Warning, theme.Error, theme.Dim = "#d75f00", "#d70000", "#667788"
	meters := QuotaMeters([]view.QuotaMeter{
		{Label: "Codex 7d", Short: "⌘", Percent: 0, Tone: "danger"},
		{Label: "Gemini Models 7d", Short: "✦", Percent: 94},
		{Label: "Claude", Short: "✳", Percent: 62, Tone: "warning"},
	}, time.Unix(1000, 0))
	line := planUsageLine(meters, 40, theme)
	got := ansi.Strip(line)
	require.Thatf(t, got == "⌘ 0% | ✦ 94% | ✳ 62%", "got %q, want identifiable quota line", got)
	require.Thatf(t, planUsageMinWidth(meters) == ansi.StringWidth("⌘ 0% | ✦ 94% | ✳ 62%"), "minWidth=%d", planUsageMinWidth(meters))
	// Tone colors apply to both glyph and percentage; neutral glyph stays muted.
	mustHave(t, line, paint("⌘", theme.Error), paint("0%", theme.Error), paint("✦", theme.Muted), paint("94%", theme.Text), paint("✳", theme.Warning), paint("62%", theme.Warning))

	custom := QuotaMeters([]view.QuotaMeter{
		{Label: "codex-work · Codex 7d", Short: "C1", Percent: 32},
		{Label: "codex-home · Codex 7d", Short: "C2", Percent: 96},
		{Label: "agy · Claude and GPT models 7d", Short: "△", Percent: 94},
	}, time.Unix(1000, 0))
	gotCustom := ansi.Strip(planUsageLine(custom, 40, theme))
	require.Thatf(t, gotCustom == "C1 32% | C2 96% | △ 94%", "got %q", gotCustom)

	// Whole-entry truncation and ellipsis at every width, never splitting a glyph or percentage.
	fullW := ansi.StringWidth(gotCustom)
	require.That(t, ansi.Strip(planUsageLine(custom, fullW, theme)) == gotCustom)
	require.That(t, ansi.Strip(planUsageLine(custom, fullW-1, theme)) == "C1 32% | C2 96% | …")
	require.That(t, ansi.Strip(planUsageLine(custom, 12, theme)) == "C1 32% | …")
	require.That(t, ansi.Strip(planUsageLine(custom, 6, theme)) == "C1 32%")

	// Narrow terminal drops optional Short decoration before hiding the first percentage.
	for _, w := range []int{3, 4, 5} {
		narrow := ansi.Strip(planUsageLine(custom, w, theme))
		require.Thatf(t, narrow == "32%", "width %d: got %q, want bare percentage", w, narrow)
	}
	require.That(t, planUsageLine(custom, 2, theme) == "")

	// Sweep all widths 0..60 with default, custom, CJK wide Short, and no-Short quota meters.
	wide := QuotaMeters([]view.QuotaMeter{
		{Label: "Work", Short: "中1", Percent: 100},
		{Label: "Build", Percent: 88},
	}, time.Unix(1000, 0))
	for _, list := range [][]PlanQuota{meters, custom, wide} {
		for w := 0; w <= 60; w++ {
			out := planUsageLine(list, w, theme)
			require.Thatf(t, ansi.StringWidth(out) <= w, "planUsageLine width %d overflow: %q", w, ansi.Strip(out))
			footer := sidebarFooterLine(SidebarContext{Usage: list, Connected: true, DaemonName: "prod-server"}, w, theme)
			require.Thatf(t, ansi.StringWidth(footer) == w, "sidebarFooterLine width %d got %d: %q", w, ansi.StringWidth(footer), ansi.Strip(footer))
		}
	}
}

func TestSidebarSessionAndRecentVisualIdentityAlignment(t *testing.T) {
	theme := testTheme()
	sessions := []SessionRow{
		{Name: "Optimize session loading", Short: "π", Project: "mogu", Status: "working", Age: "2m", Selected: true},
		{Name: "Fix Web rendering", Short: "⌘", Project: "mogu", Status: "input", Age: "5m"},
		{Name: "实现套餐额度对齐", Short: "△", Project: "mogu", Status: "done"},
		{Name: "Unknown owner fallback", Short: "", Project: "mogu"},
	}
	rows := compactSessionRows(sessions, 36, theme, 0)
	require.That(t, len(rows) == len(sessions), len(rows))
	checkRowsWidth(t, rows, 36)

	// Selection, status and backend markers stay on the same line.
	r0 := ansi.Strip(rows[0])
	for i, want := range []string{
		"▎ π mogu/Optimize session loading ", "⌘ mogu/Fix Web rendering ●", "△ mogu/实现套餐额度对齐 ✓", "mogu/Unknown owner fallback",
	} {
		require.That(t, strings.Join(strings.Fields(ansi.Strip(rows[i])), " ") == want, rows[i])
	}

	// Working title sweep must only animate title, keeping Short muted and unshifted.
	for frame := 0; frame <= 20; frame++ {
		fRows := compactSessionRows(sessions[:1], 36, theme, frame)
		require.Thatf(t, ansi.Cut(ansi.Strip(fRows[0]), 0, 34) == ansi.Cut(r0, 0, 34), "frame %d shifted: %q", frame, ansi.Strip(fRows[0]))
		require.Thatf(t, strings.Contains(fRows[0], workbenchStyle("π", workbenchColor(theme.Muted), false)), "frame %d swept Short: %q", frame, fRows[0])
	}

	// Mixed custom Short widths (C1=2, C2=2, π=1, 中1=3) align titles on one column.
	custom := []SessionRow{
		{Name: "Refactor daemon", Short: "C1", Project: "mogu"},
		{Name: "Investigate quota", Short: "C2", Project: "mogu"},
		{Name: "Update documentation", Short: "π", Project: "mogu"},
		{Name: "中文会话标题对齐", Short: "中1", Project: "mogu"},
	}
	cRows := compactSessionRows(custom, 36, theme, 0)
	checkRowsWidth(t, cRows, 36)
	titles := []string{"Refactor", "Investigate", "Update", "中文"}
	col := -1
	for i, needle := range titles {
		plain := ansi.Strip(cRows[i])
		idx := strings.Index(plain, needle)
		require.Thatf(t, idx > 0, "missing %q in %q", needle, plain)
		prefixW := ansi.StringWidth(plain[:idx])
		if col < 0 {
			col = prefixW
		}
		require.Thatf(t, prefixW == col, "title %d starts at col %d, want %d (%q)", i, prefixW, col, plain)
	}

	// Recents align default and custom Shorts with forks, worktrees, and ages.
	combined := append(custom[:2:2],
		SessionRow{Name: "Pi 中文历史", Short: "π", Age: "2m"},
		SessionRow{Name: "Codex work task", Short: "C1", Age: "5m", Status: "working"},
		SessionRow{Name: "Agy forked child", Short: "△", Age: "12m", Status: "input"},
		SessionRow{Name: "Missing metadata", Age: "1h"})
	ctx := SidebarContext{
		Usage: QuotaMeters([]view.QuotaMeter{
			{Label: "Codex 7d", Short: "C1", Percent: 32},
			{Label: "Gemini Models 7d", Short: "✦", Percent: 94},
		}, time.Unix(1000, 0)),
		Connected:  true,
		DaemonName: "local",
	}
	fullRows := SidebarRows(combined, theme, 40, 26, ctx)
	checkRowsWidth(t, fullRows, 40)
	joined := ansi.Strip(strings.Join(fullRows, "\n"))
	mustHave(t, joined, "C1 mogu/Refactor daemon", "C2 mogu/Investigate quota", "π  Pi 中文历史", "C1 Codex work task", "△  Agy forked child", "C1 32% | ✦ 94%")

	// Exhaustive narrow-width safety: no panics, no negative padding, no line exceeds width.
	for width := 1; width <= 50; width++ {
		r := SidebarRows(sessions, theme, width, 24, ctx)
		checkRowsWidth(t, r, width)
	}
}
