package catalog

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

var (
	ErrOwnership = errors.New("native session belongs to a different logical session")
	ErrConflict  = errors.New("operation does not match its recorded intent")
	ErrPending   = errors.New("native identity reserved by an unresolved creation")
)

type Store struct {
	format    indexFormat
	db        *sql.DB // the single writer
	rd        *sql.DB // readers; db itself where the index cannot keep a write-ahead log
	temp      string
	digestKey []byte
	closeOnce sync.Once
	closeErr  error

	// Fence scan generations, snapshots and positive observations together.
	// Never held across calls to native drivers.
	scanMu sync.Mutex
	scans  map[scanScope]*scanPass
}
type Logical struct {
	ID, RawCWD, CWD, Name, ParentID string
	Hidden                          bool
	Created, Activity               int64
	ProjectCWD                      string // empty for imported native sessions
}

// MatchesCWD reports whether a native metadata CWD still matches this logical
// session's recorded directory.
func (l Logical) MatchesCWD(cwd string) bool {
	if cwd == l.RawCWD {
		return true
	}
	return l.CWD != "" && canon(cwd) == l.CWD
}

// NativeRef identifies the single native session attached to a logical session.
// The zero value represents an unbound session (no native reference yet).
type NativeRef struct {
	Instance     string
	Key          driver.NativeKey
	Availability string
}

// Present reports whether a native session is attached.
func (r NativeRef) Present() bool { return r.Key.ID != "" }

// Session pairs a persistent logical session with its optional native reference.
type Session struct {
	Logical
	Native NativeRef
}

func Open(stateDir string, format driver.IndexFormat) (*Store, error) {
	f := indexFormat{format}
	if !f.valid() {
		return nil, errIndexSchema
	}
	temp := ""
	if stateDir == "" {
		var err error
		temp, err = os.MkdirTemp("", "mogu-logical-*")
		if err != nil {
			return nil, err
		}
		stateDir = temp
	}
	path, fresh, err := prepare(stateDir)
	if err != nil {
		if temp != "" {
			os.RemoveAll(temp)
		}
		return nil, err
	}
	s, u := f.openWriter(path)
	s.temp = temp
	if err = s.initialize(context.Background(), path, fresh); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("open logical index: %w", err)
	}
	// Refuse unsupported persisted evidence before discovery can run.
	if _, err := s.PendingCreates(context.Background()); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	s.openReaders(u)
	return s, nil
}

func (f indexFormat) openWriter(path string) (*Store, url.URL) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	q := url.Values{"mode": {"rw"}, "_pragma": {"foreign_keys(1)", "busy_timeout(2000)", "trusted_schema(0)", "synchronous(FULL)"}, "_txlock": {"immediate"}}
	u.RawQuery = q.Encode()
	db := sql.OpenDB(indexConnector(u.String()))
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return &Store{format: f, db: db, rd: db}, u
}

const readers = 4

// With one connection every read queued behind the write in progress, for as
// long as that write waited for a lock or for fsync. A write-ahead log lets
// readers use their own connections and see the last commit meanwhile. There
// is still one writer, and synchronous=FULL still syncs every commit before
// it returns. The journal mode persists in the file, so it is changed only
// after initialize validated the index. A filesystem that
// cannot share the log's memory map keeps the previous single connection.
func (s *Store) openReaders(u url.URL) {
	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		return
	}
	u.RawQuery = url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(2000)", "trusted_schema(0)", "query_only(1)"}}.Encode()
	s.rd = sql.OpenDB(indexConnector(u.String()))
	s.rd.SetMaxOpenConns(readers)
	s.rd.SetMaxIdleConns(readers)
}
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		// The last connection to close folds the log into the index.
		if s.rd != s.db {
			s.closeErr = s.rd.Close()
		}
		s.closeErr = errors.Join(s.closeErr, s.db.Close())
		if s.temp != "" {
			s.closeErr = errors.Join(s.closeErr, os.RemoveAll(s.temp))
		}
	})
	return s.closeErr
}

// writeTx remembers the first error from a required read, precondition or
// write. Its remaining methods become no-ops. Optional lookups that handle
// sql.ErrNoRows explicitly still use the underlying transaction.
// Store.write rolls back on the first error, which takes precedence over
// a later validation error returned by the callback.
type writeTx struct {
	format indexFormat
	raw    *sql.Tx
	ctx    context.Context
	err    error
}

