//go:build unix

package codex

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeDriverContract(t *testing.T) {
	drivertest.RunContract(t, func(t *testing.T) drivertest.Fixture {
		r := setup(t)
		b := r.open(t, nil)
		k := b.Source().Key
		_, e := b.Send(t.Context(), input("seed"))
		require.NoError(t, e)
		waitKind(t, b, driver.TurnEnded)
		require.NoError(t, b.Close())
		r.config(t, `{"holdTurn":true}`)
		absent, e := r.d.scope.Key("not-a-thread")
		require.NoError(t, e)
		return drivertest.Fixture{
			Driver:  r.d,
			Key:     k,
			Missing: absent,
			CWD:     r.cwd,
			Text:    "fixture answer",
			HoldAck: func(t *testing.T) (driver.Input, func()) {
				r.config(t, `{"holdTurn":true,"startAckAfterEnd":"ok"}`)
				return driver.Input{OperationID: "barrier-op", Text: "hold-ack"}, nil
			},
		}
	})
}
func TestNativeNoDowngrade(t *testing.T) {
	r := setup(t)
	_, e := New(Config{Home: r.home, Args: []string{"--unsafe"}})
	require.That(t, e != nil, "accepted arguments")
	in := input("private")
	r.config(t, `{"contextWindow":null}`)
	_, e = r.d.PrefixBudget(t.Context(), r.cwd, in)
	require.That(t, errors.Is(e, driver.ErrUnavailable), e)
	b := r.open(t, nil)
	in.Model = "absent"
	rec, e := b.Send(t.Context(), in)
	require.That(t, e != nil && rec.State == driver.NotWritten, rec, e)
	require.That(t, r.count(t, "turn/start") == 0, "fell back to another model")
	r.config(t, `{"archived":true}`)
	old := r.open(t, nil)
	k := old.src.Key
	require.NoError(t, old.Close())
	_, e = r.d.Open(t.Context(), driver.OpenRequest{Epoch: 4, Resume: &k, CWD: r.cwd})
	require.That(t, errors.Is(e, driver.ErrNotFound), e)
	require.That(t, r.count(t, "thread/resume") == 0, "resumed archived item")
}
