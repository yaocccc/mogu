package catalog

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const idleTurnCandidate = `kind IN ` + submitKinds + ` AND ((stage='accepted' AND error_category='terminal_unknown') OR (stage='acknowledged' AND EXISTS(SELECT 1 FROM tail_fences f WHERE f.operation_id=operations.operation_id)))`

const turnCandidateSelect = opSelect + ` WHERE logical_id=? AND ` + idleTurnCandidate

func (s *Store) TurnCandidates(ctx context.Context, id string) ([]Operation, error) {
	return collect(ctx, s.rd, nil, operation, turnCandidateSelect, id)
}

// ResolveTurn accepts evidence for exactly the persisted receipt and member.
// The caller revalidates the idle proof before committing the evidence.
func (s *Store) ResolveTurn(ctx context.Context, key driver.NativeKey, op Operation, out driver.TurnOutcome) (Operation, error) {
	var changed Operation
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
		err := checkPredicate(ctx, tx.raw, true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM operations WHERE operation_id=? AND logical_id=? AND stage=? AND native_receipt=? AND `+idleTurnCandidate+` AND EXISTS(SELECT 1 FROM native_sessions n WHERE n.logical_id=operations.logical_id AND n.driver IN ('codex','pi') AND n.availability='available' AND n.native_key=?))`, op.ID, op.LogicalID, op.State, op.Receipt, keyID(key))
		if err != nil {
			return err
		}
		if op.State == "accepted" {
			tx.update(`UPDATE operations SET stage=?,error_category=?,updated=? WHERE operation_id=? AND stage='accepted'`, to, reason, time.Now().UnixMilli(), op.ID)
		}
		if op.State == "acknowledged" {
			tx.update(`DELETE FROM tail_fences WHERE logical_id=? AND operation_id=?`, op.LogicalID, op.ID)
		}
		changed = tx.operation(op.ID)
		return tx.err
	})
	return changed, err
}
