//go:build unix

package agy

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAgyDeletionWriterSlot(t *testing.T) {
	d, k, home := deletionFixture(t, cleanOK)
	peer, err := New(Config{Root: d.store.Scope().Root(), Bin: d.bin})
	require.NoError(t, err)
	require.NoError(t, peer.acquireWriter(k.ID))
	err = d.WithDeletion(t.Context(), k, home, driver.DeleteExisting, confirmClean)
	require.That(t, err == driver.ErrBusy, "writer ignored", err)
	peer.releaseWriter(k.ID)
	err = d.WithDeletion(t.Context(), k, home, driver.DeleteExisting, func(remove func() error, missing bool) error {
		require.That(t, !missing, "existing target reported missing")
		require.That(t, peer.acquireWriter(k.ID) == driver.ErrBusy, "unguarded writer")
		require.NoError(t, peer.acquireWriter(otherID))
		defer peer.releaseWriter(otherID)
		require.NoError(t, remove())
		require.That(t, remove() == driver.ErrDeleteUnsupported, "remove reused")
		// The target no longer exists. A racing resume must hit the slot
		// before verifying the DB, even during the daemon's commit.
		_, err := peer.Open(t.Context(), driver.OpenRequest{Resume: &k, CWD: home})
		require.That(t, err == driver.ErrBusy, "unguarded resume", err)
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, peer.acquireWriter(k.ID))
	peer.releaseWriter(k.ID)
	checkCleanCalls(t, home, 1)
}

func TestAgyDeletionPhysicalSelection(t *testing.T) {
	for _, name := range []string{"replacement", "truncation", "unselected", "growth", "changed in callback", "shrank in callback", "executable", "hardlink", "symlink", "untrusted", "directory"} {
		t.Run(name, func(t *testing.T) {
			d, k, home := deletionFixture(t, cleanOK)
			sc := d.store.Scope()
			path := sc.ConversationPath(k.ID)
			selected := d.DeletionSelection(k)
			require.That(t, selected != nil, "selection failed")
			replace := func(path string) {
				require.NoError(t, os.Rename(path, filepath.Join(home, "old")))
				require.NoError(t, os.WriteFile(path, []byte("replaced"), 0700))
			}
			switch name {
			case "replacement":
				replace(path)
			case "truncation":
				require.NoError(t, os.Truncate(path, 1))
			case "unselected":
				selected = nil
			case "growth", "shrank in callback":
				require.NoError(t, os.Truncate(path, 100))
			case "hardlink":
				require.NoError(t, os.Link(path, filepath.Join(home, "alias")))
			case "symlink":
				require.NoError(t, os.Rename(path, filepath.Join(home, "old")))
				require.NoError(t, os.Symlink(filepath.Join(home, "old"), path))
			case "untrusted":
				require.NoError(t, os.Chmod(path, 0666))
			case "directory":
				require.NoError(t, os.Rename(sc.ConversationsDir(), filepath.Join(home, "old")))
				require.NoError(t, os.Symlink(home, sc.ConversationsDir()))
			}
			err := d.WithSelectedDeletion(t.Context(), k, home, driver.DeleteOrConfirmMissing, selected, func(remove func() error, _ bool) error {
				switch name {
				case "changed in callback":
					replace(path)
				case "shrank in callback":
					require.NoError(t, os.Truncate(path, 90))
				case "executable":
					replace(d.bin)
				case "growth":
					require.NoError(t, os.Truncate(path, 200))
				}
				return remove()
			})
			if name == "growth" {
				require.NoError(t, err)
				checkCleanCalls(t, home, 1)
			} else {
				require.That(t, errors.Is(err, store.ErrOwnership), name, err)
				checkCleanCalls(t, home, 0)
			}
		})
	}
}

func TestAgyDeletionMissing(t *testing.T) {
	d, k, home := deletionFixture(t, cleanOK)
	path := d.store.Scope().ConversationPath(k.ID)
	selected := d.DeletionSelection(k)
	err := d.WithDeletion(t.Context(), k, home, driver.ConfirmMissingOnly, confirmClean)
	require.That(t, err == store.ErrOwnership, "existing target confirmed missing", err)
	require.NoError(t, os.Rename(path, filepath.Join(home, "old")))
	err = d.WithDeletion(t.Context(), k, home, driver.DeleteExisting, confirmClean)
	require.That(t, err == store.ErrOwnership, "missing target deleted", err)
	for _, mode := range []driver.DeletionMode{driver.ConfirmMissingOnly, driver.DeleteOrConfirmMissing} {
		require.NoError(t, d.WithSelectedDeletion(t.Context(), k, home, mode, selected, confirmClean))
		err = d.WithDeletion(t.Context(), k, home, mode, func(remove func() error, missing bool) error {
			require.That(t, missing, "missing target reported present")
			require.NoError(t, os.WriteFile(path, []byte("reappeared"), 0600))
			return remove()
		})
		require.That(t, err == store.ErrOwnership, "reappearance allowed", err)
		require.NoError(t, os.Remove(path))
	}
	require.NoError(t, os.Symlink(filepath.Join(home, "missing"), path))
	err = d.WithDeletion(t.Context(), k, home, driver.ConfirmMissingOnly, confirmClean)
	require.That(t, err == store.ErrOwnership, "unverified absence", err)
	checkCleanCalls(t, home, 0)
}

func TestAgyDeletionMissingEvidence(t *testing.T) {
	for _, name := range []string{"unsafe uploads", "missing table", "missing column", "unrelated row"} {
		t.Run(name, func(t *testing.T) {
			d, k, home := deletionFixture(t, cleanOK)
			sc := d.store.Scope()
			require.NoError(t, os.Remove(sc.ConversationPath(k.ID)))
			if name == "unsafe uploads" {
				dir := filepath.Join(sc.Root(), "brain", k.ID)
				require.NoError(t, os.MkdirAll(dir, 0700))
				require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(dir, ".user_uploaded")))
			} else {
				db, err := sql.Open("sqlite", sc.SummariesPath())
				require.NoError(t, err)
				switch name {
				case "missing table":
					_, err = db.Exec(`CREATE TABLE unrelated (id TEXT)`)
				case "missing column":
					_, err = db.Exec(`CREATE TABLE conversation_summaries (title TEXT)`)
				case "unrelated row":
					_, err = db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY);
						INSERT INTO conversation_summaries VALUES (?)`, otherID)
				}
				require.NoError(t, db.Close())
				require.NoError(t, err)
			}
			for _, mode := range []driver.DeletionMode{driver.ConfirmMissingOnly, driver.DeleteOrConfirmMissing} {
				err := d.WithDeletion(t.Context(), k, home, mode, confirmClean)
				if name == "unrelated row" {
					require.NoError(t, err)
				} else if err == nil || errors.Is(err, driver.ErrDeliveryUnknown) {
					t.Errorf("mode %v: expected definitive refusal, got %v", mode, err)
				}
				require.NoError(t, d.acquireWriter(k.ID))
				d.releaseWriter(k.ID)
			}
			checkCleanCalls(t, home, 0)
		})
	}
}

func TestAgyDeletionNotLaunched(t *testing.T) {
	d, k, home := deletionFixture(t, cleanOK)
	var late func() error
	err := d.WithDeletion(t.Context(), k, home, driver.DeleteExisting, func(remove func() error, _ bool) error {
		late = remove
		return nil
	})
	require.That(t, err == driver.ErrDeleteUnsupported && late() == driver.ErrDeleteUnsupported, "unused remove", err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = d.WithDeletion(ctx, k, home, driver.DeleteExisting, confirmClean)
	require.That(t, err == context.Canceled, err)
	require.NoError(t, os.WriteFile(d.bin, []byte("invalid executable"), 0700))
	err = d.WithDeletion(t.Context(), k, home, driver.DeleteExisting, confirmClean)
	require.That(t, err == driver.ErrUnavailable, "launch failure", err)
	require.NoError(t, d.acquireWriter(k.ID))
	d.releaseWriter(k.ID)
	checkCleanCalls(t, home, 0)
}
