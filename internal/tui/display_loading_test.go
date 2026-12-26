package tui

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestDisplayLoadingViewports(t *testing.T) {
	t.Parallel()
	m, _, tb := toolViewSession(t, 160, 40)
	item := resolvedItem()
	row := &item.Display.Blocks[0].Rows[0]
	row.Marker = []view.PluginSpan{{Text: "[loading]"}}
	tb.snapshot.Items, tb.snapshot.Meta.Busy, tb.dirty = []view.Item{item}, true, true
	m.frame = 1
	mustContain(t, m, " ROW")
	cached := tb.doc.DocumentRows
	m.frame++
	mustContain(t, m, " ROW")
	require.That(t, cached == tb.doc.DocumentRows, "frame rebuilt the transcript")
}
