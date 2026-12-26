package rpc

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
	"github.com/yaocccc/mogu/internal/require"
)

func TestClientPumpCompactsQueueAndMergesDeltas(t *testing.T) {
	t.Parallel()
	c := &Client{
		conn:     stdiorpc.NewPipe(nil, nil, codexConnOpts()),
		events:   make(chan Event, 1),
		incoming: make(chan Event),
	}
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		c.pump()
	}()

	// Push alternating non-delta events and back-to-back deltas through a sliding
	// window to exercise compaction and tail merging together.
	const rounds = 300
	for i := range rounds {
		c.incoming <- Event{Method: "item/started", Params: json.RawMessage(`{"item":{"id":"` + strconv.Itoa(i) + `"}}`)}
		got := <-c.events
		require.That(t, got.Method == "item/started")
	}

	// Queue two mergeable deltas while consumer does not read immediately, then close cleanly.
	c.incoming <- Event{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"m","delta":"hello "}`)}
	c.incoming <- Event{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"m","delta":"world"}`)}
	c.incoming <- Event{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"t","turnId":"u","itemId":"m","delta":"!"}`)}
	c.conn.Stop(ErrClosed)

	var combined string
	for ev := range c.events {
		var p struct{ Delta string }
		require.NoError(t, json.Unmarshal(ev.Params, &p))
		combined += p.Delta
	}
	<-pumpDone
	require.That(t, combined == "hello world!", combined)
}
