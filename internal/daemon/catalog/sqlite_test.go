package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"time"
)

// A caller may cancel and abandon the result without ever calling Next. The
// pool must recover its sole connection and another Store must be able to write.
func TestMultiBackendCancelledIndexRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	a, b := testStore(t, path), testStore(t, path)
	l := observe(t, a, "test", native("n", "id", "/project"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT logical_id FROM logical_sessions`)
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
