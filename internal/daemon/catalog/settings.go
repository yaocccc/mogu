package catalog

import (
	"context"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// The settings certificate lives on the session row. A session's native
// identity never changes once bound, so the certificate needs no key of its
// own. settings_state is NULL (no readback), 'fenced' (a setter may be in
// flight) or 'confirmed' (settings_route/settings_thinking were read back).

// SettingsVerified allows an untouched import without a certificate. A bound
// draft has a create receipt and must prove its writer's settings first.
func (s *Store) SettingsVerified(ctx context.Context, id string, k driver.NativeKey) bool {
	ok, err := scalar[bool](s.rd.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM sessions l
		WHERE l.logical_id=? AND l.state='visible' AND l.hidden=0 AND `+availableNativeRef+`
		AND ((l.settings_state IS NULL AND NOT EXISTS(SELECT 1 FROM operations WHERE logical_id=l.logical_id AND kind='create'))
			OR (l.settings_state='confirmed' AND l.settings_route<>''))
		AND NOT EXISTS(SELECT 1 FROM operations f WHERE f.logical_id=l.logical_id AND f.tail_fenced=1)
		AND `+mutationSettled+`)`, id, keyID(k), k.Kind))
	return err == nil && ok
}

// AppliedSettings returns only actual readback for this exact native key.
// An untouched import has no readback.
func (s *Store) AppliedSettings(ctx context.Context, id string, k driver.NativeKey) (route, thinking string, err error) {
	err = s.rd.QueryRowContext(ctx, `SELECT settings_route,settings_thinking FROM sessions
		WHERE logical_id=? AND native_key=? AND settings_state='confirmed' AND settings_route<>''`, id, keyID(k)).Scan(&route, &thinking)
	return
}

// Fence before writing a setter, not after its reply: a crash or an unknown
// delivery cannot leave the old certificate usable.
func (s *Store) FenceSettings(ctx context.Context, id string, k driver.NativeKey) error {
	return s.write(ctx, func(tx *writeTx) error {
		tx.update(`UPDATE sessions AS l SET settings_state='fenced' WHERE l.logical_id=? AND `+availableNativeRef, id, keyID(k), k.Kind)
		return tx.err
	})
}

// ConfirmSettings consumes the exact writer's fence after a live readback.
func (s *Store) ConfirmSettings(ctx context.Context, id string, k driver.NativeKey, route, thinking string) error {
	if route == "" || !metadataToken(route, 8192) || !metadataToken(thinking, 256) {
		return ErrConflict
	}
	return s.write(ctx, func(tx *writeTx) error {
		tx.update(`UPDATE sessions AS l SET settings_state='confirmed',settings_route=?,settings_thinking=?
			WHERE l.logical_id=? AND l.settings_state='fenced' AND `+availableNativeRef, route, thinking, id, keyID(k), k.Kind)
		return tx.err
	})
}
