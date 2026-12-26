//go:build unix

package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func confirmClean(remove func() error) error { return remove() }

func TestAgyDeletionPhysicalSelection(t *testing.T) {
	for _, name := range []string{"replacement", "truncation", "unselected", "growth", "missing"} {
		t.Run(name, func(t *testing.T) {
			d, k, home := deletionFixture(t)
			sc := d.store.Scope()
			path := sc.ConversationPath(k.ID)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			if name == "truncation" {
				require.NoError(t, os.Truncate(path, int64(len(data)+4096)))
			}
			selected := d.DeletionSelection(k)
			require.That(t, selected != nil, "selection failed")
			switch name {
			case "replacement":
				require.NoError(t, os.Rename(path, filepath.Join(home, "old")))
				require.NoError(t, os.WriteFile(path, data, 0600))
			case "truncation":
				require.NoError(t, os.Truncate(path, int64(len(data))))
			case "unselected":
				selected = nil
			case "growth":
				deletionSQL(t, path, "CREATE TABLE extra (id INTEGER)")
			case "missing":
				require.NoError(t, os.Rename(path, filepath.Join(home, "away")))
				deletionSQL(t, sc.SummariesPath(), "DELETE FROM conversation_summaries WHERE conversation_id=?", k.ID)
			}
			err = d.WithSelectedDeletion(t.Context(), k, "/tmp/work", driver.DeleteOrConfirmMissing, selected, confirmClean)
			if name == "growth" || name == "missing" {
				require.NoError(t, err)
			} else {
				require.That(t, errors.Is(err, store.ErrOwnership), name, err)
			}
			if name != "growth" {
				_, err := os.Stat(filepath.Join(home, "calls"))
				require.That(t, os.IsNotExist(err), "unexpected preview or clean", err)
			}
		})
	}
}

func TestAgyDeletionRetryPreview(t *testing.T) {
	for _, name := range []string{"retry", "replace"} {
		t.Run(name, func(t *testing.T) {
			d, k, home := deletionFixture(t)
			err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, func(func() error) error { return context.Canceled })
			require.That(t, errors.Is(err, context.Canceled), err)
			require.NoError(t, os.WriteFile(filepath.Join(home, "retry"), nil, 0600))
			if name == "replace" {
				require.NoError(t, os.WriteFile(filepath.Join(home, name), nil, 0600))
			}
			err = d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean)
			if name == "replace" {
				require.That(t, errors.Is(err, store.ErrOwnership), err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestAgyDeletionMedia(t *testing.T) {
	for _, name := range []string{"missing", "unsafe", "leftover"} {
		t.Run(name, func(t *testing.T) {
			d, k, home := deletionFixture(t)
			sc := d.store.Scope()
			brain := filepath.Join(sc.Root(), "brain")
			if name == "unsafe" {
				require.NoError(t, os.Symlink(home, brain))
			} else {
				media := filepath.Join(brain, k.ID, ".user_uploaded")
				require.NoError(t, os.MkdirAll(media, 0700))
				require.NoError(t, os.WriteFile(filepath.Join(media, "image"), []byte("synthetic"), 0600))
			}
			if name != "leftover" {
				require.NoError(t, os.Rename(sc.ConversationPath(k.ID), filepath.Join(home, "away")))
				deletionSQL(t, sc.SummariesPath(), "DELETE FROM conversation_summaries WHERE conversation_id=?", k.ID)
			}
			req := driver.TitleRequest{Key: k, Modified: 1}
			d.titles.Put(req, 1, 0, driver.Title{Name: "old"})
			err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteOrConfirmMissing, confirmClean)
			if name == "leftover" {
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
				_, ok := d.CachedTitle(req)
				require.That(t, !ok, "stale title")
				require.That(t, errors.Is(d.acquireWriter(k.ID), driver.ErrUnavailable), "missing unknown fence")
			} else {
				require.That(t, errors.Is(err, store.ErrOwnership), err)
			}
		})
	}
}

func TestAgyDeletionAdmission(t *testing.T) {
	d, k, home := deletionFixture(t)
	peer, err := New(Config{Root: d.store.Scope().Root(), Bin: d.bin})
	require.NoError(t, err)
	other, err := peer.store.Scope().Key(otherID)
	require.NoError(t, err)
	require.NoError(t, peer.acquireWriter(other.ID))
	err = d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean)
	require.That(t, errors.Is(err, driver.ErrBusy), "other writer admitted clean", err)
	peer.releaseWriter(other.ID)
	err = d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, func(remove func() error) error {
		require.That(t, errors.Is(peer.acquireWriter(other.ID), driver.ErrBusy), "writer under delete")
		_, err := peer.Open(t.Context(), driver.OpenRequest{CWD: home})
		require.That(t, errors.Is(err, driver.ErrBusy) && errors.Is(err, driver.ErrCreateNotWritten), err)
		require.That(t, errors.Is(peer.WithDeletion(t.Context(), other, "/tmp/work", driver.DeleteExisting, confirmClean), driver.ErrBusy), "nested delete")
		_, err = d.Discover(t.Context(), "")
		require.That(t, errors.Is(err, driver.ErrBusy), "reader under delete", err)
		err = peer.ProbeMetadata(t.Context(), other)
		require.That(t, errors.Is(err, driver.ErrBusy), "SQLite probe under delete", err)
		require.NoError(t, remove())
		require.That(t, errors.Is(peer.acquireWriter(other.ID), driver.ErrBusy), "released before recording")
		return nil
	})
	require.NoError(t, err)
}

func TestAgyDeletionWALReader(t *testing.T) {
	d, k, home := deletionFixture(t)
	sum := d.store.Scope().SummariesPath()
	shm, err := os.ReadFile(filepath.Join(home, "shm"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(sum+"-shm", shm, 0600))
	require.NoError(t, os.WriteFile(sum+"-wal", nil, 0600))
	visited := false
	err = d.NewMetadataWalk()(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
		visited = true
		err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean)
		require.That(t, errors.Is(err, driver.ErrBusy), "delete during SQLite walk", err)
		return nil
	})
	require.NoError(t, err)
	require.That(t, visited, "no reader")
}

