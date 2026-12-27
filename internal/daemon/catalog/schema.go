// Package catalog indexes native references and ownership, never transcripts.
package catalog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// MOGU. Never rebuild an arbitrary SQLite database found at the index path.
const appID = 0x4d4f4755
const schemaVersion = 14

// indexFormat carries the linked identity policies. It never contributes SQL.
type indexFormat struct{ driver.IndexFormat }

// Fixed meta keys. Discovery root keys are JSON arrays (see rootKeys) and
// therefore never collide with these bare names.
const (
	metaDigestKey  = "digest_key"
	metaGeneration = "list_generation"
)

// A creation intent exists exactly while its operation is in one of these
// stages. Queries must repeat this predicate verbatim so SQLite can use the
// pending_creates partial index.
const pendingCreate = `kind='create' AND stage IN ('creating','create_unknown')`

// The stored application DDL must match exactly, excluding SQLite's own objects.
//
// sessions: one logical session and, once visible, its sole native binding
// and settings certificate. A draft (state='creating') has no native columns.
// operations: the delivery and creation ledger, including dispatch time,
// the tail fence and the active creation intent.
// meta: the digest key, the list generation and discovery root pins.
func schema() []string {
	return []string{
		`CREATE TABLE sessions(logical_id TEXT PRIMARY KEY NOT NULL, raw_cwd TEXT NOT NULL, cwd TEXT NOT NULL, project_cwd TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', parent_logical_id TEXT REFERENCES sessions, delegated_by TEXT REFERENCES sessions CHECK(delegated_by<>logical_id), state TEXT NOT NULL CHECK(state IN ('creating','visible')), hidden INTEGER NOT NULL DEFAULT 0 CHECK(hidden IN(0,1)), created INTEGER NOT NULL, activity INTEGER NOT NULL, native_key TEXT UNIQUE, driver TEXT, namespace TEXT, native_id TEXT, discriminator TEXT, instance TEXT, availability TEXT CHECK(availability IN ('available','cwd_changed','missing','storage_changed','deleted')), settings_state TEXT CHECK(settings_state IN ('fenced','confirmed')), settings_route TEXT NOT NULL DEFAULT '', settings_thinking TEXT NOT NULL DEFAULT '', CHECK((state='visible')=(native_key IS NOT NULL)), CHECK((native_key IS NULL)=(driver IS NULL) AND (native_key IS NULL)=(namespace IS NULL) AND (native_key IS NULL)=(native_id IS NULL) AND (native_key IS NULL)=(discriminator IS NULL) AND (native_key IS NULL)=(instance IS NULL) AND (native_key IS NULL)=(availability IS NULL)), CHECK(settings_state IS NULL OR native_key IS NOT NULL), UNIQUE(driver,namespace,native_id,discriminator))`,
		`CREATE INDEX subagents ON sessions(delegated_by) WHERE delegated_by IS NOT NULL`,
		`CREATE INDEX logical_page ON sessions(hidden,state,activity DESC,logical_id)`,
		`CREATE INDEX cwd_page ON sessions(cwd,hidden,state,activity DESC,logical_id)`,
		`CREATE INDEX project_page ON sessions(project_cwd,hidden,state,activity DESC,logical_id)`,
		`CREATE TABLE operations(operation_id TEXT PRIMARY KEY NOT NULL, logical_id TEXT NOT NULL REFERENCES sessions, kind TEXT NOT NULL CHECK(kind IN ('create','submit:next','submit:steer')), stage TEXT NOT NULL, request_digest BLOB NOT NULL CHECK(length(request_digest)=32), delegated INTEGER NOT NULL DEFAULT 0 CHECK(delegated=0 OR (delegated=1 AND kind<>'create')), result_digest BLOB CHECK(result_digest IS NULL OR (delegated=1 AND length(result_digest)=32)), route TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', native_receipt TEXT NOT NULL DEFAULT '', error_category TEXT NOT NULL DEFAULT '', target_native TEXT, dispatched_at INTEGER, tail_fenced INTEGER NOT NULL DEFAULT 0 CHECK(tail_fenced IN(0,1)), intent_instance TEXT, intent_driver TEXT, intent_namespace TEXT, intent_cwd TEXT, reserved_key TEXT, uncertain_keys TEXT, created INTEGER NOT NULL, updated INTEGER NOT NULL, CHECK((kind='create')=(intent_driver IS NOT NULL) AND (intent_driver IS NULL)=(intent_instance IS NULL) AND (intent_driver IS NULL)=(intent_namespace IS NULL) AND (intent_driver IS NULL)=(intent_cwd IS NULL) AND (intent_driver IS NULL)=(reserved_key IS NULL)), CHECK(kind='create' OR target_native IS NULL), CHECK(uncertain_keys IS NULL OR (` + pendingCreate + `)))`,
		`CREATE INDEX delegations ON operations(logical_id) WHERE delegated=1`,
		`CREATE INDEX operations_session ON operations(logical_id,stage)`,
		`CREATE INDEX pending_creates ON operations(intent_driver,intent_namespace,intent_cwd) WHERE ` + pendingCreate,
		`CREATE TABLE meta(key TEXT PRIMARY KEY NOT NULL, value BLOB NOT NULL)`,
		`CREATE TRIGGER list_insert AFTER INSERT ON sessions WHEN NEW.state='visible' BEGIN UPDATE meta SET value=value+1 WHERE key='` + metaGeneration + `'; END`,
		`CREATE TRIGGER list_move AFTER UPDATE OF state,hidden,cwd,project_cwd,activity,availability ON sessions WHEN (OLD.state='visible' OR NEW.state='visible') AND (OLD.state<>NEW.state OR OLD.hidden<>NEW.hidden OR OLD.cwd<>NEW.cwd OR OLD.project_cwd<>NEW.project_cwd OR OLD.activity<>NEW.activity OR (OLD.availability IS 'deleted')<>(NEW.availability IS 'deleted')) BEGIN UPDATE meta SET value=value+1 WHERE key='` + metaGeneration + `'; END`,
	}
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

var errIndexSchema = errors.New("unrecognized or incomplete index schema; preserve and restore the index from backup")

func checkSchema(ctx context.Context, q querier) error {
	ddl := schema()
	expected := make(map[string]bool, len(ddl))
	for _, stmt := range ddl {
		expected[stmt] = true
	}
	rows, err := q.QueryContext(ctx, `SELECT type,name,sql FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var typ, name, stmt string
		if err := rows.Scan(&typ, &name, &stmt); err != nil {
			return err
		}
		if !expected[stmt] || typ == "table" && !strings.HasPrefix(stmt, "CREATE TABLE "+name+"(") {
			return errIndexSchema
		}
		delete(expected, stmt)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return errIndexSchema
	}
	return nil
}

// SQLite integrity_check cannot require these two meta rows.
func indexIdentity(ctx context.Context, q reader) ([]byte, error) {
	key, err := scalar[[]byte](q.QueryRowContext(ctx, `SELECT value FROM main.meta
		WHERE key=? AND typeof(value)='blob' AND length(value)=32
		AND EXISTS (SELECT 1 FROM main.meta WHERE key=? AND typeof(value)='integer' AND value>0)`, metaDigestKey, metaGeneration))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("invalid index installation or list generation; restore a backup")
	}
	return key, err
}

func checkIntegrity(ctx context.Context, db *sql.DB) error {
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("damaged index; restore a backup")
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	bad := rows.Next()
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	if bad {
		return errors.New("inconsistent index ownership; restore a backup")
	}
	return nil
}

func readIndexHeader(ctx context.Context, q reader) (app, version int, err error) {
	if err = q.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return 0, 0, err
	}
	err = q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	return app, version, err
}

func (s *Store) initialize(ctx context.Context, path string, fresh bool) (retErr error) {
	app, version, err := readIndexHeader(ctx, s.db)
	if err != nil {
		return err
	}
	switch {
	case fresh && app == 0 && version == 0:
		if err := s.createSchema(ctx, version); err != nil {
			return err
		}
	case app != appID:
		return fmt.Errorf("unrecognized index (schema %d); preserve it and restore a compatible backup", version)
	case version == schemaVersion:
		if err := checkSchema(ctx, s.db); err != nil {
			return err
		}
		if err := checkIntegrity(ctx, s.db); err != nil {
			return err
		}
	default:
		if err := s.rebuild(ctx, path, version); err != nil {
			return fmt.Errorf("incompatible index schema %d (expected %d): %w", version, schemaVersion, err)
		}
	}
	s.digestKey, retErr = indexIdentity(ctx, s.db)
	return retErr
}

// Keep the exclusive lock through the durable backup, validation and schema
// commit. The store is not yet published and has a single connection.
func (s *Store) rebuild(ctx context.Context, path string, version int) (retErr error) {
	// Keep this descriptor open until after releasing SQLite's locks: closing
	// another descriptor for the same inode can release POSIX process locks.
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := s.db.ExecContext(ctx, `PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE; COMMIT`); err != nil {
		return err
	}
	defer func() {
		_, e := s.db.ExecContext(context.Background(), `PRAGMA locking_mode=NORMAL; SELECT 1 FROM sqlite_schema`)
		retErr = errors.Join(retErr, e)
	}()
	app, now, err := readIndexHeader(ctx, s.db)
	if err != nil {
		return err
	}
	if app != appID || now != version {
		return errors.New("index changed concurrently; reopen")
	}

	// Preserve the checkpointed bytes before interpreting any rows. Even a
	// damaged index may contain unique data. Never run unknown schema SQL
	// (including via VACUUM INTO) to make this snapshot.
	if err := s.checkpoint(ctx); err != nil {
		return err
	}
	if err := backup(src, path, version); err != nil {
		return fmt.Errorf("backup failed; index not rebuilt: %w", err)
	}
	if version < 1 || version >= schemaVersion {
		return errors.New("backup saved; not an older index")
	}
	if err := checkIntegrity(ctx, s.db); err != nil {
		return fmt.Errorf("backup saved for preservation only; cannot safely rebuild: %w", err)
	}
	return s.createSchema(ctx, version)
}

func (s *Store) checkpoint(ctx context.Context) error {
	var busy, logged, moved int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logged, &moved); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("index in use by another program; close it and reopen")
	}
	return nil
}

func (s *Store) createSchema(ctx context.Context, version int) error {
	return s.write(ctx, func(tx *writeTx) error {
		if readOne(tx, scalar[int], `PRAGMA user_version`) != version {
			return errors.New("index changed during open")
		}
		if version != 0 {
			if err := tx.dropSchema(); err != nil {
				return err
			}
		}
		for _, stmt := range schema() {
			tx.exec(stmt)
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		tx.exec("INSERT INTO meta VALUES(?,?)", metaDigestKey, key)
		tx.exec("INSERT INTO meta VALUES(?,1)", metaGeneration)
		tx.exec(fmt.Sprintf("PRAGMA application_id=%d", appID))
		tx.exec(fmt.Sprintf("PRAGMA user_version=%d", schemaVersion))
		if tx.err != nil {
			return tx.err
		}
		return checkSchema(ctx, tx.raw)
	})
}

func (tx *writeTx) dropSchema() error {
	// DROP TABLE deletes rows; defer foreign keys until all old tables are gone.
	tx.exec(`PRAGMA defer_foreign_keys=ON`)
	drops, err := collect(tx.ctx, tx.raw, nil, scalar[string], `
		SELECT printf('DROP %s "%w"', type, name) FROM sqlite_schema
		WHERE type IN ('view','table') AND name NOT GLOB 'sqlite_*' ORDER BY rowid DESC`)
	if err != nil {
		return err
	}
	for _, stmt := range drops {
		tx.exec(stmt)
	}
	return tx.err
}

// A publication interrupted between link and unlink must be an exact copy
// of the checkpointed index, not merely a matching name or installation key.
func verifyBackupPair(index, backup, version string) error {
	v, err := strconv.Atoi(version)
	if err != nil || v == schemaVersion || strconv.Itoa(v) != version {
		return errUnsafe
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(index), RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(0)"}
	db := sql.OpenDB(indexConnector(u.String()))
	defer db.Close()
	if app, ver, err := readIndexHeader(context.Background(), db); err != nil || app != appID || ver != v {
		return errUnsafe
	}
	var expected [sha256.Size]byte
	for _, path := range []string{index, backup} {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		sum := [sha256.Size]byte(h.Sum(nil))
		if path == backup && sum != expected {
			return errUnsafe
		}
		expected = sum
	}
	return nil
}

// Publish the checkpointed database only after syncing the private snapshot.
func backup(src *os.File, path string, version int) error {
	st, err := src.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return errUnsafe
	}
	f, err := os.CreateTemp(filepath.Dir(path), fmt.Sprintf(".backup-v%d-*", version))
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = io.CopyN(f, src, st.Size()); err != nil {
		return errors.Join(err, f.Close())
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	name := strings.TrimPrefix(filepath.Base(tmp), ".") + ".sqlite"
	// Do not overwrite an older backup on a (rare) suffix collision.
	if err = os.Link(tmp, filepath.Join(filepath.Dir(path), name)); err != nil {
		return err
	}
	if err = os.Remove(tmp); err != nil {
		return err
	}
	return syncPath(filepath.Dir(path))
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
