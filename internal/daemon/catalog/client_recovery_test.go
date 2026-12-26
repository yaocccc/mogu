package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendNativeCreateRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	i := Intent{OperationID: "native-create", Instance: "instance", Kind: "pi", Namespace: "namespace", CWD: "/project", ReservedPath: "old.jsonl"}
	d, err := s.BeginCreate(ctx, i)
	require.That(t, err == nil && d.Dispatch, d, err)
	require.NoError(t, s.MarkCreateUnknown(ctx, i.OperationID))
	op := submitted(t, s, "send")
	if _, _, err = s.RegisterOperation(ctx, op, []byte("input")); err != nil {
		t.Fatal(err)
	}
	advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
	advanceTestOperation(t, s, op.ID, "send_attempting", "unknown", "")
	_, err = s.AcknowledgeOperation(ctx, op.ID)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	if again, err := s.BeginCreate(ctx, i); err != nil || again.Dispatch || again.ID != d.ID {
		t.Fatal(again, err)
	}
	if err := s.CheckTail(ctx, op.LogicalID); !errors.Is(err, ErrUnresolved) {
		t.Fatal("lost submit fence", err)
	}
	for range 2 {
		ack, err := s.AcknowledgeOperation(ctx, i.OperationID)
		require.That(t, err == nil && ack.State == "acknowledged" && ack.Receipt == "", ack, err)
	}
	if pending, err := s.PendingOperations(ctx, d.ID); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	if err := s.CheckTail(ctx, d.ID); !errors.Is(err, ErrUnresolved) {
		t.Fatal(err)
	}
	if pending, err := s.ReservedPathPending(ctx, i.Kind, i.Namespace, i.ReservedPath); err != nil || !pending {
		t.Fatal("acknowledgement dropped create reservation", pending, err)
	}
}
