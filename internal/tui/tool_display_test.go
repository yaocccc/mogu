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

func TestToolDisplayInspectorAndRaw(t *testing.T) {
	m, d, tb := toolViewSession(t, 160, 40)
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
	m, d, tb := toolViewSession(t, 160, 40)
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

func TestToolDisplayCompactPreviewDoesNotFetch(t *testing.T) {
	m, d, tb := toolViewSession(t, 160, 40)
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
	catalog := proto.PluginList{Plugins: []proto.PluginInfo{{ID: "example", Active: true, Available: true, ToolViews: []string{"pi:review", "codex:other"}}}}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return catalog, nil })
	openSetting(t, m)
	d.on(proto.MethodBackendTools, fixedReply(proto.BackendTools{Instances: []proto.BackendToolSettings{}}, nil))
	press(t, m, key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, "backend.tools", `{}`)
	d.on(proto.MethodDelegatesList, fixedReply(proto.DelegateList{Profiles: []proto.DelegateProfile{}}, nil))
	press(t, m, key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift))
	expectUsageRequest(t, d, proto.MethodDelegatesList, `{}`)
	expect(t, d, proto.MethodPluginsList, nil)
	press(t, m, key(tea.KeyEnter, 0))
	out := screen(m)
	require.That(t, strings.Contains(out, "pi:review") && strings.Contains(out, "codex:other"), out)
}
