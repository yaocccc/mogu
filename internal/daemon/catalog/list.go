package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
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
	return selectLogicalRows(ctx, s.rd, where, append(args, len(ids), 0)...)
}

// ListWindow parses an offset for collecting a bounded result. Call Next
// before returning any rows: it authenticates the supplied cursor against
// the final match set, which may depend on titles held only in memory.
type ListWindow struct {
	Offset int
	Limit  int
	cursor string
}

func ParseListWindow(limit int, cursor string) (ListWindow, error) {
	w := ListWindow{Limit: limit, cursor: cursor}
	if limit <= 0 || limit > 2000 {
		return w, ErrListCursor
	}
	if cursor != "" {
		n, mac, ok := strings.Cut(cursor, ":")
		offset, err := strconv.Atoi(n)
		if !ok || len(mac) != 64 || err != nil || offset <= 0 || offset > 1<<30 {
			return w, ErrListCursor
		}
		w.Offset = offset
	}
	return w, nil
}

func (w ListWindow) Next(s *Store, generation int64, scope string, total int) (string, error) {
	token := func(off int) string {
		return fmt.Sprintf("%d:%x", off, s.Digest([]byte(fmt.Sprintf("list:%d:%d:%d:%s", generation, off, w.Limit, scope))))
	}
	if w.cursor != "" && w.cursor != token(w.Offset) {
		return "", ErrListChanged
	}
	if end := w.Offset + w.Limit; end < total {
		return token(end), nil
	}
	return "", nil
}

type ListPage struct {
	Rows       []Logical
	Total      int
	Next       string
	Generation int64
}

// ListFilter keeps the directory set used for paging and search cursors identical.
type ListFilter struct {
	hidden bool
	cwd    string
	dirs   []string
}

func NewListFilter(cwd string, additional []string, hidden bool) (ListFilter, error) {
	f := ListFilter{hidden: hidden, cwd: cwd}
	if len(additional) == 0 {
		return f, nil
	}
	if len(additional) > 256 {
		return ListFilter{}, errors.New("too many additionalCwds")
	}
	// Never let a malformed directory select the unlocated (cwd='') bucket.
	dirs := append([]string{cwd}, additional...)
	for i, dir := range dirs {
		dirs[i] = canon(dir)
		if dirs[i] == "" {
			return ListFilter{}, errors.New("additionalCwds requires nonempty absolute directories including cwd")
		}
	}
	slices.Sort(dirs)
	dirs = slices.Compact(dirs)
	if len(dirs) == 1 {
		f.cwd = dirs[0]
	} else {
		f.cwd, f.dirs = "", dirs
	}
	return f, nil
}

func (f ListFilter) Scope() string {
	if len(f.dirs) > 0 {
		return fmt.Sprintf("%t:%q", f.hidden, f.dirs)
	}
	// Match listWhere's canonical path, keeping invalid filters distinct from all directories.
	return fmt.Sprintf("%t:%q", f.hidden, cmp.Or(canon(f.cwd), f.cwd))
}

// ListPage reads the count and requested rows in one SQLite snapshot.
// Callers resolve membership and titles only after closing the transaction.
func (s *Store) ListPage(ctx context.Context, cwd string, hidden bool, limit int, cursor string) (ListPage, error) {
	return s.ListFilteredPage(ctx, ListFilter{cwd: cwd, hidden: hidden}, limit, cursor)
}

func (s *Store) ListFilteredPage(ctx context.Context, f ListFilter, limit int, cursor string) (ListPage, error) {
	var p ListPage
	w, err := ParseListWindow(limit, cursor)
	if err != nil {
		return p, err
	}
	conn, err := s.rd.Conn(ctx)
	if err != nil {
		return p, err
	}
	defer conn.Close() // Wait for cancellation rollback, as in Store.write.
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, `SELECT generation FROM list_clock WHERE singleton=1`).Scan(&p.Generation); err != nil {
		return p, err
	}
	where, args := listWhere(f.cwd, f.hidden)
	if len(f.dirs) > 0 {
		where += " AND cwd IN (" + strings.Repeat("?,", len(f.dirs)-1) + "?)"
		for _, dir := range f.dirs {
			args = append(args, dir)
		}
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM logical_sessions WHERE `+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	p.Next, err = w.Next(s, p.Generation, f.Scope(), p.Total)
	if err != nil {
		return p, err
	}
	p.Rows, err = selectLogicalRows(ctx, tx, where, append(args, limit, w.Offset)...)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func sessionIDs(n int) string {
	return "logical_id IN (" + strings.Repeat("?,", n-1) + "?)"
}

// PageMembers resolves the whole page in a single query.
func (s *Store) PageMembers(ctx context.Context, page []Logical) (map[string]Member, error) {
	if len(page) == 0 {
		return nil, nil
	}
	ids := make([]any, len(page))
	for i := range page {
		ids[i] = page[i].ID
	}
	rows, err := s.rd.QueryContext(ctx, "SELECT logical_id,"+memberFields+" FROM native_sessions WHERE "+sessionIDs(len(ids)), ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]Member, len(page))
	for rows.Next() {
		var id string
		var m Member
		if err := rows.Scan(&id, &m.Instance, &m.Key.Kind, &m.Key.Namespace, &m.Key.ID, &m.Key.Discriminator, &m.Availability); err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, rows.Err()
}
