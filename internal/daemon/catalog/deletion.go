package catalog

import (
	"context"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CheckDeleteAll runs before releasing a live writer and again after native
// validation. Member order is the stable native key order returned by Members.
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
	if err := checkPredicate(ctx, s.rd, false, ErrUnresolved, `SELECT EXISTS(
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
	)`, id, id); err != nil {
		return err
	}
	return noUncertainDelivery(ctx, s.rd, id)
}

// RecordMemberDeletion records only a confirmed native deletion. Keep a
// partially deleted conversation visible so a fresh confirmation can finish
// the remaining members. Discovery alone can never supply this evidence.
func (s *Store) RecordMemberDeletion(ctx context.Context, id string, k driver.NativeKey, count int) error {
	return s.write(ctx, func(tx *writeTx) error {
		return tx.recordMemberDeletion(id, k, count)
	})
}

func (tx *writeTx) recordMemberDeletion(id string, k driver.NativeKey, count int) error {
	tx.update(`UPDATE native_sessions SET availability='deleted'
		WHERE logical_id=? AND native_key=? AND driver=? AND availability IN ('available','missing')
		AND (SELECT count(*) FROM native_sessions WHERE logical_id=?)=?`, id, keyID(k), k.Kind, id, count)
	// Removing the last member also removes an archive from pagination.
	// The normal list_move trigger only fires when hidden actually changes.
	tx.exec(`UPDATE list_clock SET generation=generation+1 WHERE EXISTS (
		SELECT 1 FROM logical_sessions WHERE logical_id=? AND state='visible' AND hidden=1 AND NOT `+restorable+`)`, id)
	tx.exec(`UPDATE logical_sessions SET hidden=1 WHERE logical_id=? AND NOT `+restorable, id)
	return tx.err
}
