package catalog

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMultiBackendStorePageBeforeDirectorySummary(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "") // Seed a long list deterministically, without any native execution or timestamp ties.
	if _, err := s.db.ExecContext(ctx, `WITH RECURSIVE n(x) AS(VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<2001) INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,state,created,activity) SELECT printf('row%d',x),'/proj','/proj','visible',0,x FROM n`); err != nil {
		t.Fatal(err)
	}
	tail := observe(t, s, "inst", native("n", "early", "/elsewhere"))
	pg, err := s.List(ctx, "", false, 0, 0)
	if err != nil || len(pg) != 200 || pg[0].ID != "row2001" {
		t.Fatal(len(pg), err)
	}
	pg, err = s.List(ctx, "", false, 0, 99999)
	if err != nil || len(pg) != 2000 || pg[1999].ID != "row2" {
		t.Fatal(len(pg), err)
	}
	pg, err = s.List(ctx, "", false, 2000, 2)
	if err != nil || len(pg) != 2 || pg[1].ID != tail.ID {
		t.Fatal(pg, err)
	}
	dirs, err := s.Dirs(ctx)
	if err != nil || !reflect.DeepEqual(dirs, []string{"/elsewhere", "/proj"}) {
		t.Fatal(dirs, err)
	}
	root := t.TempDir()
	real := filepath.Join(root, "real")
	alias := filepath.Join(root, "alias")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	for i, d := range []string{real, alias, filepath.Join(root, "missing")} {
		if x := observe(t, s, "inst", native("n", fmt.Sprint(i), d)); x.CWD != d {
			t.Fatal(x)
		}
	}
	if len(listing(t, s, alias, false)) != 1 || len(listing(t, s, real, false)) != 1 {
		t.Fatal("symlink alias grouped by target")
	}
}

func TestListByIDsAcrossProjects(t *testing.T) {
	ctx := t.Context()
	s := &Store{db: sql.OpenDB(indexConnector(":memory:"))}
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { s.Close() })
	if err := s.initialize(ctx, "", true); err != nil {
		t.Fatal(err)
	}
	a := observe(t, s, "a", native("a", "first", "/agent"))
	b := observe(t, s, "b", native("b", "second", "/mogu"))
	hidden := observe(t, s, "a", native("a", "private", "/other"))
	observe(t, s, "a", native("a", "unrelated", "/agent"))
	if err := s.Hide(ctx, hidden.ID, true); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListByIDs(ctx, []string{a.ID, b.ID, a.ID, hidden.ID, "absent"})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	if !got[a.ID] || !got[b.ID] {
		t.Fatal(rows)
	}
}
