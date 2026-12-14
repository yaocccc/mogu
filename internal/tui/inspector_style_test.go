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
// the right edge of the message area on the result's first row.
func TestToolInspectorBorderlessStyles(t *testing.T) {
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		for _, w := range []int{160, 70} {
			m, tb := inspectorFixture(t, w, 40, false, writeTool(), workerTool())
			m.opts.Theme.MessageStyle = style
			tb.dirty = true
			screen(m)
			rect := inspectTarget(t, m, false)
			_, right, _ := render.MessageColumns(tb.docWidth, m.opts.Theme)
			if got := rect.x - m.lay.mainX + rect.w; got != right-1 {
				t.Fatalf("%s/%d: button ends at %d, area ends at %d", style, w, got, right)
			}
			// Hover draws the label at that place; clicking opens the inspector.
			move(m, rect.x, rect.y)
			if !strings.Contains(rowsOf(m)[rect.y], m.toolInspectButton()) {
				t.Fatalf("%s/%d: button not drawn:\n%s", style, w, screen(m))
			}
			// Far from the button nothing is revealed.
			if _, _, ok := m.toolInspectBlock(m.lay.mainX, rect.y); ok {
				t.Fatalf("%s/%d: revealed at the left edge", style, w)
			}
			if _, _, ok := m.toolInspectBlock(rect.x, rect.y+2); ok {
				t.Fatalf("%s/%d: revealed two rows away", style, w)
			}
			clickCell(m, rect.x, rect.y)
			require.Thatf(t, m.inspector.itemID != "", "%s/%d: click did not open the inspector", style, w)
			// Worker tasks keep their own buttons, on the task header row.
			m2, _ := inspectorFixture(t, w, 40, false, workerTool())
			m2.opts.Theme.MessageStyle = style
			m2.cur.dirty = true
			task := inspectTarget(t, m2, true)
			b, _, _ := m2.toolInspectBlock(task.x, task.y)
			require.Thatf(t, b.InspectorTask != "" && task.y-m2.lay.bodyTop+m2.cur.offset == b.Start, "%s/%d: task button %+v for block %+v", style, w, task, b)
		}
	}
}

// style1 keeps the framed assistant message but draws results as a gutter;
// the button ends inside that compact frame, not at the pane edge.
func TestToolInspectorStyle1Gutter(t *testing.T) {
	for _, w := range []int{160, 70} {
		m, tb := inspectorFixture(t, w, 40, false, writeTool(), workerTool())
		m.opts.Theme.MessageStyle = config.MessageStyle1
		tb.dirty = true
		screen(m)
		rect := inspectTarget(t, m, false)
		row := tb.doc.Line(rect.y - m.lay.bodyTop + tb.offset)
		if end := rect.x - m.lay.mainX + rect.w; end != ansi.StringWidth(row)-3 {
			t.Fatalf("%d: button ends at %d, frame row %q", w, end, ansi.Strip(row))
		}
		move(m, rect.x, rect.y)
		if !strings.Contains(rowsOf(m)[rect.y], m.toolInspectButton()) {
			t.Fatalf("%d: button not drawn:\n%s", w, screen(m))
		}
		if _, _, ok := m.toolInspectBlock(rect.x, rect.y+2); ok {
			t.Fatalf("%d: revealed two rows away", w)
		}
		clickCell(m, rect.x, rect.y)
		require.Thatf(t, m.inspector.itemID != "", "%d: click did not open the inspector", w)
		m2, _ := inspectorFixture(t, w, 40, false, workerTool())
		m2.opts.Theme.MessageStyle = config.MessageStyle1
		m2.cur.dirty = true
		task := inspectTarget(t, m2, true)
		b, _, _ := m2.toolInspectBlock(task.x, task.y)
		require.Thatf(t, b.InspectorTask != "" && task.y-m2.lay.bodyTop+m2.cur.offset == b.Start, "%d: task button %+v for block %+v", w, task, b)
		clickCell(m2, task.x, task.y)
		require.Thatf(t, m2.inspector.itemID != "", "%d: task click did not open the inspector", w)
	}
}

// The Worker recording pane finds its borderless buttons the same way.
func TestWorkerPaneInspectorBorderless(t *testing.T) {
	m, d, _, script := workerSession(t, 160, 40)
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
