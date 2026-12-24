package render

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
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

// Expanded tool bodies render Arguments and Details, so equal-length in-place
// rewrites of either payload must invalidate the cached rows.
func TestTranscriptCacheSeesInPlaceToolPayloadWhileExpanded(t *testing.T) {
	items := []view.Item{
		{ID: "u", Role: "user", Text: "run it", MessageIndex: 1},
		{ID: "t1", Role: "tool", ToolID: "t1", ToolName: "bash", HasResult: true, Text: "output", MessageIndex: 2,
			Arguments: json.RawMessage(`{"command":"ls alpha-mark"}`), Details: json.RawMessage(`{"note":"old-detail"}`)},
		{ID: "a", Role: "assistant", Text: "done", MessageIndex: 3},
	}
	var cache TranscriptCache
	opts := Options{Width: 80, Expanded: map[string]bool{"tool-group:t1": true, "t1": true}}
	render := func() string {
		t.Helper()
		return ansi.Strip(assertCachedTranscript(t, &cache, items, testTheme(), opts).FullText())
	}
	text := render()
	require.Thatf(t, strings.Contains(text, "ls alpha-mark") && strings.Contains(text, "old-detail"), "initial payload not rendered:\n%s", text)

	args := `{"command":"ps omega-mark"}`
	require.Thatf(t, len(args) == len(items[1].Arguments), "arguments length %d != %d", len(args), len(items[1].Arguments))
	copy(items[1].Arguments, args)
	text = render()
	require.Thatf(t, strings.Contains(text, "ps omega-mark") && !strings.Contains(text, "alpha-mark") && strings.Contains(text, "old-detail"),
		"in-place arguments rewrite not rendered:\n%s", text)

	details := `{"note":"new-detail"}`
	require.Thatf(t, len(details) == len(items[1].Details), "details length %d != %d", len(details), len(items[1].Details))
	copy(items[1].Details, details)
	text = render()
	require.Thatf(t, strings.Contains(text, "new-detail") && !strings.Contains(text, "old-detail") && strings.Contains(text, "ps omega-mark"),
		"in-place details rewrite not rendered:\n%s", text)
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

func TestTurnLayoutReuse(t *testing.T) {
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		theme := testTheme()
		theme.MessageStyle = style
		opts := Options{Width: 66, ShowThinking: true, ExpandTools: true}
		items := liveTurn(2)
		items[2].Text += "\n\n```go\nprintln(42)\n```"
		var cache TranscriptCache
		check := func() []turnItem {
			assertCachedTranscript(t, &cache, items, theme, opts)
			return cache.sections[0].turn
		}
		original := check()
		old := cache.sections[0].doc
		text := old.FullText()
		items[4].Text += strings.Repeat(" more", 50)
		stream := check()
		require.That(t, original[0].thought != nil && original[0].body != nil && original[1].body != nil)
		require.That(t, stream[0] == original[0] && stream[1] == original[1] && stream[2] == original[2] && stream[3] == original[3], "stream rebuilt stable parts")
		require.That(t, stream[4].thought == original[4].thought && stream[4].body != original[4].body, "prose edit rebuilt inline thought")
		items[0].Thinking += " more thinking"
		thought := check()
		require.That(t, thought[0].thought != stream[0].thought && thought[0].body == stream[0].body, "thought edit rebuilt prose")
		opts.Expanded = map[string]bool{"tool-group:t0": false}
		fold := check()
		require.That(t, fold[1].body != thought[1].body && fold[2] == thought[2] && fold[3] == thought[3], "fold rebuilt unrelated blocks")
		require.That(t, old.FullText() == text, "previously published rows changed")
	}
}

func liveTurn(n int) []view.Item {
	var items []view.Item
	for i := range n {
		items = append(items,
			view.Item{ID: fmt.Sprint("a", i), Role: "assistant", Thinking: strings.Repeat("planning ", 12), Text: "Read [file](https://example.org) and **check**."},
			view.Item{ID: fmt.Sprint("t", i), Role: "tool", ToolName: "read", Text: "one\ntwo\nthree"},
		)
	}
	return append(items, view.Item{ID: "tail", Role: "assistant", Thinking: "thinking", Text: "answer"})
}

