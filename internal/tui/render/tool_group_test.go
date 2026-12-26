package render

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestToolGroupsIgnoreOnlyInvisibleRecords(t *testing.T) {
	t.Parallel()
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

func TestReadAndGenericToolBoundedPreviews(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"read", "grep", "find", "ls", "mcp.example", "custom"} {
		t.Run(name, func(t *testing.T) {
			output := strings.Repeat("retained line\n", 20) + "HIDDEN_TAIL"
			item := visualItem(name, map[string]any{"path": "example.go", "offset": 7}, map[string]any{"debug": "HIDDEN_METADATA"}, output)
			for _, width := range []int{1, 2, 8, 20, 80} {
				rows := toolDetailRows(item, testTheme(), width)
				checkWidth(t, strings.Join(rows, "\n"), width)
				plain := ansi.Strip(strings.Join(rows, "\n"))
				require.That(t, !strings.Contains(plain, "HIDDEN_TAIL") && !strings.Contains(plain, "HIDDEN_METADATA"), "unbounded output or metadata shown")
				require.Thatf(t, len(rows) <= 11, "preview too tall: %d", len(rows))
				require.That(t, width != 80 || strings.Contains(plain, "… (truncated)"), "missing truncation marker")
				require.That(t, width != 80 || name != "read" || strings.Contains(plain, "7 │ retained line"), "lost saved line offset")
			}
			require.That(t, item.Text == output, "preview changed saved output")
		})
	}
}

func TestShortReadAndGenericCardsShrink(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"read", "ls", "mcp.example"} {
		item := visualItem(name, map[string]any{"path": "a.go"}, nil, "hello")
		rows := toolBody(item, testTheme(), Options{ExpandTools: true}, 120)
		require.Thatf(t, ansi.StringWidth(rows[1]) < 40, "%s frame stretched: %s", name, ansi.Strip(rows[1]))
		plain := ansi.Strip(strings.Join(rows, "\n"))
		for _, hidden := range []string{"Parameters", "Result", "Metadata", "Read preview"} {
			require.Thatf(t, !strings.Contains(plain, hidden), "unwanted heading %s", hidden)
		}
	}
}

func TestToolGroupHasNoAutomaticPreviews(t *testing.T) {
	t.Parallel()
	items := []view.Item{
		{ID: "a", Role: "tool", ToolName: "first", HasResult: true, Text: "short summary\nhidden output"},
		{ID: "b", Role: "tool", ToolName: "second", HasResult: true, Text: "short summary\nhidden output"},
		{ID: "c", Role: "tool", ToolName: "third", HasResult: true, Text: "short summary\nhidden output"},
		{ID: "d", Role: "tool", ToolName: "fourth", Running: true},
	}
	opts := Options{Width: 100}
	doc := Transcript(items, testTheme(), opts)
	group := blockByID(t, doc, "tool-group:a")
	require.Thatf(t, !group.Expanded && group.End-group.Start == 1, "expected a collapsed single-line header: %+v", group)
	plain := ansi.Strip(doc.FullText())
	mustHave(t, plain, "› 4 calls")
	require.That(t, !strings.Contains(plain, "✓ first") && !strings.Contains(plain, "✓ second") && !strings.Contains(plain, "✓ third") && !strings.Contains(plain, "○ fourth") && !strings.Contains(plain, "……") && !strings.Contains(plain, "hidden output"), "preview exposed extra tools or results")
	items[3].Running = false
	items[3].HasResult = true
	settled := Transcript(items, testTheme(), opts)
	if b := blockByID(t, settled, "tool-group:a"); b.Expanded || b.End-b.Start != 1 {
		t.Fatal("tool completion changed the collapsed header")
	}
	for _, global := range []bool{false, true} {
		collapsed := Transcript(items, testTheme(), Options{Width: 100, ExpandTools: global, Expanded: map[string]bool{"tool-group:a": false}})
		b := blockByID(t, collapsed, "tool-group:a")
		require.Thatf(t, !b.Expanded && b.End-b.Start == 1 && !strings.Contains(ansi.Strip(collapsed.FullText()), "✓ second"), "explicit collapse must hide every preview: %+v\n%s", b, collapsed.FullText())
	}
	opened := Transcript(items, testTheme(), Options{Width: 100, Expanded: map[string]bool{"tool-group:a": true}})
	require.That(t, blockByID(t, opened, "tool-group:a").Expanded && strings.Contains(ansi.Strip(opened.FullText()), "✓ first"), "explicit expansion must show all calls")
	items = append(items, view.Item{ID: "answer", Role: "assistant", Text: "Done."})
	done := Transcript(items, testTheme(), opts)
	group = blockByID(t, done, "tool-group:a")
	require.Thatf(t, !group.Expanded && group.End-group.Start == 1, "completed group did not collapse: %+v", group)
}
