package render

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func footerQuotas() []PlanQuota {
	return []PlanQuota{{Label: "Codex", RemainingPercent: 24}, {Label: "Claude", RemainingPercent: 32}, {Label: "Fable", RemainingPercent: 43}}
}

// The rendered cells match the exported ranges at every width.
func TestSidebarFooterCellsMatchRendering(t *testing.T) {
	theme := testTheme()
	for _, quotas := range [][]PlanQuota{nil, footerQuotas()} {
		for inner := 0; inner <= 50; inner++ {
			ctx := SidebarContext{Usage: quotas, Connected: true}
			line := sidebarFooterLine(ctx, inner, theme)
			plain := ansi.Strip(line)
			require.Thatf(t, ansi.StringWidth(line) == inner, "inner %d: width %d %q", inner, ansi.StringWidth(line), plain)
			c := SidebarFooterCellsFor(inner, ctx)
			cut := func(r FooterRange) string { return ansi.Cut(plain, r.Start, r.End) }
			require.Thatf(t, inner <= 0 || cut(c.Daemon)[:len("●")] == "●", "inner %d daemon %q in %q", inner, cut(c.Daemon), plain)
			require.Thatf(t, inner < 3 || cut(c.Daemon) == "● ›", "inner %d daemon %q", inner, cut(c.Daemon))
			minWidth := 3
			if quotas != nil {
				minWidth = 7
			}
			require.That(t, c.Settings.Empty() == (inner <= minWidth))
			if !c.Settings.Empty() {
				require.Thatf(t, c.Settings.End == inner && c.Settings.Start >= c.Daemon.End && cut(c.Settings) == strings.Repeat(" ", min(2, inner-minWidth-1))+"󰒓", "inner %d: %+v %q", inner, c, plain)
			}
			require.Thatf(t, c.Usage.Empty() || (c.Usage.Start > c.Daemon.End && c.Usage.End == inner-(c.Settings.End-c.Settings.Start)), "inner %d usage overlaps buttons: %+v", inner, c)
			// Usage never spills outside its own range.
			outside := ansi.Cut(plain, 0, c.Daemon.End)
			require.Thatf(t, !strings.Contains(outside, "%"), "inner %d usage outside its range: %q", inner, plain)
			require.Thatf(t, quotas != nil || !strings.Contains(plain, "%"), "usage without plans: %q", plain)
		}
	}
}

func TestSidebarFooterUsageForms(t *testing.T) {
	theme := testTheme()
	quotas := footerQuotas()
	for _, tc := range []struct {
		inner int
		want  string
	}{
		{40, "24% | 32% | 43%"}, // one form at every width
		{22, "24% | 32% | 43%"},
		{20, "24% | 32% | …"},
		{15, "24% | …"},
		{11, "24%"},
	} {
		plain := ansi.Strip(sidebarFooterLine(SidebarContext{Usage: quotas, Connected: true}, tc.inner, theme))
		require.Thatf(t, strings.Contains(plain, tc.want) && strings.HasSuffix(plain, tc.want+"  󰒓") && strings.HasPrefix(plain, "● ›"), "inner %d: %q, want %q", tc.inner, plain, tc.want)
	}
	// Narrow footers show whole shares or none: never a partial number.
	for inner := 4; inner < 8; inner++ {
		plain := ansi.Strip(sidebarFooterLine(SidebarContext{Usage: quotas}, inner, theme))
		require.Thatf(t, !strings.ContainsAny(strings.Replace(plain, "24%", "", 1), "0123456789"), "inner %d shows a cut badge: %q", inner, plain)
	}
}

// Compact shares keep the plugin's tone colors; separators are dim.
func TestSidebarFooterCompactColors(t *testing.T) {
	theme := testTheme()
	theme.Error, theme.Warning, theme.Dim = "#ff0000", "#ffaa00", "#555555"
	quotas := []PlanQuota{{RemainingPercent: 5, Tone: "danger"}, {RemainingPercent: 20, Tone: "warning"}, {RemainingPercent: 90}}
	line := sidebarFooterLine(SidebarContext{Usage: quotas, Connected: true}, 22, theme)
	require.Thatf(t, strings.HasSuffix(ansi.Strip(line), "5% | 20% | 90%  󰒓"), "compact form %q", ansi.Strip(line))
	mustHave(t, line, paint("5%", theme.Error), paint("20%", theme.Warning), paint("90%", theme.Text), paint(" | ", theme.Dim))
	theme.Dim = ""
	if line := planUsageLine(quotas, 14, theme); !strings.Contains(line, paint(" | ", theme.Muted)) {
		t.Fatalf("separator without Dim: %q", line)
	}
}

