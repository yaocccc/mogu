package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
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
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cancel()
	deadline, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	if _, err := a.Get(deadline, l.ID); err != nil {
		t.Fatalf("cancelled read kept pooled connection: %v", err)
	}
	if err := rows.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read reported %v", err)
	}
	if err := b.Hide(deadline, l.ID, true); err != nil {
		t.Fatalf("cancelled read kept SQLite file lock: %v", err)
	}
}
