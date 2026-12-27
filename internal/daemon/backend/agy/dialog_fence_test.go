package agy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const (
	fencePermission  = `{"jsonrpc":"2.0","id":"srv","method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"tool"},"options":[{"kind":"allow_once","optionId":"once"}]}}`
	fenceElicitation = `{"jsonrpc":"2.0","id":"srv","method":"elicitation/create","params":{"sessionId":"s","mode":"form","message":"Name?","requestedSchema":{"type":"object","properties":{"name":{"type":"string"}}}}}`
)

func TestDialogFenceAutomatic(t *testing.T) {
	for name, frame := range map[string]string{
		"permission":  fencePermission,
		"elicitation": fenceElicitation,
		"invalid":     `{"jsonrpc":"2.0","id":"srv","method":"elicitation/create","params":{}}`,
		"unsupported": `{"jsonrpc":"2.0","id":"srv","method":"unknown"}`,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, _, _ := newPipeBinding(t, fenceConfig, false)
				require.NoError(t, c.handleFrame([]byte(frame)))
				c.conn.AcquireGate()
				defer c.conn.ReleaseGate()
				b.handleRPCEvent(c.dequeueLocked()) // idle: automatic cancel or error
				require.That(t, c.Err() != nil && len(c.requests) == 0, c.Err(), len(c.requests))
				require.That(t, len(b.events) == 0 && len(b.dialogs) == 0, "unexpected dialog")
			})
		})
	}
}

func TestDialogFenceExecutionEvidence(t *testing.T) {
	for kind, raw := range map[string]string{"permission": fencePermission, "elicitation": fenceElicitation} {
		for _, order := range []string{"before", "during", "after", "other"} {
			t.Run(kind+"/"+order, func(t *testing.T) {
				c, b := heldProjection(t)
				frame := []byte(raw)
				if order == "before" {
					require.NoError(t, c.handleFrame(frame))
				}
				sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
				require.NoError(t, err)
				switch order {
				case "during":
					require.NoError(t, c.handleFrame(frame))
				case "other":
					require.NoError(t, c.handleFrame(bytes.Replace(frame, []byte(`"sessionId":"s"`), []byte(`"sessionId":"other"`), 1)))
				}
				// The reader has already matched the reply before this request
				// reaches the pump. It must not become an actionable dialog.
				require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32602}}`)))
				if order == "after" {
					require.NoError(t, c.handleFrame(frame))
				}
				pumpProjection(b)
				out := <-sub.Done
				if order == "during" {
					require.That(t, out.State == driver.Unknown && errors.Is(out.Err, driver.ErrDeliveryUnknown), out)
				} else {
					require.That(t, out.State == driver.Rejected && isPreExecRemoteError(out.Err), out)
				}
				require.That(t, len(c.requests) == 0 && len(b.dialogs) == 0 && len(b.events) == 1 && (<-b.events).Kind == driver.BindingExited, "unexpected dialog or missing cancellation")
			})
		}
	}
}

func TestUnanswerablePermissionFence(t *testing.T) {
	const always = `[{"kind":"allow_always","optionId":"yes"},{"kind":"reject_always","optionId":"no"}]`
	for _, tc := range []struct {
		name    string
		options string
		want    driver.Delivery
	}{
		{"before", always, driver.Rejected},
		{"during", always, driver.Unknown},
		{"queued", always, driver.Unknown},
		{"after", always, driver.Rejected},
		{"foreign", always, driver.Rejected},
		{"reject_only", `[{"kind":"reject_once","optionId":"no"}]`, driver.Unknown},
		{"duplicate", `[{"kind":"allow_once","optionId":"x"},{"kind":"allow_always","optionId":"x"}]`, driver.Rejected},
		{"empty", `[]`, driver.Rejected},
		{"unknown_kind", `[{"kind":"other","optionId":"x"}]`, driver.Rejected},
		{"missing_tool", always, driver.Rejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, b, reader, writer := newPipeBinding(t, fenceConfig, false)
			b.pumpDone = make(chan struct{})
			defer close(b.closingCh)
			frame := []byte(`{"jsonrpc":"2.0","id":"srv","method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"tool"},"options":` + tc.options + `}}`)
			switch tc.name {
			case "foreign":
				frame = bytes.Replace(frame, []byte(`"sessionId":"s"`), []byte(`"sessionId":"other"`), 1)
			case "missing_tool":
				frame = bytes.Replace(frame, []byte(`"toolCallId":"tool"`), nil, 1)
			case "before":
				require.NoError(t, c.handleFrame(frame))
			}
			sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
			require.NoError(t, err)
			if tc.name == "after" {
				// Keep the observer behind a non-evidentiary event until the
				// post-reply request has been handled.
				require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","method":"ignored"}`)))
			} else if tc.name != "before" {
				require.NoError(t, c.handleFrame(frame))
				if tc.name != "queued" {
					// Check the automatic response while the prompt is still live.
					ev := c.dequeueLocked()
					b.handleRPCEvent(ev)
					b.markHandled(ev.Seq)
					require.That(t, len(c.requests) == 0 && len(b.dialogs) == 0 && len(b.events) == 0, "permission became interactive")
				}
			}
			require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32602}}`)))
			if tc.name == "after" {
				require.NoError(t, c.handleFrame(frame))
				b.handleRPCEvent(c.dequeueLocked())
				b.handleRPCEvent(c.dequeueLocked())
				b.markHandled(c.recvSeq)
			}
			pumpProjection(b)
			out := <-sub.Done
			require.NoError(t, writer.Close())
			wire, err := io.ReadAll(reader)
			require.NoError(t, err)
			require.That(t, bytes.Count(wire, []byte{'\n'}) == 2 && bytes.Count(wire, []byte(`"id":"srv"`)) == 1, string(wire))
			require.That(t, bytes.Count(wire, []byte(`"outcome":"cancelled"`)) == 1 && !bytes.Contains(wire, []byte("selected")), string(wire))
			require.That(t, len(c.requests) == 0 && len(b.dialogs) == 0 && len(b.events) == 1 && (<-b.events).Kind == driver.BindingExited, "unexpected dialog or orphaned request")
			require.That(t, out.State == tc.want && isPreExecRemoteError(out.Err), out)
			if tc.want == driver.Unknown {
				require.That(t, out.Reason == "rpc_error" && errors.Is(out.Err, driver.ErrDeliveryUnknown), out)
			}
		})
	}
}

func TestDialogFenceTurnEnd(t *testing.T) {
	for name, frame := range map[string]string{"permission": fencePermission, "elicitation": fenceElicitation} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, b, _, _ := newPipeBinding(t, fenceConfig, false)
				defer close(b.closingCh)
				sub, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
				require.NoError(t, err)
				require.NoError(t, c.handleFrame([]byte(frame)))
				b.handleRPCEvent(c.dequeueLocked())
				require.That(t, len(b.dialogs) == 1 && len(b.events) == 1, "missing dialog")
				opened := <-b.events
				c.conn.AcquireGate()
				defer c.conn.ReleaseGate()
				require.NoError(t, c.handleFrame([]byte(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"cancelled"}}`)))
				out := <-sub.Done
				require.That(t, out.Outcome == driver.TurnInterrupted && len(b.dialogs) == 0 && len(b.events) == 1, out)
				ended := <-b.events
				require.That(t, ended.Kind == driver.ApprovalEnded && ended.Dialog.ID == opened.Dialog.ID, ended)
				require.That(t, c.Err() != nil && len(c.requests) == 0, c.Err(), len(c.requests))
			})
		})
	}
}

