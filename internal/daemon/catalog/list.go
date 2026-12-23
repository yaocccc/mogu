package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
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
	return selectLogicalRows(ctx, s.rd, len(ids), where, append(args, len(ids), 0)...)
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

// ListFilter binds SQL membership and the cursor to the same directory scope.
type ListFilter struct {
	hidden       bool
	cwd, project string
}

func NewListFilter(cwd, project string, hidden bool) (ListFilter, error) {
	if project != "" {
		if cwd != "" {
			return ListFilter{}, errors.New("projectCwd excludes cwd")
		}
		project = canon(project)
		if project == "" {
			return ListFilter{}, errors.New("projectCwd requires an absolute directory")
		}
	}
	return ListFilter{hidden: hidden, cwd: cwd, project: project}, nil
}

func (f ListFilter) Scope() string {
	if f.project != "" {
		return fmt.Sprintf("%t:project:%q", f.hidden, f.project)
	}
	// Keep invalid exact filters distinct from all directories.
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
	where, args := f.where()
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM logical_sessions WHERE `+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	p.Next, err = w.Next(s, p.Generation, f.Scope(), p.Total)
	if err != nil {
		return p, err
	}
	p.Rows, err = selectLogicalRows(ctx, tx, min(limit, max(0, p.Total-w.Offset)), where, append(args, limit, w.Offset)...)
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

// FilteredRow carries the minimal logical and native member fields needed to
// filter and match rows during search without scanning off-page metadata.
type FilteredRow struct {
	ID        string
	CWD       string
	Name      string
	Activity  int64
	Member    Member
	HasMember bool
}

const filteredTextSelect = `SELECT logical_sessions.logical_id,logical_sessions.cwd,logical_sessions.name,logical_sessions.activity,ns.native_key IS NOT NULL,coalesce(ns.instance,''),coalesce(ns.driver,''),coalesce(ns.namespace,''),coalesce(ns.native_id,''),coalesce(ns.discriminator,''),coalesce(ns.availability,'') FROM logical_sessions LEFT JOIN native_sessions ns ON ns.logical_id=logical_sessions.logical_id WHERE `

const filteredSourceSelect = `SELECT logical_sessions.logical_id,ns.native_key IS NOT NULL,coalesce(ns.instance,''),coalesce(ns.driver,''),coalesce(ns.namespace,''),coalesce(ns.native_id,''),coalesce(ns.discriminator,''),coalesce(ns.availability,'') FROM logical_sessions LEFT JOIN native_sessions ns ON ns.logical_id=logical_sessions.logical_id WHERE `

// WalkFiltered streams all logical sessions matching f together with their
// current native member in one read-only SQLite snapshot, avoiding repeated
// OFFSET scans and mid-search generation drift. When hydrate is non-nil, it
// runs inside the same read-only transaction after the scan cursor closes so
// callers can load full Logical metadata only for the returned page window.
func (s *Store) WalkFiltered(
	ctx context.Context,
	f ListFilter,
	withText bool,
	batchSize int,
	fn func(rows []FilteredRow, aliases func(driver.NativeKey) ([]string, error)) error,
	hydrate func(load func([]string) (map[string]Logical, error)) error,
) (int64, error) {
	if batchSize <= 0 {
		batchSize = 1000
	}
	conn, err := s.rd.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var generation int64
	if err = tx.QueryRowContext(ctx, `SELECT generation FROM list_clock WHERE singleton=1`).Scan(&generation); err != nil {
		return 0, err
	}
	where, args := f.where()
	query := filteredSourceSelect
	if withText {
		query = filteredTextSelect
	}
	rows, err := tx.QueryContext(ctx, query+where+` ORDER BY logical_sessions.activity DESC, logical_sessions.logical_id`, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	aliases := func(k driver.NativeKey) ([]string, error) {
		return collect(ctx, tx, nil, scalar[string], `SELECT instance FROM member_instances WHERE native_key=? ORDER BY instance`, keyID(k))
	}
	batch := make([]FilteredRow, 0, batchSize)
	var cur FilteredRow
	var dest []any
	if withText {
		dest = []any{
			&cur.ID, &cur.CWD, &cur.Name, &cur.Activity,
			&cur.HasMember, &cur.Member.Instance, &cur.Member.Key.Kind, &cur.Member.Key.Namespace,
			&cur.Member.Key.ID, &cur.Member.Key.Discriminator, &cur.Member.Availability,
		}
	} else {
		dest = []any{
			&cur.ID,
			&cur.HasMember, &cur.Member.Instance, &cur.Member.Key.Kind, &cur.Member.Key.Namespace,
			&cur.Member.Key.ID, &cur.Member.Key.Discriminator, &cur.Member.Availability,
		}
	}
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return 0, err
		}
		batch = append(batch, cur)
		if len(batch) == batchSize {
			if err = fn(batch, aliases); err != nil {
				return 0, err
			}
			batch = batch[:0]
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	if len(batch) > 0 {
		if err = fn(batch, aliases); err != nil {
			return 0, err
		}
	}
	if err = rows.Close(); err != nil {
		return 0, err
	}
	if hydrate != nil {
		load := func(ids []string) (map[string]Logical, error) {
			if len(ids) == 0 {
				return nil, nil
			}
			qargs := make([]any, 0, len(ids)+2)
			for _, id := range ids {
				qargs = append(qargs, id)
			}
			loaded, err := selectLogicalRows(ctx, tx, len(ids), sessionIDs(len(ids)), append(qargs, len(ids), 0)...)
			if err != nil {
				return nil, err
			}
			out := make(map[string]Logical, len(loaded))
			for _, row := range loaded {
				out[row.ID] = row
			}
			return out, nil
		}
		if err = hydrate(load); err != nil {
			return 0, err
		}
	}
	return generation, tx.Commit()
}
