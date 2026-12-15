package render

import (
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

// zhTheme is testTheme with the Chinese UI language.
func zhTheme() config.Theme {
	t := testTheme()
	t.Language = i18n.Chinese
	return t
}

var han = regexp.MustCompile(`\p{Han}`)

func mustHave(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		require.Thatf(t, strings.Contains(s, w), "missing %q in:\n%s", w, s)
	}
}

func TestTranscriptCopyFollowsLanguage(t *testing.T) {
	items := []view.Item{
		{ID: "u", Role: "user", Text: "hi"},
		{ID: "a", Role: "assistant", Text: "hello", Error: true},
		{ID: "s", Role: "system", Text: "note"},
		{ID: "c", Role: "compaction", Text: "Context compacted — earlier messages retained\nsummary"},
		{ID: "n", Role: "", Text: "plain"},
	}
	en := ansi.Strip(Transcript(items, testTheme(), Options{Width: 80}).FullText())
	mustHave(t, en, " You ", " Assistant ", " system ", "Response ended with an error", "Context compacted", "notice")
	require.Thatf(t, !han.MatchString(en), "English transcript has Chinese copy:\n%s", en)
	zh := ansi.Strip(Transcript(items, zhTheme(), Options{Width: 80}).FullText())
	mustHave(t, zh, " 你 ", " 助手 ", " 系统 ", "回复因错误结束", "上下文已压缩", "通知")
	// Message text is data, never translated.
	mustHave(t, zh, "hi", "hello", "note", "summary", "plain")
}

func TestTranscriptCacheRebuildsOnLanguageChange(t *testing.T) {
	var c TranscriptCache
	items := []view.Item{{ID: "u", Role: "user", Text: "hi"}}
	en := ansi.Strip(c.Transcript(items, testTheme(), Options{Width: 40}).FullText())
	zh := ansi.Strip(c.Transcript(items, zhTheme(), Options{Width: 40}).FullText())
	require.Thatf(t, strings.Contains(en, " You ") && strings.Contains(zh, " 你 "), "cache reused rows across languages:\n%s\n%s", en, zh)
}

func TestQueuedCopyFollowsLanguage(t *testing.T) {
	en := ansi.Strip(strings.Join(Queued([]string{"queued text"}, "alt+up", 60, 9, testTheme()), "\n"))
	mustHave(t, en, "You · queued", "alt+up · edit", "queued text")
	require.Thatf(t, !han.MatchString(en), "English queue has Chinese copy:\n%s", en)
	zh := ansi.Strip(strings.Join(Queued([]string{"queued text"}, "alt+up", 60, 9, zhTheme()), "\n"))
	mustHave(t, zh, "你 · 排队中", "alt+up · 编辑", "queued text")
}

func TestToolStatusCopyFollowsLanguage(t *testing.T) {
	running := view.Item{ID: "g", Role: "tool", ToolName: "custom", Running: true}
	empty := view.Item{ID: "g", Role: "tool", ToolName: "custom", HasResult: true}
	failed := view.Item{ID: "g", Role: "tool", ToolName: "custom", HasResult: true, Error: true, Text: "boom"}
	for _, tc := range []struct {
		item   view.Item
		en, zh string
	}{{running, "Waiting for output…", "等待输出…"}, {empty, "(empty result)", "（结果为空）"}, {failed, "Failed", "失败"}} {
		en := ansi.Strip(strings.Join(genericToolRows(tc.item, testTheme(), 60), "\n"))
		zh := ansi.Strip(strings.Join(genericToolRows(tc.item, zhTheme(), 60), "\n"))
		require.Thatf(t, strings.Contains(en, tc.en) && !han.MatchString(en) && strings.Contains(zh, tc.zh), "tool status copy:\n%s\n%s", en, zh)
	}
	// The tool's own output stays as written.
	if zh := ansi.Strip(strings.Join(genericToolRows(failed, zhTheme(), 60), "\n")); !strings.Contains(zh, "boom") {
		t.Fatal(zh)
	}
	bash := view.Item{ID: "b", Role: "tool", ToolName: "bash", Arguments: []byte(`{"command":"true"}`), HasResult: true}
	if zh := ansi.Strip(strings.Join(toolBody(bash, zhTheme(), Options{ExpandTools: true}, 60), "\n")); !strings.Contains(zh, "（无输出）") {
		t.Fatal(zh)
	}
}

