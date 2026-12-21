// Package catalog indexes native references and ownership, never transcripts.
package catalog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// MOGU. Never rebuild an arbitrary SQLite database found at the index path.
const appID = 0x4d4f4755
const schemaVersion = 10

// The only interpolated format data is one bare, assembly-owned v10
// identifier. Reject anything else before opening or recovering any file.
type indexFormat struct{ driver.IndexFormat }

var tableIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func (f indexFormat) valid() bool { return tableIdentifier.MatchString(f.SettingsTable()) }

// This is the entire format. The stored DDL must match exactly.
func (f indexFormat) schema() []string {
	return []string{
		`CREATE TABLE logical_sessions(logical_id TEXT PRIMARY KEY NOT NULL, raw_cwd TEXT NOT NULL, cwd TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', parent_logical_id TEXT REFERENCES logical_sessions, selected_route TEXT NOT NULL DEFAULT '', selected_thinking TEXT NOT NULL DEFAULT '', selection_version INTEGER NOT NULL DEFAULT 0 CHECK(selection_version>=0), state TEXT NOT NULL CHECK(state IN ('creating','visible')), created INTEGER NOT NULL, activity INTEGER NOT NULL, hidden INTEGER NOT NULL DEFAULT 0 CHECK(hidden IN(0,1)))`,
		`CREATE TABLE native_sessions(native_key TEXT PRIMARY KEY NOT NULL, logical_id TEXT NOT NULL REFERENCES logical_sessions, driver TEXT NOT NULL, namespace TEXT NOT NULL, native_id TEXT NOT NULL, discriminator TEXT NOT NULL, instance TEXT NOT NULL, availability TEXT NOT NULL DEFAULT 'available', UNIQUE(logical_id), UNIQUE(driver,namespace,native_id,discriminator), UNIQUE(logical_id,native_key))`,
		`CREATE TABLE member_instances(native_key TEXT NOT NULL REFERENCES native_sessions, instance TEXT NOT NULL, PRIMARY KEY(native_key,instance))`,
		`CREATE TABLE operations(operation_id TEXT PRIMARY KEY NOT NULL, kind TEXT NOT NULL, logical_id TEXT NOT NULL REFERENCES logical_sessions, request_digest BLOB NOT NULL CHECK(length(request_digest)=32), route TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', expected_version INTEGER NOT NULL DEFAULT 0, target_native TEXT, stage TEXT NOT NULL, native_receipt TEXT NOT NULL DEFAULT '', error_category TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL, updated INTEGER NOT NULL, UNIQUE(logical_id,operation_id))`,
		`CREATE TABLE create_intents(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, instance TEXT NOT NULL, driver TEXT NOT NULL, namespace TEXT NOT NULL, cwd TEXT NOT NULL, reserved_key TEXT NOT NULL)`,
		`CREATE INDEX pending_namespace ON create_intents(driver,namespace,cwd)`,
		`CREATE TABLE uncertain_candidates(operation_id TEXT NOT NULL REFERENCES create_intents ON DELETE CASCADE, native_key TEXT NOT NULL, PRIMARY KEY(operation_id,native_key))`,
		`CREATE TABLE installation(singleton INTEGER PRIMARY KEY CHECK(singleton=1), digest_key BLOB NOT NULL CHECK(length(digest_key)=32))`,
		`CREATE INDEX logical_page ON logical_sessions(hidden,state,activity DESC,logical_id)`,
		`CREATE INDEX cwd_page ON logical_sessions(cwd,hidden,state,activity DESC,logical_id)`,
		`CREATE TABLE client_creates(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, client_digest BLOB NOT NULL CHECK(length(client_digest)=32), result TEXT NOT NULL DEFAULT 'pending' CHECK(result IN ('pending','opened','unconfirmed')))`,
		`CREATE TABLE tail_fences(logical_id TEXT NOT NULL, operation_id TEXT NOT NULL, PRIMARY KEY(logical_id,operation_id), FOREIGN KEY(logical_id,operation_id) REFERENCES operations(logical_id,operation_id))`,
		`CREATE TABLE ` + f.SettingsTable() + `(logical_id TEXT PRIMARY KEY NOT NULL, native_key TEXT NOT NULL, version INTEGER NOT NULL, route TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', FOREIGN KEY(logical_id,native_key) REFERENCES native_sessions(logical_id,native_key))`,
		`CREATE TABLE list_clock(singleton INTEGER PRIMARY KEY CHECK(singleton=1), generation INTEGER NOT NULL)`,
		`CREATE TRIGGER list_insert AFTER INSERT ON logical_sessions WHEN NEW.state='visible' BEGIN UPDATE list_clock SET generation=generation+1; END`,
		`CREATE TRIGGER list_delete AFTER DELETE ON logical_sessions WHEN OLD.state='visible' BEGIN UPDATE list_clock SET generation=generation+1; END`,
		`CREATE TRIGGER list_move AFTER UPDATE OF state,hidden,cwd,activity ON logical_sessions WHEN (OLD.state='visible' OR NEW.state='visible') AND (OLD.state<>NEW.state OR OLD.hidden<>NEW.hidden OR OLD.cwd<>NEW.cwd OR OLD.activity<>NEW.activity) BEGIN UPDATE list_clock SET generation=generation+1; END`,
		`CREATE TABLE native_dispatch(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, origin_id TEXT NOT NULL DEFAULT '', dispatched INTEGER)`,
		`CREATE TABLE discovery_roots(instance TEXT NOT NULL, namespace TEXT NOT NULL, root_id TEXT NOT NULL, storage_changed INTEGER NOT NULL CHECK(storage_changed IN(0,1)), PRIMARY KEY(instance,namespace))`,
	}
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// The v9 schema fingerprint allows proving an empty index
// safe to discard without carrying its DDL or running an upgrade. No data
// from an incompatible index is imported into the new one.
const schemaV9Fingerprint = "uSAfEVi+FN2k7zLj7LGWYVVwQQOZS5aR4Vl3ScHN3aA="

var errIndexSchema = errors.New("unrecognized or incomplete index schema; preserve and restore the index from backup")

func (f indexFormat) checkSchema(ctx context.Context, q querier, version int) error {
	schema := f.schema()
	expected := make(map[string]bool, len(schema))
	for _, stmt := range schema {
		expected[stmt] = true
	}
	rows, err := q.QueryContext(ctx, `SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema ORDER BY name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	matches := true
	h := sha256.New()
	for rows.Next() {
		var typ, name, table, stmt string
		if err := rows.Scan(&typ, &name, &table, &stmt); err != nil {
			return err
		}
		if version == 9 {
			fmt.Fprintf(h, "%q %q %q %q\n", typ, name, table, stmt)
		}
		if stmt == "" && typ == "index" && strings.HasPrefix(name, "sqlite_autoindex_") {
			continue
		}
		if !expected[stmt] || typ == "table" && !strings.HasPrefix(stmt, "CREATE TABLE "+name+"(") {
			matches = false
		}
		delete(expected, stmt)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if matches && len(expected) == 0 || version == 9 && base64.StdEncoding.EncodeToString(h.Sum(nil)) == schemaV9Fingerprint {
		return nil
	}
	return errIndexSchema
}

// SQLite integrity_check cannot require these two singleton rows.
func indexIdentity(ctx context.Context, q reader) ([]byte, error) {
	key, err := scalar[[]byte](q.QueryRowContext(ctx, `SELECT digest_key FROM main.installation
		WHERE singleton=1 AND typeof(digest_key)='blob' AND length(digest_key)=32
		AND EXISTS (SELECT 1 FROM main.list_clock WHERE singleton=1 AND typeof(generation)='integer' AND generation>0)`))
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

func (s *Store) initialize(ctx context.Context, path string, fresh bool) (retErr error) {
	var app, version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch {
	case fresh && app == 0 && version == 0:
		if err := s.createSchema(ctx, path, version); err != nil {
			return err
		}
	case app != appID:
		return fmt.Errorf("unrecognized index (schema %d); preserve it and restore a compatible backup", version)
	case version == schemaVersion:
		if err := s.format.checkSchema(ctx, s.db, version); err != nil {
			return err
		}
		if err := checkIntegrity(ctx, s.db); err != nil {
			return err
		}
	default:
		if err := s.replaceEmpty(ctx, path, version); err != nil {
			return fmt.Errorf("incompatible index schema %d (expected %d): %w", version, schemaVersion, err)
		}
	}
	s.digestKey, retErr = indexIdentity(ctx, s.db)
	return retErr
}

// Keep the exclusive lock through the durable backup, validation and schema
// commit. The store is not yet published and has a single connection.
func (s *Store) replaceEmpty(ctx context.Context, path string, version int) (retErr error) {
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
	var app, now int
	if err := s.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&now); err != nil {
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
	const invalid = "backup saved for preservation only; cannot safely rebuild: %w"
	if err := s.format.checkSchema(ctx, s.db, version); err != nil {
		return fmt.Errorf(invalid, err)
	}
	if err := checkIntegrity(ctx, s.db); err != nil {
		return fmt.Errorf(invalid, err)
	}
	if _, err := indexIdentity(ctx, s.db); err != nil {
		return fmt.Errorf(invalid, err)
	}
	if version < 1 || version >= schemaVersion {
		return errors.New("backup saved; unknown format, cannot safely rebuild from native history")
	}
	return s.createSchema(ctx, path, version)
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

func (s *Store) createSchema(ctx context.Context, path string, version int) error {
	return s.write(ctx, func(tx *writeTx) error {
		if readOne(tx, scalar[int], `PRAGMA user_version`) != version {
			return errors.New("index changed during open")
		}
		if version != 0 {
			if err := tx.dropEmptyIndex(path, version); err != nil {
				return err
			}
		}
		for _, stmt := range s.format.schema() {
			tx.exec(stmt)
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		tx.exec("INSERT INTO installation VALUES(1,?)", key)
		tx.exec("INSERT INTO list_clock VALUES(1,1)")
		tx.exec(fmt.Sprintf("PRAGMA application_id=%d", appID))
		tx.exec(fmt.Sprintf("PRAGMA user_version=%d", schemaVersion))
		if tx.err != nil {
			return tx.err
		}
		return s.format.checkSchema(ctx, tx.raw, schemaVersion)
	})
}

// Even a discovered session has a random logical ID. Native history cannot
// recover that ID, aliases, root pins or receipts. Require every data table
// to be empty; don't try to enumerate the kinds of irreplaceable rows.
func (tx *writeTx) dropEmptyIndex(path string, version int) error {
	tables, empty, err := tx.format.indexTables(tx.ctx, tx.raw, version)
	if err != nil {
		return err
	}
	if !empty {
		stateDir := filepath.Dir(filepath.Dir(path))
		return fmt.Errorf("backup saved; index has data not recoverable from native history; refusing to rebuild; run mogud --reset-index --state-dir '%s' to discard it", strings.ReplaceAll(stateDir, "'", `'\''`))
	}
	for _, name := range tables {
		tx.exec(`DROP TABLE "` + name + `"`)
	}
	return tx.err
}

func (f indexFormat) indexTables(ctx context.Context, db interface {
	querier
	reader
}, version int) ([]string, bool, error) {
	if err := f.checkSchema(ctx, db, version); err != nil {
		return nil, false, err
	}
	// Only use names from the verified schema, in reverse creation order for FKs.
	tables, err := collect(ctx, db, nil, scalar[string], `SELECT name FROM sqlite_schema WHERE type='table' ORDER BY rowid DESC`)
	if err != nil {
		return nil, false, err
	}
	for _, name := range tables {
		if strings.ContainsRune(name, '"') {
			return nil, false, errIndexSchema
		}
		if name != "installation" && name != "list_clock" {
			found, err := scalar[bool](db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM main."`+name+`")`))
			if err != nil || found {
				return nil, false, err
			}
		}
	}
	return tables, true, nil
}

// A publication interrupted between link and unlink must be an exact copy
// of the checkpointed index, not merely a matching name or installation key.
func (f indexFormat) verifyBackupPair(index, backup, version string) error {
	v, err := strconv.Atoi(version)
	if err != nil || v == schemaVersion || strconv.Itoa(v) != version {
		return errUnsafe
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(index), RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(0)"}
	db := sql.OpenDB(indexConnector(u.String()))
	defer db.Close()
	var app, ver int
	if err = db.QueryRow("PRAGMA application_id").Scan(&app); err != nil || app != appID {
		return errUnsafe
	}
	if err = db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != v {
		return errUnsafe
	}
	ctx := context.Background()
	if err := f.checkSchema(ctx, db, ver); err != nil {
		if !errors.Is(err, errIndexSchema) {
			return errUnsafe
		}
	} else {
		if _, err := indexIdentity(ctx, db); err != nil {
			return errUnsafe
		}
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
