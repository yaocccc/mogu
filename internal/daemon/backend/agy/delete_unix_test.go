//go:build unix

package agy

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const (
	deleteID = "ae0c4e29-f0a8-48f7-9870-e748da11e41c"
	otherID  = "3c587aa5-f234-4b1e-9d04-3a1f8c2b9e41"
	preview  = `Matched 1 conversation(s) to delete (480.0 KB on disk):
  ID                                    SIZE      MODIFIED    ROLE  TITLE
  ` + deleteID + `  480.0 KB  2026-12-26  main  offline-check

Dry run only; no changes made.
`
	insertSummary = `INSERT INTO conversation_summaries VALUES (?, '', '["file:///tmp/work"]', '', '', 0, 0, 'antigravity-cli')`
	createParents = `CREATE TABLE conversation_parents (conversation_id TEXT PRIMARY KEY, parent_id TEXT);`
)

func deletionSQL(t *testing.T, path, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(query, args...)
	require.NoError(t, err)
	require.NoError(t, db.Close())
}

type deletionTemplate struct {
	sum     []byte
	after   []byte
	shm     []byte
	convDel []byte
	convOth []byte
}

var (
	deletionTplOnce sync.Once
	deletionTpl     deletionTemplate
	deletionTplErr  error
)

func getDeletionTemplate(t *testing.T) deletionTemplate {
	t.Helper()
	deletionTplOnce.Do(func() {
		dir, err := os.MkdirTemp("", "mogu-agy-del-tpl-*")
		if err != nil {
			deletionTplErr = err
			return
		}
		defer os.RemoveAll(dir)
		execSQL := func(path, query string, args ...any) error {
			db, err := sql.Open("sqlite", path)
			if err != nil {
				return err
			}
			_, execErr := db.Exec(query, args...)
			closeErr := db.Close()
			if execErr != nil {
				return execErr
			}
			return closeErr
		}
		const schema = `PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, source TEXT,
			workspace_uris TEXT, parent_conversation_id TEXT, spawner_conversation_id TEXT,
			non_top_level INTEGER, not_fully_idle INTEGER, app_data_dir TEXT);`
		sum := filepath.Join(dir, "sum.db")
		after := filepath.Join(dir, "after.db")
		for _, file := range []string{sum, after} {
			if err := execSQL(file, schema); err != nil {
				deletionTplErr = err
				return
			}
			if err := execSQL(file, insertSummary, otherID); err != nil {
				deletionTplErr = err
				return
			}
		}
		if err := execSQL(sum, insertSummary, deleteID); err != nil {
			deletionTplErr = err
			return
		}
		db, err := sql.Open("sqlite", sum)
		if err != nil {
			deletionTplErr = err
			return
		}
		if _, err := db.Exec("SELECT * FROM conversation_summaries"); err != nil {
			_ = db.Close()
			deletionTplErr = err
			return
		}
		shm, err := os.ReadFile(sum + "-shm")
		if cerr := db.Close(); err == nil {
			err = cerr
		}
		if err != nil || len(shm) != 32768 {
			if err == nil {
				err = errors.New("unexpected shm size")
			}
			deletionTplErr = err
			return
		}
		convDel := filepath.Join(dir, deleteID+".db")
		convOth := filepath.Join(dir, otherID+".db")
		for _, pair := range []struct{ path, id string }{{convDel, deleteID}, {convOth, otherID}} {
			if err := execSQL(pair.path, `CREATE TABLE trajectory_meta (cascade_id TEXT, source INTEGER);
				CREATE TABLE steps (idx INTEGER); INSERT INTO trajectory_meta VALUES (?, 17)`, pair.id); err != nil {
				deletionTplErr = err
				return
			}
		}
		for _, dst := range []struct {
			out  *[]byte
			path string
		}{
			{&deletionTpl.sum, sum},
			{&deletionTpl.after, after},
			{&deletionTpl.convDel, convDel},
			{&deletionTpl.convOth, convOth},
		} {
			b, err := os.ReadFile(dst.path)
			if err != nil {
				deletionTplErr = err
				return
			}
			*dst.out = b
		}
		deletionTpl.shm = shm
	})
	require.NoError(t, deletionTplErr)
	return deletionTpl
}

