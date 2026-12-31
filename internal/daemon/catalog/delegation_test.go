package catalog

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestSubagentOwnership(t *testing.T) {
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	s := testStore(t, state)
	parent, err := s.BeginCreate(ctx, Intent{OperationID: "parent", Instance: "a", Kind: "test", Namespace: "one", CWD: "/project"})
	require.NoError(t, err)
	in := Intent{OperationID: "child", Instance: "b", Kind: "test", Namespace: "two", CWD: "/worktree", ProjectCWD: "/project", DelegatedBy: parent.ID, Name: "review"}
	child, err := s.BeginCreate(ctx, in)
	require.That(t, err == nil && child.Dispatch && child.DelegatedBy == parent.ID && child.Name == in.Name && child.ParentID == "", child, err)
	for _, id := range []string{"missing", child.ID} {
		bad := in
		bad.OperationID, bad.DelegatedBy, bad.Namespace = "bad", id, "three"
		_, err := s.BeginCreate(ctx, bad)
		require.That(t, errors.Is(err, ErrConflict), id, err)
	}
	children, err := s.Subagents(ctx, parent.ID, nil)
	require.That(t, err == nil && len(children) == 1 && children[0].ID == child.ID, children, err)
	require.That(t, !children[0].Native.Present(), children)
	has, err := s.HasSubagents(ctx, parent.ID)
	require.That(t, err == nil && has, has, err)
	has, err = s.HasSubagents(ctx, child.ID)
	require.That(t, err == nil && !has, has, err)
	_, err = s.db.Exec(`UPDATE sessions SET delegated_by='missing' WHERE logical_id=?`, child.ID)
	require.That(t, err != nil, "dangling delegate parent accepted")
	p := native("one", "p", "/project")
	_, err = s.CommitCreate(ctx, "parent", "a", p)
	require.NoError(t, err)
	fork := native("one", "f", "/project")
	observe(t, s, "a", fork)
	require.NoError(t, s.NoteFork(ctx, fork.Key, p.Key))
	require.NoError(t, s.Close())
	s = testStore(t, state)
	pending, err := s.PendingCreates(ctx)
	require.That(t, err == nil && len(pending) == 1 && pending[0].Name == in.Name && pending[0].DelegatedBy == parent.ID, pending, err)
	m := native("two", "c", in.CWD)
	row, err := s.CommitCreate(ctx, "child", "b", m)
	require.That(t, err == nil && row.DelegatedBy == parent.ID && row.Name == in.Name, row, err)
	// The child cannot displace its parent or the regular fork on a small page.
	for _, lastUser := range []bool{false, true} {
		f := ListFilter{ByLastUser: lastUser, project: "/project"}
		first, err := s.ListFilteredPage(ctx, f, 1, "")
		require.That(t, err == nil && first.Total == 2 && first.Next != "" && first.Rows[0].DelegatedBy == "", first, err)
		second, err := s.ListFilteredPage(ctx, f, 1, first.Next)
		require.That(t, err == nil && second.Next == "" && second.Rows[0].ID != first.Rows[0].ID && second.Rows[0].DelegatedBy == "", second, err)
	}
	restored, err := s.ListByIDs(ctx, []string{row.ID})
	require.That(t, err == nil && len(restored) == 1 && restored[0].DelegatedBy == parent.ID, restored, err)
	require.NoError(t, s.Hide(ctx, row.ID, true))
	rows, err := s.Subagents(ctx, parent.ID, nil)
	require.That(t, err == nil && len(rows) == 1 && rows[0].ID == row.ID && rows[0].Hidden && rows[0].DelegatedBy == parent.ID, rows, err)
	require.That(t, rows[0].Native == (NativeRef{Instance: "b", Key: m.Key, Availability: "available"}), rows)
	has, err = s.HasSubagents(ctx, parent.ID)
	require.That(t, err == nil && has, has, err)
	in.DelegatedBy = ""
	_, err = s.BeginCreate(ctx, in)
	require.That(t, errors.Is(err, ErrConflict), err)
	// Older daemons could permanently delete just the parent. An archive
	// alone is not deletion, and the surviving child keeps its ownership.
	require.NoError(t, s.Hide(ctx, row.ID, false))
	require.NoError(t, s.Hide(ctx, parent.ID, true))
	visible, err := s.ListPage(ctx, in.CWD, false, 1, "")
	require.That(t, err == nil && visible.Total == 0, visible, err)
	require.NoError(t, s.RecordDeletion(ctx, parent.ID, p.Key))
	visible, err = s.ListPage(ctx, in.CWD, false, 1, "")
	require.That(t, err == nil && visible.Total == 1 && visible.Rows[0].ID == row.ID && visible.Rows[0].DelegatedBy == parent.ID, visible, err)
	require.NoError(t, s.RecordDeletion(ctx, row.ID, m.Key))
	rows, err = s.Subagents(ctx, parent.ID, nil)
	require.That(t, err == nil && len(rows) == 0, rows, err)
	has, err = s.HasSubagents(ctx, parent.ID)
	require.That(t, err == nil && !has, has, err)
}

