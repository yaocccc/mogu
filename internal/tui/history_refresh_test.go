package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestHistoryRefreshChild(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	tb := focusLive(t, m, d, "a")
	child := childTool()
	child.Running, child.HasResult, child.ToolID = true, false, "batch"
	tb.snapshot.ItemBase = 203
	tb.snapshot.Items = []view.Item{{ID: "c", Role: "tool", ToolName: "codemode", HasResult: true}, child}
	tb.dirty = true
	mustContain(t, m, "2 calls", "Port cards")

	// The same child no longer fits the live window. Its marker has no
	// tool name or details, and subsequent progress updates replace it again.
	child.Text = strings.Repeat("x", 70000)
	child.Display = childTool().Display
	child.Display.Blocks[0].Rows[0].Spans[0].Text = "Updated task"
	data, err := json.Marshal(child)
	require.NoError(t, err)
	marker := view.Item{ID: child.ID, Role: child.Role, Running: true, DeferredBytes: len(data)}
	s := tb.snapshot
	s.Revision++
	s.Items = []view.Item{tb.snapshot.Items[0], marker}
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return s, nil })
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: s.Revision, WindowReset: true}))
	expect(t, d, proto.MethodSessionSubscribe, nil)
	mustContain(t, m, "2 calls", "Port cards")
	mustNotContain(t, m, "加载中…")
	require.That(t, tb.snapshot.Items[1].DeferredBytes == len(data) && tb.snapshot.Items[1].Details == nil, "display cache replaced snapshot")
	require.That(t, !hasInspectTarget(m), "stale progress is inspectable")
	for _, b := range tb.doc.Blocks {
		require.That(t, b.InspectorTask == "", "stale child task is clickable")
	}
	now := time.Now()
	m.pollDeferred(now)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: s.Revision + 1, Items: &proto.ItemsPatch{Start: 204, Items: []view.Item{marker}}}))
	mustContain(t, m, "2 calls", "Port cards")
	// A folded, inactive group has no block for the child. Its header
	// must still trigger the real revision-checked multi-chunk fetch.
	tb.snapshot.Meta.Busy = false
	tb.dirty = true
	mustContain(t, m, "2 calls")
	mustNotContain(t, m, "Port cards", "加载中…")
	d.on(proto.MethodSessionItemChunk, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionItemChunkParams](f.Params)
		end := min(p.Offset+32768, len(data))
		return proto.SessionItemChunk{Revision: p.Revision, Data: data[p.Offset:end], Next: end, Done: end == len(data)}, nil
	})
	require.That(t, m.pollDeferred(now) == nil, "no quiet period")
	drain(t, m, m.pollDeferred(now.Add(deferredQuiet)))
	for off := 0; off < len(data); off += 32768 {
		var p proto.SessionItemChunkParams
		expect(t, d, proto.MethodSessionItemChunk, &p)
		require.Thatf(t, p.Offset == off && p.Index == 204 && p.Revision == s.Revision+1, "wrong chunk: %+v", p)
	}
	tb.expanded, tb.dirty = true, true
	mustContain(t, m, "2 calls", "Updated task")
	require.That(t, tb.snapshot.Items[1].DeferredBytes == 0, "fresh task unavailable")
	inspectTarget(t, m, true)

	// A real load failure must replace the temporary preview with the normal error.
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "a", Revision: s.Revision + 2, Items: &proto.ItemsPatch{Start: 204, Items: []view.Item{marker}}}))
	mustContain(t, m, "Updated task")
	d.on(proto.MethodSessionItemChunk, func(proto.Frame) (any, *proto.Error) { return nil, &proto.Error{Code: proto.CodeUnavailable} })
	now = time.Now()
	m.pollDeferred(now)
	drain(t, m, m.pollDeferred(now.Add(deferredQuiet)))
	mustContain(t, m, "重试")
	mustNotContain(t, m, "Updated task")
}

func TestHistoryRefreshIsolation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"first", "preview", "empty ID", "other ID", "other index", "other tool", "other role", "source", "completed", "failed", "binding", "session", "switch", "disconnect", "generation", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			m, _ := modelFixture(t)
			tb := m.cur
			tb.session, tb.ready = "a", true
			it := childTool()
			it.Running, it.HasResult = true, false
			tb.snapshot = snapshot("a")
			tb.snapshot.Items = []view.Item{it}
			tb.dirty = true
			if mode != "first" {
				mustContain(t, m, "Port cards")
			}
			stub := &tb.snapshot.Items[0]
			*stub = view.Item{ID: it.ID, Role: it.Role, Running: true, DeferredBytes: 90000}
			tb.dirty = true
			switch mode {
			case "preview":
				stub.Text = "fresh output"
				mustContain(t, m, "fresh output")
				require.That(t, len(tb.historyMarkers) == 1)
			case "empty ID":
				stub.ID = ""
			case "other ID":
				stub.ID = "other"
			case "other index":
				tb.snapshot.ItemBase++
			case "other tool":
				stub.ToolName = "bash"
			case "other role":
				stub.Role = "assistant"
			case "source":
				stub.Source = "other"
			case "completed":
				stub.Running = false
			case "failed":
				stub.Error = true
			case "binding":
				tb.epoch++
			case "session":
				tb.session = "b"
			case "switch":
				mustContain(t, m, "Port cards")
				m.activate(m.addTab(""))
				m.activate(tb)
			case "disconnect":
				m.dropConnection()
			case "generation":
				m.generation++
			case "timeout":
				mustContain(t, m, "Port cards")
				m.pollDeferred(time.Now().Add(16 * time.Second))
			}
			mustNotContain(t, m, "Port cards")
			mustContain(t, m, "加载中…")
		})
	}
}
