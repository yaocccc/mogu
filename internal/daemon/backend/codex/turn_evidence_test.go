//go:build unix

package codex

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestIdleProofChecksPinnedScope(t *testing.T) {
	t.Parallel()
	r := setup(t)
	key, err := r.d.scope.Key("thread")
	require.NoError(t, err)
	wrong := key
	wrong.Namespace += "changed"
	_, err = r.d.AcquireIdle(t.Context(), wrong)
	require.That(t, errors.Is(err, native.ErrOwnership), err)
	p, err := r.d.AcquireIdle(t.Context(), key)
	require.NoError(t, err)
	require.NoError(t, p.Check())
	require.NoError(t, os.Rename(r.home, r.home+".old"))
	require.NoError(t, os.Mkdir(r.home, 0700))
	require.That(t, errors.Is(p.Check(), native.ErrOwnership), "accepted replaced storage")
	require.NoError(t, p.Close())
	require.That(t, errors.Is(p.Check(), driver.ErrClosed), "reused closed proof")
	_, err = os.Stat(filepath.Join(r.root, "home", ".config"))
	require.That(t, errors.Is(err, os.ErrNotExist), "probe touched user configuration")
}

func TestColdTurnEvidence(t *testing.T) {
	t.Parallel()
	r := setup(t)
	b := r.open(t, nil)
	key := b.Source().Key
	check := func(k driver.NativeKey, turn string, want driver.TurnOutcome, wantErr bool) {
		t.Helper()
		got, err := r.d.ReadTurnEvidence(t.Context(), k, turn)
		require.Thatf(t, got == want && (err != nil) == wantErr, "turn evidence %q: %q, %v", turn, got, err)
	}
	turn := func(config string, stop bool) string {
		t.Helper()
		r.config(t, config)
		rec, err := b.Send(t.Context(), input("receipt"))
		require.That(t, err == nil && rec.State == driver.Accepted, rec, err)
		if stop {
			check(key, rec.TurnID, driver.TurnInProgress, false)
			require.NoError(t, b.Stop(t.Context()))
		}
		waitKind(t, b, driver.TurnEnded)
		return rec.TurnID
	}
	ok := turn(`{}`, false)
	failed := turn(`{"failTurn":true}`, false)
	interrupted := turn(`{"holdTurn":true}`, true)
	require.NoError(t, b.Close())
	check(key, ok, driver.TurnCompleted, false)
	check(key, failed, driver.TurnFailed, false)
	check(key, interrupted, driver.TurnInterrupted, false)
	check(key, "absent", driver.NoTurnEvidence, false)
	wrong := key
	wrong.Namespace += "wrong"
	check(wrong, ok, driver.NoTurnEvidence, true)
	r.config(t, `{"unavailable":["thread/read"]}`)
	check(key, ok, driver.NoTurnEvidence, true)
	require.That(t, r.count(t, "create") == 1 && r.count(t, "thread/resume") == 0 && r.count(t, "turn/start") == 3, "cold evidence opened a writer or dispatched")
}
