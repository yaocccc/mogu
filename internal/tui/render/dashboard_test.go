package render

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// The daemon supplies the window (view types); the document is a DashboardDoc.

const allTokenFields = tokenInput | tokenOutput | tokenCacheRead

func TestDashboardActivityMatrix(t *testing.T) {
	window := NewActivityWindow(time.Date(2026, 4, 30, 0, 0, 0, 0, time.UTC))
	window.Stats = &view.DashboardStats{}
	window.Counts[0], window.Counts[1], window.Counts[window.TodayIndex] = 2, 7, 10
	for _, tc := range []struct{ width, cols int }{{12, 8}, {24, 13}, {52, 21}, {100, 21}} {
		doc := (Dashboard{Activity: &window}).Document(tc.width, 36, testTheme())
		a := doc.activity
		firstWeek := view.ActivityWeeks - tc.cols
		require.Thatf(t, len(a.weeks) == tc.cols && strings.Count(doc.Text(), activityGlyph) >= window.TodayIndex+1-firstWeek*7, "width %d: expected tiles for %d weeks through today, got %d", tc.width, tc.cols, len(a.weeks))
		checkRowsWidth(t, doc.Rows, tc.width)
		for day := firstWeek * 7; day <= window.TodayIndex; day++ {
			want := window.Counts[day]
			date := window.Start.AddDate(0, 0, day)
			weekday := (int(date.Weekday()) + 6) % 7
			col := day/7 - firstWeek
			row, x := a.gridRow+weekday, a.left+a.weeks[col]
			require.That(t, ansi.Cut(ansi.Strip(doc.line(row)), x, x+1) == activityGlyph, "missing weekday tile", date)
			got, ok := doc.ActivityAt(row, x)
			require.Thatf(t, ok && got.Count == want && got.Date.Equal(date), "bad daily tooltip: %+v", got)
			if col+1 < tc.cols && a.weeks[col+1] > a.weeks[col]+1 && day+7 <= window.TodayIndex {
				if _, ok := doc.ActivityAt(row, x+1); ok {
					t.Fatal("gap responded to hover")
				}
			}
		}
		// The window ends Thursday: future days are empty, not zero-count tiles.
		for _, p := range [][2]int{{view.ActivityWeeks - 1, 4}, {view.ActivityWeeks - 1, 5}, {view.ActivityWeeks - 1, 6}} {
			row, x := a.gridRow+p[1], a.left+a.weeks[p[0]-firstWeek]
			if _, ok := doc.ActivityAt(row, x); ok || ansi.Cut(ansi.Strip(doc.line(row)), x, x+1) == activityGlyph {
				t.Fatal("unexpected tile outside date window", p)
			}
		}
		if _, ok := doc.ActivityAt(a.gridRow+7, a.left); ok {
			t.Fatal("hover on separator or summary")
		}
	}
}

// The heatmap's dates are the daemon's calendar: the hovered date is Start
// plus the day index, whatever the client's time zone.
func TestWireActivityWindowKeepsDaemonCalendar(t *testing.T) {
	wire := &view.ActivityWindow{Start: "2025-11-03", TodayIndex: 178}
	w, ok := WireActivityWindow(wire)
	require.That(t, ok && w.Start.Weekday() == time.Monday && w.Today().Format(time.DateOnly) == "2026-04-30", w.Start, w.Today())
	for _, bad := range []*view.ActivityWindow{nil, {Start: "2025-11-3"}, {Start: "2025-11-03", TodayIndex: view.ActivityDays}, {Start: "2025-11-03", TodayIndex: -1}} {
		if _, ok := WireActivityWindow(bad); ok {
			t.Fatal("accepted", bad)
		}
	}
	local := time.FixedZone("far", 13*3600)
	got := NewActivityWindow(time.Date(2026, 4, 30, 23, 0, 0, 0, local)).Today()
	require.That(t, got.Format(time.DateOnly) == "2026-04-30", got)
}

