package drivertest

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestConfiguredTurnEvidence(t *testing.T) {
	f := New(Config{})
	k := f.Seed("one", "/work", "", nil)
	for _, v := range []driver.TurnOutcome{driver.NoTurnEvidence, driver.TurnCompleted, driver.TurnFailed, driver.TurnInterrupted} {
		if err := f.SetTurnEvidence(k, "turn", v); err != nil {
			t.Fatal(err)
		}
		got, err := f.ReadTurnEvidence(t.Context(), k, "turn")
		if got != v || err != nil {
			t.Fatal(got, err)
		}
	}
	if v, e := f.ReadTurnEvidence(t.Context(), k, "absent"); v != driver.NoTurnEvidence || e != nil {
		t.Fatal(v, e)
	}
	k.ID = "missing"
	if v, e := f.ReadTurnEvidence(t.Context(), k, "turn"); v != driver.NoTurnEvidence || e == nil {
		t.Fatal(v, e)
	}
	if f.Counts().Opened != 0 {
		t.Fatal("evidence opened writer")
	}
}
