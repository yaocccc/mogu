package catalog

import "context"

// LastSubmitSettings returns the last accepted route, including direct user
// changes. A later rejection or uncertain write is not evidence of selection.
func (s *Store) LastSubmitSettings(ctx context.Context, id string) (route, thinking string, err error) {
	err = s.rd.QueryRowContext(ctx, `SELECT route,thinking FROM operations WHERE logical_id=? AND kind IN `+submitKinds+`
		AND (stage IN ('accepted','completed') OR (stage='failed' AND native_receipt<>''))
		ORDER BY rowid DESC LIMIT 1`, id).Scan(&route, &thinking)
	return
}
