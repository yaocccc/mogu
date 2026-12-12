package catalog

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestMultiBackendSubmitRecovery(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "private")
	s := testStore(t, dir)
	base := submitted(t, s, "task")
	dispatch := func(op Operation, from, to, receipt string) {
		t.Helper()
		if _, err := s.AdvanceOperation(ctx, op.ID, from, to, receipt, ""); err != nil {
			t.Fatal(err)
		}
	}
	ops := make(map[string]Operation)
	for _, stage := range []string{"registered", "queued", "send_attempting", "accepted", "completed", "cancelled", "failed"} {
		op := base
		op.ID = stage
		ops[stage] = op
		if _, fresh, err := s.RegisterOperation(ctx, op, []byte("private")); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		switch stage {
		case "queued", "cancelled", "failed":
			dispatch(op, "registered", stage, "")
		case "send_attempting", "accepted", "completed":
			dispatch(op, "registered", "send_attempting", "")
			if stage != "send_attempting" {
				dispatch(op, "send_attempting", "accepted", "turn-"+stage)
			}
			if stage == "completed" {
				dispatch(op, "accepted", "completed", "")
			}
		}
	}
	// Simulate loss of the local accept commit *after* the native side accepted.
	if _, err := s.db.Exec(`CREATE TEMP TRIGGER fail_accept BEFORE UPDATE ON operations WHEN NEW.operation_id='send_attempting' AND NEW.stage='accepted' BEGIN SELECT RAISE(ABORT,'simulated index write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdvanceOperation(ctx, "send_attempting", "send_attempting", "accepted", "native-ack", ""); err == nil {
		t.Fatal("fault did not reach the accept commit")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	for range 2 {
		if err := s.RecoverOperations(ctx); err != nil {
			t.Fatal(err)
		}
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
		if err != nil || fresh || got.State != want {
			t.Fatal(orig, got, fresh, err)
		}
		if orig == "accepted" && (got.Receipt != "turn-accepted" || got.Reason != "terminal_unknown") {
			t.Fatal(got)
		}
	}
	pending, err := s.PendingOperations(ctx, base.LogicalID)
	if err != nil || len(pending) != 2 || pending[0].ID != "send_attempting" || pending[1].ID != "accepted" {
		t.Fatal(pending, err)
	}
	another := base
	another.ID = "new-id"
	if _, _, err := s.RegisterOperation(ctx, another, []byte("private")); !errors.Is(err, ErrUnresolved) {
		t.Fatal("unknown should block new writes", err)
	}
	if _, err := s.Operation(ctx, another.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	// A different logical conversation can still submit while this one is gated.
	unrelated := submitted(t, s, "other")
	if _, fresh, err := s.RegisterOperation(ctx, unrelated, []byte("private")); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	dispatch(ops["accepted"], "accepted", "completed", "")
	old, err := s.AdvanceOperation(ctx, "send_attempting", "unknown", "acknowledged", "", "")
	if err != nil || old.Reason != "daemon_restarted" || old.Receipt != "" {
		t.Fatal(old, err)
	}
	if _, err := s.AdvanceOperation(ctx, old.ID, "acknowledged", "send_attempting", "", ""); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, fresh, err := s.RegisterOperation(ctx, ops["send_attempting"], []byte("private")); err != nil || fresh {
		t.Fatal(fresh, err)
	}
	if _, fresh, err := s.RegisterOperation(ctx, another, []byte("private")); !errors.Is(err, ErrUnresolved) || fresh {
		t.Fatal("acknowledging business uncertainty certified the tail", fresh, err)
	}
}

func TestMultiBackendOperationCreateLookup(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	m := native("ns", "id", "/test")
	intent := Intent{OperationID: "creation-id", Instance: "instance", Namespace: m.Key.Namespace, Kind: m.Key.Kind, CWD: m.CWD, Reserved: &m.Key}
	decision, err := s.BeginCreate(ctx, intent)
	if err != nil || !decision.Dispatch {
		t.Fatal(decision, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	if err := s.RecoverOperations(ctx); err != nil {
		t.Fatal(err)
	}
	op, err := s.Operation(ctx, intent.OperationID)
	if err != nil || op.Kind != "create" || op.State != "creating" || op.LogicalID != decision.ID {
		t.Fatal(op, err)
	}
	if _, err := s.AdvanceOperation(ctx, op.ID, "creating", "acknowledged", "", ""); !errors.Is(err, ErrConflict) {
		t.Fatal("ordinary submit CAS bypassed create fence", err)
	}
	if err := s.MarkCreateUnknown(ctx, op.ID); err != nil {
		t.Fatal(err)
	}
	if observed, changed, err := s.Observe(ctx, intent.Instance, m); err != nil || changed || observed.ID != "" {
		t.Fatal("create fence released", observed.ID, changed, err)
	}
	if _, err := s.CommitCreate(ctx, intent.OperationID, intent.Instance, m); err != nil {
		t.Fatal(err)
	}
	op, err = s.Operation(ctx, op.ID)
	if err != nil || op.State != "bound" || op.LogicalID != decision.ID {
		t.Fatal(op, err)
	}
	// Kind is an independent domain even when ID and digest bytes match.
	sub := submitted(t, s, "collision")
	intent.OperationID = sub.ID
	raw, e := json.Marshal(intent)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, err := s.RegisterOperation(ctx, sub, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginCreate(ctx, intent); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	sub.ID = op.ID
	if _, _, err := s.RegisterOperation(ctx, sub, raw); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestMultiBackendFrozenQueueAndReceipt(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	op := submitted(t, s, "one")
	op.State = "queued"
	if _, _, err := s.RegisterOperation(ctx, op, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectRoute(ctx, op.LogicalID, "later", "", 1); err != nil {
		t.Fatal(err)
	}
	dispatched, err := s.AdvanceOperation(ctx, op.ID, "queued", "send_attempting", "", "")
	if err != nil || dispatched.Route != op.Route || dispatched.Thinking != op.Thinking || dispatched.Version != op.Version {
		t.Fatal(dispatched, err)
	}
	if _, err := s.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "{\"nativePayload\":true}", ""); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "turn:1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdvanceOperation(ctx, op.ID, "accepted", "completed", "wrong-id", ""); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.AdvanceOperation(ctx, op.ID, "accepted", "acknowledged", "", ""); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	// Live loss of the terminal event is reconcilable without restarting the daemon.
	if pending, err := s.AdvanceOperation(ctx, op.ID, "accepted", "accepted", "", "terminal_unknown"); err != nil || pending.Receipt != "turn:1" {
		t.Fatal(pending, err)
	}
	finished, err := s.AdvanceOperation(ctx, op.ID, "accepted", "completed", "", "")
	if err != nil || finished.Receipt != "turn:1" {
		t.Fatal(finished, err)
	}
	logical, err := s.Get(ctx, op.LogicalID)
	if err != nil || logical.SelectedRoute != "later" || logical.Thinking != "" || logical.SelectionVersion != 2 {
		t.Fatal(logical, err)
	}
	// Equal low-entropy submissions in independent installations cannot be compared.
	other := testStore(t, "")
	if bytes.Equal(s.Digest([]byte("Y")), other.Digest([]byte("Y"))) {
		t.Fatal("shared installation key")
	}
}
