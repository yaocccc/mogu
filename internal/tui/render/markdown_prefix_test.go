package render

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestLiveMarkdownSplits(t *testing.T) {
	const paragraph = "## Notes\n\nSome **strong** and `code` plus words for testing here.\n\n"
	prefix := strings.Repeat(paragraph, 9)
	for _, tc := range []struct{ name, body string }{
		{"prose", strings.Repeat(paragraph, 6) + "### 标题\n\n中文 👩‍💻 🇨🇳 é &amp; **bold**\n\n" + strings.Repeat("界abc", 140)},
		{"list", "- outer\n  - nested\n\n    continuation\n\n  - next\n\n- end\n\n> quote\n>\n> 1. list\n>    lazy continuation"},
		{"code", "```go\nfunc main() {\n\n\tf()\n}\n```\n\nsee src/main.go and https://example.org\n\n~~~text\n\n```\n~~~"},
		{"table", "Name | Value\n--- | :---:\n中 | `value`\n\nSetext\n=====\n\nMore\n---\n\nTerm\n\n: definition"},
		{"references", "[early][id] and [^1]\n\n```\n[id]: ignored\n```\n\n[id]: https://example.org\n\n[^1]: note"},
		{"html", "<div>\n\n**inner**\n\n</div>\n\n<!-- comment\n\nend -->\n\n\x1b[31mtext&#27;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(17, 43))
			var cuts []int
			for i := 0; i < len(tc.body); i += 1 + rng.IntN(27) {
				cuts = append(cuts, i)
			}
			for _, token := range []string{"中", "👩", "```", "~~~", "- nested", "[id]:", "---"} {
				if i := strings.Index(tc.body, token); i >= 0 {
					cuts = append(cuts, i+1, i+2)
				}
			}
			cuts = append(cuts, len(tc.body))
			slices.Sort(cuts)
			var live LiveTranscript
			var doc Document
			theme, opts := testTheme(), Options{Width: 45}
			items := []view.Item{{ID: "a", Role: "assistant", Running: true, MessageIndex: 1}}
			for _, end := range slices.Compact(cuts) {
				items[0].Text = prefix + tc.body[:end]
				live.Update(&doc, items, theme, opts, 0)
				checkLiveMarkdown(t, doc, items, theme, opts)
				if end == 0 && len(live.prose.rows) == 0 {
					t.Fatal("fixture did not cache a prefix")
				}
			}
		})
	}
}

func TestLiveMarkdownCheckpoint(t *testing.T) {
	var live LiveTranscript
	var doc Document
	theme, opts := testTheme(), Options{Width: 58}
	items := []view.Item{{ID: "a", Role: "assistant"}}
	check := func(text string) {
		t.Helper()
		items[0].Text = text
		live.Update(&doc, items, theme, opts, 0)
		checkLiveMarkdown(t, doc, items, theme, opts)
	}
	prefix := strings.Repeat("A **wrapped** paragraph with some 中文 and emoji 👩‍💻.\n\n", 12)
	check(prefix)
	first := live.prose
	if len(first.compacted) == 0 {
		t.Fatal("missing compact prefix")
	}
	held, before := doc.DocumentRows, doc.FullText()
	check(prefix + "in progress")
	if len(live.prose.rows) == 0 || &first.rows[0] != &live.prose.rows[0] {
		t.Fatal("re-rendered unchanged prose")
	}
	check(prefix + prefix)
	if live.prose.start <= first.start {
		t.Fatal("checkpoint did not advance")
	}
	check(prefix + prefix + ": definition\n")
	check(strings.Replace(prefix, "wrapped", "changed", 1))
	check("[link][ref]\n\n" + prefix)
	check("[link][ref]\n\n" + prefix + "[ref]: https://example.org")
	if len(live.prose.rows) != 0 {
		t.Fatal("cached a possible reference link")
	}
	opts.Width = 23
	check(prefix)
	theme.MessageStyle, theme.Accent = config.MessageStyle2, "#123456"
	check(prefix)
	check(prefix + "see src/a.go\n")
	if held.FullText() != before {
		t.Fatal("changed published rows")
	}
}

func checkLiveMarkdown(t *testing.T, got Document, items []view.Item, theme config.Theme, opts Options) {
	t.Helper()
	want := Transcript(items, theme, opts)
	if !equalDocuments(got, want) || got.ByteLen() != want.ByteLen() || got.FullText() != want.FullText() {
		t.Fatalf("live rows or metadata differ at %d bytes: %d lines, want %d", len(items[0].Text), got.LineCount(), want.LineCount())
	}
}
