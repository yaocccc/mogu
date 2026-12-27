package catalog

import "context"

// LastAppliedSubmit returns the last accepted route, including direct user
// changes. A later rejection or uncertain write is not evidence of selection.
func (s *Store) LastAppliedSubmit(ctx context.Context, id string) (Operation, error) {
	return operation(s.rd.QueryRowContext(ctx, opSelect+` WHERE logical_id=? AND kind IN `+submitKinds+`
		AND (stage IN ('accepted','completed') OR (stage='failed' AND native_receipt<>''))
		ORDER BY rowid DESC LIMIT 1`, id))
}
