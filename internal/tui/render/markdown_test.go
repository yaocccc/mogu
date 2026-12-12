package render

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestMarkdownCodeLayout(t *testing.T) {
	const source = "# Hello Markdown 👋\n\n## 示例\n\n行内 `fmt.Println`。\n\n```go extra\nfunc main() {\n\tfmt.Println(\"Hello, Markdown!  你好\")\n\n}\n```\n~~~unknown\n\t尾部"
	for _, width := range []int{30, 70} {
		body := markdown(source, width, testTheme(), false)
		plain := ansi.Strip(strings.Join(body.rows, "\n"))
		t.Logf("width %d:\n%s", width, plain)
		checkWidth(t, plain, width)
		if len(body.labels) != 2 || strings.ContainsAny(plain, "#\u00a0") || !strings.Contains(plain, "行内 fmt.Println。") || !strings.Contains(plain, "\n\n}\n") || !strings.HasSuffix(plain, "    尾部") {
			t.Fatalf("unexpected layout: %q", plain)
		}
		if !strings.Contains(strings.ReplaceAll(plain, "\n", ""), "    fmt.Println(\"Hello, Markdown!  你好\")") {
			t.Fatalf("lost whitespace: %q", plain)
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
			if d.FullText() != cached.FullText() || !reflect.DeepEqual(allSpans(d), allSpans(cached)) {
				t.Fatal("cache mismatch")
			}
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
			if labels != 1 || code != 1 || links != 1 {
				t.Fatalf("%s/%s labels=%d code=%d links=%d: %q", style, role, labels, code, links, rows)
			}
		}
	}
}
