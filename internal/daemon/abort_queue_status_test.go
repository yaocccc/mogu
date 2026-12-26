//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAbortQueueStatus(t *testing.T) {
	t.Parallel()
	e := piEdgeFixture(t)
	h := openEdgePi(e).Session
	e.submit(h, e.pi, "run", "/fixture-hold", "accepted")
	e.submit(h, e.pi, "drop", "same text", "queued")
	e.submit(h, e.pi, "keep", "same text", "queued")
	m := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.Working.Active && len(s.Meta.PendingOperations) == 3
	}).Meta
	require.That(t, m.BindingEpoch != 0, "missing Pi binding epoch")
	e.requirePiInputs(t, "/fixture-hold")
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &m.BindingEpoch}, nil)
	run := e.await(t, "run", "failed")
	require.That(t, run.Reason == "interrupted", run)
	waitFor(t, 3*time.Second, "idle snapshot and live row with paused queue", func() bool {
		m = e.w.snapshot(h).Meta
		if m.Busy || m.Working.Active || m.Status != proto.StatusIdle || !m.QueuePaused {
			return false
		}
		rows := liveList(e.w)
		return len(rows) == 1 && rows[0].Session == h && rows[0].Status == proto.StatusIdle
	})
	require.That(t, len(m.PendingOperations) == 2 && len(m.QueuedPreviews) == 2, m)
	for i, id := range []string{"drop", "keep"} {
		op := m.PendingOperations[i]
		require.That(t, op.OperationID == id && op.State == "queued" && m.QueuedPreviews[id].Text == "same text", op, m.QueuedPreviews)
	}

	// Cancellation targets one operation, even for identical pending texts.
	e.w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: h, OperationID: "drop"}, nil)
	dropped := e.await(t, "drop", "cancelled")
	e.submit(h, e.pi, "later", "later", "queued")
	m = e.w.snapshot(h).Meta
	require.That(t, m.QueuePaused && len(m.QueuedPreviews) == 2 && m.QueuedPreviews["keep"].Text == "same text" && m.QueuedPreviews["later"].Text == "later", m)
	e.requirePiInputs(t, "/fixture-hold")
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	e.await(t, "keep", "completed")
	e.await(t, "later", "completed")
	require.That(t, e.op("run") == run && e.op("drop") == dropped, "fresh turn changed old receipts")
	e.requirePiInputs(t, "/fixture-hold", "same text", "later")
}
