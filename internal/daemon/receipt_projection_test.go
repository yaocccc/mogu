package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestStatusOfSequenceAndFields(t *testing.T) {
	cases := []struct {
		name string
		op   catalog.Operation
		want proto.OperationStatus
	}{
		{
			name: "registered submit",
			op: catalog.Operation{
				ID: "op-reg", LogicalID: "log-1", Kind: "submit", Intent: "next",
				Route: "inst/model", Thinking: "high", State: "registered",
			},
			want: proto.OperationStatus{
				Seq: 1, OperationID: "op-reg", LogicalID: "log-1",
				State: "registered", RouteID: "inst/model", Thinking: "high",
			},
		},
		{
			name: "creating draft",
			op: catalog.Operation{
				ID: "op-create", LogicalID: "log-1", Kind: "create", State: "creating",
			},
			want: proto.OperationStatus{
				Seq: 1, OperationID: "op-create", LogicalID: "log-1", State: "creating",
			},
		},
		{
			name: "send_attempting submit",
			op: catalog.Operation{
				ID: "op-send", LogicalID: "log-1", Kind: "submit", Intent: "steer",
				Route: "inst/model", Thinking: "low", State: "send_attempting",
			},
			want: proto.OperationStatus{
				Seq: 3, OperationID: "op-send", LogicalID: "log-1",
				State: "send_attempting", RouteID: "inst/model", Thinking: "low",
			},
		},
		{
			name: "unknown submit",
			op: catalog.Operation{
				ID: "op-unk", LogicalID: "log-1", Kind: "submit",
				Route: "inst/model", State: "unknown", Reason: "writer_closed",
			},
			want: proto.OperationStatus{
				Seq: 4, OperationID: "op-unk", LogicalID: "log-1",
				State: "unknown", RouteID: "inst/model", Reason: "writer_closed",
			},
		},
		{
			name: "unknown with terminal_unknown reason stays seq 4",
			op: catalog.Operation{
				ID: "op-unk-tu", LogicalID: "log-1", Kind: "submit",
				State: "unknown", Reason: "terminal_unknown",
			},
			want: proto.OperationStatus{
				Seq: 4, OperationID: "op-unk-tu", LogicalID: "log-1",
				State: "unknown", Reason: "terminal_unknown",
			},
		},
		{
			name: "create_unknown",
			op: catalog.Operation{
				ID: "op-cu", LogicalID: "log-2", Kind: "create", State: "create_unknown",
			},
			want: proto.OperationStatus{
				Seq: 4, OperationID: "op-cu", LogicalID: "log-2", State: "create_unknown",
			},
		},
		{
			name: "accepted submit",
			op: catalog.Operation{
				ID: "op-acc", LogicalID: "log-1", Kind: "submit",
				Route: "inst/model", Thinking: "medium", State: "accepted", Receipt: "turn-1",
			},
			want: proto.OperationStatus{
				Seq: 5, OperationID: "op-acc", LogicalID: "log-1",
				State: "accepted", RouteID: "inst/model", Thinking: "medium", NativeReceipt: "turn-1",
			},
		},
		{
			name: "accepted submit with unrelated reason stays seq 5",
			op: catalog.Operation{
				ID: "op-acc-other", LogicalID: "log-1", Kind: "submit",
				State: "accepted", Receipt: "turn-2", Reason: "other",
			},
			want: proto.OperationStatus{
				Seq: 5, OperationID: "op-acc-other", LogicalID: "log-1",
				State: "accepted", NativeReceipt: "turn-2", Reason: "other",
			},
		},
		{
			name: "accepted submit with terminal_unknown",
			op: catalog.Operation{
				ID: "op-acc-tu", LogicalID: "log-1", Kind: "submit",
				Route: "inst/model", State: "accepted", Receipt: "turn-3", Reason: "terminal_unknown",
			},
			want: proto.OperationStatus{
				Seq: 6, OperationID: "op-acc-tu", LogicalID: "log-1",
				State: "accepted", RouteID: "inst/model", NativeReceipt: "turn-3", Reason: "terminal_unknown",
			},
		},
		{
			name: "acknowledged submit",
			op: catalog.Operation{
				ID: "op-ack", LogicalID: "log-1", Kind: "submit",
				State: "acknowledged", Receipt: "turn-4",
			},
			want: proto.OperationStatus{
				Seq: 7, OperationID: "op-ack", LogicalID: "log-1",
				State: "acknowledged", NativeReceipt: "turn-4",
			},
		},
		{
			name: "acknowledged with terminal_unknown reason stays seq 7",
			op: catalog.Operation{
				ID: "op-ack-tu", LogicalID: "log-1", Kind: "submit",
				State: "acknowledged", Receipt: "turn-5", Reason: "terminal_unknown",
			},
			want: proto.OperationStatus{
				Seq: 7, OperationID: "op-ack-tu", LogicalID: "log-1",
				State: "acknowledged", NativeReceipt: "turn-5", Reason: "terminal_unknown",
			},
		},
		{
			name: "completed terminal default seq",
			op: catalog.Operation{
				ID: "op-done", LogicalID: "log-1", Kind: "submit",
				Route: "inst/model", State: "completed", Receipt: "turn-6",
			},
			want: proto.OperationStatus{
				Seq: 8, OperationID: "op-done", LogicalID: "log-1",
				State: "completed", RouteID: "inst/model", NativeReceipt: "turn-6",
			},
		},
		{
			name: "failed submit with notDelivered",
			op: catalog.Operation{
				ID: "op-fail", LogicalID: "log-1", Kind: "submit",
				State: "failed", Reason: "not_accepted", NotDelivered: true,
			},
			want: proto.OperationStatus{
				Seq: 8, OperationID: "op-fail", LogicalID: "log-1",
				State: "failed", Reason: "not_accepted", NotDelivered: true,
			},
		},
		{
			name: "interrupted_unsent terminal default seq",
			op: catalog.Operation{
				ID: "op-int", LogicalID: "log-1", Kind: "submit",
				State: "interrupted_unsent", Reason: "daemon_restarted", NotDelivered: true,
			},
			want: proto.OperationStatus{
				Seq: 8, OperationID: "op-int", LogicalID: "log-1",
				State: "interrupted_unsent", Reason: "daemon_restarted", NotDelivered: true,
			},
		},
		{
			name: "not_written create terminal default seq",
			op: catalog.Operation{
				ID: "op-nw", LogicalID: "log-2", Kind: "create", State: "not_written",
			},
			want: proto.OperationStatus{
				Seq: 8, OperationID: "op-nw", LogicalID: "log-2", State: "not_written",
			},
		},
		{
			name: "empty and unrecognized states default to seq 8",
			op: catalog.Operation{
				ID: "op-empty", LogicalID: "log-3", Kind: "submit", State: "", Reason: "terminal_unknown",
			},
			want: proto.OperationStatus{
				Seq: 8, OperationID: "op-empty", LogicalID: "log-3", State: "", Reason: "terminal_unknown",
			},
		},
		{
			name: "future state defaults to seq 8",
			op: catalog.Operation{
				ID: "op-future", LogicalID: "log-3", Kind: "submit", State: "future_terminal",
			},
			want: proto.OperationStatus{
				Seq: 8, OperationID: "op-future", LogicalID: "log-3", State: "future_terminal",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := statusOf(tc.op)
			require.That(t, got == tc.want, "statusOf mismatch", got, tc.want)
		})
	}
}

