package daemon

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestStatusOfSequenceAndFields(t *testing.T) {
	cases := []struct {
		kind    string
		state   string
		reason  string
		wantSeq uint64
	}{
		{"submit", "registered", "", 1},
		{"create", "creating", "", 1},
		{"submit", "send_attempting", "", 3},
		{"submit", "unknown", "writer_closed", 4},
		{"submit", "unknown", "terminal_unknown", 4},
		{"create", "create_unknown", "", 4},
		{"submit", "accepted", "", 5},
		{"submit", "accepted", "other", 5},
		{"submit", "accepted", "terminal_unknown", 6},
		{"submit", "acknowledged", "", 7},
		{"submit", "acknowledged", "terminal_unknown", 7},
		{"submit", "completed", "", 8},
		{"submit", "failed", "not_accepted", 8},
		{"submit", "interrupted_unsent", "daemon_restarted", 8},
		{"create", "not_written", "", 8},
		{"submit", "", "terminal_unknown", 8},
		{"submit", "future_terminal", "", 8},
	}
	for _, tc := range cases {
		op := catalog.Operation{
			ID: "op-1", LogicalID: "log-1", Kind: tc.kind, Intent: "next",
			Route: "inst/model", Thinking: "high", State: tc.state, Reason: tc.reason,
			Delegated: true, ResultDigest: "digest", EvidenceAfter: 42,
		}
		want := proto.OperationStatus{
			Seq: tc.wantSeq, OperationID: "op-1", LogicalID: "log-1",
			State: tc.state, RouteID: "inst/model", Thinking: "high", Reason: tc.reason,
		}
		got := statusOf(op)
		require.That(t, got == want, tc, got, want)
	}
}

func TestStatusOfSubmitOnlyFields(t *testing.T) {
	base := catalog.Operation{
		ID: "op-1", LogicalID: "log-1", Intent: "steer", Route: "inst/model", Thinking: "high",
		State: "failed", Reason: "denied", Receipt: "native-1", NotDelivered: true,
	}
	cases := []struct {
		kind      string
		state     string
		notDel    bool
		wantSeq   uint64
		wantRec   string
		wantNotDl bool
	}{
		{"submit", "failed", true, 8, "native-1", true},
		{"submit", "accepted", false, 5, "native-1", false},
		{"create", "failed", true, 8, "", false},
		{"", "failed", true, 8, "", false},
		{"submit:next", "failed", true, 8, "", false},
	}
	for _, tc := range cases {
		op := base
		op.Kind, op.State, op.NotDelivered = tc.kind, tc.state, tc.notDel
		want := proto.OperationStatus{
			Seq: tc.wantSeq, OperationID: "op-1", LogicalID: "log-1",
			State: tc.state, RouteID: "inst/model", Thinking: "high", Reason: "denied",
			NativeReceipt: tc.wantRec, NotDelivered: tc.wantNotDl,
		}
		got := statusOf(op)
		require.That(t, got == want, tc, got, want)
	}
}

func TestStatusOfLifecycleOrder(t *testing.T) {
	paths := []struct {
		name string
		ops  []catalog.Operation
	}{
		{"submit normal and uncertain completion", []catalog.Operation{
			{Kind: "submit", State: "registered"},
			{Kind: "submit", State: "send_attempting"},
			{Kind: "submit", State: "accepted"},
			{Kind: "submit", State: "accepted", Reason: "terminal_unknown"},
			{Kind: "submit", State: "acknowledged"},
			{Kind: "submit", State: "completed"},
		}},
		{"submit unknown recovery", []catalog.Operation{
			{Kind: "submit", State: "registered"},
			{Kind: "submit", State: "send_attempting"},
			{Kind: "submit", State: "unknown"},
			{Kind: "submit", State: "accepted", Reason: "terminal_unknown"},
			{Kind: "submit", State: "acknowledged"},
			{Kind: "submit", State: "failed"},
		}},
		{"create lifecycle", []catalog.Operation{
			{Kind: "create", State: "creating"},
			{Kind: "create", State: "create_unknown"},
			{Kind: "create", State: "acknowledged"},
			{Kind: "create", State: "not_written"},
		}},
	}
	for _, tc := range paths {
		var prev uint64
		for _, op := range tc.ops {
			seq := statusOf(op).Seq
			require.That(t, seq > prev, tc.name, op.State, op.Reason, prev, seq)
			prev = seq
		}
	}
}

