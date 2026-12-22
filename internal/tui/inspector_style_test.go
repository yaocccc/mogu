package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Borderless styles have no frame corners to find: the View button sits at
// the right edge of the message area on the result's first row. style1 keeps
// the framed assistant message but draws results as a gutter; the button ends
// inside that compact frame, not at the pane edge.
func TestToolInspectorStyles(t *testing.T) {
	for _, style := range []string{config.MessageStyle1, config.MessageStyle2, config.MessageStyle3} {
		for _, w := range []int{160, 70} {
			checkToolInspectorStyle(t, style, w)
		}
	}
}

func TestDisplayHeaderInspect(t *testing.T) {
	item := resolvedItem()
	item.Display.Plugin = item.ToolName
	item.Display.Timer = &view.DisplayTimer{StartedAt: 1000, FinishedAt: 15000}
	for _, style := range []string{"", config.MessageStyle1, config.MessageStyle2, config.MessageStyle3, config.MessageStylePane} {
		m, d, tb := toolViewSession(t, 160, 40)
		tb.snapshot.Items = []view.Item{item}
		m.opts.Theme.MessageStyle, tb.dirty = style, true
		x, y := cellOf(t, m, "fixture CARD")
		mustNotContain(t, m, "[fixture]")
		root, task := inspectTarget(t, m, false), inspectTarget(t, m, true)
		_, first := cellOf(t, m, "ROW")
		require.That(t, root.y == y && root.x > x && task.y == first && first > y, style, root, task)
		clickDrain(t, m, x, y)
		mustContain(t, m, "[fixture]")
		mustNotContain(t, m, "ROW")
		clickDrain(t, m, x, y)
		r := inspectTarget(t, m, true)
		clickDrain(t, m, r.x, r.y)
		onlyToolView(t, d, tb, item.ID, "target-0")
		mustContain(t, m, "Cards ported")
		m.closeInspector()
		clickInspectTarget(t, m, false)
		mustContain(t, m, "RAW_ARG", "ORIGINAL")
	}
}

func checkToolInspectorStyle(t *testing.T, style string, w int) {
	t.Helper()
	m, tb := inspectorFixture(t, w, 40, false, writeTool(), childTool())
	m.opts.Theme.MessageStyle = style
	tb.dirty = true
	rect := inspectTarget(t, m, false)
	end := rect.x - m.lay.mainX + rect.w
	if style == config.MessageStyle1 {
		row := tb.doc.Line(rect.y - m.lay.bodyTop + tb.offset)
		if end != ansi.StringWidth(row)-3 {
			t.Fatalf("%s/%d: button ends at %d, frame row %q", style, w, end, ansi.Strip(row))
		}
	} else {
		_, right, _ := render.MessageColumns(tb.docWidth, m.opts.Theme)
		require.Thatf(t, end == right-1, "%s/%d: button ends at %d, area ends at %d", style, w, end, right)
	}

	// Hover draws the label at that place; clicking opens the inspector.
	move(m, rect.x, rect.y)
	if !strings.Contains(rowsOf(m)[rect.y], m.toolInspectButton()) {
		t.Fatalf("%s/%d: button not drawn:\n%s", style, w, screen(m))
	}
	if _, _, ok := m.toolInspectBlock(m.lay.mainX, rect.y); ok {
		t.Fatalf("%s/%d: revealed at the left edge", style, w)
	}
	if _, _, ok := m.toolInspectBlock(rect.x, rect.y+2); ok {
		t.Fatalf("%s/%d: revealed two rows away", style, w)
	}
	clickCell(m, rect.x, rect.y)
	require.Thatf(t, m.inspector.itemID != "", "%s/%d: click did not open the inspector", style, w)

	// Task rows keep their own buttons, on the task header row.
	m2, d, _ := toolViewSession(t, w, 40)
	m2.opts.Theme.MessageStyle = style
	m2.cur.dirty = true
	task := inspectTarget(t, m2, true)
	b, _, _ := m2.toolInspectBlock(task.x, task.y)
	require.Thatf(t, b.InspectorTask != "" && task.y-m2.lay.bodyTop+m2.cur.offset == b.Start, "%s/%d: task button %+v for block %+v", style, w, task, b)
	clickDrain(t, m2, task.x, task.y)
	onlyToolView(t, d, m2.cur, "w", "target-0")
	require.Thatf(t, m2.inspector.itemID != "", "%s/%d: task click did not open the inspector", style, w)
}
