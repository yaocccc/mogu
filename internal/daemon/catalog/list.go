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
	source       string
}

// WithSource narrows filtered search SQL to rows owned by or aliased to source.
// Scope intentionally omits source because callers bind it in their own search cursor.
func (f ListFilter) WithSource(source string) ListFilter {
	f.source = source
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

// NativeRefs resolves the optional native reference for every session in page
// in a single batch query. Unbound sessions are omitted from the returned map
// (a zero NativeRef has Present() == false).
func (s *Store) NativeRefs(ctx context.Context, page []Logical) (map[string]NativeRef, error) {
	if len(page) == 0 {
		return nil, nil
	}
	ids := make([]any, len(page))
	for i := range page {
		ids[i] = page[i].ID
	}
	rows, err := s.rd.QueryContext(ctx, "SELECT logical_id,"+nativeRefFields+" FROM native_sessions WHERE "+sessionIDs(len(ids)), ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]NativeRef, len(page))
	var id string
	var ref NativeRef
	dest := append([]any{&id}, nativeRefDest(&ref)...)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out[id] = ref
	}
	return out, rows.Err()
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

const filteredTextSelect = `SELECT logical_sessions.logical_id,logical_sessions.cwd,NULLIF(logical_sessions.name,''),logical_sessions.activity,coalesce(ns.instance,''),coalesce(ns.driver,''),coalesce(ns.namespace,''),coalesce(ns.native_id,''),NULLIF(ns.discriminator,''),coalesce(ns.availability,'') FROM logical_sessions LEFT JOIN native_sessions ns ON ns.logical_id=logical_sessions.logical_id WHERE `

const filteredSourceSelect = `SELECT logical_sessions.logical_id,coalesce(ns.instance,''),coalesce(ns.driver,''),coalesce(ns.namespace,''),coalesce(ns.native_id,''),NULLIF(ns.discriminator,''),coalesce(ns.availability,'') FROM logical_sessions LEFT JOIN native_sessions ns ON ns.logical_id=logical_sessions.logical_id WHERE `

