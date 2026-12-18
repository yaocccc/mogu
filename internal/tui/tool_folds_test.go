package tui

import (
	"fmt"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func readSummaries(prefix string, count int) []view.Item {
	items := make([]view.Item, count)
	for i := range items {
		id := fmt.Sprintf("%s-%02d", prefix, i+1)
		items[i] = view.Item{ID: id, Role: "tool", ToolName: "read", ToolHint: id, ToolSummary: true, HasResult: true}
	}
	return items
}

func TestToolGroupEarlierClicks(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Meta.Busy = false
	tb.snapshot.Items = readSummaries("file", 11)
	tb.dirty = true
	const group, earlier = "tool-group:file-01", "tool-earlier:file-01"
	clickToolHeader(t, m, group)
	mustContain(t, m, "file-08", "file-11", "更早的 7 次调用")
	mustNotContain(t, m, "file-07", "file-01")
	checkPosition := func(open bool) {
		t.Helper()
		blocks := tb.doc.Blocks
		require.That(t, blocks[0].ID == group && blocks[1].ID == earlier && blocks[1].Expanded == open &&
			blocks[0].End == blocks[1].Start && blocks[1].End == blocks[2].Start, blocks)
	}
	checkPosition(false)

	clickToolHeader(t, m, earlier)
	mustContain(t, m, "file-01", "file-07", "file-11", "收起")
	checkPosition(true)
	drain(t, m, m.pollDeferred(time.Now()))
	noQueuedRequest(t, d)
	clickToolHeader(t, m, group)
	mustNotContain(t, m, "file-01", "file-11", "更早的")
	clickToolHeader(t, m, group)
	mustContain(t, m, "file-01", "file-11")
	clickToolHeader(t, m, earlier)
	mustNotContain(t, m, "file-01", "file-07")
	noQueuedRequest(t, d)

	// Only clicking an individual summary requests its full payload.
	serveToolDetails(d, view.Item{ID: "file-08", Role: "tool", ToolName: "read", HasResult: true, Text: "file contents"})
	clickToolHeader(t, m, "file-08")
	var p proto.SessionItemChunkParams
	expect(t, d, proto.MethodSessionItemChunk, &p)
	require.That(t, p.Index == 7 && p.Session == "a", p)
	mustContain(t, m, "file contents")
	noQueuedRequest(t, d)
}

func TestToolGroupLiveClickSurvivesAppend(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = readSummaries("first", 5)
	tb.dirty = true
	appendPatch := func(items ...view.Item) {
		drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{
			Session: tb.session, Revision: tb.snapshot.Revision + 1,
			Items: &proto.ItemsPatch{Start: len(tb.snapshot.Items), Items: items},
		}))
	}
	mustContain(t, m, "first-05")
	clickToolHeader(t, m, "tool-group:first-01")
	mustNotContain(t, m, "first-05", "更早的")
	appendPatch(view.Item{ID: "more", Role: "tool", ToolName: "read", ToolHint: "latest-file", ToolSummary: true, HasResult: true})
	mustNotContain(t, m, "first-05", "latest-file", "更早的")
	clickToolHeader(t, m, "tool-group:first-01")
	mustContain(t, m, "first-03", "latest-file", "更早的 2 次调用")
	mustNotContain(t, m, "first-02")
	clickToolHeader(t, m, "tool-earlier:first-01")
	appendPatch(view.Item{ID: "reply", Role: "assistant", Text: "between groups"})
	appendPatch(readSummaries("next", 5)...)
	mustContain(t, m, "first-01", "between groups", "next-05")
	mustNotContain(t, m, "next-01")
	clickToolHeader(t, m, "tool-earlier:next-01")
	mustContain(t, m, "first-01", "next-01")
	noQueuedRequest(t, d)
}

func TestToolGroupEarlierInChildRecording(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	items := readSummaries("nested", 6)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: items, Busy: true}))
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "nested-06", "更早的 2 次调用")
	mustNotContain(t, m, "nested-01")
	x, y := cellOf(t, m, "更早的")
	clickDrain(t, m, x, y)
	mustContain(t, m, "nested-01", "收起")
	x, y = cellOf(t, m, "更早的")
	clickDrain(t, m, x, y)
	mustNotContain(t, m, "nested-01")
	require.That(t, len(tb.folds) == 0, "recording changed main transcript folds")
	noQueuedRequest(t, d)
}
