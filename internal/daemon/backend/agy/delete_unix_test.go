//go:build unix

package agy

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const (
	deleteID = "ae0c4e29-f0a8-48f7-9870-e748da11e41c"
	otherID  = "3c587aa5-f234-4b1e-9d04-3a1f8c2b9e41"
	cleanOK  = `/bin/rm "$db"`
)

func deletionFixture(t *testing.T, action string) (*Driver, driver.NativeKey, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "conversations"), 0700))
	// No summary database, and no SQLite schema Mogu could use for deletion.
	require.NoError(t, os.WriteFile(filepath.Join(root, "conversations", deleteID+".db"), []byte("opaque"), 0600))
	bin := filepath.Join(home, "fake-clean")
	const script = `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$HOME/calls"
[ "$HOME" = "$PWD" ] && [ "$AGY_CLI_DISABLE_AUTO_UPDATE" = true ] && [ -z "${GEMINI_API_KEY-}${GEMINI_DIR-}" ] || exit 10
[ "$#" = 4 ] && [ "$*" = 'conversations clean --yes ` + deleteID + `' ] || exit 11
db="$HOME/.gemini/antigravity-cli/conversations/$4.db"
`
	require.NoError(t, os.WriteFile(bin, []byte(script+action+"\n"), 0700))
	t.Setenv("GEMINI_API_KEY", "synthetic")
	t.Setenv("GEMINI_DIR", t.TempDir())
	d, err := New(Config{Bin: bin, Root: root})
	require.NoError(t, err)
	k, err := d.store.Scope().Key(deleteID)
	require.NoError(t, err)
	return d, k, home
}

func confirmClean(remove func() error, _ bool) error { return remove() }

func checkCleanCalls(t *testing.T, home string, n int) {
	t.Helper()
	calls, err := os.ReadFile(filepath.Join(home, "calls"))
	if n == 0 {
		require.That(t, os.IsNotExist(err), "unexpected command", string(calls))
		return
	}
	require.NoError(t, err)
	require.That(t, string(calls) == strings.Repeat("conversations clean --yes "+deleteID+"\n", n), "unexpected clean calls", string(calls))
}

func TestAgyDeletionWithSiblingWriter(t *testing.T) {
	d, k, home := deletionFixture(t, cleanOK)
	sc := d.store.Scope()
	other, err := sc.Key(otherID)
	require.NoError(t, err)
	db, err := sql.Open("sqlite", sc.ConversationPath(otherID))
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE trajectory_meta (cascade_id TEXT, source INTEGER);
		CREATE TABLE steps (idx INTEGER); INSERT INTO trajectory_meta VALUES (?, 17)`, otherID)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	require.NoError(t, d.acquireWriter(otherID))
	defer d.releaseWriter(otherID)
	for _, key := range []driver.NativeKey{k, other} {
		d.titles.Put(driver.TitleRequest{Key: key}, 0, 0, driver.Title{Name: "cached"})
	}
	// Delete while a reader is walking the same store. A second reader
	// must also be able to open the sibling during the daemon callback.
	err = d.NewMetadataWalk()(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
		require.That(t, m.Key == other, "unexpected metadata", m)
		return d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, func(remove func() error, _ bool) error {
			require.NoError(t, d.ProbeMetadata(t.Context(), other))
			return remove()
		})
	})
	require.NoError(t, err)
	checkCleanCalls(t, home, 1)
	require.That(t, errors.Is(d.acquireWriter(otherID), driver.ErrBusy), "sibling writer released")
	require.NoError(t, d.ProbeMetadata(t.Context(), other))
	_, cached := d.CachedTitle(driver.TitleRequest{Key: k})
	require.That(t, !cached, "target cache retained")
	_, cached = d.CachedTitle(driver.TitleRequest{Key: other})
	require.That(t, cached, "sibling cache lost")
}

func TestAgyDeletionNativeEffects(t *testing.T) {
	d, k, home := deletionFixture(t, `
/bin/rm "$db" "$HOME/.gemini/antigravity-cli/conversations/child.db"
printf '%80000s\n' 'private title'
echo 'Deleted 2 conversation(s), reclaimed 24.0 KB.'
`)
	sc := d.store.Scope()
	db, err := sql.Open("sqlite", sc.SummariesPath())
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
		CREATE TABLE conversation_summaries (conversation_id TEXT, not_fully_idle INTEGER);
		INSERT INTO conversation_summaries VALUES (?,1); BEGIN IMMEDIATE`, k.ID)
	require.NoError(t, err)
	for _, path := range []string{sc.ConversationPath("child"), sc.ConversationPath(k.ID) + "-wal", sc.ConversationPath("broken")} {
		require.NoError(t, os.WriteFile(path, []byte("opaque"), 0600))
	}
	require.NoError(t, d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, confirmClean))
	checkCleanCalls(t, home, 1)
	for _, id := range []string{k.ID, "child"} {
		_, err := os.Stat(sc.ConversationPath(id))
		require.That(t, os.IsNotExist(err), "native deletion did not run", err)
	}
}

