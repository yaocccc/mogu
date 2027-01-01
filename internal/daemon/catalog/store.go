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
	"sync/atomic"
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
	removing  atomic.Pointer[worktreeGuard]

	// Fence scan generations, snapshots and positive observations together.
	// Never held across calls to native drivers.
	scanMu sync.Mutex
	scans  map[scanScope]*scanPass
}
type Logical struct {
	ID, RawCWD, CWD, Name, ParentID string
	DelegatedBy                     string // independent of native fork ancestry
	Hidden                          bool
	Created, Activity               int64
	LastUserAt                      int64  // Latest confirmed submit dispatch (Unix ms), zero if unknown or not loaded.
	ProjectCWD                      string // empty for imported native sessions
}

// DelegatedAt is fixed when BeginCreate records the child and its parent,
// before the native session is published or can receive follow-up messages.
func (l Logical) DelegatedAt() int64 {
	if l.DelegatedBy == "" {
		return 0
	}
	return l.Created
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
	removing *worktreeGuard
	format   indexFormat
	raw      *sql.Tx
	ctx      context.Context
	err      error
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
	tx := &writeTx{format: s.format, raw: raw, ctx: ctx, removing: s.removing.Load()}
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
func keyID(k driver.NativeKey) string {
	b, _ := json.Marshal([4]string{k.Kind, k.Namespace, k.ID, k.Discriminator})
	return string(b)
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
const logicalFields = `logical_id,CASE raw_cwd WHEN char(0) THEN '' ELSE raw_cwd END,cwd,project_cwd,name,coalesce(parent_logical_id,''),coalesce(delegated_by,''),hidden,created,activity`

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

// Every native column is NULL while a session is still a draft.
const nativeRefFields = `coalesce(instance,''),coalesce(driver,''),coalesce(namespace,''),coalesce(native_id,''),coalesce(discriminator,''),coalesce(availability,'')`
const nativeRefSelect = `SELECT ` + nativeRefFields + ` FROM sessions`

func nativeRefDest(r *NativeRef) []any {
	return []any{&r.Instance, &r.Key.Kind, &r.Key.Namespace, &r.Key.ID, &r.Key.Discriminator, &r.Availability}
}

func scanNativeRef(r row) (ref NativeRef, err error) {
	err = r.Scan(nativeRefDest(&ref)...)
	return
}

func logicalDest(v *Logical) []any {
	return []any{&v.ID, &v.RawCWD, &v.CWD, &v.ProjectCWD, &v.Name, &v.ParentID, &v.DelegatedBy, &v.Hidden, &v.Created, &v.Activity}
}

func logical(r row) (v Logical, err error) {
	err = r.Scan(logicalDest(&v)...)
	return
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const logicalByID = `SELECT ` + logicalFields + ` FROM sessions WHERE logical_id=?`

func (tx *writeTx) logical(id string) Logical {
	return readOne(tx, logical, logicalByID, id)
}
func get(ctx context.Context, q reader, id string) (Logical, error) {
	return logical(q.QueryRowContext(ctx, logicalByID, id))
}
func (s *Store) Get(ctx context.Context, id string) (Logical, error) { return get(ctx, s.rd, id) }

// A discarded draft is retained for its receipts but is no longer a session.
const delegationSession = restorable + ` AND (state='visible' OR EXISTS(
	SELECT 1 FROM operations WHERE logical_id=sessions.logical_id AND ` + pendingCreate + `))`

const subagentWhere = `delegated_by=? AND ` + delegationSession

const sessionFields = logicalFields + "," + nativeRefFields

// Reuse the scan destinations for a query, returning a value copy per row.
func sessionScanner(v *Session, extra ...any) func(row) (Session, error) {
	dest := append(logicalDest(&v.Logical), nativeRefDest(&v.Native)...)
	dest = append(dest, extra...)
	return func(r row) (Session, error) {
		err := r.Scan(dest...)
		return *v, err
	}
}

// Subagents includes pending and archived children, but not forks or permanently deleted sessions.
func (s *Store) Subagents(ctx context.Context, parent string, id *string) ([]Session, error) {
	query := `SELECT ` + sessionFields + ` FROM sessions WHERE ` + subagentWhere
	args := []any{parent}
	if id != nil {
		query += ` AND logical_id=?`
		args = append(args, *id)
	}
	return collect(ctx, s.rd, []Session{}, sessionScanner(new(Session)), query+` ORDER BY activity DESC, logical_id`, args...)
}

// HasSubagents reports whether Subagents would return any rows.
func (s *Store) HasSubagents(ctx context.Context, parent string) (bool, error) {
	return scalar[bool](s.rd.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE `+subagentWhere+`)`, parent))
}

// A late rejection can also be stored as failed. Only terminal turn outcomes
// prove acceptance; acknowledgement alone does not resolve unknown delivery.
const confirmedSubmit = `kind IN ` + submitKinds + ` AND dispatched_at IS NOT NULL AND (
	stage IN ('accepted','completed')
	OR (stage='failed' AND error_category IN ('turn_failed','interrupted'))
	OR (stage='acknowledged' AND error_category='terminal_unknown'))`

// GetSession loads a persistent logical session together with its optional
// native reference in one read. Missing logical rows return sql.ErrNoRows;
// unbound sessions return a zero Native (Native.Present() == false).
func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	var out Session
	scan := sessionScanner(&out, &out.LastUserAt)
	return scan(s.rd.QueryRowContext(ctx, `SELECT `+sessionFields+`,
		(SELECT coalesce(max(dispatched_at),0) FROM operations WHERE logical_id=sessions.logical_id AND `+confirmedSubmit+`)
		FROM sessions WHERE logical_id=?`, id))
}

func (f ListFilter) where() (string, []any) {
	if f.DelegatedBy != "" {
		// Unlike deletion preflight, pagination only tracks published sessions.
		where := `delegated_by=? AND state='visible' AND ` + restorable
		if f.OmitArchived {
			where += ` AND (hidden=0 OR EXISTS(SELECT 1 FROM operations WHERE logical_id=sessions.logical_id AND ` + outstandingOperation + `))`
		}
		return where, []any{f.DelegatedBy}
	}
	where := `hidden=? AND state='visible'`
	args := []any{f.hidden}
	if f.hidden {
		where += " AND " + restorable
	} else {
		// A previous version could permanently delete a parent and keep
		// its children. Let Resume find them without changing ownership.
		where += ` AND (delegated_by IS NULL OR EXISTS (
			SELECT 1 FROM sessions p WHERE p.logical_id=sessions.delegated_by AND p.availability='deleted'))`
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

func selectSessionRows(ctx context.Context, q querier, capHint int, where string, args ...any) ([]Session, error) {
	out := make([]Session, 0, max(0, capHint))
	return collect(ctx, q, out, sessionScanner(new(Session)), `SELECT `+sessionFields+` FROM sessions WHERE `+where+` ORDER BY activity DESC, logical_id LIMIT ? OFFSET ?`, args...)
}
func (s *Store) Dirs(ctx context.Context) ([]string, error) {
	return collect(ctx, s.rd, []string{}, scalar[string], `SELECT DISTINCT cwd FROM sessions WHERE hidden=0 AND state='visible' AND delegated_by IS NULL ORDER BY cwd`)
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
	return updateOne(s.db.ExecContext(ctx, `UPDATE sessions SET name=? WHERE logical_id=?`, name, id))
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
// be undone by restoring a hidden row. Drafts have no availability.
const restorable = `availability IS NOT 'deleted'`

func (s *Store) Hide(ctx context.Context, id string, hidden bool) error {
	return updateOne(s.db.ExecContext(ctx, `UPDATE sessions SET hidden=? WHERE logical_id=? AND `+restorable, hidden, id))
}

// NativeRef returns the single native session attached to id, or the zero value
// when no native session is attached.
func (s *Store) NativeRef(ctx context.Context, id string) (NativeRef, error) {
	ref, err := scanNativeRef(s.rd.QueryRowContext(ctx, nativeRefSelect+` WHERE logical_id=? AND native_key IS NOT NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return NativeRef{}, nil
	}
	return ref, err
}

// create inserts a draft when m is nil. Otherwise it imports a visible
// session bound to m in the same row; the caller has checked m is unowned.
func (tx *writeTx) create(cwd, project, instance string, m *driver.Metadata) string {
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
	if tx.removing != nil && tx.removing.conflicts(cwd, canon(cwd), project) {
		tx.err = ErrConflict
		return ""
	}
	if m == nil {
		tx.exec(`INSERT INTO sessions(logical_id,raw_cwd,cwd,project_cwd,state,created,activity) VALUES(?,?,?,?,'creating',?,?)`, id, cwd, canon(cwd), project, now, now)
		return id
	}
	// Import order is arbitrary and must not look like user activity.
	k := m.Key
	tx.exec(`INSERT INTO sessions(logical_id,raw_cwd,cwd,project_cwd,state,created,activity,native_key,driver,namespace,native_id,discriminator,instance,availability) VALUES(?,?,?,?,'visible',?,0,?,?,?,?,?,?,'available')`,
		id, cwd, canon(cwd), project, now, keyID(k), k.Kind, k.Namespace, k.ID, k.Discriminator, instance)
	return id
}

const ownerByKey = `SELECT logical_id FROM sessions WHERE native_key=?`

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
	return logical(s.rd.QueryRowContext(ctx, `SELECT `+logicalFields+` FROM sessions WHERE native_key=?`, keyID(k)))
}

// attach binds a draft to the native identity from its creation response.
// An identical late reply for the same owner is a no-op.
func (tx *writeTx) attach(id, instance string, m driver.Metadata) error {
	key := keyID(m.Key)
	if current, found := tx.findOwner(key); !found {
		if tx.logical(id).CWD != canon(m.CWD) {
			return errors.New("native cwd differs from logical session")
		}
		tx.update(`UPDATE sessions SET native_key=?,driver=?,namespace=?,native_id=?,discriminator=?,instance=?,availability='available',state='visible'
			WHERE logical_id=? AND state='creating' AND native_key IS NULL`, key, m.Key.Kind, m.Key.Namespace, m.Key.ID, m.Key.Discriminator, instance, id)
	} else if current != id {
		return ErrOwnership
	}
	return tx.err
}

// Observe returns zero,false,nil for a candidate under a creation fence. Its
// native history remains untouched; the next complete scan can publish it
// after resolution. Known keys never get a second owner, including hidden keys.
func (s *Store) Observe(ctx context.Context, instance string, m driver.Metadata) (Logical, bool, error) {
	return s.observe(ctx, instance, m, nil, 0)
}

func (s *Store) observe(ctx context.Context, instance string, m driver.Metadata, scan *ScanToken, at int64) (v Logical, changed bool, err error) {
	if scan != nil && (scan.Generation <= 0 || m.Key.Namespace != scan.Namespace) {
		return Logical{}, false, ErrStaleScan
	}
	if at < 0 {
		return Logical{}, false, errors.New("invalid native activity timestamp")
	}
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
		if row := p.rows[m.Key]; row != nil && at <= row.logical.Activity &&
			(row.availability == "deleted" || row.availability == observedAvailability(row.logical, m)) {
			s.markSeen(instance, m.Key, row.logical, row.availability, false)
			return row.logical, false, nil
		}
	}
	var created bool
	err = s.write(ctx, func(tx *writeTx) error {
		v, changed, created = tx.observeOne(ctx, instance, m)
		if v.ID != "" && at > v.Activity {
			tx.exec(`UPDATE sessions SET activity=? WHERE logical_id=?`, at, v.ID)
			v.Activity, changed = at, true
		}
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
			tx.quarantine(key, m, path, lease)
			return
		}
		id = tx.create(m.CWD, "", instance, &m)
		changed, created = true, true
	}
	v = tx.logical(id)
	availability := observedAvailability(v, m)
	n := tx.affected(`UPDATE sessions SET availability=? WHERE native_key=? AND availability<>'deleted' AND availability<>?`, availability, key, availability)
	changed = changed || n != 0
	return
}