func readOne[T any](tx *writeTx, scan func(row) (T, error), query string, args ...any) (v T) {
	if tx.err == nil {
		v, tx.err = scan(tx.raw.QueryRowContext(tx.ctx, query, args...))
	}
	return
}
func (tx *writeTx) require(want bool, mismatch error, query string, args ...any) {
	if tx.err == nil {
		tx.err = checkPredicate(tx.ctx, tx.raw, want, mismatch, query, args...)
	}
}
func (tx *writeTx) affected(query string, args ...any) (n int64) {
	if tx.err == nil {
		n, tx.err = affected(tx.raw.ExecContext(tx.ctx, query, args...))
	}
	return
}
func (tx *writeTx) exec(query string, args ...any) {
	if tx.err == nil {
		_, tx.err = tx.raw.ExecContext(tx.ctx, query, args...)
	}
}

// update requires an affected row. An empty match is never a successful grant.
func (tx *writeTx) update(query string, args ...any) {
	if tx.err == nil {
		tx.err = updateOne(tx.raw.ExecContext(tx.ctx, query, args...))
	}
}
func (s *Store) write(ctx context.Context, f func(*writeTx) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	// On cancellation Rollback can return ErrTxDone while database/sql
	// is still rolling back. Conn.Close waits for that rollback to finish.
	defer conn.Close()
	raw, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer raw.Rollback()
	tx := &writeTx{format: s.format, raw: raw, ctx: ctx}
	err = f(tx)
	if failure := cmp.Or(tx.err, err); failure != nil {
		return failure
	}
	return raw.Commit()
}

// A failed write must not publish a provisional result or a dispatch grant.
func committedValue[T any](v T, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}
	return v, nil
}

func (s *Store) Digest(input []byte) []byte {
	h := hmac.New(sha256.New, s.digestKey)
	_, _ = h.Write(input)
	return h.Sum(nil)
}
func canon(s string) string {
	if !filepath.IsAbs(s) || !driver.ValidMetadataCWD(s) {
		return ""
	}
	return filepath.Clean(s)
}
func valid(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
func plainJSONString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x7f || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return false
		}
	}
	return true
}

func keyID(k driver.NativeKey) string {
	if plainJSONString(k.Kind) && plainJSONString(k.Namespace) && plainJSONString(k.ID) && plainJSONString(k.Discriminator) {
		var b strings.Builder
		b.Grow(13 + len(k.Kind) + len(k.Namespace) + len(k.ID) + len(k.Discriminator))
		b.WriteString(`["`)
		b.WriteString(k.Kind)
		b.WriteString(`","`)
		b.WriteString(k.Namespace)
		b.WriteString(`","`)
		b.WriteString(k.ID)
		b.WriteString(`","`)
		b.WriteString(k.Discriminator)
		b.WriteString(`"]`)
		return b.String()
	}
	b, _ := json.Marshal([4]string{k.Kind, k.Namespace, k.ID, k.Discriminator})
	return string(b)
}

func keyIDEqual(k driver.NativeKey, raw string) bool {
	if !plainJSONString(k.Kind) || !plainJSONString(k.Namespace) || !plainJSONString(k.ID) || !plainJSONString(k.Discriminator) {
		return keyID(k) == raw
	}
	wantLen := 13 + len(k.Kind) + len(k.Namespace) + len(k.ID) + len(k.Discriminator)
	if len(raw) != wantLen || raw[0] != '[' || raw[1] != '"' || raw[wantLen-2] != '"' || raw[wantLen-1] != ']' {
		return false
	}
	p := 2
	for idx, s := range [4]string{k.Kind, k.Namespace, k.ID, k.Discriminator} {
		if raw[p:p+len(s)] != s {
			return false
		}
		p += len(s)
		if idx < 3 {
			if raw[p] != '"' || raw[p+1] != ',' || raw[p+2] != '"' {
				return false
			}
			p += 3
		}
	}
	return true
}
func validKey(k driver.NativeKey) bool {
	return k.Kind != "" && valid(k.Kind, 128) && k.Namespace != "" && valid(k.Namespace, 8192) && k.ID != "" && valid(k.ID, 8192) && valid(k.Discriminator, 16384)
}
func validate(instance string, m driver.Metadata) error {
	if instance == "" || !valid(instance, 256) || !validKey(m.Key) {
		return errors.New("invalid native metadata")
	}
	return nil
}

