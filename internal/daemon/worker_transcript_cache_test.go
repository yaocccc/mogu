package daemon

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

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

func BenchmarkWorkerTranscriptTail(b *testing.B) {
	for _, n := range []int{64, 2048} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			records := []json.RawMessage{[]byte(`{"type":"worker_transcript_header","entries":[]}`)}
			body := strings.Repeat("x", 8192)
			for i := range n {
				records = append(records, []byte(fmt.Sprintf(`{"type":"message_end","message":{"role":"user","content":"%d%s"}}`, i, body)))
			}
			delta := json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"a"}}`)
			var r worker.Replay
			r.Apply(worker.ReplayRead{Batch: worker.Batch{Records: append(records, delta)}})
			r.Apply(worker.ReplayRead{Batch: worker.Batch{Records: []json.RawMessage{delta}}})
			require.Thatf(b, r.TailOnly() && len(r.View().Items) == n+1, "invalid replay: %v", r.Err)
			b.ReportAllocs()
			for b.Loop() {
				items, tail := r.ItemParts()
				boundItems(items, tail, workerTranscriptBytes)
			}
		})
	}
}

// Replies stay below the bound by dropping the oldest items; a single huge
// item keeps its tail.
func TestBoundTranscriptItems(t *testing.T) {
	var items []view.Item
	for i := range 20 {
		items = append(items, view.Item{ID: string(rune('a' + i)), Text: strings.Repeat("x", 1<<20)})
	}
	kept, omitted := boundItems(items, nil, workerTranscriptBytes)
	b, _ := json.Marshal(kept)
	require.Thatf(t, omitted != 0 && omitted+len(kept) == 20 && kept[len(kept)-1].ID == "t" &&
		len(b) <= workerTranscriptBytes, "kept %d omitted %d size %d", len(kept), omitted, len(b))
	huge := []view.Item{{ID: "h", Text: strings.Repeat("中", 4<<20), Details: json.RawMessage(`"` + strings.Repeat("d", 4<<20) + `"`)}}
	kept, omitted = boundItems(huge, nil, workerTranscriptBytes)
	b, _ = json.Marshal(kept)
	require.Thatf(t, omitted == 0 && len(kept) == 1 && len(b) <= workerTranscriptBytes && utf8.ValidString(kept[0].Text) &&
		kept[0].Details == nil, "huge: omitted %d size %d", omitted, len(b))
	kept, omitted = boundItems(nil, nil, 10)
	require.That(t, kept == nil && omitted == 0, kept, omitted)
}
