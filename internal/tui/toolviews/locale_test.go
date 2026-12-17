package toolviews_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/view"
)

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func renderIn(lang i18n.Language, items ...view.Item) string {
	theme := apiTheme()
	theme.Language = lang
	doc := render.Transcript(items, theme, render.Options{Tools: toolviews.New(), Width: 110, ExpandTools: true})
	return ansi.Strip(doc.FullText())
}

func questionItem() view.Item {
	return view.Item{ID: "q", Role: "tool", ToolName: "ask_question", Running: true,
		Arguments: json.RawMessage(`{"questions":[{"question":"Pick one","options":["A","B"],"multiSelect":true}]}`)}
}

// The cards switch between English and Chinese copy; the tool data shown in
// them (titles, modes, options) never changes.
func TestCardsFollowThemeLanguage(t *testing.T) {
	data := []string{"Inspect the parser", "Fix the lexer", "Pick one"}
	en := renderIn(i18n.English, runningWorker(), questionItem())
	zh := renderIn(i18n.Chinese, runningWorker(), questionItem())
	for _, want := range append([]string{"worker · 1 scout, 1 executor · running", "4 turns", "Pick one (multiple choice)", "Waiting for answer"}, data...) {
		require.Thatf(t, strings.Contains(en, want), "English card lacks %q:\n%s", want, en)
	}
	for _, want := range append([]string{"worker · 1 scout, 1 executor · 运行中", "4 轮", "Pick one（多选）", "等待回答"}, data...) {
		require.Thatf(t, strings.Contains(zh, want), "Chinese card lacks %q:\n%s", want, zh)
	}
	for _, line := range strings.Split(en, "\n") {
		require.Thatf(t, !hasHan(line), "English card shows Chinese copy: %q", line)
	}
	for _, leftover := range []string{"2 tasks", "turns", "Activity", "(running…)", "multiple choice", "Waiting for answer"} {
		require.Thatf(t, !strings.Contains(zh, leftover), "Chinese card keeps English %q:\n%s", leftover, zh)
	}
}

func TestWorkerTaskSummaryFollowsThemeLanguage(t *testing.T) {
	item, _, ok := toolviews.WorkerTask(runningWorker(), workerTaskKeys(t)[1])
	require.That(t, ok, "task not found")
	for _, c := range []struct {
		lang i18n.Language
		want []string
	}{
		{i18n.English, []string{"Brief details · full session record unavailable", "REASON", "Task\nFix the lexer", "Status  ✓ completed", "Mode  executor", "Preset  normal", "Summary", "LEXER_FIXED_CONCLUSION"}},
		{i18n.Chinese, []string{"简要详情 · 完整会话记录不可用", "REASON", "任务\nFix the lexer", "状态  ✓ 已完成", "模式  executor", "档位  normal", "摘要", "LEXER_FIXED_CONCLUSION"}},
	} {
		theme := apiTheme()
		theme.Language = c.lang
		rows := toolviews.WorkerTaskSummary(item, "REASON", theme, 70)
		text := ansi.Strip(strings.Join(rows, "\n"))
		// The header and reason come first; there is no batch heading.
		require.Thatf(t, strings.HasPrefix(text, c.want[0]+"\nREASON") && !strings.Contains(text, "Task 1 ·") && !strings.Contains(text, "任务 1 ·"), "%s summary header:\n%s", c.lang, text)
		for _, want := range c.want {
			require.Thatf(t, strings.Contains(text, want), "%s summary lacks %q:\n%s", c.lang, want, text)
		}
		for _, row := range rows {
			require.Thatf(t, ansi.StringWidth(row) <= 70, "row wider than 70: %q", ansi.Strip(row))
		}
		require.Thatf(t, c.lang != i18n.English || !hasHan(text), "English summary shows Chinese copy:\n%s", text)
	}
}

// workerTaskKeys returns the inspector keys of runningWorker's two task blocks.
func workerTaskKeys(t *testing.T) []string {
	t.Helper()
	doc := render.Transcript([]view.Item{runningWorker()}, apiTheme(), render.Options{Tools: toolviews.New(), Width: 110, ExpandTools: true})
	var keys []string
	for _, b := range doc.Blocks {
		if b.InspectorTask != "" {
			keys = append(keys, b.InspectorTask)
		}
	}
	require.Thatf(t, len(keys) == 2, "task blocks %v", keys)
	return keys
}
