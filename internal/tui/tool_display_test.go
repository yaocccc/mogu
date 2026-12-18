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
	row := view.DisplayRow{Spans: []view.PluginSpan{{Text: "ROW"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 0, Intro: []view.DisplayBlock{{Kind: "text", Text: "INTRO"}}}}
	list := view.DisplayBlock{Kind: "list", Rows: []view.DisplayRow{row}}
	return view.Item{ID: "t", ToolName: "fixture", Role: "tool", ToolID: "call-test", HasResult: true, Text: "ORIGINAL", Arguments: []byte(`{"k":"RAW_ARG"}`), Details: []byte(`{"status":"RAW_DETAILS"}`), Display: &view.ToolDisplay{
		Plugin: "example", Title: []view.PluginSpan{{Text: "CARD"}}, Expanded: true,
		Blocks: []view.DisplayBlock{list, {Kind: "section", Label: "CardFold", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "CardNested"}}}},
		Detail: []view.DisplayBlock{{Kind: "section", Label: "DetailFold", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "DetailNested"}}}, list},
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

func TestToolDisplayDeclaredRows(t *testing.T) {
	item := resolvedItem()
	item.Display.Detail = []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{
		{Collapsed: true, Spans: []view.PluginSpan{{Text: "First"}}, Hint: []view.PluginSpan{{Text: "preview"}},
			Blocks: []view.DisplayBlock{{Kind: "text", Text: "BODY_ONE"}, {Kind: "field", Label: "Field", Text: "BODY_TWO"}}},
		{Collapsed: true, Spans: []view.PluginSpan{{Text: "Second"}}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "BODY_THREE"}}},
		{Spans: []view.PluginSpan{{Text: "Plain"}}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "ALWAYS_VISIBLE"}}},
	}}}
	m, _ := inspectorFixture(t, 160, 40, false, item)
	clickInspectTarget(t, m, false)
	mustContain(t, m, "› First  preview", "› Second", "Plain", "ALWAYS_VISIBLE")
	mustNotContain(t, m, "BODY_ONE", "BODY_TWO", "BODY_THREE")
	x, y := cellOf(t, m, "› First")
	clickDrain(t, m, x, y)
	mustContain(t, m, "⌄ First", "BODY_ONE", "Field: BODY_TWO")
	mustNotContain(t, m, "BODY_THREE")
	x, y = cellOf(t, m, "› Second")
	clickDrain(t, m, x, y)
	mustContain(t, m, "BODY_ONE", "BODY_TWO", "BODY_THREE")
	x, y = cellOf(t, m, "⌄ First")
	clickDrain(t, m, x, y)
	mustNotContain(t, m, "BODY_ONE", "BODY_TWO")
	mustContain(t, m, "BODY_THREE", "ALWAYS_VISIBLE")
}

func TestToolDisplayInspectorAndRaw(t *testing.T) {
	m, tb := inspectorFixture(t, 160, 40, false, resolvedItem())
	mustContain(t, m, "example", "CARD", "CardFold")
	mustNotContain(t, m, "CardNested", "ORIGINAL")
	x, y := cellOf(t, m, "CardFold")
	clickDrain(t, m, x, y)
	mustContain(t, m, "CardNested")
	clickInspectTarget(t, m, false)
	mustContain(t, m, "DetailFold")
	tapDisplayRole(t, m, "displaySection")
	mustContain(t, m, "DetailNested")
	tapDisplayRole(t, m, "displayRaw")
	mustContain(t, m, "RAW_ARG", "ORIGINAL", "RAW_DETAILS")
	mustNotContain(t, m, "DetailNested")
	tapDisplayRole(t, m, "displayRaw")
	mustContain(t, m, "DetailNested")
	tb.snapshot.Items[0].Display = &view.ToolDisplay{Plugin: "changed", Timer: &view.DisplayTimer{StartedAt: time.Now().UnixMilli()}, Detail: []view.DisplayBlock{{Kind: "line", Text: "REPLACED"}}}
	tb.dirty = true
	mustContain(t, m, "REPLACED")
	require.That(t, m.inspector.liveTimer() && tb.doc.LiveSecond != 0, "live display did not request clock ticks")
	tb.snapshot.Items[0].Display = nil
	tb.dirty = true
	mustContain(t, m, "ORIGINAL")
	mustNotContain(t, m, "REPLACED")
	require.That(t, !m.inspector.liveTimer() && tb.doc.LiveSecond == 0, "stale timer after reload")
}

