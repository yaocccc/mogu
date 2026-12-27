package catalog

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const idleTurnCandidate = `kind IN ` + submitKinds + ` AND ((stage='accepted' AND error_category='terminal_unknown') OR (stage='acknowledged' AND tail_fenced=1))`

const turnCandidateSelect = opSelect + ` WHERE logical_id=? AND ` + idleTurnCandidate

func (s *Store) TurnCandidates(ctx context.Context, id string) ([]Operation, error) {
	return collect(ctx, s.rd, nil, operation, turnCandidateSelect+` ORDER BY rowid`, id)
}

const dispatchedNext = `kind='submit:next' AND dispatched_at IS NOT NULL AND stage<>'not_delivered'`
const branchWindowLimit = 128

// BranchWindow returns possible owners, not permission to settle them. Use
// the same independent dispatch boundary as ResolveTurn. Settlement and fence
// removal must not shift slots; legacy rows without dispatch times still
// compete at their registration time, but cannot displace a dispatched next.
func (s *Store) BranchWindow(ctx context.Context, id string) ([]Operation, error) {
	ops, err := collect(ctx, s.rd, nil, operation, opSelect+` WHERE logical_id=? AND kind IN `+submitKinds+`
		AND stage NOT IN ('not_delivered','interrupted_unsent','registered')
		AND rowid >= coalesce((SELECT max(rowid) FROM operations WHERE logical_id=? AND `+dispatchedNext+`),0)
		ORDER BY rowid LIMIT ?`, id, id, branchWindowLimit+1)
	if err != nil || len(ops) == 0 || len(ops) > branchWindowLimit || ops[0].Intent != "next" {
		return nil, err // No positive evidence from an orphan or truncated run.
	}
	return ops, nil
}

// ResolveTurn accepts evidence for exactly the persisted receipt and member.
// The caller revalidates the idle proof before committing the evidence.
func (s *Store) ResolveTurn(ctx context.Context, key driver.NativeKey, op Operation, out driver.TurnOutcome) (Operation, error) {
	var changed Operation
	proof := s.format.Policy(key.Kind).IdleEvidence
	if !validKey(key) || (proof != driver.BranchEvidence && proof != driver.ReceiptEvidence) {
		return changed, ErrConflict
	}
	// Branch proofs address the operation itself. A receipt lookup cannot
	// authenticate an accepted submission without a native turn ID.
	if proof == driver.ReceiptEvidence && op.State == "accepted" && op.Receipt == "" {
		return changed, ErrConflict
	}
	to, reason := "failed", ""
	switch out {
	case driver.TurnCompleted:
		to = "completed"
	case driver.TurnFailed:
		reason = "turn_failed"
	case driver.TurnInterrupted, driver.TurnInProgress:
		reason = "interrupted"
	case driver.NoTurnEvidence:
		// A readable thread without a matching turn can discharge a user-
		// acknowledged fence, never settle an unacknowledged operation.
		if op.State != "acknowledged" {
			return changed, ErrConflict
		}
	default:
		return changed, ErrConflict
	}
	err := s.write(ctx, func(tx *writeTx) error {
		err := checkPredicate(ctx, tx.raw, true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM operations WHERE operation_id=? AND logical_id=? AND stage=? AND native_receipt=? AND `+idleTurnCandidate+` AND EXISTS(SELECT 1 FROM sessions n WHERE n.logical_id=operations.logical_id AND n.driver=? AND n.availability='available' AND n.native_key=?))`, op.ID, op.LogicalID, op.State, op.Receipt, key.Kind, keyID(key))
		if err != nil {
			return err
		}
		if op.State == "accepted" {
			// A branch tail has no turn ID. A later independent dispatch
			// may own it, even when both timestamps fall in the same millisecond.
			if proof == driver.BranchEvidence {
				tx.require(false, ErrConflict, `SELECT EXISTS(SELECT 1 FROM operations
					WHERE logical_id=? AND `+dispatchedNext+`
					AND rowid>(SELECT rowid FROM operations WHERE operation_id=?))`, op.LogicalID, op.ID)
			}
			tx.update(`UPDATE operations SET stage=?,error_category=?,updated=? WHERE operation_id=? AND stage='accepted'`, to, reason, time.Now().UnixMilli(), op.ID)
		}
		if op.State == "acknowledged" {
			tx.update(`UPDATE operations SET tail_fenced=0 WHERE operation_id=? AND logical_id=? AND tail_fenced=1`, op.ID, op.LogicalID)
		}
		changed = tx.operation(op.ID)
		return tx.err
	})
	return changed, err
}