// maxUncertainKeys bounds one creation's quarantine set. A creation that
// collects more candidates keeps discovery incomplete instead of dropping one.
const maxUncertainKeys = 1024

// uncertainMatch selects the active creations a candidate key may belong to.
const uncertainMatch = pendingCreate + ` AND intent_driver=? AND intent_namespace=? AND (reserved_key IN (?,nullif(?,'')) OR native_receipt=nullif(?,'') OR (reserved_key='' AND (intent_cwd=? OR ?='')))
	AND NOT EXISTS(SELECT 1 FROM json_each(operations.uncertain_keys) WHERE value=?)`

func (tx *writeTx) quarantine(key string, m driver.Metadata, path, lease string) {
	cwd := canon(m.CWD)
	args := []any{m.Key.Kind, m.Key.Namespace, key, path, lease, cwd, cwd, key}
	tx.require(false, ErrUnresolved, `SELECT EXISTS(SELECT 1 FROM operations WHERE `+uncertainMatch+` AND json_array_length(coalesce(uncertain_keys,'[]'))>=?)`, append(args, maxUncertainKeys)...)
	tx.exec(`UPDATE operations SET uncertain_keys=json_insert(coalesce(uncertain_keys,'[]'),'$[#]',?) WHERE `+uncertainMatch, append([]any{key}, args...)...)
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
