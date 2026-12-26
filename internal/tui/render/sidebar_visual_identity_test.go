package render

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPlanUsageFooterPreservesShortRegression(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	theme.Warning, theme.Error, theme.Dim = "#d75f00", "#d70000", "#667788"
	meters := PluginMeters([]view.PluginMeter{
		{Label: "Codex 7d", Short: "❯", Percent: 0, Tone: "danger"},
		{Label: "Gemini Models 7d", Short: "✦", Percent: 94},
		{Label: "Claude", Short: "✳", Percent: 62, Tone: "warning"},
	}, time.Unix(1000, 0))
	line := planUsageLine(meters, 40, theme)
	got := ansi.Strip(line)
	require.Thatf(t, got == "❯ 0% | ✦ 94% | ✳ 62%", "got %q, want identifiable quota line", got)
	require.Thatf(t, planUsageMinWidth(meters) == ansi.StringWidth("❯ 0% | ✦ 94% | ✳ 62%"), "minWidth=%d", planUsageMinWidth(meters))
	// Tone colors apply to both glyph and percentage; neutral glyph stays muted.
	mustHave(t, line, paint("❯", theme.Error), paint("0%", theme.Error), paint("✦", theme.Muted), paint("94%", theme.Text), paint("✳", theme.Warning), paint("62%", theme.Warning))

	custom := PluginMeters([]view.PluginMeter{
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

	// Sweep all widths 0..60 with default, custom, CJK wide Short, and no-Short plugin meters.
	wide := PluginMeters([]view.PluginMeter{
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
	t.Parallel()
	theme := testTheme()
	sessions := []SessionRow{
		{Name: "Optimize session loading", Short: "π", Project: "mogu", Status: "working", Elapsed: "2m", Selected: true},
		{Name: "Fix Web rendering", Short: "❯", Project: "mogu", Status: "input +2", Elapsed: "5m"},
		{Name: "实现套餐额度对齐", Short: "△", Project: "mogu", Status: "done"},
		{Name: "Unknown owner fallback", Short: "", Project: "mogu", Status: "error"},
	}
	rows := sidebarSessionCards(sessions, 36, len(sessions)*SidebarSessionRows, theme, 0)
	require.That(t, len(rows) == len(sessions)*SidebarSessionRows, len(rows))
	checkRowsWidth(t, rows, 36)

	// Selected gutter, status markers, unread count, and aligned titles are preserved.
	r0 := ansi.Strip(rows[0])
	r1 := ansi.Strip(rows[1])
	r2 := ansi.Strip(rows[2])
	r4 := ansi.Strip(rows[4])
	r6 := ansi.Strip(rows[6])
	require.Thatf(t, strings.HasPrefix(r0, "▎ π Optimize session loading"), "row0=%q", r0)
	require.Thatf(t, strings.HasPrefix(r1, "▎   mogu") && strings.HasSuffix(r1, " 2m "), "row1=%q", r1)
	require.Thatf(t, strings.HasPrefix(r2, "? ❯ Fix Web rendering +2"), "row2=%q", r2)
	require.Thatf(t, strings.HasPrefix(r4, "✓ △ 实现套餐额度对齐"), "row4=%q", r4)
	require.Thatf(t, strings.HasPrefix(r6, "●   Unknown owner fallback"), "row6=%q", r6)

	// Working title sweep must only animate title, keeping Short muted and unshifted.
	for frame := 0; frame <= 20; frame++ {
		fRows := sidebarSessionCards(sessions[:1], 36, 2, theme, frame)
		require.Thatf(t, ansi.Strip(fRows[0]) == r0, "frame %d shifted: %q", frame, ansi.Strip(fRows[0]))
		require.Thatf(t, strings.Contains(fRows[0], workbenchStyle("π", workbenchColor(theme.Muted), false)), "frame %d swept Short: %q", frame, fRows[0])
	}

	// Mixed custom Short widths (C1=2, C2=2, π=1, 中1=3) align titles on one column.
	custom := []SessionRow{
		{Name: "Refactor daemon", Short: "C1", Project: "mogu", Status: "idle"},
		{Name: "Investigate quota", Short: "C2", Project: "mogu", Status: "idle"},
		{Name: "Update documentation", Short: "π", Project: "mogu", Status: "idle"},
		{Name: "中文会话标题对齐", Short: "中1", Project: "mogu", Status: "idle"},
	}
	cRows := sidebarSessionCards(custom, 36, len(custom)*SidebarSessionRows, theme, 0)
	checkRowsWidth(t, cRows, 36)
	titles := []string{"Refactor", "Investigate", "Update", "中文"}
	col := -1
	for i, needle := range titles {
		plain := ansi.Strip(cRows[i*SidebarSessionRows])
		idx := strings.Index(plain, needle)
		require.Thatf(t, idx > 0, "missing %q in %q", needle, plain)
		prefixW := ansi.StringWidth(plain[:idx])
		if col < 0 {
			col = prefixW
		}
		require.Thatf(t, prefixW == col, "title %d starts at col %d, want %d (%q)", i, prefixW, col, plain)
	}

	// Recents align default and custom Shorts with forks, worktrees, and ages.
	ctx := SidebarContext{
		ProjectName: "mogu",
		ProjectCwd:  "/repo/mogu",
		History:     []string{"Pi 中文历史", "Codex work task", "Agy forked child", "Missing metadata"},
		HistoryMeta: []SidebarHistoryMeta{
			{Short: "π", Age: "2m"},
			{Short: "C1", Age: "5m", Status: "working"},
			{Short: "△", Age: "12m", Depth: 1, Status: "input"},
			{Short: "", Age: "1h"},
		},
		Usage: PluginMeters([]view.PluginMeter{
			{Label: "Codex 7d", Short: "C1", Percent: 32},
			{Label: "Gemini Models 7d", Short: "✦", Percent: 94},
		}, time.Unix(1000, 0)),
		Connected:  true,
		DaemonName: "local",
	}
	fullRows, _ := SidebarRowsWithButtons(custom[:2], theme, 40, 26, ctx)
	checkRowsWidth(t, fullRows, 40)
	joined := ansi.Strip(strings.Join(fullRows, "\n"))
	mustHave(t, joined, "C1 Refactor daemon", "C2 Investigate quota", "π  Pi 中文历史", "C1 Codex work task", "? ↳ △  Agy forked child", "C1 32% | ✦ 94%")

	// Exhaustive narrow-width safety: no panics, no negative padding, no line exceeds width.
	for width := 1; width <= 50; width++ {
		r, _ := SidebarRowsWithButtons(sessions, theme, width, 24, ctx)
		checkRowsWidth(t, r, width)
	}
}

func TestSidebarVisualAcceptanceGallery(t *testing.T) {
	t.Parallel()
	theme := testTheme()
	theme.Warning, theme.Error, theme.Dim = "#d75f00", "#d70000", "#667788"

	dump := func(title string, width int, rows []string) {
		checkRowsWidth(t, rows, width)
		var b strings.Builder
		b.WriteString("\n=== " + title + " ===\n")
		b.WriteString("┌" + strings.Repeat("─", width) + "┐\n")
		for _, r := range rows {
			b.WriteString("│" + ansi.Strip(r) + "│\n")
		}
		b.WriteString("└" + strings.Repeat("─", width) + "┘")
		t.Log(b.String())
	}

	// 1. Default backend symbols + active cards + recent entries + mixed quota sources + CN/EN alignment.
	defaultActive := []SessionRow{
		{Name: "Optimize session loading", Short: "π", Project: "mogu", Status: "working", Elapsed: "2m", Selected: true},
		{Name: "Fix Web rendering", Short: "❯", Project: "mogu", Status: "input +2", Elapsed: "5m"},
		{Name: "实现 Antigravity 视觉标识", Short: "△", Project: "mogu", Status: "done", Elapsed: "12m"},
		{Name: "Legacy fallback session", Short: "", Project: "mogu", Status: "error"},
	}
	defaultCtx := SidebarContext{
		ProjectName: "mogu",
		ProjectCwd:  "/repo/mogu",
		History: []string{
			"Unified visual identity review",
			"中文标题与图标列对齐验证",
			"Fork: check small SVG contrast",
			"Audit quota fallback precedence",
		},
		HistoryMeta: []SidebarHistoryMeta{
			{Short: "π", Age: "15m"},
			{Short: "❯", Age: "45m", Status: "working"},
			{Short: "△", Age: "1h", Depth: 1, Status: "input"},
			{Short: "", Age: "3h"},
		},
		Usage: PluginMeters([]view.PluginMeter{
			{Label: "Codex 7d", Short: "❯", Percent: 0, Tone: "danger"},
			{Label: "Gemini Models 7d", Short: "✦", Percent: 94},
			{Label: "Claude", Short: "✳", Percent: 62, Tone: "warning"},
		}, time.Unix(1000, 0)),
		Connected:  true,
		DaemonName: "devbox",
	}
	rows1, _ := SidebarRowsWithButtons(defaultActive, theme, 40, 28, defaultCtx)
	dump("Default symbols + Active + Recent + Mixed Quota (w=40)", 40, rows1)

	// 2. Configured custom Short values (C1, C2, π, △) + custom quota Shorts.
	customActive := []SessionRow{
		{Name: "Refactor daemon", Short: "C1", Project: "mogu", Status: "working", Elapsed: "3m", Selected: true},
		{Name: "Investigate quota", Short: "C2", Project: "mogu", Status: "idle"},
		{Name: "Update documentation", Short: "π", Project: "mogu", Status: "done"},
		{Name: "中英文标题混合对齐", Short: "△", Project: "docs", Status: "input"},
	}
	customCtx := SidebarContext{
		ProjectName: "mogu",
		ProjectCwd:  "/repo/mogu",
		History:     []string{"Codex Work 历史会话", "Codex Home 历史会话", "Pi 历史会话"},
		HistoryMeta: []SidebarHistoryMeta{
			{Short: "C1", Age: "10m"},
			{Short: "C2", Age: "2h"},
			{Short: "π", Age: "1d"},
		},
		Usage: PluginMeters([]view.PluginMeter{
			{Label: "codex-work · Codex 7d", Short: "C1", Percent: 32, Tone: "warning"},
			{Label: "codex-home · Codex 7d", Short: "C2", Percent: 96},
			{Label: "Claude and GPT models 7d", Short: "△", Percent: 94},
		}, time.Unix(1000, 0)),
		Connected:  true,
		DaemonName: "devbox",
	}
	rows2, _ := SidebarRowsWithButtons(customActive, theme, 40, 26, customCtx)
	dump("Custom Shorts (C1/C2/π/△) + Custom Quota (w=40)", 40, rows2)

	// 3. Narrow terminal overflow (w=22 and w=12) + compact quota width sweep.
	rowsNarrow22, _ := SidebarRowsWithButtons(customActive[:3], theme, 22, 18, customCtx)
	dump("Narrow terminal overflow (w=22)", 22, rowsNarrow22)
	rowsNarrow12, _ := SidebarRowsWithButtons(defaultActive[:2], theme, 12, 16, defaultCtx)
	dump("Ultra-narrow terminal drops optional Short (w=12)", 12, rowsNarrow12)

	var quotaSweep strings.Builder
	quotaSweep.WriteString("\n=== Quota Footer Narrow Width Sweep ===\n")
	for _, w := range []int{32, 24, 19, 12, 8, 6, 4, 3} {
		out := ansi.Strip(planUsageLine(customCtx.Usage, w, theme))
		require.Thatf(t, ansi.StringWidth(out) <= w, "w=%d overflow: %q", w, out)
		quotaSweep.WriteString(fmt.Sprintf("w=%2d: │%s%s│\n", w, out, strings.Repeat(" ", w-ansi.StringWidth(out))))
	}
	t.Log(quotaSweep.String())
}
