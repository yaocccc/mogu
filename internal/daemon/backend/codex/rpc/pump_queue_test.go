package rpc

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
	"github.com/yaocccc/mogu/internal/require"
)

func TestProtocolDisconnectPublishesQueueDecision(t *testing.T) {
	c := newClient(stdiorpc.NewPipe(nil, nil, codexConnOpts()))
	// Hold the pump off CPU until the transport has stopped. A reader
	// starting after Done must never compete with a queued notification.
	c.conn.Stop(ErrProtocol)
	select {
	case <-c.Done():
		t.Fatal("disconnect visible before the pump discarded its queue")
	default:
	}
	c.pump()
	select {
	case <-c.Done():
	default:
		t.Fatal("missing disconnect after pump exit")
	}
	_, ok := <-c.Events()
	require.That(t, !ok && c.Err() == ErrProtocol)
}

func TestClientPumpCompactsQueueAndMergesDeltas(t *testing.T) {
	c := newClient(stdiorpc.NewPipe(nil, nil, codexConnOpts()))
	c.events = make(chan Event, 1)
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
