package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestArchivedDeletionInvalidatesPageOnlyOnLastMember(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	first := native("n", "first", "/project")
	row := observe(t, s, "one", first)
	other := native("m", "second", "/project")
	require.NoError(t, s.Claim(ctx, row.ID, "two", other))
	next := observe(t, s, "one", native("n", "next", "/project"))
	_, err := s.NoteActivity(ctx, first.Key, 100)
	require.NoError(t, err)
	require.NoError(t, s.Hide(ctx, row.ID, true))
	require.NoError(t, s.Hide(ctx, next.ID, true))
	page, err := s.ListPage(ctx, "/project", true, 1, "")
	require.That(t, err == nil && len(page.Rows) == 1 && page.Rows[0].ID == row.ID && page.Next != "", page, err)
	require.NoError(t, s.RecordMemberDeletion(ctx, row.ID, first.Key, 2))
	partial, err := s.ListPage(ctx, "/project", true, 1, page.Next)
	require.That(t, err == nil && len(partial.Rows) == 1 && partial.Rows[0].ID == next.ID && partial.Generation == page.Generation, "partial deletion changed membership", partial, err)
	require.NoError(t, s.RecordMemberDeletion(ctx, row.ID, other.Key, 2))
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

func TestDeleteAllHandoffRequiresTerminalOperation(t *testing.T) {
	for _, outcome := range []string{"completed", "failed", "unknown", "terminal_unknown"} {
		t.Run(outcome, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, filepath.Join(t.TempDir(), "state"))
			id := observe(t, s, "first", native("codex", "a", "/project")).ID
			b := native("pi", "b", "/project")
			require.NoError(t, s.Claim(ctx, id, "other", b))
			p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
			blocked := func() {
				t.Helper()
				ms, err := s.Members(ctx, id)
				require.NoError(t, err)
				if err := s.CheckDeleteAll(ctx, id, ms); !errors.Is(err, ErrUnresolved) {
					t.Fatal("expected deletion fence", err)
				}
			}
			require.NoError(t, s.BeginTransfer(ctx, p))
			blocked()
			if outcome == "unknown" {
				require.NoError(t, s.FailTransfer(ctx, "one", false, "lost_ack"))
				blocked()
				return
			}
			require.NoError(t, s.CommitHandoff(ctx, "one", b.Key, proof(p).Receipt, ""))
			blocked()
			if outcome == "terminal_unknown" {
				require.NoError(t, s.RecoverOperations(ctx))
				blocked()
				if _, err := s.AcknowledgeOperation(ctx, "one"); err != nil {
					t.Fatal(err)
				}
				blocked()
				return
			}
			if _, err := s.AdvanceOperation(ctx, "one", "accepted", outcome, "", ""); err != nil {
				t.Fatal(err)
			}
			ms, err := s.Members(ctx, id)
			require.NoError(t, err)
			require.NoError(t, s.CheckDeleteAll(ctx, id, ms))
			if err := s.CheckTail(ctx, id); !errors.Is(err, ErrUnresolved) {
				t.Fatal("unverified history must still block writes", err)
			}
		})
	}
}
