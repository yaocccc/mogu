package render

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func assertCachedTranscript(t *testing.T, cache *TranscriptCache, items []view.Item, theme config.Theme, opts Options) Document {
	t.Helper()
	got, want := cache.Transcript(items, theme, opts), Transcript(items, theme, opts)
	require.Thatf(t, equalDocuments(got, want), "cached transcript differs\ngot: %#v\nwant: %#v", got, want)
	return got
}

func TestTranscriptCacheMatchesPresentationChanges(t *testing.T) {
	items := []view.Item{
		{ID: "u", Role: "user", Text: "**Question** 中文", MessageIndex: 1},
		{ID: "a", Role: "assistant", Text: "# Answer\n\n```go\nfunc f() {}\n```", Thinking: "private reasoning", MessageIndex: 2},
		{ID: "t1", Role: "tool", ToolID: "t1", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls"}`), Text: "output", Running: true, MessageIndex: 3},
		{ID: "t2", Role: "tool", ToolID: "t2", ToolName: "read", Text: "second result", MessageIndex: 4},
		{ID: "thinking", Role: "thinking", Text: "hidden", MessageIndex: 5},
		{ID: "system", Role: "system", Text: "Notice"},
		{ID: "unknown", Role: "custom", Text: "fallback"},
		{ID: "u2", Role: "user", Text: "Next", MessageIndex: 6},
		{ID: "a2", Role: "assistant", Text: "Stream", MessageIndex: 7},
	}
	var cache TranscriptCache
	theme := testTheme()
	opts := Options{Width: 80, Expanded: map[string]bool{}}
	check := func() {
		assertCachedTranscript(t, &cache, items, theme, opts)
		assertCachedTranscript(t, &cache, items, theme, opts)
	}
	check()
	items[len(items)-1].Text += " more **text**"
	check()
	items[2].Running = false
	items[2].HasResult = true
	items[2].EstimatedTokens = 42
	check()
	// Raw messages may be mutated in place; saved keys must not alias them.
	copy(items[2].Arguments, `{"command":"ps"}`)
	check()
	items[2].Details = json.RawMessage(`{"x":1}`)
	check()
	copy(items[2].Details, `{"x":2}`)
	check()
	items[2].Error = true
	check()
	opts.Expanded["tool-group:t1"] = true
	check()
	opts.Expanded["t1"] = true
	check()
	opts.ExpandTools = true
	check()
	opts.ShowThinking = true
	check()
	opts.AssistantTitle = "New model"
	check()
	opts.MessageCount = 50
	check()
	theme.Text = "#ff0000"
	theme.AssistantBackground = "#001122"
	check()
	for _, width := range []int{1, 7, 8, 20, 40, 132, 0, 80} {
		opts.Width = width
		check()
	}
	items[1].MessageIndex = 25
	check()
	items = append(items[:1], items[2:]...)
	check()
	items = items[:2]
	check()
	items = nil
	check()
}

func TestTranscriptCachePreservesHiddenAndEmptySections(t *testing.T) {
	for _, width := range []int{1, 8, 80} {
		var cache TranscriptCache
		opts := Options{Width: width}
		cases := [][]view.Item{
			{{Role: "assistant", Thinking: "hidden", MessageIndex: 8}},
			{{Role: "user"}, {Role: "system"}, {Role: "assistant"}, {Role: "notice"}},
			{{Role: "assistant", Text: "one"}, {Role: "thinking", Text: "hidden"}, {Role: "assistant", Text: "two"}},
			{{Role: "assistant", Thinking: "hidden", Error: true}, {Role: "user", Text: "two"}},
		}
		for _, items := range cases {
			assertCachedTranscript(t, &cache, items, testTheme(), opts)
		}
	}
}

func TestTranscriptCacheMeasuresGapsBetweenAssistantMessages(t *testing.T) {
	items := []view.Item{
		{ID: "a", Role: "assistant", Text: "**宽**\n\ntrailing paragraph"},
		{ID: "tool", Role: "tool", ToolName: "read", Text: "output"},
		{ID: "b", Role: "assistant", Text: "```go\nvar x int\n```", Thinking: "reasoning", Error: true},
		{ID: "c", Role: "assistant", Text: "more\n\ntext"},
	}
	var cache TranscriptCache
	opts := Options{Width: 80, ShowThinking: true}
	for _, s := range []string{"reasoning", "the widest row is now between two cached messages", ""} {
		items[2].Thinking = s
		assertCachedTranscript(t, &cache, items, testTheme(), opts)
	}
}

func TestTranscriptCacheReusesHistoryAndDiscardsStreamingVersions(t *testing.T) {
	var cache TranscriptCache
	opts := Options{Width: 80}
	items := []view.Item{
		{ID: "u", Role: "user", Text: "Question"},
		{ID: "a", Role: "assistant", Text: "Historical **answer**"},
		{ID: "u2", Role: "user", Text: "Continue"},
		{ID: "a2", Role: "assistant", Text: "Stable part of active bubble"},
		{ID: "a3", Role: "assistant", Text: "Stream"},
	}
	doc := cache.Transcript(items, testTheme(), opts)
	history := &cache.sections[1].doc.Blocks[0]
	key := markdownKey{items[3].Text, markdownLayout{76, false}}
	stable := &cache.sections[3].markdown[key].rows[0]
	// Returned navigation blocks must not expose mutable cache storage.
	doc.Blocks[0].Start = 999
	assertCachedTranscript(t, &cache, items, testTheme(), opts)
	for i := 0; i < 30; i++ {
		items[4].Text = fmt.Sprintf("Streaming version %d", i)
		assertCachedTranscript(t, &cache, items, testTheme(), opts)
		require.That(t, history == &cache.sections[1].doc.Blocks[0], "unchanged history was rendered again")
		require.That(t, stable == &cache.sections[3].markdown[key].rows[0], "stable Markdown in active bubble was rendered again")
		require.That(t, len(cache.sections) == 4 && len(cache.sections[3].markdown) == 2, "old streaming versions retained")
	}
	opts.MessageCount = 99
	assertCachedTranscript(t, &cache, items, testTheme(), opts)
	require.That(t, history == &cache.sections[1].doc.Blocks[0], "metadata-only change invalidated history")
	items = items[:1]
	assertCachedTranscript(t, &cache, items, testTheme(), opts)
	require.That(t, len(cache.sections) == 1, "removed sections retained")
	cache.Transcript(nil, testTheme(), opts)
	require.That(t, len(cache.sections) == 0, "cache retained a previous session")
}

// A tool starting/stopping or the arrival of turn statistics must not
// discard Markdown and frames for all the unrelated turns before it.
func TestTranscriptCacheIsolatesTurnPresentation(t *testing.T) {
	items := []view.Item{
		{ID: "a", Role: "assistant", Text: "Stable **history**"},
		{ID: "u", Role: "user", Text: "Next"},
		{ID: "tool", Role: "tool", ToolName: "read"},
	}
	opts := Options{Width: 80, AssistantStats: map[string]string{}}
	theme := testTheme()
	var cache TranscriptCache
	assertCachedTranscript(t, &cache, items, theme, opts)
	history := &cache.sections[0].doc.Blocks[0]
	user := &cache.sections[1].doc.Blocks[0]
	for _, active := range []bool{true, false} {
		opts.ShowToolActivity = active
		assertCachedTranscript(t, &cache, items, theme, opts)
		require.That(t, history == &cache.sections[0].doc.Blocks[0] && user == &cache.sections[1].doc.Blocks[0], "changed tool activity discarded unrelated frames")
	}
	for _, stats := range []string{"3s", "5s", ""} {
		opts.AssistantStats["tool"] = stats
		assertCachedTranscript(t, &cache, items, theme, opts)
		require.That(t, history == &cache.sections[0].doc.Blocks[0] && user == &cache.sections[1].doc.Blocks[0], "changed statistics discarded unrelated frames")
	}
}

func TestTranscriptCachePrepend(t *testing.T) {
	items := foldHistory(4)
	theme, opts := testTheme(), Options{Width: 80}
	var c TranscriptCache
	// The first loaded tool run will join its earlier assistant message.
	c.Transcript(items[6:], theme, opts)
	stable := &c.sections[2].doc.Blocks[0]
	opts.Expanded = map[string]bool{"tool-group:r3": true}
	assertCachedTranscript(t, &c, items, theme, opts)
	require.That(t, stable == &c.sections[5].doc.Blocks[0], "prepend re-rendered an unchanged turn")
}

func TestLiveTranscriptMatchesFullLayout(t *testing.T) {
	items := []view.Item{
		{ID: "u", Role: "user", Text: "see main.go [image1]", Images: []view.Image{{Data: "one"}}},
		{ID: "old", Role: "tool", ToolName: "read", Text: "history"},
		{ID: "hidden", Role: "thinking", Text: "hidden", MessageIndex: 12},
		{ID: "next", Role: "user", Text: "continue", MessageIndex: 4},
		{ID: "t", Role: "tool", ToolName: "write", Running: true},
		{ID: "a", Role: "assistant", Text: "see src/live.go", MessageIndex: 16},
	}
	theme := testTheme()
	opts := Options{Width: 80, ShowToolActivity: true, Expanded: map[string]bool{}}
	var cache LiveTranscript
	var doc Document
	check := func(unchanged int) {
		t.Helper()
		cache.Update(&doc, items, theme, opts, unchanged)
		want := Transcript(items, theme, opts)
		require.That(t, equalDocuments(doc, want), "live layout or navigation differs")
		require.That(t, doc.ByteLen() == want.ByteLen() && doc.FullText() == want.FullText(), "live bytes differ")
		require.That(t, strings.Join(doc.Range(0, doc.LineCount()), "\n") == want.FullText(), "range across turns differs")
	}
	check(0)
	held, before := doc.DocumentRows, doc.FullText()
	for _, body := range []string{"", "new **answer**", "```go\nvar a int\n```", "src/new.go"} {
		items[5].Text = body
		check(5)
	}
	require.That(t, held.FullText() == before, "streaming mutated selection rows")
	require.That(t, held.WithLine(0, "changed").Line(0) == "changed" && held.FullText() == before, "prefix edit leaked")
	items = items[:4]
	check(4)
	items = append(items, view.Item{ID: "reply", Role: "assistant", Text: "again"})
	check(4)
	opts.Expanded["tool-group:old"] = true
	check(0)
	opts.Width = 32
	check(len(items))
	items[0].Text = "replacement"
	check(0)
	items = nil
	check(0)
}

func BenchmarkTranscriptTail(b *testing.B) {
	for _, n := range []int{5000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			items := make([]view.Item, n)
			for i := range items {
				items[i] = view.Item{ID: fmt.Sprint(i), Role: []string{"user", "assistant"}[i%2], Text: "A short **message**", MessageIndex: i + 1}
			}
			theme, opts := testTheme(), Options{Width: 96}
			var cache LiveTranscript
			var doc Document
			cache.Update(&doc, items, theme, opts, 0)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				items[n-1].Text = []string{"Streaming **one**", "Streaming **two**"}[i%2]
				i++
				cache.Update(&doc, items, theme, opts, n-1)
			}
		})
	}
}

