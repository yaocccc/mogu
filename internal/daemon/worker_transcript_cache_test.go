package daemon

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/extensions/worker"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestWorkerTaskRechecksCachedParent(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	const other = "00000000-0000-4000-8000-000000000002"
	details := json.RawMessage(`{"kind":"worker-ui","tasks":[{"index":0,"transcript":{"version":1,"id":"` + id + `"}}]}`)
	h := &handle{}
	h.state.Items = []view.Item{{ToolName: "worker", ToolID: "tool", Details: details}}
	h.workerReports = map[string]map[int]string{"tool": {0: id}}
	q := proto.WorkerTranscriptParams{ToolID: "tool", Task: new(0)}
	first, err := h.workerTask(q, true)
	require.That(t, err == nil && first.Transcript.ID == id)
	h.transcripts = map[string]*transcriptEntry{id: {parent: first.parent}}
	for _, query := range []proto.WorkerTranscriptParams{q, {ID: id}} {
		cached, err := h.workerTask(query, true)
		require.That(t, err == nil && cached.Transcript == first.Transcript, "reparsed unchanged report")
		h.state.Items[0].SegmentID = "history"
		_, err = h.workerTask(query, true)
		require.That(t, err != nil && err.Code == proto.CodeNotFound)
		h.state.Items[0].SegmentID = ""
		h.workerReports["tool"][0] = other
		_, err = h.workerTask(query, true)
		require.That(t, err != nil && err.Code == proto.CodeNotFound)
		h.workerReports["tool"][0] = id
	}
	h.state.Items[0].Details = details[:len(details)-1]
	_, err = h.workerTask(q, true)
	require.That(t, err != nil && err.Code == proto.CodeNotFound)
	h.state.Items[0].Details = json.RawMessage(strings.Replace(string(details), id, other, 1))
	h.workerReports["tool"][0] = other
	replaced, err := h.workerTask(q, true)
	require.That(t, err == nil && replaced.Transcript.ID == other)
}

func TestWorkerTranscriptTailRevision(t *testing.T) {
	var h handle
	var e transcriptEntry
	apply := func(reset bool, records ...json.RawMessage) proto.WorkerTranscript {
		t.Helper()
		batch := worker.Batch{Records: records, Reset: reset}
		r := e.replay
		r.Apply(worker.ReplayRead{Batch: batch})
		require.NoError(t, r.Err)
		items, tail := r.ItemParts()
		var out proto.WorkerTranscript
		out.Items, out.Omitted = boundItems(items, tail, workerTranscriptBytes)
		h.transcriptRead(&e, nil, worker.Cursor{}, batch, nil, r, out)
		return e.out
	}
	header := json.RawMessage(`{"type":"worker_transcript_header","entries":[]}`)
	user := func(s string) json.RawMessage {
		return json.RawMessage(`{"type":"message_end","message":{"role":"user","content":"` + s + `"}}`)
	}
	delta := func(s string) json.RawMessage {
		return json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + s + `"}}`)
	}
	initial := apply(true, header, user("old"), delta("a"))
	changed := apply(false, delta("b"))
	require.That(t, changed.Revision != initial.Revision && initial.Items[1].Text == "a" && changed.Items[1].Text == "ab")
	items, tail := e.replay.ItemParts()
	require.That(t, tail != nil && items[1].Text == "a")
	full := e.replay.View().Items
	exact := itemSize(&full[0]) + itemSize(&full[1])
	for _, limit := range []int{exact, exact - 1, 2} {
		got, omitted := boundItems(items, tail, limit)
		want, skipped := boundItems(full, nil, limit)
		require.Thatf(t, omitted == skipped && reflect.DeepEqual(got, want), "tail changed bounded output at limit %d", limit)
	}
	require.That(t, apply(false, delta("")).Revision == changed.Revision, "no-op advanced revision")
	replaced := apply(true, header, user("new"), delta("ab"))
	require.That(t, replaced.Revision != changed.Revision && replaced.Items[0].Text == "new")
}
