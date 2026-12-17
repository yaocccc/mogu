package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Like the window projection, keep the card but omit raw data and introductions.
func runningCard(role string) (view.Item, view.Item) {
	full := resolvedItem()
	full.Role, full.Running, full.HasResult = role, true, false
	full.Text = strings.Repeat("x", historyBytes+1)
	data, _ := json.Marshal(full)
	d := resolvedItem().Display
	d.Detail, d.Blocks[0].Rows[0].Open.Intro = nil, nil
	return view.Item{ID: full.ID, Role: role, ToolName: full.ToolName, ToolID: full.ToolID, Running: true, Display: d, DeferredBytes: len(data)}, full
}

func TestDeferredDisplayLive(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	card, _ := runningCard("toolResult")
	card.Display.Timer = &view.DisplayTimer{StartedAt: time.Now().Add(-time.Minute).UnixMilli()}
	tb.snapshot.Items = []view.Item{{ID: "prev", Role: "tool", ToolName: "bash", HasResult: true}, card}
	tb.snapshot.Meta.Busy, tb.dirty = true, true
	mustContain(t, m, "2 calls", "fixture CARD", "ROW")
	require.That(t, tb.doc.LiveSecond != 0 && len(tb.historyMarkers) == 0, "cold card lost timer or scheduled a download")
	clickToolHeader(t, m, card.ID)
	mustNotContain(t, m, "ROW")
	clickToolHeader(t, m, card.ID)
	mustContain(t, m, "ROW")

	patch := func(item view.Item) {
		drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: tb.snapshot.Revision + 1,
			Items: &proto.ItemsPatch{Start: 1, Items: []view.Item{item}}}))
	}
	// The old, complete tail must not hide a newer compact projection.
	old := resolvedItem()
	old.Role, old.Running, old.HasResult = card.Role, true, false
	old.Display.Blocks[0].Rows[0].Spans[0].Text = "OLD"
	patch(old)
	mustContain(t, m, "OLD")
	s := tb.snapshot
	s.Revision++
	s.Items = []view.Item{s.Items[0], card}
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return s, nil })
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: s.Revision, WindowReset: true}))
	expect(t, d, proto.MethodSessionSubscribe, nil)
	mustContain(t, m, "ROW")
	mustNotContain(t, m, "OLD")
	now := time.Now()
	for i := range 53 {
		label := "NEXT" + string(rune('A'+i%3))
		card.Display.Blocks[0].Rows[0].Spans[0].Text = label
		patch(card)
		mustContain(t, m, label)
		mustNotContain(t, m, "OLD", "加载中…")
		drain(t, m, m.pollDeferred(now.Add(time.Duration(i)*300*time.Millisecond)))
	}
	drain(t, m, m.pollDeferred(now.Add(time.Hour)))
	got := tb.snapshot.Items[1]
	require.That(t, got.DeferredBytes == card.DeferredBytes && got.Text == "" && !got.ToolSummary && tb.deferred == nil, "render changed placeholder or started a read")
	noQueuedRequest(t, d)
	card.Running, card.ToolSummary, card.DeferredBytes = false, true, 0
	card.Display.Blocks[0].Rows[0].Spans[0].Text = "FINISHED"
	patch(card)
	mustContain(t, m, "FINISHED")
	mustNotContain(t, m, "NEXT")
}

func TestDeferredDisplayChild(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	card, _ := runningCard("tool")
	card.ToolName = ""
	card.Display.GenericDetail = true
	card.Display.Blocks[0].Rows[0].Open.Task = 7
	tb.snapshot.Items, tb.dirty = []view.Item{card}, true
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: childItems(1), Busy: true}))
	rect := inspectTarget(t, m, true)
	clickDrain(t, m, rect.x, rect.y)
	var p proto.WorkerTranscriptParams
	expect(t, d, proto.MethodSessionWorkerTranscript, &p)
	require.That(t, p.ToolID == card.ToolID && p.Task != nil && *p.Task == 7 && p.BindingEpoch != nil && *p.BindingEpoch == tb.epoch, "wrong child authorization")
	mustContain(t, m, "CHILD_REPLY_0")
	noQueuedRequest(t, d)

	card.Display = resolvedItem().Display
	card.Display.Detail, card.Display.GenericDetail = nil, true
	card.Display.Blocks[0].Rows[0].Open = &view.DisplayOpen{Kind: "subsession", Task: 7}
	card.Display.Blocks[0].Rows[0].Spans[0].Text = "UPDATED_TASK"
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: tb.snapshot.Revision + 1,
		Items: &proto.ItemsPatch{Items: []view.Item{card}}}))
	script.then(reply(proto.WorkerTranscript{Revision: 2, Items: childItems(2), Ended: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "UPDATED_TASK", "CHILD_REPLY_1")
	m.closeInspector()
	card.ToolID = "" // older daemon: never borrow the previous call ID
	tb.snapshot.Items, tb.dirty = []view.Item{card}, true
	rect = inspectTarget(t, m, true)
	clickDrain(t, m, rect.x, rect.y)
	mustContain(t, m, m.childReasonText(proto.WorkerTranscriptNotRecorded))
	m.closeInspector()
	card, _ = runningCard("tool")
	card.SegmentID = "old"
	tb.snapshot.Items, tb.dirty = []view.Item{card}, true
	clickTaskRow(t, m)
	mustContain(t, m, m.childReasonText(proto.WorkerTranscriptNotLive))
	noQueuedRequest(t, d)
}

func TestDeferredDisplayDetails(t *testing.T) {
	m, d, tb, _ := childSession(t, 160, 40)
	card, full := runningCard("tool")
	tb.snapshot.Items, tb.dirty = []view.Item{card}, true
	serveToolDetails(d, full)
	r := inspectTarget(t, m, false)
	clickDrain(t, m, r.x, r.y)
	for off := 0; off < card.DeferredBytes; off += 32768 {
		var p proto.SessionItemChunkParams
		expect(t, d, proto.MethodSessionItemChunk, &p)
		require.That(t, p.Revision == tb.snapshot.Revision && p.Offset == off && p.Index == 0, "wrong chunk cursor")
	}
	mustContain(t, m, "DetailFold")
	tapDisplayRole(t, m, "displayRaw")
	mustContain(t, m, "RAW_ARG")
	require.That(t, tb.snapshot.Items[0].Text == full.Text, "did not install full running item")
	// A subsequent projection retires the raw toggle and loaded detail.
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: tb.snapshot.Revision + 1,
		Items: &proto.ItemsPatch{Items: []view.Item{card}}}))
	mustContain(t, m, "点击加载详情", "ROW")
	mustNotContain(t, m, "RAW_ARG")
	drain(t, m, m.pollDeferred(time.Now().Add(time.Hour)))
	noQueuedRequest(t, d)
}

