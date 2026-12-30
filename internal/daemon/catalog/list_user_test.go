package catalog

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestListByLastUserPages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	// The latest user input is in the least recently active session. Neither
	// activity nor completion order should break a tie between known sends.
	_, err := s.db.ExecContext(ctx, `WITH seed(id,cwd,project,activity) AS (VALUES
		('a','/work','/proj',1),('b','/proj','',2),('c','/proj','',3),
		('d','/proj','',9),('e','/proj','',10),('f','/proj','',10),('x','/other','',11))
		INSERT INTO sessions(logical_id,raw_cwd,cwd,project_cwd,state,created,activity,native_key,driver,namespace,native_id,discriminator,instance,availability)
		SELECT id,cwd,cwd,project,'visible',0,activity,id,'test','seed',id,'','inst','available' FROM seed`)
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `INSERT INTO operations(operation_id,logical_id,kind,stage,dispatched_at,created,updated,request_digest) VALUES
		('old','a','submit:next','completed',10,1,99,zeroblob(32)),
		('new','a','submit:steer','accepted',40,2,41,zeroblob(32)),
		('b','b','submit:next','accepted',20,3,21,zeroblob(32)),
		('c','c','submit:next','completed',20,4,80,zeroblob(32)),
		('late','c','submit:steer','send_attempting',30,5,31,zeroblob(32)),
		('missing','d','submit:next','completed',NULL,60,61,zeroblob(32)),
		('unknown','e','submit:next','unknown',70,7,71,zeroblob(32)),
		('x','x','submit:next','accepted',50,6,51,zeroblob(32))`)
	require.NoError(t, err)
	f, err := NewListFilter("", "/proj", false)
	require.NoError(t, err)
	byUser := f
	byUser.ByLastUser = true
	page := func(filter ListFilter, cursor string) ListPage {
		t.Helper()
		p, err := s.ListFilteredPage(ctx, filter, 2, cursor)
		require.NoError(t, err)
		require.That(t, p.Total == 6 && len(p.Rows) == 2, p)
		for _, row := range p.Rows {
			require.That(t, row.Native.Key.ID == row.ID && row.Native.Instance == "inst", row)
		}
		return p
	}
	stale := func(filter ListFilter, cursor string) {
		t.Helper()
		_, err := s.ListFilteredPage(ctx, filter, 2, cursor)
		require.That(t, errors.Is(err, ErrListChanged), err)
	}
	first := page(byUser, "")
	require.That(t, first.Rows[0].ID == "a" && first.Rows[1].ID == "b" && first.Next != "", first)
	require.That(t, first.Rows[0].LastUserAt == 40 && first.Rows[1].LastUserAt == 20, first)
	normal := page(f, "")
	require.That(t, normal.Rows[0].ID == "e" && normal.Rows[1].ID == "f", normal)
	stale(f, first.Next)
	stale(byUser, normal.Next)
	stale(ListFilter{ByLastUser: true}, first.Next)

	// The older turn finishes last. No new input, so the cursor remains valid.
	_, err = s.AdvanceOperation(ctx, "new", "accepted", "completed", "", "")
	require.NoError(t, err)
	_, err = s.AdvanceOperation(ctx, "b", "accepted", "completed", "", "")
	require.NoError(t, err)
	second := page(byUser, first.Next)
	require.That(t, second.Rows[0].ID == "c" && second.Rows[0].LastUserAt == 20 && second.Rows[1].ID == "e" && second.Next != "", second)
	third := page(byUser, second.Next)
	require.That(t, third.Rows[0].ID == "f" && third.Rows[1].ID == "d" && third.Next == "", third)
	require.That(t, second.Rows[1].LastUserAt == 0 && third.Rows[1].LastUserAt == 0, second, third)

	// A late acceptance crosses the page boundary without changing either
	// the global latest dispatch or session activity. No reply is needed.
	_, err = s.AdvanceOperation(ctx, "late", "send_attempting", "accepted", "", "")
	require.NoError(t, err)
	stale(byUser, first.Next)
	fresh := page(byUser, "")
	require.That(t, fresh.Rows[1].ID == "c" && fresh.Rows[1].LastUserAt == 30, fresh)
	v, err := s.GetSession(ctx, "c")
	require.That(t, err == nil && v.LastUserAt == 30 && v.Activity == 3, v, err)
	continued := page(f, normal.Next)
	require.That(t, continued.Rows[0].ID == "d" && continued.Rows[1].ID == "c" && continued.Rows[1].LastUserAt == 0, continued)
}

func TestLastUserConfirmedDispatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	for _, tc := range []struct {
		stage, reason string
		want          int64
	}{
		{"accepted", "", 42}, {"accepted", "terminal_unknown", 42}, {"completed", "", 42},
		{"failed", "turn_failed", 42}, {"failed", "interrupted", 42},
		{"acknowledged", "terminal_unknown", 42}, {"acknowledged", "writer_closed", 0},
		{"unknown", "delivery_unknown", 0}, {"failed", "not_accepted", 0},
		{"not_delivered", "turn_failed", 0}, {"send_attempting", "", 0},
	} {
		id := tc.stage + ":" + tc.reason
		v := observe(t, s, "inst", native("seed", id, "/proj"))
		_, err := s.db.ExecContext(ctx, `INSERT INTO operations(operation_id,logical_id,kind,stage,error_category,dispatched_at,created,updated,request_digest)
			VALUES(?,?,'submit:next',?,?,42,1,99,zeroblob(32))`, id, v.ID, tc.stage, tc.reason)
		require.NoError(t, err)
		got, err := s.GetSession(ctx, v.ID)
		require.That(t, err == nil && got.LastUserAt == tc.want, id, got.LastUserAt, err)
	}
}
