package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestAssistantStatsInTitleAndCache(t *testing.T) {
	items := []view.Item{{ID: "u", Role: "user", Text: "hello"}, {ID: "a", Role: "assistant", Text: "answer"}}
	opts := Options{Width: 120, AssistantTitle: "Model", AssistantStats: map[string]string{}}
	var cache TranscriptCache
	before := cache.Transcript(items, testTheme(), opts)
	stats := "↑35k ↓1k · 28s"
	opts.AssistantStats["a"] = stats
	doc := cache.Transcript(items, testTheme(), opts)
	require.That(t, doc.FullText() != before.FullText(), "new metrics did not invalidate cache")
	for _, row := range strings.Split(ansi.Strip(doc.FullText()), "\n") {
		require.That(t, !strings.Contains(row, stats) || strings.Contains(row, "╭─ 󰧑 Model · "+stats), "metrics are not in the title")
	}
	require.That(t, strings.Count(ansi.Strip(doc.FullText()), stats) == 1, "missing or duplicated metrics")
	require.That(t, doc.FullText() == Transcript(items, testTheme(), opts).FullText(), "cached rendering differs")
	opts.AssistantStats["a"] = "↑40k ↓2k · 40s"
	require.That(t, cache.Transcript(items, testTheme(), opts).FullText() != doc.FullText(), "in-place metrics update was cached")
	for _, width := range []int{1, 8, 20, 40, 120} {
		opts.Width = width
		checkWidth(t, cache.Transcript(items, testTheme(), opts).FullText(), width)
	}
}
