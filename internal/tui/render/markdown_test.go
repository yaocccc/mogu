package render

import (
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func TestMarkdownCodeLayout(t *testing.T) {
	const source = "# Hello Markdown 👋\n\n## 示例\n\n行内 `fmt.Println`。\n\n```go extra\nfunc main() {\n\tfmt.Println(\"Hello, Markdown!  你好\")\n\n}\n```\n~~~unknown\n\t尾部"
	for _, width := range []int{30, 70} {
		body := markdown(source, width, testTheme(), false)
		plain := ansi.Strip(strings.Join(body.rows, "\n"))
		t.Logf("width %d:\n%s", width, plain)
		checkWidth(t, plain, width)
		// Strip only the visual inset before comparing the source indentation.
		require.That(t, strings.Contains(plain, "\n··· go\n func main()"), plain)
		plain = strings.ReplaceAll(plain, "\n ", "\n")
		require.Thatf(t, len(body.labels) == 2 && !strings.ContainsAny(plain, "#\u00a0") && strings.Contains(plain, "行内 fmt.Println。") && strings.Contains(plain, "\n\n}\n") && strings.HasSuffix(plain, "    尾部"), "unexpected layout: %q", plain)
		require.Thatf(t, strings.Contains(strings.ReplaceAll(plain, "\n", ""), "    fmt.Println(\"Hello, Markdown!  你好\")"), "lost whitespace: %q", plain)
	}
}

func TestMarkdownCodeInsetKeepsTargetsAndSelection(t *testing.T) {
	const path = "internal/tui/render/message_targets.go"
	const source = "```text\n" + path + "\n  keep\n```\n\n    indented"
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		for _, role := range []string{"assistant", "user", MarkdownRole, "compaction"} {
			items := []view.Item{{ID: "a", Role: role, Text: source}}
			var cache TranscriptCache
			for _, width := range []int{24, 80} {
				opts := Options{Width: width, Expanded: map[string]bool{"a": true}}
				doc := cache.Transcript(items, styledTheme(style), opts)
				require.That(t, equalDocuments(doc, Transcript(items, styledTheme(style), opts)), "cached inset differs")
				checkWidth(t, doc.FullText(), width)
				var selected, linked string
				var headers, left int
				for y := range doc.LineCount() {
					row := ansi.Strip(doc.Line(y))
					span, _ := doc.Span(y)
					if i := strings.Index(row, "···"); i >= 0 {
						left = ansi.StringWidth(row[:i])
						headers++
					} else if headers > 0 && span.Content && span.End > span.Start {
						require.Thatf(t, span.Start == left+1 && ansi.Cut(row, left, left+1) == " ", "%s/%s: inset at %d, span %+v in %q", style, role, left, span, row)
						selected += ansi.Cut(row, span.Start, span.End)
					}
				}
				require.Thatf(t, headers == 2 && selected == path+"  keepindented", "%s/%s: %q\n%s", style, role, selected, ansi.Strip(doc.FullText()))
				for _, hit := range doc.messageTargets {
					if hit.target == path && !hit.copyOnly {
						linked += ansi.Cut(ansi.Strip(doc.Line(hit.row)), hit.start, hit.end)
					}
				}
				if role != "compaction" {
					require.Thatf(t, linked == path, "%s/%s: path hit covers %q", style, role, linked)
				}
			}
		}
	}
}

