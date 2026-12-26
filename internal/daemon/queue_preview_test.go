package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestQueuedPreviewsOnlyExposeWaitingExcerpts(t *testing.T) {
	t.Parallel()
	h := newHandle(&Server{}, "", "")
	long := strings.Repeat("排", 256)
	enqueueInputs(t, &h.routes.queue,
		&routeInput{op: catalog.Operation{ID: "one"}, v: proto.SubmitParams{Text: long + "tail", Images: []view.Image{{Data: "attachment"}}}},
		&routeInput{op: catalog.Operation{ID: "two"}, v: proto.SubmitParams{Text: "second"}},
	)
	before := h.meta().QueuedPreviews
	h.snapshot.Meta.QueuedPreviews = before
	require.Thatf(t, before["one"].Text == long+"…" && before["one"].ImageCount == 1 && before["two"].Text == "second", "bad previews: %+v", before)
	data, err := json.Marshal(proto.SessionMeta{QueuedPreviews: before})
	require.That(t, err == nil && !strings.Contains(string(data), "attachment") && !strings.Contains(string(data), "tail"), "metadata included more than the preview", err)
	h.routes.sending = popQueuedInput(&h.routes.queue)
	require.That(t, len(h.meta().QueuedPreviews) == 1 && len(before) == 2 && h.routes.sending.v.Text == long+"tail", "dispatch changed the old view or the original input")
	popQueuedInput(&h.routes.queue)
	require.That(t, h.meta().QueuedPreviews == nil, "retained preview after dispatch")
	// Queue size alone cannot identify an unchanged queue.
	enqueueInputs(t, &h.routes.queue,
		&routeInput{op: catalog.Operation{ID: "two"}, v: proto.SubmitParams{Text: "second"}},
		&routeInput{op: catalog.Operation{ID: "three"}, v: proto.SubmitParams{Text: "third"}},
	)
	next := h.meta().QueuedPreviews
	require.That(t, len(next) == 2 && next["three"].Text == "third" && before["one"].Text == long+"…", "stale queue membership or overwritten snapshot", next)
}
