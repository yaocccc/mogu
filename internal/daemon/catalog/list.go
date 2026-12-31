package catalog

import (
	"cmp"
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
// Explicit lookup also resolves children opened from their parent's summary.
func (s *Store) ListByIDs(ctx context.Context, ids []string) ([]Session, error) {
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
	return selectSessionRows(ctx, s.rd, len(ids), where, append(args, len(ids), 0)...)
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
	Rows       []Session
	Total      int
	Next       string
	Generation int64
}

// ListFilter binds SQL membership and the cursor to the same directory scope.
type ListFilter struct {
	DelegatedBy  string
	OmitArchived bool
	ByLastUser   bool // Order by confirmed submit dispatch instead of session activity.
	hidden       bool
	cwd, project string
	// source narrows search SQL to rows owned by the instance or stored in
	// its native namespace (kind and ns), which is where its aliases live.
	source, kind, ns string
}

// WithSource narrows filtered search SQL to rows owned by source or kept in
// the same native store. Scope intentionally omits source because callers
// bind it in their own search cursor.
func (f ListFilter) WithSource(source, kind, ns string) ListFilter {
	f.source, f.kind, f.ns = source, kind, ns
	return f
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
	if f.DelegatedBy != "" {
		return fmt.Sprintf("children:%t:%s", f.OmitArchived, f.DelegatedBy)
	}
	if f.project != "" {
		return fmt.Sprintf("%t:project:%q", f.hidden, f.project)
	}
	// Keep invalid exact filters distinct from all directories.
	return fmt.Sprintf("%t:%q", f.hidden, cmp.Or(canon(f.cwd), f.cwd))
}

// ListPage reads the count, logical rows and native references in one
// SQLite snapshot. Callers resolve titles after closing the transaction.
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
	if err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, metaGeneration).Scan(&p.Generation); err != nil {
		return p, err
	}
	if f.ByLastUser {
		p, err = s.lastUserPage(ctx, tx, f, w, p.Generation)
		if err != nil {
			return p, err
		}
		return p, tx.Commit()
	}
	where, args := f.where()
	scope := f.Scope()
	if f.OmitArchived {
		// Ledger changes don't bump the session generation. Bind the cursor
		// to the archived members retained for their pending operations.
		var retained string
		err = tx.QueryRowContext(ctx, `SELECT count(*), coalesce(group_concat(logical_id ORDER BY logical_id) FILTER (WHERE hidden=1),'') FROM sessions WHERE `+where, args...).Scan(&p.Total, &retained)
		scope += ":" + retained
	} else {
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE `+where, args...).Scan(&p.Total)
	}
	if err != nil {
		return p, err
	}
	p.Next, err = w.Next(s, p.Generation, scope, p.Total)
	if err != nil {
		return p, err
	}
	p.Rows, err = selectSessionRows(ctx, tx, min(limit, max(0, p.Total-w.Offset)), where, append(args, limit, w.Offset)...)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func (s *Store) lastUserPage(ctx context.Context, tx *sql.Tx, f ListFilter, w ListWindow, generation int64) (ListPage, error) {
	p := ListPage{Generation: generation}
	where, args := f.where()
	// Session generation does not track ledger writes. Confirmed submits stay
	// confirmed through terminal transitions, so counting them across the full
	// scope also catches late acceptance below the newest dispatch.
	var confirmed int64
	var v Session
	scan := sessionScanner(&v, &v.LastUserAt, &p.Total, &confirmed)
	// Rank IDs first so the window need not carry every session's metadata.
	const order = " ORDER BY last_user DESC, CASE WHEN last_user IS NULL THEN activity END DESC, logical_id"
	rows, err := collect(ctx, tx, []Session{}, scan, `WITH page AS (
		SELECT logical_id, max(dispatched_at) AS last_user, count(*) OVER () AS total, sum(count(dispatched_at)) OVER () AS confirmed
		FROM sessions LEFT JOIN (SELECT logical_id,dispatched_at FROM operations WHERE `+confirmedSubmit+`) USING(logical_id)
		WHERE `+where+` GROUP BY logical_id`+order+` LIMIT ? OFFSET ?)
		SELECT `+sessionFields+`, coalesce(last_user,0), total, confirmed
		FROM page JOIN sessions USING(logical_id)`+order, append(args, w.Limit, w.Offset)...)
	if err != nil {
		return p, err
	}
	scope := fmt.Sprintf("last-user:%d:%s", confirmed, f.Scope())
	p.Next, err = w.Next(s, generation, scope, p.Total)
	if err == nil {
		p.Rows = rows
	}
	return p, err
}

func sessionIDs(n int) string {
	return "logical_id IN (" + strings.Repeat("?,", n-1) + "?)"
}

// FilteredRow carries the minimal logical and optional native reference fields
// needed to filter and match rows during search without scanning off-page metadata.
type FilteredRow struct {
	ID       string
	CWD      string
	Name     string
	Activity int64
	Native   NativeRef
}

const filteredSelect = `SELECT logical_id,cwd,NULLIF(name,''),activity,coalesce(instance,''),coalesce(driver,''),coalesce(namespace,''),coalesce(native_id,''),NULLIF(discriminator,''),coalesce(availability,'') FROM sessions WHERE `

func (f ListFilter) whereWithSource() (string, []any) {
	where, args := f.where()
	switch {
	case f.source == "":
	case f.kind == "" || f.ns == "":
		where += ` AND instance=?`
		args = append(args, f.source)
	default:
		where += ` AND (instance=? OR (driver=? AND namespace=?))`
		args = append(args, f.source, f.kind, f.ns)
	}
	return where, args
}

// WalkFiltered streams all logical sessions matching f together with their
// optional native reference in one read-only SQLite snapshot, avoiding repeated
// OFFSET scans and mid-search generation drift. When hydrate is non-nil, it
// runs inside the same read-only transaction after the scan cursor closes so
// callers can load full Logical metadata only for the returned page window.
func (s *Store) WalkFiltered(
	ctx context.Context,
	f ListFilter,
	batchSize int,
	fn func(rows []FilteredRow) error,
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
	if err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, metaGeneration).Scan(&generation); err != nil {
		return 0, err
	}
	where, args := f.whereWithSource()
	rows, err := tx.QueryContext(ctx, filteredSelect+where+` ORDER BY activity DESC, logical_id`, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	batch := make([]FilteredRow, 0, batchSize)
	var cur FilteredRow
	var name, disc sql.NullString
	dest := []any{&cur.ID, &cur.CWD, &name, &cur.Activity, &cur.Native.Instance, &cur.Native.Key.Kind, &cur.Native.Key.Namespace, &cur.Native.Key.ID, &disc, &cur.Native.Availability}
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return 0, err
		}
		cur.Name = name.String
		cur.Native.Key.Discriminator = disc.String
		batch = append(batch, cur)
		if len(batch) == batchSize {
			if err = fn(batch); err != nil {
				return 0, err
			}
			batch = batch[:0]
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	if len(batch) > 0 {
		if err = fn(batch); err != nil {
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
			qargs := make([]any, 0, len(ids))
			for _, id := range ids {
				qargs = append(qargs, id)
			}
			loaded, err := collect(ctx, tx, make([]Logical, 0, len(ids)), logical, `SELECT `+logicalFields+` FROM sessions WHERE `+sessionIDs(len(ids)), qargs...)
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
