package catalog

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestResetIndexCrashWAL(t *testing.T) {
	// Simulate a crash with both the old version and receipt only in the WAL.
	root := t.TempDir()
	live := filepath.Join(root, "live")
	s := testStore(t, live)
	_, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	require.NoError(t, err)
	op := submitted(t, s, "send")
	_, _, err = s.RegisterOperation(t.Context(), op, []byte("canonical"))
	require.NoError(t, err)
	advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
	advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "unsettled")
	_, err = s.db.Exec("PRAGMA user_version=9")
	require.NoError(t, err)
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return data
	}
	clone := func(name string) string {
		t.Helper()
		state := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Join(state, "sessions"), 0700))
		for _, file := range []string{"index.sqlite", "index.sqlite-wal"} {
			data := read(filepath.Join(live, "sessions", file))
			require.NoError(t, os.WriteFile(filepath.Join(state, "sessions", file), data, 0600))
		}
		return state
	}
	state := clone("valid")
	_, err = s.db.Exec("DELETE FROM installation")
	require.NoError(t, err)
	bad := clone("invalid")
	path := filepath.Join(bad, "sessions", "index.sqlite")
	before, log := read(path), read(path+"-wal")
	_, err = ResetIndex(bad, testFormat.IndexFormat)
	require.That(t, err != nil && bytes.Equal(before, read(path)) && bytes.Equal(log, read(path+"-wal")), "changed invalid source", err)

	saved, err := ResetIndex(state, testFormat.IndexFormat)
	require.NoError(t, err)
	require.NoError(t, privateFile(saved))
	db, err := sql.Open("sqlite", "file:"+saved+"?mode=ro&immutable=1")
	require.NoError(t, err)
	defer db.Close()
	var receipt string
	require.NoError(t, db.QueryRow("SELECT native_receipt FROM operations WHERE operation_id='send'").Scan(&receipt))
	require.That(t, receipt == "unsettled", receipt)
	fresh := testStore(t, state)
	var count int
	require.NoError(t, fresh.db.QueryRow("SELECT count(*) FROM operations").Scan(&count))
	require.That(t, count == 0 && !bytes.Equal(fresh.digestKey, s.digestKey), "old installation or operation imported")
}