func TestSubagentPagesDuringCreate(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, filepath.Join(t.TempDir(), "state"))
	parent := observe(t, s, "a", native("one", "p", "/repo"))
	begin := func(op string) {
		t.Helper()
		_, err := s.BeginCreate(ctx, Intent{OperationID: op, Instance: "b", Kind: "test", Namespace: "two", CWD: "/repo", DelegatedBy: parent.ID, Name: op})
		require.NoError(t, err)
	}
	var archived string
	for i, op := range []string{"older", "newer"} {
		begin(op)
		row, err := s.CommitCreate(ctx, op, "b", native("two", op, "/repo"))
		require.NoError(t, err)
		// Both published children must sort behind a new intent, even within one millisecond.
		_, err = s.db.ExecContext(ctx, `UPDATE sessions SET activity=? WHERE logical_id=?`, i+1, row.ID)
		require.NoError(t, err)
		if op == "older" {
			archived = row.ID
			require.NoError(t, s.Hide(ctx, row.ID, true))
		}
	}
	f := ListFilter{DelegatedBy: parent.ID}
	page := func(cursor, want string) string {
		t.Helper()
		p, err := s.ListFilteredPage(ctx, f, 1, cursor)
		require.NoError(t, err)
		if p.Total != 2 || len(p.Rows) != 1 || p.Rows[0].Name != want || (p.Next != "") != (cursor == "") {
			t.Errorf("want %s of two published children, got %+v", want, p)
		}
		return p.Next
	}
	cursor := page("", "newer")
	begin("pending")
	page(cursor, "older")
	cursor = page("", "newer")
	require.NoError(t, s.EndUnsentCreate(ctx, "pending"))
	page(cursor, "older")

	active := ListFilter{DelegatedBy: parent.ID, OmitArchived: true}
	p, err := s.ListFilteredPage(ctx, active, 1, "")
	require.That(t, err == nil && p.Total == 1 && p.Next == "" && p.Rows[0].Name == "newer", p, err)
	stageTestTurn(t, s, Operation{ID: "work", LogicalID: archived, Intent: "next", Route: "r"}, "input", "")
	advanceTestOperation(t, s, "work", "send_attempting", "unknown", "")
	p, err = s.ListFilteredPage(ctx, active, 1, "")
	require.That(t, err == nil && p.Total == 2 && p.Next != "", p, err)
	_, err = s.ListFilteredPage(ctx, f, 1, p.Next)
	require.That(t, errors.Is(err, ErrListChanged), err)
	advanceTestOperation(t, s, "work", "unknown", "failed", "")
	_, err = s.ListFilteredPage(ctx, active, 1, p.Next)
	require.That(t, errors.Is(err, ErrListChanged), err)

	// Business acknowledgement removes the pending item, not its safety fence.
	stageTestTurn(t, s, Operation{ID: "fenced", LogicalID: archived, Intent: "next", Route: "r"}, "input", "")
	advanceTestOperation(t, s, "fenced", "send_attempting", "unknown", "")
	_, err = s.AcknowledgeOperation(ctx, "fenced")
	require.NoError(t, err)
	p, err = s.ListFilteredPage(ctx, active, 1, "")
	require.That(t, err == nil && p.Total == 2, p, err)

	begin("published")
	_, err = s.CommitCreate(ctx, "published", "b", native("two", "published", "/repo"))
	require.NoError(t, err)
	_, err = s.ListFilteredPage(ctx, f, 1, cursor)
	require.That(t, errors.Is(err, ErrListChanged), err)
}

