package agy

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const measuredUsage = `{"inputTokens":30,"outputTokens":10,"cachedReadTokens":0,"cachedWriteTokens":0,"thoughtTokens":0,"totalTokens":40}`

func TestTurnUsageValidation(t *testing.T) {
	t.Parallel()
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

func TestTurnUsageFrameFences(t *testing.T) {
	t.Parallel()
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