func TestDialogFenceExplicitRetryAndReusedID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, b, reader, writer := newPipeBinding(t, fenceConfig, false)
		defer close(b.closingCh)
		_, err := b.StartRequest(t.Context(), driver.Input{Text: "prompt"}, nil)
		require.NoError(t, err)
		require.NoError(t, c.handleFrame([]byte(fencePermission)))
		ev := c.dequeueLocked()
		b.handleRPCEvent(ev)
		opened := <-b.events
		answer := driver.Answer{ID: opened.Dialog.ID, OperationID: opened.OperationID, ItemID: opened.ItemID, Cancelled: true}
		c.conn.AcquireGate()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err = b.Answer(ctx, answer)
		cancel()
		c.conn.ReleaseGate()
		require.That(t, errors.Is(err, driver.ErrAnswerNotWritten) && c.Err() == nil && c.requests[ev.Request.key] == ev.Request && len(b.dialogs) == 1, err)
		require.NoError(t, b.Answer(t.Context(), answer))
		require.NoError(t, c.handleFrame([]byte(fencePermission)))
		next := c.dequeueLocked()
		// A delayed automatic reply for the old request cannot kill its successor.
		c.conn.AcquireGate()
		ctx, cancel = context.WithTimeout(t.Context(), time.Second)
		err = ev.Request.CancelPermission(ctx)
		cancel()
		c.conn.ReleaseGate()
		require.That(t, errors.Is(err, context.DeadlineExceeded) && c.Err() == nil && c.requests[ev.Request.key] == next.Request, err)
		require.NoError(t, next.Request.CancelPermission(t.Context()))
		require.NoError(t, writer.Close())
		wire, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.That(t, bytes.Count(wire, []byte(`"outcome":"cancelled"`)) == 2 && !bytes.Contains(wire, []byte("selected")), string(wire))
	})
}
