//go:build unix

package rpc

import (
	"errors"
	"testing"
	"time"
)

func TestServerAndClientIDSpaces(t *testing.T) {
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
	if r == nil || string(r.ID()) != "3" {
		t.Fatal("missing native request ID")
	}
	if err := r.Reject(t.Context(), -32601); err != nil {
		t.Fatal(err)
	}
	p.event(t, "serverRequest/resolved")
	select {
	case <-reply:
		t.Fatal("server request consumed held client reply")
	default:
	}
	p.call(t, "fixture/release", nil)
	if err := <-reply; err != nil {
		t.Fatal(err)
	}
	// Same server reuses its old request ID. Do not grant or display it as a
	// different action. Depending on ordering, the turn ACK may already be read.
	_, _ = p.c.Call(t.Context(), "turn/start", params, nil)
	select {
	case <-p.c.Done():
		if !errors.Is(p.c.Err(), ErrProtocol) {
			t.Fatal(p.c.Err())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("accepted reused request token")
	}
}
