package catalog

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const dropListClock = `DROP TABLE turn_targets;DROP TRIGGER list_insert;DROP TRIGGER list_delete;DROP TRIGGER list_move;DROP TABLE list_clock;`

func TestReviewListCursor(t *testing.T) {
	for _, change := range []string{"scan", "activity", "hide", "restore", "cwd", "filter", "stable"} {
		t.Run(change, func(t *testing.T) {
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
				if err := s.Hide(ctx, other.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			rows, next, err := s.ListPage(ctx, "/cwd", false, 1, "")
			if err != nil || len(rows) != 1 || rows[0].ID != row.ID || next == "" {
				t.Fatal(rows, next, err)
			}
			cwd, hidden := "/cwd", false
			switch change {
			case "scan":
				tok, e := s.BeginScan(ctx, "a", "n")
				if e != nil {
					t.Fatal(e)
				}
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
			if err != nil {
				t.Fatal(err)
			}
			rows, _, err = s.ListPage(ctx, cwd, hidden, 1, next)
			if change == "stable" {
				if err != nil || len(rows) != 1 || rows[0].ID == row.ID {
					t.Fatal(rows, err)
				}
			} else if !errors.Is(err, ErrListChanged) {
				t.Fatal(rows, err)
			}
		})
	}
}

func TestReviewUpgradeAfterBackupPublication(t *testing.T) {
	for _, kind := range []string{"pair", "extra_link", "unknown_name", "unrelated_contents"} {
		t.Run(kind, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "s")
			dir := filepath.Join(state, "sessions")
			s := testStore(t, state)
			row := observe(t, s, "a", native("n", "keep", "/cwd"))
			if _, err := s.db.Exec(dropListClock + `PRAGMA user_version=5`); err != nil {
				t.Fatal(err)
			}
			tmp := filepath.Join(dir, ".backup-v5-123456789")
			if err := os.WriteFile(tmp, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`VACUUM INTO ?`, tmp); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			name := "backup-v5-123456789.sqlite"
			if kind == "unknown_name" {
				name = "backup-v5-98765.sqlite"
			}
			dst := filepath.Join(dir, name)
			if err := os.Link(tmp, dst); err != nil {
				t.Fatal(err)
			}
			if kind == "unrelated_contents" {
				if err := os.WriteFile(tmp, []byte("not a backup"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "extra_link" {
				if err := os.Link(tmp, filepath.Join(dir, "third")); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			s, err = Open(state)
			if kind != "pair" {
				if err == nil {
					s.Close()
					t.Fatal("unknown links accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var v int
			if err = s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != schemaVersion {
				t.Fatal(v, err)
			}
			if _, err = os.Lstat(tmp); !os.IsNotExist(err) {
				t.Fatal(err)
			}
			after, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("published backup overwritten", err)
			}
			kept, err := s.Get(t.Context(), row.ID)
			if err != nil || kept.ID != row.ID {
				t.Fatal(kept, err)
			}
		})
	}
}
