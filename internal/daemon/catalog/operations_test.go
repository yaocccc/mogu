package catalog

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func submitted(t *testing.T, s *Store, name string) Operation {
	t.Helper()
	l := observe(t, s, "test", native("test", name, "/test"))
	l, e := s.SelectRoute(t.Context(), l.ID, "route", "high", 0)
	require.NoError(t, e)
	return Operation{ID: name, LogicalID: l.ID, Kind: "submit", Route: l.SelectedRoute, Thinking: l.Thinking, Intent: "next", Version: l.SelectionVersion}
}

func requireOneGrant(t *testing.T, a, b, conflict error) {
	t.Helper()
	require.That(t, a == nil && errors.Is(b, conflict) || b == nil && errors.Is(a, conflict), a, b)
}

func TestMultiBackendSelectionCAS(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "private")
	a := testStore(t, dir)
	b := testStore(t, dir)
	l := observe(t, a, "test", native("test", "a", "/test"))
	before := l
	invalid, err := a.SelectRoute(ctx, l.ID, "", "", 0)
	require.That(t, errors.Is(err, ErrConflict) && invalid == (Logical{}), invalid, err)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i, s := range []*Store{a, b} {
		wg.Go(func() { _, e := s.SelectRoute(ctx, l.ID, []string{"route-a", "route-b"}[i], "", 0); errs <- e })
	}
	wg.Wait()
	close(errs)
	requireOneGrant(t, <-errs, <-errs, ErrSelectionConflict)
	for i := uint64(1); i <= 99; i++ {
		_, e := a.SelectRoute(ctx, l.ID, "route-c", "high", i)
		require.NoError(t, e)
	}
	after, e := a.Get(ctx, l.ID)
	require.That(t, e == nil && after.HistorySeq == before.HistorySeq && after.SelectionVersion == 100 && after.Activity == before.Activity, after, e)
	for table, want := range map[string]int{"operations": 0, "transfers": 0, "segments": 0, "native_sessions": 1} {
		var count int
		e := a.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count)
		require.That(t, e == nil && count == want, table, count, e)
	}
}

func TestMultiBackendOperationReplay(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "private")
	a := testStore(t, dir)
	b := testStore(t, dir)
	op := submitted(t, a, "first")
	body := []byte("private test payload must never appear in the index or a journal")
	var wg sync.WaitGroup
	type result struct {
		fresh bool
		e     error
	}
	ch := make(chan result, 12)
	for i := range 12 {
		wg.Go(func() { _, fresh, e := ([]*Store{a, b})[i%2].RegisterOperation(ctx, op, body); ch <- result{fresh, e} })
	}
	wg.Wait()
	close(ch)
	n := 0
	for r := range ch {
		require.That(t, r.e == nil, r.e)
		if r.fresh {
			n++
		}
	}
	require.That(t, n == 1, n)
	second := op
	second.ID = "second"
	_, fresh, e := b.RegisterOperation(ctx, second, body)
	require.That(t, e == nil && fresh, fresh, e)
	_, e = b.SelectRoute(ctx, op.LogicalID, "other", "", 1)
	require.NoError(t, e)
	got, fresh, e := a.RegisterOperation(ctx, op, body)
	require.That(t, !fresh && e == nil && got.State == "registered", got, fresh, e)
	replay := op
	replay.Thinking = "low" // The shared choice changed after registration.
	got, e = a.LookupSubmission(ctx, replay, body)
	require.That(t, e == nil && got.Thinking == op.Thinking, got, e)
	replay.LocalRoute = true
	_, e = a.LookupSubmission(ctx, replay, body)
	require.That(t, errors.Is(e, ErrConflict), "accepted a different local choice", e)
	_, e = a.LookupSubmission(ctx, op, []byte("different"))
	require.That(t, errors.Is(e, ErrConflict), "accepted a different body", e)
	_, _, e = a.RegisterOperation(ctx, op, []byte("different"))
	require.That(t, errors.Is(e, ErrConflict), e)
	wrong := op
	wrong.LogicalID = "other"
	_, e = a.LookupSubmission(ctx, wrong, body)
	require.That(t, errors.Is(e, ErrConflict), "accepted a different session", e)
	_, _, e = a.RegisterOperation(ctx, wrong, body)
	require.That(t, errors.Is(e, ErrConflict), e)
	wrong = op
	wrong.ID = "third"
	_, e = a.LookupSubmission(ctx, wrong, body)
	require.That(t, errors.Is(e, sql.ErrNoRows), "lookup should not register a new operation", e)
	_, _, e = a.RegisterOperation(ctx, wrong, body)
	require.That(t, errors.Is(e, ErrSelectionConflict), e)
	_, e = b.Operation(ctx, wrong.ID)
	require.That(t, errors.Is(e, sql.ErrNoRows), e)
	var sum []byte
	e = a.db.QueryRow(`SELECT request_digest FROM operations WHERE operation_id=?`, op.ID).Scan(&sum)
	require.That(t, e == nil && bytes.Equal(sum, a.Digest(body)), "not a keyed digest", e)
	files, e := filepath.Glob(filepath.Join(dir, "sessions", "*"))
	require.NoError(t, e)
	for _, p := range files {
		data, e := os.ReadFile(p)
		require.That(t, e == nil && !bytes.Contains(data, body), "private payload in persistent state", e)
	}
}

