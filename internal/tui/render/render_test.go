package render

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func testTheme() config.Theme {
	return config.Theme{Accent: "#b7915f", Border: "#756550", Muted: "#948672", Text: "#e0d4bd", Background: "#25231f", Success: "#a4ad81", Warning: "#d7ae72", Error: "#c77965", Thinking: "#a79b87"}
}
func TestShortFrameRowsMatchHardwrap(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "a b ", "\n👩‍💻e\u0301\n中文", "\x1b[1m字\x1b[m", "\x1b]8;;https://example.org\x1b\\link\x1b]8;;\x1b\\"} {
		for w := 1; w <= len(s)+1; w++ {
			want := lines(ansi.Hardwrap(s, w, true))
			got := wrap(s, w)
			require.Thatf(t, slices.Equal(got, want), "wrap(%q, %d) = %q; want %q", s, w, got, want)
		}
	}
}

func checkWidth(t *testing.T, s string, width int) {
	t.Helper()
	checkRowsWidth(t, strings.Split(s, "\n"), width)
}

func checkRowsWidth(t *testing.T, rows []string, width int) {
	t.Helper()
	for i, row := range rows {
		n := ansi.StringWidth(row)
		require.Thatf(t, n <= width, "line %d is %d cells, maximum %d: %q", i, n, width, row)
	}
}
func TestTranscriptBubblesMarkdownAndWidths(t *testing.T) {
	t.Parallel()
	items := []view.Item{{ID: "u", Role: "user", Text: "Please render **Markdown** and 中文 👩‍💻."}, {ID: "a", Role: "assistant", Text: "# Heading\n\n- a **strong** answer\n- a [link](https://example.com)\n\n```go\nfunc main() { println(\"a very very very long unbroken code string 中文👩‍💻\") }\n```\n\n| Key | Value |\n|---|---|\n| 中文 | aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa |"}}
	for _, width := range []int{8, 16, 20, 40, 80, 132} {
		t.Run(string(rune(width)), func(t *testing.T) {
			doc := Transcript(items, zhTheme(), Options{Width: width})
			checkWidth(t, doc.FullText(), width)
			require.Thatf(t, len(doc.Blocks) == 2, "blocks=%+v", doc.Blocks)
			plain := ansi.Strip(doc.FullText())
			require.That(t, !strings.Contains(plain, "```go") && !strings.Contains(plain, "**strong**"), "raw Markdown leaked")
			require.Thatf(t, width < 40 || strings.Contains(plain, "你") && strings.Contains(plain, "助手") && strings.Contains(plain, "Heading"), "missing bubble/Markdown label: %s", plain)
		})
	}
}
func TestToolsFoldOffsetsAndBashPreview(t *testing.T) {
	t.Parallel()
	output := strings.Repeat("line 中文 long output\n", 1200) + "FINAL_RESULT_MARKER"
	items := []view.Item{{ID: "a", Role: "assistant", Text: "Before tool"}, {ID: "tool1", Role: "tool", ToolName: "bash", Arguments: json.RawMessage(`{"command":"ls -l"}`), Text: output}, {ID: "b", Role: "assistant", Text: "After tool"}}
	collapsed := Transcript(items, zhTheme(), Options{Width: 70})
	require.That(t, !strings.Contains(collapsed.FullText(), "FINAL_RESULT_MARKER"), "default output not folded")
	require.Thatf(t, len(collapsed.Blocks) == 3, "blocks %+v", collapsed.Blocks)
	b := collapsed.Blocks[1]
	require.Thatf(t, b.ID == "tool-group:tool1" && b.Foldable && b.End-b.Start == 1 && strings.Contains(ansi.Strip(collapsed.FullText()), "1 calls"), "tool not single row: %+v", b)
	rows := strings.Split(ansi.Strip(collapsed.FullText()), "\n")
	require.Thatf(t, strings.Contains(rows[b.Start], "bash"), "bad tool offset: %+v", b)
	require.That(t, strings.Count(ansi.Strip(collapsed.FullText()), "助手") == 1, "assistant turn was not grouped")
	expanded := Transcript(items, testTheme(), Options{Width: 70, Expanded: map[string]bool{"tool-group:tool1": true, "tool1": true}})
	require.That(t, !strings.Contains(ansi.Strip(expanded.FullText()), "FINAL_RESULT_MARKER") && strings.Contains(ansi.Strip(expanded.FullText()), "(truncated)"), "expanded bash must show only the output head")
	require.That(t, items[1].Text == output, "preview changed saved output")
	checkWidth(t, expanded.FullText(), 70)
	global := Transcript(items, testTheme(), Options{Width: 70, ExpandTools: true, Expanded: map[string]bool{"tool1": false}})
	require.That(t, !strings.Contains(global.FullText(), "FINAL_RESULT_MARKER"), "per-tool false must override global expand")
	for _, block := range expanded.Blocks {
		require.Thatf(t, block.Start >= 0 && block.End <= len(strings.Split(expanded.FullText(), "\n")) && block.End > block.Start, "invalid range %+v", block)
	}
}
func TestConcurrentMarkdownRendering(t *testing.T) {
	t.Parallel()
	for i := 0; i < 8; i++ {
		t.Run(string(rune('a'+i)), func(t *testing.T) {
			t.Parallel()
			doc := Transcript([]view.Item{{ID: "code", Role: "assistant", Text: "```go\nfunc main() { println(42) }\n```"}}, testTheme(), Options{Width: 40})
			checkWidth(t, doc.FullText(), 40)
			require.That(t, strings.Contains(ansi.Strip(doc.FullText()), "println(42)"), "code content missing")
		})
	}
}

