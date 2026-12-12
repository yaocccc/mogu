package render

import (
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestToolGroupsIgnoreOnlyInvisibleRecords(t *testing.T) {
	for _, tc := range []struct {
		name         string
		separator    view.Item
		showThinking bool
		grouped      bool
	}{
		{"empty assistant", view.Item{Role: "assistant"}, false, true},
		{"empty assistant with thinking enabled", view.Item{Role: "assistant"}, true, true},
		{"whitespace", view.Item{Role: "assistant", Text: " \n\t"}, false, true},
		{"hidden thinking", view.Item{Role: "assistant", Thinking: "reasoning"}, false, true},
		{"hidden thinking record", view.Item{Role: "thinking", Text: "reasoning"}, false, true},
		{"visible thinking", view.Item{Role: "assistant", Thinking: "reasoning"}, true, false},
		{"visible text", view.Item{Role: "assistant", Text: "Next step"}, false, false},
		{"error", view.Item{Role: "assistant", Error: true}, false, false},
		{"user", view.Item{Role: "user", Text: "continue"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []view.Item{
				{ID: "t1", Role: "tool", ToolName: "read", MessageIndex: 1},
				tc.separator,
				{ID: "t2", Role: "tool", ToolName: "bash", MessageIndex: 3},
			}
			var cache TranscriptCache
			for _, expanded := range []bool{false, true} {
				opts := Options{Width: 80, ShowThinking: tc.showThinking, Expanded: map[string]bool{"tool-group:t1": expanded}}
				doc := Transcript(items, testTheme(), opts)
				cached := cache.Transcript(items, testTheme(), opts)
				require.That(t, equalDocuments(doc, cached), "cached and uncached layouts differ")
				groups := 0
				for _, b := range doc.Blocks {
					if b.Role == "toolGroup" {
						groups++
						if b.ID == "tool-group:t1" {
							require.Thatf(t, b.Expanded == expanded, "lost group state: %+v", b)
						} else if tc.grouped || b.ID != "tool-group:t2" || b.Expanded {
							t.Fatalf("unexpected group: %+v", b)
						}
					}
				}
				want := 2
				if tc.grouped {
					want = 1
				}
				require.Thatf(t, groups == want, "groups=%d, want grouped=%v", groups, tc.grouped)
			}
		})
	}
}

func equalDocuments(a, b Document) bool {
	if a.LineCount() != b.LineCount() {
		return false
	}
	for y := 0; y < a.LineCount(); y++ {
		as, ah := a.Span(y)
		bs, bh := b.Span(y)
		if a.Line(y) != b.Line(y) || as != bs || ah != bh {
			return false
		}
	}
	a.DocumentRows = b.DocumentRows
	return reflect.DeepEqual(a, b)
}
