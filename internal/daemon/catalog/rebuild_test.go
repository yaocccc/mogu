package catalog

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestIndexVersionMismatch(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"empty", "v10", "v11", "v13", "future", "unversioned", "older_layout", "settled", "unsettled", "create", "alias_hidden", "root_pin"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			state := filepath.Join(t.TempDir(), "state")
			s := testStore(t, state)
			version := 9
			switch name {
			case "v10":
				version = 10
				observe(t, s, "one", native("n", "previous", "/project"))
			case "v11":
				version = 11
				seedRealV11(t, s.db)
			case "v13":
				version = 13
				observe(t, s, "one", native("n", "previous", "/project"))
			case "unversioned":
				version = 0
			case "future":
				version = 1234
			case "older_layout":
				version = 3
				_, err := s.db.Exec(`DROP TRIGGER list_insert; DROP TRIGGER list_move; DROP TABLE meta;
					CREATE TABLE "other""table"(x INTEGER PRIMARY KEY AUTOINCREMENT); INSERT INTO "other""table" VALUES(42);
					CREATE VIEW old_names AS SELECT x FROM "other""table"`)
				require.NoError(t, err)
			case "root_pin":
				_, err := s.db.Exec(`INSERT INTO meta VALUES('["root","one","n"]','original'),('["root_changed","one","n"]',1)`)
				require.NoError(t, err)
			case "settled", "unsettled":
				op := submitted(t, s, "send")
				_, fresh, err := s.RegisterOperation(ctx, op, []byte("canonical"))
				require.That(t, fresh && err == nil, err)
				advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
				advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "receipt")
				if name == "settled" {
					advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
				}
			case "create":
				// The old schema may have created a parent after its children.
				var ddl string
				require.NoError(t, s.db.QueryRow(`SELECT sql FROM sqlite_schema WHERE name='sessions'`).Scan(&ddl))
				_, err := s.db.Exec(`PRAGMA foreign_keys=OFF; DROP TABLE sessions; ` + ddl + `; PRAGMA foreign_keys=ON`)
				require.NoError(t, err)
				_, err = s.BeginCreate(ctx, Intent{OperationID: "create", Instance: "one", Kind: "pi", Namespace: "n", CWD: "/project"})
				require.NoError(t, err)
			case "alias_hidden":
				m := native("n", "a", "/project")
				row := observe(t, s, "one", m)
				observe(t, s, "alias", m)
				require.NoError(t, s.Rename(ctx, row.ID, "edited"))
				require.NoError(t, s.Hide(ctx, row.ID, true))
			}
			_, err := s.db.Exec(fmt.Sprintf("PRAGMA user_version=%d", version))
			require.NoError(t, err)
			require.NoError(t, s.Close())
			path := filepath.Join(state, "sessions", "index.sqlite")
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			opened, err := Open(state, testFormat.IndexFormat)
			if opened != nil {
				defer opened.Close()
			}
			if version > 0 && version < schemaVersion {
				require.NoError(t, err)
				var v int
				require.NoError(t, opened.db.QueryRow("PRAGMA user_version").Scan(&v))
				require.That(t, v == schemaVersion && v > version, v)
				var count int
				require.NoError(t, opened.db.QueryRow(`SELECT (SELECT count(*) FROM sessions) +
					(SELECT count(*) FROM operations) + (SELECT count(*) FROM meta WHERE key NOT IN ('digest_key','list_generation'))`).Scan(&count))
				require.That(t, count == 0 && !bytes.Equal(s.digestKey, opened.digestKey), "imported old index state")
				row := observe(t, opened, "one", native("n", "a", "/project"))
				require.NoError(t, opened.Close())
				reopened := testStore(t, state)
				got, err := reopened.Get(ctx, row.ID)
				require.That(t, err == nil && got == row && bytes.Equal(opened.digestKey, reopened.digestKey), got, err)
			} else {
				require.That(t, err != nil && strings.Contains(err.Error(), "backup") && strings.Contains(err.Error(), fmt.Sprint(version)), err)
				after, err := os.ReadFile(path)
				require.That(t, err == nil && bytes.Equal(before, after), "source overwritten", err)
			}
			backups, err := filepath.Glob(filepath.Join(filepath.Dir(path), fmt.Sprintf("backup-v%d-*.sqlite", version)))
			require.That(t, err == nil && len(backups) == 1, backups, err)
			require.NoError(t, privateFile(backups[0]))
			snapshot, err := os.ReadFile(backups[0])
			require.That(t, err == nil && bytes.Equal(snapshot, before), "backup differs from source", err)
			b, err := sql.Open("sqlite", "file:"+backups[0]+"?mode=ro&immutable=1")
			require.NoError(t, err)
			defer b.Close()
			var v int
			require.NoError(t, b.QueryRow(`PRAGMA user_version`).Scan(&v))
			require.That(t, v == version, v)
			var ok string
			require.NoError(t, b.QueryRow(`PRAGMA integrity_check`).Scan(&ok))
			require.That(t, ok == "ok", ok)
			if name == "settled" || name == "unsettled" || name == "v11" {
				var receipt, state string
				require.NoError(t, b.QueryRow(`SELECT native_receipt,stage FROM operations WHERE operation_id='send'`).Scan(&receipt, &state))
				require.That(t, receipt == "receipt" && state == map[string]string{"settled": "completed", "unsettled": "accepted", "v11": "acknowledged"}[name], receipt, state)
			}
			if name == "v11" {
				var tables int
				require.NoError(t, b.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT GLOB 'sqlite_*'`).Scan(&tables))
				require.That(t, tables == 13, tables)
			}
		})
	}
}

// seedRealV11 replaces a test store's schema with the exact 13-table v11 DDL
// and linked rows across every table, composite foreign key and trigger.
func seedRealV11(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`
		DROP TRIGGER list_insert;
		DROP TRIGGER list_move;
		DROP TABLE operations;
		DROP TABLE sessions;
		DROP TABLE meta;
		CREATE TABLE logical_sessions(logical_id TEXT PRIMARY KEY NOT NULL, raw_cwd TEXT NOT NULL, cwd TEXT NOT NULL, project_cwd TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', parent_logical_id TEXT REFERENCES logical_sessions, selected_route TEXT NOT NULL DEFAULT '', selected_thinking TEXT NOT NULL DEFAULT '', selection_version INTEGER NOT NULL DEFAULT 0 CHECK(selection_version>=0), state TEXT NOT NULL CHECK(state IN ('creating','visible')), created INTEGER NOT NULL, activity INTEGER NOT NULL, hidden INTEGER NOT NULL DEFAULT 0 CHECK(hidden IN(0,1)));
		CREATE TABLE native_sessions(native_key TEXT PRIMARY KEY NOT NULL, logical_id TEXT NOT NULL REFERENCES logical_sessions, driver TEXT NOT NULL, namespace TEXT NOT NULL, native_id TEXT NOT NULL, discriminator TEXT NOT NULL, instance TEXT NOT NULL, availability TEXT NOT NULL DEFAULT 'available', UNIQUE(logical_id), UNIQUE(driver,namespace,native_id,discriminator), UNIQUE(logical_id,native_key));
		CREATE TABLE member_instances(native_key TEXT NOT NULL REFERENCES native_sessions, instance TEXT NOT NULL, PRIMARY KEY(native_key,instance));
		CREATE TABLE operations(operation_id TEXT PRIMARY KEY NOT NULL, kind TEXT NOT NULL, logical_id TEXT NOT NULL REFERENCES logical_sessions, request_digest BLOB NOT NULL CHECK(length(request_digest)=32), route TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', expected_version INTEGER NOT NULL DEFAULT 0, target_native TEXT, stage TEXT NOT NULL, native_receipt TEXT NOT NULL DEFAULT '', error_category TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL, updated INTEGER NOT NULL, UNIQUE(logical_id,operation_id));
		CREATE TABLE create_intents(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, instance TEXT NOT NULL, driver TEXT NOT NULL, namespace TEXT NOT NULL, cwd TEXT NOT NULL, reserved_key TEXT NOT NULL);
		CREATE INDEX pending_namespace ON create_intents(driver,namespace,cwd);
		CREATE TABLE uncertain_candidates(operation_id TEXT NOT NULL REFERENCES create_intents ON DELETE CASCADE, native_key TEXT NOT NULL, PRIMARY KEY(operation_id,native_key));
		CREATE TABLE installation(singleton INTEGER PRIMARY KEY CHECK(singleton=1), digest_key BLOB NOT NULL CHECK(length(digest_key)=32));
		CREATE INDEX logical_page ON logical_sessions(hidden,state,activity DESC,logical_id);
		CREATE INDEX cwd_page ON logical_sessions(cwd,hidden,state,activity DESC,logical_id);
		CREATE INDEX project_page ON logical_sessions(project_cwd,hidden,state,activity DESC,logical_id);
		CREATE TABLE client_creates(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, client_digest BLOB NOT NULL CHECK(length(client_digest)=32), result TEXT NOT NULL DEFAULT 'pending' CHECK(result IN ('pending','opened','unconfirmed')));
		CREATE TABLE tail_fences(logical_id TEXT NOT NULL, operation_id TEXT NOT NULL, PRIMARY KEY(logical_id,operation_id), FOREIGN KEY(logical_id,operation_id) REFERENCES operations(logical_id,operation_id));
		CREATE TABLE pi_applied(logical_id TEXT PRIMARY KEY NOT NULL, native_key TEXT NOT NULL, version INTEGER NOT NULL, route TEXT NOT NULL DEFAULT '', thinking TEXT NOT NULL DEFAULT '', FOREIGN KEY(logical_id,native_key) REFERENCES native_sessions(logical_id,native_key));
		CREATE TABLE list_clock(singleton INTEGER PRIMARY KEY CHECK(singleton=1), generation INTEGER NOT NULL);
		CREATE TRIGGER list_insert AFTER INSERT ON logical_sessions WHEN NEW.state='visible' BEGIN UPDATE list_clock SET generation=generation+1; END;
		CREATE TRIGGER list_delete AFTER DELETE ON logical_sessions WHEN OLD.state='visible' BEGIN UPDATE list_clock SET generation=generation+1; END;
		CREATE TRIGGER list_move AFTER UPDATE OF state,hidden,cwd,project_cwd,activity ON logical_sessions WHEN (OLD.state='visible' OR NEW.state='visible') AND (OLD.state<>NEW.state OR OLD.hidden<>NEW.hidden OR OLD.cwd<>NEW.cwd OR OLD.project_cwd<>NEW.project_cwd OR OLD.activity<>NEW.activity) BEGIN UPDATE list_clock SET generation=generation+1; END;
		CREATE TABLE native_dispatch(operation_id TEXT PRIMARY KEY NOT NULL REFERENCES operations, origin_id TEXT NOT NULL DEFAULT '', dispatched INTEGER);
		CREATE TABLE discovery_roots(instance TEXT NOT NULL, namespace TEXT NOT NULL, root_id TEXT NOT NULL, storage_changed INTEGER NOT NULL CHECK(storage_changed IN(0,1)), PRIMARY KEY(instance,namespace));
		INSERT INTO installation VALUES(1, zeroblob(32));
		INSERT INTO list_clock VALUES(1, 1);
		INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,name,state,created,activity) VALUES('l1','/project','/project','kept in backup','visible',1,1),('l2','/project','/project','','creating',1,1);
		INSERT INTO native_sessions(native_key,logical_id,driver,namespace,native_id,discriminator,instance) VALUES('k1','l1','pi','/store','n1','d1','one');
		INSERT INTO member_instances VALUES('k1','one'),('k1','alias');
		INSERT INTO pi_applied VALUES('l1','k1',0,'route','high');
		INSERT INTO operations(operation_id,kind,logical_id,request_digest,stage,native_receipt,created,updated) VALUES('send','submit:followUp','l1',zeroblob(32),'acknowledged','receipt',1,1),('op2','create','l2',zeroblob(32),'creating','',1,1);
		INSERT INTO tail_fences VALUES('l1','send');
		INSERT INTO native_dispatch VALUES('send','elsewhere',100);
		INSERT INTO create_intents VALUES('op2','one','pi','/store','/project','pi-path:a.jsonl');
		INSERT INTO uncertain_candidates VALUES('op2','k9');
		INSERT INTO client_creates VALUES('op2',zeroblob(32),'pending');
		INSERT INTO discovery_roots VALUES('one','/store','root1',1);
	`)
	require.NoError(t, err)
}