func TestDeferredDisplayNativeDetail(t *testing.T) {
	m, d, tb, _ := childSession(t, 160, 40)
	card, full := runningCard("tool")
	// The detail budget can be exceeded even when the projection fits.
	full.Display = nil
	card.Display.GenericDetail = true
	card.ID = ""
	card.DeferredBytes = serveToolDetails(d, full)
	tb.snapshot.Items, tb.dirty = []view.Item{card}, true
	tb.folds[markerID(0)], tb.folds["tool-group:"+markerID(0)] = true, true
	r := inspectTarget(t, m, false)
	require.That(t, tb.snapshot.Items[0].ID == "", "render wrote marker ID into snapshot")
	clickDrain(t, m, r.x, r.y)
	for off := 0; off < card.DeferredBytes; off += 32768 {
		expect(t, d, proto.MethodSessionItemChunk, nil)
	}
	mustContain(t, m, "CARD", "ROW", "RAW_ARG")
	require.That(t, tb.folds[full.ID] && tb.folds["tool-group:"+full.ID] && m.inspector.itemID == full.ID, "lost clipped ID")
	noQueuedRequest(t, d)
}

func TestDeferredDisplayBoundaries(t *testing.T) {
	for _, kind := range []string{"text", "ended", "detail-only", "empty"} {
		m, _ := modelFixture(t)
		tb := m.cur
		card, _ := runningCard("tool")
		switch kind {
		case "text":
			card.Role = "assistant"
		case "ended":
			card.Running = false
		case "detail-only":
			card.Display = &view.ToolDisplay{Detail: card.Display.Blocks}
		case "empty":
			card.Display = &view.ToolDisplay{}
		}
		tb.snapshot.Items = []view.Item{card}
		items, _ := m.historyDisplayItems(tb)
		require.That(t, items[0].Role == "historyMarker" && m.newChildPage(tb, card, "subsession:0") == nil, kind)
	}
}

func TestDeferredDisplayRejectsWrongDetail(t *testing.T) {
	for _, mismatch := range []string{"role", "toolID", "ended"} {
		m, d, tb, _ := childSession(t, 160, 40)
		card, full := runningCard("tool")
		switch mismatch {
		case "role":
			full.Role = "assistant"
		case "toolID":
			full.ToolID = "other"
		case "ended":
			full.Running = false
		}
		card.DeferredBytes = serveToolDetails(d, full)
		tb.snapshot.Items, tb.dirty = []view.Item{card}, true
		drain(t, m, m.openInspector(tb, render.Block{ID: card.ID}))
		mustContain(t, m, "点击重试", "ROW")
		require.That(t, tb.snapshot.Items[0].DeferredBytes == card.DeferredBytes, mismatch)
	}
}

func TestDeferredDisplayRetry(t *testing.T) {
	m, d, tb, _ := childSession(t, 160, 40)
	card, full := runningCard("toolResult")
	tb.snapshot.Items, tb.dirty = []view.Item{card}, true
	tb.snapshot.Items[0].DeferredBytes++
	serveToolDetails(d, full)
	cmd := m.openInspector(tb, render.Block{ID: card.ID})
	mustContain(t, m, "加载中…")
	mustNotContain(t, m, "显示原始内容")
	drain(t, m, cmd)
	for off := 0; off < card.DeferredBytes; off += 32768 {
		expect(t, d, proto.MethodSessionItemChunk, nil)
	}
	mustContain(t, m, "点击重试", "CARD")
	tb.snapshot.Items[0] = card
	x, _ := m.inspectorContentBounds()
	cmd = m.paneTap(x, 2, false)
	require.That(t, cmd != nil && cmd() == nil, "retry did not request a chunk")
	expect(t, d, proto.MethodSessionItemChunk, nil)
	rev := tb.snapshot.Revision + 1
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: rev, Items: &proto.ItemsPatch{Items: []view.Item{card}}}))
	drain(t, m, m.receive(<-m.conn.Events()))
	require.That(t, tb.snapshot.Items[0].DeferredBytes > 0, "installed stale payload")
	now := time.Now()
	m.pollDeferred(now)
	drain(t, m, m.pollDeferred(now.Add(deferredQuiet)))
	for off := 0; off < card.DeferredBytes; off += 32768 {
		var p proto.SessionItemChunkParams
		expect(t, d, proto.MethodSessionItemChunk, &p)
		require.That(t, p.Revision == rev && p.Offset == off, "mixed detail revisions")
	}
	mustContain(t, m, "DetailFold")
}