// A single NUL cannot be a valid raw CWD. It records a known empty CWD
// without treating discarded or ambiguous legacy empty text as evidence.
const logicalFields = `logical_id,CASE raw_cwd WHEN char(0) THEN '' ELSE raw_cwd END,cwd,NULLIF(project_cwd,''),NULLIF(name,''),parent_logical_id,hidden,created,activity`

type row interface{ Scan(...any) error }

// collect appends to the supplied slice to preserve empty versus nil lists.
// Always close the cursor before returning the connection to the next query.
func collect[T any](ctx context.Context, q querier, out []T, scan func(row) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func scalar[T any](r row) (v T, err error) {
	err = r.Scan(&v)
	return
}

// checkPredicate distinguishes a negative precondition from a failed query.
func checkPredicate(ctx context.Context, q reader, want bool, mismatch error, query string, args ...any) error {
	got, err := scalar[bool](q.QueryRowContext(ctx, query, args...))
	if err == nil && got != want {
		return mismatch
	}
	return err
}

const nativeRefFields = `instance,driver,namespace,native_id,discriminator,availability`
const nativeRefCoalesce = `coalesce(ns.instance,''),coalesce(ns.driver,''),coalesce(ns.namespace,''),coalesce(ns.native_id,''),coalesce(ns.discriminator,''),coalesce(ns.availability,'')`
const nativeRefSelect = `SELECT ` + nativeRefFields + ` FROM native_sessions`

func nativeRefDest(r *NativeRef) []any {
	return []any{&r.Instance, &r.Key.Kind, &r.Key.Namespace, &r.Key.ID, &r.Key.Discriminator, &r.Availability}
}

func scanNativeRef(r row) (ref NativeRef, err error) {
	err = r.Scan(nativeRefDest(&ref)...)
	return
}

type logicalScanBuf struct {
	v                     Logical
	projectCWD, name, par sql.NullString
}

func (b *logicalScanBuf) dest() []any {
	return []any{&b.v.ID, &b.v.RawCWD, &b.v.CWD, &b.projectCWD, &b.name, &b.par, &b.v.Hidden, &b.v.Created, &b.v.Activity}
}

func (b *logicalScanBuf) finish() Logical {
	b.v.ProjectCWD, b.v.Name, b.v.ParentID = b.projectCWD.String, b.name.String, b.par.String
	return b.v
}

// Reuse scan destinations within one query. Logical has only scalar fields,
// so each successful scan returns an independent value for the result slice.
func logicalScanner() func(row) (Logical, error) {
	var b logicalScanBuf
	dest := b.dest()
	return func(r row) (Logical, error) {
		err := r.Scan(dest...)
		return b.finish(), err
	}
}

func logical(r row) (Logical, error) { return logicalScanner()(r) }

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const logicalByID = `SELECT ` + logicalFields + ` FROM logical_sessions WHERE logical_id=?`

func (tx *writeTx) logical(id string) Logical {
	return readOne(tx, logical, logicalByID, id)
}
func get(ctx context.Context, q reader, id string) (Logical, error) {
	return logical(q.QueryRowContext(ctx, logicalByID, id))
}
func (s *Store) Get(ctx context.Context, id string) (Logical, error) { return get(ctx, s.rd, id) }

// GetSession loads a persistent logical session together with its optional
// native reference in one read. Missing logical rows return sql.ErrNoRows;
// unbound sessions return a zero Native (Native.Present() == false).
func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	var b logicalScanBuf
	var out Session
	dest := append(b.dest(), nativeRefDest(&out.Native)...)
	err := s.rd.QueryRowContext(ctx, `SELECT `+logicalFields+`,`+nativeRefCoalesce+` FROM logical_sessions LEFT JOIN native_sessions ns USING(logical_id) WHERE logical_id=?`, id).Scan(dest...)
	out.Logical = b.finish()
	return out, err
}