func BenchmarkLiveTranscriptTurn(b *testing.B) {
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2} {
		b.Run(style, func(b *testing.B) {
			items := liveTurn(80)
			theme, opts := styledTheme(style), Options{Width: 96, ShowThinking: true, ExpandTools: true}
			var cache LiveTranscript
			var doc Document
			cache.Update(&doc, items, theme, opts, 0)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				items[len(items)-1].Text = []string{"Streaming **one**", "Streaming **two**"}[i%2]
				i++
				cache.Update(&doc, items, theme, opts, len(items)-1)
			}
		})
	}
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

func foldHistory(turns int) []view.Item {
	var items []view.Item
	for i := range turns {
		n := fmt.Sprint(i)
		items = append(items,
			view.Item{ID: "u" + n, Role: "user", Text: "Question " + n},
			view.Item{ID: "a" + n, Role: "assistant", Text: strings.Repeat("**Markdown** `code` 中文 text.\n\n", 8)},
			view.Item{ID: "r" + n, Role: "tool", ToolName: "read", Text: strings.Repeat("line\n", 12)},
			view.Item{ID: "b" + n, Role: "tool", ToolName: "bash", Text: "output"})
	}
	return items
}

func BenchmarkTranscriptCacheFold(b *testing.B) {
	items := foldHistory(128)
	theme := testTheme()
	for _, id := range []string{"tool-group:r64", "b64"} {
		b.Run(id, func(b *testing.B) {
			opts := Options{Width: 96, Expanded: map[string]bool{"tool-group:r64": true}}
			var cache TranscriptCache
			cache.Transcript(items, theme, opts)
			b.ReportAllocs()
			for b.Loop() {
				opts.Expanded[id] = !opts.Expanded[id]
				cache.Transcript(items, theme, opts)
			}
		})
	}
}

func TestTranscriptCacheFoldChangesOnlyOwningSection(t *testing.T) {
	items := foldHistory(6)
	theme := testTheme()
	opts := Options{Width: 80, Expanded: map[string]bool{}, ShowToolActivity: true}
	var c TranscriptCache
	assertCachedTranscript(t, &c, items, theme, opts)
	change := func(id string, section int, value bool, unset bool) {
		t.Helper()
		var blocks []*Block
		for _, s := range c.sections {
			blocks = append(blocks, &s.doc.Blocks[0])
		}
		if unset {
			delete(opts.Expanded, id)
		} else {
			opts.Expanded[id] = value
		}
		assertCachedTranscript(t, &c, items, theme, opts)
		for i, s := range c.sections {
			require.Thatf(t, i == section || &s.doc.Blocks[0] == blocks[i], "%s re-rendered unrelated section %d", id, i)
		}
	}
	change("tool-group:r3", 7, true, false)
	change("r3", 7, true, false)
	change("b3", 7, true, false)
	change("r3", 7, false, false)
	change("tool-group:r3", 7, false, true)
	// A hidden child's override must still take effect on the next group open.
	change("b3", 7, false, true)
	change("tool-group:r3", 7, true, false)
	// The active group opens without an explicit fold.
	change("b5", 11, true, false)
	change("b5", 11, false, true)
}

// Compare the whole document, including private link coordinates, block spans,
// styles, selections and numbering against the ordinary serial renderer.
func TestColdManyTurnDocumentEquivalence(t *testing.T) {
	var items []view.Item
	forms := []string{"[a](https://example.org/x)", "```go\nvar n = 3\n```", "| H | V |\n|---|---|\n| hi | [v](https://example.org) |", "你好 🙂 **bold**\n\n> note", "[ref]: https://example.org/hidden", "[alias][ref]", "<b>text</b> &amp;", "\x1b[2K\x1b]0;unsafe\aabc"}
	for i := range 70 {
		items = append(items, view.Item{ID: fmt.Sprintf("u%d", i), Role: "user", Text: forms[i%len(forms)]}, view.Item{ID: fmt.Sprintf("a%d", i), Role: "assistant", Text: fmt.Sprintf("%s\n\nAnswer %d.", forms[(i+1)%len(forms)], i), MessageIndex: i + 1})
	}
	items = append(items, view.Item{ID: "tool", Role: "tool", ToolName: "read", Text: "details"})
	for _, width := range []int{19, 88} {
		opts := Options{Width: width, ExpandTools: true}
		theme := testTheme()
		var cache TranscriptCache
		got := cache.Transcript(items, theme, opts)
		want := Transcript(items, theme, opts)
		require.Thatf(t, equalDocuments(got, want), "serial and cold document differ at width %d", width)
	}
}

