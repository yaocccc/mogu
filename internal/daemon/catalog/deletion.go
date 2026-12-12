package catalog

import (
	"context"
	"database/sql"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CheckDeleteAll runs both before releasing a live writer and under all native
// leases. Member order is the stable native key order returned by Members.
func (s *Store) CheckDeleteAll(ctx context.Context, id string, expected []Member) error {
	ms, err := s.Members(ctx, id)
	if err != nil {
		return err
	}
	if len(ms) == 0 || !slices.Equal(ms, expected) {
		return ErrConflict
	}
	// Unlike a new write, deleting all members does not depend on reading
	// back the handoff prefix. Require the matching receipt and a terminal
	// operation before treating an accepted transfer as history-only debt.
	var busy bool
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM operations WHERE logical_id=? AND kind IN `+submitKinds+`
		AND stage IN ('registered','queued','send_attempting','accepted','unknown')
	) OR EXISTS(
		SELECT 1 FROM transfers t WHERE t.logical_id=? AND (
			t.result IN ('attempting','unknown') OR t.result='accepted' AND NOT EXISTS(
				SELECT 1 FROM operations o WHERE o.logical_id=t.logical_id AND o.operation_id=t.operation_id
				AND o.kind='submit:next' AND o.stage IN ('completed','failed')
				AND o.native_receipt<>'' AND o.native_receipt=t.native_receipt
			)
		)
	)`, id, id).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrUnresolved
	}
	return noUncertainDelivery(ctx, s.db, id)
}

// RecordMemberDeletion records only a confirmed native deletion. Keep a
// partially deleted conversation visible so a fresh confirmation can finish
// the remaining members. Discovery alone can never supply this evidence.
func (s *Store) RecordMemberDeletion(ctx context.Context, id string, k driver.NativeKey, count int) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		err := updateOne(tx.ExecContext(ctx, `UPDATE native_sessions SET availability='deleted'
			WHERE logical_id=? AND native_key=? AND driver=? AND availability IN ('available','missing')
			AND (SELECT count(*) FROM native_sessions WHERE logical_id=?)=?`, id, keyID(k), k.Kind, id, count))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE logical_sessions SET hidden=1 WHERE logical_id=? AND NOT `+restorable, id)
		return err
	})
}