func TestMarkdownLabelsNotSelectable(t *testing.T) {
	const source = "[id]: https://example.org\n\n```go\n\treturn\n```\n\n[after][id]"
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		for _, role := range []string{"user", "assistant"} {
			items := []view.Item{{ID: "a", Role: role, Text: source}}
			theme, opts := styledTheme(style), Options{Width: 60}
			d := Transcript(items, theme, opts)
			var cache TranscriptCache
			cached := cache.Transcript(items, theme, opts)
			require.That(t, d.FullText() == cached.FullText() && reflect.DeepEqual(allSpans(d), allSpans(cached)), "cache mismatch")
			rows := strings.Split(ansi.Strip(d.FullText()), "\n")
			var labels, code, links int
			for y, row := range rows {
				span, _ := d.Span(y)
				if strings.Contains(row, "··· go") && !span.Content {
					labels++
				}
				if span.Content && ansi.Cut(row, span.Start, span.End) == "    return" {
					code++
				}
			}
			for _, target := range d.messageTargets {
				if target.target == "https://example.org" && ansi.Cut(rows[target.row], target.start, target.end) == "after" {
					links++
				}
			}
			require.Thatf(t, labels == 1 && code == 1 && links == 1, "%s/%s labels=%d code=%d links=%d: %q", style, role, labels, code, links, rows)
		}
	}
}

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
			t.Parallel()
			rng := rand.New(rand.NewPCG(17, 43))
			stepMax := 60
			if os.Getenv("MOGU_STRESS") == "1" {
				stepMax = 27
			}
			var cuts []int
			for i := 0; i < len(tc.body); i += 1 + rng.IntN(stepMax) {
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
				require.That(t, end != 0 || len(live.prose.rows) != 0, "fixture did not cache a prefix")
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
	require.That(t, len(first.compacted) != 0, "missing compact prefix")
	held, before := doc.DocumentRows, doc.FullText()
	check(prefix + "in progress")
	require.That(t, len(live.prose.rows) != 0 && &first.rows[0] == &live.prose.rows[0], "re-rendered unchanged prose")
	check(prefix + prefix)
	require.That(t, live.prose.start > first.start, "checkpoint did not advance")
	check(prefix + prefix + ": definition\n")
	check(strings.Replace(prefix, "wrapped", "changed", 1))
	check("[link][ref]\n\n" + prefix)
	check("[link][ref]\n\n" + prefix + "[ref]: https://example.org")
	require.That(t, len(live.prose.rows) == 0, "cached a possible reference link")
	opts.Width = 23
	check(prefix)
	theme.MessageStyle, theme.Accent = config.MessageStyle2, "#123456"
	check(prefix)
	check(prefix + "see src/a.go\n")
	require.That(t, held.FullText() == before, "changed published rows")
}

func checkLiveMarkdown(t *testing.T, got Document, items []view.Item, theme config.Theme, opts Options) {
	t.Helper()
	want := Transcript(items, theme, opts)
	require.Thatf(t, equalDocuments(got, want) && got.ByteLen() == want.ByteLen() && got.FullText() == want.FullText(), "live rows or metadata differ at %d bytes: %d lines, want %d", len(items[0].Text), got.LineCount(), want.LineCount())
}

func TestUserMarkdownSpacing(t *testing.T) {
	const input = "## 需求\n\n\n**第一行**\n第二行\n\n1. 一\n\n   详情\n\n2. 二\n\n\n3. 三\n\n\n```\n示例\n```\n\n[链接](https://example.org)"
	const want = "需求\n\n\n第一行\n第二行\n\n1. 一\n\n详情\n\n2. 二\n\n\n3. 三\n\n\n···\n示例\n\n链接 https://example.org"
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		items := []view.Item{{ID: "u", Role: "user", Text: input}}
		var cache TranscriptCache
		doc := cache.Transcript(items, styledTheme(style), Options{Width: 64})
		var lines []string
		for y := range doc.LineCount() {
			span, _ := doc.Span(y)
			row := ansi.Strip(doc.Line(y))
			if span.Content {
				lines = append(lines, ansi.Cut(row, span.Start, span.End))
			} else if strings.Contains(row, "···") {
				lines = append(lines, "···")
			}
		}
		got := strings.Join(lines, "\n")
		require.Thatf(t, got == want, "%s: got %q, want %q", style, got, want)
	}
}

