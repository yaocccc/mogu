package catalog

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Only a declared policy can interpret opaque identity. Never fall back to
// an empty reservation when a backend's persisted format is unavailable.
func locate(codec driver.LocatorPolicy, k driver.NativeKey) (string, string, bool) {
	if codec == nil || !validKey(k) {
		return "", "", false
	}
	rel, object, ok := codec.Locate(k)
	return rel, object, ok && rel != "" && object != ""
}

func encodePath(codec driver.LocatorPolicy, rel string) (string, error) {
	if codec != nil && rel != "" {
		if raw, ok := codec.EncodePath(rel); ok && raw != "" {
			return raw, nil
		}
	}
	return "", ErrConflict
}

func (f indexFormat) reservation(k driver.NativeKey) (path, lease string) {
	codec := f.Policy(k.Kind).Locator
	rel, object, ok := locate(codec, k)
	if !ok {
		return "", ""
	}
	path, err := encodePath(codec, rel)
	lease, ok = codec.EncodeLease(object)
	if err != nil || !ok || lease == "" {
		return "", ""
	}
	return path, lease
}

// All non-empty reservations must be canonical exact keys or a recognized
// locator. A receipt is valid only alongside its matching reservation format.
func (f indexFormat) decodeReservation(i *Intent, raw, receipt string) error {
	codec := f.Policy(i.Kind).Locator
	if codec != nil {
		if rel, ok := codec.DecodePath(raw); ok {
			if encoded, err := encodePath(codec, rel); err != nil || encoded != raw {
				return ErrConflict
			}
			if receipt != "" {
				object, ok := codec.DecodeLease(receipt)
				if !ok || object == "" {
					return ErrConflict
				}
				if encoded, ok := codec.EncodeLease(object); !ok || encoded != receipt {
					return ErrConflict
				}
			}
			i.ReservedPath = rel
			return nil
		}
	}
	if receipt != "" {
		return ErrConflict
	}
	if raw != "" {
		i.Reserved = i.decodeKey(raw)
		if i.Reserved == nil {
			return ErrConflict
		}
		if codec != nil {
			if _, _, ok := locate(codec, *i.Reserved); !ok {
				return ErrConflict
			}
		}
	}
	return nil
}

// Validate all reservations in this namespace, including those added by
// another connection after open. A missing codec must never let an exact
// key race an opaque reservation.
func (tx *writeTx) checkReservations(request Intent, cwd, rel string) error {
	kind, ns := request.Kind, request.Namespace
	codec := tx.format.Policy(kind).Locator
	rows, err := tx.raw.QueryContext(tx.ctx, intentSelect+` WHERE i.driver=? AND i.namespace=?`, kind, ns)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		i, _, err := tx.format.scanIntent(rows)
		if err != nil {
			return err
		}
		// Two uncorrelatable creations in the same cwd must not race.
		if i.CWD == cwd && (i.unreserved() || request.unreserved()) {
			return ErrPending
		}
		if i.Reserved != nil && request.Reserved != nil && *i.Reserved == *request.Reserved {
			return ErrPending
		}
		if rel == "" {
			continue
		}
		path := i.ReservedPath
		if i.Reserved != nil {
			var ok bool
			if path, _, ok = locate(codec, *i.Reserved); !ok {
				return ErrConflict
			}
		}
		if path == rel {
			return ErrPending
		}
	}
	if err := rows.Err(); err != nil || rel == "" {
		return err
	}
	// Even archived and deleted members retain ownership.
	return locationOccupied(tx.ctx, tx.raw, codec, kind, ns, rel)
}

func locationOccupied(ctx context.Context, q querier, codec driver.LocatorPolicy, kind, ns, rel string) error {
	rows, err := q.QueryContext(ctx, `SELECT native_key,native_id,discriminator
		FROM native_sessions WHERE driver=? AND namespace=?`, kind, ns)
	if err != nil {
		return err
	}
	defer rows.Close()
	k := driver.NativeKey{Kind: kind, Namespace: ns}
	var raw string
	for rows.Next() {
		if err := rows.Scan(&raw, &k.ID, &k.Discriminator); err != nil {
			return err
		}
		path, _, ok := locate(codec, k)
		if !ok || !keyIDEqual(k, raw) {
			return ErrConflict
		}
		if path == rel {
			return ErrPending
		}
	}
	return rows.Err()
}

