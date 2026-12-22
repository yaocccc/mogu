package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func resolvedItem() view.Item {
	row := view.DisplayRow{Key: "0", Action: &view.DisplayAction{ID: "target-0", Label: "Open"}, Spans: []view.PluginSpan{{Text: "ROW"}}}
	list := view.DisplayBlock{Kind: "list", Rows: []view.DisplayRow{row}}
	return view.Item{ID: "t", ToolName: "fixture", Role: "tool", ToolID: "call-test", HasResult: true, Text: "ORIGINAL", Arguments: []byte(`{"k":"RAW_ARG"}`), Details: []byte(`{"status":"RAW_DETAILS"}`), Display: &view.ToolDisplay{
		Plugin: "example", Title: []view.PluginSpan{{Text: "CARD"}}, Expanded: true,
		Blocks: []view.DisplayBlock{list, {Kind: "section", Label: "CardFold", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "CardNested"}}}},
	}}
}

func tapDisplayRole(t *testing.T, m *Model, role string) {
	t.Helper()
	screen(m)
	x, _ := m.inspectorContentBounds()
	for y := 1; y < m.height; y++ {
		if b, ok := m.displayTarget(x, y); ok && b.Role == role {
			require.That(t, m.inspectorPointer(x, y), "missing hand cursor")
			clickDrain(t, m, x, y)
			return
		}
	}
	t.Fatalf("no pane target %q in %s", role, screen(m))
}

func TestToolDisplayInspectorAndRaw(t *testing.T) {
	m, d, tb, _ := childSession(t, 160, 40)
	item := resolvedItem()
	item.Display.Detail = []view.DisplayBlock{{Kind: "text", Text: "LEGACY_DETAIL"}}
	tb.snapshot.Items, tb.dirty = []view.Item{item}, true
	mustContain(t, m, "CARD", "ROW", "CardFold")
	x, y := cellOf(t, m, "CardFold")
	clickDrain(t, m, x, y)
	mustContain(t, m, "CardNested")
	rect := inspectTarget(t, m, false)
	clickDrain(t, m, rect.x, rect.y)
	mustContain(t, m, "RAW_ARG", "ORIGINAL", "RAW_DETAILS")
	mustNotContain(t, m, "LEGACY_DETAIL", "显示视图")
	noQueuedRequest(t, d)
}

func taskDetailFixture() view.Item {
	item := resolvedItem()

	item.Display.Blocks[0].Rows[0].Blocks = []view.DisplayBlock{
		{Kind: "line", Text: "implement"},
		{Kind: "line", Text: "Turns: 3"},
		{Kind: "list", Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "TASK_DONE"}}}}},
	}
	return item
}

func TestToolDisplayNestedTaskSublines(t *testing.T) {
	item := resolvedItem()
	row := &item.Display.Blocks[0].Rows[0]
	row.Blocks = []view.DisplayBlock{
		{Kind: "section", Label: "Toggle", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "Revealed"}}},
		{Kind: "list", Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "Inner"}}, Key: "7", Action: &view.DisplayAction{ID: "target-7", Label: "Inspect"},
			Blocks: []view.DisplayBlock{{Kind: "line", Text: "InnerBody"}}}}},
		{Kind: "line", Text: "OuterTail"},
	}
	m, d, tb, _ := childSession(t, 160, 40)
	tb.snapshot.Items, tb.dirty = []view.Item{item}, true
	x, y := cellOf(t, m, "Toggle")
	clickDrain(t, m, x, y)
	mustContain(t, m, "Revealed")
	require.That(t, !m.inspectorOpen(), "fold opened a task")
	for _, tc := range []struct {
		label string
		task  int
	}{{"InnerBody", 7}, {"OuterTail", 0}, {"Revealed", 0}} {

		x, y = cellOf(t, m, tc.label)
		clickDrain(t, m, x, y)
		onlyToolView(t, d, tb, item.ID, "target-"+itoa(tc.task))
		m.closeInspector()
	}
	noQueuedRequest(t, d)
}

