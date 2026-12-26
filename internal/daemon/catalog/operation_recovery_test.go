package catalog

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func advanceTestOperation(t *testing.T, s *Store, id, from, to, receipt string) {
	t.Helper()
	_, err := s.AdvanceOperation(t.Context(), id, from, to, receipt, "")
	require.NoError(t, err)
}

func recoverTestStore(t *testing.T, s *Store, path string) *Store {
	t.Helper()
	require.NoError(t, s.Close())
	s = testStore(t, path)
	require.NoError(t, s.RecoverOperations(t.Context()))
	return s
}

func TestMultiBackendSubmitRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "private")
	s := testStore(t, dir)
	base := submitted(t, s, "task")
	ops := make(map[string]Operation)
	for _, stage := range []string{"registered", "queued", "send_attempting", "accepted", "completed", "cancelled", "failed"} {
		op := base
		op.ID = stage
		ops[stage] = op
		_, fresh, err := s.RegisterOperation(ctx, op, []byte("private"))
		require.That(t, err == nil && fresh, fresh, err)
		switch stage {
		case "queued", "cancelled", "failed":
			advanceTestOperation(t, s, op.ID, "registered", stage, "")
		case "send_attempting", "accepted", "completed":
			advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
			if stage != "send_attempting" {
				advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "turn-"+stage)
			}
			if stage == "completed" {
				advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
			}
		}
	}
	// Simulate loss of the local accept commit *after* the native side accepted.
	_, err := s.db.Exec(`CREATE TEMP TRIGGER fail_accept BEFORE UPDATE ON operations WHEN NEW.operation_id='send_attempting' AND NEW.stage='accepted' BEGIN SELECT RAISE(ABORT,'simulated index write failure'); END`)
	require.NoError(t, err)
	failed, err := s.AdvanceOperation(ctx, "send_attempting", "send_attempting", "accepted", "native-ack", "")
	require.That(t, err != nil && failed == (Operation{}), "fault did not reach the accept commit", failed, err)
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	for range 2 {
		require.NoError(t, s.RecoverOperations(ctx))
	}
	for orig, op := range ops {
		got, fresh, err := s.RegisterOperation(ctx, op, []byte("private"))
		want := orig
		switch orig {
		case "registered", "queued":
			want = "interrupted_unsent"
		case "send_attempting":
			want = "unknown"
		}
		require.That(t, err == nil && !fresh && got.State == want, orig, got, fresh, err)
		require.That(t, orig != "accepted" || (got.Receipt == "turn-accepted" && got.Reason == "terminal_unknown"), got)
	}
	pending, err := s.PendingOperations(ctx, base.LogicalID)
	require.That(t, err == nil && len(pending) == 2 && pending[0].ID == "send_attempting" && pending[1].ID == "accepted", pending, err)
	another := base
	another.ID = "new-id"
	_, _, err = s.RegisterOperation(ctx, another, []byte("private"))
	require.That(t, errors.Is(err, ErrUnresolved), "unknown should block new writes", err)
	_, err = s.Operation(ctx, another.ID)
	require.That(t, errors.Is(err, sql.ErrNoRows), err)
	// A different logical conversation can still submit while this one is gated.
	unrelated := submitted(t, s, "other")
	_, fresh, err := s.RegisterOperation(ctx, unrelated, []byte("private"))
	require.That(t, err == nil && fresh, fresh, err)
	advanceTestOperation(t, s, ops["accepted"].ID, "accepted", "completed", "")
	old, err := s.AdvanceOperation(ctx, "send_attempting", "unknown", "acknowledged", "", "")
	require.That(t, err == nil && old.Reason == "daemon_restarted" && old.Receipt == "", old, err)
	_, err = s.AdvanceOperation(ctx, old.ID, "acknowledged", "send_attempting", "", "")
	require.That(t, errors.Is(err, ErrConflict), err)
	_, fresh, err = s.RegisterOperation(ctx, ops["send_attempting"], []byte("private"))
	require.That(t, err == nil && !fresh, fresh, err)
	_, fresh, err = s.RegisterOperation(ctx, another, []byte("private"))
	require.That(t, errors.Is(err, ErrUnresolved) && !fresh, "acknowledging business uncertainty certified the tail", fresh, err)
}

