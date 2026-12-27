package agy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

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
