package catalog

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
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

	// An unbound creating draft exists in logical_sessions with !Native.Present().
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

func TestWalkFilteredSingleConnAliasesAndMissingMember(t *testing.T) {
	ctx := t.Context()
	s := &Store{format: testFormat, db: sql.OpenDB(indexConnector(":memory:"))}
	s.rd = s.db
	s.db.SetMaxOpenConns(1)
	t.Cleanup(func() { s.Close() })
	require.NoError(t, s.initialize(ctx, "", true))
	a := observe(t, s, "one", native("z", "first", "/cwd"))
	observe(t, s, "alias", native("z", "first", "/cwd"))
	b := observe(t, s, "two", native("b", "second", "/cwd"))
	_, err := s.db.ExecContext(ctx, `INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,state,created,activity) VALUES('orphan','/cwd','/cwd','visible',0,1)`)
	require.NoError(t, err)

	var seen []FilteredRow
	var gotAliases []string
	var hydrated map[string]Logical
	gen, err := s.WalkFiltered(ctx, ListFilter{}, true, 1, func(rows []FilteredRow, aliases func(driver.NativeKey) ([]string, error)) error {
		for _, r := range rows {
			seen = append(seen, r)
			if r.ID == a.ID {
				var err error
				gotAliases, err = aliases(r.Native.Key)
				if err != nil {
					return err
				}
			}
		}
		return nil
	}, func(load func([]string) (map[string]Logical, error)) error {
		var err error
		hydrated, err = load([]string{a.ID, "orphan"})
		return err
	})
	require.NoError(t, err)
	require.That(t, gen > 0 && len(seen) == 3, gen, len(seen))
	require.That(t, reflect.DeepEqual(gotAliases, []string{"alias", "one"}), gotAliases)
	require.That(t, hydrated[a.ID].ID == a.ID && hydrated["orphan"].ID == "orphan", hydrated)
	byID := map[string]FilteredRow{}
	for _, r := range seen {
		byID[r.ID] = r
	}
	require.That(t, byID[a.ID].Native.Present() && byID[b.ID].Native.Present() && !byID["orphan"].Native.Present(), byID)
}

func TestWalkSourceDirectAliasAndDisabled(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, filepath.Join(t.TempDir(), "state"))
	a := observe(t, s, "one", native("ns1", "first", "/cwd"))
	observe(t, s, "alias", native("ns1", "first", "/cwd"))
	b := observe(t, s, "two", native("ns2", "second", "/cwd"))

	// Active direct match for "one" skips non-matching "two".
	var directIDs []string
	var hydrated map[string]Session
	_, err := s.WalkSource(ctx, ListFilter{}, "one", "test", "ns1", func(sr SourceRow, _ func(driver.NativeKey) ([]string, error)) error {
		require.That(t, sr.Direct, sr)
		directIDs = append(directIDs, sr.ID)
		return nil
	}, func(load func([]string) (map[string]Session, error)) error {
		var err error
		hydrated, err = load(directIDs)
		return err
	})
	require.NoError(t, err)
	require.That(t, reflect.DeepEqual(directIDs, []string{a.ID}), directIDs)
	require.That(t, hydrated[a.ID].Native.Instance == "one" && hydrated[a.ID].Native.Key.ID == "first", hydrated)

	// Alias match for "alias" returns Direct=false with populated NativeRef + aliases.
	var aliasRows []SourceRow
	var gotAliases []string
	_, err = s.WalkSource(ctx, ListFilter{}, "alias", "test", "ns1", func(sr SourceRow, aliases func(driver.NativeKey) ([]string, error)) error {
		aliasRows = append(aliasRows, sr)
		var err error
		gotAliases, err = aliases(sr.Native.Key)
		return err
	}, nil)
	require.NoError(t, err)
	require.That(t, len(aliasRows) == 1 && !aliasRows[0].Direct && aliasRows[0].ID == a.ID && aliasRows[0].Native.Instance == "one", aliasRows)
	require.That(t, reflect.DeepEqual(gotAliases, []string{"alias", "one"}), gotAliases)

	// Disabled/unknown source ("two" with empty kind/ns) still surfaces owned rows with Direct=false.
	var disabledIDs []string
	_, err = s.WalkSource(ctx, ListFilter{}, "two", "", "", func(sr SourceRow, _ func(driver.NativeKey) ([]string, error)) error {
		require.That(t, !sr.Direct && sr.Native.Instance == "two", sr)
		disabledIDs = append(disabledIDs, sr.ID)
		return nil
	}, nil)
	require.NoError(t, err)
	require.That(t, reflect.DeepEqual(disabledIDs, []string{b.ID}), disabledIDs)
}
