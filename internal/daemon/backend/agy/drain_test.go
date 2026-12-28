package agy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMatchedReplyDuringShutdown(t *testing.T) {
	const rejection = `{"jsonrpc":"2.0","id":1,"error":{"code":-32602}}`
	for _, tc := range []struct {
		name  string
		reply string
		lost  bool
		want  driver.Delivery
	}{
		{"terminal", `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`, false, driver.Accepted},
		{"pre_execution", rejection, false, driver.Rejected},
		{"undrained_tool", rejection, true, driver.Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, _, _ := newPipeBinding(t, fenceConfig, false)
				b.pumpDone = make(chan struct{}) // hold the pump through shutdown
				sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
				require.NoError(t, err)
				if tc.lost {
					require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"tool_call","toolCallId":"live"}`)))
				}

				// Stop the reader at publication, then hold delivery to the observer
				// until it has seen closingCh. Neither teardown may steal this reply.
				barrier := make(chan rpcResponse)
				original := c.pending[1]
				c.pending[1] = barrier
				read := make(chan error, 1)
				go func() { read <- c.handleFrame([]byte(tc.reply)) }()
				synctest.Wait()
				if c.mu.TryLock() {
					c.mu.Unlock()
					t.Error("OnStop can enter before the matched reply is published")
				}
				go c.stop(errClientClosed)
				<-c.Done()
				close(b.closingCh)
				res := <-barrier
				require.NoError(t, <-read)
				synctest.Wait()
				original <- res
				out := <-sub.Done
				_, more := <-sub.Done
				require.That(t, !more && c.stopped && len(c.pending) == 0, "incomplete shutdown")
				require.That(t, out.State == tc.want, out)
				switch tc.want {
				case driver.Accepted:
					require.That(t, out.Outcome == driver.TurnCompleted && out.Err == nil, out)
				case driver.Rejected:
					require.That(t, out.Reason == "" && isPreExecRemoteError(out.Err), out)
				case driver.Unknown:
					require.That(t, out.Reason == "rpc_error" && errors.Is(out.Err, driver.ErrDeliveryUnknown), out)
				}
			})
		})
	}
}

// Hold the pump before its handoff marker so the observers can be
// scheduled independently of any buffered events selected during close.
func heldHandoff(t *testing.T) (*binding, *promptState, *promptState, <-chan rpcResponse, <-chan rpcResponse) {
	t.Helper()
	c, b, _, _ := newPipeBinding(t, fenceConfig, false)
	b.pumpDone = make(chan struct{})
	a, s := newTurnProjector("a", "primary", nil), newTurnProjector("s", "steer", nil)
	a.rpc = &promptState{id: 1, replied: make(chan struct{})}
	s.rpc = &promptState{id: 2, replied: make(chan struct{})}
	b.proj, b.overlap, b.promptID = a, &s, 1
	b.turnWG.Add(2)
	one, two := make(chan rpcResponse, 1), make(chan rpcResponse, 1)
	c.pending[1], c.pending[2], c.overlap = one, two, [2]uint64{1, 2}
	return b, a.rpc, s.rpc, one, two
}

func TestAbandonedHandoffCannotProveRejection(t *testing.T) {
	b, a, s, one, two := heldHandoff(t)
	c := b.c
	require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)))
	require.NoError(t, c.handleFrame([]byte(fencePermission)))
	require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32602}}`)))
	b.closed = true
	close(b.closingCh)
	done := make(chan driver.RequestOutcome, 1)
	b.observeRequest("a", a, one, done)
	require.That(t, (<-done).State == driver.Accepted)
	// The pump can still win the select after close. Reaching the target
	// sequence cannot recover the permission's lost projection ownership.
	for c.queue.Len() > 0 {
		ev := c.dequeueLocked()
		b.handleRPCEvent(ev)
		b.markHandled(ev.Seq)
	}
	done = make(chan driver.RequestOutcome, 1)
	b.observeRequest("s", s, two, done)
	steer := <-done
	require.That(t, b.handledSeq == 2 && len(c.requests) == 0 && len(b.dialogs) == 0, b.handledSeq)
	require.That(t, steer.State == driver.Unknown && errors.Is(steer.Err, driver.ErrDeliveryUnknown), steer)
}

