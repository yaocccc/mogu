package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

// The index has one writer. While its write waits, here for another
// connection's exclusive transaction and in production also for fsync, a read
// must neither queue behind it nor wait for the lock.
func TestReadsDoNotWaitForTheWriter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	s := testStore(t, state)
	row := observe(t, s, "a", native("n", "id", "/cwd"))
	// This must not have been bought with durability: every commit is synced.
	var sync int
	require.NoError(t, s.db.QueryRow(`PRAGMA synchronous`).Scan(&sync))
	require.That(t, sync == 2, "index commits are no longer fully synchronous", sync)

	other, err := sql.Open("sqlite", filepath.Join(state, "sessions", "index.sqlite"))
	require.NoError(t, err)
	defer other.Close()
	held, err := other.Conn(ctx)
	require.NoError(t, err)
	defer held.Close()
	_, err = held.ExecContext(ctx, `BEGIN EXCLUSIVE; UPDATE sessions SET name='committed later'`)
	require.NoError(t, err)

	wrote := make(chan error, 1)
	go func() { wrote <- s.Hide(ctx, row.ID, true) }()
	for deadline := time.Now().Add(5 * time.Second); s.db.Stats().InUse == 0; time.Sleep(time.Millisecond) {
		require.That(t, time.Now().Before(deadline), "the write never started")
	}
	got, err := s.Get(ctx, row.ID)
	require.That(t, err == nil && got.Name == "" && !got.Hidden, "read did not return the last commit", got, err)
	select {
	case err = <-wrote:
		t.Fatal("the read waited until the write ended", err)
	default:
	}

	_, err = held.ExecContext(ctx, `COMMIT`)
	require.NoError(t, err)
	require.NoError(t, <-wrote)
	got, err = s.Get(ctx, row.ID)
	require.That(t, err == nil && got.Name == "committed later" && got.Hidden, "read after the commits missed them", got, err)
}

// A query in flight is not interrupted (see indexConn). A caller's deadline,
// such as a plugin snapshot's budget on the session actor, must still end
// the wait for a connection.
func TestReadDeadlineEndsWaitForConnection(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	row := observe(t, s, "a", native("n", "id", "/cwd"))
	for range readers {
		c, err := s.rd.Conn(ctx)
		require.NoError(t, err)
		defer c.Close()
	}
	brief, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.NativeRef(brief, row.ID)
		done <- err
	}()
	select {
	case err := <-done:
		require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	case <-time.After(5 * time.Second):
		t.Fatal("read outlived its deadline")
	}
}

// A rebuild publishes its backup before the schema commit. A daemon that
// crashes in between verifies that pair with readers that ignore a
// write-ahead log, so the index file alone must then hold what was backed up.
func TestBackupOfIndexBehindItsLog(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dirs := func(name string) (state, sessions string) {
		state = filepath.Join(t.TempDir(), name)
		sessions = filepath.Join(state, "sessions")
		require.NoError(t, os.MkdirAll(sessions, 0700))
		return
	}
	clone := func(from, to string) {
		t.Helper()
		data, err := os.ReadFile(from)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(to, data, 0600))
	}

	// An old index whose latest commits a crash left in the log only.
	_, live := dirs("live")
	s := testStore(t, filepath.Dir(live))
	require.NoError(t, s.checkpoint(ctx))
	op := submitted(t, s, "send")
	_, _, err := s.RegisterOperation(ctx, op, []byte("canonical"))
	require.NoError(t, err)
	advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
	advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "unsettled")
	row, err := s.Get(ctx, op.LogicalID)
	require.NoError(t, err)
	_, err = s.db.Exec(`PRAGMA user_version=5`)
	require.NoError(t, err)
	crash := func(name string) (string, string) {
		t.Helper()
		state, sessions := dirs(name)
		for _, file := range []string{"index.sqlite", "index.sqlite-wal"} {
			clone(filepath.Join(live, file), filepath.Join(sessions, file))
		}
		return state, sessions
	}
	crashed, sessions := crash("crashed")
	file, err := sql.Open("sqlite", "file:"+filepath.Join(sessions, "index.sqlite")+"?mode=ro&immutable=1")
	require.NoError(t, err)
	var version, known int
	require.NoError(t, file.QueryRow("PRAGMA user_version").Scan(&version))
	require.NoError(t, file.QueryRow(`SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM operations)`).Scan(&known))
	require.That(t, version == schemaVersion && known == 0, "fixture: WAL commits already checkpointed", version, known)
	require.NoError(t, file.Close())

	checkFresh := func(state string) {
		t.Helper()
		fresh := testStore(t, state)
		var count int
		require.NoError(t, fresh.db.QueryRow("SELECT count(*) FROM operations").Scan(&count))
		require.That(t, count == 0 && len(listing(t, fresh, "", false)) == 0 && !bytes.Equal(fresh.digestKey, s.digestKey), "imported old index state")
	}
	checkFresh(crashed)
	backups, err := filepath.Glob(filepath.Join(sessions, "backup-v5-*.sqlite"))
	require.That(t, err == nil && len(backups) == 1, backups, err)

	checkEvidence := func(path string) {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&immutable=1")
		require.NoError(t, err)
		defer db.Close()
		kept, err := get(ctx, db, row.ID)
		require.That(t, err == nil && kept == row, "lost WAL commit", kept, err)
		var receipt string
		require.NoError(t, db.QueryRow("PRAGMA user_version").Scan(&version))
		require.NoError(t, db.QueryRow("SELECT native_receipt FROM operations WHERE operation_id='send'").Scan(&receipt))
		require.That(t, version == 5 && receipt == "unsettled", version, receipt)
	}
	require.NoError(t, privateFile(backups[0]))
	checkEvidence(backups[0])

	// Validation can checkpoint the WAL, but must leave the old evidence intact.
	_, err = s.db.Exec("PRAGMA ignore_check_constraints=ON; UPDATE operations SET tail_fenced=2")
	require.NoError(t, err)
	bad, invalid := crash("invalid")
	if opened, err := Open(bad, testFormat.IndexFormat); err == nil {
		opened.Close()
		t.Fatal("accepted damaged index")
	} else if !strings.Contains(err.Error(), "damaged index") {
		t.Fatal(err)
	}
	checkEvidence(filepath.Join(invalid, "index.sqlite"))

	// Crash after linking the backup, before unlinking its temporary name.
	interrupted, sessions := dirs("interrupted")
	clone(backups[0], filepath.Join(sessions, "index.sqlite"))
	published := filepath.Join(sessions, filepath.Base(backups[0]))
	clone(backups[0], published)
	unpublished := filepath.Join(sessions, "."+filepath.Base(backups[0][:len(backups[0])-len(".sqlite")]))
	require.NoError(t, os.Link(published, unpublished))

	checkFresh(interrupted)
	checkEvidence(published)
	_, err = os.Lstat(unpublished)
	require.That(t, os.IsNotExist(err), "publication not completed", err)
}
