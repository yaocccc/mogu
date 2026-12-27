package catalog

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestInboxReceiptsOnlyPendingOwners(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	for _, id := range []string{"first", "second", "settled", "hidden"} {
		l := observe(t, s, "a", native("scope", id, "/project"))
		op := Operation{ID: id, LogicalID: l.ID, Route: "route", Intent: "next"}
		stageTestTurn(t, s, op, id, "receipt")
		switch id {
		case "second":
			op.ID, op.Intent = "injected", "steer"
			stageTestTurn(t, s, op, op.ID, "receipt")
		case "settled":
			_, err := s.AdvanceOperation(ctx, op.ID, "accepted", "completed", "", "")
			require.NoError(t, err)
		case "hidden":
			require.NoError(t, s.Hide(ctx, l.ID, true))
		}
	}
	rows, err := s.InboxReceipts(ctx, 8)
	require.That(t, err == nil && len(rows) == 0, rows, err)
	require.NoError(t, s.RecoverOperations(ctx))
	rows, err = s.InboxReceipts(ctx, 8)
	require.That(t, err == nil && len(rows) == 2 && rows[0].ID == "second" && rows[1].ID == "first", rows, err)
	limited, err := s.InboxReceipts(ctx, 1)
	require.That(t, err == nil && len(limited) == 1 && limited[0] == rows[0], limited, err)
}