func TestThinkingHiddenWithoutMutation(t *testing.T) {
	t.Parallel()
	items := []view.Item{{ID: "a", Role: "assistant", Text: "Visible answer", Thinking: "PRIVATE_REASONING_MARKER"}, {ID: "t", Role: "thinking", Text: "SECOND_THOUGHT_MARKER"}}
	hidden := Transcript(items, testTheme(), Options{Width: 80})
	require.That(t, !strings.Contains(hidden.FullText(), "REASONING") && !strings.Contains(hidden.FullText(), "SECOND_THOUGHT"), "thinking exposed")
	shown := Transcript(items, testTheme(), Options{Width: 80, ShowThinking: true})
	require.That(t, strings.Contains(shown.FullText(), "PRIVATE_REASONING_MARKER") && strings.Contains(shown.FullText(), "SECOND_THOUGHT_MARKER"), "thinking missing")
	require.That(t, items[0].Thinking == "PRIVATE_REASONING_MARKER", "input mutated")
}
func TestTerminalControlsCannotEscape(t *testing.T) {
	t.Parallel()
	hostile := "before\x1b[2J\x1b]52;c;QUJD\aafter\x1b]8;;https://evil.example\x1b\\link\x1b]8;;\x1b\\\r\b\x00\u009b31m\u202e"
	clean := Clean(hostile)
	for _, control := range []string{"\x1b", "\a", "\r", "\b", "\x00", "\u009b", "\u202e", "QUJD", "https://evil.example"} {
		require.Thatf(t, !strings.Contains(clean, control), "control %q survived: %q", control, clean)
	}
	doc := Transcript([]view.Item{{ID: "x", Role: "user", Text: hostile}, {ID: "t", Role: "tool", ToolName: hostile, Text: hostile}}, testTheme(), Options{Width: 60, ExpandTools: true})
	for _, control := range []string{"\x1b[2J", "\x1b]52", "\x1b]8", "\a", "\r", "\b"} {
		require.Thatf(t, !strings.Contains(doc.FullText(), control), "injection survived %q", control)
	}
}
func TestCompleteHistoryAndCompactionBoundary(t *testing.T) {
	t.Parallel()
	var items []view.Item
	for i := 0; i < 120; i++ {
		items = append(items, view.Item{ID: string(rune(i + 100)), Role: "user", Text: "Original entry"})
	}
	items = append(items, view.Item{ID: "compact", Role: "compaction", Text: "Context compacted; full history retained"}, view.Item{ID: "last", Role: "assistant", Text: "LATEST_MESSAGE"})
	d := Transcript(items, testTheme(), Options{Width: 60})
	require.Thatf(t, len(d.Blocks) == 122 && strings.Count(ansi.Strip(d.FullText()), "Original entry") == 120 && strings.Contains(ansi.Strip(d.FullText()), "LATEST_MESSAGE"), "history clipped: blocks=%d originals=%d", len(d.Blocks), strings.Count(ansi.Strip(d.FullText()), "Original entry"))
}

