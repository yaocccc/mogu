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

const openSegmentSQL = segSelect + ` WHERE s.logical_id=? AND s.state='open'`

func currentSegment(ctx context.Context, q reader, id string) (Segment, error) {
	return scanSegment(q.QueryRowContext(ctx, openSegmentSQL, id))
}
func (tx *writeTx) requireCurrent(id string, expected Segment) {
	if current := readOne(tx, scanSegment, openSegmentSQL, id); tx.err == nil && current != expected {
		tx.err = ErrConflict
	}
}

func (s *Store) Segments(ctx context.Context, id string) ([]Segment, error) {
	return collect(ctx, s.rd, []Segment{}, scanSegment, segSelect+` WHERE s.logical_id=? ORDER BY s.ordinal`, id)
}

// SegmentScans identifies discovery generations for the authorized read
// locators. A new generation invalidates display hints, never a ledger proof.
func (s *Store) SegmentScans(ctx context.Context, id string) ([]ScanToken, error) {
	scan := func(r row) (t ScanToken, err error) {
		err = r.Scan(&t.Instance, &t.Namespace)
		return
	}
	tokens, err := collect(ctx, s.rd, nil, scan, `SELECT DISTINCT m.instance,n.namespace
		FROM native_sessions n JOIN member_instances m USING(native_key)
		WHERE n.logical_id=? ORDER BY 1,2`, id)
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	for i, t := range tokens {
		if p := s.scans[scanScope{t.Instance, t.Namespace}]; p != nil {
			tokens[i].Generation = p.published
		}
	}
	return tokens, err
}

// A native session has exactly one reference. Only legacy mixed histories
// need the old segment ledger to disambiguate the active member.
func (s *Store) CurrentMember(ctx context.Context, id string) (Member, error) {
	return scanMember(s.rd.QueryRowContext(ctx, memberSelect+` n WHERE n.logical_id=? AND
	((SELECT count(*) FROM native_sessions WHERE logical_id=n.logical_id)=1 OR
	EXISTS(SELECT 1 FROM segments g WHERE g.logical_id=n.logical_id AND g.native_key=n.native_key AND g.state='open'))`, id))
}

// OnlyCreatedSiblings distinguishes an authenticated, provisionally attached
// target from unrelated claimed members whose ordering is not known.
func (s *Store) OnlyCreatedSiblings(ctx context.Context, g Segment) (bool, error) {
	return scalar[bool](s.rd.QueryRowContext(ctx, `SELECT count(*) > 0 AND count(*) = count(CASE WHEN source IN ('creation','retired_creation') THEN 1 END) FROM native_sessions WHERE logical_id=? AND native_key<>?`, g.LogicalID, keyID(g.Key)))
}

// A bound creation without a segment or send permit can be resumed only
// after the caller authenticates its identity and live empty native tail.
func (s *Store) CandidateState(ctx context.Context, id string, k driver.NativeKey) (string, error) {
	return scalar[string](s.rd.QueryRowContext(ctx, candidateSQL, id, keyID(k)))
}

const candidateSQL = `SELECT CASE
	WHEN n.source='retired_creation' THEN 'retired'
	WHEN n.source='creation' AND EXISTS (SELECT 1 FROM operations WHERE logical_id=n.logical_id AND kind='create' AND stage='bound' AND target_native=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM segments WHERE logical_id=n.logical_id AND native_key=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM operations WHERE logical_id=n.logical_id AND stage IN ('creating','create_unknown','send_attempting','unknown','accepted'))
	AND NOT EXISTS (SELECT 1 FROM transfers WHERE logical_id=n.logical_id AND target_native=n.native_key)
	THEN 'never_permitted' ELSE '' END FROM native_sessions n WHERE logical_id=? AND native_key=?`

