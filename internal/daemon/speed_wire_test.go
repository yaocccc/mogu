//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSpeedSaveBlocksClose(t *testing.T) {
	for index, name := range []string{"direct", "controller"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MOGU_TEST_HOLD_SPEED", "1")
			p := parityFixture(t, "Speed", index)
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
	for index, name := range []string{"direct", "controller"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MOGU_TEST_BAD_SPEED", "1")
			p := parityFixture(t, "Speed", index)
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

func TestSpeedRoutesWire(t *testing.T) {
	for index, name := range []string{"direct", "controller"} {
		t.Run(name, func(t *testing.T) {
			p := parityFixture(t, "Speed", index)
			p.speed()
			models := callResult[proto.ModelsResult](p.w, proto.MethodSessionModels, proto.SessionRef{Session: p.h})
			for _, id := range []string{p.pi, p.second} {
				require.That(t, slices.ContainsFunc(models.Routes, func(r proto.ModelRoute) bool {
					return r.RouteID == id && r.SharedSpeed && slices.Equal(r.Speeds, []string{"normal", "fast", "ultrafast"})
				}), models.Routes)
			}
			for _, v := range []proto.SpeedSetParams{{BackendID: p.owner.ID, Level: "warp"}, {Level: "fast"}, {BackendID: "absent", Level: "fast"}} {
				err := p.call(proto.MethodSpeedSet, v, nil)
				require.That(t, err != nil && (err.Code == proto.CodeBadRequest || err.Code == proto.CodeUnavailable), v, err)
			}
			for _, tc := range []struct{ intent, level string }{{"next", "warp"}, {"steer", "normal"}, {"followUp", "ultrafast"}} {
				v := proto.SubmitParams{Session: p.h, RouteID: p.pi, ExpectedSelectionVersion: &p.v, OperationID: "override",
					Text: "forbidden", Intent: tc.intent, Speed: tc.level}
				err := p.call(proto.MethodSessionSubmit, v, nil)
				require.That(t, err != nil && err.Code == proto.CodeBadRequest, tc, err)
			}
			// The observer changes the shared preference. Its own save callback
			// and the initiator's speed.changed must agree with the pushed view.
			changed := callResult[proto.SpeedState](p.observer, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: p.owner.ID, Level: "ultrafast"})
			require.That(t, changed.BackendID == p.owner.ID && changed.Level == "ultrafast", changed)
			p.check("live-change", func(s proto.Snapshot) bool { return s.Meta.Speed == "ultrafast" })
			var updates []proto.SpeedState
			for _, e := range p.w.events {
				if e.Event == proto.EventSpeedChanged {
					var state proto.SpeedState
					require.NoError(t, json.Unmarshal(e.Data, &state))
					updates = append(updates, state)
				}
			}
			require.That(t, len(updates) == 2 && updates[0].Level == "fast" && updates[0].BackendID == p.owner.ID &&
				updates[0].Revision < changed.Revision && updates[1] == changed, updates, changed)
			first := p.pi
			p.pi, p.v = p.second, p.pick(p.h, p.second, p.v)
			s := p.turnSpeed("override", "one turn", 3, "live-3/0", "normal")
			require.That(t, s.Meta.Model.ID == "fixture-second" && s.Meta.Speed == "normal", s.Meta.Model, s.Meta.Speed)
			require.That(t, slices.Contains(callResult[[]proto.SpeedState](p.w, proto.MethodSpeedList, nil), changed))
			p.pi, p.v = first, p.pick(p.h, first, p.v)
			s = p.turnAt("inherit", "restore shared", 5, "live-5/0")
			require.That(t, s.Meta.Model.ID == "fixture-model" && s.Meta.Speed == "ultrafast", s.Meta.Model, s.Meta.Speed)
			file := p.writerFile()
			p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
			s = p.check("speed-closed", func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
			require.That(t, s.Meta.Speed == "" && len(p.journal("start")) == 1, s.Meta.Speed)
			s = p.turnAt("reopened", "new writer", 7, "live-1/0")
			require.That(t, s.Meta.Speed == "ultrafast" && len(p.journal("start")) == 2 && p.writerFile() == file, s.Meta.Speed)
			var speeds, writes []string
			for _, row := range p.journal("settings_at_prompt") {
				speeds = append(speeds, row["model"].(string)+":"+row["fast"].(string))
			}
			for _, row := range p.journal("speed_write") {
				writes = append(writes, row["method"].(string)+":"+row["level"].(string))
			}
			_, inputs := p.piCalls(t)
			require.That(t, slices.Equal(inputs, []string{"check speed", "one turn", "restore shared", "new writer"}), inputs)
			require.That(t, slices.Equal(speeds, []string{"fixture-model:fast", "fixture-second:normal", "fixture-model:ultrafast", "fixture-model:ultrafast"}), speeds)
			require.That(t, slices.Equal(writes, []string{"codex-fast.apply:normal", "codex-fast.set:fast", "codex-fast.set:ultrafast", "codex-fast.apply:normal", "codex-fast.apply:ultrafast", "codex-fast.apply:ultrafast"}), writes)
			data, err := os.ReadFile(filepath.Join(p.owner.Root, "codex-fast.json"))
			require.NoError(t, err)
			var saved struct{ Level string }
			require.NoError(t, json.Unmarshal(data, &saved))
			require.That(t, saved.Level == "ultrafast", saved)
			_, err = os.Stat(filepath.Join(p.root, "secondary", "codex-fast.json"))
			require.That(t, os.IsNotExist(err), err)
		})
	}
}
