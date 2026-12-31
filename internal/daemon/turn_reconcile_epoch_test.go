package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

// Capture the callback without running it: each test controls when the
// actor may consume the result relative to writer exit or epoch changes.
func nextCodexPost(t *testing.T, h *handle) func() {
	t.Helper()
	select {
	case job := <-h.jobs:
		return job
	case <-time.After(3 * time.Second):
		t.Fatal("no actor result")
		return nil
	}
}

func TestIdleTailWaitsForColdCommandsOpen(t *testing.T) {
	h := &handle{logicalID: "saved"}
	h.routes.control.phase = controlOpening
	_, ok := h.routes.reserveResume("worker")
	require.That(t, ok && !h.tailIdle(), "idle proof could race writer startup")

	// A failed open releases both reservations without installing a writer.
	h.routes.attachWriter(nil)
	h.routes.control = routeControl{}
	require.That(t, h.tailIdle(), "idle proof still blocked after failed open")

	// Writer release can finish before a pending stop callback.
	h.routes.stopping = true
	require.That(t, h.tailIdle(), "a late stop callback blocked reconciliation after release")
}

func TestReconcileCodexDiscardsPriorEpoch(t *testing.T) {
	ctx := t.Context()
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	f := drivertest.New(drivertest.Config{Kind: "codex"})
	cwd := t.TempDir()
	key := f.Seed("thread", cwd, "", nil)
	reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: f, Health: driver.Ready})
	require.NoError(t, err)
	l, _, err := idx.Observe(ctx, "cx", driver.Metadata{Key: key, CWD: cwd})
	require.NoError(t, err)
	_, _, err = idx.RegisterOperation(ctx, catalog.Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next"}, []byte("once"))
	require.NoError(t, err)
	for _, p := range [][3]string{{"registered", "send_attempting", ""}, {"send_attempting", "accepted", "turn"}} {
		_, err = idx.AdvanceOperation(ctx, "sent", p[0], p[1], p[2], "")
		require.NoError(t, err)
	}
	require.NoError(t, idx.RecoverOperations(ctx))
	require.NoError(t, f.SetTurnEvidence(key, "turn", driver.TurnInProgress))
	workerCtx, cancel := context.WithCancel(ctx)
	h := &handle{s: &Server{ctx: workerCtx, backends: reg, index: idx}, jobs: make(chan func()), logicalID: l.ID, nativeRef: catalog.NativeRef{Instance: "cx", Key: key, Availability: "available"}}
	defer func() { cancel(); h.ops.Wait() }()
	h.reconcileIdleTail()
	first := nextCodexPost(t, h)
	_, err = f.AcquireIdle(ctx, key)
	require.That(t, errors.Is(err, driver.ErrBusy), "proof released before actor commit", err)
	h.routes.epoch++ // a later binding came and went before the actor consumed this result
	first()
	second := nextCodexPost(t, h) // proof for the new generation; not yet committed
	op, err := idx.Operation(ctx, "sent")
	require.That(t, err == nil && op.State == "accepted" && op.Reason == "terminal_unknown", op, err)
	h.retired = true
	second()
	proof, err := f.AcquireIdle(ctx, key)
	require.That(t, err == nil, "probe leaked", err)
	proof.Close()
}