func TestSidebarCopyAndCloseHitFollowLanguage(t *testing.T) {
	const width = 28
	if en, zh := ActiveSessionCloseStart(width), ActiveSessionCloseStart(width, i18n.Chinese); en != width-6 || zh != width-5 {
		t.Fatalf("close label start en=%d zh=%d", en, zh)
	}
	require.That(t, ActiveSessionCloseStart(width, i18n.English) == ActiveSessionCloseStart(width), "omitted language must match English")
	session := SessionRow{ID: "1", Name: "My title", Status: "waiting 2", Hovered: true}
	for _, tc := range []struct {
		lang         i18n.Language
		close, state string
	}{{"", "Close", "? My title 2"}, {i18n.Chinese, "关闭", "? My title 2"}} {
		theme := testTheme()
		theme.Language = tc.lang
		rows := sidebarSessionCards([]SessionRow{session}, width, 2, theme, 0)
		header := ansi.Strip(rows[0])
		if !strings.HasSuffix(header, tc.close+" ") || !strings.Contains(header, tc.state) || ansi.StringWidth(header) != width {
			t.Fatalf("%q header %q", tc.lang, header)
		}
		// The close label starts exactly where the hit test says.
		if got := ansi.Cut(header, ActiveSessionCloseStart(width, tc.lang), width-1); got != tc.close {
			t.Fatalf("%q close at the wrong cell: %q", tc.lang, got)
		}
		require.That(t, len(rows) == SidebarSessionRows, "expected one complete session card")
	}
	for _, col := range []int{0, 10, 23, 24, 27, 28} {
		require.Thatf(t, SidebarNewHit(width, col) == SidebarNewHit(width, col, i18n.Chinese), "new-session hit moved at %d", col)
	}
	if got := ansi.Strip(sidebarNewRow(width, "", zhTheme())); !strings.Contains(got, "+ 新会话") {
		t.Fatal(got)
	}
	if got := ansi.Strip(sidebarNewRow(width, "", testTheme())); !strings.Contains(got, "+ New session") {
		t.Fatal(got)
	}
	require.That(t, strings.Contains(ansi.Strip(SessionSectionTitle(i18n.Chinese)), "会话") && ansi.Strip(SessionSectionTitle()) == "SESSIONS", "section title")
	zh := ansi.Strip(Sidebar(nil, zhTheme(), 40, 30, SidebarContext{}))
	mustHave(t, zh, "选择…", "+ 新会话")
	en := ansi.Strip(Sidebar(nil, testTheme(), 40, 30, SidebarContext{}))
	mustHave(t, en, "Select…", "+ New session")
	require.Thatf(t, !han.MatchString(en), "English sidebar has Chinese copy:\n%s", en)
}

func TestDashboardCopyFollowsLanguage(t *testing.T) {
	d := dashboardFixture()
	d.Shortcuts = nil // labels come translated from the caller
	d.PluginMeters = []view.PluginMeterCard{{ID: "builds", Title: "Builds", TitleZh: "构建", Meters: []view.PluginMeter{{Label: "CI", Percent: 81}}}}
	en := ansi.Strip(strings.Join(d.Document(150, 60, testTheme()).Rows, "\n"))
	mustHave(t, en, DefaultDashboardWelcome, "■ ACTIVITY", "◷ TODAY", "⑂ WORKTREE", "MODEL USAGE", "7 days", "Sessions", "1 changed file", "Cache hit", "Builds", "81%")
	require.Thatf(t, !han.MatchString(en), "English dashboard has Chinese copy:\n%s", en)
	zh := ansi.Strip(strings.Join(d.Document(150, 60, zhTheme()).Rows, "\n"))
	mustHave(t, zh, DefaultDashboardWelcomeZh, "■ 活动", "◷ 今日", "⑂ 工作区", "◆ 模型使用", "近 7 天", "会话", "轮次", "1 个文件有改动", "缓存命中", "构建", "81%", "星期", "周")
	for _, english := range []string{"ACTIVITY", "TODAY", "Sessions", "changed file", "7 days", "Builds"} {
		require.Thatf(t, !strings.Contains(zh, english), "Chinese dashboard kept %q:\n%s", english, zh)
	}
	// The branch name is data.
	mustHave(t, zh, "main")
	for width := 1; width <= 120; width++ {
		for _, line := range d.Document(width, 60, zhTheme()).Rows {
			require.Thatf(t, ansi.StringWidth(line) <= width, "width %d overflow: %q", width, line)
		}
	}
}

func TestWeeklyChartChineseDaysFitNarrowColumns(t *testing.T) {
	d := weeklyChartFixture([7]int{1, 2, 3, 4, 5, 6, 7})
	for w := 1; w <= 40; w++ {
		for _, line := range d.weeklyWidget(w, zhTheme()).rows {
			require.Thatf(t, ansi.StringWidth(line) <= w, "width %d overflow: %q", w, line)
		}
	}
	got := ansi.Strip(strings.Join(d.weeklyWidget(40, zhTheme()).rows, "\n"))
	if strings.Count(got, "一")+strings.Count(got, "二")+strings.Count(got, "三")+strings.Count(got, "四")+strings.Count(got, "五")+strings.Count(got, "六")+strings.Count(got, "日") != 7 {
		t.Fatalf("weekday labels:\n%s", got)
	}
}

func TestDashboardWelcomeDefaultOnlyIsTranslated(t *testing.T) {
	require.That(t, DashboardWelcomeText(nil) == DefaultDashboardWelcome && DashboardWelcomeText(nil, i18n.Chinese) == DefaultDashboardWelcomeZh, "default welcome")
	saved := "Hello there"
	require.That(t, DashboardWelcomeText(&saved, i18n.Chinese) == saved, "a saved welcome is the user's text")
}
