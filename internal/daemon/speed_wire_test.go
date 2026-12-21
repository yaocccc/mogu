//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSpeedSaveBlocksClose(t *testing.T) {
	for index, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MOGU_TEST_HOLD_SPEED", "1")
			p := piScenarioFixture(t, "Speed", index)
			p.turn("warm", "warm")
			set := p.observer.send(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: p.owner.ID, Level: "fast"})
			waitFor(t, 3*time.Second, "pending native save", func() bool { return len(p.journal("speed_pending")) == 1 })
			p.w.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h})
			p.emit(`{"type":"fixture_finish_speed"}`)
			var state proto.SpeedState
			p.observer.mustWait(set, &state)
			require.That(t, state.Level == "fast" && state.BackendID == p.owner.ID && len(p.journal("start")) == 1, state)
			p.check("saved", func(s proto.Snapshot) bool { return s.Meta.Speed == "fast" })
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
		})
	}
}

func TestSpeedProofWire(t *testing.T) {
	for index, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MOGU_TEST_BAD_SPEED", "1")
			p := piScenarioFixture(t, "Speed", index)
			op, err := p.submit("blocked", "next", "never send")
			require.That(t, err == nil && op.State == "failed" && op.Reason == "preparation_failed", op, err)
			_, inputs := p.piCalls(t)
			refused := p.journal("speed_refused")
			require.That(t, len(inputs) == 0 && len(refused) == 2 && refused[0]["level"] == "normal" && refused[1]["level"] == "normal", inputs, refused)
			m := p.w.snapshot(p.h).Meta
			require.That(t, m.Speed == "" && m.Phase == proto.PhaseLive, m.Speed, m.Phase)
		})
	}
}
