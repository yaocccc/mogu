package agy

import (
	"context"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const fenceConfig = `{"configOptions":[{"id":"model","currentValue":"a"}]}`

func heldProjection(t *testing.T) (*client, *binding) {
	t.Helper()
	c, b, _, _ := newPipeBinding(t, fenceConfig, false)
	b.pumpDone = make(chan struct{})
	t.Cleanup(func() {
		close(b.closingCh)
		b.turnWG.Wait()
	})
	return c, b
}

// Preload the actual pump so a single batch can straddle both RPC boundaries.
func pumpProjection(b *binding) {
	c := b.c
	c.events = make(chan rpcEvent, c.queue.Len())
	for c.queue.Len() > 0 {
		c.events <- c.dequeueLocked()
	}
	close(c.events)
	b.pumpLoop()
}

func TestProjectionFenceBatch(t *testing.T) {
	c, b := heldProjection(t)
	push := func(kind, text string) {
		t.Helper()
		require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_`+kind+`_chunk","content":{"text":"`+text+`"}}`)))
	}
	push("message", "old")
	push("thought", "old")
	sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
	require.NoError(t, err)
	push("thought", "private")
	push("message", "an")
	push("message", "swer")
	require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)))
	push("message", "late")
	push("thought", "late")
	pumpProjection(b)
	out := <-sub.Done
	require.That(t, out.State == driver.Accepted && out.FinalText == "answer", out)
	require.That(t, len(b.events) == 2, len(b.events)) // one live frame, then exit
	ev := <-b.events
	require.That(t, ev.Kind == driver.MessageUpdated && len(ev.Live.Items) == 2, ev)
	require.That(t, ev.Seq == 1 && out.AfterEventSeq == ev.Seq, out.AfterEventSeq, ev.Seq)
	item := ev.Live.Items[1]
	require.That(t, item.Text == "answer" && item.Thinking == "private", item)
}

func TestProjectionFenceBurstBoundary(t *testing.T) {
	for _, tc := range []struct {
		name        string
		stale, live int
		snapshots   []int
	}{
		{"pure_deltas", 0, 65, []int{64, 65}},
		{"mixed_first_batch", 63, 2, []int{1, 2}},
		{"first_live_at_65", 64, 2, []int{2}},
		{"mixed_second_batch", 65, 2, []int{2}},
		{"handoff_at_65", 0, 64, []int{64}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, b := heldProjection(t)
			push := func(text string) {
				t.Helper()
				require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"`+text+`"}}`)))
			}
			for range tc.stale {
				push("old")
			}
			a, err := b.StartRequest(t.Context(), driver.Input{OperationID: "a", Text: "first"}, nil)
			require.NoError(t, err)
			push("F")
			for range tc.live - 1 {
				push("x")
			}
			second, err := b.StartRequest(t.Context(), driver.Input{OperationID: "b", Intent: "steer", Text: "second"}, nil)
			require.NoError(t, err)
			require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)))
			push("B")
			push("!")
			require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":2,"result":{"stopReason":"end_turn"}}`)))
			push("late")
			pumpProjection(b)

			one, two := <-a.Done, <-second.Done
			want := "F" + strings.Repeat("x", tc.live-1)
			require.That(t, one.State == driver.Accepted && one.FinalText == want, one)
			require.That(t, two.State == driver.Accepted && two.FinalText == "B!", two)
			require.That(t, len(b.events) == len(tc.snapshots)+2, len(b.events))
			for _, n := range tc.snapshots {
				ev := <-b.events
				require.That(t, ev.Kind == driver.MessageUpdated && ev.OperationID == "a" && ev.Live.Items[1].Text == want[:n], ev)
			}
			ev := <-b.events
			require.That(t, ev.Kind == driver.MessageUpdated && ev.OperationID == "b" && ev.Live.Items[1].Text == "B!", ev)
			require.That(t, (<-b.events).Kind == driver.BindingExited && b.handledSeq == c.recvSeq, "incomplete drain")
		})
	}
}

