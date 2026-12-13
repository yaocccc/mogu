package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var ErrListChanged = errors.New("logical list changed")
var ErrListCursor = errors.New("invalid list cursor")

// ListByIDs resolves restored tabs without enumerating unrelated histories.
// Match the visibility rules of the ordinary non-hidden session list.
func (s *Store) ListByIDs(ctx context.Context, ids []string) ([]Logical, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 200 {
		return nil, errors.New("too many session ids")
	}
	args := make([]any, 0, len(ids)+2)
	for _, id := range ids {
		args = append(args, id)
	}
	where := "hidden=0 AND state='visible' AND " + sessionIDs(len(ids))
	return selectLogicalRows(ctx, s.db, where, append(args, len(ids), 0)...)
}

// ListPage validates the query-bound continuation and reads one extra row in
// the same SQLite snapshot. Native title or availability probes run afterwards.
func (s *Store) ListPage(ctx context.Context, cwd string, hidden bool, limit int, cursor string) ([]Logical, string, error) {
	if limit <= 0 || limit > 2000 {
		return nil, "", ErrListCursor
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	var gen int64
	if err = tx.QueryRowContext(ctx, `SELECT generation FROM list_clock WHERE singleton=1`).Scan(&gen); err != nil {
		return nil, "", err
	}
	token := func(off int) string {
		return fmt.Sprintf("%d:%x", off, s.Digest([]byte(fmt.Sprintf("list:%d:%d:%d:%t:%s", gen, off, limit, hidden, cwd))))
	}
	offset := 0
	if cursor != "" {
		n, mac, ok := strings.Cut(cursor, ":")
		offset, err = strconv.Atoi(n)
		if !ok || len(mac) != 64 || err != nil || offset <= 0 || offset > 1<<30 {
			return nil, "", ErrListCursor
		}
		if cursor != token(offset) {
			return nil, "", ErrListChanged
		}
	}
	rows, err := listRows(ctx, tx, cwd, hidden, offset, limit+1)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) > limit {
		next = token(offset + limit)
		rows = rows[:limit]
	}
	return rows, next, tx.Commit()
}

func sessionIDs(n int) string {
	return "logical_id IN (" + strings.Repeat("?,", n-1) + "?)"
}

// PageMembers resolves the whole page in a single query. Keep the same
// ordering as Members: deletion confirmations bind the ordered member set.
func (s *Store) PageMembers(ctx context.Context, page []Logical) (map[string][]Member, error) {
	if len(page) == 0 {
		return nil, nil
	}
	ids := make([]any, len(page))
	for i := range page {
		ids[i] = page[i].ID
	}
	rows, err := s.db.QueryContext(ctx, "SELECT logical_id,"+memberFields+" FROM native_sessions WHERE "+sessionIDs(len(ids))+" ORDER BY logical_id,native_key", ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]Member, len(page))
	for rows.Next() {
		var id string
		var m Member
		if err := rows.Scan(&id, &m.Instance, &m.Key.Kind, &m.Key.Namespace, &m.Key.ID, &m.Key.Discriminator, &m.Availability); err != nil {
			return nil, err
		}
		out[id] = append(out[id], m)
	}
	return out, rows.Err()
}
