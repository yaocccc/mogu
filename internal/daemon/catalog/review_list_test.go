package catalog

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestReviewListCursor(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"scan", "activity", "hide", "restore", "cwd", "filter", "stable"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			s := testStore(t, "")
			ctx := t.Context()
			m := native("n", "first", "/cwd")
			row := observe(t, s, "a", m)
			b := observe(t, s, "a", native("n", "b", "/cwd"))
			other := observe(t, s, "a", native("n", "c", "/cwd"))
			if _, err := s.NoteActivity(ctx, m.Key, 10); err != nil {
				t.Fatal(err)
			}
			if change == "restore" {
				require.NoError(t, s.Hide(ctx, other.ID, true))
			}
			page, err := s.ListPage(ctx, "/cwd", false, 1, "")
			require.That(t, err == nil && len(page.Rows) == 1 && page.Rows[0].ID == row.ID && page.Next != "", page, err)
			cwd, hidden := "/cwd", false
			switch change {
			case "scan":
				tok, e := s.BeginScan(ctx, "a", "n")
				require.NoError(t, e)
				_, _, err = s.ObserveScan(ctx, tok, native("n", "new", "/cwd"))
			case "activity":
				_, err = s.NoteActivity(ctx, native("n", "b", "/cwd").Key, 11)
			case "hide":
				err = s.Hide(ctx, b.ID, true)
			case "restore":
				err = s.Hide(ctx, other.ID, false)
			case "cwd":
				cwd = ""
			case "filter":
				hidden = true
			}
			require.NoError(t, err)
			page, err = s.ListPage(ctx, cwd, hidden, 1, page.Next)
			if change == "stable" {
				require.That(t, err == nil && len(page.Rows) == 1 && page.Rows[0].ID != row.ID && page.Total == 3, page, err)
			} else if !errors.Is(err, ErrListChanged) {
				t.Fatal(page, err)
			}
		})
	}
}

func TestReviewRebuildAfterBackupPublication(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"pair", "extra_link", "unknown_name", "unrelated_contents"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			state := filepath.Join(t.TempDir(), "s")
			dir := filepath.Join(state, "sessions")
			s := testStore(t, state)
			_, err := s.db.Exec(`PRAGMA user_version=5`)
			require.NoError(t, err)
			require.NoError(t, s.Close())
			tmp := filepath.Join(dir, ".backup-v5-123456789")
			snapshot, err := os.ReadFile(filepath.Join(dir, "index.sqlite"))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(tmp, snapshot, 0600))
			name := "backup-v5-123456789.sqlite"
			if kind == "unknown_name" {
				name = "backup-v5-98765.sqlite"
			}
			dst := filepath.Join(dir, name)
			require.NoError(t, os.Link(tmp, dst))
			if kind == "unrelated_contents" {
				require.NoError(t, os.WriteFile(tmp, []byte("not a backup"), 0600))
			}
			if kind == "extra_link" {
				require.NoError(t, os.Link(tmp, filepath.Join(dir, "third")))
			}
			before, err := os.ReadFile(dst)
			require.NoError(t, err)
			s, err = Open(state, testFormat.IndexFormat)
			if kind != "pair" {
				if err == nil {
					s.Close()
					t.Fatal("unknown links accepted")
				}
				return
			}
			require.NoError(t, err)
			defer s.Close()
			var v int
			if err = s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != schemaVersion {
				t.Fatal(v, err)
			}
			if _, err = os.Lstat(tmp); !os.IsNotExist(err) {
				t.Fatal(err)
			}
			after, err := os.ReadFile(dst)
			require.That(t, err == nil && bytes.Equal(before, after), "published backup overwritten", err)
			require.That(t, len(listing(t, s, "", false)) == 0, "unexpected session")
		})
	}
}
