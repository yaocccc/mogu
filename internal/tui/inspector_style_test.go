package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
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
		m, tb := inspectorFixture(t, 160, 40, false, item)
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
		clickInspectTarget(t, m, true)
		mustContain(t, m, "INTRO")
		m.closeInspector()
		clickInspectTarget(t, m, false)
		mustContain(t, m, "DetailFold", "[fixture]")
	}

	m, d, _, script := childSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: []view.Item{item}, Ended: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	m.inspector.child.toggleTools()
	x, y := cellOf(t, m, "fixture CARD")
	for ; x < m.width; x++ {
		if b, open, _ := m.paneTarget(x, y); open && b.ID == item.ID {
			clickDrain(t, m, x, y)
			mustContain(t, m, "DetailFold", "[fixture]")
			return
		}
	}
	t.Fatal("no inspector button on the nested card header")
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

	// Child tasks keep their own buttons, on the task header row.
	m2, _ := inspectorFixture(t, w, 40, false, childTool())
	m2.opts.Theme.MessageStyle = style
	m2.cur.dirty = true
	task := inspectTarget(t, m2, true)
	b, _, _ := m2.toolInspectBlock(task.x, task.y)
	require.Thatf(t, b.InspectorTask != "" && task.y-m2.lay.bodyTop+m2.cur.offset == b.Start, "%s/%d: task button %+v for block %+v", style, w, task, b)
	clickCell(m2, task.x, task.y)
	require.Thatf(t, m2.inspector.itemID != "", "%s/%d: task click did not open the inspector", style, w)
}

// The Child recording pane finds its borderless buttons the same way.
func TestChildPaneInspectorBorderless(t *testing.T) {
	m, d, _, script := childSession(t, 160, 40)
	m.opts.Theme.MessageStyle = config.MessageStyle3
	items := append(childItems(1), view.Item{ID: "w1", Role: "tool", ToolName: "write", MessageIndex: 3, HasResult: true, Text: "Wrote file",
		Arguments: raw(map[string]string{"path": "/tmp/child.go", "content": "package child\n"})},
		view.Item{ID: "e1", Role: "tool", ToolName: "edit", MessageIndex: 4, HasResult: true, Text: "Edited file",
			Arguments: raw(map[string]string{"path": "/tmp/edit.go"}), Details: raw(map[string]string{"diff": "-1 oldValue\n+1 newValue"})})
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Ended: true, Status: "completed"}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	screen(m)
	left, _ := m.inspectorBounds()
	move(m, left+4, 5)
	press(t, m, key('o', tea.ModCtrl))
	mustContain(t, m, "CHILD_REPLY_0", "/tmp/child.go", "package child", "/tmp/edit.go", "oldValue", "newValue")
	for _, row := range m.inspectorView() {
		pane := ansi.Strip(row)
		if strings.Contains(pane, "package child") || strings.Contains(pane, "oldValue") || strings.Contains(pane, "newValue") {
			require.Thatf(t, !strings.Contains(row, "48;2;"), "unexpected tool result background: %q", row)
		}
		// Write and edit keep the line-number separator inside the code grid.
		body := strings.TrimSpace(strings.TrimPrefix(pane, "│ "))
		require.Thatf(t, strings.HasPrefix(pane, "│ ") && strings.IndexAny(body, "▎│└") != 0, "unexpected guide in %q", pane)
	}
	for yy := m.inspectorBodyTop(); yy < m.height-1; yy++ {
		for xx := left; xx < m.width; xx++ {
			if _, rect, ok := m.paneInspectBlock(xx, yy); ok {
				move(m, rect.x, rect.y)
				clickCell(m, rect.x, rect.y)
				mustContain(t, m, "← 返回 · ", "/tmp/child.go")
				return
			}
		}
	}
	t.Fatalf("no button in the borderless recording\n%s", screen(m))
}