func TestUserMessagePreservesNewline(t *testing.T) {
	var cache TranscriptCache
	doc := cache.Transcript([]view.Item{{Role: "user", Text: "first line\nsecond line"}}, testTheme(), Options{Width: 80})
	for i := 1; i < doc.LineCount(); i++ {
		if strings.Contains(doc.Line(i-1), "first") && strings.Contains(doc.Line(i), "second") {
			return
		}
	}
	t.Fatalf("expected consecutive message lines: %q", doc.FullText())
}

func TestColdMarkdownSkipsHugeBodiesAndDeduplicates(t *testing.T) {
	const text = "same"
	items := []view.Item{{Role: "assistant", Text: strings.Repeat("a", (64<<10)+1)}, {Role: "user", Text: text}, {Role: "user", Text: text}, {Role: "assistant", Text: text}, {Role: "tool", Text: "t"}}
	work := prepareColdMarkdown(items, 80, testTheme())
	require.Thatf(t, len(work) == 2 && work[markdownKey{text, markdownLayout{60, true}}] != nil && work[markdownKey{text, markdownLayout{76, false}}] != nil, "preparation should be scoped to small, distinct (text,width) pairs")
}

// Isolate a cold layout after native history has been decoded. Distinct message
// bodies rule out savings from memoizing a repeated fixture paragraph.
func BenchmarkColdManyTurnTranscript(b *testing.B) {
	var items []view.Item
	for i := range 600 {
		items = append(items, view.Item{ID: fmt.Sprint("q", i), Role: "user", Text: fmt.Sprintf("Question %d: please explain the next change.", i)}, view.Item{ID: fmt.Sprint("a", i), Role: "assistant", Text: fmt.Sprintf("Step %d: update **the adapter** to call `dispatch`.\n\n- Verify the status.\n- Run the unit tests.", i)})
	}
	theme, opts := testTheme(), Options{Width: 92, MessageCount: len(items)}
	b.ReportAllocs()
	for b.Loop() {
		var c TranscriptCache
		_ = c.Transcript(items, theme, opts)
	}
}

func BenchmarkLiveTranscriptStreamingWithCode(b *testing.B) {
	prose := strings.Repeat("This paragraph explains the streaming algorithm with **bold text** and `inline code` clearly.\n\n", 10)
	code := "```go\n" + strings.Repeat("func process(items []int, limit int) bool {\n\tfor i := 0; i < len(items); i++ {\n\t\tif items[i] < limit {\n\t\t\treturn true\n\t\t}\n\t}\n\treturn false\n}\n", 15) + "```\n\n"
	base := prose + code
	items := []view.Item{
		{ID: "u0", Role: "user", Text: "Show the implementation."},
		{ID: "a0", Role: "assistant", Text: base},
	}
	theme, opts := testTheme(), Options{Width: 100}
	var live LiveTranscript
	var doc Document
	live.Update(&doc, items, theme, opts, 0)
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		items[1].Text = base + fmt.Sprintf("Streaming explanation delta %d.", i)
		i++
		live.Update(&doc, items, theme, opts, 1)
	}
}