func TestMultiBackendOperationCreateLookup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	m := native("ns", "id", "/test")
	intent := Intent{OperationID: "creation-id", Instance: "instance", Namespace: m.Key.Namespace, Kind: m.Key.Kind, CWD: m.CWD, Reserved: &m.Key}
	decision, err := s.BeginCreate(ctx, intent)
	require.That(t, err == nil && decision.Dispatch, decision, err)
	s = recoverTestStore(t, s, dir)
	op, err := s.Operation(ctx, intent.OperationID)
	require.That(t, err == nil && op.Kind == "create" && op.State == "creating" && op.LogicalID == decision.ID, op, err)
	_, err = s.AdvanceOperation(ctx, op.ID, "creating", "acknowledged", "", "")
	require.That(t, errors.Is(err, ErrConflict), "ordinary submit CAS bypassed create fence", err)
	require.NoError(t, s.MarkCreateUnknown(ctx, op.ID))
	observed, changed, err := s.Observe(ctx, intent.Instance, m)
	require.That(t, err == nil && !changed && observed.ID == "", "create fence released", observed.ID, changed, err)
	_, err = s.CommitCreate(ctx, intent.OperationID, intent.Instance, m)
	require.NoError(t, err)
	op, err = s.Operation(ctx, op.ID)
	require.That(t, err == nil && op.State == "bound" && op.LogicalID == decision.ID, op, err)
	// Kind is an independent domain even when ID and digest bytes match.
	sub := submitted(t, s, "collision")
	intent.OperationID = sub.ID
	raw, e := json.Marshal(intent)
	require.NoError(t, e)
	_, _, err = s.RegisterOperation(ctx, sub, raw)
	require.NoError(t, err)
	_, err = s.BeginCreate(ctx, intent)
	require.That(t, errors.Is(err, ErrConflict), err)
	sub.ID = op.ID
	_, _, err = s.RegisterOperation(ctx, sub, raw)
	require.That(t, errors.Is(err, ErrConflict), err)
}

func TestMultiBackendFrozenQueueAndReceipt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	op := submitted(t, s, "one")
	op.State = "queued"
	_, _, err := s.RegisterOperation(ctx, op, []byte("a"))
	require.NoError(t, err)
	later := op
	later.ID, later.Route, later.Thinking = "two", "later", ""
	_, _, err = s.RegisterOperation(ctx, later, []byte("b"))
	require.NoError(t, err)
	dispatched, err := s.AdvanceOperation(ctx, op.ID, "queued", "send_attempting", "", "")
	require.That(t, err == nil && dispatched.Route == op.Route && dispatched.Thinking == op.Thinking, dispatched, err)
	_, err = s.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "{\"nativePayload\":true}", "")
	require.That(t, errors.Is(err, ErrConflict), err)
	advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "turn:1")
	_, err = s.AdvanceOperation(ctx, op.ID, "accepted", "completed", "wrong-id", "")
	require.That(t, errors.Is(err, ErrConflict), err)
	_, err = s.AdvanceOperation(ctx, op.ID, "accepted", "acknowledged", "", "")
	require.That(t, errors.Is(err, ErrConflict), err)
	// Live loss of the terminal event is reconcilable without restarting the daemon.
	pending, err := s.AdvanceOperation(ctx, op.ID, "accepted", "accepted", "", "terminal_unknown")
	require.That(t, err == nil && pending.Receipt == "turn:1", pending, err)
	finished, err := s.AdvanceOperation(ctx, op.ID, "accepted", "completed", "", "")
	require.That(t, err == nil && finished.Receipt == "turn:1", finished, err)
	queued, err := s.Operation(ctx, later.ID)
	require.That(t, err == nil && queued.State == "queued" && queued.Route == later.Route && queued.Thinking == "", queued, err)
	// Equal low-entropy submissions in independent installations cannot be compared.
	other := testStore(t, "")
	require.That(t, !bytes.Equal(s.Digest([]byte("Y")), other.Digest([]byte("Y"))), "shared installation key")
}
