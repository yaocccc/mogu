package tui

import (
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestTabRememberStatusBoundsSettledAndPreservesActive(t *testing.T) {
	t.Parallel()
	tb := newTab()
	tb.logicalID = "logical-1"
	tb.sendingOp = "sending-op"
	tb.operations = map[string]proto.OperationStatus{
		"tracked-op": {OperationID: "tracked-op", State: "accepted", Seq: 1},
	}
	tb.snapshot.Meta.PendingOperations = []proto.OperationStatus{
		{OperationID: "pending-op", State: "queued", Seq: 2},
	}
	tb.unsent = map[string]echo{"unsent-op": {draft: "hello"}}
	tb.uncertain = map[string]echo{"uncertain-op": {draft: "maybe"}}

	tb.rememberStatus(proto.OperationStatus{OperationID: "tracked-op", State: "accepted", Seq: 1})
	tb.rememberStatus(proto.OperationStatus{OperationID: "pending-op", State: "queued", Seq: 2})
	tb.rememberStatus(proto.OperationStatus{OperationID: "sending-op", State: "send_attempting", Seq: 3})
	tb.rememberStatus(proto.OperationStatus{OperationID: "unsent-op", State: "queued", Seq: 4})
	tb.rememberStatus(proto.OperationStatus{OperationID: "uncertain-op", State: "unknown", Seq: 5})
	tb.rememberStatus(proto.OperationStatus{OperationID: "unknown-op", State: "unknown", Seq: 6})

	for i := 10; i < 400; i++ {
		tb.rememberStatus(proto.OperationStatus{
			OperationID: fmt.Sprintf("done-%03d", i),
			State:       "completed",
			Seq:         uint64(i),
		})
	}

	require.That(t, len(tb.latest) <= maxLatestOperations, len(tb.latest))
	// All active, pending, held, and uncertain entries survive pruning.
	for _, keep := range []string{"tracked-op", "pending-op", "sending-op", "unsent-op", "uncertain-op", "unknown-op", "done-399"} {
		_, ok := tb.latest[keep]
		require.That(t, ok, "missing protected operation:", keep)
	}
	// Oldest settled entries were evicted first.
	_, oldKept := tb.latest["done-010"]
	require.That(t, !oldKept, "oldest settled operation should have been pruned")
}
