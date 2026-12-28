package catalog

import (
	"context"
	"encoding/json"
)

// Only native row identities go in meta. Scope them to the logical owner,
// never to a branch offset, title or the contents of a message.
func quietPrefix(logical string) string { return "quiet:" + logical }

func (s *Store) RememberQuiet(ctx context.Context, logical string, ids []string) error {
	return s.write(ctx, func(tx *writeTx) error {
		for _, id := range ids {
			tx.exec(`INSERT OR IGNORE INTO meta(key,value) VALUES(?,1)`, quietPrefix(logical)+":"+id)
		}
		return tx.err
	})
}

// Look up only the projected window, using the meta primary key.
func (s *Store) QuietRows(ctx context.Context, logical string, ids []string) ([]string, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return collect(ctx, s.rd, nil, scalar[string], `SELECT j.value FROM json_each(?) j
		WHERE EXISTS (SELECT 1 FROM meta WHERE key=? || j.value AND value=1)`, string(raw), quietPrefix(logical)+":")
}
