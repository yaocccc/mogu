package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func startTailExitClient(t *testing.T, count int) *client {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-tail")
	script := `#!/usr/bin/env python3
import json, os, sys
for line in sys.stdin:
    msg = json.loads(line)
    m, i = msg.get("method", ""), msg.get("id")
    if m == "initialize":
        sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{},"close":{}}}}}) + "\n")
        sys.stdout.flush()
    elif m == "burst/exit":
        for k in range(` + strconv.Itoa(count) + `):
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
	return c
}

func newQueueClient(eventBuf int) *client {
	c := &client{
		done:     make(chan struct{}),
		discard:  make(chan struct{}),
		wake:     make(chan struct{}, 1),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
	}
	if eventBuf > 0 {
		c.events = make(chan rpcEvent, eventBuf)
	}
	return c
}

func TestClientNaturalExitDrainsTailReplyAndEvents(t *testing.T) {
	c := startTailExitClient(t, 40)
	defer c.Close()

	// Do NOT read c.Events() until after the child writes 40 tail notifications,
	// writes its final reply, exits, and is reaped.
	var res struct {
		StopReason string `json:"stopReason"`
	}
	st, afterSeq, err := c.CallSeq(t.Context(), "burst/exit", nil, &res)
	if err != nil || st != writeComplete || res.StopReason != "end_turn" || afterSeq != 40 {
		t.Fatalf("CallSeq(burst/exit): st=%v seq=%d res=%+v err=%v", st, afterSeq, res, err)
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
	c := startTailExitClient(t, 80)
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
	c := newQueueClient(1)
	pumpDone := make(chan struct{})
	go func() { defer close(pumpDone); c.pumpLoop() }()

	// Push and drain many events to exercise backing-array zeroing and compaction.
	for i := range 300 {
		frame := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"usage_update","used":` + strconv.Itoa(i) + `,"size":1000}}}`
		if err := c.handleFrame([]byte(frame)); err != nil {
			t.Fatalf("handleFrame %d: %v", i, err)
		}
		if ev := <-c.events; ev.Seq != uint64(i+1) {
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
	c2 := newQueueClient(0)
	bigFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{
			"sessionId": "s",
			"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": strings.Repeat("a", 8<<20)}},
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
	for range 3 {
		_ = c2.dequeueLocked()
	}
	remBytes := c2.queueBytes
	zeroed := backing[0].Params == nil && backing[1].Params == nil && backing[2].Params == nil
	c2.mu.Unlock()
	if remBytes != 0 || !zeroed {
		t.Fatalf("dequeue did not release budget or zero slots: remBytes=%d zeroed=%v", remBytes, zeroed)
	}
}

