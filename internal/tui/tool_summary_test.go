package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func serveToolDetails(d *fakeDaemon, item view.Item) int {
	data, _ := json.Marshal(item)
	d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionItemChunkParams](f.Params)
		end := min(len(data), p.Offset+32768)
		return proto.SessionItemChunk{Revision: p.Revision, Data: data[p.Offset:end], Next: end, Done: end == len(data)}, nil
	})
	return len(data)
}

func clickToolHeader(t *testing.T, m *Model, id string) {
	t.Helper()
	screen(m)
	for _, b := range m.cur.doc.Blocks {
		if b.ID == id {
			clickDrain(t, m, m.lay.mainX+4, m.lay.bodyTop+b.Start-m.cur.offset)
			return
		}
	}
	t.Fatalf("missing tool %s:\n%s", id, screen(m))
}

func TestToolSummaryExpandAndCache(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	full := view.Item{ID: "b", Role: "tool", ToolName: "bash", ToolID: "call", Error: true, HasResult: true,
		Arguments: raw(map[string]string{"command": "run"}), Text: "output " + strings.Repeat("猫", 13000),
		Details: json.RawMessage(`{"exitCode":1}`), Images: []view.Image{{Data: "eA==", MimeType: "image/png"}}}
	summary := view.Item{ID: full.ID, Role: full.Role, ToolName: full.ToolName, ToolID: full.ToolID, HasResult: true, Error: true,
		ToolSummary: true, ToolHint: "run\x1b[2J", Text: "output…"}
	tb.snapshot.Items = []view.Item{summary}
	tb.snapshot.Meta.Busy = false // Open a folded history group, not the already visible active group.
	tb.dirty = true
	clickToolHeader(t, m, "tool-group:b")
	mustContain(t, m, "✗", "bash", "run")
	mustNotContain(t, m, "output…") // a folded summary shows only its header
	tb.snapshot.Items[0].ToolHint = "updated"
	tb.dirty = true
	mustContain(t, m, "updated")
	for _, now := range []time.Time{time.Now(), time.Now().Add(time.Hour)} {
		drain(t, m, m.pollDeferred(now))
	}
	noQueuedRequest(t, d)

	tb.snapshot.ItemBase = 36
	n := serveToolDetails(d, full)
	clickToolHeader(t, m, full.ID)
	for off := 0; off < n; off += 32768 {
		var p proto.SessionItemChunkParams
		expect(t, d, proto.MethodSessionItemChunk, &p)
		require.Thatf(t, p.Index == 36 && p.Revision == tb.snapshot.Revision && p.Offset == off && p.Session == "a", "bad tool cursor %+v", p)
	}
	got := tb.snapshot.Items[0]
	require.That(t, !got.ToolSummary && got.Text == full.Text && string(got.Arguments) == string(full.Arguments) && string(got.Details) == string(full.Details) && len(got.Images) == 1 && got.Images[0] == full.Images[0], "incomplete tool detail")
	tb.snapshot.ItemBase = 0
	tb.follow = false
	tb.offset = 0
	clickToolHeader(t, m, full.ID)
	clickToolHeader(t, m, full.ID)
	drain(t, m, m.openInspector(tb, render.Block{ID: full.ID}))
	it, _, ok := m.inspectedTool()
	require.That(t, ok && it.Text == full.Text, "inspector did not reuse cached detail")
	noQueuedRequest(t, d)
}

func TestToolSummaryInspectorRetryAndStaleReply(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	full := writeTool()
	summary := view.Item{ID: full.ID, Role: full.Role, ToolName: full.ToolName, ToolSummary: true, ToolHint: "inspect.go", Text: "preview"}
	tb.snapshot.Items = []view.Item{summary}
	tb.snapshot.Meta.Busy = true // write normally auto-expands in recent activity
	tb.dirty = true
	mustContain(t, m, "inspect.go")
	mustNotContain(t, m, "preview")
	drain(t, m, m.pollDeferred(time.Now().Add(time.Hour)))
	noQueuedRequest(t, d)

	wrong := full
	wrong.ID = "someone-else"
	serveToolDetails(d, wrong)
	cmd := m.openInspector(tb, render.Block{ID: full.ID})
	mustContain(t, m, "加载中…")
	drain(t, m, cmd)
	expect(t, d, proto.MethodSessionItemChunk, nil)
	mustContain(t, m, "点击重试")
	drain(t, m, m.pollDeferred(time.Now().Add(time.Hour)))
	noQueuedRequest(t, d)
	require.That(t, tb.snapshot.Items[0].ToolSummary, "accepted mismatched item")
	serveToolDetails(d, full)
	x, _ := m.inspectorBounds()
	cmd = m.paneTap(x+2, 3, false)
	require.That(t, cmd != nil && cmd() == nil, "retry did not request details")
	expect(t, d, proto.MethodSessionItemChunk, nil)
	rev := tb.snapshot.Revision
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: rev + 1}))
	drain(t, m, m.receive(<-m.conn.Events()))
	require.That(t, tb.snapshot.Items[0].ToolSummary, "stale detail installed after patch")
	now := time.Now()
	m.pollDeferred(now)
	drain(t, m, m.pollDeferred(now.Add(deferredQuiet)))
	var p proto.SessionItemChunkParams
	expect(t, d, proto.MethodSessionItemChunk, &p)
	require.Thatf(t, p.Revision == rev+1 && p.Offset == 0 && !tb.snapshot.Items[0].ToolSummary, "did not restart detail at current revision: %+v", p)
	mustContain(t, m, "line-01")
	m.closeInspector()
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: rev + 2, Items: &proto.ItemsPatch{Items: []view.Item{summary}}}))
	require.That(t, tb.snapshot.Items[0].ToolSummary, "cache survived suffix replacement")
}