func TestArchiveSubagentFences(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, filepath.Join(t.TempDir(), "state"))
	parent := observe(t, s, "a", native("one", "p", "/repo"))
	child, err := s.BeginCreate(ctx, Intent{OperationID: "child", Instance: "b", Kind: "test", Namespace: "two", CWD: "/repo", DelegatedBy: parent.ID})
	require.NoError(t, err)
	_, err = s.CommitCreate(ctx, "child", "b", native("two", "native", "/repo"))
	require.NoError(t, err)
	op := Operation{ID: "earlier", LogicalID: child.ID, Intent: "next", Route: "r", Delegated: true}
	stageTestTurn(t, s, op, "task", "")
	advanceTestOperation(t, s, op.ID, "send_attempting", "unknown", "")
	op.ID = "latest"
	stageTestTurn(t, s, op, "different task", "receipt")
	steer := op
	steer.ID, steer.Intent = "parent-steer", "steer"
	stageTestTurn(t, s, steer, "extra context", "receipt")
	advanceTestOperation(t, s, steer.ID, "accepted", "completed", "")
	advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
	reject := func() {
		t.Helper()
		require.That(t, errors.Is(s.ArchiveSubagent(ctx, parent.ID, child.ID, "latest"), sql.ErrNoRows))
		v, err := s.Get(ctx, child.ID)
		require.That(t, err == nil && !v.Hidden, v, err)
	}
	reject() // The most recent dispatch completed, but an older one is unknown.
	advanceTestOperation(t, s, "earlier", "unknown", "failed", "")
	require.NoError(t, s.ArchiveSubagent(ctx, parent.ID, child.ID, "latest"))
	// A route lookup can have started before archiving, with no registration yet.
	prev, fresh, err := s.RegisterOperation(ctx, op, []byte("different task"))
	require.That(t, err == nil && !fresh && prev.State == "completed", prev, err)
	for _, intent := range []string{"next", "steer"} {
		op.ID, op.Intent = "late-"+intent, intent
		_, fresh, err = s.RegisterOperation(ctx, op, []byte("late input"))
		require.That(t, !fresh && errors.Is(err, ErrConflict), intent, fresh, err)
		_, err = s.Operation(ctx, op.ID)
		require.That(t, errors.Is(err, sql.ErrNoRows), err)
	}
	op.Intent = "next"
	require.NoError(t, s.Hide(ctx, child.ID, false))
	op.ID, op.Delegated = "user", false
	stageTestTurn(t, s, op, "direct user input", "receipt2")
	reject()
	advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
	reject() // A direct user turn superseded the delegation.
}

func TestInterruptedDelegateSettings(t *testing.T) {
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	s := testStore(t, state)
	parent := observe(t, s, "a", native("one", "p", "/repo"))
	child, err := s.BeginCreate(ctx, Intent{OperationID: "child", Instance: "b", Kind: "test", Namespace: "two", CWD: "/repo", DelegatedBy: parent.ID})
	require.NoError(t, err)
	op := Operation{ID: "first", LogicalID: child.ID, Intent: "next", Route: "original", Thinking: "high", Delegated: true}
	stageTestTurn(t, s, op, "start", "")
	// Pi confirms acceptance without a native turn ID.
	advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "")
	_, err = s.AdvanceOperation(ctx, op.ID, "accepted", "failed", "", "interrupted")
	require.NoError(t, err)

	op.ID, op.Route, op.Thinking = "rejected", "other", "low"
	stageTestTurn(t, s, op, "retry", "")
	_, err = s.AdvanceOperation(ctx, op.ID, "send_attempting", "failed", "", "not_accepted")
	require.NoError(t, err)
	op.ID = "unconfirmed"
	stageTestTurn(t, s, op, "later", "")
	s = recoverTestStore(t, s, state)
	route, thinking, err := s.LastSubmitSettings(ctx, child.ID)
	require.That(t, err == nil && route == "original" && thinking == "high", route, thinking, err)
}

