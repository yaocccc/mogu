// Package catalog indexes native references and ownership, never transcripts.
package catalog

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// MOGU. Never upgrade an arbitrary SQLite database found at the index path.
const appID = 0x4d4f4755
const schemaVersion = len(schema) - 1

const oldNativeSessions = `CREATE TABLE native_sessions(native_key TEXT PRIMARY KEY NOT NULL, logical_id TEXT NOT NULL REFERENCES logical_sessions, driver TEXT NOT NULL, namespace TEXT NOT NULL, native_id TEXT NOT NULL, discriminator TEXT NOT NULL, instance TEXT NOT NULL, locator TEXT NOT NULL DEFAULT '', fingerprint TEXT NOT NULL DEFAULT '', confirmed_tail TEXT NOT NULL DEFAULT '', availability TEXT NOT NULL DEFAULT 'available', source TEXT NOT NULL, discovery_batch INTEGER NOT NULL DEFAULT 0, UNIQUE(driver,namespace,native_id,discriminator), UNIQUE(logical_id,native_key))`
const oldDiscoveryState = `CREATE TABLE discovery_state(instance TEXT NOT NULL, namespace TEXT NOT NULL, generation INTEGER NOT NULL, complete INTEGER NOT NULL CHECK(complete IN(0,1)), availability TEXT NOT NULL, incremental_position TEXT NOT NULL DEFAULT '', PRIMARY KEY(instance,namespace))`