func TestProjectionFenceRejection(t *testing.T) {
	for _, update := range []string{
		`{"sessionUpdate":"agent_message_chunk","content":{"text":"obsolete"}}`,
		`{"sessionUpdate":"agent_thought_chunk","content":{"text":"obsolete"}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"obsolete"}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"obsolete","status":"completed"}`,
		`{"sessionUpdate":"usage_update","used":25,"size":1000}`,
	} {
		t.Run(update, func(t *testing.T) {
			c, b := heldProjection(t)
			frame := sessionUpdateFrame(update)
			require.NoError(t, c.handleFrame(frame))
			kind := c.queue.Peek().Update.Kind
			sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt", ConfirmSettings: func(context.Context, string) error {
				// The operation is reserved, but nothing has been written yet.
				b.handleRPCEvent(c.dequeueLocked())
				return c.handleFrame(frame)
			}}, nil)
			require.NoError(t, err)
			require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32602}}`)))
			require.NoError(t, c.handleFrame(frame))
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"b"}]}`)))
			// Keep the projector alive through post-reply updates, even for tools.
			for c.queue.Len() != 0 {
				b.handleRPCEvent(c.dequeueLocked())
			}
			b.markHandled(c.recvSeq)
			out := <-sub.Done
			require.That(t, out.State == driver.Rejected, out)
			if kind == "usage_update" {
				for range 3 {
					require.That(t, len(b.events) > 0, "lost context stats")
					ev := <-b.events
					require.That(t, ev.OperationID == "" && ev.State.Stats != nil && *ev.State.Stats.ContextTokens == 25, ev)
				}
			}
			require.That(t, len(b.events) == 1, len(b.events))
			cfg := <-b.events
			require.That(t, cfg.Kind == driver.StateUpdated && cfg.State.Model.ID == "b", cfg)
		})
	}
}

func TestProjectionFenceExecutionEvidence(t *testing.T) {
	c, b := heldProjection(t)
	sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
	require.NoError(t, err)
	require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"tool_call_update","toolCallId":"live","status":"completed"}`)))
	require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32602}}`)))
	pumpProjection(b)
	out := <-sub.Done
	require.That(t, out.State == driver.Unknown && out.Reason == "rpc_error", out)
	require.That(t, len(b.events) == 2 && (<-b.events).Kind == driver.ToolUpdated, "missing in-window tool")
}

func TestProjectionFenceOverlap(t *testing.T) {
	for _, first := range []string{"1", "2"} {
		t.Run(first, func(t *testing.T) {
			c, b := heldProjection(t)
			a, err := b.StartRequest(t.Context(), driver.Input{OperationID: "a", Text: "first"}, nil)
			require.NoError(t, err)
			second, err := b.StartRequest(t.Context(), driver.Input{OperationID: "b", Intent: "steer", Text: "second"}, nil)
			require.NoError(t, err)
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"before"}}`)))
			last, owner := "2", "b"
			if first == "2" {
				last, owner = "1", "a"
				require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32602}}`)))
			} else {
				require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)))
			}
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"tool_call","toolCallId":"live"}`)))
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"after"}}`)))
			require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":`+last+`,"result":{"stopReason":"end_turn"}}`)))
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"late"}}`)))
			pumpProjection(b)
			one, two := <-a.Done, <-second.Done
			if first == "2" {
				require.That(t, one.FinalText == "after" && two.State == driver.Rejected, one, two)
			} else {
				require.That(t, one.FinalText == "before" && two.FinalText == "after", one, two)
			}
			require.That(t, len(b.events) == 4, len(b.events))
			before, tool, after := <-b.events, <-b.events, <-b.events
			require.That(t, before.OperationID == "a" && tool.Kind == driver.ToolUpdated && tool.OperationID == owner && after.OperationID == owner, before, tool, after)
		})
	}
}
