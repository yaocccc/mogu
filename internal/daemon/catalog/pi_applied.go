package catalog

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// A route selection alone is never proof about a Pi process. Version -1 is
// a durable fence: settings may have changed, but no live read confirmed them.
const purePiMember = `EXISTS(SELECT 1 FROM native_sessions n WHERE n.logical_id=l.logical_id AND n.native_key=? AND n.driver='pi' AND n.availability='available') AND (SELECT count(*) FROM native_sessions n WHERE n.logical_id=l.logical_id)=1`

func compatiblePi(ctx context.Context, q reader, id string, k driver.NativeKey) (bool, error) {
	return scalar[bool](q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM logical_sessions l LEFT JOIN pi_applied a ON a.logical_id=l.logical_id WHERE l.logical_id=? AND l.hidden=0 AND `+purePiMember+` AND ((a.logical_id IS NULL AND l.selection_version=0 AND l.selected_route='') OR (a.version=l.selection_version AND a.route=l.selected_route AND (l.selected_thinking='' OR a.thinking=l.selected_thinking) AND a.native_key=?)) AND NOT EXISTS(SELECT 1 FROM tail_fences f WHERE f.logical_id=l.logical_id) AND NOT EXISTS(SELECT 1 FROM operations o WHERE o.logical_id=l.logical_id AND o.kind IN `+submitKinds+` AND o.stage IN ('registered','queued','send_attempting','accepted','unknown')))`, id, keyID(k), keyID(k)))
}
func (s *Store) CompatiblePi(ctx context.Context, id string, k driver.NativeKey) bool {
	ok, err := compatiblePi(ctx, s.db, id, k)
	return err == nil && ok
}

// AppliedPi returns a live certificate for this exact selection generation.
func (s *Store) AppliedPi(ctx context.Context, id string, version uint64, k driver.NativeKey) (route, thinking string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT route,thinking FROM pi_applied WHERE logical_id=? AND native_key=? AND version=?`, id, keyID(k), version).Scan(&route, &thinking)
	return
}

// Fence before writing a setter, not after its reply: a crash or an unknown
// delivery cannot leave the old certificate usable. Legacy admission also
// rechecks compatibility in this transaction.
func (s *Store) FencePiSettings(ctx context.Context, id string, k driver.NativeKey, legacy bool, version uint64) error {
	return s.write(ctx, func(tx *writeTx) error {
		if legacy {
			ok, e := compatiblePi(ctx, tx.raw, id, k)
			if e != nil {
				return e
			}
			if !ok {
				return ErrConflict
			}
			if tx.logical(id).SelectionVersion != version {
				return ErrSelectionConflict
			}
		}
		tx.update(`INSERT INTO pi_applied(logical_id,native_key,version) SELECT l.logical_id,?,-1 FROM logical_sessions l WHERE l.logical_id=? AND `+purePiMember+` ON CONFLICT(logical_id) DO UPDATE SET native_key=excluded.native_key,version=-1`, keyID(k), id, keyID(k))
		return tx.err
	})
}

// ConfirmPi records a checked live model and level. A legacy setter changes
// the shared selection; a routed send only attests its already-chosen version.
// Neither can bless a different member or overwrite an intervening selection.
func (s *Store) ConfirmPi(ctx context.Context, id string, k driver.NativeKey, route, thinking string, version uint64, legacy bool) (Logical, error) {
	var out Logical
	if route == "" || !metadataToken(route, 8192) || !metadataToken(thinking, 256) {
		return out, ErrConflict
	}
	err := s.write(ctx, func(tx *writeTx) error {
		if legacy {
			if e := tx.setSelection(&out, id, route, thinking, version); e != nil {
				return e
			}
		} else {
			out = tx.logical(id)
			if out.SelectionVersion != version || out.SelectedRoute != route || out.Thinking != "" && out.Thinking != thinking {
				return ErrSelectionConflict
			}
		}
		tx.update(`UPDATE pi_applied SET version=?,route=?,thinking=? WHERE logical_id=? AND native_key=? AND version=-1 AND EXISTS(SELECT 1 FROM logical_sessions l WHERE l.logical_id=pi_applied.logical_id AND `+purePiMember+`)`, out.SelectionVersion, route, thinking, id, keyID(k), keyID(k))
		return tx.err
	})
	return out, err
}
