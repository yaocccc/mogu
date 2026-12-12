package catalog

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"time"
)

// LookupClientCreate distinguishes a new ID (sql.ErrNoRows) from a legacy ID
// without proof of the original client request (ErrConflict).
func (s *Store) LookupClientCreate(ctx context.Context, id string, request []byte) (v CreateDecision, err error) {
	err = checkClientCreate(ctx, s.db, id, s.Digest(request), &v)
	return
}

func checkClientCreate(ctx context.Context, q reader, id string, digest []byte, v *CreateDecision) error {
	var sum []byte
	var logicalID string
	err := q.QueryRowContext(ctx, `SELECT o.logical_id,o.stage,c.client_digest,coalesce(c.result,'') FROM operations o LEFT JOIN client_creates c USING(operation_id) WHERE o.operation_id=?`, id).Scan(&logicalID, &v.Stage, &sum, &v.ClientResult)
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
	return updateOne(s.db.ExecContext(ctx, `UPDATE client_creates SET result=? WHERE operation_id=? AND client_digest=? AND result='pending'`, result, id, s.Digest(request)))
}

func (s *Store) CheckTail(ctx context.Context, logicalID string) error {
	return noUnresolved(ctx, s.db, logicalID)
}

// Acknowledgement ends business waiting. It cannot release a create reservation,
// certify a native tail or grant a send. The safety fence and the status change
// are committed together. A duplicate is a read, including across connections.
func (s *Store) AcknowledgeOperation(ctx context.Context, id string) (Operation, error) {
	var op Operation
	err := s.write(ctx, func(tx *sql.Tx) error {
		o, _, err := readOperation(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case o.State == "acknowledged":
		case o.Kind == "create" && o.State == "create_unknown":
			// Discovery and late authenticated creation receipts still use the
			// actual create_unknown state and its intact native intent.
			err = fenceTail(ctx, tx, o)
		case validTransition(o, "acknowledged", ""):
			if err = fenceTail(ctx, tx, o); err == nil {
				err = updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage='acknowledged',updated=? WHERE operation_id=? AND stage=?`, time.Now().UnixMilli(), id, o.State))
			}
		default:
			return ErrConflict
		}
		if err == nil {
			op, _, err = readOperation(ctx, tx, id)
		}
		return err
	})
	return op, err
}

func fenceTail(ctx context.Context, tx *sql.Tx, o Operation) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO tail_fences(logical_id,operation_id) VALUES(?,?)`, o.LogicalID, o.ID)
	return err
}