// A named daemon shows "● name ›"; the range covers the whole label, long and
// wide names are cut by cells, and plans keep room for compact shares.
func TestSidebarFooterDaemonName(t *testing.T) {
	theme := testTheme()
	for _, tc := range []struct {
		name   string
		quotas []PlanQuota
		inner  int
		want   string
	}{
		{"cc", nil, 27, "● cc ›"},
		{"cc", footerQuotas(), 27, "● cc ›"},
		{"一个很长很长很长的服务器名字", nil, 27, "● 一个很长很长很长的… ›"},
		{"一个很长很长很长的服务器名字", footerQuotas(), 27, "● 一… ›"},
		{"production-build-box", footerQuotas(), 27, "● pro… ›"},
		{"cc", footerQuotas(), 7, "● ›"}, // too narrow: the name is dropped
	} {
		ctx := SidebarContext{Usage: tc.quotas, Connected: true, DaemonName: tc.name}
		line := sidebarFooterLine(ctx, tc.inner, theme)
		plain := ansi.Strip(line)
		c := SidebarFooterCellsFor(tc.inner, ctx)
		require.Thatf(t, ansi.StringWidth(line) == tc.inner && ansi.Cut(plain, c.Daemon.Start, c.Daemon.End) == tc.want, "%q inner %d: %q daemon %+v, want %q", tc.name, tc.inner, plain, c.Daemon, tc.want)
		require.Thatf(t, strings.HasSuffix(plain, "󰒓") == !c.Settings.Empty(), "%q: settings position: %q", tc.name, plain)
		if len(tc.quotas) > 0 && tc.inner >= 27 {
			require.Thatf(t, !c.Usage.Empty() && c.Usage.Start > c.Daemon.End && strings.Contains(ansi.Cut(plain, c.Usage.Start, c.Usage.End), "24%"), "%q: usage squeezed out: %q %+v", tc.name, plain, c)
		}
	}
	// Control characters in a name never reach the terminal.
	line := sidebarFooterLine(SidebarContext{Connected: true, DaemonName: "a\x1b[2Jb"}, 27, theme)
	require.Thatf(t, !strings.Contains(line, "\x1b[2J"), "unsanitized name: %q", line)
	// Both sidebar sides place the label at the content start.
	for _, left := range []bool{true, false} {
		ctx := SidebarContext{OnLeft: left, Connected: true, DaemonName: "cc", Usage: footerQuotas()}
		rows := strings.Split(ansi.Strip(sidebarText(nil, theme, 30, 12, ctx)), "\n")
		start, _ := SidebarContentBounds(30, left)
		got := ansi.Cut(rows[11], start, start+6)
		require.Thatf(t, got == "● cc ›", "left=%v footer %q", left, rows[11])
	}
}

func TestSidebarFooterSeparatorClusters(t *testing.T) {
	for _, name := range []string{"a\u0600", "x\u0d4e", "\ufe0fa"} {
		ctx := SidebarContext{DaemonName: name, Usage: []PlanQuota{{RemainingPercent: 50}}}
		line := sidebarFooterLine(ctx, 27, testTheme())
		label := "● " + name + " ›"
		c := SidebarFooterCellsFor(27, ctx)
		require.Thatf(t, ansi.StringWidth(line) == 27 && ansi.StringWidth(ansi.Strip(line)) == 27, "wrong footer width: %q", line)
		require.Thatf(t, c.Daemon.End == ansi.StringWidth(label) && c.Usage.Start == c.Daemon.End+1, "misaligned targets: %+v", c)
		rows := sidebarRows(nil, testTheme(), 30, 20, ctx)
		require.Thatf(t, strings.Contains(ansi.Strip(rows[19]), "50%"), "clipped quota: %q", rows[19])
	}
}

func TestSidebarFooterConnectionColor(t *testing.T) {
	theme := testTheme()
	theme.Accent, theme.Muted = "#abcdef", "#555555"
	require.That(t, strings.Contains(sidebarFooterLine(SidebarContext{SettingsHover: true}, 20, theme), paint("󰒓", theme.Accent)))
	require.That(t, strings.Contains(sidebarFooterLine(SidebarContext{}, 20, theme), paint("󰒓", theme.Muted)))
	theme.Success, theme.Error = "#00ff00", "#ff0000"
	on := sidebarFooterLine(SidebarContext{Connected: true}, 20, theme)
	off := sidebarFooterLine(SidebarContext{}, 20, theme)
	require.Thatf(t, strings.Contains(on, paint("●", theme.Success)) && strings.Contains(off, paint("●", theme.Error)), "dot colors: %q / %q", on, off)
}