// A compact card points to the same task as a reordered, nested detail list.
// Only the full row carries the introduction and report.
func taskDetailFixture() view.Item {
	item := resolvedItem()
	item.Display.Blocks[0].Rows[0].Open.Intro = nil
	item.Display.Blocks[0].Rows[0].Blocks = []view.DisplayBlock{
		{Kind: "line", Text: "implement"},
		{Kind: "line", Text: "Turns: 3"},
		{Kind: "list", Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "TASK_DONE"}}}}},
	}
	item.Display.Detail = []view.DisplayBlock{{Kind: "section", Label: "Tasks", Blocks: []view.DisplayBlock{
		{Kind: "list", Rows: []view.DisplayRow{
			{Open: &view.DisplayOpen{Kind: "subsession", Task: 5, Intro: []view.DisplayBlock{{Kind: "text", Text: "WRONG_INTRO"}}}},
			{Spans: []view.PluginSpan{{Text: "Full title"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 0,
				Intro: []view.DisplayBlock{{Kind: "field", Label: "Objective", Text: "TASK_GOAL"}}},
				Blocks: []view.DisplayBlock{{Kind: "section", Label: "Report", Blocks: []view.DisplayBlock{
					{Kind: "text", Text: "CHANGED_FILE"}, {Kind: "text", Text: "VALIDATION_RESULT"},
				}}}},
		}},
	}}}
	return item
}

func TestToolDisplayTaskBrief(t *testing.T) {
	for _, tc := range []struct{ subline, mode string }{
		{"implement", "unsupported"}, {"Turns: 3", "incomplete"}, {"TASK_DONE", "complete"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			m, d, tb, script := childSession(t, 160, 40)
			tb.snapshot.Items, tb.dirty = []view.Item{taskDetailFixture()}, true
			if tc.mode == "unsupported" {
				script.then(unavailable(proto.WorkerTranscriptUnsupported))
			} else {
				script.then(reply(proto.WorkerTranscript{Revision: 1, Items: childItems(1), Ended: true, Incomplete: tc.mode == "incomplete"}))
			}
			x, y := cellOf(t, m, tc.subline)
			clickDrain(t, m, x, y)
			require.That(t, m.inspectorOpen(), screen(m))
			var p proto.WorkerTranscriptParams
			expect(t, d, proto.MethodSessionWorkerTranscript, &p)
			require.That(t, p.Task != nil && *p.Task == 0, p)
			mustContain(t, m, "Full title", "Objective: TASK_GOAL")
			mustNotContain(t, m, "WRONG_INTRO")
			if tc.mode == "unsupported" {
				mustContain(t, m, "会话记录不可用")
			} else {
				mustContain(t, m, "CHILD_REPLY_0")
			}
			if tc.mode != "complete" {
				mustContain(t, m, "Report", "CHANGED_FILE", "VALIDATION_RESULT")
				tapDisplayRole(t, m, "displaySection")
				mustNotContain(t, m, "CHANGED_FILE")
			} else {
				mustNotContain(t, m, "CHANGED_FILE")
			}
			tb.snapshot.Items[0].Display, tb.dirty = resolvedItem().Display, true
			mustContain(t, m, "INTRO")
			mustNotContain(t, m, "TASK_GOAL", "Report")
			noQueuedRequest(t, d)
		})
	}
}

