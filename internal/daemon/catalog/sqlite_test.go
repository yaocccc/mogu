package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestCancelledWriteReleasesConnectionBeforeReturn(t *testing.T) {
	t.Parallel()
	s := testStore(t, filepath.Join(t.TempDir(), "state"))
	for range 32 {
		ctx, cancel := context.WithCancel(t.Context())
		err := s.write(ctx, func(tx *writeTx) error {
			tx.exec(`UPDATE meta SET value=value+1 WHERE key='list_generation'`)
			cancel()
			runtime.Gosched() // Let database/sql race the deferred rollback.
			return ctx.Err()
		})
		inUse := s.db.Stats().InUse
		cancel()
		require.Thatf(t, errors.Is(err, context.Canceled), "cancelled write reported %v", err)
		require.Thatf(t, inUse == 0, "writer pool InUse after cancelled write = %d, want 0", inUse)
	}
}

// A caller may cancel and abandon the result without ever calling Next. The
// pool must recover its sole connection and another Store must be able to write.
func TestMultiBackendCancelledIndexRead(t *testing.T) {
	t.Parallel()
	t.Run("default", func(t *testing.T) { testCancelledIndexRead(t, false) })
	t.Run("single connection", func(t *testing.T) { testCancelledIndexRead(t, true) })
}

func testCancelledIndexRead(t *testing.T, fallback bool) {
	path := filepath.Join(t.TempDir(), "state")
	a, b := testStore(t, path), testStore(t, path)
	if fallback {
		// Unlike WAL, a rollback journal makes an abandoned read block b's commit.
		if a.rd != a.db {
			require.NoError(t, a.rd.Close())
			a.rd = a.db
		}
		b.db.SetMaxIdleConns(0)
		var mode string
		require.NoError(t, a.db.QueryRow("PRAGMA journal_mode=DELETE").Scan(&mode))
		require.That(t, mode == "delete", mode)
	}
	// Get must wait for database/sql to process cancellation and return this
	// very connection, even when reads use a separate pool.
	a.rd.SetMaxOpenConns(1)
	l := observe(t, a, "test", native("n", "id", "/project"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rows, err := a.rd.QueryContext(ctx, `SELECT logical_id FROM sessions`)
	require.NoError(t, err)
	defer rows.Close()
	cancel()
	deadline, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	_, err = a.Get(deadline, l.ID)
	require.Thatf(t, err == nil, "cancelled read kept pooled connection: %v", err)
	err = rows.Err()
	require.Thatf(t, errors.Is(err, context.Canceled), "cancelled read reported %v", err)
	err = b.Hide(deadline, l.ID, true)
	require.Thatf(t, err == nil, "cancelled read kept SQLite file lock: %v", err)
}
