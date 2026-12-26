package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestToolDetailsCannotPublishHistoryOrActions(t *testing.T) {
	t.Parallel()
	m, d, tb := toolViewSession(t, 80, 24)
	item := resolvedItem()
	item.Details = raw(map[string]any{
		"handoff": map[string]any{"status": "complete", "target": "first", "included": map[string]int{"records": 1}},
		"display": item.Display,
	})
	item.Display = nil
	tb.snapshot.Items, tb.dirty = []view.Item{item}, true
	items := m.historyDisplayItems(tb)
	require.That(t, len(items) == 1 && items[0].Role == "tool" && items[0].Text == item.Text && items[0].Display == nil, items)
	screen(m)
	press(t, m, key(tea.KeyF7))
	require.That(t, m.toolFocus.item == "" && !m.inspectorOpen(), "trusted raw tool details")
	noQueuedRequest(t, d)
}
