package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func eventLoopFixture(t *testing.T, batches bool) *Client {
	t.Helper()
	c := &Client{events: make(chan Event), incoming: make(chan Event), stop: make(chan struct{}), readDone: make(chan struct{})}
	if batches {
		c.eventBatches = make(chan []Event)
		c.EventBatches() // Activate before populating the queue for boundary tests.
	}
	done := make(chan struct{})
	go func() {
		c.eventLoop()
		close(done)
	}()
	t.Cleanup(func() {
		select {
		case <-c.stop:
		default:
			close(c.stop)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("event loop did not stop")
		}
	})
	return c
}

func readEventBatch(t *testing.T, c *Client) ([]Event, bool) {
	t.Helper()
	select {
	case batch, ok := <-c.EventBatches():
		return batch, ok
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event batch")
		return nil, false
	}
}

func TestEventBatchesBoundedFIFO(t *testing.T) {
	c := eventLoopFixture(t, true)
	var want []Event
	for i := 0; i < 3*eventBatchLimit+1; i++ {
		e := Event{Data: json.RawMessage(fmt.Sprintf(`{"type":"future_event","n":%d}`, i))}
		if i == 97 {
			e.Err = errors.New("retained warning")
		}
		want = append(want, e)
		// The unbuffered incoming channel is a barrier: the previous event is
		// already in the real event loop's queue before the next is accepted.
		c.incoming <- e
	}
	terminal := errors.New("terminal fixture failure")
	c.setFailure(terminal)
	close(c.readDone)
	close(c.incoming)
	var got []Event
	largest := 0
	for {
		batch, ok := readEventBatch(t, c)
		if !ok {
			break
		}
		require.Thatf(t, len(batch) != 0 && len(batch) <= eventBatchLimit, "invalid batch length: %d", len(batch))
		largest = max(largest, len(batch))
		got = append(got, batch...)
	}
	require.Thatf(t, largest == eventBatchLimit && reflect.DeepEqual(got, want), "largest batch=%d, delivered=%d, want %d ordered events", largest, len(got), len(want))
	_, ok := <-c.Events()
	require.That(t, !ok, "batch delivery duplicated an event in Events")
	err := c.Err()
	require.Thatf(t, errors.Is(err, terminal), "lost final failure: %v", err)
}

func TestEventBatchesByteLimitAndOversizedSingleton(t *testing.T) {
	c := eventLoopFixture(t, true)
	warmup := Event{Data: json.RawMessage(`{"type":"warmup"}`)}
	want := []Event{
		{Data: json.RawMessage(strings.Repeat("a", eventBatchBytes/2))},
		{Err: errors.New(strings.Repeat("e", eventBatchBytes/2))},
		{Data: json.RawMessage("b")},
		{Data: json.RawMessage(strings.Repeat("c", eventBatchBytes+1))},
		{Data: json.RawMessage("tail")},
	}
	// The first cached prefix is a singleton. Everything following it is
	// queued before a consumer asks for a batch, so byte boundaries are exact.
	c.incoming <- warmup
	for _, e := range want {
		c.incoming <- e
	}
	close(c.incoming)
	first, ok := readEventBatch(t, c)
	require.That(t, ok && reflect.DeepEqual(first, []Event{warmup}), "warmup event changed")
	var saved [][]Event
	at := 0
	for _, count := range []int{2, 1, 1, 1} {
		batch, ok := readEventBatch(t, c)
		require.Thatf(t, ok && len(batch) == count && reflect.DeepEqual(batch, want[at:at+count]), "byte boundary at event %d: length=%d, want %d", at, len(batch), count)
		require.That(t, len(batch[0].Data) <= 0 || &batch[0].Data[0] == &want[at].Data[0], "batch copied its payload instead of only its headers")
		saved = append(saved, batch)
		at += count
	}
	_, ok = readEventBatch(t, c)
	require.That(t, !ok, "stream did not close after the tail")
	require.That(t, reflect.DeepEqual(slices.Concat(saved...), want), "subsequent queue removals mutated a previously delivered batch")
}

func TestEventBatchesDoesNotWaitToFill(t *testing.T) {
	c := eventLoopFixture(t, true)
	for i := range 2 {
		e := Event{Data: json.RawMessage(fmt.Sprint(i))}
		c.incoming <- e
		batch, ok := readEventBatch(t, c)
		require.That(t, ok && reflect.DeepEqual(batch, []Event{e}), "partial batch was not delivered while the input stayed open")
		select {
		case <-c.EventBatches():
			t.Fatal("empty queue delivered a batch or closed early")
		default:
		}
	}
}

func TestEventBatchesAndEventsUseSameQueue(t *testing.T) {
	c := eventLoopFixture(t, true)
	for i := range 4 {
		c.incoming <- Event{Data: json.RawMessage(fmt.Sprint(i))}
	}
	close(c.incoming)
	// Consumers should choose one API. Alternating here specifically verifies
	// that a single-event read invalidates the cached batch's queue prefix.
	e := <-c.Events()
	require.Thatf(t, string(e.Data) == "0", "first event = %s", e.Data)
	batch, ok := readEventBatch(t, c)
	require.Thatf(t, ok && len(batch) == 3, "remaining batch length=%d", len(batch))
	for i, e := range batch {
		require.Thatf(t, string(e.Data) == fmt.Sprint(i+1), "batch repeated or skipped event %d: %s", i+1, e.Data)
	}
	_, ok = readEventBatch(t, c)
	require.That(t, !ok, "batch stream did not close")
	_, ok = <-c.Events()
	require.That(t, !ok, "single-event stream did not close")
}

func TestEventLoopLegacyClientWithoutBatchChannel(t *testing.T) {
	c := eventLoopFixture(t, false)
	c.incoming <- Event{Data: json.RawMessage("legacy")}
	close(c.incoming)
	e := <-c.Events()
	require.That(t, string(e.Data) == "legacy", "legacy event delivery changed")
	_, ok := <-c.Events()
	require.That(t, !ok, "legacy event channel did not close")
}

func TestEventBatchesStopClosesBothOutputs(t *testing.T) {
	c := eventLoopFixture(t, true)
	c.incoming <- Event{Data: json.RawMessage("queued")}
	failure := errors.New("stopped with queued events")
	c.setFailure(failure)
	close(c.stop)
	// A ready receiver can race stop for the already accepted event, just as
	// with Events. Either way closure and the retained terminal error follow.
	for {
		if _, ok := readEventBatch(t, c); !ok {
			break
		}
	}
	_, ok := <-c.Events()
	require.That(t, !ok, "stop left the single-event output open")
	require.That(t, errors.Is(c.Err(), failure), "stop discarded the terminal diagnosis")
}
