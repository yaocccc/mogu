//go:build unix

package rpc

import (
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestServerAndClientIDSpaces(t *testing.T) {
	t.Parallel()
	p := sandbox(t)
	p.config(t, `{"requests":["file"],"serverID":3}`)
	p.open(t)                                                             // initialize: 1
	th := p.call(t, "thread/start", nil)["thread"].(map[string]any)["id"] // 2
	written := make(chan struct{})
	reply := make(chan error, 1)
	go func() {
		_, err := p.c.CallWritten(t.Context(), "fixture/hold", map[string]string{"ticket": "held"}, nil, written)
		reply <- err
	}() // 3
	<-written
	params := map[string]any{"threadId": th, "input": []map[string]string{{"type": "text", "text": "test"}}}
	p.call(t, "turn/start", params)
	r := p.event(t, "item/fileChange/requestApproval").Request
	require.That(t, r != nil && string(r.ID()) == "3", "missing native request ID")
	require.NoError(t, r.Reject(t.Context(), -32601))
	p.event(t, "serverRequest/resolved")
	require.That(t, len(reply) == 0, "server request consumed held client reply")
	p.call(t, "fixture/release", nil)
	require.NoError(t, <-reply)
	// Same server reuses its old request ID. Do not grant or display it as a
	// different action. Depending on ordering, the turn ACK may already be read.
	_, _ = p.c.Call(t.Context(), "turn/start", params, nil)
	select {
	case <-p.c.Done():
		require.That(t, errors.Is(p.c.Err(), ErrProtocol), p.c.Err())
	case <-time.After(3 * time.Second):
		t.Fatal("accepted reused request token")
	}
}
