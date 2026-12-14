package render

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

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
		if got := strings.Join(lines, "\n"); got != want {
			t.Errorf("%s: got %q, want %q", style, got, want)
		}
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
			if direct.FullText() != d.FullText() || !reflect.DeepEqual(d.messageTargets, direct.messageTargets) {
				t.Fatal("cached code layout differs")
			}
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
					if !ok || !a.CopyOnly || span.Content || !strings.Contains(row, "48;2;") || !strings.Contains(d.Line(y+1), "48;2;") {
						t.Fatalf("%s/%d: invalid code button %q: %+v", style, width, plain, a)
					}
					copied = append(copied, a.Text)
				}
			}
			if !inline || !link || !reflect.DeepEqual(copied, []string{code, "other"}) {
				t.Fatalf("%s/%d: inline=%v link=%v copied=%q\n%s", style, width, inline, link, copied, ansi.Strip(d.FullText()))
			}
		}
	}
}
