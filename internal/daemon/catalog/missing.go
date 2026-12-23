package catalog

import (
	"context"
	"database/sql"
)

// MissingFileOwner is a deletion candidate only. A path cannot authenticate
// an open or write. Count even archived and replaced owners before filtering.
func (s *Store) MissingFileOwner(ctx context.Context, instance, kind, ns, rel string) (string, error) {
	return s.format.missingFileOwner(ctx, s.rd, instance, kind, ns, rel)
}

func (f indexFormat) missingFileOwner(ctx context.Context, q interface {
	querier
	reader
}, instance, kind, ns, rel string) (string, error) {
	policy := f.Policy(kind)
	if !policy.MissingDeletion {
		return "", ErrConflict
	}
	if _, err := encodePath(policy.Locator, rel); err != nil {
		return "", err
	}
	var candidate locationOwner
	count := 0
	err := walkLocation(ctx, q, policy.Locator, kind, ns, rel, false, func(owner locationOwner) error {
		candidate = owner
		count++
		return nil
	})
	if err != nil {
		return "", err
	}
	if count != 1 || candidate.instance != instance || candidate.hidden ||
		(candidate.availability != "available" && candidate.availability != "missing") {
		return "", sql.ErrNoRows
	}
	return candidate.id, nil
}

// RecordMissingDeletion requires a fresh targeted not-found probe by the
// original driver. Recheck its root pin, ownership and outstanding work in
// the same transaction as the tombstone. Only file-only requests need an
// unambiguous path; logical requests already specify the exact owner.
func (s *Store) RecordMissingDeletion(ctx context.Context, row Logical, ref NativeRef, rootID string, byFile bool) error {
	k := ref.Key
	policy := s.format.Policy(k.Kind)
	rel, _, ok := locate(policy.Locator, k)
	if !ok || !policy.MissingDeletion || rootID == "" {
		return ErrConflict
	}
	path, err := encodePath(policy.Locator, rel)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *writeTx) error {
		if byFile {
			id, err := tx.format.missingFileOwner(ctx, tx.raw, ref.Instance, k.Kind, k.Namespace, rel)
			if err != nil {
				return err
			}
			if id != row.ID {
				return ErrConflict
			}
		}
		tx.require(true, ErrConflict, `SELECT EXISTS(
			SELECT 1 FROM logical_sessions l JOIN native_sessions n USING(logical_id)
			JOIN discovery_roots d USING(instance,namespace)
			WHERE l.logical_id=? AND l.hidden=? AND l.state='visible'
			AND n.native_key=? AND n.driver=? AND n.namespace=? AND n.instance=?
			AND d.root_id=? AND d.storage_changed=0
			AND `+mutationSettled+`
			AND NOT EXISTS(SELECT 1 FROM create_intents WHERE driver=n.driver AND namespace=n.namespace AND reserved_key=?)
		)`, row.ID, row.Hidden, keyID(k), k.Kind, k.Namespace, ref.Instance, rootID, path)
		tx.requireResolved(row.ID)
		return tx.recordDeletion(row.ID, k)
	})
}
