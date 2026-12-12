package catalog

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Boundary is evidence for a stable native cursor on a branch. Fingerprint is
// the adapter's SHA-256 boundary fingerprint, not a page token or UI revision.
type Boundary struct{ Cursor, Branch, Fingerprint string }

// Segment uses (After, Tail.Cursor] and (SeqStart, SeqEnd]. The open tail is
// a checkpoint, not a claim that all of the native history is already on disk.
type Segment struct {
	ID, LogicalID, After, State string
	Ordinal, SeqStart, SeqEnd   uint64
	Key                         driver.NativeKey
	Tail                        Boundary
}

const segSelect = `SELECT s.segment_id,s.logical_id,s.ordinal,n.driver,n.namespace,n.native_id,n.discriminator,s.after_cursor,s.branch,s.through_cursor,s.fingerprint,s.seq_start,s.seq_end,s.state FROM segments s JOIN native_sessions n USING(logical_id,native_key)`

func scanSegment(r row) (g Segment, err error) {
	err = r.Scan(&g.ID, &g.LogicalID, &g.Ordinal, &g.Key.Kind, &g.Key.Namespace, &g.Key.ID, &g.Key.Discriminator, &g.After, &g.Tail.Branch, &g.Tail.Cursor, &g.Tail.Fingerprint, &g.SeqStart, &g.SeqEnd, &g.State)
	return
}
func currentSegment(ctx context.Context, q reader, id string) (Segment, error) {
	return scanSegment(q.QueryRowContext(ctx, segSelect+` WHERE s.logical_id=? AND s.state='open'`, id))
}
func (s *Store) Segments(ctx context.Context, id string) ([]Segment, error) {
	rows, err := s.db.QueryContext(ctx, segSelect+` WHERE s.logical_id=? ORDER BY s.ordinal`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Segment{}
	for rows.Next() {
		g, err := scanSegment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// SegmentScans identifies discovery generations for the authorized read
// locators. A new generation invalidates display hints, never a ledger proof.
func (s *Store) SegmentScans(ctx context.Context, id string) ([]ScanToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT d.instance,d.namespace,d.generation - (1-d.complete)
		FROM native_sessions n JOIN member_instances m USING(native_key)
		JOIN discovery_state d ON d.instance=m.instance AND d.namespace=n.namespace
		WHERE n.logical_id=? ORDER BY 1,2`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScanToken
	for rows.Next() {
		var t ScanToken
		if err := rows.Scan(&t.Instance, &t.Namespace, &t.Generation); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// A native session has exactly one reference. Only legacy mixed histories
// need the old segment ledger to disambiguate the active member.
func (s *Store) CurrentMember(ctx context.Context, id string) (m Member, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT instance,driver,namespace,native_id,discriminator,availability FROM native_sessions n WHERE n.logical_id=? AND
	((SELECT count(*) FROM native_sessions WHERE logical_id=n.logical_id)=1 OR
	EXISTS(SELECT 1 FROM segments g WHERE g.logical_id=n.logical_id AND g.native_key=n.native_key AND g.state='open'))`, id).Scan(&m.Instance, &m.Key.Kind, &m.Key.Namespace, &m.Key.ID, &m.Key.Discriminator, &m.Availability)
	return
}

// OnlyCreatedSiblings distinguishes an authenticated, provisionally attached
// target from unrelated claimed members whose ordering is not known.
func (s *Store) OnlyCreatedSiblings(ctx context.Context, g Segment) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT count(*) > 0 AND count(*) = count(CASE WHEN source IN ('creation','retired_creation') THEN 1 END) FROM native_sessions WHERE logical_id=? AND native_key<>?`, g.LogicalID, keyID(g.Key)).Scan(&ok)
	return ok, err
}

// A bound creation without a segment or send permit can be resumed only
// after the caller authenticates its identity and live empty native tail.
func (s *Store) CandidateState(ctx context.Context, id string, k driver.NativeKey) (string, error) {
	return candidateState(ctx, s.db, id, k)
}
func candidateState(ctx context.Context, q reader, id string, k driver.NativeKey) (state string, err error) {
	err = q.QueryRowContext(ctx, `SELECT CASE
	WHEN n.source='retired_creation' THEN 'retired'
	WHEN n.source='creation' AND EXISTS (SELECT 1 FROM operations WHERE logical_id=n.logical_id AND kind='create' AND stage='bound' AND target_native=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM segments WHERE logical_id=n.logical_id AND native_key=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM operations WHERE logical_id=n.logical_id AND stage IN ('creating','create_unknown','send_attempting','unknown','accepted'))
	AND NOT EXISTS (SELECT 1 FROM transfers WHERE logical_id=n.logical_id AND target_native=n.native_key)
	THEN 'never_permitted' ELSE '' END FROM native_sessions n WHERE logical_id=? AND native_key=?`, id, keyID(k)).Scan(&state)
	return
}

// RetireUnpermittedPi is called only after the exact creation lease proved
// an empty inode and closed successfully. Never retire a send permit (even
// a failed one) or an unknown creation on the strength of an empty file.
func (s *Store) RetireUnpermittedPi(ctx context.Context, id, create string, k driver.NativeKey) error {
	receipt := leaseReceipt(k)
	if receipt == "" {
		return ErrConflict
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		state, err := candidateState(ctx, tx, id, k)
		if err != nil {
			return err
		}
		if state != "never_permitted" {
			return ErrConflict
		}
		return updateOne(tx.ExecContext(ctx, `UPDATE native_sessions AS n SET source='retired_creation' WHERE logical_id=? AND native_key=? AND source='creation'
		AND EXISTS (SELECT 1 FROM operations WHERE operation_id=? AND logical_id=n.logical_id AND kind='create' AND stage='bound' AND target_native=n.native_key AND native_receipt=?)`, id, keyID(k), create, receipt))
	})
}

// Retire only a daemon-created, segmentless Pi candidate with definitive
// negative evidence. Keep the member and all receipt references for audit.
func retireEmptyPiCandidate(ctx context.Context, tx *sql.Tx, id string, k driver.NativeKey) error {
	if k.Kind != "pi" {
		return ErrConflict
	}
	return updateOne(tx.ExecContext(ctx, `UPDATE native_sessions AS n SET source='retired_creation' WHERE logical_id=? AND native_key=? AND source='creation'
	AND EXISTS (SELECT 1 FROM operations WHERE logical_id=n.logical_id AND kind='create' AND stage='bound' AND target_native=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM segments WHERE native_key=n.native_key)
	AND EXISTS (SELECT 1 FROM transfers WHERE target_native=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM transfers WHERE target_native=n.native_key AND result NOT IN ('failed','handled'))`, id, keyID(k)))
}
func fingerprintOK(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}
func (b Boundary) valid() bool {
	return machineCode(b.Cursor, 1024) && machineCode(b.Branch, 1024) && fingerprintOK(b.Fingerprint)
}
func checkProgress(g Segment, b Boundary, end uint64) error {
	if !b.valid() || end > math.MaxInt64 || end < g.SeqEnd || g.Tail.Fingerprint != "" && b.Branch != g.Tail.Branch {
		return ErrConflict
	}
	if b.Cursor == g.Tail.Cursor {
		if end != g.SeqEnd || g.Tail.Fingerprint != "" && b.Fingerprint != g.Tail.Fingerprint {
			return ErrConflict
		}
	} else if b.Cursor == "" || end == g.SeqEnd {
		return ErrConflict
	}
	return nil
}
func writeCheckpoint(ctx context.Context, tx *sql.Tx, g Segment, b Boundary, end uint64, state string) error {
	if err := checkProgress(g, b, end); err != nil {
		return err
	}
	return saveBoundary(ctx, tx, g, b, end, state)
}

func saveBoundary(ctx context.Context, tx *sql.Tx, g Segment, b Boundary, end uint64, state string) error {
	if err := updateOne(tx.ExecContext(ctx, `UPDATE segments SET branch=?,through_cursor=?,fingerprint=?,seq_end=?,state=? WHERE logical_id=? AND segment_id=? AND state='open'`, b.Branch, b.Cursor, b.Fingerprint, end, state, g.LogicalID, g.ID)); err != nil {
		return err
	}
	if err := updateOne(tx.ExecContext(ctx, `UPDATE logical_sessions SET history_seq=? WHERE logical_id=? AND history_seq=?`, end, g.LogicalID, g.SeqEnd)); err != nil {
		return err
	}
	return updateOne(tx.ExecContext(ctx, `UPDATE native_sessions SET confirmed_tail=?,fingerprint=? WHERE logical_id=? AND native_key=?`, b.Cursor, b.Fingerprint, g.LogicalID, keyID(g.Key)))
}

// Checkpoint records authenticated, readable progress on the same binding.
// The caller has verified ancestry (including the previous fingerprint).
func (s *Store) Checkpoint(ctx context.Context, expected Segment, tail Boundary, seqEnd uint64) error {
	if err := checkProgress(expected, tail, seqEnd); err != nil {
		return err
	}
	return s.checkpointBoundary(ctx, expected, tail, seqEnd)
}

// CheckpointMetadata records a bounded, authenticated suffix (old tail, live
// leaf] with no logical records. The caller still owns the source writer and
// has authenticated the old fingerprint and the ancestry of the new leaf.
func (s *Store) CheckpointMetadata(ctx context.Context, expected Segment, suffix driver.History) error {
	tail := Boundary{Branch: expected.Tail.Branch, Cursor: suffix.Through, Fingerprint: suffix.Fingerprint}
	if len(suffix.Records) != 0 || !tail.valid() || tail.Cursor == "" || expected.Tail.Cursor == "" || expected.Tail.Fingerprint == "" || tail.Cursor == expected.Tail.Cursor || tail.Fingerprint == expected.Tail.Fingerprint {
		return ErrConflict
	}
	return s.checkpointBoundary(ctx, expected, tail, expected.SeqEnd)
}

func (s *Store) checkpointBoundary(ctx context.Context, expected Segment, tail Boundary, seqEnd uint64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		g, err := currentSegment(ctx, tx, expected.LogicalID)
		if err != nil {
			return err
		}
		if g != expected {
			return ErrConflict
		}
		if err := noUnresolved(ctx, tx, g.LogicalID); err != nil {
			return err
		}
		return saveBoundary(ctx, tx, g, tail, seqEnd, "open")
	})
}

func requireAvailable(ctx context.Context, tx *sql.Tx, id string, key driver.NativeKey) error {
	var ok bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM native_sessions WHERE logical_id=? AND native_key=? AND availability='available')`, id, keyID(key)).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrOwnership
	}
	return nil
}

func checkTargetAnchor(ctx context.Context, tx *sql.Tx, id string, key driver.NativeKey, start Boundary) error {
	last, err := scanSegment(tx.QueryRowContext(ctx, segSelect+` WHERE s.logical_id=? AND s.native_key=? ORDER BY ordinal DESC LIMIT 1`, id, keyID(key)))
	if errors.Is(err, sql.ErrNoRows) {
		var retired bool
		if err := tx.QueryRowContext(ctx, `SELECT source='retired_creation' FROM native_sessions WHERE logical_id=? AND native_key=?`, id, keyID(key)).Scan(&retired); err != nil {
			return err
		}
		if retired || start.Cursor != "" {
			return ErrConflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	if last.State != "sealed" || last.Tail != start {
		return ErrConflict
	}
	return nil
}
