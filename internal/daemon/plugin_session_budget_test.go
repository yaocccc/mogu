package daemon

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginSessionTotalBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := pluginContextFixture(t)
		for p := range h.subs {
			// Consume a second before the first capture, then withhold the
			// verification job. It must not receive a fresh 1.5 s budget.
			go func() {
				time.Sleep(time.Second)
				(<-h.jobs)()
			}()
			start := time.Now()
			raw, code := h.pluginSession(t.Context(), p, 0, plugin.SnapshotContext)
			require.That(t, raw == nil && code == "unavailable" && time.Since(start) == 1500*time.Millisecond)
		}
	})
}

func TestPluginSessionCatalogBudget(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	h, sub := pluginControllerFixture(t, root)
	index := h.s.index
	read := h.s.pluginReader(sub, proto.PluginRunParams{Session: h.id, BindingEpoch: new(h.routes.epoch)})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case job := <-h.jobs:
				job()
			}
		}
	}()
	raw, code := read(t.Context(), "demo", plugin.SnapshotContext)
	require.That(t, raw != nil && code == "", code)

	// Hold the catalog's only connection in a conflicting write. No test
	// access to the store's private connection pool is needed.
	db, err := sql.Open("sqlite", filepath.Join(root, "sessions", "index.sqlite")+"?_txlock=immediate")
	require.NoError(t, err)
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	written := make(chan error, 1)
	go func() { written <- index.Rename(t.Context(), h.logicalID, "test") }()
	for {
		probe, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		_, err := index.Members(probe, h.logicalID)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			break
		}
		require.NoError(t, err)
		select {
		case err := <-written:
			t.Fatalf("expected a blocked catalog write, got %v", err)
		default:
		}
	}
	for _, source := range []plugin.SnapshotSource{plugin.SnapshotContext, plugin.SnapshotSession, plugin.SnapshotExtension} {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		raw, code := read(ctx, "demo", source)
		require.That(t, raw == nil && code == "unavailable" && ctx.Err() == context.DeadlineExceeded, source, code)
		cancel()
		select {
		case h.jobs <- func() {}:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("source %v still occupied the actor after its deadline", source)
		}
	}
	require.NoError(t, tx.Rollback())
	require.NoError(t, <-written)
}
