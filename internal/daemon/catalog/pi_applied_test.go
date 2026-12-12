package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiCertificateMigration(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	m := native("sandbox", "pi", "/project")
	m.Key.Kind = "pi"
	l := observe(t, s, "primary", m)
	l, e := s.SelectRoute(ctx, l.ID, "old-selection", "medium", 0)
	require.NoError(t, e)
	// v3 knew what was selected but never certified it against native settings.
	if _, e = s.db.Exec(dropListClock + `DROP INDEX logical_transfers;DROP TABLE pi_applied; PRAGMA user_version=3`); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s = testStore(t, dir)
	require.That(t, !s.CompatiblePi(ctx, l.ID, m.Key), "migration invented native evidence")
	if files, e := filepath.Glob(filepath.Join(dir, "sessions", "backup-v3-*.sqlite")); e != nil || len(files) != 1 {
		t.Fatal(files, e)
	}
	if e = s.FencePiSettings(ctx, l.ID, m.Key, false, l.SelectionVersion); e != nil {
		t.Fatal(e)
	}
	if _, e = s.ConfirmPi(ctx, l.ID, m.Key, l.SelectedRoute, "medium", l.SelectionVersion, false); e != nil {
		t.Fatal(e)
	}
	require.That(t, s.CompatiblePi(ctx, l.ID, m.Key), "confirmed pure Pi denied")
	if e = s.FencePiSettings(ctx, l.ID, m.Key, true, l.SelectionVersion); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s = testStore(t, dir)
	require.That(t, !s.CompatiblePi(ctx, l.ID, m.Key), "lost in-flight setter fence on reopen")
	newer, e := s.SelectRoute(ctx, l.ID, "next", "high", l.SelectionVersion)
	require.NoError(t, e)
	if _, e = s.ConfirmPi(ctx, l.ID, m.Key, "late", "medium", l.SelectionVersion, true); !errors.Is(e, ErrSelectionConflict) {
		t.Fatal(e)
	}
	if _, e = s.ConfirmPi(ctx, l.ID, m.Key, "next", "high", newer.SelectionVersion, false); e != nil {
		t.Fatal(e)
	}
	if e = s.Claim(ctx, l.ID, "other", native("elsewhere", "n", "/project")); e != nil {
		t.Fatal(e)
	}
	require.That(t, !s.CompatiblePi(ctx, l.ID, m.Key), "old certificate authorized mixed membership")
}