func TestDashboardPulseChangesOnlyLoadingGrid(t *testing.T) {
	w := NewActivityWindow(time.Now())
	doc := (Dashboard{Activity: &w, ActivityLoading: true}).Document(80, 2, testTheme())
	a := doc.activity
	require.That(t, doc.loading(), "not loading")
	visible := []string{doc.line(a.gridRow)}
	old := visible[0]
	doc.Pulse(visible, a.gridRow, 8)
	require.Thatf(t, visible[0] != old && ansi.Strip(visible[0]) == ansi.Strip(old), "pulse changed geometry: %q -> %q", ansi.Strip(old), ansi.Strip(visible[0]))
	_, ok := doc.ActivityAt(a.gridRow, a.left)
	require.That(t, !ok, "loading cell has tooltip")
}

func TestActivityPaletteTracksThemeAccent(t *testing.T) {
	theme := testTheme()
	theme.Background = "#202020"
	theme.Accent = "#66ccff"
	cool := activityPalette(theme)
	theme.Accent = "#ff9933"
	warm := activityPalette(theme)
	for i := range warm {
		require.Thatf(t, warm[i] != cool[i] && (i <= 0 || warm[i] != warm[i-1]), "activity shade %d did not vary", i)
	}
	require.That(t, warm[len(warm)-1] == paint(activityGlyph, theme.Accent), "highest activity should use the theme accent")
}

func dashboardFixture() Dashboard {
	window := NewActivityWindow(time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC))
	rate := 0.5
	window.Stats = &view.DashboardStats{CacheHit: &rate, ActivityTotals: &view.ActivityTotals{Sessions: 12, Projects: 3}, TodaySessions: 2, TodayProjects: 2, TodayTurns: 8, TodayTools: 3, Input: 300, Output: 1000, CacheRead: 500, CacheWrite: 200, UsageRecorded: true, TokenKnown: allTokenFields}
	window.Stats.ByWeeks = make([]view.ActivityTotals, view.ActivityWeeks)
	for i := range window.Stats.ByWeeks {
		window.Stats.ByWeeks[i] = *window.Stats.ActivityTotals
	}
	window.Counts[window.TodayIndex] = 8
	return Dashboard{Date: window.Today(), Activity: &window, Shortcuts: []DashboardShortcut{{Key: "alt+r", Label: "Resume session"}, {Key: "/help", Label: "View all shortcuts"}}}
}

func TestDashboardWidgetSnapshots(t *testing.T) {
	d := dashboardFixture()
	d.PluginMeters = []view.PluginMeterCard{{ID: "build", Title: "Build status", Meters: []view.PluginMeter{{Label: "Tests", Percent: 42}}}}
	doc := d.Document(90, 4, testTheme())
	s := ansi.Strip(doc.Text())
	mustHave(t, strings.Join(strings.Fields(s), " "), "A quiet place to work.", "Thursday, April 30", "12 sessions · 3 active projects", "Sessions 2", "Turns 8", "Active projects 2", "Tool calls 3", "Last 7 days Token usage", "Output 1K", "Reused input 500", "50.0%", "alt+r Resume session", "/help", "Build status", "Tests", "42%")
	require.That(t, doc.LineCount() > 4, "document cropped to viewport")
	d.PluginMeters = nil
	if s := ansi.Strip(d.Document(90, 4, testTheme()).Text()); strings.Contains(s, "Build status") || strings.Contains(s, "No plan usage available") {
		t.Fatal(s)
	}
}

