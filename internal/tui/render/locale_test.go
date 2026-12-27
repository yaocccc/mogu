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

func TestSidebarCopyFollowsLanguage(t *testing.T) {
	const width = 28
	session := SessionRow{Name: "My title", Status: "input", Hovered: true}
	for _, theme := range []config.Theme{testTheme(), zhTheme()} {
		row := ansi.Strip(compactSessionRows([]SessionRow{session}, width, theme, 0)[0])
		require.That(t, strings.HasSuffix(row, "● ") && strings.Contains(row, "My title") && ansi.StringWidth(row) == width, row)
		require.That(t, !strings.Contains(row, "Close") && !strings.Contains(row, "关闭"), row)
	}
	got := ansi.Strip(navRow(width, false, false, zhTheme(), false))
	require.That(t, strings.Contains(got, "+ 新会话"), got)
	got = ansi.Strip(navRow(width, false, false, testTheme(), false))
	require.That(t, strings.Contains(got, "+ New session"), got)
	zh := ansi.Strip(sidebarText(nil, zhTheme(), 40, 30, SidebarContext{}))
	mustHave(t, zh, "设置", "+ 新会话")
	en := ansi.Strip(sidebarText(nil, testTheme(), 40, 30, SidebarContext{}))
	mustHave(t, en, "Settings", "+ New session")
	require.Thatf(t, !han.MatchString(en), "English sidebar has Chinese copy:\n%s", en)
}
