package catalog

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultiBackendStoreUnsafePaths(t *testing.T) {
	for _, name := range []string{"state_link", "ancestor_link", "sessions_link", "index_link", "journal_link", "wal_link", "shm_link", "backup_link", "hardlink", "state_public", "dir_public", "db_public", "sidecar_without_db"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			state := filepath.Join(root, "state")
			sessions := filepath.Join(state, "sessions")
			target := filepath.Join(root, "untouched")
			data := []byte("outside catalog")
			if e := os.WriteFile(target, data, 0600); e != nil {
				t.Fatal(e)
			}
			must := func(e error) {
				if e != nil {
					t.Fatal(e)
				}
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
			if s, e := Open(state); e == nil {
				_ = s.Close()
				t.Fatal("unsafe path accepted")
			}
			out, e := os.ReadFile(target)
			if e != nil || !bytes.Equal(out, data) {
				t.Fatal("external file changed", e)
			}
		})
	}
}
func TestMultiBackendStoreRefusesUnknownIndex(t *testing.T) {
	for _, name := range []string{"future", "other_app", "missing_constraint", "corrupt", "empty", "foreign_key"} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "state")
			s := testStore(t, p)
			idx := filepath.Join(p, "sessions", "index.sqlite")
			sqlText := map[string]string{"future": "PRAGMA user_version=1234", "other_app": "PRAGMA application_id=16", "missing_constraint": "DROP INDEX one_open", "foreign_key": `PRAGMA foreign_keys=OFF;INSERT INTO segments(segment_id,logical_id,ordinal,native_key,state) VALUES('bad','wrong',0,'none','open')`}[name]
			if sqlText != "" {
				if _, e := s.db.Exec(sqlText); e != nil {
					t.Fatal(e)
				}
			}
			if e := s.Close(); e != nil {
				t.Fatal(e)
			}
			if name == "empty" || name == "corrupt" {
				var data []byte
				if name == "corrupt" {
					data = []byte("damaged metadata")
				}
				if e := os.WriteFile(idx, data, 0600); e != nil {
					t.Fatal(e)
				}
			}
			before, e := os.ReadFile(idx)
			if e != nil {
				t.Fatal(e)
			}
			if opened, e := Open(p); e == nil {
				opened.Close()
				t.Fatal("invalid database accepted")
			}
			after, e := os.ReadFile(idx)
			if e != nil || !bytes.Equal(before, after) {
				t.Fatal("database was rebuilt/modified", e)
			}
		})
	}
}
func TestMultiBackendStoreBackupAndRollback(t *testing.T) {
	ctx := t.Context()
	p := filepath.Join(t.TempDir(), "state")
	s := testStore(t, p)
	l := observe(t, s, "a", native("n", "keep", "/cwd"))
	if _, e := s.db.Exec(dropListClock + `DROP INDEX logical_transfers;DROP TABLE pi_applied;DROP TABLE tail_fences;DROP TABLE client_creates;DROP INDEX cwd_page;DROP INDEX logical_page;PRAGMA user_version=1`); e != nil {
		t.Fatal(e)
	}
	// Cap this connection at one additional page. The first new index fits,
	// the second hits SQLITE_FULL. Both DDL statements must roll back.
	if _, e := s.db.Exec(`VACUUM`); e != nil {
		t.Fatal(e)
	}
	var pages int
	if e := s.db.QueryRow(`PRAGMA page_count`).Scan(&pages); e != nil {
		t.Fatal(e)
	}
	if _, e := s.db.Exec(fmt.Sprintf(`PRAGMA max_page_count=%d`, pages+1)); e != nil {
		t.Fatal(e)
	}
	if e := s.initialize(ctx, filepath.Join(p, "sessions", "index.sqlite"), false); e == nil || !strings.Contains(e.Error(), "full") {
		t.Fatalf("expected SQLITE_FULL during upgrade: %v", e)
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	db, e := sql.Open("sqlite", filepath.Join(p, "sessions", "index.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	var v, n int
	if e = db.QueryRow("PRAGMA user_version").Scan(&v); e != nil || v != 1 {
		t.Fatal(v, e)
	}
	if e = db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='logical_page'`).Scan(&n); e != nil || n != 0 {
		t.Fatal("partial migration", n, e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	s = testStore(t, p)
	found, e := s.Get(ctx, l.ID)
	if e != nil || found.ID != l.ID {
		t.Fatal(found, e)
	}
	backups, e := filepath.Glob(filepath.Join(p, "sessions", "backup-v1-*.sqlite"))
	if e != nil || len(backups) != 2 {
		t.Fatal(backups, e)
	}
	for _, f := range backups {
		if e := privateFile(f); e != nil {
			t.Fatal(e)
		}
		b, e := sql.Open("sqlite", "file:"+f+"?mode=ro")
		if e != nil {
			t.Fatal(e)
		}
		if e = b.QueryRow(`PRAGMA user_version`).Scan(&v); e != nil || v != 1 {
			t.Fatal(v, e)
		}
		var id string
		if e = b.QueryRow(`SELECT logical_id FROM logical_sessions`).Scan(&id); e != nil || id != l.ID {
			t.Fatal(id, e)
		}
		if e = b.Close(); e != nil {
			t.Fatal(e)
		}
	}
}
func TestMultiBackendStorePermissions(t *testing.T) {
	s := testStore(t, "")
	for _, p := range []string{s.temp, filepath.Join(s.temp, "sessions")} {
		st, e := os.Stat(p)
		if e != nil || st.Mode().Perm() != 0700 {
			t.Fatal(p, e)
		}
	}
	if e := privateFile(filepath.Join(s.temp, "sessions", "index.sqlite")); e != nil {
		t.Fatal(e)
	}
	tx, e := s.db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,state,created,activity) VALUES('temp','','','visible',0,0)`); e != nil {
		t.Fatal(e)
	}
	if e = privateFile(filepath.Join(s.temp, "sessions", "index.sqlite-journal")); e != nil {
		t.Fatal(e)
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Get(t.Context(), "temp"); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
}