func TestDashboardOverviewResponsive(t *testing.T) {
	d := dashboardFixture()
	for j := range d.Activity.Stats.ByWeeks {
		d.Activity.Stats.ByWeeks[j] = view.ActivityTotals{Sessions: j + 21, Projects: j + 3}
	}
	for _, width := range []int{42, 124} {
		doc := d.Document(width, 1, zhTheme())
		s := ansi.Strip(doc.Text())
		checkRowsWidth(t, doc.Rows, width)
		require.That(t, strings.Count(s, "概览") == 1 && strings.Count(s, "周四") == 1 && strings.Count(s, "╭") == 1, s)
		a := doc.activity
		mustHave(t, strings.Join(strings.Fields(s), " "), fmt.Sprintf("近 %d 周", len(a.weeks)), fmt.Sprintf("%d 个会话 · %d 个活跃项目", len(a.weeks)+20, len(a.weeks)+2), "4月", "近 7 天", "Token 用量", "缓存命中率", "50.0%", "未缓存输入", "复用输入", "输出")
		for row, label := range []string{"一", "", "三", "", "五", "", "日"} {
			line := ansi.Strip(doc.line(a.gridRow + row))
			require.That(t, strings.TrimSpace(ansi.Cut(line, a.left-3, a.left)) == label, line)
		}
		if width == 124 {
			mustHave(t, strings.Join(strings.Fields(s), " "), "今日 会话 2 │ 轮次 8 │ 活跃项目 2 │ 工具调用 3")
			require.That(t, strings.Contains(ansi.Strip(doc.line(a.gridRow-3)), "Token 用量"), s)
		} else {
			mustHave(t, strings.Join(strings.Fields(s), " "), "今日 会话 轮次 活跃项目 工具调用", "2 8 2 3", "300 500 1K")
			require.That(t, strings.Index(s, "Token 用量") > strings.LastIndex(s, activityGlyph), s)
		}
	}
}

func TestDashboardHeaderScopeRightAligned(t *testing.T) {
	widget := dashboardWidget{title: "Deployment progress", scope: "3/5 items"}
	for _, w := range []int{24, 31, 46} {
		rows := widget.header(w, testTheme())
		last := rows[len(rows)-1]
		require.Thatf(t, ansi.StringWidth(last) == w && strings.HasSuffix(ansi.Strip(last), widget.scope), "scope at %d: %q", w, rows)
	}
}

func TestDashboardConfiguredFlowAndHeatmap(t *testing.T) {
	d := dashboardFixture()
	d.Layout = config.DashboardLayout{{ID: "keyboard-shortcuts"}, {ID: "overview"}}
	doc := d.Document(124, 45, testTheme())
	a := doc.activity
	s := ansi.Strip(doc.Text())
	require.That(t, strings.Index(s, "SHORTCUTS") >= 0 && strings.Index(s, "Overview") > strings.Index(s, "SHORTCUTS") && strings.Contains(s, "Token usage") && len(a.weeks) == 23 && strings.Contains(s, "23 weeks"), s)
	x := a.left + a.weeks[len(a.weeks)-1]
	cell, ok := doc.ActivityAt(a.gridRow+d.Activity.TodayIndex%7, x)
	require.That(t, ok && cell.Count == 8, "misplaced reordered heatmap", cell)
	d.Layout = d.Layout.Normalized()
	for i := range d.Layout {
		d.Layout[i].Hidden = true
	}
	doc = d.Document(124, 45, testTheme())
	content := strings.TrimSpace(ansi.Strip(doc.Text()))
	require.That(t, doc.activity == nil && len(strings.Split(content, "\n")) == 2 && strings.Contains(content, "A quiet place to work."), "all-off should show only the welcome and date", content)
}

func TestEmptyWelcomeOmitsOnlyTheGreetingRow(t *testing.T) {
	d := dashboardFixture()
	original := d.Document(72, 8, testTheme())
	blank := ""
	d.Welcome = &blank
	doc := d.Document(72, 8, testTheme())
	require.That(t, doc.LineCount() == original.LineCount()-2 && strings.Contains(ansi.Strip(doc.line(0)), d.Date.Format("Monday, January 2")), "hidden greeting left a placeholder or removed the date")
}

func TestDashboardWelcomePreservesSafeMultilineText(t *testing.T) {
	d := dashboardFixture()
	text := "第一行\r\n\r\n\x1b[31mline  two\x1b[0m\r下一行"
	d.Welcome = &text
	doc := d.Document(44, 24, testTheme())
	for i := 0; i < doc.LineCount(); i++ {
		if strings.TrimSpace(ansi.Strip(doc.line(i))) != "第一行" {
			continue
		}
		for j, want := range []string{"第一行", "", "line  two", "下一行"} {
			line := ansi.Strip(doc.line(i + j))
			require.That(t, strings.TrimSpace(line) == want && !strings.Contains(doc.line(i+j), "\x1b[31m"), line)
		}
		return
	}
	t.Fatal("welcome is missing")
}