func BenchmarkTranscriptCachePrepend(b *testing.B) {
	items := foldHistory(128)
	theme, opts := testTheme(), Options{Width: 96}
	var loaded TranscriptCache
	loaded.Transcript(items[16*4:], theme, opts)
	b.ReportAllocs()
	for b.Loop() {
		cache := loaded
		cache.Transcript(items, theme, opts)
	}
}

func BenchmarkTranscriptCacheToolActivity(b *testing.B) {
	var items []view.Item
	for i := 0; i < 32; i++ {
		items = append(items, view.Item{ID: fmt.Sprintf("u%d", i), Role: "user", Text: "Question"},
			view.Item{ID: fmt.Sprintf("a%d", i), Role: "assistant", Text: "History with **bold** text, lists and `code`.\n\n- one\n- two"})
	}
	items = append(items, view.Item{ID: "u", Role: "user", Text: "Next"}, view.Item{ID: "tool", Role: "tool", ToolName: "read"})
	theme, opts := testTheme(), Options{Width: 80}
	var cache TranscriptCache
	cache.Transcript(items, theme, opts)
	b.ReportAllocs()
	for b.Loop() {
		opts.ShowToolActivity = !opts.ShowToolActivity
		cache.Transcript(items, theme, opts)
	}
}

func BenchmarkTranscriptStreaming(b *testing.B) {
	body := strings.Repeat("This is a representative assistant paragraph with **bold text**, `inline code`, and implementation details.\n\n", 8) + "```go\nfunc example() string {\n return \"hello\"\n}\n```\n"
	for _, grouped := range []bool{false, true} {
		layout := "turns"
		if grouped {
			layout = "single-group"
		}
		for _, n := range []int{50, 100} {
			for _, cached := range []bool{false, true} {
				mode := "uncached"
				if cached {
					mode = "cached"
				}
				b.Run(fmt.Sprintf("%s/%d/%s", layout, n, mode), func(b *testing.B) {
					var items []view.Item
					for i := 0; i < n; i++ {
						if !grouped {
							items = append(items, view.Item{ID: fmt.Sprintf("u%d", i), Role: "user", Text: "Please continue."})
						}
						items = append(items, view.Item{ID: fmt.Sprintf("a%d", i), Role: "assistant", Text: fmt.Sprintf("Message %d\n\n", i) + body})
					}
					theme, opts := testTheme(), Options{Width: 100}
					var cache TranscriptCache
					cache.Transcript(items, theme, opts)
					b.ReportAllocs()
					i := 0
					for b.Loop() {
						items[len(items)-1].Text = body + fmt.Sprintf("\nStreaming revision %d", i)
						i++
						if cached {
							cache.Transcript(items, theme, opts)
						} else {
							Transcript(items, theme, opts)
						}
					}
				})
			}
		}
	}
}

func TestMarkdownMarginPreservesCachedRows(t *testing.T) {
	theme := testTheme()
	theme.MessageStyle = config.MessageStyle3
	for _, tc := range []struct {
		role  string
		width int
	}{{MarkdownRole, 52}, {"user", 7}, {MarkdownRole, 1}} {
		t.Run(fmt.Sprintf("%s/%d", tc.role, tc.width), func(t *testing.T) {
			opts := Options{Width: tc.width}
			item := view.Item{ID: "doc", Role: tc.role, Text: "src/main.go"}
			var base TranscriptCache
			held := base.Transcript([]view.Item{item}, theme, opts)
			before := held.FullText()
			item.MessageIndex++ // New section metadata with the same cached body.
			want := Transcript([]view.Item{item}, theme, opts)
			for range 3 {
				t.Run("layout", func(t *testing.T) {
					t.Parallel()
					cache := base
					got := cache.Transcript([]view.Item{item}, theme, opts)
					require.That(t, equalDocuments(got, want), "cached indentation or targets changed")
					require.That(t, held.FullText() == before, "new layout changed an old document")
				})
			}
		})
	}
}