// The footer shows without plans, on both sides, and is the last row.
func TestSidebarFooterAlwaysPinned(t *testing.T) {
	theme := testTheme()
	for _, left := range []bool{true, false} {
		for _, height := range []int{4, 5, 12} {
			ctx := SidebarContext{OnLeft: left, Connected: true}
			layout := SidebarGeometry(height, ctx)
			rows := strings.Split(ansi.Strip(sidebarText(nil, theme, 24, height, ctx)), "\n")
			if height < 5 {
				require.Thatf(t, layout.UsageRow == -1, "height %d kept the footer", height)
				continue
			}
			require.Thatf(t, layout.UsageRow == height-1 && strings.Contains(rows[height-1], "● ›") && strings.Contains(rows[height-1], "󰒓"), "left=%v height %d footer %+v %q", left, height, layout, rows[height-1])
			start, _ := SidebarContentBounds(24, left)
			got := ansi.Cut(rows[height-1], start, start+3)
			require.Thatf(t, got == "● ›", "left=%v daemon not at content start: %q", left, rows[height-1])
		}
	}
}

// A footer with only hover details shows a neutral entry inside its own range
// and the frame lists the details after any meters, at every width.
func TestSidebarFooterDetailsOnly(t *testing.T) {
	theme := testTheme()
	for inner := 0; inner <= 40; inner++ {
		ctx := SidebarContext{UsageMore: true, Connected: true, DaemonName: "home"}
		line := sidebarFooterLine(ctx, inner, theme)
		plain := ansi.Strip(line)
		require.Thatf(t, ansi.StringWidth(line) == inner && !strings.Contains(plain, "%"), "inner %d: %q", inner, plain)
		c := SidebarFooterCellsFor(inner, ctx)
		if inner >= 5 {
			require.Thatf(t, !c.Usage.Empty() && strings.Contains(ansi.Cut(plain, c.Usage.Start, c.Usage.End), "…"), "inner %d: no entry %+v %q", inner, c, plain)
		}
		require.Thatf(t, c == SidebarFooterCellsFor(inner, ctx), "unstable geometry")
	}
	details := []PlanDetail{{Label: "Codex 5h", Value: "42%", Tone: "warning"}, {Label: "Codex credits", Value: "9.25"}}
	frame := planUsageFrame("Quota", footerQuotas()[:1], 32, theme, details...)
	text := ansi.Strip(strings.Join(frame, "\n"))
	require.Thatf(t, strings.Index(text, "Codex  ") < strings.Index(text, "Codex 5h") && strings.Contains(text, "Codex credits") && strings.Contains(strings.Join(frame, ""), paint("42%", theme.Warning)), "%s", text)
	for _, width := range []int{80, 32, 12, 5} {
		for _, row := range planUsageFrame("Quota", nil, width, theme, details...) {
			require.Thatf(t, ansi.StringWidth(row) == width, "width %d: %q", width, ansi.Strip(row))
		}
	}
	// Limited height: a fitting frame is unchanged; a taller one scrolls
	// under its title, clamped, at exact size; no room for a row is nil.
	fit, top := PlanUsageFrameIn("Quota", nil, 32, len(frame)+5, 9, theme, details...)
	require.That(t, top == 0 && strings.Join(fit, "\n") == strings.Join(planUsageFrame("Quota", nil, 32, theme, details...), "\n"), fit)
	cut, top := PlanUsageFrameIn("Quota", nil, 32, 5, 9, theme, details...)
	text = ansi.Strip(strings.Join(cut, "\n"))
	require.Thatf(t, len(cut) == 5 && top == 1 && strings.Contains(text, "Quota") && strings.Contains(text, "↕ 2-2/2") && strings.Contains(text, "credits") && !strings.Contains(text, "5h"), "%d %s", top, text)
	for _, row := range cut {
		require.Thatf(t, ansi.StringWidth(row) == 32, "%q", ansi.Strip(row))
	}
	none, _ := PlanUsageFrameIn("Quota", nil, 32, 4, 0, theme, details...)
	require.That(t, none == nil, none)
}

