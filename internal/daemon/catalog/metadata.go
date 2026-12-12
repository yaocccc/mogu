package catalog

import (
	"context"
	"database/sql"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Aliases lists configured instances which have authenticated the same native
// identity. An alias is a locator, never a second owner or writer lock.
func (s *Store) Aliases(ctx context.Context, k driver.NativeKey) ([]string, error) {
	rows, e := s.db.QueryContext(ctx, `SELECT instance FROM member_instances WHERE native_key=? ORDER BY instance`, keyID(k))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var alias string
		if e = rows.Scan(&alias); e != nil {
			return nil, e
		}
		out = append(out, alias)
	}
	return out, rows.Err()
}

// CheckPiMutation admits a logical native mutation only for an authenticated
// sole native reference, without pending delivery or transfer work. The daemon
// serializes the check with local opens and the member's actor and file lease.
func (s *Store) CheckPiMutation(ctx context.Context, id string, k driver.NativeKey) error {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM logical_sessions l WHERE l.logical_id=? AND `+purePiMember+` AND (SELECT count(*) FROM segments WHERE logical_id=l.logical_id)<=1 AND NOT EXISTS(SELECT 1 FROM operations WHERE logical_id=l.logical_id AND kind IN `+submitKinds+` AND stage IN ('registered','queued','send_attempting','accepted','unknown')))`, id, keyID(k)).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrConflict
	}
	return noUnresolved(ctx, s.db, id)
}

func (s *Store) RecordScopedPiName(ctx context.Context, id string, k driver.NativeKey, name string) error {
	if !valid(name, 4096) {
		return errors.New("invalid logical name")
	}
	return updateOne(s.db.ExecContext(ctx, `UPDATE logical_sessions AS l SET name=? WHERE l.logical_id=? AND `+purePiMember, name, id, keyID(k)))
}

// NoteParent records a verified native parent reference, not an inferred
// relationship between similarly named sessions. If either reference is not
// indexed yet the caller can retry on a later discovery pass. Never reparent
// an existing child or construct a cycle.
func (s *Store) NoteParent(ctx context.Context, child, parent driver.NativeKey) (bool, error) {
	var changed bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		c, e := owner(ctx, tx, keyID(child))
		if e != nil {
			return e
		}
		p, e := owner(ctx, tx, keyID(parent))
		if e != nil {
			return e
		}
		l, e := get(ctx, tx, c)
		if e != nil {
			return e
		}
		if l.ParentID == p {
			return nil
		}
		if l.ParentID != "" {
			return ErrConflict
		}
		var cycle bool
		e = tx.QueryRowContext(ctx, `WITH RECURSIVE ancestors(id) AS (SELECT ? UNION SELECT parent_logical_id FROM logical_sessions JOIN ancestors ON logical_id=id WHERE parent_logical_id IS NOT NULL) SELECT EXISTS(SELECT 1 FROM ancestors WHERE id=?)`, p, c).Scan(&cycle)
		if e != nil {
			return e
		}
		if cycle {
			return errors.New("cyclic logical ancestry")
		}
		_, e = tx.ExecContext(ctx, `UPDATE logical_sessions SET parent_logical_id=? WHERE logical_id=?`, p, c)
		changed = e == nil
		return e
	})
	return changed && err == nil, err
}

// NoteActivity records a confirmed native activity timestamp, in Unix ms,
// without advancing historySeq. Discovery's wall clock is not native activity.
func (s *Store) NoteActivity(ctx context.Context, k driver.NativeKey, at int64) (bool, error) {
	if at < 0 {
		return false, errors.New("invalid native activity timestamp")
	}
	r, e := s.db.ExecContext(ctx, `UPDATE logical_sessions SET activity=? WHERE logical_id=(SELECT logical_id FROM native_sessions WHERE native_key=?) AND activity<?`, at, keyID(k), at)
	if e != nil {
		return false, e
	}
	n, e := r.RowsAffected()
	return n != 0, e
}
