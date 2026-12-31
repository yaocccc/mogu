package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
)

// operationSequence orders successive receipts even if a late response races an
// event. Terminal states sort last; uncertain completion follows acceptance.
func operationSequence(state, reason string) uint64 {
	switch state {
	case "registered", "creating":
		return 1
	case "send_attempting":
		return 3
	case "unknown", "create_unknown":
		return 4
	case "accepted":
		if reason == "terminal_unknown" {
			return 6
		}
		return 5
	case "acknowledged":
		return 7
	default:
		return 8
	}
}

func statusOf(o catalog.Operation) proto.OperationStatus {
	v := proto.OperationStatus{
		Seq:         operationSequence(o.State, o.Reason),
		OperationID: o.ID,
		LogicalID:   o.LogicalID,
		State:       o.State,
		RouteID:     o.Route,
		Thinking:    o.Thinking,
		Reason:      o.Reason,
	}
	if o.Kind == "submit" {
		v.NativeReceipt = o.Receipt
		v.NotDelivered = o.NotDelivered
	}
	return v
}
