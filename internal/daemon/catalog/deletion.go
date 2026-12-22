package catalog

import (
	"context"
	"database/sql"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CheckDeleteAll runs before releasing a live writer and again after native
// validation.
func (s *Store) CheckDeleteAll(ctx context.Context, id string, expected Member) error {
	m, err := s.CurrentMember(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if m != expected {
		return ErrConflict
	}
	if err := checkPredicate(ctx, s.rd, false, ErrUnresolved, `SELECT EXISTS(
		SELECT 1 FROM operations WHERE logical_id=? AND kind IN `+submitKinds+`
		AND stage IN `+inFlightSubmitStages+`
	)`, id); err != nil {
		return err
	}
	return noUncertainDelivery(ctx, s.rd, id)
}

// RecordMemberDeletion records only a confirmed native deletion.
// Discovery alone can never supply this evidence.
func (s *Store) RecordMemberDeletion(ctx context.Context, id string, k driver.NativeKey) error {
	return s.write(ctx, func(tx *writeTx) error {
		return tx.recordMemberDeletion(id, k)
	})
}

func (tx *writeTx) recordMemberDeletion(id string, k driver.NativeKey) error {
	tx.update(`UPDATE native_sessions SET availability='deleted'
		WHERE logical_id=? AND native_key=? AND driver=? AND availability IN ('available','missing')`, id, keyID(k), k.Kind)
	// Deleting an archived session removes it from pagination.
	// The normal list_move trigger only fires when hidden actually changes.
	tx.exec(`UPDATE list_clock SET generation=generation+1 WHERE EXISTS (
		SELECT 1 FROM logical_sessions WHERE logical_id=? AND state='visible' AND hidden=1 AND NOT `+restorable+`)`, id)
	tx.exec(`UPDATE logical_sessions SET hidden=1 WHERE logical_id=? AND NOT `+restorable, id)
	return tx.err
}