func TestAgyDeletionLeaderExitWithInheritedPipes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires non-reaping exit observation")
	}
	// Successful removal should not become an uncertain delivery just
	// because a child of the cleaner kept both output streams open.
	d, k, home := deletionFixture(t, cleanOK+"\n/bin/sleep 5 &")
	require.NoError(t, d.WithDeletion(t.Context(), k, home, driver.DeleteExisting, confirmClean))
	checkCleanCalls(t, home, 1)
}

func TestAgyDeletionFeedback(t *testing.T) {
	const notFound = `echo "Error: conversation \"$4\" not found" >&2; exit 1`
	for _, tc := range []struct{ name, action, message string }{
		{"not found", notFound, "agy conversation not found"},
		{"permission", `echo 'private title'
echo 'Deleted 0 conversation(s), reclaimed 0 B.'
echo "Warning: delete $4: remove $db: permission denied"
echo 'Error: 1 error(s) occurred during delete' >&2
exit 1`, "agy conversation deletion failed: permission denied"},
		{"partial", cleanOK + `; echo 'Deleted 1 conversation(s), reclaimed 24.0 KB.'
echo 'Warning: update conversation_summaries.db: database is locked'; exit 1`, ""},
		{"no effect", `echo 'Deleted 1 conversation(s), reclaimed 24.0 KB.'`, ""},
		{"unverified", cleanOK + `; /bin/ln -s "$HOME/private" "$db"`, ""},
		{"unknown", `echo "$* $db private title" >&2; exit 1`, ""},
		{"ambiguous", `echo 'private title'; ` + notFound, ""},
		{"removed then not found", cleanOK + "; " + notFound, ""},
		{"commit failed", cleanOK, ""},
		{"timeout", `exec /bin/sleep 30`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, k, home := deletionFixture(t, tc.action)
			ctx := t.Context()
			if tc.name == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 500*time.Millisecond)
				defer cancel()
			}
			err := d.WithDeletion(ctx, k, "/tmp/work", driver.DeleteExisting, func(remove func() error, _ bool) error {
				if err := remove(); err != nil {
					return err
				}
				if tc.name == "commit failed" {
					return errors.New("private commit error")
				}
				return nil
			})
			if tc.message != "" {
				require.That(t, err != nil && err.Error() == tc.message, err)
				require.NoError(t, d.acquireWriter(k.ID))
				d.releaseWriter(k.ID)
			} else {
				require.That(t, err == driver.ErrDeliveryUnknown, "not safely classified", err)
				require.That(t, d.acquireWriter(k.ID) == driver.ErrUnavailable, "unknown not fenced")
				err = d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteOrConfirmMissing, confirmClean)
				require.That(t, err == driver.ErrUnavailable, "retry not fenced", err)
			}
			checkCleanCalls(t, home, 1)
		})
	}
}

func TestAgyDeletionAuthority(t *testing.T) {
	d, k, home := deletionFixture(t, cleanOK)
	for _, id := range []string{"", deleteID[:8], "--yes", "../" + deleteID, strings.ToUpper(deleteID), deleteID + "x"} {
		wrong := k
		wrong.ID = id
		require.That(t, !d.OwnsDeletionKey(wrong), id)
	}
	for _, field := range []*string{&k.Kind, &k.Namespace, &k.Discriminator} {
		prev := *field
		*field = "other"
		require.That(t, !d.OwnsDeletionKey(k), k)
		*field = prev
	}
	other, err := New(Config{Bin: d.bin, Root: home})
	require.NoError(t, err)
	otherKey, err := other.store.Scope().Key(k.ID)
	require.NoError(t, err)
	require.That(t, !other.OwnsDeletionKey(otherKey), "custom non-HOME root")
	alias := filepath.Join(home, "alias")
	require.NoError(t, os.Symlink(d.bin, alias))
	d.bin = alias
	require.That(t, !d.OwnsDeletionKey(k), "ambiguous executable")
}
