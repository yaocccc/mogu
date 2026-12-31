package daemon

import (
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
