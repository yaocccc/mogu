package catalog

import (
	"strconv"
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
	for i := range 64 {
		id := "pending-" + strconv.Itoa(i)
		l := observe(t, s, "a", native("scope", id, "/project"))
		stageTestTurn(t, s, Operation{ID: id, LogicalID: l.ID, Route: "route", Intent: "next"}, id, "receipt")
	}
	rows, err := s.InboxReceipts(ctx)
	require.That(t, err == nil && len(rows) == 0, rows, err)
	require.NoError(t, s.RecoverOperations(ctx))
	rows, err = s.InboxReceipts(ctx)
	require.NoError(t, err)
	require.That(t, len(rows) == 66 && rows[64].ID == "second" && rows[65].ID == "first", len(rows))
	for i := range 64 {
		require.That(t, rows[i].ID == "pending-"+strconv.Itoa(63-i), i)
	}
}
