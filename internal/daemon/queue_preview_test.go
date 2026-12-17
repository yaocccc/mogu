package daemon

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func BenchmarkPublishWithQueuedInputs(b *testing.B) {
	for _, n := range []int{0, 1, maxQueuedInputs} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			h := newHandle(&Server{}, "", "/fixture")
			for i := range n {
				h.routes.queue = append(h.routes.queue, &routeInput{
					op: catalog.Operation{ID: strconv.Itoa(i)},
					v:  proto.SubmitParams{Text: strings.Repeat("waiting 排队 ", 64)},
				})
			}
			h.publish()
			b.ReportAllocs()
			for b.Loop() {
				h.publish()
			}
		})
	}
}

func TestQueuedPreviewsOnlyExposeWaitingExcerpts(t *testing.T) {
	h := &handle{s: &Server{}}
	long := strings.Repeat("排", 256)
	h.routes.queue = []*routeInput{
		{op: catalog.Operation{ID: "one"}, v: proto.SubmitParams{Text: long + "tail", Images: []view.Image{{Data: "attachment"}}}},
		{op: catalog.Operation{ID: "two"}, v: proto.SubmitParams{Text: "second"}},
	}
	before := h.queuedPreviews()
	h.snapshot.Meta.QueuedPreviews = before
	if before["one"].Text != long+"…" || before["one"].ImageCount != 1 || before["two"].Text != "second" {
		t.Fatalf("bad previews: %+v", before)
	}
	data, err := json.Marshal(proto.SessionMeta{QueuedPreviews: before})
	if err != nil || strings.Contains(string(data), "attachment") || strings.Contains(string(data), "tail") {
		t.Fatal("metadata included more than the preview", err)
	}
	h.routes.sending = h.popRoute(0)
	if len(h.queuedPreviews()) != 1 || len(before) != 2 || h.routes.sending.v.Text != long+"tail" {
		t.Fatal("dispatch changed the old view or the original input")
	}
	h.popRoute(0)
	if h.queuedPreviews() != nil {
		t.Fatal("retained preview after dequeue")
	}
	// Queue size alone cannot identify an unchanged queue.
	h.routes.queue = []*routeInput{
		{op: catalog.Operation{ID: "two"}, v: proto.SubmitParams{Text: "second"}},
		{op: catalog.Operation{ID: "three"}, v: proto.SubmitParams{Text: "third"}},
	}
	if next := h.queuedPreviews(); len(next) != 2 || next["three"].Text != "third" || before["one"].Text != long+"…" {
		t.Fatal("stale queue membership or overwritten snapshot", next)
	}
}