func TestPendingOperationsCache(t *testing.T) {
	// Six states stay pending; all others are not retained.
	var h handle
	for _, tc := range []struct {
		kind, state string
		wantPending bool
	}{
		{"create", "creating", true},
		{"create", "create_unknown", true},
		{"submit", "registered", true},
		{"submit", "send_attempting", true},
		{"submit", "accepted", true},
		{"submit", "unknown", true},
		{"submit", "completed", false},
		{"submit", "failed", false},
		{"submit", "acknowledged", false},
		{"submit", "interrupted_unsent", false},
		{"create", "not_written", false},
		{"submit", "", false},
		{"submit", "future_terminal", false},
	} {
		h.routes.pending = nil
		h.routes.presentation.read = evidenceCurrent
		op := catalog.Operation{ID: "op-" + tc.state, LogicalID: "log-1", Kind: tc.kind, State: tc.state}
		got := h.cacheOperation(op)
		require.That(t, got == statusOf(op) && h.routes.presentation.read == evidenceDirty, tc, got, h.routes.presentation.read)
		if tc.wantPending {
			require.That(t, slices.Equal(h.routes.pending, []proto.OperationStatus{got}), tc, h.routes.pending)
		} else {
			require.That(t, len(h.routes.pending) == 0, tc, h.routes.pending)
		}
	}

	// Copy-on-write isolation (including spare capacity), order preservation, and no-op reuse.
	backing := make([]proto.OperationStatus, 1, 3)
	first := statusOf(catalog.Operation{ID: "a", LogicalID: "log-1", Kind: "submit", State: "registered"})
	sentinel := proto.OperationStatus{OperationID: "sentinel"}
	backing[0] = first
	spare := backing[:2]
	spare[1] = sentinel

	h = handle{}
	h.routes.pending = backing
	h.routes.presentation.read = evidenceLoading
	snap0 := h.routes.pending

	// Append must not write into old backing's spare capacity.
	b := h.cacheOperation(catalog.Operation{ID: "b", LogicalID: "log-1", Kind: "submit", State: "send_attempting"})
	require.That(t, h.routes.presentation.read == evidenceInvalidated, h.routes.presentation.read)
	require.That(t, spare[1] == sentinel && slices.Equal(snap0, []proto.OperationStatus{first}), spare, snap0)
	require.That(t, slices.Equal(h.routes.pending, []proto.OperationStatus{first, b}), h.routes.pending)

	// Same value and deleting a missing ID reuse the original slice.
	sameRef := h.routes.pending
	h.cacheOperation(catalog.Operation{ID: "b", LogicalID: "log-1", Kind: "submit", State: "send_attempting"})
	require.That(t, len(h.routes.pending) == 2 && &h.routes.pending[0] == &sameRef[0], "same value allocated")
	h.cacheOperation(catalog.Operation{ID: "missing", LogicalID: "log-1", Kind: "submit", State: "completed"})
	require.That(t, len(h.routes.pending) == 2 && &h.routes.pending[0] == &sameRef[0], "missing delete allocated")

	// Replace by ID preserves first-appearance order without mutating prior snapshot.
	snap1 := h.routes.pending
	a2 := h.cacheOperation(catalog.Operation{ID: "a", LogicalID: "log-1", Kind: "submit", State: "accepted", Receipt: "t1"})
	require.That(t, &h.routes.pending[0] != &snap1[0], "replace mutated prior slice")
	require.That(t, slices.Equal(snap1, []proto.OperationStatus{first, b}), snap1)
	require.That(t, slices.Equal(h.routes.pending, []proto.OperationStatus{a2, b}), h.routes.pending)

	// Delete by ID preserves remaining order without mutating prior snapshot.
	c := h.cacheOperation(catalog.Operation{ID: "c", LogicalID: "log-1", Kind: "create", State: "create_unknown"})
	snap2 := h.routes.pending
	doneB := h.cacheOperation(catalog.Operation{ID: "b", LogicalID: "log-1", Kind: "submit", State: "completed"})
	require.That(t, doneB.State == "completed" && doneB.Seq == 8, doneB)
	require.That(t, slices.Equal(snap2, []proto.OperationStatus{a2, b, c}), snap2)
	require.That(t, slices.Equal(h.routes.pending, []proto.OperationStatus{a2, c}), h.routes.pending)
}

func TestDeliveryPendingQueries(t *testing.T) {
	cases := []struct {
		name           string
		pending        []proto.OperationStatus
		wantUnresolved bool
		wantUnknown    bool
	}{
		{"empty", nil, false, false},
		{"in-flight normal", []proto.OperationStatus{
			{State: "creating"}, {State: "registered"}, {State: "send_attempting"}, {State: "accepted", Reason: "other"},
		}, false, false},
		{"unknown submit", []proto.OperationStatus{{State: "unknown", Reason: "writer_closed"}}, true, true},
		{"accepted terminal_unknown", []proto.OperationStatus{{State: "accepted", Reason: "terminal_unknown"}}, true, true},
		{"any state terminal_unknown", []proto.OperationStatus{{State: "registered", Reason: "terminal_unknown"}}, true, true},
		{"create_unknown only", []proto.OperationStatus{{State: "create_unknown"}}, false, true},
		{"create_unknown with terminal_unknown", []proto.OperationStatus{{State: "create_unknown", Reason: "terminal_unknown"}}, true, true},
		{"create_unknown before unknown", []proto.OperationStatus{{State: "create_unknown"}, {State: "unknown"}}, true, true},
		{"accepted terminal_unknown before create_unknown", []proto.OperationStatus{{State: "accepted", Reason: "terminal_unknown"}, {State: "create_unknown"}}, true, true},
	}
	for _, tc := range cases {
		d := routeDelivery{pending: tc.pending}
		require.That(t, d.unresolved() == tc.wantUnresolved && d.hasUnknown() == tc.wantUnknown,
			tc.name, d.unresolved(), d.hasUnknown())
	}
}
