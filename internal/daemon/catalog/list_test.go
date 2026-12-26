package catalog

import (
	"database/sql"
	"errors"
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
	// Seed a long list deterministically, without any native execution or timestamp ties.
	_, err := ParseListWindow(2000, "")
	require.NoError(t, err)
	_, err = ParseListWindow(2001, "")
	require.That(t, errors.Is(err, ErrListCursor), err)
	pageSize := 250
	if os.Getenv("MOGU_STRESS") == "1" {
		pageSize = 2000
	}
	seedCount := pageSize + 1
	_, err = s.db.ExecContext(ctx, fmt.Sprintf(`WITH RECURSIVE n(x) AS(VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<%d) INSERT INTO sessions(logical_id,raw_cwd,cwd,state,created,activity,native_key,driver,namespace,native_id,discriminator,instance,availability) SELECT printf('row%%d',x),'/proj','/proj','visible',0,x,printf('seed%%d',x),'test','seed',printf('%%d',x),'','inst','available' FROM n`, seedCount))
	require.NoError(t, err)
	tail := observe(t, s, "inst", native("n", "early", "/elsewhere"))
	pg, err := s.ListPage(ctx, "", false, 200, "")
	require.That(t, err == nil && len(pg.Rows) == 200 && pg.Rows[0].ID == fmt.Sprintf("row%d", seedCount), len(pg.Rows), err)
	pg, err = s.ListPage(ctx, "", false, pageSize, "")
	require.That(t, err == nil && len(pg.Rows) == pageSize && pg.Rows[pageSize-1].ID == "row2" && pg.Next != "", len(pg.Rows), err)
	pg, err = s.ListPage(ctx, "", false, pageSize, pg.Next)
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
	t.Parallel()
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
	t.Parallel()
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
	got, err := s.NativeRefs(ctx, page)
	require.NoError(t, err)
	require.That(t, len(got) == 2, "returned an unrelated session")
	for _, id := range []string{a.ID, b.ID} {
		want, err := s.NativeRef(ctx, id)
		require.NoError(t, err)
		require.That(t, want.Present() && reflect.DeepEqual(want, got[id]), "page changed the native reference")
	}
	require.That(t, !got["missing-3"].Present(), "missing session reported present")
}

func TestGetSessionAndOptionalNativeRef(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")

	// Nonexistent logical ID returns sql.ErrNoRows from GetSession and zero NativeRef.
	_, err := s.GetSession(ctx, "absent")
	require.That(t, errors.Is(err, sql.ErrNoRows), err)
	absentRef, err := s.NativeRef(ctx, "absent")
	require.That(t, err == nil && !absentRef.Present(), absentRef, err)

	// An unbound creating draft exists in sessions with !Native.Present().
	created, err := s.BeginCreate(ctx, Intent{OperationID: "op-draft", Instance: "inst", Kind: "test", Namespace: "ns", CWD: "/work"})
	require.NoError(t, err)
	draftSess, err := s.GetSession(ctx, created.ID)
	require.That(t, err == nil && draftSess.ID == created.ID && !draftSess.Native.Present(), draftSess, err)
	draftRef, err := s.NativeRef(ctx, created.ID)
	require.That(t, err == nil && !draftRef.Present(), draftRef, err)

	// Once bound, GetSession and NativeRef return the exact single native reference.
	meta := native("ns", "bound-1", "/work")
	bound, err := s.CommitCreate(ctx, "op-draft", "inst", meta)
	require.NoError(t, err)
	sess, err := s.GetSession(ctx, bound.ID)
	require.That(t, err == nil && sess.ID == bound.ID && sess.Native.Present() && sess.Native.Instance == "inst" && sess.Native.Key == meta.Key && sess.Native.Availability == "available", sess, err)
	ref, err := s.NativeRef(ctx, bound.ID)
	require.That(t, err == nil && ref == sess.Native, ref, sess.Native, err)
}

func TestLogicalMatchesCWD(t *testing.T) {
	t.Parallel()
	abs := Logical{RawCWD: "/work/./repo", CWD: "/work/repo"}
	require.That(t, abs.MatchesCWD("/work/./repo"))
	require.That(t, abs.MatchesCWD("/work/repo"))
	require.That(t, abs.MatchesCWD("/work/repo/"))
	require.That(t, !abs.MatchesCWD("/other"))
	require.That(t, !abs.MatchesCWD("relative"))
	require.That(t, !abs.MatchesCWD(""))

	rel := Logical{RawCWD: "relative/path", CWD: ""}
	require.That(t, rel.MatchesCWD("relative/path"))
	require.That(t, !rel.MatchesCWD("relative/other"))
	require.That(t, !rel.MatchesCWD("/relative/path"))

	empty := Logical{RawCWD: "", CWD: ""}
	require.That(t, empty.MatchesCWD(""))
	require.That(t, !empty.MatchesCWD("/work"))
}

func TestWalkFilteredSingleConnSourceAndDraft(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := &Store{format: testFormat, db: sql.OpenDB(indexConnector(":memory:"))}
	s.rd = s.db
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { s.Close() })
	require.NoError(t, s.initialize(ctx, "", true))
	a := observe(t, s, "one", native("z", "first", "/cwd"))
	b := observe(t, s, "two", native("b", "second", "/cwd"))
	// A visible session always has its native binding; drafts are not listed.
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(logical_id,raw_cwd,cwd,state,created,activity) VALUES('orphan','/cwd','/cwd','visible',0,1)`)
	require.That(t, err != nil, "visible session without a native binding")
	draft, err := s.BeginCreate(ctx, Intent{OperationID: "draft", Instance: "one", Kind: "test", Namespace: "z", CWD: "/cwd"})
	require.NoError(t, err)

	walk := func(f ListFilter) (seen []FilteredRow, hydrated map[string]Logical) {
		t.Helper()
		gen, err := s.WalkFiltered(ctx, f, 1, func(rows []FilteredRow) error {
			seen = append(seen, rows...)
			return nil
		}, func(load func([]string) (map[string]Logical, error)) error {
			var err error
			hydrated, err = load([]string{a.ID, draft.ID})
			return err
		})
		require.That(t, err == nil && gen > 0, gen, err)
		return
	}
	seen, hydrated := walk(ListFilter{})
	require.That(t, len(seen) == 2 && seen[0].Native.Present() && seen[1].Native.Present(), seen)
	require.That(t, hydrated[a.ID].ID == a.ID && hydrated[draft.ID].ID == draft.ID, hydrated)
	// A source matches its own rows and every row kept in its native store.
	seen, _ = walk(ListFilter{}.WithSource("alias", "test", "z"))
	require.That(t, len(seen) == 1 && seen[0].ID == a.ID, seen)
	seen, _ = walk(ListFilter{}.WithSource("two", "", ""))
	require.That(t, len(seen) == 1 && seen[0].ID == b.ID, seen)
}
