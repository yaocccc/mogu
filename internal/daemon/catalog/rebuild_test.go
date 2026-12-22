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
	for _, name := range []string{"empty", "v10", "future", "unversioned", "older_layout", "settled", "unsettled", "create", "alias_hidden", "root_pin"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			state := filepath.Join(t.TempDir(), "state")
			s := testStore(t, state)
			version := 9
			switch name {
			case "v10":
				version = 10
				observe(t, s, "one", native("n", "previous", "/project"))
			case "unversioned":
				version = 0
			case "future":
				version = 1234
			case "older_layout":
				version = 3
				_, err := s.db.Exec(`DROP TABLE installation; DROP TABLE list_clock;
					CREATE TABLE "other""table"(x INTEGER PRIMARY KEY AUTOINCREMENT); INSERT INTO "other""table" VALUES(42);
					CREATE VIEW old_names AS SELECT x FROM "other""table"`)
				require.NoError(t, err)
			case "root_pin":
				_, err := s.db.Exec(`INSERT INTO discovery_roots VALUES('one','n','original',1)`)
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
				require.NoError(t, s.db.QueryRow(`SELECT sql FROM sqlite_schema WHERE name='operations'`).Scan(&ddl))
				_, err := s.db.Exec(`DROP TABLE operations; ` + ddl)
				require.NoError(t, err)
				_, err = s.BeginClientCreate(ctx, Intent{OperationID: "create", Instance: "one", Kind: "pi", Namespace: "n", CWD: "/project"}, []byte("request"))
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
				require.NoError(t, opened.db.QueryRow(`SELECT (SELECT count(*) FROM logical_sessions) +
					(SELECT count(*) FROM operations) + (SELECT count(*) FROM discovery_roots)`).Scan(&count))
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
			if name == "settled" || name == "unsettled" {
				var receipt, state string
				require.NoError(t, b.QueryRow(`SELECT native_receipt,stage FROM operations WHERE operation_id='send'`).Scan(&receipt, &state))
				require.That(t, receipt == "receipt" && state == map[string]string{"settled": "completed", "unsettled": "accepted"}[name], receipt, state)
			}
		})
	}
}
