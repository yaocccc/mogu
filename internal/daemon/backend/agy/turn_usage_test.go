package agy

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const measuredUsage = `{"inputTokens":30,"outputTokens":10,"cachedReadTokens":0,"cachedWriteTokens":0,"thoughtTokens":0,"totalTokens":40}`

func TestTurnUsageValidation(t *testing.T) {
	for _, bad := range []string{
		`null`, `{}`, `{"inputTokens":30,"outputTokens":10}`,
		strings.Replace(measuredUsage, `"cachedReadTokens":0`, `"cachedReadTokens":null`, 1),
		strings.Replace(measuredUsage, `"inputTokens":30`, `"inputTokens":-1`, 1),
		strings.Replace(measuredUsage, `"outputTokens":10`, `"outputTokens":"10"`, 1),
		strings.Replace(measuredUsage, `"thoughtTokens":0`, `"thoughtTokens":11`, 1),
		strings.Replace(measuredUsage, `"cachedWriteTokens":0`, `"cachedWriteTokens":-1`, 1),
		strings.Replace(measuredUsage, `"cachedWriteTokens":0`, `"cachedWriteTokens":1`, 1),
		strings.Replace(measuredUsage, `"totalTokens":40`, `"totalTokens":41`, 1),
		strings.Replace(measuredUsage, `"totalTokens":40`, `"totalTokens":18446744073709551616`, 1),
		`{"inputTokens":9007199254740993,"outputTokens":0,"cachedReadTokens":0,"totalTokens":9007199254740993}`,
	} {
		require.That(t, parseTurnUsage([]byte(bad)) == nil, bad)
	}
}

func TestRequestFinalText(t *testing.T) {
	p := newTurnProjector("op", "prompt", nil)
	p.rpc = &promptState{}
	p.appendAssistant("draft", false)
	p.upsertTool("a", "read", nil, "tool output", "completed")
	p.appendAssistant("thinking", true)
	require.That(t, p.rpc.finalText == "draft", p.rpc.finalText)
	p.appendAssistant("hello ", false)
	p.appendAssistant("world\x1b[32m!\x1b[0m", false)
	p.upsertTool("b", "read", nil, "more output", "completed")
	p.appendAssistant("private", true)
	require.That(t, p.rpc.finalText == "hello world!", p.rpc.finalText)
}

func TestOverlapWireBoundary(t *testing.T) {
	for _, mode := range []string{"reply", "exit", "stop"} {
		t.Run(mode, func(t *testing.T) {
			c, b, _, _ := newPipeBinding(t, `{"configOptions":[{"id":"model","currentValue":"a"}]}`, false)
			// Prevent the pump from running until both RPCs have left pending.
			b.pumpDone = make(chan struct{})
			defer close(b.closingCh)
			ctx := t.Context()
			a, err := b.StartRequest(ctx, driver.Input{OperationID: "a", Intent: "next", Text: "first"}, nil)
			require.NoError(t, err)
			bad, err := b.StartRequest(ctx, driver.Input{OperationID: "bad", Intent: "steer", Text: "bad", Model: "other"}, nil)
			require.That(t, bad.State == driver.RequestNotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed), bad, err)
			second, err := b.StartRequest(ctx, driver.Input{OperationID: "b", Intent: "steer", Text: "second"}, nil)
			require.NoError(t, err)
			third, err := b.StartRequest(ctx, driver.Input{OperationID: "c", Intent: "steer", Text: "third"}, nil)
			require.That(t, third.State == driver.RequestNotWritten && errors.Is(err, driver.ErrBusy) && c.next == 2, third, err)
			if mode == "stop" {
				require.NoError(t, b.StopOperation(ctx, "b", ""))
			}
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"before"}}`)))
			require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`)))
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"agent_message_chunk","content":{"text":"after"}}`)))
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"usage_update","_meta":{"antigravity":{"turnUsage":`+measuredUsage+`}}}`)))
			if mode == "exit" {
				c.stop(errClientClosed)
			} else {
				require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":2,"result":{"stopReason":"cancelled"}}`)))
			}
			for c.queue.Len() != 0 {
				ev := c.dequeueLocked()
				b.handleRPCEvent(ev)
				b.markHandled(ev.Seq)
			}
			one, two := <-a.Done, <-second.Done
			require.That(t, one.State == driver.Accepted && one.Outcome == driver.TurnCompleted && one.Usage == nil, one)
			if mode == "exit" {
				require.That(t, two.State == driver.Unknown && errors.Is(two.Err, driver.ErrDeliveryUnknown), two)
			} else {
				require.That(t, two.State == driver.Accepted && two.Outcome == driver.TurnInterrupted && two.FinalText == "after", two)
			}
			require.That(t, two.Usage != nil && two.Usage.Input == 30 && two.Usage.Output == 10, two)
			require.That(t, len(b.events) == 3, len(b.events))
			before, after, usage := <-b.events, <-b.events, <-b.events
			require.That(t, before.OperationID == "a" && before.Live.Items[1].Text == "before" && one.FinalText == before.Live.Items[1].Text, before, one)
			require.That(t, after.OperationID == "b" && after.Live.Items[1].Text == "after" && usage.OperationID == "b", after, usage)
		})
	}
}

