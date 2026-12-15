package catalog

import "context"

// MissingPiFileOwner is a deletion candidate only. A path cannot authenticate
// an open or write. Count even archived and replaced owners before filtering.
func (s *Store) MissingPiFileOwner(ctx context.Context, instance, ns, rel string) (string, error) {
	return missingPiFileOwner(ctx, s.db, instance, ns, rel)
}

func missingPiFileOwner(ctx context.Context, q reader, instance, ns, rel string) (string, error) {
	if !validReservedPath(rel) {
		return "", ErrConflict
	}
	return scalar[string](q.QueryRowContext(ctx, `SELECT min(n.logical_id)
		FROM native_sessions n JOIN logical_sessions l USING(logical_id)
		WHERE n.driver='pi' AND n.namespace=? AND n.availability<>'deleted'
		AND substr(n.discriminator,instr(n.discriminator,':')+1)=?
		HAVING count(*)=1 AND min(n.instance)=? AND min(l.hidden)=0
		AND min(n.availability) IN ('available','missing')`, ns, rel, instance))
}

// RecordMissingPiDeletion requires a fresh targeted not-found probe by the
// original driver. Recheck its root pin, ownership and outstanding work in
// the same transaction as the tombstone. Only file-only requests need an
// unambiguous path; logical requests already specify the exact owner.
func (s *Store) RecordMissingPiDeletion(ctx context.Context, row Logical, m Member, rootID string, byFile bool) error {
	k := m.Key
	path := keyPath(k)
	if path == "" || rootID == "" {
		return ErrConflict
	}
	return s.write(ctx, func(tx *writeTx) error {
		if byFile {
			id, err := missingPiFileOwner(ctx, tx.raw, m.Instance, k.Namespace, path[len(pathTag):])
			if err != nil {
				return err
			}
			if id != row.ID {
				return ErrConflict
			}
		}
		tx.require(true, ErrConflict, `SELECT EXISTS(
			SELECT 1 FROM logical_sessions l JOIN native_sessions n USING(logical_id)
			JOIN discovery_state d USING(instance,namespace)
			WHERE l.logical_id=? AND l.hidden=? AND l.state='visible'
			AND n.native_key=? AND n.instance=? AND d.incremental_position=? AND d.availability<>'storage_changed'
			AND `+piMutationSettled+`
			AND NOT EXISTS(SELECT 1 FROM create_intents WHERE driver='pi' AND namespace=n.namespace AND reserved_key=?)
		)`, row.ID, row.Hidden, keyID(k), m.Instance, rootID, path)
		tx.requireResolved(row.ID)
		return tx.recordMemberDeletion(row.ID, k, 1)
	})
}
