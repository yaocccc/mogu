package render

import (
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

// DisplayRowMatches includes folded details and tables, not opaque keys or actions.
// The query is already lowercased. Match the text presented to the user.
func DisplayRowMatches(item view.DisplayRow, query string) bool {
	contains := func(s string) bool { return strings.Contains(strings.ToLower(oneLine(s)), query) }
	if contains(spanText(item.Spans)) || contains(spanText(item.Hint)) || contains(spanText(item.Meta)) {
		return true
	}
	return displayMatches(item.Blocks, query)
}

func displayMatches(blocks []view.DisplayBlock, query string) bool {
	contains := func(s string) bool { return strings.Contains(strings.ToLower(oneLine(s)), query) }
	for _, b := range blocks {
		text := b.Text
		if len(b.Spans) > 0 {
			text = spanText(b.Spans)
		}
		if contains(b.Label) || contains(text) || displayMatches(b.Blocks, query) {
			return true
		}
		for _, row := range b.Table {
			if slices.ContainsFunc(row, contains) {
				return true
			}
		}
		for _, row := range b.Rows {
			if DisplayRowMatches(row, query) {
				return true
			}
		}
		for _, tab := range b.Tabs {
			if contains(tab.Title) || displayMatches(tab.Blocks, query) {
				return true
			}
		}
	}
	return false
}
