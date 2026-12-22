package catalog

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendStorePageBeforeDirectorySummary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "") // Seed a long list deterministically, without any native execution or timestamp ties.
	_, err := s.db.ExecContext(ctx, `WITH RECURSIVE n(x) AS(VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<2001) INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,state,created,activity) SELECT printf('row%d',x),'/proj','/proj','visible',0,x FROM n`)
	require.NoError(t, err)
	tail := observe(t, s, "inst", native("n", "early", "/elsewhere"))
	pg, err := s.ListPage(ctx, "", false, 200, "")
	require.That(t, err == nil && len(pg.Rows) == 200 && pg.Rows[0].ID == "row2001", len(pg.Rows), err)
	pg, err = s.ListPage(ctx, "", false, 2000, "")
	require.That(t, err == nil && len(pg.Rows) == 2000 && pg.Rows[1999].ID == "row2" && pg.Next != "", len(pg.Rows), err)
	pg, err = s.ListPage(ctx, "", false, 2000, pg.Next)
	require.That(t, err == nil && len(pg.Rows) == 2 && pg.Rows[1].ID == tail.ID && pg.Next == "", pg, err)
	dirs, err := s.Dirs(ctx)
	require.That(t, err == nil && reflect.DeepEqual(dirs, []string{"/elsewhere", "/proj"}), dirs, err)
	root := t.TempDir()
	real := filepath.Join(root, "real")
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Mkdir(real, 0700))
	require.NoError(t, os.Symlink(real, alias))
	for i, d := range []string{real, alias, filepath.Join(root, "missing")} {
		x := observe(t, s, "inst", native("n", fmt.Sprint(i), d))
		require.That(t, x.CWD == d, x)
	}
	require.That(t, len(listing(t, s, alias, false)) == 1 && len(listing(t, s, real, false)) == 1, "symlink alias grouped by target")
}

func TestListByIDsAcrossProjects(t *testing.T) {
	ctx := t.Context()
	s := &Store{format: testFormat, db: sql.OpenDB(indexConnector(":memory:"))}
	s.rd = s.db
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { s.Close() })
	require.NoError(t, s.initialize(ctx, "", true))
	a := observe(t, s, "a", native("a", "first", "/agent"))
	b := observe(t, s, "b", native("b", "second", "/mogu"))
	hidden := observe(t, s, "a", native("a", "private", "/other"))
	observe(t, s, "a", native("a", "unrelated", "/agent"))
	require.NoError(t, s.Hide(ctx, hidden.ID, true))
	rows, err := s.ListByIDs(ctx, []string{a.ID, b.ID, a.ID, hidden.ID, "absent"})
	require.That(t, err == nil && len(rows) == 2, rows, err)
	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	require.That(t, got[a.ID] && got[b.ID], rows)
}

func TestPageMembersMatchesOrderedLookups(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	a := observe(t, s, "one", native("z", "last", "/cwd"))
	b := observe(t, s, "two", native("b", "only", "/cwd"))
	observe(t, s, "three", native("x", "excluded", "/other"))
	observe(t, s, "alias", native("z", "last", "/cwd"))
	page := make([]Logical, 2000)
	page[0], page[1], page[2] = a, b, a
	for i := 3; i < len(page); i++ {
		page[i].ID = fmt.Sprintf("missing-%d", i)
	}
	got, err := s.PageMembers(ctx, page)
	require.NoError(t, err)
	require.That(t, len(got) == 2, "returned an unrelated session")
	for _, id := range []string{a.ID, b.ID} {
		want, err := s.CurrentMember(ctx, id)
		require.NoError(t, err)
		require.That(t, reflect.DeepEqual(want, got[id]), "page changed the member")
	}
}