func deletionFixture(t *testing.T) (*Driver, driver.NativeKey, string) {
	t.Helper()
	tpl := getDeletionTemplate(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "conversations"), 0700))
	sum := filepath.Join(root, "conversation_summaries.db")
	after := filepath.Join(home, "after.db")
	require.NoError(t, os.WriteFile(sum, tpl.sum, 0600))
	require.NoError(t, os.WriteFile(after, tpl.after, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(home, "shm"), tpl.shm, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "conversations", deleteID+".db"), tpl.convDel, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "conversations", otherID+".db"), tpl.convOth, 0600))
	bin := filepath.Join(home, "fake-clean")
	const script = `#!/bin/sh
set -eu
cd "${0%/*}"
[ "$HOME" = "$PWD" ] && [ "$AGY_CLI_DISABLE_AUTO_UPDATE" = true ] && [ -z "${GEMINI_API_KEY-}${GEMINI_DIR-}" ] || exit 10
printf '%s\n' "$*" >> calls
case "$*" in
  'conversations clean --dry-run ` + deleteID + `')
    [ ! -e warning ] || echo private-data >&2
    sum=.gemini/antigravity-cli/conversation_summaries.db
    if [ -e retry ]; then
      [ -f "$sum-wal" ] && [ -f "$sum-shm" ] || exit 13
      [ ! -e replace ] || /bin/mv shm "$sum-shm"
    else
      [ ! -e "$sum-wal" ] && [ ! -e "$sum-shm" ] || exit 12
      : > "$sum-wal"
      /bin/cp shm "$sum-shm"
    fi
    /bin/cat preview ;;
  'conversations clean --yes ` + deleteID + `')
    [ ! -e hang ] || exec /bin/sleep 30
    [ ! -e skipped ] || exit 0
    [ ! -e refuse ] || { echo private-data >&2; exit 9; }
    cd .gemini/antigravity-cli
    [ -e ../../leftovers ] || /bin/rm conversation_summaries.db-wal conversation_summaries.db-shm
    /bin/rm conversations/` + deleteID + `.db
    [ -e ../../partial ] || /bin/cp ../../after.db conversation_summaries.db ;;
  *) exit 11 ;;
esac
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "preview"), []byte(preview), 0600))
	d, err := New(Config{Bin: bin, Root: root})
	require.NoError(t, err)
	k, err := d.store.Scope().Key(deleteID)
	require.NoError(t, err)
	return d, k, home
}

func TestAgyDeletion164(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "synthetic")
	t.Setenv("GEMINI_DIR", t.TempDir())
	d, k, home := deletionFixture(t)
	if !d.OwnsDeletionKey(k) {
		t.Fatal("exact native deletion unavailable")
	}
	err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, func(remove func() error) error {
		require.That(t, errors.Is(d.acquireWriter(k.ID), driver.ErrBusy), "unguarded writer")
		require.NoError(t, remove())
		require.That(t, remove() != nil, "remove reused")
		return nil
	})
	require.NoError(t, err)
	calls, err := os.ReadFile(filepath.Join(home, "calls"))
	require.NoError(t, err)
	require.That(t, string(calls) == "conversations clean --dry-run "+deleteID+"\nconversations clean --yes "+deleteID+"\n", string(calls))
	_, err = os.Stat(d.store.Scope().ConversationPath(k.ID))
	require.That(t, os.IsNotExist(err), err)
	_, err = os.Stat(d.store.Scope().ConversationPath(otherID))
	require.NoError(t, err)
	for _, mode := range []driver.DeletionMode{driver.ConfirmMissingOnly, driver.DeleteOrConfirmMissing, driver.DeleteExisting} {
		err = d.WithDeletion(t.Context(), k, "/tmp/work", mode, func(remove func() error) error { return remove() })
		require.That(t, (err != nil) == (mode == driver.DeleteExisting), mode, err)
	}
	again, err := os.ReadFile(filepath.Join(home, "calls"))
	require.NoError(t, err)
	require.That(t, string(again) == string(calls), "unexpected repeat", string(again))
}

func TestAgyDeletionActiveIndex(t *testing.T) {
	// POSIX locks are per-process. Probe from a separate copy of this test,
	// while the synthetic connection has a write lock but no WAL frames.
	if root := os.Getenv("MOGU_TEST_AGY_LOCKED_INDEX"); root != "" {
		sc, err := store.NewScope(root)
		require.NoError(t, err)
		guard, err := store.New(sc).BeginDeletion(deleteID)
		require.NoError(t, err)
		defer guard.End()
		_, err = guard.PreviewSidecars()
		require.That(t, errors.Is(err, store.ErrOwnership), "active WAL accepted", err)
		return
	}
	d, _, _ := deletionFixture(t)
	sc := d.store.Scope()
	db, err := sql.Open("sqlite", sc.SummariesPath())
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec("BEGIN IMMEDIATE")
	require.NoError(t, err)
	for suffix, size := range map[string]int64{"-wal": 0, "-shm": 32768} {
		info, err := os.Stat(sc.SummariesPath() + suffix)
		require.NoError(t, err)
		require.That(t, info.Size() == size, suffix, info.Size())
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestAgyDeletionActiveIndex$")
	cmd.Env = append(os.Environ(), "MOGU_TEST_AGY_LOCKED_INDEX="+sc.Root())
	out, err := cmd.CombinedOutput()
	require.That(t, err == nil, err, string(out))
}

func TestAgyDeletionAuthority(t *testing.T) {
	d, k, home := deletionFixture(t)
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

func TestAgyDeletionRefusesUnverified(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"idle unknown", "active", "writer", "fenced", "child", "descendant", "parent edge",
		"spawned", "spawner", "non-top", "unknown level", "other source", "wrong app", "broken edge", "foreign",
		"blob source", "wrong cwd", "mismatch", "duplicate", "missing db", "missing summary", "missing catalog",
		"orphan wal", "backup", "link", "prefix", "confirm only", "canceled", "shadow parent", "missing schema"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			d, k, home := deletionFixture(t)
			sc := d.store.Scope()
			sum, db := sc.SummariesPath(), sc.ConversationPath(k.ID)
			mode, cwd := driver.DeleteOrConfirmMissing, "/tmp/work"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var want error
			switch tc {
			case "idle unknown":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET not_fully_idle=NULL")
			case "active":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET not_fully_idle=1")
				want = driver.ErrBusy
			case "writer":
				require.NoError(t, d.acquireWriter(k.ID))
				want = driver.ErrBusy
			case "fenced":
				d.fenceWriter(k.ID)
				want = driver.ErrUnavailable
			case "child":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET parent_conversation_id=? WHERE conversation_id=?", otherID, deleteID)
				want = driver.ErrThreadReferenced
			case "descendant":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET parent_conversation_id=? WHERE conversation_id=?", deleteID, otherID)
				want = driver.ErrThreadReferenced
			case "spawned":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET spawner_conversation_id=? WHERE conversation_id=?", otherID, deleteID)
				want = driver.ErrThreadReferenced
			case "spawner":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET spawner_conversation_id=? WHERE conversation_id=?", deleteID, otherID)
				want = driver.ErrThreadReferenced
			case "non-top":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET non_top_level=1")
				want = driver.ErrThreadReferenced
			case "unknown level":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET non_top_level=NULL")
			case "other source":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET source='1'")
			case "wrong app":
				deletionSQL(t, sum, "UPDATE conversation_summaries SET app_data_dir='antigravity'")
			case "blob source":
				deletionSQL(t, db, "UPDATE trajectory_meta SET source=CAST('17' AS BLOB)")
			case "parent edge":
				deletionSQL(t, sum, createParents+"INSERT INTO conversation_parents VALUES (?, ?)", otherID, deleteID)
				want = driver.ErrThreadReferenced
			case "broken edge":
				deletionSQL(t, sum, createParents+"ALTER TABLE conversation_parents DROP COLUMN parent_id")
			case "foreign":
				deletionSQL(t, db, "UPDATE trajectory_meta SET source=1")
			case "wrong cwd":
				cwd = "/different"
			case "mismatch":
				deletionSQL(t, db, "UPDATE trajectory_meta SET cascade_id=?", otherID)
			case "duplicate":
				deletionSQL(t, db, "INSERT INTO trajectory_meta SELECT * FROM trajectory_meta")
			case "missing db":
				require.NoError(t, os.Remove(db))
			case "missing summary":
				deletionSQL(t, sum, "DELETE FROM conversation_summaries WHERE conversation_id=?", deleteID)
			case "missing catalog":
				require.NoError(t, os.Remove(db))
				require.NoError(t, os.Remove(sum))
			case "shadow parent":
				deletionSQL(t, sum, "CREATE VIEW conversation_parents AS SELECT conversation_id, '"+deleteID+"' AS parent_id FROM conversation_summaries")
			case "missing schema":
				require.NoError(t, os.Remove(db))
				deletionSQL(t, sum, "DELETE FROM conversation_summaries WHERE conversation_id=?; ALTER TABLE conversation_summaries DROP COLUMN source", deleteID)
			case "orphan wal":
				require.NoError(t, os.WriteFile(db+"-wal", nil, 0600))
			case "backup":
				require.NoError(t, os.Mkdir(filepath.Join(sc.Root(), "conversations_precompact"), 0700))
			case "link":
				require.NoError(t, os.Link(db, filepath.Join(home, "alias")))
			case "prefix":
				require.NoError(t, os.WriteFile(sc.ConversationPath(deleteID+"a"), nil, 0600))
			case "confirm only":
				mode = driver.ConfirmMissingOnly
			case "canceled":
				cancel()
			}
			err := d.WithDeletion(ctx, k, cwd, mode, func(func() error) error {
				t.Fatal("unexpected confirmation")
				return nil
			})
			if err == nil || want != nil && !errors.Is(err, want) {
				t.Fatalf("unexpected result: %v", err)
			}
			_, err = os.Stat(filepath.Join(home, "calls"))
			require.That(t, os.IsNotExist(err), "unexpected clean invocation", err)
		})
	}
}

func TestAgyDeletionPreviewAndRecheck(t *testing.T) {
	for name, output := range map[string]string{
		"empty":        "",
		"warning":      preview,
		"tree":         strings.Replace(preview, "1 conversation", "1 main conversation(s) and 1 subagent", 1),
		"forged title": strings.Replace(strings.Replace(preview, deleteID, otherID, 1), "offline-check", deleteID, 1),
		"extra row":    strings.Replace(preview, "offline-check", "title\n  "+otherID, 1),
		"multiple":     strings.Replace(preview, "1 conversation", "2 conversation", 1),
		"subagent":     strings.Replace(preview, "main", "subagent", 1),
		"truncated":    strings.Split(preview, "Dry run")[0],
		"overflow":     preview + strings.Repeat("x", 65536),
		"new edge":     preview,
		"changed bin":  preview,
		"nonempty wal": preview,
		"orphan wal":   preview,
		"wrong shm":    preview,
		"changed shm":  preview,
		"linked shm":   preview,
		"linked wal":   preview,
		"symlink wal":  preview,
		"writable shm": preview,
		"replacement":  preview,
	} {
		t.Run(name, func(t *testing.T) {
			d, k, home := deletionFixture(t)
			sc := d.store.Scope()
			require.NoError(t, os.WriteFile(filepath.Join(home, "preview"), []byte(output), 0600))
			if name == "warning" {
				require.NoError(t, os.WriteFile(filepath.Join(home, "warning"), nil, 0600))
			}
			confirmed := false
			err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteExisting, func(remove func() error) error {
				confirmed = true
				switch name {
				case "new edge":
					deletionSQL(t, sc.SummariesPath(), createParents+"INSERT INTO conversation_parents VALUES (?, ?)", otherID, deleteID)
				case "nonempty wal":
					require.NoError(t, os.WriteFile(sc.SummariesPath()+"-wal", []byte("active"), 0600))
				case "orphan wal":
					require.NoError(t, os.Remove(sc.SummariesPath()+"-shm"))
				case "wrong shm":
					require.NoError(t, os.Truncate(sc.SummariesPath()+"-shm", 1))
				case "changed shm":
					path := sc.SummariesPath() + "-shm"
					require.NoError(t, os.Rename(path, filepath.Join(home, "old")))
					require.NoError(t, os.Rename(filepath.Join(home, "shm"), path))
				case "linked shm", "linked wal":
					require.NoError(t, os.Link(sc.SummariesPath()+"-"+strings.TrimPrefix(name, "linked "), filepath.Join(home, "alias")))
				case "symlink wal":
					path := sc.SummariesPath() + "-wal"
					require.NoError(t, os.Rename(path, filepath.Join(home, "old")))
					require.NoError(t, os.Symlink(filepath.Join(home, "old"), path))
				case "writable shm":
					require.NoError(t, os.Chmod(sc.SummariesPath()+"-shm", 0666))
				case "changed bin":
					require.NoError(t, os.WriteFile(d.bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
				case "replacement":
					path := sc.ConversationPath(k.ID)
					data, err := os.ReadFile(path)
					require.NoError(t, err)
					require.NoError(t, os.Rename(path, filepath.Join(home, "old")))
					require.NoError(t, os.WriteFile(path, data, 0600))
				}
				return remove()
			})
			require.That(t, err != nil && confirmed == (output == preview && name != "warning"), confirmed, err)
			calls, err := os.ReadFile(filepath.Join(home, "calls"))
			require.NoError(t, err)
			require.That(t, string(calls) == "conversations clean --dry-run "+deleteID+"\n", string(calls))
			_, err = os.Stat(sc.ConversationPath(deleteID))
			require.NoError(t, err)
		})
	}
}

func TestAgyDeletionMissingReappears(t *testing.T) {
	d, k, home := deletionFixture(t)
	sc := d.store.Scope()
	file := sc.ConversationPath(k.ID)
	away := filepath.Join(home, "away")
	require.NoError(t, os.Rename(file, away))
	deletionSQL(t, sc.SummariesPath(), "DELETE FROM conversation_summaries WHERE conversation_id=?", k.ID)
	confirmed := false
	err := d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteOrConfirmMissing, func(remove func() error) error {
		confirmed = true
		require.NoError(t, os.Rename(away, file))
		deletionSQL(t, sc.SummariesPath(), insertSummary, k.ID)
		return remove()
	})
	require.That(t, confirmed && err != nil, confirmed, err)
	_, err = os.Stat(filepath.Join(home, "calls"))
	require.That(t, os.IsNotExist(err), "reappearance became a new deletion", err)
}

func TestAgyDeletionUnknownFences(t *testing.T) {
	for _, name := range []string{"partial", "skipped", "refuse", "hang", "leftovers"} {
		t.Run(name, func(t *testing.T) {
			d, k, home := deletionFixture(t)
			require.NoError(t, os.WriteFile(filepath.Join(home, name), nil, 0600))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if name == "hang" {
				go func() {
					for ctx.Err() == nil {
						if calls, _ := os.ReadFile(filepath.Join(home, "calls")); strings.Contains(string(calls), "--yes") {
							cancel()
							return
						}
						time.Sleep(time.Millisecond)
					}
				}()
			}
			remove := func(remove func() error) error { return remove() }
			err := d.WithDeletion(ctx, k, "/tmp/work", driver.DeleteOrConfirmMissing, remove)
			require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && !strings.Contains(err.Error(), "private-data"), err)
			err = d.WithDeletion(t.Context(), k, "/tmp/work", driver.DeleteOrConfirmMissing, remove)
			require.That(t, errors.Is(err, driver.ErrUnavailable), "retry not fenced", err)
			calls, err := os.ReadFile(filepath.Join(home, "calls"))
			require.NoError(t, err)
			require.That(t, strings.Count(string(calls), "--yes") == 1, string(calls))
			_, err = os.Stat(d.store.Scope().ConversationPath(otherID))
			require.NoError(t, err)
		})
	}
}
