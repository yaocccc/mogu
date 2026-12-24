package catalog

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// SettingsVerified allows an untouched import without a certificate. A bound
// draft has a create receipt and must prove its writer's settings first.
func (s *Store) SettingsVerified(ctx context.Context, id string, k driver.NativeKey) bool {
	ok, err := scalar[bool](s.rd.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM logical_sessions l
		LEFT JOIN `+s.format.SettingsTable()+` a ON a.logical_id=l.logical_id
		WHERE l.logical_id=? AND l.state='visible' AND l.hidden=0 AND `+availableNativeRef+`
		AND ((a.logical_id IS NULL AND NOT EXISTS(SELECT 1 FROM operations WHERE logical_id=l.logical_id AND kind='create'))
			OR (a.native_key=? AND a.version>=0 AND a.route<>''))
		AND NOT EXISTS(SELECT 1 FROM tail_fences f WHERE f.logical_id=l.logical_id)
		AND `+mutationSettled+`)`, id, keyID(k), k.Kind, keyID(k)))
	return err == nil && ok
}

// AppliedSettings returns only actual readback, including older nonnegative
// certificates for this exact native key. An untouched import has no readback.
func (s *Store) AppliedSettings(ctx context.Context, id string, k driver.NativeKey) (route, thinking string, err error) {
	err = s.rd.QueryRowContext(ctx, `SELECT route,thinking FROM `+s.format.SettingsTable()+`
		WHERE logical_id=? AND native_key=? AND version>=0 AND route<>''`, id, keyID(k)).Scan(&route, &thinking)
	return
}

// Fence before writing a setter, not after its reply: a crash or an unknown
// delivery cannot leave the old certificate usable.
func (s *Store) FenceSettings(ctx context.Context, id string, k driver.NativeKey) error {
	return s.write(ctx, func(tx *writeTx) error {
		tx.update(`INSERT INTO `+s.format.SettingsTable()+`(logical_id,native_key,version)
			SELECT l.logical_id,?,-1 FROM logical_sessions l WHERE l.logical_id=? AND `+availableNativeRef+`
			ON CONFLICT(logical_id) DO UPDATE SET native_key=excluded.native_key,version=-1`, keyID(k), id, keyID(k), k.Kind)
		return tx.err
	})
}

// ConfirmSettings consumes the exact writer's fence after a live readback.
func (s *Store) ConfirmSettings(ctx context.Context, id string, k driver.NativeKey, route, thinking string) error {
	if route == "" || !metadataToken(route, 8192) || !metadataToken(thinking, 256) {
		return ErrConflict
	}
	return s.write(ctx, func(tx *writeTx) error {
		tx.update(`UPDATE `+s.format.SettingsTable()+` AS l SET version=0,route=?,thinking=?
			WHERE logical_id=? AND native_key=? AND version=-1 AND `+availableNativeRef, route, thinking, id, keyID(k), keyID(k), k.Kind)
		return tx.err
	})
}