func TestAssistantCodeSurfacesAndButtons(t *testing.T) {
	const code = "\treturn \"很长的一行 example\"  \n\n\t// end"
	items := []view.Item{
		{ID: "u", Role: "user", Text: "question"},
		{ID: "a", Role: "assistant", Text: "try `fmt`\n\n```go\n" + code + "\n```\n\n[docs](https://example.org)\n\n    other"},
	}
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		theme := zhTheme()
		theme.MessageStyle = style
		var cache TranscriptCache
		for _, width := range []int{18, 80} {
			opts := Options{Width: width}
			d := cache.Transcript(items, theme, opts)
			checkWidth(t, d.FullText(), width)
			direct := Transcript(items, theme, opts)
			require.That(t, direct.FullText() == d.FullText() && reflect.DeepEqual(d.messageTargets, direct.messageTargets), "cached code layout differs")
			var copied []string
			var inline, link bool
			for y := range d.LineCount() {
				row := d.Line(y)
				plain := ansi.Strip(row)
				if strings.Contains(plain, "try fmt") {
					inline = strings.Contains(row, "48;2;")
				}
				if at := strings.Index(plain, "docs"); at >= 0 {
					a, ok := d.MessageTargetAt(y, ansi.StringWidth(plain[:at]))
					link = ok && !a.CopyOnly && a.Text == "https://example.org"
				}
				if at := strings.Index(plain, "复制"); at >= 0 {
					x := ansi.StringWidth(plain[:at])
					a, ok := d.MessageTargetAt(y, x+2)
					span, _ := d.Span(y)
					require.Thatf(t, ok && a.CopyOnly && !span.Content && strings.Contains(row, "48;2;") && strings.Contains(d.Line(y+1), "48;2;"), "%s/%d: invalid code button %q: %+v", style, width, plain, a)
					copied = append(copied, a.Text)
				}
			}
			require.Thatf(t, inline && link && reflect.DeepEqual(copied, []string{code, "other"}), "%s/%d: inline=%v link=%v copied=%q\n%s", style, width, inline, link, copied, ansi.Strip(d.FullText()))
		}
	}
}

func TestCodeFoldTargetsAndCache(t *testing.T) {
	preview := strings.Repeat("row\n", 17) + "eighteen"
	code := preview + "\nnineteen\na.go"
	block := "```go\n" + code + "\n```\n\n"
	text := block + "```\n" + preview + "\n```\n\n" + block + "[after](https://example.org)"
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		for _, role := range []string{"assistant", "user", MarkdownRole, "compaction"} {
			theme := styledTheme(style)
			theme.Dim = "#123456"
			items := []view.Item{{ID: "a", Role: role, Text: Variant(role == "compaction", "Branch summary\nintro\n\n", "") + text}}
			opts := Options{Expanded: map[string]bool{"a": true}}
			var cache TranscriptCache
			check := func(width int, open bool) string {
				t.Helper()
				opts.Width = width
				d := cache.Transcript(items, theme, opts)
				checkWidth(t, d.FullText(), width)
				require.That(t, equalDocuments(d, Transcript(items, theme, opts)), "cached code layout differs")
				plain := ansi.Strip(d.FullText())
				var ids []string
				var copies, undo int
				var link bool
				for _, hit := range d.messageTargets {
					button := ansi.Cut(ansi.Strip(d.Line(hit.row)), hit.start, hit.end)
					a, ok := d.MessageTargetAt(hit.row, hit.start)
					require.That(t, ok, "unreachable button or link")
					switch {
					case a.FoldID != "":
						expanded := opts.Expanded[a.FoldID]
						if strings.Contains(ansi.Strip(d.Line(hit.row)), "Copy") {
							require.That(t, expanded && (button == "Collapse" || button == "-"), "unexpected header toggle")
							undo++
							require.That(t, strings.Contains(d.Line(hit.row), paint(button, theme.Muted)), "header collapse not muted")
							continue
						}
						want := Variant(expanded, "Collapse", "Show 2 more lines")
						short := Variant(expanded, "-", "+2")
						label := strings.TrimSpace(button)
						require.Thatf(t, label == want || width == 20 && label == short, "misaligned %s: %q", want, button)
						require.Thatf(t, strings.HasPrefix(button, " "+label), "missing footer padding: %q", button)
						require.That(t, strings.Contains(d.Line(hit.row), paint(label, theme.Muted)), "footer not muted")
						prev := Variant(expanded, "a.go", "eighteen")
						require.Thatf(t, strings.Contains(ansi.Strip(d.Line(hit.row-1)), prev), "footer not below %s:\n%s", prev, plain)
						span, _ := d.Span(hit.row)
						require.That(t, !span.Content, "folding control is selectable")
						ids = append(ids, a.FoldID)
					case a.CopyOnly && a.Text == code && button == "Copy":
						copies++
					case a.Text == "https://example.org" && button == "after":
						link = true
					}
				}
				require.That(t, undo == Variant(open, 1, 0), "missing or unnecessary header undo")
				require.Thatf(t, copies == 2 && len(ids) == 2 && ids[0] != ids[1] && (link || role == "compaction"), "%s/%s: targets %v, copies=%d, link=%v\n%s", style, role, ids, copies, link, plain)
				require.Thatf(t, strings.Count(plain, "eighteen") == 3 && strings.Count(plain, "nineteen") == Variant(open, 1, 0), "incorrect preview:\n%s", plain)
				return ids[1]
			}
			id := check(80, false)
			opts.Expanded[id] = true
			check(80, true)
			check(20, true)
			delete(opts.Expanded, id)
			check(20, false)
		}
	}
}

