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
	return Operation{ID: name, LogicalID: l.ID, Kind: "submit", Route: "route", Thinking: "high", Intent: "next"}
}

func requireOneGrant(t *testing.T, a, b, conflict error) {
	t.Helper()
	require.That(t, a == nil && errors.Is(b, conflict) || b == nil && errors.Is(a, conflict), a, b)
}

// The same delivery ledger survives the removal of native queue submission.
// A previously dispatched operation still fences new input after a restart.
func TestRetiredIntentDeliveryFence(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	op := submitted(t, s, "prior")
	op.Intent = "followUp"
	_, _, err := s.RegisterOperation(ctx, op, []byte("retired"))
	require.That(t, errors.Is(err, ErrConflict), err)
	op.Intent = "next"
	_, _, err = s.RegisterOperation(ctx, op, []byte("prior"))
	require.NoError(t, err)
	require.NoError(t, s.write(ctx, func(tx *writeTx) error {
		tx.exec(`UPDATE operations SET kind='submit:followUp',stage='send_attempting' WHERE operation_id=?`, op.ID)
		return tx.err
	}))
	require.NoError(t, s.RecoverOperations(ctx))
	pending, err := s.PendingOperations(ctx, op.LogicalID)
	require.That(t, err == nil && len(pending) == 1 && pending[0].ID == op.ID &&
		pending[0].Intent == "followUp" && pending[0].State == "unknown", pending, err)
	op.ID = "other"
	_, _, err = s.RegisterOperation(ctx, op, []byte("other"))
	require.That(t, errors.Is(err, ErrUnresolved), err)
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
	second.ID, second.Route, second.Thinking = "second", "another", ""
	_, fresh, e := b.RegisterOperation(ctx, second, body)
	require.That(t, e == nil && fresh, fresh, e)
	got, fresh, e := a.RegisterOperation(ctx, op, body)
	require.That(t, !fresh && e == nil && got.State == "registered" && got.Route == op.Route && got.Thinking == op.Thinking, got, fresh, e)
	replay, e := b.LookupSubmission(ctx, op, body)
	require.That(t, e == nil && replay == got, replay, e)

	conflict := func(wrong Operation, fingerprint []byte) {
		t.Helper()
		_, err := a.LookupSubmission(ctx, wrong, fingerprint)
		require.That(t, errors.Is(err, ErrConflict), "lookup", wrong, err)
		_, fresh, err := b.RegisterOperation(ctx, wrong, fingerprint)
		require.That(t, !fresh && errors.Is(err, ErrConflict), "registration", wrong, err)
	}
	conflict(op, []byte("different fingerprint"))
	wrong := op
	wrong.Thinking = "low"
	conflict(wrong, body)
	wrong.Thinking = ""
	conflict(wrong, body)
	wrong = op
	wrong.Route = "another"
	conflict(wrong, body)
	wrong = op
	wrong.Intent = "steer"
	conflict(wrong, body)
	wrong = op
	wrong.LogicalID = "other"
	conflict(wrong, body)
	wrong = op
	wrong.ID = "third"
	_, e = a.LookupSubmission(ctx, wrong, body)
	require.That(t, errors.Is(e, sql.ErrNoRows), "lookup should not register a new operation", e)
	wrong.Route = ""
	_, _, e = a.RegisterOperation(ctx, wrong, body)
	require.That(t, errors.Is(e, ErrConflict), "accepted an empty route", e)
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
