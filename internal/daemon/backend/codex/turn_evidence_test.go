//go:build unix

package codex

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestColdTurnEvidence(t *testing.T) {
	r := setup(t)
	b := r.open(t, nil)
	key := b.Source().Key
	check := func(k driver.NativeKey, turn string, want driver.TurnOutcome, wantErr bool) {
		t.Helper()
		got, err := r.d.ReadTurnEvidence(t.Context(), k, turn)
		if got != want || (err != nil) != wantErr {
			t.Fatalf("turn evidence %q: %q, %v", turn, got, err)
		}
	}
	turn := func(config string, stop bool) string {
		t.Helper()
		r.config(t, config)
		rec, err := b.Send(t.Context(), input("receipt"))
		if err != nil || rec.State != driver.Accepted {
			t.Fatal(rec, err)
		}
		if stop {
			check(key, rec.TurnID, driver.TurnInProgress, false)
			if err := b.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		waitKind(t, b, driver.TurnEnded)
		return rec.TurnID
	}
	ok := turn(`{}`, false)
	failed := turn(`{"failTurn":true}`, false)
	interrupted := turn(`{"holdTurn":true}`, true)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	check(key, ok, driver.TurnCompleted, false)
	check(key, failed, driver.TurnFailed, false)
	check(key, interrupted, driver.TurnInterrupted, false)
	check(key, "absent", driver.NoTurnEvidence, false)
	wrong := key
	wrong.Namespace += "wrong"
	check(wrong, ok, driver.NoTurnEvidence, true)
	r.config(t, `{"unavailable":["thread/read"]}`)
	check(key, ok, driver.NoTurnEvidence, true)
	if r.count(t, "create") != 1 || r.count(t, "thread/resume") != 0 || r.count(t, "turn/start") != 3 {
		t.Fatal("cold evidence opened a writer or dispatched")
	}
}
