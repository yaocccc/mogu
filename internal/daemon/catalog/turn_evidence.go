package catalog

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const idleTurnCandidate = `kind IN ` + submitKinds + ` AND ((stage='accepted' AND error_category='terminal_unknown') OR (stage='acknowledged' AND EXISTS(SELECT 1 FROM tail_fences f WHERE f.operation_id=operations.operation_id)))`

func (s *Store) TurnCandidates(ctx context.Context, id string) ([]Operation, error) {
	return s.turnCandidates(ctx, opSelect+` WHERE logical_id=? AND `+idleTurnCandidate, id)
}

func (s *Store) turnCandidates(ctx context.Context, query string, args ...any) ([]Operation, error) {
	return collect(ctx, s.db, nil, operation, query, args...)
}

// ResolveTurn accepts evidence for exactly the persisted receipt and member.
// The caller owns the native lease across evidence collection and commit.
func (s *Store) ResolveTurn(ctx context.Context, key driver.NativeKey, op Operation, out driver.TurnOutcome) (Operation, error) {
	return s.resolveTurn(ctx, key, op, out, "", nil, nil)
}

func (s *Store) OpenSegment(ctx context.Context, id string) (Segment, error) {
	return currentSegment(ctx, s.db, id)
}
func (s *Store) ResolveSegmentTurn(ctx context.Context, owner string, seg, progress Segment, op Operation, out driver.TurnOutcome) (Operation, error) {
	return s.resolveTurn(ctx, seg.Key, op, out, owner, &seg, &progress)
}

func (s *Store) resolveTurn(ctx context.Context, key driver.NativeKey, op Operation, out driver.TurnOutcome, owner string, expected, progress *Segment) (Operation, error) {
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
		err := checkPredicate(ctx, tx.raw, true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM operations WHERE operation_id=? AND logical_id=? AND stage=? AND native_receipt=? AND `+idleTurnCandidate+` AND EXISTS(SELECT 1 FROM native_sessions n WHERE n.logical_id=operations.logical_id AND n.driver IN ('codex','pi') AND n.availability='available' AND n.native_key=? AND (?='' OR n.instance=?)))`, op.ID, op.LogicalID, op.State, op.Receipt, keyID(key), owner, owner)
		if err != nil {
			return err
		}
		if expected == nil {
			var sole bool
			if err := tx.raw.QueryRowContext(ctx, `SELECT count(*)=1 FROM native_sessions WHERE logical_id=?`, op.LogicalID).Scan(&sole); err != nil || !sole {
				return ErrConflict
			}
		} else {
			seg, e := currentSegment(ctx, tx.raw, op.LogicalID)
			if e != nil || seg.Key != key || seg != *expected {
				return ErrConflict
			}
			if err := checkPredicate(ctx, tx.raw, true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM operations WHERE operation_id=? AND `+eligibleSegmentTurn+`)`, op.ID, seg.ID); err != nil {
				return err
			}
			if seg.Ordinal > 0 && progress != nil && *progress != seg {
				if e := tx.writeCheckpoint(seg, progress.Tail, progress.SeqEnd, "open"); e != nil {
					return e
				}
			}
		}
		if e := transferBlocked(ctx, tx.raw, op.LogicalID); e != nil {
			return e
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
