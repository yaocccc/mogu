//go:build linux

package main

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/require"
)

func TestResetIndex(t *testing.T) {
	state := filepath.Join(t.TempDir(), "custom state")
	index, err := catalog.Open(state, backend.IndexFormat())
	require.NoError(t, err)
	require.NoError(t, index.Close())
	path := filepath.Join(state, "sessions", "index.sqlite")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,name,state,created,activity)
		VALUES('old','','','index only','visible',1,1); PRAGMA user_version=9`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	read := func(file string) []byte {
		t.Helper()
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		return data
	}
	before := read(path)
	backups := func() []string {
		t.Helper()
		files, err := filepath.Glob(filepath.Join(filepath.Dir(path), "backup-v9-*.sqlite"))
		require.NoError(t, err)
		return files
	}
	// Stop as soon as the daemon reaches its serving loop.
	ctx, stop := context.WithCancel(t.Context())
	stop()
	start := func() error {
		return run(ctx, []string{"--state-dir", state, "--listen", "127.0.0.1:0", "--auto-backends=false", "--no-plan-usage"}, io.Discard, io.Discard)
	}
	err = start()
	require.That(t, err != nil && strings.Contains(err.Error(), "mogud --reset-index --state-dir '"+state+"'"), err)
	require.That(t, len(backups()) == 1, backups())
	first := backups()[0]
	reset := func(input string) (string, error) {
		t.Helper()
		r, w, err := os.Pipe()
		require.NoError(t, err)
		defer r.Close()
		_, err = io.WriteString(w, input)
		require.NoError(t, err)
		require.NoError(t, w.Close())
		stdin := os.Stdin
		os.Stdin = r
		defer func() { os.Stdin = stdin }()
		var out bytes.Buffer
		err = run(t.Context(), []string{"--reset-index", "--state-dir", state}, &out, &out)
		return out.String(), err
	}
	for _, input := range []string{"", "yes\n"} {
		out, err := reset(input)
		require.That(t, err != nil && bytes.Equal(before, read(path)) && len(backups()) == 1, out, err)
		for _, loss := range []string{state, "logical session IDs", "index-only names", "archive status", "model and thinking level", "parent-child relationships", "unsettled receipts"} {
			require.That(t, strings.Contains(out, loss), loss, out)
		}
	}
	out, err := reset("RESET\n")
	require.That(t, err == nil && len(backups()) == 2, out, err)
	require.That(t, bytes.Equal(before, read(first)), "overwrote first backup")
	for _, file := range backups() {
		require.That(t, bytes.Equal(before, read(file)), "backup differs", file)
	}
	// Inspect without Open: startup must not have to create or repair the index.
	db, err = sql.Open("sqlite", "file:"+path+"?mode=ro&immutable=1")
	require.NoError(t, err)
	var count, version int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM logical_sessions").Scan(&count))
	require.NoError(t, db.QueryRow("PRAGMA user_version").Scan(&version))
	require.NoError(t, db.Close())
	require.That(t, count == 0 && version > 9, count, version)
	require.NoError(t, start())
	_, err = reset("RESET\n")
	require.That(t, err != nil && len(backups()) == 2, "accepted current index", err)

	// Taking the lock writes a PID. A linked lock must not truncate a backup
	// before the catalog gets a chance to reject the unsafe file.
	lock := filepath.Join(state, "daemon.lock")
	require.NoError(t, os.Remove(lock))
	require.NoError(t, os.Link(first, lock))
	_, err = reset("RESET\n")
	require.That(t, err != nil && bytes.Equal(before, read(first)), "lock damaged backup", err)
}