func TestToolDisplayChildAndDetailBack(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	item := resolvedItem()
	tb.snapshot.Items, tb.dirty = []view.Item{item}, true
	open := &view.DisplayOpen{Kind: "subsession", Task: 7, Intro: []view.DisplayBlock{{Kind: "section", Label: "Intro", Collapsed: true, Blocks: []view.DisplayBlock{
		{Kind: "text", Text: "INTRO_BODY"},
		{Kind: "list", Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "elapsed"}}, Timer: &view.DisplayTimer{StartedAt: time.Now().Add(-time.Second).UnixMilli()}}}},
	}}}}
	d.on(proto.MethodSessionToolView, func(proto.Frame) (any, *proto.Error) { return toolReply("Full title", "TASK_GOAL", open), nil })
	nested := resolvedItem()
	script.then(reply(proto.WorkerTranscript{Revision: 1, Busy: true, Items: []view.Item{nested}}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	onlyToolView(t, d, tb, item.ID, "target-0")
	mustContain(t, m, "TASK_GOAL")
	x, y = cellOf(t, m, "完整记录")
	clickDrain(t, m, x, y)
	onlyRecording(t, d, tb, item.ToolID, 7, 0)
	mustContain(t, m, "Intro")
	mustNotContain(t, m, "INTRO_BODY", "elapsed")
	tapDisplayRole(t, m, "displaySection")
	mustContain(t, m, "INTRO_BODY", "elapsed")
	require.That(t, m.inspector.liveTimer())
	m.inspector.child.toggleTools()
	screen(m)
	rect := paneToolButton(t, m)
	clickCell(m, rect.x, rect.y)
	mustContain(t, m, "RAW_ARG", "RAW_DETAILS")
	press(t, m, key(tea.KeyF8))
	noQueuedRequest(t, d)
	script.then(reply(proto.WorkerTranscript{Revision: 2, Ended: true, Items: []view.Item{nested, {ID: "last", Role: "assistant", Text: "PARENT_UPDATE"}}}))
	pollPage(t, m)
	onlyRecording(t, d, tb, item.ToolID, 7, 1)
	mustContain(t, m, "RAW_ARG", "RAW_DETAILS")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "INTRO_BODY", "PARENT_UPDATE", "elapsed")
	tapDisplayRole(t, m, "displaySection")
	mustNotContain(t, m, "INTRO_BODY", "elapsed")
	require.That(t, m.ensureChildPoll() == nil)
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "TASK_GOAL")
	press(t, m, key(tea.KeyEscape))
	mustNotContain(t, m, "TASK_GOAL")
	noQueuedRequest(t, d)
}

func TestToolDisplayFallbackIntroActions(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	item := resolvedItem()
	open := &view.DisplayOpen{Kind: "subsession", Intro: []view.DisplayBlock{{Kind: "section", Label: "Read more", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "INTRO_BODY"}}}}}
	d.on(proto.MethodSessionToolView, func(proto.Frame) (any, *proto.Error) { return toolReply("ROW", "Brief", open), nil })
	tb.snapshot.Items = []view.Item{item}
	tb.dirty = true
	script.then(unavailable(proto.WorkerTranscriptMissing))
	clickTaskRow(t, m, d)
	mustContain(t, m, "Read more", "记录文件不存在")
	tapDisplayRole(t, m, "displaySection")
	mustContain(t, m, "INTRO_BODY", "记录文件不存在")
	tapDisplayRole(t, m, "displaySection")
	mustNotContain(t, m, "INTRO_BODY")
	noQueuedRequest(t, d)
}

func TestToolDisplayCompactPreviewDoesNotFetch(t *testing.T) {
	m, d, tb, _ := childSession(t, 160, 40)
	item := resolvedItem()
	item.ToolSummary = true
	item.Display.Detail = nil
	tb.snapshot.Items = []view.Item{item}
	tb.expanded, tb.dirty = false, true
	tb.folds = map[string]bool{"tool-group:t": true}
	mustContain(t, m, "CARD", "CardFold")
	drain(t, m, m.pollDeferred(time.Now()))
	noQueuedRequest(t, d)
	require.That(t, tb.snapshot.Items[0].ToolSummary, "default card expansion read full details")
	clickToolHeader(t, m, item.ID)
	mustNotContain(t, m, "CardFold")
	clickToolHeader(t, m, item.ID)
	mustContain(t, m, "CardFold")
	noQueuedRequest(t, d)
}

func TestToolDisplaySubscriptionAndSettings(t *testing.T) {
	ref := windowSubscription("fixture")
	require.That(t, ref.ToolDisplay && ref.LazyToolDetails && ref.MaxBytes > 0, "subscription did not opt in")
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{})
	catalog := proto.PluginList{Plugins: []proto.PluginInfo{{ID: "example", Active: true, Available: true, ToolViews: []string{"pi:review", "codex:other"}, ToolViewRPCs: []string{"worker.transcript"}}}}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return catalog, nil })
	openSetting(t, m)
	d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{}}, nil))
	press(t, m, key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	press(t, m, key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift))
	expect(t, d, proto.MethodPluginsList, nil)
	press(t, m, key(tea.KeyEnter, 0))
	out := screen(m)
	require.That(t, strings.Contains(out, "pi:review") && strings.Contains(out, "codex:other") && strings.Contains(out, "worker.transcript"), out)
}