func TestPermissionAsyncRaces(t *testing.T) {
	permFrame := func(reqID, toolID string) []byte {
		b, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"method":  "session/request_permission",
			"params": map[string]any{
				"sessionId": "sess-race",
				"toolCall": map[string]any{
					"toolCallId": toolID,
					"title":      "Run command",
					"kind":       "execute",
				},
				"options": []map[string]string{
					{"optionId": "opt-allow-once", "name": "Allow once", "kind": "allow_once"},
					{"optionId": "opt-reject-once", "name": "Reject once", "kind": "reject_once"},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	setup := func(t *testing.T) (*client, *binding, *bufio.Scanner, func()) {
		t.Helper()
		inR, inW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		c := newQueueClient(0)
		c.in = inW
		c.gate = make(chan struct{}, 1)
		c.gate <- struct{}{}
		rawSess := json.RawMessage(`{"configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high","name":"High"}]}]}`)
		b := newBinding(nil, c, driver.Source{Epoch: 1}, "sess-race", rawSess, 0)
		cleanup := func() {
			close(b.closingCh)
			c.stop(errClientClosed)
			_ = inW.Close()
			_ = inR.Close()
			b.turnWG.Wait()
		}
		return c, b, bufio.NewScanner(inR), cleanup
	}

	readWire := func(t *testing.T, sc *bufio.Scanner) map[string]any {
		t.Helper()
		if !sc.Scan() {
			t.Fatalf("expected wire message, err=%v", sc.Err())
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal wire message: %v", err)
		}
		return m
	}

	// Scene A: permission arrives BEFORE session/prompt is written (e.g. during
	// set_config_option without blocking) and is processed AFTER prompt starts.
	// It must be cancelled, never attributed to the new prompt.
	t.Run("SceneA_PrePromptQueuedBeforePromptWrite", func(t *testing.T) {
		c, b, sc, cleanup := setup(t)
		defer cleanup()

		if err := c.handleFrame(permFrame("srv-pre", "perm-pre")); err != nil {
			t.Fatalf("handleFrame(pre): %v", err)
		}
		sub, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-a", Text: "hello"}, nil)
		if err != nil || sub.State != driver.RequestPending {
			t.Fatalf("StartRequest: state=%v err=%v", sub.State, err)
		}
		promptMsg := readWire(t, sc)
		if promptMsg["method"] != "session/prompt" {
			t.Fatalf("expected session/prompt, got %v", promptMsg)
		}

		// Now process the earlier queued permission event.
		c.mu.Lock()
		ev := c.dequeueLocked()
		c.mu.Unlock()
		b.handleRPCEvent(ev)

		select {
		case got := <-b.Events():
			t.Fatalf("pre-prompt permission emitted event for active prompt: %+v", got)
		default:
		}
		reply := readWire(t, sc)
		oc := reply["result"].(map[string]any)["outcome"].(map[string]any)["outcome"]
		if reply["id"] != "srv-pre" || oc != "cancelled" {
			t.Fatalf("expected cancelled reply for srv-pre, got %v", reply)
		}
	})

	// Scene B: session/prompt returns end_turn on the wire, followed immediately
	// by a late permission request BEFORE observeRequest has updated binding state.
	// The late request must be cancelled, never emitted or auto-approved.
	t.Run("SceneB_PostEndBeforeObserveRequest", func(t *testing.T) {
		c, b, sc, cleanup := setup(t)
		defer cleanup()

		sub, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-b", Text: "hello"}, nil)
		if err != nil || sub.State != driver.RequestPending {
			t.Fatalf("StartRequest: state=%v err=%v", sub.State, err)
		}
		promptMsg := readWire(t, sc)
		promptID := uint64(promptMsg["id"].(float64))

		// Intercept pending[promptID] so observeRequest stays blocked on respCh
		// while readLoop (handleFrame) processes end_turn followed by late perm.
		c.mu.Lock()
		origCh := c.pending[promptID]
		intercept := make(chan rpcResponse, 1)
		c.pending[promptID] = intercept
		c.mu.Unlock()

		endFrame := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(promptID, 10) + `,"result":{"stopReason":"end_turn"}}`
		if err := c.handleFrame([]byte(endFrame)); err != nil {
			t.Fatalf("handleFrame(end_turn): %v", err)
		}
		endResp := <-intercept

		if err := c.handleFrame(permFrame("srv-late", "perm-late")); err != nil {
			t.Fatalf("handleFrame(late): %v", err)
		}
		c.mu.Lock()
		ev := c.dequeueLocked()
		c.mu.Unlock()
		b.handleRPCEvent(ev)

		// Unblock observeRequest so turnWG exits cleanly.
		origCh <- endResp
		<-sub.Done

		select {
		case got := <-b.Events():
			t.Fatalf("post-end permission emitted event before observeRequest settled: %+v", got)
		default:
		}
		reply := readWire(t, sc)
		oc := reply["result"].(map[string]any)["outcome"].(map[string]any)["outcome"]
		if reply["id"] != "srv-late" || oc != "cancelled" {
			t.Fatalf("expected cancelled reply for srv-late, got %v", reply)
		}
	})

	// Scene C: a stale permission queued after op-1 ended must never attach to op-2,
	// while a fresh permission arriving after op-2 starts is approved normally.
	t.Run("SceneC_OldQueuedPermissionCannotAttachToNextTurn", func(t *testing.T) {
		c, b, sc, cleanup := setup(t)
		defer cleanup()

		sub1, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-1", Text: "first"}, nil)
		if err != nil || sub1.State != driver.RequestPending {
			t.Fatalf("StartRequest(op-1): state=%v err=%v", sub1.State, err)
		}
		p1 := readWire(t, sc)
		p1ID := uint64(p1["id"].(float64))
		end1 := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(p1ID, 10) + `,"result":{"stopReason":"end_turn"}}`
		if err := c.handleFrame([]byte(end1)); err != nil {
			t.Fatalf("handleFrame(end1): %v", err)
		}
		<-sub1.Done

		// Queue stale permission before op-2 is written, without processing yet.
		if err := c.handleFrame(permFrame("srv-stale", "perm-stale")); err != nil {
			t.Fatalf("handleFrame(stale): %v", err)
		}
		sub2, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-2", Text: "second"}, nil)
		if err != nil || sub2.State != driver.RequestPending {
			t.Fatalf("StartRequest(op-2): state=%v err=%v", sub2.State, err)
		}
		p2 := readWire(t, sc)
		p2ID := uint64(p2["id"].(float64))

		// Deliver the earlier queued permission: must be cancelled, never attached to op-2.
		c.mu.Lock()
		staleEv := c.dequeueLocked()
		c.mu.Unlock()
		b.handleRPCEvent(staleEv)
		select {
		case got := <-b.Events():
			t.Fatalf("stale permission attached to op-2: %+v", got)
		default:
		}
		staleReply := readWire(t, sc)
		staleOC := staleReply["result"].(map[string]any)["outcome"].(map[string]any)["outcome"]
		if staleReply["id"] != "srv-stale" || staleOC != "cancelled" {
			t.Fatalf("expected cancelled reply for srv-stale, got %v", staleReply)
		}

		// A fresh permission arriving after op-2's prompt write must succeed normally.
		if err := c.handleFrame(permFrame("srv-op2", "perm-op2")); err != nil {
			t.Fatalf("handleFrame(op2): %v", err)
		}
		c.mu.Lock()
		op2Ev := c.dequeueLocked()
		c.mu.Unlock()
		b.handleRPCEvent(op2Ev)
		got := <-b.Events()
		if got.Kind != driver.ApprovalRequested || got.OperationID != "op-2" || got.Dialog == nil || !got.Dialog.CanApproveOnce {
			t.Fatalf("expected active op-2 approval, got %+v", got)
		}
		if err := b.Answer(context.Background(), driver.Answer{
			Source:      b.Source(),
			ID:          got.Dialog.ID,
			OperationID: got.OperationID,
			ItemID:      got.ItemID,
			ApproveOnce: true,
		}); err != nil {
			t.Fatalf("Answer(op-2): %v", err)
		}
		op2Reply := readWire(t, sc)
		oc := op2Reply["result"].(map[string]any)["outcome"].(map[string]any)
		if op2Reply["id"] != "srv-op2" || oc["outcome"] != "selected" || oc["optionId"] != "opt-allow-once" {
			t.Fatalf("unexpected op-2 approval reply: %v", op2Reply)
		}

		end2 := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(p2ID, 10) + `,"result":{"stopReason":"end_turn"}}`
		if err := c.handleFrame([]byte(end2)); err != nil {
			t.Fatalf("handleFrame(end2): %v", err)
		}
		<-sub2.Done
	})
}