// The sidebar detail also uses these rows.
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
		require.Thatf(t, plain[i] == want[i] && ansi.StringWidth(plain[i]) == 40, "row %d:\n%q\n%q", i, plain[i], want[i])
	}
	require.Thatf(t, strings.Contains(body[2], paint("━", theme.Error)) && strings.Contains(body[2], paint("4%", theme.Error)) && !strings.Contains(body[0], paint("62%", theme.Warning)), "low plan not highlighted: %q", body[2])
	require.Thatf(t, strings.Contains(body[1], paint("94%", theme.Warning)) && strings.Contains(body[3], paint("0%", theme.Text)), "plugin tones overridden by local thresholds: %q", body)
	for width := 1; width <= 60; width++ {
		rows := meterRows(quotas, width, theme)
		checkRowsWidth(t, rows, width)
		text := ansi.Strip(strings.Join(rows, ""))
		require.Thatf(t, width < 12 || strings.Contains(text, "62%") && strings.Contains(text, "3d12h"), "width %d lost a value: %q", width, text)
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
		require.That(t, ansi.Strip(planUsageLine([]PlanQuota{q}, w, th)) == want, w)
	}

	detail := view.PluginFooterDetail{Label: "Jobs", Value: "ok busy", ResetAt: now.Add(time.Hour).UnixMilli(),
		Spans: []view.PluginSpan{{Text: "ok ", Bold: true}, {Text: "busy", Tone: "danger"}}}
	for width := 5; width <= 36; width++ {
		rows := planUsageFrame("Build", nil, width, th, PluginDetails([]view.PluginFooterDetail{detail}, now)...)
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
		{Label: "Codex", RemainingPercent: codex, ResetAt: now.Add(74 * time.Hour), Now: now},
		{Label: "Claude", RemainingPercent: claude, ResetAt: now.Add(45 * time.Hour), Now: now, Tone: "warning"},
		{Label: "Fable", RemainingPercent: fable, ResetAt: now.Add(45 * time.Hour), Now: now, Tone: "danger"},
		{Label: "Opus", RemainingPercent: 0},
	}
	line := planUsageLine(quotas, 40, theme)
	full := "56% | 25% | 10% | 0%"
	got := ansi.Strip(line)
	require.Thatf(t, got == full, "status line %q", got)
	mustHave(t, line, paint("56%", theme.Text), paint("25%", theme.Warning), paint("10%", theme.Error), paint("0%", theme.Text), paint(" | ", theme.Dim))
	require.That(t, !strings.Contains(planUsageLine([]PlanQuota{{RemainingPercent: 5}}, 10, theme), theme.Error), "untoned meter used a threshold color")
	cutoff := ansi.StringWidth(full)
	for width, want := range map[int]string{cutoff: full, cutoff - 1: "56% | 25% | 10% | …", 15: "56% | 25% | …", 12: "56% | …", 7: "56% | …", 6: "56%", 2: ""} {
		got := ansi.Strip(planUsageLine(quotas, width, theme))
		require.Thatf(t, got == want, "width %d: got %q, want %q", width, got, want)
	}
	for width := 0; width <= 40; width++ {
		require.Thatf(t, ansi.StringWidth(planUsageLine(quotas, width, theme)) <= width, "width %d overflow", width)
	}
	// Pinned to the last row, with no separator when there is no plugin panel.
	ctx := SidebarContext{History: []string{"a", "b", "c"}, OpenCount: 3}
	plain := SidebarGeometry(30, ctx)
	ctx.Usage = quotas
	with := SidebarGeometry(30, ctx)
	require.Thatf(t, plain.UsageRow == 29 && with.UsageRow == 29 && with.NewRow == plain.NewRow && with.HistoryStart == plain.HistoryStart, "usage row geometry: %+v / %+v", plain, with)
	for _, left := range []bool{true, false} {
		ctx.OnLeft = left
		raw := strings.Split(sidebarText(make([]SessionRow, 3), theme, 36, 30, ctx), "\n")
		require.Thatf(t, strings.HasSuffix(strings.TrimRight(ansi.Strip(raw[29]), " │"), full+"  󰒓") && !strings.Contains(raw[29], "\x1b[48;") && len(raw) == 30, "left=%v usage row %q", left, raw[29])
		require.Thatf(t, strings.Trim(ansi.Strip(raw[28]), " │") == "", "unexpected row above usage: %q", raw[28])
		checkWidth(t, strings.Join(raw, "\n"), 36)
	}
	require.That(t, SidebarGeometry(4, ctx).UsageRow == -1, "tiny sidebar kept the footer row")
	frame := planUsageFrame("Quota\x1b[31m\n now", quotas, 32, theme)
	text := ansi.Strip(strings.Join(frame, "\n"))
	require.Thatf(t, strings.Contains(strings.Join(frame, ""), paint("10%", theme.Error)) && strings.Contains(strings.Join(frame, ""), paint("0%", theme.Text)) && !strings.Contains(strings.Join(frame, ""), "\x1b[31m"), "detail tones: %q", frame)
	mustHave(t, text, "╭", "Quota now", "Codex  ━━━━━━──── 56%   3d2h", "Claude ━━━─────── 25%  1d21h", "Fable  ━───────── 10%  1d21h", "Opus   ──────────  0%", "╰")
	for _, width := range []int{80, 32, 24, 12, 5} {
		for _, row := range planUsageFrame("Plan usage", quotas, width, theme) {
			w := ansi.StringWidth(row)
			require.Thatf(t, w == width, "width %d: detail row is %d wide: %q", width, w, ansi.Strip(row))
		}
	}
}

func planUsageFrame(title string, quotas []PlanQuota, width int, t config.Theme, details ...PlanDetail) []string {
	rows, _ := PlanUsageFrameIn(title, quotas, width, math.MaxInt, 0, t, details...)
	return rows
}
