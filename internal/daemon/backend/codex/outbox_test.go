package codex

import (
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBindingOutboxCompactionAndCoalescing(t *testing.T) {
	t.Parallel()
	b := &binding{
		events: make(chan driver.Event, 1),
	}
	// Occupy the single channel slot so subsequent enqueues buffer in outbox.
	require.That(t, b.enqueue(driver.Event{Kind: driver.TurnStarted, TurnID: "t1"}, false))
	require.That(t, len(b.events) == 1 && b.outboxLen() == 0)

	// Enqueue sustained sliding window of items and pop from the front so
	// outHead advances across many cycles without growing backing cap unboundedly.
	for i := range 500 {
		ev := driver.Event{Kind: driver.MessageUpdated, TurnID: "t1", ItemID: "item-" + strconv.Itoa(i), Text: "v"}
		require.That(t, b.enqueue(ev, false))
		if b.outboxLen() >= 4 {
			want := "item-" + strconv.Itoa(i-3)
			got := b.outbox[b.outHead]
			require.That(t, got.ItemID == want, got.ItemID, want)
			b.popOutbox()
		}
	}
	require.That(t, cap(b.outbox) <= 16, "outbox backing capacity grew unexpectedly:", cap(b.outbox))

	// Delta coalescing still merges onto the latest queued item in-place.
	require.That(t, b.enqueue(driver.Event{Kind: driver.MessageUpdated, TurnID: "t1", ItemID: "tail", Text: "a"}, true))
	beforeLen := b.outboxLen()
	beforeSeq := b.outbox[len(b.outbox)-1].Seq
	require.That(t, b.enqueue(driver.Event{Kind: driver.MessageUpdated, TurnID: "t1", ItemID: "tail", Text: "ab"}, true))
	require.That(t, b.outboxLen() == beforeLen && b.outbox[len(b.outbox)-1].Text == "ab" && b.outbox[len(b.outbox)-1].Seq == beforeSeq)

	// Drain remaining entries and verify slice resets to zero length/head.
	for b.outboxLen() > 0 {
		b.popOutbox()
	}
	require.That(t, b.outHead == 0 && len(b.outbox) == 0)
}