func TestToolDisplayNestedTaskSublines(t *testing.T) {
	item := resolvedItem()
	row := &item.Display.Blocks[0].Rows[0]
	row.Blocks = []view.DisplayBlock{
		{Kind: "section", Label: "Toggle", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "Revealed"}}},
		{Kind: "list", Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "Inner"}}, Open: &view.DisplayOpen{Kind: "subsession", Task: 7},
			Blocks: []view.DisplayBlock{{Kind: "line", Text: "InnerBody"}}}}},
		{Kind: "line", Text: "OuterTail"},
	}
	m, d, tb, script := childSession(t, 160, 40)
	tb.snapshot.Items, tb.dirty = []view.Item{item}, true
	x, y := cellOf(t, m, "Toggle")
	clickDrain(t, m, x, y)
	mustContain(t, m, "Revealed")
	require.That(t, !m.inspectorOpen(), "fold opened a task")
	for _, tc := range []struct {
		label string
		task  int
	}{{"InnerBody", 7}, {"OuterTail", 0}, {"Revealed", 0}} {
		script.then(unavailable(proto.WorkerTranscriptUnsupported))
		x, y = cellOf(t, m, tc.label)
		clickDrain(t, m, x, y)
		var p proto.WorkerTranscriptParams
		expect(t, d, proto.MethodSessionWorkerTranscript, &p)
		require.That(t, p.Task != nil && *p.Task == tc.task, tc, p)
		m.closeInspector()
	}
	noQueuedRequest(t, d)
}

func TestToolDisplayChildAndDetailBack(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	tb.snapshot.Items = []view.Item{resolvedItem()}
	tb.dirty = true
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 3, Items: childItems(1), Busy: true}))
	clickInspectTarget(t, m, false)
	tapDisplayRole(t, m, "subsession")
	var p proto.WorkerTranscriptParams
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.Thatf(t, p.Session == "a" && p.ToolID == "call-test" && p.Task != nil && *p.Task == 0 && p.BindingEpoch != nil && p.Revision == 0, "child request %+v", p)
	mustContain(t, m, "INTRO", "CHILD_PROMPT", "CHILD_REPLY_0")
	mustNotContain(t, m, "Worker")
	script.then(reply(proto.WorkerTranscript{Revision: 4, Items: childItems(2), Ended: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.That(t, p.Revision == 3, "lost recording revision")
	mustContain(t, m, "CHILD_REPLY_1")
	m.backInspector()
	mustContain(t, m, "DetailFold")
	m.closeInspector()
	script.then(unavailable(proto.WorkerTranscriptUnsupported))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	mustContain(t, m, "INTRO")
	mustNotContain(t, m, "Worker", "CHILD_REPLY_1")
}

func TestToolDisplayIntroFoldsTimersAndNestedReadOnly(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 45)
	item := resolvedItem()
	open := item.Display.Blocks[0].Rows[0].Open
	open.Intro = []view.DisplayBlock{{Kind: "section", Label: "About this run", Collapsed: true, Blocks: []view.DisplayBlock{
		{Kind: "markdown", Text: "**Intro** body"},
		{Kind: "list", Rows: []view.DisplayRow{{Spans: []view.PluginSpan{{Text: "elapsed"}}, Timer: &view.DisplayTimer{StartedAt: time.Now().UnixMilli() - 4000}}}},
	}}}
	tb.snapshot.Items = []view.Item{item}
	tb.dirty = true
	nested := childTool()
	nested.ToolID = "nested-call"
	nested.Display.Blocks[0].Rows[0].Open.Intro = []view.DisplayBlock{{Kind: "text", Text: "NESTED_INTRO"}}
	nested.Display.Blocks[0].Rows[0].Blocks = []view.DisplayBlock{{Kind: "line", Text: "NESTED_SUBLINE"}}
	items := append(childItems(1), nested)
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Busy: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "About this run", "CHILD_REPLY_0")
	mustNotContain(t, m, "Intro body")
	tapDisplayRole(t, m, "displaySection")
	mustContain(t, m, "Intro body", "elapsed")
	require.That(t, m.inspector.liveTimer(), "intro timer did not request ticks")
	// Open the nested tool group, then a row. The recording itself has no
	// authority to request another recording under the main session.
	left, _ := m.inspectorBounds()
	move(m, left+3, 6)
	press(t, m, key('o', tea.ModCtrl))
	mustContain(t, m, "Port cards")
	x, y := cellOf(t, m, "NESTED_SUBLINE")
	clickDrain(t, m, x, y)
	mustContain(t, m, "NESTED_INTRO", "嵌套会话的记录不可用", "← 返回")
	noQueuedRequest(t, d)
	script.then(reply(proto.WorkerTranscript{Revision: 2, Items: append(items, view.Item{Role: "assistant", ID: "last", Text: "PARENT_UPDATE"}), Ended: true, Status: "finished"}))
	pollPage(t, m)
	var p proto.WorkerTranscriptParams
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.That(t, p.Revision == 1 && p.ToolID == item.ToolID, "wrong page polled")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "Intro body", "PARENT_UPDATE", "finished")
	tapDisplayRole(t, m, "displaySection")
	mustNotContain(t, m, "Intro body")
	require.That(t, !m.inspector.liveTimer(), "hidden intro timer kept ticking")
}