func TestUnprocessedHandoffAtClose(t *testing.T) {
	b, a, s, one, two := heldHandoff(t)
	c := b.c
	require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"primary only"}}`)))
	require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"usage_update","_meta":{"antigravity":{"turnUsage":`+measuredUsage+`}}}`)))
	chunk, usage := c.dequeueLocked(), c.dequeueLocked()
	require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)))
	require.That(t, c.queue.Peek().promptReply == 1)
	b.closed = true
	close(b.closingCh)
	done := make(chan driver.RequestOutcome, 1)
	b.observeRequest("a", a, one, done)
	primary := <-done
	require.That(t, primary.State == driver.Accepted && primary.Outcome == driver.TurnCompleted, primary)

	b.handleRPCEvent(chunk)
	b.handleRPCEvent(usage)
	require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":2,"result":{"stopReason":"end_turn"}}`)))
	done = make(chan driver.RequestOutcome, 1)
	b.observeRequest("s", s, two, done)
	steer := <-done
	require.That(t, steer.State == driver.Accepted && steer.Outcome == driver.TurnCompleted, steer)
	require.That(t, steer.FinalText == "" && steer.Usage == nil && b.overlap == nil, steer)
}

func TestOverlapCloseDrain(t *testing.T) {
	for _, first := range []string{"primary", "steer", "handoff_processed", "primary_with_permission"} {
		t.Run(first, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, reader, _ := newPipeBinding(t, fenceConfig, false)
				b.d = &Driver{store: store.New(store.Scope{})}
				b.pumpDone = make(chan struct{})
				chunk := func(text string) {
					t.Helper()
					require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"`+text+`"}}`)))
				}
				chunk("old")
				a, err := b.StartRequest(t.Context(), driver.Input{OperationID: "a", Text: "primary"}, nil)
				require.NoError(t, err)
				s, err := b.StartRequest(t.Context(), driver.Input{OperationID: "s", Intent: "steer", Text: "steer"}, nil)
				require.NoError(t, err)
				early, late := b.proj.rpc, b.overlap.rpc
				one := `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`
				two := `{"jsonrpc":"2.0","id":2,"result":{"stopReason":"cancelled"}}`
				wantA, wantS := "", "active"
				if first == "steer" {
					early, late = late, early
					one, two = two, one
					wantA, wantS = wantS, wantA
				}
				require.NoError(t, c.handleFrame([]byte(one)))
				if first == "handoff_processed" {
					for c.queue.Len() > 0 {
						ev := c.dequeueLocked()
						b.handleRPCEvent(ev)
						b.markHandled(ev.Seq)
					}
				}
				chunk("active")
				end := uint64(3)
				if first == "primary_with_permission" {
					require.NoError(t, c.handleFrame([]byte(fencePermission)))
					c.conn.AcquireGate()
					end++
				}
				require.NoError(t, c.handleFrame([]byte(two)))
				chunk("late")
				<-early.replied
				<-late.replied
				require.That(t, early.afterSeq == 2 && late.afterSeq == end && c.recvSeq == end+1, early.afterSeq, late.afterSeq, c.recvSeq)

				var held uint64
				var ready int
				if first == "handoff_processed" {
					held, ready = early.afterSeq, 1
				}

				// Hold the binding pump until Close has fenced new work and
				// blocked. No actor is reading live events.
				c.events = make(chan rpcEvent)
				c.wg.Go(c.pumpLoop)
				closed := make(chan error, 1)
				go func() { closed <- b.Close() }()
				synctest.Wait()
				require.That(t, b.closed && b.handledSeq == held, b.closed, b.handledSeq)
				if len(a.Done) != ready || len(s.Done) != 0 {
					t.Error("settled before draining the matched pair")
				}
				go b.pumpLoop()
				if first == "primary_with_permission" {
					synctest.Wait() // automatic cancellation still waiting at the gate
					if b.handledSeq != 3 || len(s.Done) != 0 || len(c.requests) != 1 || c.Err() != nil {
						t.Error("settled before permission response", b.handledSeq, len(s.Done), len(c.requests), c.Err())
					}
					c.conn.ReleaseGate()
				}
				require.NoError(t, <-closed)
				wire, err := io.ReadAll(reader)
				require.NoError(t, err)
				if first == "primary_with_permission" {
					require.That(t, bytes.Count(wire, []byte(`"outcome":"cancelled"`)) == 1 && !bytes.Contains(wire, []byte("selected")), string(wire))
				}
				primary, steer := <-a.Done, <-s.Done
				require.That(t, primary.State == driver.Accepted && primary.Outcome == driver.TurnCompleted && primary.Err == nil, primary)
				require.That(t, steer.State == driver.Accepted && steer.Outcome == driver.TurnInterrupted && steer.Err == nil, steer)
				require.That(t, primary.FinalText == wantA && steer.FinalText == wantS, primary, steer, b.handledSeq)
				require.That(t, primary.AfterEventSeq == 0 && steer.AfterEventSeq == 0, "detached events must not delay the actor", primary, steer)
				_, moreA := <-a.Done
				_, moreS := <-s.Done
				require.That(t, !moreA && !moreS && len(b.events) == 0 && b.handledSeq >= end, "unexpected delivery", b.handledSeq)
				require.That(t, len(c.pending) == 0 && len(c.requests) == 0 && b.overlap == nil && b.proj.rpc == nil, "incomplete shutdown")
			})
		})
	}
}

func TestAutomaticReplyDrain(t *testing.T) {
	const rejection = `{"jsonrpc":"2.0","id":1,"error":{"code":-32602}}`
	for _, tc := range []struct {
		name    string
		backlog bool
		reply   string
		want    driver.Delivery
	}{
		{"lost_tool", true, rejection, driver.Unknown},
		{"complete", false, rejection, driver.Rejected},
		{"success", true, `{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`, driver.Accepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, reader, _ := newPipeBinding(t, fenceConfig, true)
				sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
				require.NoError(t, err)
				c.conn.AcquireGate()
				defer c.conn.ReleaseGate()
				require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":"srv","method":"unsupported"}`)))
				synctest.Wait() // binding pump blocked writing the automatic error
				if tc.backlog {
					// Keep the tool beyond even the production event buffer and one in-flight send.
					for range 40 {
						require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","method":"ignored"}`)))
					}
					require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"tool_call_update","toolCallId":"live","status":"completed"}`)))
				}
				require.NoError(t, c.handleFrame([]byte(tc.reply)))
				synctest.Wait() // observer waiting for the reply watermark before timeout
				require.That(t, len(sub.Done) == 0 && c.Err() == nil, "premature settlement or stop")
				<-b.pumpDone
				require.That(t, errors.Is(c.Err(), context.DeadlineExceeded), c.Err())
				require.That(t, (b.handledSeq < c.recvSeq) == tc.backlog, b.handledSeq, c.recvSeq)
				require.That(t, len(c.requests) == 0 && len(c.pending) == 0, "orphaned RPC")
				wire, err := io.ReadAll(reader)
				require.NoError(t, err)
				require.That(t, bytes.Count(wire, []byte{'\n'}) == 1 && bytes.Contains(wire, []byte(`"session/prompt"`)), string(wire))
				out := <-sub.Done
				require.That(t, out.State == tc.want, out)
				if tc.want == driver.Unknown {
					require.That(t, errors.Is(out.Err, driver.ErrDeliveryUnknown) && out.Reason == "rpc_error", out)
				}
			})
		})
	}
}
