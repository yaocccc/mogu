package catalog

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
)

func TestMultiBackendClientCreateReservation(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	v := Intent{OperationID: "draft", Instance: "p", Kind: "pi", Namespace: "/test", CWD: "/project", ReservedPath: "dir/original.jsonl"}
	request := []byte("canonical client request")
	first, err := s.BeginClientCreate(ctx, v, request)
	if err != nil || !first.Dispatch {
		t.Fatal(first, err)
	}
	v.ReservedPath = "dir/different.jsonl"
	replay, err := s.BeginClientCreate(ctx, v, request)
	if err != nil || replay.Dispatch || replay.ID != first.ID {
		t.Fatal(replay, err)
	}
	if _, err := s.BeginClientCreate(ctx, v, []byte("different client request")); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{"dir/original.jsonl": true, "dir/different.jsonl": false} {
		if blocked, err := s.ReservedPathPending(ctx, v.Namespace, path); blocked != want || err != nil {
			t.Fatal(path, blocked, err)
		}
	}
	var reserveDigest, clientDigest []byte
	if err := s.db.QueryRow(`SELECT request_digest,client_digest FROM operations JOIN client_creates USING(operation_id) WHERE operation_id=?`, v.OperationID).Scan(&reserveDigest, &clientDigest); err != nil || bytes.Equal(reserveDigest, clientDigest) || !bytes.Equal(clientDigest, s.Digest(request)) {
		t.Fatal("incorrect digest domains", err)
	}
}

func TestMultiBackendClientCreateLostSetupResult(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	m := native("scope", "actual", "/project")
	i := Intent{OperationID: "setup", Instance: "primary", Kind: m.Key.Kind, Namespace: m.Key.Namespace, CWD: m.CWD}
	req := []byte("original")
	d, err := s.BeginClientCreate(ctx, i, req)
	if err != nil || !d.Dispatch {
		t.Fatal(d, err)
	}
	if _, err := s.CommitCreate(ctx, i.OperationID, i.Instance, m); err != nil {
		t.Fatal(err)
	}
	// Native creation was proven. Finishing initial route configuration was not.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	if err := s.RecoverOperations(ctx); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"create_unknown", "acknowledged"} {
		op, err := s.Operation(ctx, i.OperationID)
		if err != nil || op.State != state || op.LogicalID != d.ID {
			t.Fatal(op, err)
		}
		replay, err := s.BeginClientCreate(ctx, i, req)
		if err != nil || replay.ID != d.ID || replay.Dispatch || replay.ClientResult != "unconfirmed" {
			t.Fatal(replay, err)
		}
		if err := s.CheckTail(ctx, d.ID); !errors.Is(err, ErrUnresolved) {
			t.Fatal(err)
		}
		if _, err := s.AcknowledgeOperation(ctx, i.OperationID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinishClientCreate(ctx, i.OperationID, req, true); err == nil {
		t.Fatal("late completion overwrote crash uncertainty")
	}
}

func TestMultiBackendMigrateClientRecovery(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	i := Intent{OperationID: "v2-create", Instance: "instance", Kind: "pi", Namespace: "namespace", CWD: "/project", ReservedPath: "old.jsonl"}
	d, err := s.BeginCreate(ctx, i)
	if err != nil || !d.Dispatch {
		t.Fatal(d, err)
	}
	if err := s.MarkCreateUnknown(ctx, i.OperationID); err != nil {
		t.Fatal(err)
	}
	op := submitted(t, s, "old-ack")
	if _, _, err = s.RegisterOperation(ctx, op, []byte("input")); err != nil {
		t.Fatal(err)
	}
	// Rebuild exactly the prior schema. Its acknowledged row contains no tail proof.
	if _, err := s.db.Exec(dropListClock + `DROP INDEX logical_transfers;DROP TABLE pi_applied;DROP TABLE tail_fences;DROP TABLE client_creates;PRAGMA user_version=2;UPDATE operations SET stage='acknowledged' WHERE kind='submit:next'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	if _, err := s.LookupClientCreate(ctx, i.OperationID, []byte("guess")); !errors.Is(err, ErrConflict) {
		t.Fatal("migration invented client consent", err)
	}
	if again, err := s.BeginCreate(ctx, i); err != nil || again.Dispatch || again.ID != d.ID {
		t.Fatal(again, err)
	}
	if err := s.CheckTail(ctx, op.LogicalID); !errors.Is(err, ErrUnresolved) {
		t.Fatal("lost v2 fence", err)
	}
	for range 2 {
		ack, err := s.AcknowledgeOperation(ctx, i.OperationID)
		if err != nil || ack.State != "acknowledged" || ack.Receipt != "" {
			t.Fatal(ack, err)
		}
	}
	if pending, err := s.PendingOperations(ctx, d.ID); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	if err := s.CheckTail(ctx, d.ID); !errors.Is(err, ErrUnresolved) {
		t.Fatal(err)
	}
	if pending, err := s.ReservedPathPending(ctx, i.Namespace, i.ReservedPath); err != nil || !pending {
		t.Fatal("acknowledgement dropped create reservation", pending, err)
	}
	if files, err := filepath.Glob(filepath.Join(dir, "sessions", "backup-v2-*.sqlite")); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}