func TestDelegatedOperation(t *testing.T) {
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	s := testStore(t, state)
	parent := observe(t, s, "a", native("one", "p", "/repo"))
	in := Intent{OperationID: "child", Instance: "b", Kind: "test", Namespace: "two", CWD: "/repo", DelegatedBy: parent.ID}
	child, err := s.BeginCreate(ctx, in)
	require.NoError(t, err)
	_, err = s.LastDelegation(ctx, child.ID)
	require.That(t, errors.Is(err, sql.ErrNoRows), err)
	payload := []byte("request")
	op := Operation{ID: "first", LogicalID: parent.ID, Intent: "next", Route: "r", Delegated: true}
	_, _, err = s.RegisterOperation(ctx, op, payload)
	require.That(t, errors.Is(err, ErrConflict), err)
	op.LogicalID = child.ID
	_, fresh, err := s.RegisterOperation(ctx, op, payload)
	require.That(t, fresh && err == nil, err)
	op.Delegated = false
	_, err = s.LookupSubmission(ctx, op, payload)
	require.That(t, errors.Is(err, ErrConflict), err)
	_, _, err = s.RegisterOperation(ctx, op, payload)
	require.That(t, errors.Is(err, ErrConflict), err)
	// A lost receipt cannot authorize replay or block an independent dispatch.
	advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
	advanceTestOperation(t, s, op.ID, "send_attempting", "unknown", "")
	op.Delegated = true
	prev, fresh, err := s.RegisterOperation(ctx, op, payload)
	require.That(t, err == nil && !fresh && prev.State == "unknown" && prev.Delegated, prev, err)
	op.ID = "second"
	_, fresh, err = s.RegisterOperation(ctx, op, payload)
	require.That(t, fresh && err == nil, err)
	advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
	require.That(t, errors.Is(s.CheckTail(ctx, child.ID), ErrUnresolved), "lost the earlier tail fence")
	digest := s.Digest([]byte("output"))
	require.NoError(t, s.SetResultDigest(ctx, op.ID, digest))
	op.ID, op.Intent = "injection", "steer"
	_, fresh, err = s.RegisterOperation(ctx, op, payload)
	require.That(t, fresh && err == nil, err)
	injected, err := s.Operation(ctx, op.ID)
	require.That(t, err == nil && injected.Delegated && injected.Intent == "steer", injected, err)
	op.ID, op.Intent, op.Delegated = "user", "next", false
	_, fresh, err = s.RegisterOperation(ctx, op, payload)
	require.That(t, fresh && err == nil, err)
	op.Delegated = true
	_, _, err = s.RegisterOperation(ctx, op, payload)
	require.That(t, errors.Is(err, ErrConflict), err)
	require.That(t, errors.Is(s.SetResultDigest(ctx, "second", []byte("not a digest")), ErrConflict), "accepted non-digest")
	for _, id := range []string{op.ID, in.OperationID} {
		require.That(t, s.SetResultDigest(ctx, id, digest) != nil, "accepted a result on", id)
	}
	require.NoError(t, s.Close())
	s = testStore(t, state)
	last, err := s.LastDelegation(ctx, child.ID)
	require.That(t, err == nil && last.ID == "second" && last.Delegated && last.ResultDigest == string(digest), last, err)
	for _, id := range []string{"missing", "child", "user"} {
		_, err := s.DelegatedOperation(ctx, parent.ID, id)
		require.That(t, errors.Is(err, sql.ErrNoRows), id, err)
	}
	_, err = s.DelegatedOperation(ctx, child.ID, "injection")
	require.That(t, errors.Is(err, sql.ErrNoRows), err)
	steer, err := s.DelegatedOperation(ctx, parent.ID, "injection")
	require.That(t, err == nil && steer == injected, steer, err)
	first, err := s.DelegatedOperation(ctx, parent.ID, "first")
	require.That(t, err == nil && first == prev && errors.Is(s.CheckTail(ctx, child.ID), ErrUnresolved), first, err)
}

func TestDiscardedDelegationReceipt(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	parent := observe(t, s, "a", native("one", "p", "/repo"))
	in, _ := draftEvidence()
	in.DelegatedBy = parent.ID
	child, err := s.BeginCreate(ctx, in)
	require.NoError(t, err)
	op := Operation{ID: "rejected", LogicalID: child.ID, Intent: "next", Route: "r", Delegated: true}
	_, _, err = s.RegisterOperation(ctx, op, []byte("request"))
	require.NoError(t, err)
	advanceTestOperation(t, s, op.ID, "registered", "failed", "")
	require.NoError(t, s.DiscardEmptyCreate(ctx, in.OperationID))
	rows, err := s.Subagents(ctx, parent.ID, nil)
	require.That(t, err == nil && len(rows) == 0, rows, err)
	got, err := s.DelegatedOperation(ctx, parent.ID, op.ID)
	require.That(t, err == nil && got.State == "failed" && got.LogicalID == child.ID, got, err)
}