func lazyAliasLookup(ctx context.Context, tx *sql.Tx) func(driver.NativeKey) ([]string, error) {
	var loaded bool
	var byKey map[string][]string
	return func(k driver.NativeKey) ([]string, error) {
		if !loaded {
			rows, err := tx.QueryContext(ctx, `SELECT native_key, instance FROM member_instances ORDER BY native_key, instance`)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			byKey = make(map[string][]string)
			var nk, inst string
			for rows.Next() {
				if err := rows.Scan(&nk, &inst); err != nil {
					return nil, err
				}
				byKey[nk] = append(byKey[nk], inst)
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			loaded = true
		}
		return byKey[keyID(k)], nil
	}
}

func (f ListFilter) whereWithSource() (string, []any) {
	where, args := f.where()
	if f.source != "" {
		where += ` AND (ns.instance=? OR EXISTS(SELECT 1 FROM member_instances mi WHERE mi.native_key=ns.native_key AND mi.instance=?))`
		args = append(args, f.source, f.source)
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
	where, args := f.whereWithSource()
	query := filteredSourceSelect
	if withText {
		query = filteredTextSelect
	}
	rows, err := tx.QueryContext(ctx, query+where+` ORDER BY logical_sessions.activity DESC, logical_sessions.logical_id`, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	aliases := lazyAliasLookup(ctx, tx)
	batch := make([]FilteredRow, 0, batchSize)
	var cur FilteredRow
	var name, disc sql.NullString
	var dest []any
	if withText {
		dest = []any{&cur.ID, &cur.CWD, &name, &cur.Activity, &cur.Native.Instance, &cur.Native.Key.Kind, &cur.Native.Key.Namespace, &cur.Native.Key.ID, &disc, &cur.Native.Availability}
	} else {
		dest = []any{&cur.ID, &cur.Native.Instance, &cur.Native.Key.Kind, &cur.Native.Key.Namespace, &cur.Native.Key.ID, &disc, &cur.Native.Availability}
	}
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return 0, err
		}
		cur.Name = name.String
		cur.Native.Key.Discriminator = disc.String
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

// SourceRow is a lightweight row returned by WalkSource. When Direct is true,
// the row is directly owned by the active target source and matches its driver
// kind and namespace, so callers need not fetch NativeRef until hydrating the
// requested page window.
type SourceRow struct {
	ID     string
	Direct bool
	Native NativeRef
}

// WalkSource streams logical sessions that may resolve to source in a single
// read-only SQLite snapshot. When activeKind and activeNS are non-empty, rows
// directly owned by that active backend scan only (logical_id, direct) without
// materializing unused native key strings for off-page rows.
func (s *Store) WalkSource(
	ctx context.Context,
	f ListFilter,
	source, activeKind, activeNS string,
	fn func(row SourceRow, aliases func(driver.NativeKey) ([]string, error)) error,
	hydrate func(load func([]string) (map[string]Session, error)) error,
) (int64, error) {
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
	where, whereArgs := f.where()
	var query string
	var args []any
	if activeKind != "" && activeNS != "" {
		query = `SELECT logical_sessions.logical_id, CASE WHEN ns.instance=? AND ns.driver=? AND ns.namespace=? THEN 1 ELSE 0 END FROM logical_sessions JOIN native_sessions ns ON ns.logical_id=logical_sessions.logical_id WHERE ` +
			where + ` AND (ns.instance=? OR (ns.driver=? AND ns.namespace=? AND EXISTS(SELECT 1 FROM member_instances mi WHERE mi.native_key=ns.native_key AND mi.instance=?))) ORDER BY logical_sessions.activity DESC, logical_sessions.logical_id`
		args = append([]any{source, activeKind, activeNS}, whereArgs...)
		args = append(args, source, activeKind, activeNS, source)
	} else {
		query = `SELECT logical_sessions.logical_id, 0 FROM logical_sessions JOIN native_sessions ns ON ns.logical_id=logical_sessions.logical_id WHERE ` +
			where + ` AND ns.instance=? ORDER BY logical_sessions.activity DESC, logical_sessions.logical_id`
		args = append(whereArgs, source)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	aliases := lazyAliasLookup(ctx, tx)
	var id string
	var direct int
	for rows.Next() {
		if err = rows.Scan(&id, &direct); err != nil {
			return 0, err
		}
		sr := SourceRow{ID: id, Direct: direct == 1}
		if !sr.Direct {
			ref, e := scanNativeRef(tx.QueryRowContext(ctx, nativeRefSelect+` WHERE logical_id=?`, id))
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return 0, e
			}
			sr.Native = ref
		}
		if err = fn(sr, aliases); err != nil {
			return 0, err
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	if err = rows.Close(); err != nil {
		return 0, err
	}
	if hydrate != nil {
		load := func(ids []string) (map[string]Session, error) {
			if len(ids) == 0 {
				return nil, nil
			}
			qargs := make([]any, len(ids))
			for i, id := range ids {
				qargs[i] = id
			}
			qrows, err := tx.QueryContext(ctx, `SELECT `+logicalFields+`,`+nativeRefCoalesce+` FROM logical_sessions LEFT JOIN native_sessions ns USING(logical_id) WHERE `+sessionIDs(len(ids)), qargs...)
			if err != nil {
				return nil, err
			}
			defer qrows.Close()
			out := make(map[string]Session, len(ids))
			var lbuf logicalScanBuf
			var sess Session
			dest := append(lbuf.dest(), nativeRefDest(&sess.Native)...)
			for qrows.Next() {
				if err := qrows.Scan(dest...); err != nil {
					return nil, err
				}
				sess.Logical = lbuf.finish()
				out[sess.ID] = sess
			}
			return out, qrows.Err()
		}
		if err = hydrate(load); err != nil {
			return 0, err
		}
	}
	return generation, tx.Commit()
}
