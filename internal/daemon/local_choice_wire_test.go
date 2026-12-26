//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestIndependentTurnSettingsAndReplay(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	a, b, initial, other := piRoutePair(t, f)
	first := a.submitParams(initial, "first model")
	first.Thinking = "low"
	second := b.submitParams(initial, "second model")
	second.RouteID, second.Thinking = other.RouteID, "high"
	var done proto.OperationStatus
	for i, in := range []proto.SubmitParams{first, second} {
		w := []*wire{a, b}[i]
		op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, in)
		require.That(t, op.State == "accepted" && op.RouteID == in.RouteID && op.Thinking == in.Thinking, op)
		w.waitCompleted(t, &op, in.OperationID, 5*time.Second, "input settled")
		if i == 0 {
			done = op
		}
	}
	replay := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, first)
	require.That(t, replay == done, replay, done)
	changed := first
	changed.Thinking = "high"
	a.fails(proto.CodeConflict, proto.MethodSessionSubmit, changed)
	changed = first
	changed.Speed = "fast"
	a.fails(proto.CodeConflict, proto.MethodSessionSubmit, changed)

	var settings [][2]any
	for _, row := range edgeRows(t, filepath.Join(f.root, "wire.jsonl")) {
		if row["kind"] == "settings_at_prompt" {
			settings = append(settings, [2]any{row["model"], row["thinking"]})
		}
	}
	require.That(t, len(settings) == 2 && settings[0] == [2]any{"fixture-model", "low"} &&
		settings[1] == [2]any{"fixture-second", "high"} && commands(t, f.root, "prompt") == 2, settings)
}
