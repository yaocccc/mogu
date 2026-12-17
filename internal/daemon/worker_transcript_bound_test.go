package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/extensions/worker"
	"github.com/yaocccc/mogu/internal/view"
)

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
			if !r.TailOnly() || len(r.View().Items) != n+1 {
				b.Fatalf("invalid replay: %v", r.Err)
			}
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
	if omitted == 0 || omitted+len(kept) != 20 || kept[len(kept)-1].ID != "t" || len(b) > workerTranscriptBytes {
		t.Fatalf("kept %d omitted %d size %d", len(kept), omitted, len(b))
	}
	huge := []view.Item{{ID: "h", Text: strings.Repeat("中", 4<<20), Details: json.RawMessage(`"` + strings.Repeat("d", 4<<20) + `"`)}}
	kept, omitted = boundItems(huge, nil, workerTranscriptBytes)
	b, _ = json.Marshal(kept)
	if omitted != 0 || len(kept) != 1 || len(b) > workerTranscriptBytes || !utf8.ValidString(kept[0].Text) || kept[0].Details != nil {
		t.Fatalf("huge: omitted %d size %d", omitted, len(b))
	}
	if kept, omitted := boundItems(nil, nil, 10); kept != nil || omitted != 0 {
		t.Fatal(kept, omitted)
	}
}
