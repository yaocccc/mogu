package catalog

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// CheckDeleteAll runs before releasing a live writer and again after native
// validation.
func (s *Store) CheckDeleteAll(ctx context.Context, id string, expected NativeRef) error {
	ref, err := s.NativeRef(ctx, id)
	if err != nil {
		return err
	}
	if !ref.Present() || ref != expected {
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

// RecordDeletion records only a confirmed native deletion.
// Discovery alone can never supply this evidence.
func (s *Store) RecordDeletion(ctx context.Context, id string, k driver.NativeKey) error {
	return s.write(ctx, func(tx *writeTx) error {
		return tx.recordDeletion(id, k)
	})
}

func (tx *writeTx) recordDeletion(id string, k driver.NativeKey) error {
	// One statement, so list_move advances the list generation exactly once,
	// including when an archived session leaves the hidden list.
	tx.update(`UPDATE sessions SET availability='deleted',hidden=1
		WHERE logical_id=? AND native_key=? AND driver=? AND availability IN ('available','missing')`, id, keyID(k), k.Kind)
	// ':' and ';' are adjacent; delete only this owner's indexed key range.
	prefix := quietPrefix(id)
	tx.exec(`DELETE FROM meta WHERE key >= ? AND key < ?`, prefix+":", prefix+";")
	return tx.err
}
