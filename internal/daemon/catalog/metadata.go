package catalog

import (
	"context"
	"database/sql"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Aliases lists configured instances which have authenticated the same native
// identity. An alias is a locator, never a second owner.
func (s *Store) Aliases(ctx context.Context, k driver.NativeKey) ([]string, error) {
	return collect(ctx, s.rd, nil, scalar[string], `SELECT instance FROM member_instances WHERE native_key=? ORDER BY instance`, keyID(k))
}

const availableNativeRef = `EXISTS(SELECT 1 FROM native_sessions n WHERE n.logical_id=l.logical_id AND n.native_key=? AND n.driver=? AND n.availability='available')`

const inFlightSubmitStages = `('registered','queued','send_attempting','accepted','unknown')`

// mutationSettled requires an outer logical_sessions l without pending submits.
const mutationSettled = `NOT EXISTS(SELECT 1 FROM operations WHERE logical_id=l.logical_id AND kind IN ` + submitKinds + ` AND stage IN ` + inFlightSubmitStages + `)`

// CheckNativeMutation admits a logical native mutation only for an authenticated
// sole native reference with a known CWD and no pending delivery. The daemon
// serializes the check with local opens and the session's actor.
func (s *Store) CheckNativeMutation(ctx context.Context, id string, k driver.NativeKey) error {
	if !s.format.Policy(k.Kind).NativeMutation || !validKey(k) {
		return ErrConflict
	}
	if err := checkPredicate(ctx, s.rd, true, ErrConflict, `SELECT EXISTS(SELECT 1 FROM logical_sessions l WHERE l.logical_id=? AND l.raw_cwd<>'' AND `+availableNativeRef+` AND `+mutationSettled+`)`, id, keyID(k), k.Kind); err != nil {
		return err
	}
	return noUncertainDelivery(ctx, s.rd, id)
}

// NoteParent records a verified native parent reference, not an inferred
// relationship between similarly named sessions. If either reference is not
// indexed yet the caller can retry on a later discovery pass. Never reparent
// an existing child or construct a cycle.
func (s *Store) NoteParent(ctx context.Context, child, parent driver.NativeKey) (bool, error) {
	return s.noteParent(ctx, child, parent, false)
}

// NoteFork records a daemon-verified fork. Native ancestry alone does not
// establish project ownership, even when discovery found the same link first.
func (s *Store) NoteFork(ctx context.Context, child, parent driver.NativeKey) error {
	_, err := s.noteParent(ctx, child, parent, true)
	return err
}

func (s *Store) noteParent(ctx context.Context, child, parent driver.NativeKey, fork bool) (bool, error) {
	var changed bool
	err := s.write(ctx, func(tx *writeTx) error {
		var err error
		changed, err = tx.noteParentOne(child, parent, fork)
		return err
	})
	return changed && err == nil, err
}

func (tx *writeTx) noteParentOne(child, parent driver.NativeKey, fork bool) (bool, error) {
	c := readOne(tx, scalar[string], ownerByKey, keyID(child))
	p := readOne(tx, scalar[string], ownerByKey, keyID(parent))
	l := tx.logical(c)
	if tx.err != nil {
		return false, tx.err
	}
	if l.ParentID != "" && l.ParentID != p {
		return false, ErrConflict
	}
	project := l.ProjectCWD
	if fork {
		src := tx.logical(p)
		if tx.err != nil {
			return false, tx.err
		}
		if src.CWD != l.CWD || project != "" && project != src.ProjectCWD {
			return false, ErrConflict
		}
		project = src.ProjectCWD
	}
	if l.ParentID == p && l.ProjectCWD == project {
		return false, nil
	}
	tx.require(false, errors.New("cyclic logical ancestry"), `WITH RECURSIVE ancestors(id) AS (SELECT ? UNION SELECT parent_logical_id FROM logical_sessions JOIN ancestors ON logical_id=id WHERE parent_logical_id IS NOT NULL) SELECT EXISTS(SELECT 1 FROM ancestors WHERE id=?)`, p, c)
	tx.exec(`UPDATE logical_sessions SET parent_logical_id=?,project_cwd=? WHERE logical_id=?`, p, project, c)
	return tx.err == nil, tx.err
}

// noteParentsBatch records discovered native parent links in chunked SQLite
// write transactions, skipping links whose endpoints are not indexed yet.
func (s *Store) noteParentsBatch(ctx context.Context, links []parentLink) (bool, error) {
	const chunkSize = 128
	var anyChanged bool
	for start := 0; start < len(links); start += chunkSize {
		chunk := links[start:min(start+chunkSize, len(links))]
		var chunkChanged bool
		err := s.write(ctx, func(tx *writeTx) error {
			for _, link := range chunk {
				c, foundC := tx.findOwner(keyID(link.child))
				p, foundP := tx.findOwner(keyID(link.parent))
				if tx.err != nil {
					return tx.err
				}
				if !foundC || !foundP {
					continue
				}
				l := tx.logical(c)
				if tx.err != nil {
					if errors.Is(tx.err, sql.ErrNoRows) {
						tx.err = nil
						continue
					}
					return tx.err
				}
				if l.ParentID != "" && l.ParentID != p {
					return ErrConflict
				}
				if l.ParentID == p {
					continue
				}
				tx.require(false, errors.New("cyclic logical ancestry"), `WITH RECURSIVE ancestors(id) AS (SELECT ? UNION SELECT parent_logical_id FROM logical_sessions JOIN ancestors ON logical_id=id WHERE parent_logical_id IS NOT NULL) SELECT EXISTS(SELECT 1 FROM ancestors WHERE id=?)`, p, c)
				tx.exec(`UPDATE logical_sessions SET parent_logical_id=?,project_cwd=? WHERE logical_id=?`, p, l.ProjectCWD, c)
				if tx.err != nil {
					return tx.err
				}
				chunkChanged = true
			}
			return tx.err
		})
		if err != nil {
			return false, err
		}
		anyChanged = anyChanged || chunkChanged
	}
	return anyChanged, nil
}

// NoteActivity records a confirmed native activity timestamp, in Unix ms.
// Discovery's wall clock is not native activity.
func (s *Store) NoteActivity(ctx context.Context, k driver.NativeKey, at int64) (bool, error) {
	if at < 0 {
		return false, errors.New("invalid native activity timestamp")
	}
	n, e := affected(s.db.ExecContext(ctx, `UPDATE logical_sessions SET activity=? WHERE logical_id=(SELECT logical_id FROM native_sessions WHERE native_key=?) AND activity<?`, at, keyID(k), at))
	return n != 0, e
}