func (i Intent) unreserved() bool {
	return i.Reserved == nil && i.ReservedPath == ""
}

type locationOwner struct {
	id, instance, availability string
	hidden                     bool
}

// Restrict the stream by the leading columns of the identity index. A
// malformed member cannot be ruled out as another owner of this location.
func walkLocation(ctx context.Context, q interface {
	querier
	reader
}, codec driver.LocatorPolicy, kind, ns, rel string, includeDeleted bool, visit func(locationOwner) error) error {
	rows, err := q.QueryContext(ctx, `SELECT native_key,native_id,discriminator,logical_id,instance,availability
		FROM native_sessions
		WHERE driver=? AND namespace=? AND (? OR availability<>'deleted')`, kind, ns, includeDeleted)
	if err != nil {
		return err
	}
	k := driver.NativeKey{Kind: kind, Namespace: ns}
	var raw string
	var owner locationOwner
	var matched []locationOwner
	for rows.Next() {
		if err := rows.Scan(&raw, &k.ID, &k.Discriminator, &owner.id, &owner.instance, &owner.availability); err != nil {
			_ = rows.Close()
			return err
		}
		path, _, ok := locate(codec, k)
		if !ok || !keyIDEqual(k, raw) {
			_ = rows.Close()
			return ErrConflict
		}
		if path == rel {
			matched = append(matched, owner)
		}
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	for _, m := range matched {
		hidden, err := scalar[bool](q.QueryRowContext(ctx, `SELECT hidden FROM logical_sessions WHERE logical_id=?`, m.id))
		if err != nil {
			return err
		}
		m.hidden = hidden
		if err := visit(m); err != nil {
			return err
		}
	}
	return nil
}

// An uncorrelatable in-flight create fences the whole namespace. Quarantine
// is narrower: only persist plausible candidates (same or unknown cwd).
func (f indexFormat) blocked(ctx context.Context, q querier, m driver.Metadata, key, path, lease string) (bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT i.reserved_key,o.native_receipt,i.cwd,o.stage='creating'
		FROM create_intents i JOIN operations o USING(operation_id)
		WHERE i.driver=? AND i.namespace=?
		UNION ALL SELECT native_key,'','',0 FROM uncertain_candidates WHERE native_key=?`, m.Key.Kind, m.Key.Namespace, key)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	cwd := canon(m.CWD)
	for rows.Next() {
		var raw, receipt, expected string
		var creating bool
		if err := rows.Scan(&raw, &receipt, &expected, &creating); err != nil {
			return false, err
		}
		i := Intent{Kind: m.Key.Kind, Namespace: m.Key.Namespace}
		if err := f.decodeReservation(&i, raw, receipt); err != nil {
			return false, err
		}
		if i.ReservedPath != "" && path == "" {
			return false, ErrConflict
		}
		if raw == key || raw != "" && raw == path || receipt != "" && receipt == lease ||
			raw == "" && (creating || expected == cwd || cwd == "") {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) RecordCreateLease(ctx context.Context, op, rel, object string) error {
	return s.write(ctx, func(tx *writeTx) error {
		i, _, err := tx.format.scanIntent(tx.raw.QueryRowContext(ctx, intentSelect+` WHERE i.operation_id=? AND o.stage='creating'`, op))
		if err != nil {
			return err
		}
		codec := tx.format.Policy(i.Kind).Locator
		path, err := encodePath(codec, rel)
		if err != nil || i.ReservedPath != rel || object == "" {
			return ErrConflict
		}
		lease, ok := codec.EncodeLease(object)
		if !ok || lease == "" {
			return ErrConflict
		}
		tx.update(`UPDATE operations SET native_receipt=? WHERE operation_id=? AND kind='create' AND stage='creating'
			AND native_receipt IN ('',?) AND EXISTS(SELECT 1 FROM create_intents i WHERE i.operation_id=? AND i.driver=? AND i.reserved_key=?)`, lease, op, lease, op, i.Kind, path)
		return tx.err
	})
}
