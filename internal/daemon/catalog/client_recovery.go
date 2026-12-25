package catalog

import (
	"context"
	"crypto/hmac"
	"time"
)

// LookupClientCreate distinguishes a new ID (sql.ErrNoRows) from an ID
// without proof of the original client request (ErrConflict).
func (s *Store) LookupClientCreate(ctx context.Context, id string, request []byte) (v CreateDecision, err error) {
	err = checkClientCreate(ctx, s.rd, id, s.Digest(request), &v)
	return
}

func checkClientCreate(ctx context.Context, q reader, id string, digest []byte, v *CreateDecision) error {
	var sum []byte
	var logicalID string
	err := q.QueryRowContext(ctx, `SELECT logical_id,stage,client_digest,coalesce(client_result,'') FROM operations WHERE operation_id=?`, id).Scan(&logicalID, &v.Stage, &sum, &v.ClientResult)
	if err != nil {
		return err
	}
	if !hmac.Equal(sum, digest) {
		return ErrConflict
	}
	v.Logical, err = get(ctx, q, logicalID)
	return err
}

// FinishClientCreate records the result after startup and route configuration,
// not merely after the native identity was observed. A crash in this gap is
// ambiguous. In particular, replay must not turn it into a fresh attempt.
func (s *Store) FinishClientCreate(ctx context.Context, id string, request []byte, opened bool) error {
	result := "unconfirmed"
	if opened {
		result = "opened"
	}
	return updateOne(s.db.ExecContext(ctx, `UPDATE operations SET client_result=? WHERE operation_id=? AND client_digest=? AND client_result='pending'`, result, id, s.Digest(request)))
}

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