func TestMultiBackendQueuedDispatchFence(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	active := submitted(t, s, "active")
	active.Intent = "steer"
	next := active
	next.ID, next.Intent, next.State = "later", "next", "queued"
	for _, op := range []Operation{active, next} {
		_, fresh, err := s.RegisterOperation(ctx, op, []byte("private"))
		require.That(t, err == nil && fresh, fresh, err)
	}
	_, err := s.AdvanceOperation(ctx, active.ID, "registered", "cancelled", "", "")
	require.That(t, errors.Is(err, ErrConflict), "steer is not a cancellable Mogu next", err)
	for _, transition := range [][2]string{{"registered", "send_attempting"}, {"send_attempting", "unknown"}, {"unknown", "accepted"}} {
		advanceTestOperation(t, s, active.ID, transition[0], transition[1], "")
		if transition[1] != "send_attempting" {
			_, err := s.AdvanceOperation(ctx, next.ID, "queued", "send_attempting", "", "")
			require.That(t, errors.Is(err, ErrUnresolved), "unresolved predecessor allowed dispatch", err)
		}
	}
	_, err = s.AdvanceOperation(ctx, active.ID, "accepted", "acknowledged", "fake-receipt", "")
	require.That(t, errors.Is(err, ErrConflict), "acknowledge must not invent native evidence", err)
	advanceTestOperation(t, s, active.ID, "accepted", "acknowledged", "")
	pending, err := s.Operation(ctx, next.ID)
	require.That(t, err == nil && pending.State == "queued", "acknowledgement must not run a successor", pending, err)
}

func TestMultiBackendOperationCancelCAS(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	a := testStore(t, dir)
	b := testStore(t, dir)
	op := submitted(t, a, "queued")
	op.State = "queued"
	_, _, e := a.RegisterOperation(ctx, op, []byte("message"))
	require.NoError(t, e)
	ch := make(chan error, 2)
	go func() { _, e := a.AdvanceOperation(ctx, op.ID, "queued", "cancelled", "", ""); ch <- e }()
	go func() { _, e := b.AdvanceOperation(ctx, op.ID, "queued", "send_attempting", "", ""); ch <- e }()
	requireOneGrant(t, <-ch, <-ch, ErrConflict)
	saved, e := a.Operation(ctx, op.ID)
	require.NoError(t, e)
	for _, to := range []string{"queued", "cancelled", "send_attempting"} {
		_, e := a.AdvanceOperation(ctx, op.ID, saved.State, to, "", "")
		require.That(t, errors.Is(e, ErrConflict), saved, to, e)
	}
}
