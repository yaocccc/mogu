package catalog

import (
	"context"
	"time"
)

func (s *Store) CheckTail(ctx context.Context, logicalID string) error {
	return noUncertainDelivery(ctx, s.rd, logicalID)
}

// Acknowledgement ends business waiting. It cannot release a create reservation,
// certify a native tail or grant a send. The safety fence and the status change
// are committed together. A duplicate is a read, including across connections.
func (s *Store) AcknowledgeOperation(ctx context.Context, id string) (Operation, error) {
	var op Operation
	err := s.write(ctx, func(tx *writeTx) error {
		o := tx.operation(id)
		switch {
		case o.State == "acknowledged":
		case o.Kind == "create" && o.State == "create_unknown":
			// Keep the durable creation intent for discovery and late replies.
			tx.fenceTail(o)
		case validTransition(o, "acknowledged", ""):
			tx.fenceTail(o)
			tx.update(`UPDATE operations SET stage='acknowledged',updated=? WHERE operation_id=? AND stage=?`, time.Now().UnixMilli(), id, o.State)
		default:
			return ErrConflict
		}
		op = tx.operation(id)
		return tx.err
	})
	return op, err
}

// A second fence for the same operation is a conflict, never a no-op.
func (tx *writeTx) fenceTail(o Operation) {
	tx.update(`UPDATE operations SET tail_fenced=1 WHERE operation_id=? AND logical_id=? AND tail_fenced=0`, o.ID, o.LogicalID)
}