func TestToolDisplayFallbackIntroActions(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	item := resolvedItem()
	item.Display.Blocks[0].Rows[0].Open.Intro = []view.DisplayBlock{{Kind: "section", Label: "Read more", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "INTRO_BODY"}}}}
	tb.snapshot.Items = []view.Item{item}
	tb.dirty = true
	script.then(unavailable(proto.WorkerTranscriptMissing))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "Read more", "记录文件不存在")
	tapDisplayRole(t, m, "displaySection")
	mustContain(t, m, "INTRO_BODY", "记录文件不存在")
	tapDisplayRole(t, m, "displaySection")
	mustNotContain(t, m, "INTRO_BODY")
	noQueuedRequest(t, d)
}

func TestToolDisplaySummaryRechecksActionBeforeReading(t *testing.T) {
	m, d, tb, _ := childSession(t, 160, 40)
	item := resolvedItem()
	item.ToolSummary = true
	item.Display.Detail = nil
	tb.snapshot.Items = []view.Item{item}
	tb.dirty = true
	full := resolvedItem()
	full.Display.Blocks[0].Rows[0].Open = nil
	serveToolDetails(d, full)
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionItemChunk, nil)
	mustContain(t, m, "DetailFold")
	mustNotContain(t, m, "INTRO")
	noQueuedRequest(t, d)
}

func TestToolDisplaySummaryChildLoadsIntro(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	summary := resolvedItem()
	summary.ToolSummary = true
	summary.ID = "" // a compact marker can also omit a long ID
	summary.Display.Detail = nil
	summary.Display.Blocks[0].Rows[0].Open.Intro = nil
	tb.snapshot.Items = []view.Item{summary}
	tb.dirty = true
	serveToolDetails(d, taskDetailFixture())
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: childItems(1), Ended: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionItemChunk, nil)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "Objective: TASK_GOAL", "CHILD_REPLY_0")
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
}

func TestToolDisplaySubscriptionAndSettings(t *testing.T) {
	ref := windowSubscription("fixture")
	require.That(t, ref.ToolDisplay && ref.LazyToolDetails && ref.MaxBytes > 0, "subscription did not opt in")
	m, d := wideFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePluginSettings, proto.FeatureToolDisplay}})
	catalog := proto.PluginList{Plugins: []proto.PluginInfo{{ID: "example", Active: true, Available: true, ToolViews: []string{"pi:review", "codex:other"}, ToolViewRPCs: []string{"worker.transcript"}}}}
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) { return catalog, nil })
	openSetting(t, m)
	press(t, m, key(tea.KeyTab, tea.ModShift), key(tea.KeyTab, tea.ModShift))
	expect(t, d, proto.MethodPluginsList, nil)
	press(t, m, key(tea.KeyEnter, 0))
	out := screen(m)
	require.That(t, strings.Contains(out, "pi:review") && strings.Contains(out, "codex:other") && strings.Contains(out, "worker.transcript"), out)
}