func (f ListFilter) where() (string, []any) {
	where := `hidden=? AND state='visible'`
	args := []any{f.hidden}
	if f.hidden {
		where += " AND " + restorable
	}
	if f.project != "" {
		where += " AND (cwd=? OR project_cwd=?)"
		args = append(args, f.project, f.project)
	} else if f.cwd != "" {
		where += " AND cwd=?"
		args = append(args, canon(f.cwd))
	}
	return where, args
}

func selectLogicalRows(ctx context.Context, q querier, capHint int, where string, args ...any) ([]Logical, error) {
	out := make([]Logical, 0, max(0, capHint))
	return collect(ctx, q, out, logicalScanner(), `SELECT `+logicalFields+` FROM logical_sessions WHERE `+where+` ORDER BY activity DESC, logical_id LIMIT ? OFFSET ?`, args...)
}
func (s *Store) Dirs(ctx context.Context) ([]string, error) {
	return collect(ctx, s.rd, []string{}, scalar[string], `SELECT DISTINCT cwd FROM logical_sessions WHERE hidden=0 AND state='visible' ORDER BY cwd`)
}
func affected(r sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
func updateOne(r sql.Result, err error) error {
	n, err := affected(r, err)
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

// Rename stores a local alias. An empty name restores the native title.
func (s *Store) Rename(ctx context.Context, id, name string) error {
	if name != "" && !valid(name, 4096) {
		return errors.New("invalid logical name")
	}
	return updateOne(s.db.ExecContext(ctx, `UPDATE logical_sessions SET name=? WHERE logical_id=?`, name, id))
}

// RecordNativeDeletion records a confirmed unlink, not a restorable archive.
// Discovery may already have marked this native reference missing after the unlink.
func (s *Store) RecordNativeDeletion(ctx context.Context, id string, k driver.NativeKey) error {
	if !s.format.Policy(k.Kind).NativeMutation || !validKey(k) {
		return sql.ErrNoRows
	}
	return s.RecordDeletion(ctx, id, k)
}

// A permanent native deletion retains ownership and receipts but cannot
// be undone by restoring a hidden row.
const restorable = `NOT EXISTS(SELECT 1 FROM native_sessions n
	WHERE n.logical_id=logical_sessions.logical_id AND n.availability='deleted')`

func (s *Store) Hide(ctx context.Context, id string, hidden bool) error {
	return updateOne(s.db.ExecContext(ctx, `UPDATE logical_sessions SET hidden=? WHERE logical_id=? AND `+restorable, hidden, id))
}

// NativeRef returns the single native session attached to id, or the zero value
// when no native session is attached.
func (s *Store) NativeRef(ctx context.Context, id string) (NativeRef, error) {
	ref, err := scanNativeRef(s.rd.QueryRowContext(ctx, nativeRefSelect+` WHERE logical_id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return NativeRef{}, nil
	}
	return ref, err
}
func (tx *writeTx) create(cwd, project, state string) string {
	if tx.err != nil {
		return ""
	}
	id := rand.Text()
	now := time.Now().UnixMilli()
	if cwd == "" {
		cwd = "\x00" // decoded by logicalFields
	} else if !driver.ValidMetadataCWD(cwd) {
		cwd = ""
	}
	// Import order is arbitrary and must not look like user activity.
	var activity int64
	if state == "creating" {
		activity = now
	}
	tx.exec(`INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,project_cwd,state,created,activity) VALUES(?,?,?,?,?,?,?)`, id, cwd, canon(cwd), project, state, now, activity)
	return id
}

const ownerByKey = `SELECT logical_id FROM native_sessions WHERE native_key=?`

// A missing owner may be created. A failed lookup cannot grant ownership.
func (tx *writeTx) findOwner(key string) (id string, found bool) {
	if tx.err != nil {
		return
	}
	id, err := scalar[string](tx.raw.QueryRowContext(tx.ctx, ownerByKey, key))
	if !errors.Is(err, sql.ErrNoRows) {
		tx.err = err
	}
	return id, err == nil
}

// Resolve is read-only. File aliases must be authenticated by the native
// adapter to obtain a NativeKey; a display name or bare native ID is not proof.
func (s *Store) Resolve(ctx context.Context, k driver.NativeKey) (Logical, error) {
	return logical(s.rd.QueryRowContext(ctx, `SELECT `+logicalFields+` FROM logical_sessions WHERE logical_id=(SELECT logical_id FROM native_sessions WHERE native_key=?)`, keyID(k)))
}
func (tx *writeTx) rememberAlias(key, instance string) {
	tx.exec(`INSERT INTO member_instances VALUES(?,?) ON CONFLICT DO NOTHING`, key, instance)
}
func (tx *writeTx) attach(id, instance string, m driver.Metadata) error {
	key := keyID(m.Key)
	if current, found := tx.findOwner(key); !found {
		if tx.logical(id).CWD != canon(m.CWD) {
			return errors.New("native cwd differs from logical session")
		}
		tx.exec(`INSERT INTO native_sessions(native_key,logical_id,driver,namespace,native_id,discriminator,instance) VALUES(?,?,?,?,?,?,?)`, key, id, m.Key.Kind, m.Key.Namespace, m.Key.ID, m.Key.Discriminator, instance)
		tx.exec(`UPDATE logical_sessions SET state='visible' WHERE logical_id=?`, id)
	} else if current != id {
		return ErrOwnership
	}
	tx.rememberAlias(key, instance)
	return tx.err
}

// Observe returns zero,false,nil for a candidate under a creation fence. Its
// native history remains untouched; the next complete scan can publish it
// after resolution. Known keys never get a second owner, including hidden keys.
func (s *Store) Observe(ctx context.Context, instance string, m driver.Metadata) (Logical, bool, error) {
	return s.observe(ctx, instance, m, nil)
}
func (s *Store) observe(ctx context.Context, instance string, m driver.Metadata, scan *ScanToken) (v Logical, changed bool, err error) {
	if err = validate(instance, m); err != nil {
		return
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if err = ctx.Err(); err != nil {
		return
	}
	if scan != nil {
		p := s.pass(*scan, false)
		if p == nil {
			return Logical{}, false, ErrStaleScan
		}
		if row := p.rows[m.Key]; row != nil && row.alias && (row.availability == "deleted" || row.availability == observedAvailability(row.logical, m)) {
			s.markSeen(instance, m.Key, row.logical, row.availability, false)
			return row.logical, false, nil
		}
	}
	var created bool
	err = s.write(ctx, func(tx *writeTx) error {
		var ch bool
		v, ch, created = tx.observeOne(ctx, instance, m)
		changed = ch
		return tx.err
	})
	if err != nil {
		return Logical{}, false, err
	}
	if v.ID != "" {
		s.markSeen(instance, m.Key, v, observedAvailability(v, m), created)
	}
	return
}

func (tx *writeTx) observeOne(ctx context.Context, instance string, m driver.Metadata) (v Logical, changed, created bool) {
	key := keyID(m.Key)
	id, found := tx.findOwner(key)
	if tx.err != nil {
		return
	}
	if !found {
		path, lease := tx.format.reservation(m.Key)
		pending, e := tx.format.blocked(ctx, tx.raw, m, key, path, lease)
		if e != nil {
			tx.err = e
			return
		}
		if pending {
			// Keep ambiguous keys isolated even if the next scan reports a different cwd.
			cwd := canon(m.CWD)
			tx.exec(`INSERT OR IGNORE INTO uncertain_candidates SELECT operation_id,? FROM create_intents JOIN operations o USING(operation_id) WHERE driver=? AND namespace=? AND (reserved_key IN (?,nullif(?,'')) OR o.native_receipt=nullif(?,'') OR (reserved_key='' AND (cwd=? OR ?='')))`, key, m.Key.Kind, m.Key.Namespace, key, path, lease, cwd, cwd)
			return
		}
		id = tx.create(m.CWD, "", "visible")
		if err := tx.attach(id, instance, m); err != nil {
			tx.err = err
			return
		}
		changed, created = true, true
	} else {
		tx.rememberAlias(key, instance)
	}
	v = tx.logical(id)
	availability := observedAvailability(v, m)
	n := tx.affected(`UPDATE native_sessions SET availability=? WHERE native_key=? AND availability<>'deleted' AND availability<>?`, availability, key, availability)
	changed = changed || n != 0
	return
}

func observedAvailability(v Logical, m driver.Metadata) string {
	if v.CWD != "" && m.CWD == v.RawCWD {
		return "available"
	}
	if v.CWD != canon(m.CWD) {
		return "cwd_changed"
	}
	return "available"
}
