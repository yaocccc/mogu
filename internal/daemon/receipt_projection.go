package daemon

import (
	"slices"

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

func operationPending(state string) bool {
	switch state {
	case "creating", "create_unknown", "registered", "send_attempting", "accepted", "unknown":
		return true
	default:
		return false
	}
}

// updatePendingOperations maintains the snapshot-shared pending slice by
// operation ID, preserving first-appearance order and copy-on-write isolation.
func updatePendingOperations(pending []proto.OperationStatus, status proto.OperationStatus) []proto.OperationStatus {
	i := slices.IndexFunc(pending, func(v proto.OperationStatus) bool { return v.OperationID == status.OperationID })
	if operationPending(status.State) {
		if i < 0 {
			return append(slices.Clip(pending), status)
		}
		if pending[i] == status {
			return pending
		}
		next := slices.Clone(pending)
		next[i] = status
		return next
	}
	if i < 0 {
		return pending
	}
	return slices.Delete(slices.Clone(pending), i, i+1)
}

// operationStatusUnresolved reports uncertain delivery states that fence
// mutations. create_unknown is handled separately by hasUnknown so an
// unconfirmed creation does not trigger unresolved on its own.
func operationStatusUnresolved(o proto.OperationStatus) bool {
	return o.State == "unknown" || o.Reason == "terminal_unknown"
}

func (d *routeDelivery) unresolved() bool {
	return slices.ContainsFunc(d.pending, operationStatusUnresolved)
}

func (d *routeDelivery) hasUnknown() bool {
	return slices.ContainsFunc(d.pending, func(o proto.OperationStatus) bool {
		return operationStatusUnresolved(o) || o.State == "create_unknown"
	})
}
