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
	SELECT 1 FROM operations
	WHERE logical_id=? AND kind IN ` + submitKinds + ` AND dispatched_at>0
	AND (stage='accepted' OR (stage='acknowledged' AND tail_fenced=1)))`

// A scan of this exact creation response is not a competing candidate.
// With no authenticated response (NULL), even one observation is ambiguous.
const hasDraftCandidates = `SELECT EXISTS(SELECT 1 FROM operations o, json_each(o.uncertain_keys) c
	WHERE o.operation_id=? AND c.value IS NOT o.target_native)`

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
	i, _, err := tx.format.scanIntent(tx.raw.QueryRowContext(tx.ctx, intentSelect+` AND o.operation_id=? AND o.stage='creating'`, op))
	if err != nil {
		return err
	}
	if i.ReservedPath == "" {
		return ErrConflict
	}
	tx.require(true, ErrUnresolved, `SELECT `+mutationSettled+` AND NOT EXISTS(
		SELECT 1 FROM operations WHERE logical_id=l.logical_id AND tail_fenced=1
	) FROM sessions l WHERE l.logical_id=?`, i.LogicalID)
	return tx.err
}