func TestStatusOfSubmitOnlyFields(t *testing.T) {
	base := catalog.Operation{
		ID: "op-1", LogicalID: "log-1", Route: "inst/model", Thinking: "high",
		State: "failed", Reason: "denied", Receipt: "native-1", NotDelivered: true,
	}
	for _, tc := range []struct {
		name      string
		kind      string
		wantRec   string
		wantNotDl bool
	}{
		{name: "submit exposes receipt and notDelivered", kind: "submit", wantRec: "native-1", wantNotDl: true},
		{name: "create hides receipt and notDelivered", kind: "create", wantRec: "", wantNotDl: false},
		{name: "empty kind hides receipt and notDelivered", kind: "", wantRec: "", wantNotDl: false},
		{name: "raw sql kind hides receipt and notDelivered", kind: "submit:next", wantRec: "", wantNotDl: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := base
			op.Kind = tc.kind
			got := statusOf(op)
			want := proto.OperationStatus{
				Seq: 8, OperationID: "op-1", LogicalID: "log-1",
				State: "failed", RouteID: "inst/model", Thinking: "high", Reason: "denied",
				NativeReceipt: tc.wantRec, NotDelivered: tc.wantNotDl,
			}
			require.That(t, got == want, "submit-only projection mismatch", got, want)
		})
	}
}

func TestStatusOfLifecycleOrder(t *testing.T) {
	paths := []struct {
		name string
		ops  []catalog.Operation
	}{
		{
			name: "submit normal and uncertain completion",
			ops: []catalog.Operation{
				{Kind: "submit", State: "registered"},
				{Kind: "submit", State: "send_attempting"},
				{Kind: "submit", State: "accepted"},
				{Kind: "submit", State: "accepted", Reason: "terminal_unknown"},
				{Kind: "submit", State: "acknowledged"},
				{Kind: "submit", State: "completed"},
			},
		},
		{
			name: "submit unknown recovery",
			ops: []catalog.Operation{
				{Kind: "submit", State: "registered"},
				{Kind: "submit", State: "send_attempting"},
				{Kind: "submit", State: "unknown"},
				{Kind: "submit", State: "accepted", Reason: "terminal_unknown"},
				{Kind: "submit", State: "acknowledged"},
				{Kind: "submit", State: "failed"},
			},
		},
		{
			name: "create lifecycle",
			ops: []catalog.Operation{
				{Kind: "create", State: "creating"},
				{Kind: "create", State: "create_unknown"},
				{Kind: "create", State: "acknowledged"},
				{Kind: "create", State: "not_written"},
			},
		},
	}
	for _, tc := range paths {
		t.Run(tc.name, func(t *testing.T) {
			var prev uint64
			for _, op := range tc.ops {
				seq := statusOf(op).Seq
				require.That(t, seq > prev, "non-increasing sequence", op.State, op.Reason, prev, seq)
				prev = seq
			}
		})
	}
}