func TestTurnUsageFrameFences(t *testing.T) {
	const other = `{"inputTokens":10,"outputTokens":5,"cachedReadTokens":0,"cachedWriteTokens":0,"thoughtTokens":0,"totalTokens":15}`
	for _, tc := range []struct {
		result string
		want   driver.RequestUsage
	}{
		{`{"stopReason":"end_turn"}`, driver.RequestUsage{Input: 30, Output: 10}},
		{`{"stopReason":"end_turn","usage":"bad"}`, driver.RequestUsage{Input: 30, Output: 10}},
		{`{"stopReason":"end_turn","usage":` + other + `}`, driver.RequestUsage{Input: 10, Output: 5}},
	} {
		t.Run(tc.result, func(t *testing.T) {
			c, b, _, _ := newPipeBinding(t, `{"configOptions":[{"id":"model","currentValue":"a"}]}`, false)
			// Hold the event pump until the reply has removed the RPC from pending.
			b.pumpDone = make(chan struct{})
			defer close(b.closingCh)
			update := func(raw string) []byte {
				return sessionUpdateFrame(`{"sessionUpdate":"usage_update","_meta":{"antigravity":{"turnUsage":` + raw + `}}}`)
			}
			require.NoError(t, c.handleFrame(update(other))) // framed before the prompt
			sub, err := b.StartRequest(t.Context(), driver.Input{OperationID: "op", Text: "hello"}, nil)
			require.NoError(t, err)
			require.That(t, sub.State == driver.RequestPending, sub)
			require.NoError(t, c.handleFrame(update(measuredUsage)))
			wrong := strings.Replace(string(update(other)), `"sessionId":"s"`, `"sessionId":"wrong"`, 1)
			require.NoError(t, c.handleFrame([]byte(wrong)))
			require.NoError(t, c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"usage_update","used":25,"size":1000,"_meta":{"antigravity":{"turnUsage":false}}}`)))
			through := c.recvSeq
			require.NoError(t, c.handleFrame(fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%d,"result":%s}`, c.next, tc.result)))
			require.NoError(t, c.handleFrame(update(other))) // after the reply, before the projector retires
			for c.queue.Len() != 0 {
				b.handleRPCEvent(c.dequeueLocked())
			}
			b.markHandled(through)
			out := <-sub.Done // no driver event has been consumed yet
			require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnCompleted && out.Usage != nil && *out.Usage == tc.want, out)
			require.That(t, len(b.events) == 2, len(b.events))
			ev := <-b.events
			require.That(t, ev.OperationID == "op" && ev.Usage != nil && ev.Usage.Input == 30 && ev.Usage.Output == 10, ev)
			ctx := <-b.events
			require.That(t, ctx.Usage == nil && ctx.State.Stats != nil && *ctx.State.Stats.ContextTokens == 25, ctx)
		})
	}
}
