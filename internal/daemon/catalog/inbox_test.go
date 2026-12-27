package catalog

import (
	"bytes"
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestInboxIndependentReceiptOrder(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	l := observe(t, s, "a", native("scope", "thread", "/project"))
	stage := func(id, intent string) {
		stageTestTurn(t, s, Operation{ID: id, LogicalID: l.ID, Route: "route", Intent: intent}, id, "")
	}
	finish := func(id string, disposition InboxDisposition) {
		_, changed, err := s.AdvanceSubmission(ctx, id, "send_attempting", "accepted", "", "", disposition)
		require.That(t, err == nil && !changed, id, err)
		_, changed, err = s.AdvanceSubmission(ctx, id, "accepted", "completed", "", "", disposition)
		require.That(t, err == nil && changed == (id == "second"), id, err)
	}
	stage("first", "next")
	stage("second", "steer")
	finish("second", InboxRequest)
	rows, err := s.Inbox(ctx, l.ID)
	require.That(t, err == nil && len(rows) == 1 && rows[0].Operation == "second", rows, err)
	// An older RPC completing late, or an ordinary shared-turn injection,
	// must not replace the independent result or reset its read version.
	finish("first", InboxRequest)
	stage("shared", "steer")
	finish("shared", InboxTurn)
	now, err := s.Inbox(ctx, l.ID)
	require.That(t, err == nil && len(now) == 1 && now[0] == rows[0], now, err)
}

func TestInboxFollowsTheCommittedPrimary(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	m := native("scope", "thread", "/project")
	m.Key.Kind = "codex"
	l := observe(t, s, "a", m)
	get := func() InboxResult {
		t.Helper()
		rows, err := s.Inbox(ctx, l.ID)
		require.That(t, err == nil && len(rows) == 1 && rows[0].At > 0 && rows[0].Version != "", rows, err)
		return rows[0]
	}
	op := Operation{ID: "attempt", LogicalID: l.ID, Route: "route", Intent: "next"}
	stageTestTurn(t, s, op, "private prompt", "a")
	require.NoError(t, s.InboxExit(ctx, l.ID, op.ID))
	lost := get()
	require.That(t, lost.Kind == "error" && lost.Cause == InboxWriterExit, lost)
	_, err := s.MarkInbox(ctx, l.ID, lost.Version, false)
	require.NoError(t, err)
	require.NoError(t, s.InboxExit(ctx, l.ID, op.ID))
	restored, err := s.MarkInbox(ctx, l.ID, lost.Version, true)
	require.NoError(t, err)
	require.That(t, restored.Manual && restored.Version != lost.Version && restored.At == lost.At && restored.Cause == lost.Cause, restored)
	require.NoError(t, s.InboxExit(ctx, l.ID, op.ID))
	require.That(t, get() == restored)
	require.NoError(t, s.RecoverOperations(ctx))
	candidates, err := s.TurnCandidates(ctx, l.ID)
	require.That(t, err == nil && len(candidates) == 1, err)
	_, err = s.ResolveTurn(ctx, m.Key, candidates[0], driver.TurnCompleted)
	require.NoError(t, err)
	done := get()
	require.That(t, done.Kind == "unread" && done.Cause == "" && done.Version != lost.Version && done.Version != restored.Version && !done.Manual, done)
	_, err = s.MarkInbox(ctx, l.ID, lost.Version, false)
	require.That(t, errors.Is(err, ErrConflict))
	// A later request whose delivery was rejected is not another result.
	op.ID = "rejected"
	stageTestTurn(t, s, op, "private prompt", "")
	_, err = s.AdvanceOperation(ctx, op.ID, "send_attempting", "failed", "", "not_accepted")
	require.NoError(t, err)
	require.That(t, get() == done)
	// Late evidence for another operation may not replace this result.
	require.That(t, errors.Is(s.InboxExit(ctx, l.ID, op.ID), ErrConflict) && get() == done)
	var value []byte
	require.NoError(t, s.rd.QueryRowContext(ctx, "SELECT value FROM meta WHERE key=?", inboxKey+l.ID).Scan(&value))
	require.That(t, !bytes.Contains(value, []byte("private prompt")))
}
