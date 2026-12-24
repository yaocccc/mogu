package agy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClientNaturalExitDrainsTailReplyAndEvents(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-tail")
	script := `#!/usr/bin/env python3
import json, os, sys
for line in sys.stdin:
    msg = json.loads(line)
    m = msg.get("method", "")
    i = msg.get("id")
    if m == "initialize":
        sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{},"close":{}}}}}) + "\n")
        sys.stdout.flush()
    elif m == "tail/exit":
        for k in range(40):
            sys.stdout.write(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":f"chunk-{k}"}}}}) + "\n")
        sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":i,"result":{"stopReason":"end_turn"}}) + "\n")
        sys.stdout.flush()
        os._exit(0)
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := startClient(t.Context(), clientConfig{Bin: bin, Dir: dir})
	if err != nil {
		t.Fatalf("startClient: %v", err)
	}
	defer c.Close()

	// Do NOT read c.Events() until after the child writes 40 tail notifications,
	// writes its final reply, exits, and is reaped.
	var res struct {
		StopReason string `json:"stopReason"`
	}
	st, afterSeq, err := c.CallSeq(t.Context(), "tail/exit", nil, &res)
	if err != nil || st != writeComplete || res.StopReason != "end_turn" || afterSeq != 40 {
		t.Fatalf("CallSeq(tail/exit): st=%v seq=%d res=%+v err=%v", st, afterSeq, res, err)
	}
	select {
	case <-c.reaped:
	case <-time.After(4 * time.Second):
		t.Fatal("child process was not reaped promptly while tail events were pending")
	}

	got := 0
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				if got != 40 {
					t.Fatalf("lost tail events on natural exit: got %d want 40", got)
				}
				return
			}
			got++
			if ev.Seq != uint64(got) {
				t.Fatalf("tail event seq = %d want %d", ev.Seq, got)
			}
		case <-deadline:
			t.Fatalf("timed out draining tail events: got %d", got)
		}
	}
}

func TestClientExplicitCloseDiscardsUnreadTail(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-discard")
	script := `#!/usr/bin/env python3
import json, os, sys
for line in sys.stdin:
    msg = json.loads(line)
    m = msg.get("method", "")
    i = msg.get("id")
    if m == "initialize":
        sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1}}) + "\n")
        sys.stdout.flush()
    elif m == "burst/exit":
        for k in range(80):
            sys.stdout.write(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"usage_update","used":k,"size":100}}}) + "\n")
        sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":i,"result":{"ok":True}}) + "\n")
        sys.stdout.flush()
        os._exit(0)
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := startClient(t.Context(), clientConfig{Bin: bin, Dir: dir})
	if err != nil {
		t.Fatalf("startClient: %v", err)
	}
	if _, err := c.Call(t.Context(), "burst/exit", nil, nil); err != nil {
		t.Fatalf("Call(burst/exit): %v", err)
	}
	select {
	case <-c.reaped:
	case <-time.After(4 * time.Second):
		t.Fatal("child was not reaped")
	}
	// Explicit Close must not block even though c.Events() was never drained.
	done := make(chan error, 1)
	go func() { done <- c.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close deadlocked with unread tail events")
	}
}

func TestClientQueueCompactionAndByteBudget(t *testing.T) {
	c := &client{
		events:   make(chan rpcEvent, 1),
		done:     make(chan struct{}),
		discard:  make(chan struct{}),
		wake:     make(chan struct{}, 1),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
	}
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		c.pumpLoop()
	}()

	// Push and drain many events to exercise backing-array zeroing and compaction.
	for i := range 300 {
		frame := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"usage_update","used":` + strconv.Itoa(i) + `,"size":1000}}}`
		if err := c.handleFrame([]byte(frame)); err != nil {
			t.Fatalf("handleFrame %d: %v", i, err)
		}
		ev := <-c.events
		if ev.Seq != uint64(i+1) {
			t.Fatalf("seq=%d want %d", ev.Seq, i+1)
		}
	}
	c.mu.Lock()
	qLen, qHead, qBytes, qCap := len(c.queue), c.queueHead, c.queueBytes, cap(c.queue)
	c.mu.Unlock()
	if qLen != 0 || qHead != 0 || qBytes != 0 || qCap > 64 {
		t.Fatalf("queue did not reset cleanly: len=%d head=%d bytes=%d cap=%d", qLen, qHead, qBytes, qCap)
	}
	close(c.discard)
	<-pumpDone

	// Verify maxEventBytes (32 MiB) enforcement independently of maxQueue (256).
	c2 := &client{
		done:     make(chan struct{}),
		discard:  make(chan struct{}),
		wake:     make(chan struct{}, 1),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
	}
	bigText := strings.Repeat("a", 8<<20)
	bigFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": "s",
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]string{"type": "text", "text": bigText},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Three ~8 MiB events fit under 32 MiB; the fourth exceeds maxEventBytes.
	for i := range 3 {
		if err := c2.handleFrame(bigFrame); err != nil {
			t.Fatalf("frame %d unexpectedly failed: %v", i, err)
		}
	}
	if err := c2.handleFrame(bigFrame); !errors.Is(err, errLimit) {
		t.Fatalf("expected errLimit exceeding maxEventBytes, got %v", err)
	}
	// Dequeueing frees the byte budget and zeroes backing-array slots.
	c2.mu.Lock()
	backing := c2.queue[:cap(c2.queue)]
	_ = c2.dequeueLocked()
	_ = c2.dequeueLocked()
	_ = c2.dequeueLocked()
	remBytes := c2.queueBytes
	zeroed := backing[0].Params == nil && backing[1].Params == nil && backing[2].Params == nil
	c2.mu.Unlock()
	if remBytes != 0 || !zeroed {
		t.Fatalf("dequeue did not release budget or zero slots: remBytes=%d zeroed=%v", remBytes, zeroed)
	}
}
