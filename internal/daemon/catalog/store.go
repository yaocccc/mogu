package catalog

import (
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
	db        *sql.DB
	temp      string
	digestKey []byte
	closeOnce sync.Once
	closeErr  error
}
type Logical struct {
	ID, RawCWD, CWD, Name, ParentID, SelectedRoute, Thinking string
	SelectionVersion, HistorySeq                             uint64
	Hidden                                                   bool
	Created, Activity                                        int64
}
type Member struct {
	Instance     string
	Key          driver.NativeKey
	Availability string
}

func Open(stateDir string) (*Store, error) {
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
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	q := url.Values{"mode": {"rw"}, "_pragma": {"foreign_keys(1)", "busy_timeout(2000)", "trusted_schema(0)", "synchronous(FULL)"}, "_txlock": {"immediate"}}
	u.RawQuery = q.Encode()
	db := sql.OpenDB(indexConnector(u.String()))
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s := &Store{db: db, temp: temp}
	if err = s.initialize(context.Background(), path, fresh); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("open logical index (do not rebuild; check backup): %w", err)
	}
	return s, nil
}
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.db.Close()
		if s.temp != "" {
			s.closeErr = errors.Join(s.closeErr, os.RemoveAll(s.temp))
		}
	})
	return s.closeErr
}
func (s *Store) write(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) Digest(input []byte) []byte {
	h := hmac.New(sha256.New, s.digestKey)
	_, _ = h.Write(input)
	return h.Sum(nil)
}
func canon(s string) string {
	if !filepath.IsAbs(s) || !valid(s, 32768) {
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

const logicalFields = `logical_id,raw_cwd,cwd,name,coalesce(parent_logical_id,''),selected_route,selected_thinking,selection_version,history_seq,hidden,created,activity`

type row interface{ Scan(...any) error }

func logical(r row) (v Logical, err error) {
	err = r.Scan(&v.ID, &v.RawCWD, &v.CWD, &v.Name, &v.ParentID, &v.SelectedRoute, &v.Thinking, &v.SelectionVersion, &v.HistorySeq, &v.Hidden, &v.Created, &v.Activity)
	return
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func get(ctx context.Context, q reader, id string) (Logical, error) {
	return logical(q.QueryRowContext(ctx, `SELECT `+logicalFields+` FROM logical_sessions WHERE logical_id=?`, id))
}
func (s *Store) Get(ctx context.Context, id string) (Logical, error) { return get(ctx, s.db, id) }
func (s *Store) List(ctx context.Context, cwd string, hidden bool, offset, limit int) ([]Logical, error) {
	if offset < 0 || limit < 0 {
		return nil, errors.New("invalid list bounds")
	}
	if limit == 0 {
		limit = 200
	}
	if limit > 2000 {
		limit = 2000
	}
	return listRows(ctx, s.db, cwd, hidden, offset, limit)
}

func listRows(ctx context.Context, q querier, cwd string, hidden bool, offset, limit int) ([]Logical, error) {
	where := `hidden=? AND state='visible'`
	args := []any{hidden}
	if hidden {
		where += " AND " + restorable
	}
	if cwd != "" {
		where += " AND cwd=?"
		args = append(args, canon(cwd))
	}
	return selectLogicalRows(ctx, q, where, append(args, limit, offset)...)
}

func selectLogicalRows(ctx context.Context, q querier, where string, args ...any) ([]Logical, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+logicalFields+` FROM logical_sessions WHERE `+where+` ORDER BY activity DESC, logical_id LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Logical{}
	for rows.Next() {
		v, err := logical(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Store) Dirs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT cwd FROM logical_sessions WHERE hidden=0 AND state='visible' ORDER BY cwd`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var cwd string
		if err := rows.Scan(&cwd); err != nil {
			return nil, err
		}
		out = append(out, cwd)
	}
	return out, rows.Err()
}
func updateOne(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
func (s *Store) Rename(ctx context.Context, id, name string) error {
	if !valid(name, 4096) {
		return errors.New("invalid logical name")
	}
	return updateOne(s.db.ExecContext(ctx, `UPDATE logical_sessions SET name=? WHERE logical_id=?`, name, id))
}

// RecordPiName mirrors a confirmed native rename only while the exact Pi
// member is still the sole visible owner. A late native result must not
// replace the display name of a mixed or hidden conversation.
func (s *Store) RecordPiName(ctx context.Context, id string, k driver.NativeKey, name string) error {
	if !valid(name, 4096) {
		return errors.New("invalid logical name")
	}
	return updateOne(s.db.ExecContext(ctx, `UPDATE logical_sessions AS l SET name=? WHERE l.logical_id=? AND l.hidden=0 AND `+purePiMember, name, id, keyID(k)))
}

// RecordPiDeletion removes an explicitly deleted pure Pi session from the
// normal listing. External disappearance alone never hides a logical row.
// Discovery may already have marked this member missing after the unlink.
func (s *Store) RecordPiDeletion(ctx context.Context, id string, k driver.NativeKey) error {
	return updateOne(s.db.ExecContext(ctx, `UPDATE logical_sessions SET hidden=1 WHERE logical_id=? AND (SELECT count(*) FROM native_sessions WHERE logical_id=?)=1 AND EXISTS(SELECT 1 FROM native_sessions WHERE logical_id=? AND driver='pi' AND native_key=?)`, id, id, id, keyID(k)))
}

// A permanent native deletion retains ownership and receipts but cannot
// be undone by restoring a hidden row.
const restorable = `(EXISTS(SELECT 1 FROM native_sessions n
	WHERE n.logical_id=logical_sessions.logical_id AND n.availability<>'deleted')
	OR NOT EXISTS(SELECT 1 FROM native_sessions n WHERE n.logical_id=logical_sessions.logical_id))`

func (s *Store) Hide(ctx context.Context, id string, hidden bool) error {
	return updateOne(s.db.ExecContext(ctx, `UPDATE logical_sessions SET hidden=? WHERE logical_id=? AND `+restorable, hidden, id))
}
func (s *Store) Members(ctx context.Context, id string) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT instance,driver,namespace,native_id,discriminator,availability FROM native_sessions WHERE logical_id=? ORDER BY native_key`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		var m Member
		if err = rows.Scan(&m.Instance, &m.Key.Kind, &m.Key.Namespace, &m.Key.ID, &m.Key.Discriminator, &m.Availability); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func create(ctx context.Context, tx *sql.Tx, cwd, state string) (string, error) {
	id := rand.Text()
	now := time.Now().UnixMilli()
	if !valid(cwd, 32768) {
		cwd = ""
	}
	// Import order is arbitrary and must not look like user activity.
	var activity int64
	if state == "creating" {
		activity = now
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,state,created,activity) VALUES(?,?,?,?,?,?)`, id, cwd, canon(cwd), state, now, activity)
	return id, err
}
func owner(ctx context.Context, q reader, key string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT logical_id FROM native_sessions WHERE native_key=?`, key).Scan(&id)
	return id, err
}

// Resolve is read-only. File aliases must be authenticated by the native
// adapter to obtain a NativeKey; a display name or bare native ID is not proof.
func (s *Store) Resolve(ctx context.Context, k driver.NativeKey) (Logical, error) {
	return logical(s.db.QueryRowContext(ctx, `SELECT `+logicalFields+` FROM logical_sessions WHERE logical_id=(SELECT logical_id FROM native_sessions WHERE native_key=?)`, keyID(k)))
}
func rememberAlias(ctx context.Context, tx *sql.Tx, key, instance string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO member_instances VALUES(?,?) ON CONFLICT DO NOTHING`, key, instance)
	return err
}
func attach(ctx context.Context, tx *sql.Tx, id, instance string, m driver.Metadata, source string) error {
	key := keyID(m.Key)
	cur, err := owner(ctx, tx, key)
	if err == nil {
		if cur != id {
			return ErrOwnership
		}
		return rememberAlias(ctx, tx, key, instance)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	v, err := get(ctx, tx, id)
	if err != nil {
		return err
	}
	if v.CWD != canon(m.CWD) {
		return errors.New("native cwd differs from logical session")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO native_sessions(native_key,logical_id,driver,namespace,native_id,discriminator,instance,source) VALUES(?,?,?,?,?,?,?,?)`, key, id, m.Key.Kind, m.Key.Namespace, m.Key.ID, m.Key.Discriminator, instance, source)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE logical_sessions SET state='visible' WHERE logical_id=?`, id)
	if err != nil {
		return err
	}
	return rememberAlias(ctx, tx, key, instance)
}
func blocked(ctx context.Context, q reader, m driver.Metadata) (bool, error) {
	var b bool
	key, cwd := keyID(m.Key), canon(m.CWD)
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM create_intents i JOIN operations o USING(operation_id) WHERE i.driver=? AND i.namespace=? AND (i.reserved_key IN (?,nullif(?,'')) OR o.native_receipt=nullif(?,'') OR (i.reserved_key='' AND (o.stage='creating' OR i.cwd=? OR ?='')))) OR EXISTS(SELECT 1 FROM uncertain_candidates WHERE native_key=?)`, m.Key.Kind, m.Key.Namespace, key, keyPath(m.Key), leaseReceipt(m.Key), cwd, cwd, key).Scan(&b)
	return b, err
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
	err = s.write(ctx, func(tx *sql.Tx) error {
		if scan != nil {
			var ok bool
			e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM discovery_state WHERE instance=? AND namespace=? AND generation=? AND availability='scanning')`, scan.Instance, scan.Namespace, scan.Generation).Scan(&ok)
			if e != nil {
				return e
			}
			if !ok {
				return ErrStaleScan
			}
		}
		key := keyID(m.Key)
		id, e := owner(ctx, tx, key)
		if errors.Is(e, sql.ErrNoRows) {
			pending, e := blocked(ctx, tx, m)
			if e != nil {
				return e
			}
			if pending {
				// Keep ambiguous keys isolated even if the next scan reports a different cwd.
				cwd := canon(m.CWD)
				_, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO uncertain_candidates SELECT operation_id,? FROM create_intents JOIN operations o USING(operation_id) WHERE driver=? AND namespace=? AND (reserved_key IN (?,nullif(?,'')) OR o.native_receipt=nullif(?,'') OR (reserved_key='' AND (cwd=? OR ?='')))`, key, m.Key.Kind, m.Key.Namespace, key, keyPath(m.Key), leaseReceipt(m.Key), cwd, cwd)
				return e
			}
			id, e = create(ctx, tx, m.CWD, "visible")
			if e != nil {
				return e
			}
			if e = attach(ctx, tx, id, instance, m, "discovery"); e != nil {
				return e
			}
			changed = true
		} else if e != nil {
			return e
		} else if e = rememberAlias(ctx, tx, key, instance); e != nil {
			return e
		}
		v, e = get(ctx, tx, id)
		if e != nil {
			return e
		}
		availability := "available"
		if v.CWD != canon(m.CWD) {
			availability = "cwd_changed"
		}
		r, e := tx.ExecContext(ctx, `UPDATE native_sessions SET availability=? WHERE native_key=? AND availability<>'deleted' AND availability<>?`, availability, key, availability)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		changed = changed || n != 0
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE native_sessions SET discovery_batch=d.generation FROM discovery_state d WHERE native_key=? AND d.instance=native_sessions.instance AND d.namespace=native_sessions.namespace AND discovery_batch<d.generation`, key)
		return e
	})
	if err != nil {
		return Logical{}, false, err
	}
	return
}

// Claim is only used to construct legacy mixed-session fixtures. New sessions
// are always observed or committed under a separate index ID.
// Claim explicitly attaches an authenticated native key. It cannot steal a
// published reference, steal an intent, or add a new timeline interval when
// merely registering another member of an existing logical history.
func (s *Store) Claim(ctx context.Context, id, instance string, m driver.Metadata) error {
	if err := validate(instance, m); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		b, err := blocked(ctx, tx, m)
		if err != nil {
			return err
		}
		if b {
			return ErrPending
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO segments(segment_id,logical_id,ordinal,native_key,state)
			SELECT ?,logical_id,0,native_key,'open' FROM native_sessions WHERE logical_id=?
			AND NOT EXISTS(SELECT 1 FROM segments WHERE logical_id=?)`, rand.Text(), id, id); err != nil {
			return err
		}
		return attach(ctx, tx, id, instance, m, "claimed")
	})
}