// The schema text is part of the format. Validation and migration must agree
// on the exact tables, indexes and triggers introduced by each version.
var schema = [...][]string{
	1: {
		`CREATE TABLE logical_sessions(logical_id TEXT PRIMARY KEY NOT NULL, raw_cwd TEXT NOT NULL, cwd TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', parent_logical_id TEXT REFERENCES logical_sessions, selected_route TEXT NOT NULL DEFAULT '', selected_thinking TEXT NOT NULL DEFAULT '', selection_version INTEGER NOT NULL DEFAULT 0 CHECK(selection_version>=0), last_bound_native TEXT, history_seq INTEGER NOT NULL DEFAULT 0 CHECK(history_seq>=0), state TEXT NOT NULL CHECK(state IN ('creating','visible')), created INTEGER NOT NULL, activity INTEGER NOT NULL, hidden INTEGER NOT NULL DEFAULT 0 CHECK(hidden IN(0,1)))`,
		oldNativeSessions,
		`CREATE TABLE segments(segment_id TEXT PRIMARY KEY NOT NULL, logical_id TEXT NOT NULL, ordinal INTEGER NOT NULL CHECK(ordinal>=0), native_key TEXT NOT NULL, branch TEXT NOT NULL DEFAULT '', after_cursor TEXT NOT NULL DEFAULT '', through_cursor TEXT NOT NULL DEFAULT '', fingerprint TEXT NOT NULL DEFAULT '', seq_start INTEGER NOT NULL DEFAULT 0, seq_end INTEGER NOT NULL DEFAULT 0 CHECK(seq_end>=seq_start), state TEXT NOT NULL CHECK(state IN ('open','sealed')), UNIQUE(logical_id,ordinal), FOREIGN KEY(logical_id,native_key) REFERENCES native_sessions(logical_id,native_key))`,
		`CREATE TABLE member_instances(native_key TEXT NOT NULL REFERENCES native_sessions, instance TEXT NOT NULL, PRIMARY KEY(native_key,instance))`,
		`CREATE UNIQUE INDEX one_open ON segments(logical_id) WHERE state='open'`,
		`CREATE TABLE operations(operation_id TEXT PRIMARY KEY NOT NULL, kind TEXT NOT NULL, logical_id TEXT NOT NULL REFERENCES logical_sessions, request_digest BLOB NOT NULL CHECK(length(request_digest)=32), route TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', expected_version INTEGER NOT NULL DEFAULT 0, source_native TEXT, target_native TEXT, stage TEXT NOT NULL, native_receipt TEXT NOT NULL DEFAULT '', error_category TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL, updated INTEGER NOT NULL, UNIQUE(logical_id,operation_id))`,
		`CREATE TABLE transfers(transfer_id TEXT PRIMARY KEY NOT NULL, logical_id TEXT NOT NULL, operation_id TEXT NOT NULL, target_native TEXT NOT NULL, seq_start INTEGER NOT NULL, seq_end INTEGER NOT NULL CHECK(seq_end>=seq_start), source_version TEXT NOT NULL, included_ranges TEXT NOT NULL, omitted_ranges TEXT NOT NULL, method TEXT NOT NULL, budget INTEGER NOT NULL CHECK(budget>=0), digest BLOB NOT NULL, native_receipt TEXT NOT NULL, dedup_map TEXT NOT NULL, result TEXT NOT NULL, FOREIGN KEY(logical_id,operation_id) REFERENCES operations(logical_id,operation_id), FOREIGN KEY(logical_id,target_native) REFERENCES native_sessions(logical_id,native_key))`,
		oldDiscoveryState,
		`CREATE TABLE create_intents(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, instance TEXT NOT NULL, driver TEXT NOT NULL, namespace TEXT NOT NULL, cwd TEXT NOT NULL, reserved_key TEXT NOT NULL)`,
		`CREATE INDEX pending_namespace ON create_intents(driver,namespace,cwd)`,
		`CREATE TABLE uncertain_candidates(operation_id TEXT NOT NULL REFERENCES create_intents ON DELETE CASCADE, native_key TEXT NOT NULL, PRIMARY KEY(operation_id,native_key))`,
		`CREATE TABLE installation(singleton INTEGER PRIMARY KEY CHECK(singleton=1), digest_key BLOB NOT NULL CHECK(length(digest_key)=32))`,
	},
	2: {
		`CREATE INDEX logical_page ON logical_sessions(hidden,state,activity DESC,logical_id)`,
		`CREATE INDEX cwd_page ON logical_sessions(cwd,hidden,state,activity DESC,logical_id)`,
	},

	3: {
		`CREATE TABLE client_creates(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, client_digest BLOB NOT NULL CHECK(length(client_digest)=32), result TEXT NOT NULL DEFAULT 'pending' CHECK(result IN ('pending','opened','unconfirmed')))`,
		`CREATE TABLE tail_fences(logical_id TEXT NOT NULL, operation_id TEXT NOT NULL, PRIMARY KEY(logical_id,operation_id), FOREIGN KEY(logical_id,operation_id) REFERENCES operations(logical_id,operation_id))`,
	},

	4: {
		`CREATE TABLE pi_applied(logical_id TEXT PRIMARY KEY NOT NULL, native_key TEXT NOT NULL, version INTEGER NOT NULL, route TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', FOREIGN KEY(logical_id,native_key) REFERENCES native_sessions(logical_id,native_key))`,
	},

	5: {
		`CREATE INDEX logical_transfers ON transfers(logical_id,result)`,
	},

	// Track only changes which can change page membership or ordering. Trigger
	// updates are committed (or rolled back) together with the native observation.
	6: {
		`CREATE TABLE list_clock(singleton INTEGER PRIMARY KEY CHECK(singleton=1), generation INTEGER NOT NULL)`,
		`CREATE TRIGGER list_insert AFTER INSERT ON logical_sessions WHEN NEW.state='visible' BEGIN UPDATE list_clock SET generation=generation+1; END`,
		`CREATE TRIGGER list_delete AFTER DELETE ON logical_sessions WHEN OLD.state='visible' BEGIN UPDATE list_clock SET generation=generation+1; END`,
		`CREATE TRIGGER list_move AFTER UPDATE OF state,hidden,cwd,activity ON logical_sessions WHEN (OLD.state='visible' OR NEW.state='visible') AND (OLD.state<>NEW.state OR OLD.hidden<>NEW.hidden OR OLD.cwd<>NEW.cwd OR OLD.activity<>NEW.activity) BEGIN UPDATE list_clock SET generation=generation+1; END`,
	},
	// A later return to the same native key must not consume an old operation.
	7: {`CREATE TABLE turn_targets(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, segment_id TEXT NOT NULL REFERENCES segments, dispatched INTEGER NOT NULL)`},
	// Only receipt metadata. The target need not retain the source session.
	8: {`CREATE TABLE native_dispatch(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, origin_id TEXT NOT NULL DEFAULT '', dispatched INTEGER)`},
	// A scan's progress and membership are ephemeral. Only retain the root pin.
	9: {`CREATE TABLE discovery_roots(instance TEXT NOT NULL, namespace TEXT NOT NULL, root_id TEXT NOT NULL, storage_changed INTEGER NOT NULL CHECK(storage_changed IN(0,1)), PRIMARY KEY(instance,namespace))`},
}

