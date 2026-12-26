//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAbortDirectDeliveryStatus(t *testing.T) {
	e := queueEdgeFixture(t)
	h := openEdgePi(e).Session
	e.submit(h, e.pi, "run", "/fixture-hold", "accepted")
	// Identical text under different IDs is two deliveries; replay is not a third.
	first := e.submitNext(h, "first", "same text")
	second := e.submitNext(h, "second", "same text")
	require.That(t, first.State == "completed" && second.State == "completed" &&
		first.OperationID == "first" && second.OperationID == "second", first, second)
	require.That(t, e.submitNext(h, "first", "same text") == first, "lost first delivery receipt")
	m := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.Working.Active && len(s.Meta.PendingOperations) == 1
	}).Meta
	require.That(t, m.BindingEpoch != 0 && m.PendingOperations[0] == e.op("run"), m)
	e.requirePiDelivery(t, []string{"/fixture-hold", "same text", "same text"}, 1, 2)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &m.BindingEpoch}, nil)
	run := e.await(t, "run", "failed")
	require.That(t, run.Reason == "interrupted", run)
	waitFor(t, 3*time.Second, "idle snapshot and live row after abort", func() bool {
		m = e.w.snapshot(h).Meta
		if m.Busy || m.Working.Active || m.Status != proto.StatusIdle || len(m.PendingOperations) != 0 {
			return false
		}
		rows := liveList(e.w)
		return len(rows) == 1 && rows[0].Session == h && rows[0].Status == proto.StatusIdle
	})
	e.submitCompleted(t, h, e.pi, "later", "later")
	require.That(t, e.op("run") == run && e.op("first") == first && e.op("second") == second, "fresh turn changed old receipts")
	require.That(t, commands(t, e.root, "abort") == 1, "unexpected abort count")
	e.requirePiDelivery(t, []string{"/fixture-hold", "same text", "same text", "later"}, 1, 2)
}