func TestDashboardResponsiveBandsAndNeverOverflows(t *testing.T) {
	d := dashboardFixture()
	d.PluginMeters = []view.PluginMeterCard{{ID: "build", Title: "Build status", Meters: []view.PluginMeter{{Label: "Tests", Percent: 42}}}}
	for _, tc := range []struct{ width, cols int }{{32, 1}, {67, 1}, {68, 2}, {74, 2}, {106, 2}, {240, 2}} {
		doc := d.Document(tc.width, 1, testTheme())
		s := ansi.Strip(doc.Text())
		mustHave(t, s, "Overview", "SHORTCUTS", "Build status")
		for _, line := range strings.Split(s, "\n") {
			if strings.Contains(line, "Build status") {
				require.Thatf(t, !strings.Contains(line, "Overview") && strings.Contains(line, "SHORTCUTS") == (tc.cols == 2), "width %d headings: %s", tc.width, line)
			}
		}
	}
	d.PluginMeters = []view.PluginMeterCard{{ID: "progress", Title: "\x1b]0;pwn\aProgress", Meters: []view.PluginMeter{{Label: "\x1b]0;pwn\a👩‍💻\n工作台", Percent: 10}}}}
	d.Shortcuts[0].Label = "\x1b]0;pwn\a" + strings.Repeat("👩‍💻工作台", 8) + "\nEND"
	for width := 1; width <= 134; width++ {
		doc := d.Document(width, 4, testTheme())
		for i := 0; i < doc.LineCount(); i++ {
			l := doc.line(i)
			require.Thatf(t, ansi.StringWidth(l) <= width && !strings.Contains(l, "pwn"), "width %d: %q", width, l)
		}
	}
}

func TestDashboardUnavailableAndMeasuredZero(t *testing.T) {
	d := dashboardFixture()
	d.Activity = nil
	d.ActivityLoading = true
	s := ansi.Strip(d.Document(80, 5, testTheme()).Text())
	require.That(t, strings.Contains(s, "Loading history…") && !strings.Contains(s, "Turns 0"), s)
	d.ActivityLoading = false
	s = ansi.Strip(d.Document(80, 5, testTheme()).Text())
	require.That(t, strings.Contains(s, "History unavailable") && !strings.Contains(s, "Loading"), s)
	d = dashboardFixture()
	d.Activity.Stats = &view.DashboardStats{}
	s = ansi.Strip(d.Document(80, 5, testTheme()).Text())
	mustHave(t, s, "Uncached input", "Turns")
}

func TestDashboardNumberPromotion(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1K", 1250: "1.3K", 999949: "999.9K", 999950: "1M", 999949999: "999.9M", 999950000: "1B", 1_995_000_000: "2B", 999950000000: "1e+12", math.MaxInt64: "9.22e+18"} {
		got := dashboardNumber(n)
		require.Thatf(t, got == want, "%d -> %s, want %s", n, got, want)
	}
}

func TestDashboardChineseCacheHitRightAligned(t *testing.T) {
	hit := 0.951
	d := Dashboard{Activity: &ActivityWindow{Stats: &view.DashboardStats{CacheHit: &hit}}}
	for _, w := range []int{18, 46} { // one-cell rail and a normal two-column dashboard
		rows := tokenRows(d.stats(), w, false, zhTheme())
		last := ansi.Strip(rows[len(rows)-1])
		require.Thatf(t, strings.HasPrefix(last, "缓存命中率 ") && strings.HasSuffix(last, " 95.1%") && ansi.StringWidth(last) == w, "width %d: cache hit row %q occupies %d cells", w, last, ansi.StringWidth(last))
	}
}

