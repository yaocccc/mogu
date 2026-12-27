//go:build linux

package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Stop forwarding at the binding boundary, not at the native state RPC.
// The real pump can finish an entire run before either idle sample.
type heldTurnDriver struct {
	driver.Driver
	driver.ExecutionPolicyProvider
	binding *heldTurnBinding
}

type heldTurnBinding struct {
	driver.Binding
	driver.IdleChecker
	driver.TurnWatermarker
	forward chan driver.Event
}

func (b *heldTurnBinding) Events() <-chan driver.Event { return b.forward }

func (d *heldTurnDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Driver.Open(ctx, req)
	if err != nil {
		return b, err
	}
	d.binding = &heldTurnBinding{b, b.(driver.IdleChecker), b.(driver.TurnWatermarker), make(chan driver.Event, 1)}
	d.binding.forward <- <-b.Events() // IdentityReady only
	return d.binding, nil
}

func TestPiBufferedRunBeforeIdle(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MOGU_TEST_DIR", root)
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	native, err := newNativePi(filepath.Join(root, "agent"), bin)
	require.NoError(t, err)
	d := &heldTurnDriver{Driver: native, ExecutionPolicyProvider: native}
	h := newCatalogActor(t, d).h
	h.file = ""
	r := &h.routes
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	op, _, err := h.s.index.RegisterOperation(ctx, catalog.Operation{ID: "original", LogicalID: h.logicalID, Intent: "next", Route: "route"}, []byte("once"))
	require.NoError(t, err)
	op, err = h.s.index.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", "")
	require.NoError(t, err)
	// The first run ended before its receipt. Drive a competing run using
	// the fixture's synchronous prompt (both lifecycle edges precede ACK).
	r.earlyEnd = map[string]driver.TurnOutcome{"": driver.TurnFailed}
	receipt, err := r.writer.Send(ctx, driver.Input{OperationID: "other", Text: "other"})
	require.That(t, err == nil && receipt.State == driver.Accepted, receipt, err)
	idle, err := r.writer.ConfirmIdle(ctx)
	require.That(t, err == nil && idle, "native pump not idle", err)
	op, err = h.s.index.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "", "")
	require.NoError(t, err)
	require.That(t, h.trackAccepted(op, ""))
	nextCodexPost(t, h)() // idle result, with no competing actor activity yet
	saved, err := h.s.index.Operation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, saved == op && r.settle != nil && !r.settle.inFlight && r.settle.retry != nil, "idle overtook buffered run", saved)

	for ended := false; !ended; {
		select {
		case ev, ok := <-d.binding.Binding.Events():
			require.That(t, ok, "binding exited before competing end")
			d.binding.forward <- ev
			nextCodexPost(t, h)()
			ended = ev.Kind == driver.TurnEnded
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	select {
	case <-r.settle.retryChan():
		h.probeRouteSettlement()
	case <-ctx.Done():
		t.Fatal("no settlement retry")
	}
	nextCodexPost(t, h)()
	saved, err = h.s.index.Operation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, r.settle == nil && len(r.turns) == 0 && saved.State == "accepted" && saved.Reason == "terminal_unknown" && !saved.NotDelivered, saved)
}