func TestToolSummaryOmittedIDsAndCancel(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	full := view.Item{ID: "restored", Role: "tool", ToolName: "bash", Text: strings.Repeat("x", 35000)}
	summary := view.Item{Role: full.Role, ToolName: full.ToolName, ToolSummary: true, Text: "preview"}
	tb.snapshot.Items = []view.Item{summary, summary, summary, summary, summary, summary}
	tb.folds["tool-group:"+markerID(0)] = true
	tb.folds["tool-earlier:"+markerID(0)] = true
	tb.dirty = true
	serveToolDetails(d, full)
	screen(m)
	for _, b := range tb.doc.Blocks {
		if b.ID == markerID(0) {
			cmd := m.transcriptTap(m.lay.mainX+4, m.lay.bodyTop+b.Start-tb.offset, false)
			require.That(t, cmd != nil && cmd() == nil, "first chunk not requested")
			break
		}
	}
	var p proto.SessionItemChunkParams
	expect(t, d, proto.MethodSessionItemChunk, &p)
	require.That(t, p.Index == 0, "selected wrong anonymous tool")
	mustContain(t, m, "加载中…")
	clickToolHeader(t, m, markerID(0)) // collapse before the first response
	drain(t, m, m.receive(<-m.conn.Events()))
	noQueuedRequest(t, d)
	mustNotContain(t, m, "加载中…")
	clickToolHeader(t, m, markerID(0))
	for range 2 {
		expect(t, d, proto.MethodSessionItemChunk, nil)
	}
	require.That(t, tb.snapshot.Items[0].ID == full.ID && tb.snapshot.Items[1].ToolSummary && tb.folds[full.ID] && tb.folds["tool-group:"+full.ID], "lost identity or fold state restoring an omitted ID")
	require.That(t, tb.folds["tool-earlier:"+full.ID] && !tb.folds["tool-earlier:"+markerID(0)], "lost earlier calls restoring an omitted ID")
}

func TestToolSummaryExpandAllOnlyReadsVisibleCards(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{
		{ID: "old", Role: "tool", ToolSummary: true, ToolName: "bash", ToolHint: "offscreen"},
		{ID: "long", Role: "user", Text: strings.Repeat("middle\n", 100)},
		{ID: "new", Role: "tool", ToolSummary: true, ToolName: "edit", ToolHint: "visible"},
	}
	tb.dirty = true
	press(t, m, key('o', tea.ModCtrl))
	mustContain(t, m, "visible")
	mustNotContain(t, m, "offscreen")
	d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionItemChunkParams](f.Params)
		return proto.SessionItemChunk{Revision: p.Revision, Data: []byte("{"), Next: 2}, nil
	})
	drain(t, m, m.pollDeferred(time.Now()))
	var p proto.SessionItemChunkParams
	expect(t, d, proto.MethodSessionItemChunk, &p)
	require.That(t, p.Index == 2, "expanded offscreen tool was fetched")
	mustContain(t, m, "重新展开以重试")
	drain(t, m, m.pollDeferred(time.Now().Add(time.Hour)))
	noQueuedRequest(t, d)
}

func TestToolSummaryChildRestoresTasks(t *testing.T) {
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	m.info.Features = append(m.info.Features, proto.FeatureToolViews)
	full := childTool()
	tb.snapshot.Items = []view.Item{{ID: full.ID, Role: full.Role, ToolName: full.ToolName, ToolSummary: true, ToolHint: "2 tasks", Text: "done"}}
	tb.folds["tool-group:"+full.ID] = true
	tb.dirty = true
	mustContain(t, m, "review", "2 tasks")
	mustNotContain(t, m, "done")
	serveToolDetails(d, full)
	clickToolHeader(t, m, full.ID)
	expect(t, d, proto.MethodSessionItemChunk, nil)
	taskRowCell(t, m)
	noQueuedRequest(t, d)
}
