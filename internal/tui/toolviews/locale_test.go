package toolviews_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"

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
// them (titles, objectives, conclusions, batch IDs, options) never changes.
func TestCardsFollowThemeLanguage(t *testing.T) {
	data := []string{"batch-7f3a", "Inspect the parser", "Fix the lexer", "LEXER_FIXED_CONCLUSION", "read parser.go", "bash go test ./parser", "Pick one"}
	en := renderIn(i18n.English, runningWorker(), questionItem())
	zh := renderIn(i18n.Chinese, runningWorker(), questionItem())
	for _, want := range append([]string{"worker · 2 tasks · running · batch-7f3a", "4 turns", "≡ Activity", "(running…)", "Pick one (multiple choice)", "Waiting for answer"}, data...) {
		if !strings.Contains(en, want) {
			t.Fatalf("English card lacks %q:\n%s", want, en)
		}
	}
	for _, want := range append([]string{"worker · 2 个任务 · 运行中 · batch-7f3a", "4 轮", "≡ 活动", "(运行中…)", "Pick one（多选）", "等待回答"}, data...) {
		if !strings.Contains(zh, want) {
			t.Fatalf("Chinese card lacks %q:\n%s", want, zh)
		}
	}
	for _, line := range strings.Split(en, "\n") {
		if hasHan(line) {
			t.Fatalf("English card shows Chinese copy: %q", line)
		}
	}
	for _, leftover := range []string{"2 tasks", "turns", "Activity", "(running…)", "multiple choice", "Waiting for answer"} {
		if strings.Contains(zh, leftover) {
			t.Fatalf("Chinese card keeps English %q:\n%s", leftover, zh)
		}
	}
}

func TestWorkerTaskSummaryFollowsThemeLanguage(t *testing.T) {
	item, _, ok := toolviews.WorkerTask(runningWorker(), workerTaskKey(t, 1))
	if !ok {
		t.Fatal("task not found")
	}
	for _, c := range []struct {
		lang i18n.Language
		want []string
	}{
		{i18n.English, []string{"Brief details · full session record unavailable", "REASON", "Tasks · 1", "✓ Task 1 · completed", "Summary", "LEXER_FIXED_CONCLUSION"}},
		{i18n.Chinese, []string{"简要详情 · 完整会话记录不可用", "REASON", "任务 · 1", "✓ 任务 1 · 已完成", "摘要", "LEXER_FIXED_CONCLUSION"}},
	} {
		theme := apiTheme()
		theme.Language = c.lang
		text := ansi.Strip(strings.Join(toolviews.WorkerTaskSummary(item, "REASON", theme, 80, toolviews.New()), "\n"))
		for _, want := range c.want {
			if !strings.Contains(text, want) {
				t.Fatalf("%s summary lacks %q:\n%s", c.lang, want, text)
			}
		}
		if c.lang == i18n.English && hasHan(text) {
			t.Fatalf("English summary shows Chinese copy:\n%s", text)
		}
	}
}

// workerTaskKey returns the inspector key of the task at position i.
func workerTaskKey(t *testing.T, i int) string {
	t.Helper()
	doc := render.Transcript([]view.Item{runningWorker()}, apiTheme(), render.Options{Tools: toolviews.New(), Width: 110, ExpandTools: true})
	var keys []string
	for _, b := range doc.Blocks {
		if b.InspectorTask != "" {
			keys = append(keys, b.InspectorTask)
		}
	}
	if i >= len(keys) {
		t.Fatalf("only %d task blocks", len(keys))
	}
	return keys[i]
}
