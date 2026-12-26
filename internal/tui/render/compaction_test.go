package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestCompactionStats(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		before, after int
		want          string
	}{
		{80000, 24000, "≈80K → 24K tokens · −70%"},
		{100, 125, "≈100 → 125 tokens · +25%"},
		{100, 100, "≈100 → 100 tokens · 0%"},
		{100, 0, "≈100 → 0 tokens · −100%"},
		{0, 10, "≈0 → 10 tokens"},
		{0, 0, "≈0 → 0 tokens"},
		{-1, 10, ""},
	} {
		got := compactionStats(&view.CompactionMetrics{BeforeTokens: tc.before, AfterTokens: tc.after})
		require.Thatf(t, got == tc.want, "%d → %d: got %q, want %q", tc.before, tc.after, got, tc.want)
	}
	require.That(t, compactionStats(nil) == "", "invented missing metrics")
}

func TestCompactionStatsInvalidateTranscriptCache(t *testing.T) {
	t.Parallel()
	var cache TranscriptCache
	items := []view.Item{{ID: "c", Role: "system", Text: "Context compacted — earlier messages retained\nSummary"}}
	opts := Options{Width: 80}
	assertCachedTranscript(t, &cache, items, testTheme(), opts)
	items[0].Compaction = &view.CompactionMetrics{BeforeTokens: 80000, AfterTokens: 24000}
	assertCachedTranscript(t, &cache, items, testTheme(), opts)
	items[0].Compaction.AfterTokens = 40000
	assertCachedTranscript(t, &cache, items, testTheme(), opts)
	items[0].Compaction = nil
	assertCachedTranscript(t, &cache, items, testTheme(), opts)
}

func TestCompactionStatsTranscript(t *testing.T) {
	t.Parallel()
	item := view.Item{ID: "c", Role: "system", Text: "Context compacted — earlier messages retained\n# Summary\nContinue verification",
		Compaction: &view.CompactionMetrics{BeforeTokens: 80000, AfterTokens: 24000}}
	for _, width := range []int{80, 32, 20, 7} {
		doc := Transcript([]view.Item{item}, testTheme(), Options{Width: width})
		plain := ansi.Strip(doc.FullText())
		for _, token := range []string{"≈80K", "24K", "tokens", "−70%"} {
			require.Thatf(t, strings.Contains(plain, token), "width %d lost %q:\n%s", width, token, plain)
		}
		require.That(t, !strings.Contains(plain, "×"), "multiplicative ratio should not be shown")
		checkWidth(t, doc.FullText(), width)
		require.Thatf(t, len(doc.Blocks) == 1 && doc.Blocks[0].End == len(strings.Split(doc.FullText(), "\n")), "metrics escaped their checkpoint block: %#v", doc.Blocks)
	}
	item.Compaction = nil
	plain := ansi.Strip(Transcript([]view.Item{item}, testTheme(), Options{Width: 80}).FullText())
	require.That(t, strings.Contains(plain, "Context compacted · Continue verification") && !strings.Contains(plain, "tokens"), "old checkpoint rendering changed:", plain)
}

func TestContextLabel(t *testing.T) {
	t.Parallel()
	percent, tokens := 12.34, 132000
	for _, tc := range []struct {
		name  string
		state proto.SessionMeta
		want  string
	}{
		{"known", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}, Stats: view.Stats{ContextPercent: &percent, ContextTokens: &tokens}}, "12.3% 132K/1M"},
		{"derived percent", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}, Stats: view.Stats{ContextTokens: &tokens}}, "13.2% 132K/1M"},
		// Unknown parts are left out, never shown as placeholders or zero.
		{"percent only", proto.SessionMeta{Stats: view.Stats{ContextPercent: &percent}}, "12.3%"},
		{"percent and window", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}, Stats: view.Stats{ContextPercent: &percent}}, "12.3%"},
		{"window only", proto.SessionMeta{Model: view.ModelInfo{ContextWindow: 1000000}}, ""},
		{"tokens without window", proto.SessionMeta{Stats: view.Stats{ContextTokens: &tokens}}, "132K tokens"},
		{"unknown", proto.SessionMeta{}, ""},
	} {
		got := ContextLabel(tc.state)
		require.Thatf(t, got == tc.want, "%s: %q, want %q", tc.name, got, tc.want)
	}
}
