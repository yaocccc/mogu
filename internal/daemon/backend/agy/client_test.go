package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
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
	if err := c.initialize(t.Context()); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	return c
}

func newQueueClient(eventBuf int) *client {
	return newPipeClient(nil, nil, eventBuf)
}

func newPipeClient(in, out *os.File, eventBuf int) *client {
	c := &client{
		wake:     make(chan struct{}, 1),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
	}
	c.conn = stdiorpc.NewPipe(in, out, c.connOpts())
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
	case <-c.conn.Reaped():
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
	case <-c.conn.Reaped():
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
	qLen, qBytes, qCap := c.queue.Len(), c.queue.Bytes(), c.queue.Cap()
	c.mu.Unlock()
	if qLen != 0 || qBytes != 0 || qCap > 64 {
		t.Fatalf("queue did not reset cleanly: len=%d bytes=%d cap=%d", qLen, qBytes, qCap)
	}
	c.conn.CloseDiscard()
	<-pumpDone

	// No pump runs on c2. Charge a synthetic entry so three real updates
	// fill the 32 MiB params budget exactly, well below the count limit.
	c2 := newQueueClient(0)
	const params = `{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"a"}}}`
	const prefix = `{"jsonrpc":"2.0","method":"session/update","params":`
	const seed = 32<<20 - 3*len(params)
	c2.queue.Push(rpcEvent{}, seed)
	frame := []byte(prefix + params + "}")
	for i := range 2 {
		if err := c2.handleFrame(frame); err != nil {
			t.Fatalf("frame %d unexpectedly failed: %v", i, err)
		}
	}
	larger := strings.Replace(params, `"a"`, `"aa"`, 1)
	if err := c2.handleFrame([]byte(prefix + larger + "}")); !errors.Is(err, errLimit) {
		t.Fatalf("expected errLimit one byte over budget, got %v", err)
	}
	if err := c2.handleFrame(frame); err != nil {
		t.Fatalf("frame at exact budget: %v", err)
	}
	if c2.queue.Bytes() != maxEventBytes || c2.queue.Len() != 4 {
		t.Fatalf("at limit: bytes=%d len=%d", c2.queue.Bytes(), c2.queue.Len())
	}

	c2.mu.Lock()
	c2.queue.Pop(seed, 64) // Only the synthetic entry lacks actual params.
	for range 3 {
		_ = c2.dequeueLocked()
	}
	remBytes := c2.queue.Bytes()
	remLen := c2.queue.Len()
	c2.mu.Unlock()
	if remBytes != 0 || remLen != 0 {
		t.Fatalf("dequeue did not release budget: remBytes=%d remLen=%d", remBytes, remLen)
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
		c := newPipeClient(inW, nil, 0)
		rawSess := json.RawMessage(`{"configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high","name":"High"}]}]}`)
		b := newBinding(nil, c, driver.Source{Epoch: 1}, "sess-race")
		b.config.applySessionResult(rawSess, 0)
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
	type wireRes struct {
		msg map[string]any
		err error
	}
	readWireAsync := func(sc *bufio.Scanner) <-chan wireRes {
		ch := make(chan wireRes, 1)
		go func() {
			if !sc.Scan() {
				ch <- wireRes{err: sc.Err()}
				return
			}
			var m map[string]any
			err := json.Unmarshal(sc.Bytes(), &m)
			ch <- wireRes{msg: m, err: err}
		}()
		return ch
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

	// Cross-turn large-frame decode race: turn 1 finishes with end_turn, native
	// sends a 2 MiB late permission whose complete frame has already been read
	// from stdout and is mid-JSON-decode when turn 2 writes session/prompt.
	// The late frame must be cancelled, never attributed to turn 2.
	t.Run("CrossTurnLargeLatePermissionDuringDecode", func(t *testing.T) {
		inR, inW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		outR, outW, err := os.Pipe()
		if err != nil {
			_ = inR.Close()
			_ = inW.Close()
			t.Fatal(err)
		}
		c := newPipeClient(inW, outR, 32)
		c.wg.Go(c.readLoop)
		c.wg.Go(c.pumpLoop)

		rawSess := json.RawMessage(`{"configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high","name":"High"}]}]}`)
		b := newBinding(nil, c, driver.Source{Epoch: 1}, "sess-race")
		b.config.applySessionResult(rawSess, 0)
		b.start("")
		defer func() {
			close(b.closingCh)
			_ = outW.Close()
			c.stop(errClientClosed)
			c.wg.Wait()
			_ = inR.Close()
			<-b.pumpDone
			b.turnWG.Wait()
		}()
		// Drain IdentityReady.
		<-b.Events()

		sc := bufio.NewScanner(inR)

		// Turn 1: start and immediately complete with end_turn.
		sub1, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-old", Text: "review-old"}, nil)
		if err != nil || sub1.State != driver.RequestPending {
			t.Fatalf("StartRequest(op-old): state=%v err=%v", sub1.State, err)
		}
		p1 := readWire(t, sc)
		p1ID := uint64(p1["id"].(float64))
		end1 := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(p1ID, 10) + `,"result":{"stopReason":"end_turn"}}` + "\n"
		if _, err := outW.Write([]byte(end1)); err != nil {
			t.Fatal(err)
		}
		<-sub1.Done

		// Emit a 2 MiB late permission frame. Writing 2 MiB to a 64 KiB pipe
		// blocks until readLoop has drained nearly the entire frame into Scanner.
		largePerm, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "srv-old-large",
			"method":  "session/request_permission",
			"params": map[string]any{
				"sessionId": "sess-race",
				"toolCall": map[string]any{
					"toolCallId": "review-old-perm",
					"title":      "Late large command",
					"kind":       "execute",
					"rawInput":   map[string]string{"payload": strings.Repeat("x", 2<<20)},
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
		largePerm = append(largePerm, '\n')
		prevFrame := c.frameSeqNow()
		if _, err := outW.Write(largePerm); err != nil {
			t.Fatal(err)
		}
		// Wait for readLoop to finish framing the 2 MiB line and stamp frameSeq
		// before starting turn 2; frameSeq advances ahead of UTF-8/JSON decode,
		// so StartRequest still races mid-decode without flaking on the window
		// between kernel pipe drain and readLoop returning from syscall.Read.
		deadline := time.Now().Add(5 * time.Second)
		for c.frameSeqNow() <= prevFrame {
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for frameSeq advance")
			}
			runtime.Gosched()
		}

		// Start turn 2 immediately once the 2 MiB frame is stamped (while
		// readLoop is mid-JSON-decode).
		sub2, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-new", Text: "review-new"}, nil)
		if err != nil || sub2.State != driver.RequestPending {
			t.Fatalf("StartRequest(op-new): state=%v err=%v", sub2.State, err)
		}
		p2 := readWire(t, sc)
		if p2["method"] != "session/prompt" {
			t.Fatalf("expected session/prompt for op-new, got %v", p2)
		}
		p2ID := uint64(p2["id"].(float64))

		// Wait for the late frame to be replied to on the wire.
		replyCh := readWireAsync(sc)
		var reply map[string]any
		select {
		case res := <-replyCh:
			if res.err != nil || res.msg == nil {
				t.Fatalf("readWire(srv-old-large): err=%v msg=%v", res.err, res.msg)
			}
			reply = res.msg
		case ev := <-b.Events():
			t.Fatalf("late 2 MiB permission misattributed to op-new: %+v", ev)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for cancelled reply to late 2 MiB permission")
		}
		oc := reply["result"].(map[string]any)["outcome"].(map[string]any)["outcome"]
		if reply["id"] != "srv-old-large" || oc != "cancelled" {
			t.Fatalf("expected cancelled reply for srv-old-large, got %v", reply)
		}

		// A fresh permission emitted AFTER turn 2 started must still work normally.
		if _, err := outW.Write(append(permFrame("srv-new-ok", "review-new-perm"), '\n')); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-b.Events():
			if ev.Kind != driver.ApprovalRequested || ev.OperationID != "op-new" || ev.Dialog == nil || !ev.Dialog.CanApproveOnce {
				t.Fatalf("expected active ApprovalRequested for op-new, got %+v", ev)
			}
			if err := b.Answer(context.Background(), driver.Answer{
				Source:      b.Source(),
				ID:          ev.Dialog.ID,
				OperationID: ev.OperationID,
				ItemID:      ev.ItemID,
				ApproveOnce: true,
			}); err != nil {
				t.Fatalf("Answer(op-new): %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for op-new ApprovalRequested")
		}
		newReply := readWire(t, sc)
		newOC := newReply["result"].(map[string]any)["outcome"].(map[string]any)
		if newReply["id"] != "srv-new-ok" || newOC["outcome"] != "selected" || newOC["optionId"] != "opt-allow-once" {
			t.Fatalf("expected selected:opt-allow-once for srv-new-ok, got %v", newReply)
		}

		end2 := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(p2ID, 10) + `,"result":{"stopReason":"end_turn"}}` + "\n"
		if _, err := outW.Write([]byte(end2)); err != nil {
			t.Fatal(err)
		}
		<-sub2.Done
	})

	for _, target := range []string{"first", "second"} {
		t.Run("TargetEndsBeforeStopGate/"+target, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, sc, cleanup := setup(t)
				defer cleanup()
				start := func(op, intent string) (driver.RequestSubmission, string) {
					t.Helper()
					sub, err := b.StartRequest(t.Context(), driver.Input{OperationID: op, Intent: intent, Text: op}, nil)
					if err != nil || sub.State != driver.RequestPending {
						t.Fatalf("start %s: state=%v err=%v", op, sub.State, err)
					}
					msg := readWire(t, sc)
					if msg["method"] != "session/prompt" {
						t.Fatalf("expected prompt for %s, got %v", op, msg)
					}
					return sub, strconv.FormatUint(uint64(msg["id"].(float64)), 10)
				}
				sub, id := start("first", "next")
				second, secondID := start("second", "steer")
				var approval driver.Event
				if target == "second" {
					sub, id = second, secondID
					if err := c.handleFrame(permFrame("srv-first", "first-tool")); err != nil {
						t.Fatal(err)
					}
					c.mu.Lock()
					ev := c.dequeueLocked()
					c.mu.Unlock()
					b.handleRPCEvent(ev)
					approval = <-b.Events()
					if approval.Kind != driver.ApprovalRequested || approval.OperationID != "first" {
						t.Fatalf("expected first prompt's approval, got %+v", approval)
					}
				}

				c.conn.AcquireGate()
				stopped := make(chan error, 1)
				go func() { stopped <- b.StopOperation(t.Context(), target, "") }()
				synctest.Wait() // Stop is blocked at the native write gate.
				if err := c.handleFrame([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{"stopReason":"end_turn"}}`)); err != nil {
					t.Fatal(err)
				}
				<-sub.Done
				c.conn.ReleaseGate()
				if err := <-stopped; !errors.Is(err, driver.ErrBusy) {
					t.Fatalf("expected stale stop for %s, got %v", target, err)
				}
				if target == "second" {
					if err := b.Answer(t.Context(), driver.Answer{Source: b.Source(), OperationID: "first", ID: approval.Dialog.ID, ItemID: approval.ItemID, ApproveOnce: true}); err != nil {
						t.Fatalf("surviving approval: %v", err)
					}
					if msg := readWire(t, sc); msg["id"] != "srv-first" {
						t.Fatalf("expected permission reply without cancel, got %v", msg)
					}
				}
				start("third", "steer") // No stale cancel ahead of the next prompt.
			})
		})
	}

	// Stop retry regression: if the first stop fails while waiting on the write
	// gate, approvals must stay blocked immediately, and a subsequent explicit
	// stop on the still-active turn must still write session/cancel once.
	t.Run("StopRetryAfterWriteGateTimeout", func(t *testing.T) {
		c, b, sc, cleanup := setup(t)
		defer cleanup()

		sub1, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-stop", Text: "hold"}, nil)
		if err != nil || sub1.State != driver.RequestPending {
			t.Fatalf("StartRequest(op-stop): state=%v err=%v", sub1.State, err)
		}
		p1 := readWire(t, sc)
		p1ID := uint64(p1["id"].(float64))

		// Occupy write gate so the first StopOperation times out before writing.
		c.conn.AcquireGate()
		shortCtx, cancelShort := context.WithTimeout(context.Background(), 20*time.Millisecond)
		err1 := b.StopOperation(shortCtx, "op-stop", "")
		cancelShort()
		if !errors.Is(err1, context.DeadlineExceeded) {
			c.conn.ReleaseGate()
			t.Fatalf("expected first StopOperation to time out on write gate, got %v", err1)
		}
		c.conn.ReleaseGate()

		// Even before session/cancel is written, new permissions for op-stop
		// must already be blocked (cancelled immediately, never emitted).
		if err := c.handleFrame(permFrame("srv-during-stop", "perm-during-stop")); err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		ev := c.dequeueLocked()
		c.mu.Unlock()
		b.handleRPCEvent(ev)
		select {
		case got := <-b.Events():
			t.Fatalf("permission emitted after stop started: %+v", got)
		default:
		}
		permReply := readWire(t, sc)
		if permReply["id"] != "srv-during-stop" || permReply["result"].(map[string]any)["outcome"].(map[string]any)["outcome"] != "cancelled" {
			t.Fatalf("expected cancelled reply for srv-during-stop, got %v", permReply)
		}

		// User explicitly retries StopOperation: MUST now write session/cancel once.
		if err := b.StopOperation(context.Background(), "op-stop", ""); err != nil {
			t.Fatalf("second StopOperation: %v", err)
		}
		cancelCh := readWireAsync(sc)
		select {
		case res := <-cancelCh:
			if res.err != nil || res.msg == nil || res.msg["method"] != "session/cancel" {
				t.Fatalf("expected session/cancel on retry, got msg=%v err=%v", res.msg, res.err)
			}
		case <-time.After(time.Second):
			t.Fatal("second StopOperation did not write session/cancel")
		}

		// A third StopOperation after session/cancel was already written must
		// succeed without sending a duplicate session/cancel.
		if err := b.StopOperation(context.Background(), "op-stop", ""); err != nil {
			t.Fatalf("third StopOperation: %v", err)
		}

		// Complete op-stop and immediately start op-next to verify the next
		// wire message is op-next's session/prompt (zero duplicate cancels).
		end1 := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(p1ID, 10) + `,"result":{"stopReason":"cancelled"}}`
		if err := c.handleFrame([]byte(end1)); err != nil {
			t.Fatal(err)
		}
		<-sub1.Done

		sub2, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-next", Text: "next"}, nil)
		if err != nil || sub2.State != driver.RequestPending {
			t.Fatalf("StartRequest(op-next): state=%v err=%v", sub2.State, err)
		}
		nextMsg := readWire(t, sc)
		if nextMsg["method"] != "session/prompt" {
			t.Fatalf("expected session/prompt for op-next (no duplicate cancel), got %v", nextMsg)
		}
		p2ID := uint64(nextMsg["id"].(float64))

		// If op-next ends on its own while a Stop waits on the write gate, the
		// waiting Stop must NOT write a stale session/cancel after op-next ends.
		c.conn.AcquireGate()
		stopDone := make(chan error, 1)
		go func() { stopDone <- b.Stop(context.Background()) }()
		// Wait until Stop has marked opCancelled and is queued behind c.gate.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			b.mu.Lock()
			marked := b.opCancelled
			b.mu.Unlock()
			if marked {
				break
			}
			time.Sleep(time.Millisecond)
		}
		end2 := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(p2ID, 10) + `,"result":{"stopReason":"end_turn"}}`
		if err := c.handleFrame([]byte(end2)); err != nil {
			c.conn.ReleaseGate()
			t.Fatal(err)
		}
		<-sub2.Done
		c.conn.ReleaseGate()
		if err := <-stopDone; err != nil {
			t.Fatalf("Stop after natural completion returned error: %v", err)
		}
		// Start op-3 and confirm the very next wire message is op-3's session/prompt
		// (proving zero stale session/cancel was written after op-next ended).
		sub3, err := b.StartRequest(context.Background(), driver.Input{OperationID: "op-3", Text: "third"}, nil)
		if err != nil || sub3.State != driver.RequestPending {
			t.Fatalf("StartRequest(op-3): state=%v err=%v", sub3.State, err)
		}
		msg3 := readWire(t, sc)
		if msg3["method"] != "session/prompt" {
			t.Fatalf("stale session/cancel leaked into op-3: got %v", msg3)
		}
		p3ID := uint64(msg3["id"].(float64))
		end3 := `{"jsonrpc":"2.0","id":` + strconv.FormatUint(p3ID, 10) + `,"result":{"stopReason":"end_turn"}}`
		if err := c.handleFrame([]byte(end3)); err != nil {
			t.Fatal(err)
		}
		<-sub3.Done
	})

	// Deterministically verify frameSeq is stamped ahead of UTF-8 validation
	// and JSON decoding so large late frames are fenced before decode begins.
	t.Run("FrameSeqStampedBeforeDecode", func(t *testing.T) {
		c := newQueueClient(0)
		if err := c.handleFrame([]byte{0xff}); !errors.Is(err, errProtocol) {
			t.Fatalf("invalid utf8: got err=%v, want errProtocol", err)
		}
		if got := c.frameSeqNow(); got != 1 {
			t.Fatalf("frameSeq after invalid utf8 = %d, want 1", got)
		}
		if err := c.handleFrame([]byte("{")); !errors.Is(err, errProtocol) {
			t.Fatalf("invalid json: got err=%v, want errProtocol", err)
		}
		if got := c.frameSeqNow(); got != 2 {
			t.Fatalf("frameSeq after invalid json = %d, want 2", got)
		}
	})
}

func TestPumpLoopBurstCoalescingPreservesOrderAndBoundaries(t *testing.T) {
	const initCfg = `{"configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high","name":"High"}]}]}`
	c := newQueueClient(64)
	b := newBinding(nil, c, driver.Source{Epoch: 1}, "s")
	b.config.applySessionResult([]byte(initCfg), 0)
	b.proj = newTurnProjector("op-burst", "hello", nil)

	push := func(update string) {
		t.Helper()
		frame := []byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":` + update + `}}`)
		if err := c.handleFrame(frame); err != nil {
			t.Fatalf("handleFrame: %v", err)
		}
		c.mu.Lock()
		ev := c.dequeueLocked()
		c.mu.Unlock()
		c.events <- ev
	}

	// Pre-buffer 5 thought/text chunks, then a tool_call, then 3 more text chunks,
	// then a config_option_update, then close c.events to test exact boundary & exit order.
	push(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"think-1 "}}`)
	push(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"think-2"}}`)
	push(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"part-a "}}`)
	push(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"part-b "}}`)
	push(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"part-c"}}`)
	push(`{"sessionUpdate":"tool_call","toolCallId":"call-1","title":"read_file","kind":"read","status":"in_progress"}`)
	push(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"after-1 "}}`)
	push(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"after-2"}}`)
	push(`{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","currentValue":"low","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}]}`)
	close(c.events)

	b.start("")
	<-b.pumpDone
	close(b.events)

	var evs []driver.Event
	for ev := range b.events {
		evs = append(evs, ev)
	}
	// Expected sequence:
	// 0: IdentityReady
	// 1: MessageUpdated (coalesced 5 chunks: think-1 think-2 + part-a part-b part-c)
	// 2: ToolUpdated (call-1)
	// 3: MessageUpdated (coalesced 2 chunks: after-1 after-2)
	// 4: StateUpdated (thought_level -> low)
	// 5: BindingExited
	if len(evs) != 6 {
		t.Fatalf("expected 6 coalesced events, got %d: %+v", len(evs), evs)
	}
	if evs[0].Kind != driver.IdentityReady ||
		evs[1].Kind != driver.MessageUpdated ||
		evs[2].Kind != driver.ToolUpdated ||
		evs[3].Kind != driver.MessageUpdated ||
		evs[4].Kind != driver.StateUpdated ||
		evs[5].Kind != driver.BindingExited {
		t.Fatalf("unexpected event order: %+v", evs)
	}
	m1 := evs[1].Live.Items[1]
	if m1.Thinking != "think-1 think-2" || m1.Text != "part-a part-b part-c" {
		t.Fatalf("first coalesced message mismatch: %+v", m1)
	}
	if evs[2].Live.Items[2].ToolID != "call-1" {
		t.Fatalf("tool boundary item mismatch: %+v", evs[2].Live.Items)
	}
	m2 := evs[3].Live.Items[3]
	if m2.Text != "after-1 after-2" {
		t.Fatalf("second coalesced message mismatch: %+v", m2)
	}
	if evs[4].State == nil || evs[4].State.Thinking == nil || *evs[4].State.Thinking != "low" {
		t.Fatalf("config update lost after burst: %+v", evs[4].State)
	}
	if err := b.waitHandledCtx(t.Context(), 9); err != nil {
		t.Fatalf("waitHandledCtx(9) failed: %v", err)
	}
}

func TestEmptyJSONObjectFallbackPreserved(t *testing.T) {
	locs := []struct {
		Path string `json:"path"`
	}{{Path: "/work/a"}}

	for _, raw := range []string{
		`{}`,
		`{ }`,
		"{\n\t }",
		"  { \r\n }  ",
		`null`,
		`  null  `,
	} {
		got := extractToolArgs(json.RawMessage(raw), locs)
		if string(got) != `{"paths":["/work/a"]}` {
			t.Fatalf("extractToolArgs(%q) = %q, want %q", raw, string(got), `{"paths":["/work/a"]}`)
		}
		if out := extractToolOutput(nil, json.RawMessage(raw)); out != "" {
			t.Fatalf("extractToolOutput(%q) = %q, want empty", raw, out)
		}
	}

	// Non-empty JSON object (even with whitespace) must still be preserved rather than replaced by locations.
	nonEmpty := extractToolArgs(json.RawMessage(`{ "cmd": "ls" }`), locs)
	if !strings.Contains(string(nonEmpty), `"cmd"`) || strings.Contains(string(nonEmpty), `"/work/a"`) {
		t.Fatalf("extractToolArgs(non-empty) = %q", string(nonEmpty))
	}
	for _, blank := range []string{"", "   ", `{}`, `{ }`, "{\n\t}", `null`, " null "} {
		if !isBlankJSON([]byte(blank)) {
			t.Fatalf("isBlankJSON(%q) = false, want true", blank)
		}
	}
	for _, keep := range []string{`{"a":1}`, `{ "a": 1 }`, `[]`, `"{}"`, `0`, `false`} {
		if isBlankJSON([]byte(keep)) {
			t.Fatalf("isBlankJSON(%q) = true, want false", keep)
		}
	}
}
