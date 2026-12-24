package catalog

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiCertificateRestart(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	m := native("sandbox", "pi", "/project")
	m.Key.Kind = "pi"
	l := observe(t, s, "primary", m)
	other := m
	other.Key.Discriminator = "another"
	peer := observe(t, s, "other", other)
	require.That(t, s.SettingsVerified(ctx, l.ID, m.Key), "untouched import denied")
	_, _, err := s.AppliedSettings(ctx, l.ID, m.Key)
	require.That(t, errors.Is(err, sql.ErrNoRows), "invented readback for an import", err)
	require.That(t, s.ConfirmSettings(ctx, l.ID, m.Key, "model", "medium") != nil, "confirmed without a fence")
	require.That(t, s.FenceSettings(ctx, l.ID, other.Key) != nil, "fenced another member")
	require.NoError(t, s.FenceSettings(ctx, l.ID, m.Key))
	require.That(t, s.ConfirmSettings(ctx, l.ID, other.Key, "model", "medium") != nil, "confirmed another key")
	require.That(t, s.ConfirmSettings(ctx, peer.ID, m.Key, "model", "medium") != nil, "confirmed another session")
	require.NoError(t, s.ConfirmSettings(ctx, l.ID, m.Key, "model", "medium"))
	require.That(t, s.ConfirmSettings(ctx, l.ID, m.Key, "late", "high") != nil, "reused a consumed fence")
	require.That(t, s.SettingsVerified(ctx, l.ID, m.Key) && !s.SettingsVerified(ctx, l.ID, other.Key), "wrong certificate scope")
	_, _, err = s.AppliedSettings(ctx, l.ID, other.Key)
	require.That(t, errors.Is(err, sql.ErrNoRows), "read another member's settings", err)

	// Older v11 writers used positive numbers for confirmed readbacks.
	require.NoError(t, updateOne(s.db.Exec(`UPDATE `+s.format.SettingsTable()+` SET version=17 WHERE logical_id=? AND version=0`, l.ID)))
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	route, thinking, err := s.AppliedSettings(ctx, l.ID, m.Key)
	require.That(t, err == nil && route == "model" && thinking == "medium" && s.SettingsVerified(ctx, l.ID, m.Key), route, thinking, err)
	require.NoError(t, s.FenceSettings(ctx, l.ID, m.Key))
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	require.That(t, !s.SettingsVerified(ctx, l.ID, m.Key), "lost in-flight setter fence on reopen")
	_, _, err = s.AppliedSettings(ctx, l.ID, m.Key)
	require.That(t, errors.Is(err, sql.ErrNoRows), "returned stale settings after setter crash", err)
	require.NoError(t, s.ConfirmSettings(ctx, l.ID, m.Key, "next", "high"))
	route, thinking, err = s.AppliedSettings(ctx, l.ID, m.Key)
	require.That(t, err == nil && route == "next" && thinking == "high", route, thinking, err)
	m.CWD = "/changed"
	observe(t, s, "primary", m)
	require.That(t, !s.SettingsVerified(ctx, l.ID, m.Key), "ignored unavailable member")
	require.That(t, s.FenceSettings(ctx, l.ID, m.Key) != nil, "fenced an unavailable member")
}

func TestSettingsVerifiedBoundDraft(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	i, m := draftEvidence()
	d, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
	_, err = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
	require.NoError(t, err)
	require.That(t, !s.SettingsVerified(ctx, d.ID, m.Key), "treated a bound draft as an untouched import")
	// Hiding suppresses actions, but a turn can still refresh the readback.
	require.NoError(t, s.Hide(ctx, d.ID, true))
	op := Operation{ID: "input", LogicalID: d.ID, Route: "requested", Intent: "next"}
	stageTestTurn(t, s, op, "input", "turn")
	require.NoError(t, s.FenceSettings(ctx, d.ID, m.Key))
	require.NoError(t, s.ConfirmSettings(ctx, d.ID, m.Key, "actual", "high"))
	require.NoError(t, s.Hide(ctx, d.ID, false))
	require.That(t, !s.SettingsVerified(ctx, d.ID, m.Key), "ignored pending delivery")
	advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
	require.That(t, s.SettingsVerified(ctx, d.ID, m.Key), "verified draft denied after settlement")
	require.NoError(t, s.Hide(ctx, d.ID, true))
	require.That(t, !s.SettingsVerified(ctx, d.ID, m.Key), "ignored hidden session")
}