// RetireUnpermittedPi is called only after the writer stopped and the
// original creation inode was confirmed empty. Never retire a send permit (even
// a failed one) or an unknown creation on the strength of an empty file.
func (s *Store) RetireUnpermittedPi(ctx context.Context, id, create string, k driver.NativeKey) error {
	_, receipt := piReservation(k)
	if receipt == "" {
		return ErrConflict
	}
	return s.write(ctx, func(tx *writeTx) error {
		state := readOne(tx, scalar[string], candidateSQL, id, keyID(k))
		if state != "never_permitted" {
			return ErrConflict
		}
		tx.update(`UPDATE native_sessions AS n SET source='retired_creation' WHERE logical_id=? AND native_key=? AND source='creation'
		AND EXISTS (SELECT 1 FROM operations WHERE operation_id=? AND logical_id=n.logical_id AND kind='create' AND stage='bound' AND target_native=n.native_key AND native_receipt=?)`, id, keyID(k), create, receipt)
		return tx.err
	})
}

// Retire only a daemon-created, segmentless Pi candidate with definitive
// negative evidence. Keep the member and all receipt references for audit.
func (tx *writeTx) retireEmptyPiCandidate(id string, k driver.NativeKey) {
	if tx.err == nil && k.Kind != "pi" {
		tx.err = ErrConflict
	}
	tx.update(`UPDATE native_sessions AS n SET source='retired_creation' WHERE logical_id=? AND native_key=? AND source='creation'
	AND EXISTS (SELECT 1 FROM operations WHERE logical_id=n.logical_id AND kind='create' AND stage='bound' AND target_native=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM segments WHERE native_key=n.native_key)
	AND EXISTS (SELECT 1 FROM transfers WHERE target_native=n.native_key)
	AND NOT EXISTS (SELECT 1 FROM transfers WHERE target_native=n.native_key AND result NOT IN ('failed','handled'))`, id, keyID(k))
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
func (tx *writeTx) writeCheckpoint(g Segment, b Boundary, end uint64, state string) error {
	if err := checkProgress(g, b, end); err != nil {
		return err
	}
	return tx.saveBoundary(g, b, end, state)
}

func (tx *writeTx) saveBoundary(g Segment, b Boundary, end uint64, state string) error {
	tx.update(`UPDATE segments SET branch=?,through_cursor=?,fingerprint=?,seq_end=?,state=? WHERE logical_id=? AND segment_id=? AND state='open'`, b.Branch, b.Cursor, b.Fingerprint, end, state, g.LogicalID, g.ID)
	tx.update(`UPDATE logical_sessions SET history_seq=? WHERE logical_id=? AND history_seq=?`, end, g.LogicalID, g.SeqEnd)
	tx.update(`UPDATE native_sessions SET confirmed_tail=?,fingerprint=? WHERE logical_id=? AND native_key=?`, b.Cursor, b.Fingerprint, g.LogicalID, keyID(g.Key))
	return tx.err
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
	return s.write(ctx, func(tx *writeTx) error {
		tx.requireCurrent(expected.LogicalID, expected)
		tx.requireResolved(expected.LogicalID)
		return tx.saveBoundary(expected, tail, seqEnd, "open")
	})
}

func (tx *writeTx) requireAvailable(id string, key driver.NativeKey) {
	tx.require(true, ErrOwnership, `SELECT EXISTS(SELECT 1 FROM native_sessions WHERE logical_id=? AND native_key=? AND availability='available')`, id, keyID(key))
}
func (tx *writeTx) requireTargetAnchor(id string, key driver.NativeKey, start Boundary) {
	if tx.err != nil {
		return
	}
	last, err := scanSegment(tx.raw.QueryRowContext(tx.ctx, segSelect+` WHERE s.logical_id=? AND s.native_key=? ORDER BY ordinal DESC LIMIT 1`, id, keyID(key)))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		tx.require(false, ErrConflict, `SELECT source='retired_creation' FROM native_sessions WHERE logical_id=? AND native_key=?`, id, keyID(key))
		if tx.err == nil && start.Cursor != "" {
			tx.err = ErrConflict
		}
	case err != nil:
		tx.err = err
	case last.State != "sealed" || last.Tail != start:
		tx.err = ErrConflict
	}
}
