package catalog

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// RecordDraft pins the authenticated Open response after RecordCreateLease,
// before replying or dispatching. It does not publish or finish the create.
func (s *Store) RecordDraft(ctx context.Context, op, instance string, m driver.Metadata) error {
	_, err := s.recordCreate(ctx, op, instance, m, reserveDraft)
	return err
}

// CommitDraftTail restores ownership solely for settlement, never delivery.
// The caller must first obtain an independent idle proof for this exact key.
// A reservation, first send attempt or human acknowledgement alone is not
// enough. The ordinary ResolveTurn evidence and receipt checks still apply.
func (s *Store) CommitDraftTail(ctx context.Context, op, instance string, m driver.Metadata) (Logical, error) {
	return s.recordCreate(ctx, op, instance, m, publishDraftTail)
}

const hasDispatchedTail = `SELECT EXISTS(
	SELECT 1 FROM operations o JOIN native_dispatch d USING(operation_id)
	WHERE o.logical_id=? AND o.kind IN ` + submitKinds + ` AND d.origin_id='' AND d.dispatched>0
	AND (o.stage='accepted' OR (o.stage='acknowledged' AND EXISTS(
		SELECT 1 FROM tail_fences f WHERE f.logical_id=o.logical_id AND f.operation_id=o.operation_id))))`

// A scan of this exact creation response is not a competing candidate.
// With no authenticated response (NULL), even one observation is ambiguous.
const hasDraftCandidates = `SELECT EXISTS(SELECT 1 FROM uncertain_candidates c JOIN operations o USING(operation_id)
	WHERE c.operation_id=? AND c.native_key IS NOT o.target_native)`

// CheckDraftDiscard fences removal. The actor must separately prove that the
// writer stopped and the selected file is still its own empty shell.
func (s *Store) CheckDraftDiscard(ctx context.Context, op string) error {
	return s.write(ctx, func(tx *writeTx) error {
		if err := tx.checkDraftDiscard(op); err != nil {
			return err
		}
		tx.require(false, ErrConflict, hasDraftCandidates, op)
		return tx.err
	})
}

// Recheck delivery in the transaction closing the reservation. The client's
// create result is independent of whether a submission is still in flight.
func (tx *writeTx) checkDraftDiscard(op string) error {
	i, _, err := tx.format.scanIntent(tx.raw.QueryRowContext(tx.ctx, intentSelect+` WHERE i.operation_id=? AND o.stage='creating'`, op))
	if err != nil {
		return err
	}
	if i.ReservedPath == "" {
		return ErrConflict
	}
	tx.require(true, ErrUnresolved, `SELECT `+mutationSettled+` AND NOT EXISTS(
		SELECT 1 FROM tail_fences WHERE logical_id=l.logical_id
	) FROM logical_sessions l WHERE l.logical_id=?`, i.LogicalID)
	return tx.err
}