func TestLocalizedTitlesAndModelName(t *testing.T) {
	t.Parallel()
	items := []view.Item{{ID: "u", Role: "user", Text: "hi"}, {ID: "a", Role: "assistant", Text: "hello"}, {ID: "s", Role: "system", Text: "note"}}
	doc := Transcript(items, zhTheme(), Options{Width: 80, AssistantTitle: "Model 中文\x1b[2J"})
	plain := ansi.Strip(doc.FullText())
	mustHave(t, plain, "╭─  你 ", "╭─ 󰧑 Model 中文 ", "╭─  系统 ")
	require.That(t, !strings.Contains(doc.FullText(), "\x1b[2J"), "model title injected terminal commands")
}

// Glamour unescapes HTML entities while rendering, after Clean has run.
func TestMarkdownEntitiesCannotReintroduceControls(t *testing.T) {
	t.Parallel()
	const hostile = "&#x202e;rtl &#x2067;iso &#x9d;0;c1 &#27;[2J &#x1b;]52;c;QUJD&#7; &#27;[8mhide &#8;&#13;&#27;]8;;https://evil.example&#7;label&#27;]8;;&#7; &#155;31m &#27"
	generated := regexp.MustCompile("\x1b\\[[0-9;:]*m|\x1b\\]8;[^\x00-\x1f\x7f]*\a")
	check := func(name, out string) {
		t.Helper()
		for _, bad := range []string{"\x1b[2J", "\x1b[8m", "\x1b]52", "\x1b]8;;https://evil.example"} {
			require.Thatf(t, !strings.Contains(out, bad), "%s: %q survived: %q", name, bad, out)
		}
		rest := generated.ReplaceAllString(out, "")
		if i := strings.IndexFunc(rest, func(r rune) bool {
			return r != '\n' && (unicode.IsControl(r) || r == '\u202e' || (r >= '\u2066' && r <= '\u2069') || r == entityMark)
		}); i >= 0 {
			t.Errorf("%s: control at %d survived: %q", name, i, rest)
		}
	}
	for name, text := range map[string]string{
		"prose":       hostile,
		"inline code": "`" + hostile + "`",
		"code block":  "```\n" + hostile + "\n```",
		"heading":     "# " + hostile,
		"list":        "- " + hostile,
		"table":       "| a |\n|---|\n| " + hostile + " |",
		"html":        "<div>" + hostile + "</div>",
		"link":        "[" + hostile + "](https://example.org/&#27;x \"&#27;[2J\")",
	} {
		out := strings.Join(markdown(text, 400, testTheme(), false).rows, "\n")
		check(name, out)
		// The reference stays visible as written instead of vanishing.
		require.Thatf(t, name == "link" || strings.Contains(ansi.Strip(out), "&#27;[2J"), "%s: literal reference lost: %q", name, ansi.Strip(out))
		for _, role := range []string{"user", "assistant"} {
			d := Transcript([]view.Item{{ID: "x", Role: role, Text: text}}, testTheme(), Options{Width: 70})
			check(name+"/"+role, d.FullText())
			for _, hit := range d.messageTargets {
				require.Thatf(t, hit.target != "https://evil.example", "%s/%s: entity-encoded OSC link became a target", name, role)
			}
		}
	}

	normal := strings.Join(markdown("**bold** [link](https://example.com/a?x=1&y=2) `R&D` AT&T &amp; &lt;b&gt; &copy; &#x4e2d;&#9;tab", 400, testTheme(), false).rows, "\n")
	plain := ansi.Strip(normal)
	require.Thatf(t, strings.Contains(normal, ";1mbold\x1b[m") && strings.Contains(normal, ";https://example.com/a?x=1&y=2\a") && strings.Count(normal, "\x1b]8;;\a") == 2, "renderer styles or links changed: %q", normal)
	require.Thatf(t, strings.Contains(plain, "R&D") && strings.Contains(plain, "AT&T & <b> © 中 tab"), "ordinary entities changed: %q", plain)
	if cleanRendered(normal) != normal {
		t.Error("clean renderer output was rewritten")
	}

	// The output filter alone rejects everything but SGR and OSC 8.
	raw := "a\x1b[2Jb\x1b[1;38:5:1mc\x1b]52;c;x\ad\u202e\u009b\te\x1b]8;id=1;https://x/" + string(entityMark) + "#27;\af\x1b]8;;\x1b\\\x1b]8;;bad\u009c\a\x1b]8;;open\x1b[?25l\xff\x1b"
	want := "a[2Jb\x1b[1;38:5:1mc]52;c;xd e\x1b]8;id=1;https://x/&#27;\af\x1b]8;;\x1b\\]8;;bad]8;;open[?25l\ufffd"
	got := cleanRendered(raw)
	require.Thatf(t, got == want, "cleanRendered = %q, want %q", got, want)
}
