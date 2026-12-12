package catalog

import (
	"context"
	"database/sql"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// A route selection alone is never proof about a Pi process. Version -1 is
// a durable fence: settings may have changed, but no live read confirmed them.
const purePiMember = `EXISTS(SELECT 1 FROM native_sessions n WHERE n.logical_id=l.logical_id AND n.native_key=? AND n.driver='pi' AND n.availability='available') AND (SELECT count(*) FROM native_sessions n WHERE n.logical_id=l.logical_id)=1`

func compatiblePi(ctx context.Context, q reader, id string, k driver.NativeKey) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM logical_sessions l LEFT JOIN pi_applied a ON a.logical_id=l.logical_id WHERE l.logical_id=? AND l.hidden=0 AND `+purePiMember+` AND ((a.logical_id IS NULL AND l.selection_version=0 AND l.selected_route='') OR (a.version=l.selection_version AND a.route=l.selected_route AND (l.selected_thinking='' OR a.thinking=l.selected_thinking) AND a.native_key=?)) AND NOT EXISTS(SELECT 1 FROM tail_fences f WHERE f.logical_id=l.logical_id) AND NOT EXISTS(SELECT 1 FROM operations o WHERE o.logical_id=l.logical_id AND o.kind IN `+submitKinds+` AND o.stage IN ('registered','queued','send_attempting','accepted','unknown')))`, id, keyID(k), keyID(k)).Scan(&ok)
	return ok, err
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
	return s.write(ctx, func(tx *sql.Tx) error {
		if legacy {
			ok, e := compatiblePi(ctx, tx, id, k)
			if e != nil {
				return e
			}
			if !ok {
				return ErrConflict
			}
			row, e := get(ctx, tx, id)
			if e != nil {
				return e
			}
			if row.SelectionVersion != version {
				return ErrSelectionConflict
			}
		}
		return updateOne(tx.ExecContext(ctx, `INSERT INTO pi_applied(logical_id,native_key,version) SELECT l.logical_id,?,-1 FROM logical_sessions l WHERE l.logical_id=? AND `+purePiMember+` ON CONFLICT(logical_id) DO UPDATE SET native_key=excluded.native_key,version=-1`, keyID(k), id, keyID(k)))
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
	err := s.write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = get(ctx, tx, id)
		if err != nil {
			return err
		}
		if out.SelectionVersion != version {
			return ErrSelectionConflict
		}
		if !legacy && (out.SelectedRoute != route || out.Thinking != "" && out.Thinking != thinking) {
			return ErrSelectionConflict
		}
		if legacy {
			if err = updateOne(tx.ExecContext(ctx, `UPDATE logical_sessions SET selected_route=?,selected_thinking=?,selection_version=selection_version+1 WHERE logical_id=? AND selection_version=?`, route, thinking, id, version)); err != nil {
				return err
			}
			out.SelectedRoute, out.Thinking, out.SelectionVersion = route, thinking, version+1
		}
		return updateOne(tx.ExecContext(ctx, `UPDATE pi_applied SET version=?,route=?,thinking=? WHERE logical_id=? AND native_key=? AND version=-1 AND EXISTS(SELECT 1 FROM logical_sessions l WHERE l.logical_id=pi_applied.logical_id AND `+purePiMember+`)`, out.SelectionVersion, route, thinking, id, keyID(k), keyID(k)))
	})
	return out, err
}