func TestDashboardTokenRailAndCoverage(t *testing.T) {
	s := view.DashboardStats{Input: 9, CacheWrite: 1, TokenKnown: allTokenFields, UsageRecorded: true}
	d := Dashboard{Activity: &ActivityWindow{Stats: &s}}
	for _, tc := range []struct {
		read  int64
		known uint8
		want  string
	}{{0, allTokenFields, "0.0%"}, {10, allTokenFields, "50.0%"}, {10, allTokenFields &^ tokenOutput, "50.0%"}, {10, 0, "—"}} {
		s.CacheRead, s.TokenKnown, s.CacheHit = tc.read, tc.known, nil
		if tc.want != "—" {
			r := float64(tc.read) / float64(tc.read+10)
			s.CacheHit = &r
		}
		rows := tokenRows(d.stats(), 42, false, testTheme())
		require.Thatf(t, len(rows) == 6 && rows[4] == "", "expected usage columns and cache hit row: %q", rows)
		require.That(t, tc.known&tokenOutput != 0 || strings.HasSuffix(strings.TrimSpace(ansi.Strip(rows[3])), "—"), rows[3])
		last := ansi.Strip(rows[5])
		require.That(t, strings.HasSuffix(last, tc.want) && strings.HasPrefix(last, "Cache hit "), last)
	}
	s.Input = math.MaxInt64
	for w := 1; w <= 60; w++ {
		checkRowsWidth(t, tokenRows(d.stats(), w, false, testTheme()), w)
	}
}

func TestDashboardKeycapLabels(t *testing.T) {
	label := strings.Repeat("1️⃣", 24)
	quotas := []PlanQuota{{Label: label, RemainingPercent: 45}}
	theme := testTheme()
	for _, tc := range []struct {
		name string
		rows func(int) []string
	}{
		{"shortcuts", func(w int) []string {
			return (Dashboard{Shortcuts: []DashboardShortcut{{Key: "/help", Label: label}}}).shortcutsWidget(w, theme).rows
		}},
		{"meter", func(w int) []string { return meterRows(quotas, w, theme) }},
		{"compact", func(w int) []string { return compactMeterRows(quotas, w, theme) }},
		{"action", func(w int) []string {
			rows, _ := pluginActionRows("card", view.DisplayRow{Action: &view.DisplayAction{ID: "open", Label: "Open"}, Spans: []view.PluginSpan{{Text: label}}}, w, theme, true)
			return rows
		}},
		{"welcome", func(w int) []string { return (Dashboard{Welcome: &label}).Document(w, 24, theme).Rows }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for w := 16; w <= 48; w++ {
				for _, row := range tc.rows(w) {
					require.Thatf(t, ansi.StringWidth(row) <= w, "overflow at %d: %q", w, row)
				}
			}
		})
	}
}

func TestDashboardCacheHitAndMeterRailBounds(t *testing.T) {
	th := testTheme()
	for _, tc := range []struct {
		value float64
		want  string
	}{
		{math.NaN(), "—"},
		{math.Inf(1), "—"},
		{math.Inf(-1), "—"},
		{-0.5, "0.0%"},
		{1.5, "100.0%"},
	} {
		v := tc.value
		s := view.DashboardStats{TokenKnown: allTokenFields, UsageRecorded: true, CacheHit: &v}
		d := Dashboard{Activity: &ActivityWindow{Stats: &s}}
		rows := tokenRows(d.stats(), 42, false, th)
		last := ansi.Strip(rows[len(rows)-1])
		require.Thatf(t, strings.HasSuffix(last, tc.want), "CacheHit=%v rendered %q, want suffix %q", tc.value, last, tc.want)
	}
	// Defensive clamping in meterRail and quotaPercent never panics.
	require.That(t, ansi.Strip(meterRail(-5, 6, th.Accent, th.Border)) == "──────")
	require.That(t, ansi.Strip(meterRail(20, 6, th.Accent, th.Border)) == "━━━━━━")
	require.That(t, ansi.Strip(meterRail(2, -4, th.Accent, th.Border)) == "")
	require.That(t, quotaPercent(math.NaN()) == "0%")
}