func checkSchema(ctx context.Context, q querier, version int) error {
	expected := make(map[string]bool)
	for _, changes := range schema[1 : version+1] {
		for _, stmt := range changes {
			expected[stmt] = true
		}
	}
	if version >= 9 {
		delete(expected, oldDiscoveryState)
		delete(expected, oldNativeSessions)
		expected[strings.Replace(oldNativeSessions, "discovery_batch INTEGER NOT NULL DEFAULT 0, ", "", 1)] = true
	}
	rows, err := q.QueryContext(ctx, `SELECT sql FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return err
		}
		if !expected[s] {
			return errors.New("unrecognized index schema; preserve and restore the index from backup")
		}
		delete(expected, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return errors.New("incomplete index schema; preserve and restore the index from backup")
	}
	return nil
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// SQLite integrity_check validates existing rows but cannot require these
// singletons. Check the original version before publishing a restore point.
func indexIdentity(ctx context.Context, q reader, version int) ([]byte, error) {
	query := `SELECT digest_key FROM installation
		WHERE singleton=1 AND typeof(digest_key)='blob' AND length(digest_key)=32`
	if version >= 6 {
		query += ` AND EXISTS (SELECT 1 FROM list_clock
			WHERE singleton=1 AND typeof(generation)='integer' AND generation>0)`
	}
	var key []byte
	err := q.QueryRowContext(ctx, query).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("invalid index installation or list generation; restore a backup")
	}
	return key, err
}

func (s *Store) initialize(ctx context.Context, path string, fresh bool) (retErr error) {
	var app, version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if !(fresh && version == 0 && app == 0) && (app != appID || version < 1 || version > schemaVersion) {
		return fmt.Errorf("unrecognized or unsupported index (schema %d); preserve it and restore a compatible backup", version)
	}
	if !fresh {
		if err := checkSchema(ctx, s.db, version); err != nil {
			return err
		}
		var result string
		if err := s.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
			return err
		}
		if result != "ok" {
			return errors.New("damaged index; restore a backup")
		}
		rows, err := s.db.QueryContext(ctx, "PRAGMA foreign_key_check")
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
	}
	if version >= 1 && version < schemaVersion {
		// Keep other SQLite writers out between backup and the schema commit.
		// This Store is not published until Open returns and has one connection.
		if _, err := s.db.ExecContext(ctx, `PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE; COMMIT`); err != nil {
			return err
		}
		defer func() {
			_, e := s.db.ExecContext(context.Background(), `PRAGMA locking_mode=NORMAL; SELECT 1 FROM installation`)
			retErr = errors.Join(retErr, e)
		}()
		var lockedVersion int
		if e := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&lockedVersion); e != nil {
			return e
		}
		if lockedVersion != version {
			return errors.New("index upgraded concurrently; reopen")
		}
		if err := checkSchema(ctx, s.db, version); err != nil {
			return err
		}
		if _, err := indexIdentity(ctx, s.db, version); err != nil {
			return err
		}
		// After a crash the publication pair is verified by immutable
		// readers, which ignore a write-ahead log. Fold the log into the
		// index first; nothing else can write before the schema commit.
		var busy, logged, moved int
		if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logged, &moved); err != nil {
			return err
		}
		if busy != 0 {
			return errors.New("index in use by another program; close it and reopen")
		}
		if err := backup(ctx, s.db, path, version); err != nil {
			return err
		}
	}
	if version != schemaVersion {
		err := s.write(ctx, func(tx *writeTx) error {
			// Another opener may have completed this upgrade while we waited.
			var now int
			if err := tx.raw.QueryRowContext(ctx, "PRAGMA user_version").Scan(&now); err != nil {
				return err
			}
			if now == schemaVersion {
				return checkSchema(ctx, tx.raw, now)
			}
			if now != version {
				return errors.New("index version changed during open")
			}
			if fresh {
				for _, stmt := range schema[1] {
					tx.exec(stmt)
				}
				key := make([]byte, 32)
				if _, err := rand.Read(key); err != nil {
					return err
				}
				tx.exec("INSERT INTO installation VALUES(1,?)", key)
				tx.exec(fmt.Sprintf("PRAGMA application_id=%d", appID))
			}
			for n := max(2, version+1); n <= schemaVersion; n++ {
				for _, stmt := range schema[n] {
					tx.exec(stmt)
				}
				if n == 9 {
					tx.exec(`INSERT INTO discovery_roots SELECT instance,namespace,incremental_position,availability='storage_changed'
						FROM discovery_state WHERE incremental_position<>'' OR availability='storage_changed'`)
					tx.exec(`DROP TABLE discovery_state`)
					tx.exec(`ALTER TABLE native_sessions DROP COLUMN discovery_batch`)
				}
				if n == 6 {
					tx.exec(`INSERT INTO list_clock VALUES(1,1)`)
				}
			}
			// Old acknowledgement ended business waiting, not native uncertainty.
			if version < 3 {
				tx.exec(`INSERT INTO tail_fences SELECT logical_id,operation_id FROM operations WHERE stage='acknowledged'`)
			}
			tx.exec(fmt.Sprintf("PRAGMA user_version=%d", schemaVersion))
			if tx.err != nil {
				return tx.err
			}
			return checkSchema(ctx, tx.raw, schemaVersion)
		})
		if err != nil {
			return err
		}
	}
	s.digestKey, retErr = indexIdentity(ctx, s.db, schemaVersion)
	return retErr
}

// A matching filename is not proof of origin. Both names must also belong
// to the same recognized, pre-upgrade installation. Immutable readers cannot
// create or consume sidecars before prepare finishes its path checks.
func verifyBackupPair(index, backup, version string) error {
	v, err := strconv.Atoi(version)
	if err != nil || v < 1 || v >= schemaVersion {
		return errUnsafe
	}
	var installation []byte
	for _, path := range []string{index, backup} {
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(0)"}
		db := sql.OpenDB(indexConnector(u.String()))
		defer db.Close()
		var app, ver int
		if err = db.QueryRow(`PRAGMA application_id`).Scan(&app); err != nil || app != appID {
			return errUnsafe
		}
		if err = db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != v {
			return errUnsafe
		}
		if err = checkSchema(context.Background(), db, ver); err != nil {
			return err
		}
		key, err := indexIdentity(context.Background(), db, ver)
		if err != nil {
			return errors.Join(errUnsafe, err)
		}
		if installation != nil && !bytes.Equal(installation, key) {
			return errUnsafe
		}
		installation = key
	}
	return nil
}

// VACUUM INTO creates a consistent standalone snapshot including committed
// WAL data. The precreated private temporary file is never a restore source
// until the complete snapshot has been synced and published without replacement.
func backup(ctx context.Context, db *sql.DB, path string, version int) error {
	f, err := os.CreateTemp(filepath.Dir(path), fmt.Sprintf(".backup-v%d-*", version))
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Close(); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return err
	}
	f, err = os.OpenFile(tmp, os.O_RDWR, 0)
	if err != nil {
		return err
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
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
