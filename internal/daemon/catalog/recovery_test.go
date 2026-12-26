package catalog

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendStoreUnsafePaths(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"state_link", "ancestor_link", "sessions_link", "index_link", "journal_link", "wal_link", "shm_link", "backup_link", "hardlink", "state_public", "dir_public", "db_public", "sidecar_without_db"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			state := filepath.Join(root, "state")
			sessions := filepath.Join(state, "sessions")
			target := filepath.Join(root, "untouched")
			data := []byte("outside catalog")
			require.NoError(t, os.WriteFile(target, data, 0600))
			must := func(e error) {
				require.NoError(t, e)
			}
			switch name {
			case "state_link":
				must(os.Symlink(root, state))
			case "ancestor_link":
				link := filepath.Join(root, "link")
				must(os.Symlink(root, link))
				state = filepath.Join(link, "state")
			case "sessions_link":
				must(os.Mkdir(state, 0700))
				must(os.Symlink(root, sessions))
			default:
				must(os.MkdirAll(sessions, 0700))
				switch name {
				case "state_public":
					must(os.Chmod(state, 0775))
				case "dir_public":
					must(os.Chmod(sessions, 0755))
				case "db_public":
					d := filepath.Join(sessions, "index.sqlite")
					must(os.WriteFile(d, []byte("bad perms"), 0600))
					must(os.Chmod(d, 0644))
				case "hardlink":
					must(os.Link(target, filepath.Join(sessions, "index.sqlite")))
				case "sidecar_without_db":
					must(os.WriteFile(filepath.Join(sessions, "index.sqlite-wal"), nil, 0600))
				default:
					n := map[string]string{"index_link": "index.sqlite", "journal_link": "index.sqlite-journal", "wal_link": "index.sqlite-wal", "shm_link": "index.sqlite-shm", "backup_link": "backup-v1-test.sqlite"}[name]
					must(os.Symlink(target, filepath.Join(sessions, n)))
				}
			}
			if s, e := Open(state, testFormat.IndexFormat); e == nil {
				_ = s.Close()
				t.Fatal("unsafe path accepted")
			}
			out, e := os.ReadFile(target)
			require.That(t, e == nil && bytes.Equal(out, data), "external file changed", e)
		})
	}
}
func TestMultiBackendStoreRefusesUnknownIndex(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"future", "other_app", "missing_constraint", "corrupt", "empty", "foreign_key"} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "state")
			s := testStore(t, p)
			idx := filepath.Join(p, "sessions", "index.sqlite")
			sqlText := map[string]string{"future": "PRAGMA user_version=1234", "other_app": "PRAGMA application_id=16", "missing_constraint": "DROP INDEX logical_page", "foreign_key": `PRAGMA foreign_keys=OFF;INSERT INTO operations(operation_id,logical_id,kind,stage,request_digest,created,updated) VALUES('wrong','missing','submit:next','registered',zeroblob(32),0,0)`}[name]
			if sqlText != "" {
				if _, e := s.db.Exec(sqlText); e != nil {
					t.Fatal(e)
				}
			}
			require.NoError(t, s.Close())
			if name == "empty" || name == "corrupt" {
				var data []byte
				if name == "corrupt" {
					data = []byte("damaged metadata")
				}
				require.NoError(t, os.WriteFile(idx, data, 0600))
			}
			before, e := os.ReadFile(idx)
			require.NoError(t, e)
			if opened, e := Open(p, testFormat.IndexFormat); e == nil {
				opened.Close()
				t.Fatal("invalid database accepted")
			}
			after, e := os.ReadFile(idx)
			require.That(t, e == nil && bytes.Equal(before, after), "database was rebuilt/modified", e)
		})
	}
}
func TestInvalidStateRefusedWithBackupOnVersionMismatch(t *testing.T) {
	t.Parallel()
	const mismatch = `PRAGMA user_version=9;`
	for name, sqlText := range map[string]string{
		"missingDigestKey": `DELETE FROM meta WHERE key='digest_key'`,
		"textKey":          `UPDATE meta SET value=printf('%032d',1) WHERE key='digest_key'`,
		"missingClock":     `DELETE FROM meta WHERE key='list_generation'`,
		"zeroClock":        `UPDATE meta SET value=0 WHERE key='list_generation'`,
		"fractionalClock":  `UPDATE meta SET value=1.5 WHERE key='list_generation'`,
		"checkViolation":   mismatch + `PRAGMA ignore_check_constraints=ON; UPDATE sessions SET hidden=2`,
		"foreignKey":       mismatch + `PRAGMA foreign_keys=OFF;INSERT INTO operations(operation_id,logical_id,kind,stage,request_digest,created,updated) VALUES('wrong','missing','submit:next','registered',zeroblob(32),0,0)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			state := filepath.Join(t.TempDir(), "state")
			s := testStore(t, state)
			observe(t, s, "a", native("n", "keep", "/project"))
			_, err := s.db.Exec(sqlText)
			require.NoError(t, err)
			require.NoError(t, s.Close())
			path := filepath.Join(state, "sessions", "index.sqlite")
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			opened, openErr := Open(state, testFormat.IndexFormat)
			if openErr == nil {
				opened.Close()
				t.Fatal("accepted invalid index")
			}
			reason := "invalid index installation or list generation"
			switch name {
			case "checkViolation":
				reason = "damaged index"
			case "foreignKey":
				reason = "inconsistent index ownership"
			}
			require.That(t, strings.Contains(openErr.Error(), reason), openErr)
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			if !bytes.Equal(before, after) {
				t.Error("invalid index changed before rejection")
			}
			backups, err := filepath.Glob(filepath.Join(filepath.Dir(path), "backup-v*.sqlite"))
			require.NoError(t, err)
			if !strings.HasPrefix(sqlText, mismatch) {
				require.That(t, len(backups) == 0, "unexpected backup of current version", backups)
				return
			}
			require.That(t, len(backups) == 1 && strings.HasPrefix(filepath.Base(backups[0]), "backup-v9-"), "missing incompatible index snapshot", backups)
			require.NoError(t, privateFile(backups[0]))
			snapshot, err := os.ReadFile(backups[0])
			require.That(t, err == nil && bytes.Equal(snapshot, before), "snapshot differs from invalid source", err)
			require.That(t, strings.Contains(openErr.Error(), "backup saved for preservation only"), openErr)
		})
	}
}

func TestMultiBackendStoreBackupAndRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := filepath.Join(t.TempDir(), "state")
	s := testStore(t, p)
	idx := filepath.Join(p, "sessions", "index.sqlite")
	_, err := s.db.Exec(`INSERT INTO meta VALUES('["root","one","n"]','original'); PRAGMA user_version=9`)
	require.NoError(t, err)
	// A backup failure must prevent the rebuild.
	err = s.initialize(ctx, filepath.Dir(idx), false) // a directory cannot supply a snapshot
	require.That(t, err != nil && strings.Contains(err.Error(), "backup failed"), err)
	var v int
	require.NoError(t, s.db.QueryRow("PRAGMA user_version").Scan(&v))
	require.That(t, v == 9, v)

	// Force failure after some DDL has run. A temporary view shadows the
	// table only on this writer; DROP TABLE must fail and roll everything back.
	_, err = s.db.Exec(`CREATE TEMP VIEW meta AS SELECT 'k' AS key,1 AS value`)
	require.NoError(t, err)
	err = s.initialize(ctx, idx, false)
	require.That(t, err != nil && strings.Contains(err.Error(), "view"), err)
	require.NoError(t, s.Close())
	db, err := sql.Open("sqlite", idx)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow("PRAGMA user_version").Scan(&v))
	require.That(t, v == 9, v)
	require.NoError(t, checkSchema(ctx, db))
	var pin string
	require.NoError(t, db.QueryRow(`SELECT value FROM meta WHERE key='["root","one","n"]'`).Scan(&pin))
	require.That(t, pin == "original", "lost data on failed rebuild", pin)
	require.NoError(t, db.Close())
	s = testStore(t, p)
	require.NoError(t, s.Close())
	backups, err := filepath.Glob(filepath.Join(p, "sessions", "backup-v9-*.sqlite"))
	require.That(t, err == nil && len(backups) == 2, backups, err)
	for _, f := range backups {
		require.NoError(t, privateFile(f))
		b, err := sql.Open("sqlite", "file:"+f+"?mode=ro&immutable=1")
		require.NoError(t, err)
		require.NoError(t, b.QueryRow("PRAGMA user_version").Scan(&v))
		require.That(t, v == 9, v)
		require.NoError(t, checkSchema(ctx, b))
		require.NoError(t, b.Close())
	}
}

func TestMultiBackendStorePermissions(t *testing.T) {
	t.Parallel()
	s := testStore(t, "")
	for _, p := range []string{s.temp, filepath.Join(s.temp, "sessions")} {
		st, e := os.Stat(p)
		require.That(t, e == nil && st.Mode().Perm() == 0700, p, e)
	}
	require.NoError(t, privateFile(filepath.Join(s.temp, "sessions", "index.sqlite")))
	tx, e := s.db.Begin()
	require.NoError(t, e)
	defer tx.Rollback()
	if _, e = tx.Exec(`INSERT INTO sessions(logical_id,raw_cwd,cwd,state,created,activity) VALUES('temp','','','creating',0,0)`); e != nil {
		t.Fatal(e)
	}
	// The next start refuses an index whose sidecars are not private.
	for _, sidecar := range []string{"-wal", "-shm"} {
		if e = privateFile(filepath.Join(s.temp, "sessions", "index.sqlite"+sidecar)); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Get(t.Context(), "temp"); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
}
