package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestArchivedDeletionInvalidatesPageOnlyOnMatchingMember(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	first := native("n", "first", "/project")
	row := observe(t, s, "one", first)
	other := native("m", "second", "/project")
	observe(t, s, "two", other)
	next := observe(t, s, "one", native("n", "next", "/project"))
	_, err := s.NoteActivity(ctx, first.Key, 100)
	require.NoError(t, err)
	require.NoError(t, s.Hide(ctx, row.ID, true))
	require.NoError(t, s.Hide(ctx, next.ID, true))
	page, err := s.ListPage(ctx, "/project", true, 1, "")
	require.That(t, err == nil && len(page.Rows) == 1 && page.Rows[0].ID == row.ID && page.Next != "", page, err)
	require.That(t, s.RecordMemberDeletion(ctx, row.ID, other.Key, 1) != nil, "wrong key accepted")
	partial, err := s.ListPage(ctx, "/project", true, 1, page.Next)
	require.That(t, err == nil && len(partial.Rows) == 1 && partial.Rows[0].ID == next.ID && partial.Generation == page.Generation, "rejected deletion changed membership", partial, err)
	require.NoError(t, s.RecordMemberDeletion(ctx, row.ID, first.Key, 1))
	if _, err = s.ListPage(ctx, "/project", true, 1, page.Next); !errors.Is(err, ErrListChanged) {
		t.Errorf("old cursor would skip the remaining archive: %v", err)
	}
	fresh, err := s.ListPage(ctx, "/project", true, 1, "")
	require.That(t, err == nil && fresh.Generation == page.Generation+1 && fresh.Total == 1 && len(fresh.Rows) == 1 && fresh.Rows[0].ID == next.ID, fresh, err)
}

func TestVisibleDeletionAdvancesListOnce(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	m := native("ns", "one", "/project")
	id := observe(t, s, "a", m).ID
	before, err := s.ListPage(ctx, "", false, 1, "")
	require.NoError(t, err)
	require.That(t, s.RecordMemberDeletion(ctx, id, m.Key, 2) != nil, "accepted stale member count")
	require.NoError(t, s.RecordMemberDeletion(ctx, id, m.Key, 1))
	after, err := s.ListPage(ctx, "", false, 1, "")
	require.That(t, err == nil && after.Total == 0 && after.Generation == before.Generation+1, before, after, err)
}

func TestDeleteAllRequiresTerminalOperation(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"completed", "failed", "unknown", "terminal_unknown"} {
		t.Run(outcome, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, filepath.Join(t.TempDir(), "state"))
			op := submitted(t, s, "one")
			id := op.LogicalID
			_, fresh, err := s.RegisterOperation(ctx, op, []byte("request"))
			require.That(t, fresh && err == nil, err)
			blocked := func() {
				t.Helper()
				ms, err := s.Members(ctx, id)
				require.NoError(t, err)
				err = s.CheckDeleteAll(ctx, id, ms)
				require.That(t, errors.Is(err, ErrUnresolved), "expected deletion fence", err)
			}
			blocked()
			advanceTestOperation(t, s, "one", "registered", "send_attempting", "")
			blocked()
			if outcome == "unknown" {
				advanceTestOperation(t, s, "one", "send_attempting", "unknown", "")
				blocked()
				return
			}
			advanceTestOperation(t, s, "one", "send_attempting", "accepted", "receipt")
			blocked()
			if outcome == "terminal_unknown" {
				require.NoError(t, s.RecoverOperations(ctx))
				blocked()
				_, err := s.AcknowledgeOperation(ctx, "one")
				require.NoError(t, err)
				blocked()
				return
			}
			advanceTestOperation(t, s, "one", "accepted", outcome, "")
			ms, err := s.Members(ctx, id)
			require.NoError(t, err)
			require.NoError(t, s.CheckDeleteAll(ctx, id, ms))
			require.NoError(t, s.CheckTail(ctx, id))
		})
	}
}