// The same ToolID survives a partial result, a late replacement, then a
// branch refresh without aliasing an older layout snapshot.
func TestNativePayloadVersionsInConcurrentLayout(t *testing.T) {
	var state proto.Snapshot
	branch := func(value string) {
		t.Helper()
		next := view.Item{ID: "t", Role: "tool", ToolName: "example", Text: "ok", HasResult: true, Arguments: []byte(fmt.Sprintf(`{"arg":%q}`, value)), Details: []byte(fmt.Sprintf(`{"result":%q}`, value))}
		require.NoError(t, state.Apply(proto.Patch{Revision: state.Revision + 1, Items: &proto.ItemsPatch{Items: []view.Item{next}}}))
	}
	branch("left")
	old := state.Items[0].LayoutSnapshot()
	var c TranscriptCache
	c.Transcript([]view.Item{old}, testTheme(), Options{Width: 80, ExpandTools: true})
	original := state.Items[0]
	branch("right")
	for _, check := range []struct {
		item  view.Item
		value string
	}{{original, "left"}, {old.MaterializeLayoutJSON(), "left"}, {state.Items[0].LayoutSnapshot().MaterializeLayoutJSON(), "right"}} {
		require.Thatf(t, string(check.item.Arguments) == fmt.Sprintf(`{"arg":%q}`, check.value) && string(check.item.Details) == fmt.Sprintf(`{"result":%q}`, check.value), "aliased/stale version: %s %s", check.item.Arguments, check.item.Details)
	}
	// The public RawMessages can themselves be retained/mutated by an extension
	// while the immutable layout input remains the native projection version.
	state.Items[0].Arguments[0] = 'x'
	got := state.Items[0].LayoutSnapshot().MaterializeLayoutJSON()
	require.That(t, got.Arguments[0] == '{', "mutable view reached native layout version")
	var versions []view.Item
	for n := 1; n <= 3; n++ {
		err := state.Apply(proto.Patch{Revision: state.Revision + 1, Items: &proto.ItemsPatch{Items: []view.Item{{ID: "t", Arguments: []byte(`{"x":1}`), Details: []byte(fmt.Sprintf(`{"n":%d}`, n))}}}})
		require.NoError(t, err)
		versions = append(versions, state.Items[0].LayoutSnapshot())
	}
	for n, it := range versions {
		it = it.MaterializeLayoutJSON()
		require.That(t, string(it.Arguments) == `{"x":1}` && string(it.Details) == fmt.Sprintf(`{"n":%d}`, n+1), "lost/inherited wrong field version", string(it.Arguments), string(it.Details))
	}
}

func TestLiveTranscriptStreamingCachesCodeBlocksAndProseAcrossBrackets(t *testing.T) {
	prose := strings.Repeat("Streaming paragraph with **bold** and plain prose only.\n\n", 10)
	code := "```go\nfunc f(xs []int) bool {\n\treturn len(xs) < 10\n}\n```\n\n"
	items := []view.Item{
		{ID: "u0", Role: "user", Text: "Explain"},
		{ID: "a0", Role: "assistant", Text: prose + code + "Delta 1."},
	}
	theme, opts := testTheme(), Options{Width: 96}
	var live LiveTranscript
	var doc Document
	live.Update(&doc, items, theme, opts, 0)
	require.That(t, equalDocuments(doc, Transcript(items, theme, opts)), "initial live render diverged")
	require.That(t, len(live.prose.rows) > 0, "prose prefix checkpoint bailed out on '['/'<' inside code block")
	require.That(t, len(live.tail.sections) == 1 && len(live.tail.sections[0].codeBlocks) == 1, "completed code block not cached")

	var cachedSlice *string
	for _, rows := range live.tail.sections[0].codeBlocks {
		cachedSlice = &rows[0]
	}

	items[1].Text = prose + code + "Delta 1. Delta 2 with more explanation."
	live.Update(&doc, items, theme, opts, 1)
	require.That(t, equalDocuments(doc, Transcript(items, theme, opts)), "delta live render diverged")
	require.That(t, len(live.prose.rows) > 0, "prose prefix checkpoint lost on delta")
	var nextSlice *string
	for _, rows := range live.tail.sections[0].codeBlocks {
		nextSlice = &rows[0]
	}
	require.That(t, nextSlice == cachedSlice, "completed code block was re-highlighted instead of reused")

	// Reference link outside the code block must still invalidate prose prefix and stay exact.
	items[1].Text = "[ref] prose\n\n" + prose + code + "[ref]: https://example.test\n"
	live.Update(&doc, items, theme, opts, 2)
	require.That(t, equalDocuments(doc, Transcript(items, theme, opts)), "reference link outside code block diverged")
	require.That(t, len(live.prose.rows) == 0, "reference link in prose did not clear prefix cache")
}
