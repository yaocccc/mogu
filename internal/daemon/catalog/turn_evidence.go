package catalog

import (
	"context"
	"database/sql"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const idleTurnCandidate = `kind IN ` + submitKinds + ` AND ((stage='accepted' AND error_category='terminal_unknown') OR (stage='acknowledged' AND EXISTS(SELECT 1 FROM tail_fences f WHERE f.operation_id=operations.operation_id)))`

func (s *Store) TurnCandidates(ctx context.Context, id string) ([]Operation, error) {
	return s.turnCandidates(ctx, opSelect+` WHERE logical_id=? AND `+idleTurnCandidate, id)
}

func (s *Store) turnCandidates(ctx context.Context, query string, args ...any) ([]Operation, error) {
	rows, e := s.db.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ops []Operation
	for rows.Next() {
		o, _, e := scanOperation(rows)
		if e != nil {
			return nil, e
		}
		ops = append(ops, o)
	}
	return ops, rows.Err()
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
	err := s.write(ctx, func(tx *sql.Tx) error {
		var match bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations WHERE operation_id=? AND logical_id=? AND stage=? AND native_receipt=? AND `+idleTurnCandidate+` AND EXISTS(SELECT 1 FROM native_sessions n WHERE n.logical_id=operations.logical_id AND n.driver IN ('codex','pi') AND n.availability='available' AND n.native_key=? AND (?='' OR n.instance=?)))`, op.ID, op.LogicalID, op.State, op.Receipt, keyID(key), owner, owner).Scan(&match)
		if err != nil {
			return err
		}
		if !match {
			return ErrConflict
		}
		if expected == nil {
			var sole bool
			if err := tx.QueryRowContext(ctx, `SELECT count(*)=1 FROM native_sessions WHERE logical_id=?`, op.LogicalID).Scan(&sole); err != nil || !sole {
				return ErrConflict
			}
		} else {
			seg, e := currentSegment(ctx, tx, op.LogicalID)
			if e != nil || seg.Key != key || seg != *expected {
				return ErrConflict
			}
			var eligible bool
			if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations WHERE operation_id=? AND `+eligibleSegmentTurn+`)`, op.ID, seg.ID).Scan(&eligible); e != nil {
				return e
			}
			if !eligible {
				return ErrConflict
			}
			if seg.Ordinal > 0 && progress != nil && *progress != seg {
				if e := writeCheckpoint(ctx, tx, seg, progress.Tail, progress.SeqEnd, "open"); e != nil {
					return e
				}
			}
		}
		if e := transferBlocked(ctx, tx, op.LogicalID); e != nil {
			return e
		}
		if op.State == "accepted" {
			if e := updateOne(tx.ExecContext(ctx, `UPDATE operations SET stage=?,error_category=?,updated=? WHERE operation_id=? AND stage='accepted'`, to, reason, time.Now().UnixMilli(), op.ID)); e != nil {
				return e
			}
		}
		if op.State == "acknowledged" {
			if e := updateOne(tx.ExecContext(ctx, `DELETE FROM tail_fences WHERE logical_id=? AND operation_id=?`, op.LogicalID, op.ID)); e != nil {
				return e
			}
		}
		changed, _, err = readOperation(ctx, tx, op.ID)
		return err
	})
	return changed, err
}
