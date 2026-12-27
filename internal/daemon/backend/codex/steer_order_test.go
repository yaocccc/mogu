package codex

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestStopLostInterruptReceipt(t *testing.T) {
	r, b := openConfigured(t, `{"holdTurn":true,"lostInterruptAck":true}`)
	rec, err := b.Send(t.Context(), input("work"))
	require.NoError(t, err)
	err = b.StopOperation(t.Context(), "work", rec.TurnID)
	end := waitKind(t, b, driver.TurnEnded)
	require.That(t, end.TurnID == rec.TurnID && end.Outcome == driver.TurnInterrupted && r.count(t, "turn/interrupt") == 1, end)
	require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
}

// No client is installed: a stale target must return without emitting RPC.
func TestStopOperationNeverRetargets(t *testing.T) {
	for _, tc := range []struct {
		id, turn string
		b        *binding
	}{
		{"old", "one", &binding{active: "two"}},
		{"old", "", &binding{operation: "new", sending: true, active: "two"}},
		{"old", "", &binding{operation: "old", sending: true, ended: "one", endedBeforeSend: "zero"}},
	} {
		err := tc.b.StopOperation(t.Context(), tc.id, tc.turn)
		require.That(t, errors.Is(err, driver.ErrBusy), err)
	}
}
