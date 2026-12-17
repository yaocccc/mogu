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

func TestMultiBackendSelectionCAS(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "private")
	a := testStore(t, dir)
	b := testStore(t, dir)
	l := observe(t, a, "test", native("test", "a", "/test"))
	before := l
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i, s := range []*Store{a, b} {
		wg.Go(func() { _, e := s.SelectRoute(ctx, l.ID, []string{"route-a", "route-b"}[i], "", 0); errs <- e })
	}
	wg.Wait()
	close(errs)
	wins, conflicts := 0, 0
	for e := range errs {
		switch {
		case e == nil:
			wins++
		case errors.Is(e, ErrSelectionConflict):
			conflicts++
		default:
			t.Fatal(e)
		}
	}
	require.That(t, wins == 1 && conflicts == 1, wins, conflicts)
	for i := uint64(1); i <= 99; i++ {
		if _, e := a.SelectRoute(ctx, l.ID, "route-c", "high", i); e != nil {
			t.Fatal(e)
		}
	}
	after, e := a.Get(ctx, l.ID)
	require.That(t, e == nil && after.HistorySeq == before.HistorySeq && after.SelectionVersion == 100 && after.Activity == before.Activity, after, e)
	for table, want := range map[string]int{"operations": 0, "transfers": 0, "segments": 0, "native_sessions": 1} {
		var count int
		if e := a.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); e != nil || count != want {
			t.Fatal(table, count, e)
		}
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
	if _, fresh, e := b.RegisterOperation(ctx, second, body); e != nil || !fresh {
		t.Fatal(fresh, e)
	}
	if _, e := b.SelectRoute(ctx, op.LogicalID, "other", "", 1); e != nil {
		t.Fatal(e)
	}
	if got, fresh, e := a.RegisterOperation(ctx, op, body); fresh || e != nil || got.State != "registered" {
		t.Fatal(got, fresh, e)
	}
	replay := op
	replay.Thinking = "low" // The shared choice changed after registration.
	if got, err := a.LookupSubmission(ctx, replay, body); err != nil || got.Thinking != op.Thinking {
		t.Fatal(got, err)
	}
	replay.LocalRoute = true
	if _, err := a.LookupSubmission(ctx, replay, body); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted a different local choice", err)
	}
	if _, err := a.LookupSubmission(ctx, op, []byte("different")); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted a different body", err)
	}
	if _, _, e := a.RegisterOperation(ctx, op, []byte("different")); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	wrong := op
	wrong.LogicalID = "other"
	if _, err := a.LookupSubmission(ctx, wrong, body); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted a different session", err)
	}
	if _, _, e := a.RegisterOperation(ctx, wrong, body); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	wrong = op
	wrong.ID = "third"
	if _, err := a.LookupSubmission(ctx, wrong, body); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("lookup should not register a new operation", err)
	}
	if _, _, e := a.RegisterOperation(ctx, wrong, body); !errors.Is(e, ErrSelectionConflict) {
		t.Fatal(e)
	}
	if _, e := b.Operation(ctx, wrong.ID); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	var sum []byte
	if e := a.db.QueryRow(`SELECT request_digest FROM operations WHERE operation_id=?`, op.ID).Scan(&sum); e != nil || !bytes.Equal(sum, a.Digest(body)) {
		t.Fatal("not a keyed digest", e)
	}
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
		if _, fresh, err := s.RegisterOperation(ctx, op, []byte("private")); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
	}
	if _, err := s.AdvanceOperation(ctx, active.ID, "registered", "cancelled", "", ""); !errors.Is(err, ErrConflict) {
		t.Fatal("steer is not a cancellable Mogu next", err)
	}
	for _, transition := range [][2]string{{"registered", "send_attempting"}, {"send_attempting", "unknown"}, {"unknown", "accepted"}} {
		if _, err := s.AdvanceOperation(ctx, active.ID, transition[0], transition[1], "", ""); err != nil {
			t.Fatal(err)
		}
		if transition[1] != "send_attempting" {
			if _, err := s.AdvanceOperation(ctx, next.ID, "queued", "send_attempting", "", ""); !errors.Is(err, ErrUnresolved) {
				t.Fatal("unresolved predecessor allowed dispatch", err)
			}
		}
	}
	if _, err := s.AdvanceOperation(ctx, active.ID, "accepted", "acknowledged", "fake-receipt", ""); !errors.Is(err, ErrConflict) {
		t.Fatal("acknowledge must not invent native evidence", err)
	}
	if _, err := s.AdvanceOperation(ctx, active.ID, "accepted", "acknowledged", "", ""); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.Operation(ctx, next.ID); err != nil || pending.State != "queued" {
		t.Fatal("acknowledgement must not run a successor", pending, err)
	}
}

func TestMultiBackendOperationCancelCAS(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	a := testStore(t, dir)
	b := testStore(t, dir)
	op := submitted(t, a, "queued")
	op.State = "queued"
	if _, _, e := a.RegisterOperation(ctx, op, []byte("message")); e != nil {
		t.Fatal(e)
	}
	ch := make(chan error, 2)
	go func() { _, e := a.AdvanceOperation(ctx, op.ID, "queued", "cancelled", "", ""); ch <- e }()
	go func() { _, e := b.AdvanceOperation(ctx, op.ID, "queued", "send_attempting", "", ""); ch <- e }()
	e1, e2 := <-ch, <-ch
	require.That(t, ((e1 == nil && errors.Is(e2, ErrConflict)) || (e2 == nil && errors.Is(e1, ErrConflict))), e1, e2)
	saved, e := a.Operation(ctx, op.ID)
	require.NoError(t, e)
	for _, to := range []string{"queued", "cancelled", "send_attempting"} {
		if _, e := a.AdvanceOperation(ctx, op.ID, saved.State, to, "", ""); !errors.Is(e, ErrConflict) {
			t.Fatal(saved, to, e)
		}
	}
}