func TestAgyDeletionDuringCreation(t *testing.T) {
	d, k, home := deletionFixture(t)
	bin := filepath.Join(home, "creating")
	const script = `#!/bin/sh
read -r init
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
read -r new
: > pending
exec /bin/sleep 30
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	peer, err := New(Config{Root: d.store.Scope().Root(), Bin: bin})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan error, 1)
	go func() {
		_, err := peer.Open(ctx, driver.OpenRequest{CWD: home})
		done <- err
	}()
	defer cancel()
	for {
		if _, err := os.Stat(filepath.Join(home, "pending")); err == nil {
			break
		}
		require.NoError(t, ctx.Err())
		time.Sleep(time.Millisecond)
	}
	err = d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean)
	cancel()
	require.That(t, <-done != nil, "unexpected open")
	require.That(t, errors.Is(err, driver.ErrBusy), "creation admitted clean", err)
	require.NoError(t, d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean))
}

func TestAgyDeletionUnconfirmedInitialization(t *testing.T) {
	d, k, home := deletionFixture(t)
	bin := filepath.Join(home, "bad-init")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
	peer, err := New(Config{Root: d.store.Scope().Root(), Bin: bin})
	require.NoError(t, err)
	_, err = peer.Open(t.Context(), driver.OpenRequest{CWD: home})
	require.That(t, errors.Is(err, driver.ErrCreateNotWritten), err)
	require.NoError(t, d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean))
}

func TestAgyDeletionInitializingProcess(t *testing.T) {
	d, k, home := deletionFixture(t)
	bin := filepath.Join(home, "pending-init")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nread -r init\nexec /bin/sleep 30\n"), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tracked := make(chan struct{})
	done := make(chan error, 1)
	// Exercise process admission without Open's separate TryUse guard.
	go func() {
		_, err := startClient(ctx, clientConfig{
			Bin: bin, Dir: home,
			TrackProcess: func(reaped <-chan struct{}) {
				d.store.TrackProcess(reaped)
				close(tracked)
			},
		})
		done <- err
	}()
	select {
	case <-tracked:
	case err := <-done:
		t.Fatalf("initialization ended before tracking: %v", err)
	}
	err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean)
	cancel()
	require.That(t, <-done != nil, "unexpected initialization")
	require.That(t, errors.Is(err, driver.ErrBusy), "initialization admitted clean", err)
	require.NoError(t, d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean))
}

func TestAgyDeletionPendingReap(t *testing.T) {
	d, k, _ := deletionFixture(t)
	reaped := make(chan struct{})
	d.store.TrackProcess(reaped)
	require.NoError(t, d.acquireWriter(otherID))
	d.fenceWriter(otherID)
	err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean)
	require.That(t, errors.Is(err, driver.ErrBusy), "cleanup released before reap", err)
	close(reaped)
	require.NoError(t, d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean))
	require.That(t, errors.Is(d.acquireWriter(otherID), driver.ErrUnavailable), "reap removed unknown fence")
}
