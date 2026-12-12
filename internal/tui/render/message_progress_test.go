package render

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestMessageFramesTouchWithoutAddedBlankRows(t *testing.T) {
	items := []view.Item{{ID: "u", Role: "user", Text: "你好", MessageIndex: 1}, {ID: "a", Role: "assistant", Text: "Hello", MessageIndex: 2}, {ID: "s", Role: "system", Text: "Context compacted — earlier messages retained\nSummary", MessageIndex: 3}, {ID: "u2", Role: "user", Text: "Next", MessageIndex: 4}}
	doc := Transcript(items, testTheme(), Options{Width: 80, MessageCount: 4})
	for _, line := range strings.Split(ansi.Strip(doc.FullText()), "\n") {
		require.That(t, strings.TrimSpace(line) != "", "inserted gap between message frames")
	}
	require.That(t, doc.MessageCount == 4, "lost total")
	for i, b := range doc.Blocks {
		require.Thatf(t, b.MessageIndex == i+1, "wrong ordinal: %+v", b)
	}
	// A user paragraph separation remains part of its source, unlike frame gaps.
	paragraph := Transcript([]view.Item{{ID: "p", Role: "assistant", Text: "first\n\nsecond"}}, testTheme(), Options{Width: 80})
	if !strings.Contains(ansi.Strip(paragraph.FullText()), "first") || !strings.Contains(ansi.Strip(paragraph.FullText()), "second") {
		t.Fatal("source paragraph lost")
	}
}
func TestCollapsedToolGroupCarriesLastMessageOrdinal(t *testing.T) {
	items := []view.Item{{ID: "t1", Role: "tool", ToolName: "read", Text: "a", MessageIndex: 2}, {ID: "t2", Role: "tool", ToolName: "read", Text: "b", MessageIndex: 3}, {ID: "a", Role: "assistant", Text: "after", MessageIndex: 4}}
	closed := Transcript(items, testTheme(), Options{Width: 80, MessageCount: 4})
	group := blockByID(t, closed, "tool-group:t1")
	require.That(t, group.MessageIndex == 3, "collapsed members not counted")
	opened := Transcript(items, testTheme(), Options{Width: 80, MessageCount: 4, ExpandTools: true})
	if blockByID(t, opened, "tool-group:t1").MessageIndex != 0 || blockByID(t, opened, "t1").MessageIndex != 2 || blockByID(t, opened, "t2").MessageIndex != 3 {
		t.Fatal("expanded group reported hidden future messages")
	}
}
