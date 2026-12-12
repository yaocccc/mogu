package drivertest

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestConfiguredTurnEvidence(t *testing.T) {
	f := New(Config{})
	k := f.Seed("one", "/work", "", nil)
	for _, v := range []driver.TurnOutcome{driver.NoTurnEvidence, driver.TurnCompleted, driver.TurnFailed, driver.TurnInterrupted} {
		require.NoError(t, f.SetTurnEvidence(k, "turn", v))
		got, err := f.ReadTurnEvidence(t.Context(), k, "turn")
		require.That(t, got == v && err == nil, got, err)
	}
	if v, e := f.ReadTurnEvidence(t.Context(), k, "absent"); v != driver.NoTurnEvidence || e != nil {
		t.Fatal(v, e)
	}
	k.ID = "missing"
	if v, e := f.ReadTurnEvidence(t.Context(), k, "turn"); v != driver.NoTurnEvidence || e == nil {
		t.Fatal(v, e)
	}
	require.That(t, f.Counts().Opened == 0, "evidence opened writer")
}
