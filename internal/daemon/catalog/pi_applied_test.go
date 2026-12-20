package catalog

import (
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
	l, e := s.SelectRoute(ctx, l.ID, "old-selection", "medium", 0)
	require.NoError(t, e)
	e = s.Close()
	require.NoError(t, e)
	s = testStore(t, dir)
	require.That(t, !s.SelectionApplied(ctx, l.ID, m.Key), "restart invented native evidence")
	e = s.FenceSettings(ctx, l.ID, m.Key)
	require.NoError(t, e)
	_, e = s.ConfirmSettings(ctx, l.ID, m.Key, l.SelectedRoute, "medium", l.SelectionVersion)
	require.NoError(t, e)
	require.That(t, s.SelectionApplied(ctx, l.ID, m.Key), "confirmed pure Pi denied")
	require.NoError(t, s.FenceSettings(ctx, l.ID, m.Key))
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	require.That(t, !s.SelectionApplied(ctx, l.ID, m.Key), "lost in-flight setter fence on reopen")
	newer, e := s.SelectRoute(ctx, l.ID, "next", "high", l.SelectionVersion)
	require.NoError(t, e)
	_, e = s.ConfirmSettings(ctx, l.ID, m.Key, "late", "medium", l.SelectionVersion)
	require.That(t, errors.Is(e, ErrSelectionConflict), e)
	_, e = s.ConfirmSettings(ctx, l.ID, m.Key, "next", "high", newer.SelectionVersion)
	require.NoError(t, e)
	other := m
	other.Key.ID = "other"
	observe(t, s, "other", other)
	require.That(t, !s.SelectionApplied(ctx, l.ID, other.Key), "certificate authorized a different native member")
}