func TestCodeFooterAlignedWithCode(t *testing.T) {
	items := []view.Item{{ID: "a", Role: "assistant", Text: "```python\n" + strings.Repeat("    data = json.load(config_file)\n", 40) + "```"}}
	for _, lang := range []string{"en", "zh"} {
		theme := testTheme()
		if lang == "zh" {
			theme.Language = i18n.Chinese
		}
		opts := Options{Width: 60, Expanded: map[string]bool{}}
		for _, open := range []bool{false, true} {
			doc := Transcript(items, theme, opts)
			footer := doc.messageTargets[len(doc.messageTargets)-1]
			require.That(t, footer.foldID != "" && footer.foldOffset == Variant(open, 41, 19), "footer moved off the code surface")
			row := ansi.Strip(doc.Line(footer.row))
			label := ansi.Cut(row, footer.start, footer.end)
			want := Variant(open, "Collapse", "Show 22 more lines")
			if lang == "zh" {
				want = Variant(open, "收起", "展开剩余 22行")
			}
			pad := footer.end - footer.start - ansi.StringWidth(want) - 1
			require.Thatf(t, pad > 0 && label == " "+want+strings.Repeat(" ", pad), "incorrect footer padding: %q", label)
			header := ansi.Strip(doc.Line(footer.row - footer.foldOffset))
			t.Logf("%s expanded=%t\n%s\n%s", lang, open, header, row)
			opts.Expanded[footer.foldID] = true
		}
	}
}

func TestCodeFoldWrappedRowCount(t *testing.T) {
	theme := testTheme()
	theme.Language = i18n.Chinese
	items := []view.Item{{ID: "one", Role: MarkdownRole, Text: "```\n" + strings.Repeat("row\n", 18)}}
	var cache TranscriptCache
	check := func(width int, want string) {
		t.Helper()
		doc := cache.Transcript(items, theme, Options{Width: width})
		plain := ansi.Strip(doc.FullText())
		checkWidth(t, plain, width)
		require.Thatf(t, strings.Contains(plain, want), "missing %q in %s", want, plain)
	}
	doc := cache.Transcript(items, theme, Options{Width: 80})
	require.That(t, strings.Count(ansi.Strip(doc.FullText()), "row") == 18, "expected all 18 rows")
	for _, target := range doc.messageTargets {
		require.That(t, target.foldID == "", "unexpected toggle at 18 rows")
	}
	items[0].Text += strings.Repeat("x", 60)
	check(80, "展开剩余 1行")
	check(45, "展开剩余 2行")
	items[0].Text += "\nmore"
	check(45, "展开剩余 3行")
}

func TestStreamingCodeFoldsByMessage(t *testing.T) {
	text := "```go\n" + strings.Repeat("row\n", 18) + "tail"
	items := []view.Item{{ID: "one", Role: "assistant", Text: text}, {ID: "two", Role: "assistant", Text: text}}
	var cache TranscriptCache
	opts := Options{Width: 60, Expanded: map[string]bool{}}
	doc := cache.Transcript(items, testTheme(), opts)
	var ids []string
	for _, target := range doc.messageTargets {
		if target.foldID != "" {
			ids = append(ids, target.foldID)
		}
	}
	require.That(t, len(ids) == 2 && ids[0] != ids[1], "messages share a fold")
	require.That(t, strings.Count(ansi.Strip(doc.FullText()), "Show 1 more line") == 2, "wrong singular count")
	opts.Expanded[ids[1]] = true
	doc = cache.Transcript(items, testTheme(), opts)
	require.That(t, strings.Count(ansi.Strip(doc.FullText()), "tail") == 1, "expanded both messages")
	items[1].Text += "\nnew"
	doc = cache.Transcript(items, testTheme(), opts)
	plain := ansi.Strip(doc.FullText())
	require.Thatf(t, strings.Count(plain, "tail") == 1 && strings.Contains(plain, "new"), "lost expansion:\n%s", plain)
}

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
