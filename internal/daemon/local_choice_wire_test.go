//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestLocalChoiceSurvivesSharedReselection(t *testing.T) {
	f := setup(t, 0)
	a, b, initial, other := piRoutePair(t, f)
	seen := a.snapshot(initial.Session).Meta
	require.That(t, seen.SelectionVersion == initial.SelectionVersion && seen.SelectedRoute != other.RouteID, seen, initial, other)
	local := localInput(seen, seen.SelectedRoute, "local", "use my choice")
	local.Thinking = "low"
	shared := pickPiRoute(b, initial, other.RouteID, "high")
	require.That(t, shared.SelectionVersion == seen.SelectionVersion+1, shared)

	// Even with the right shared route, the old version alone must fence a shared send.
	stale := submitParams(initial, "stale shared choice")
	stale.RouteID = shared.SelectedRoute
	err := a.wait(a.send(proto.MethodSessionSubmit, stale), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "selection_conflict", err)
	a.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: stale.OperationID})

	accepted := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, local)
	require.That(t, accepted.State == "accepted" && accepted.OperationID == local.OperationID && accepted.LogicalID == seen.LogicalID &&
		accepted.RouteID == local.RouteID && accepted.Thinking == local.Thinking && accepted.SelectionVersion == seen.SelectionVersion, accepted)
	var done proto.OperationStatus
	a.waitCompleted(t, &done, local.OperationID, 5*time.Second, "local choice completion")
	current := b.snapshot(initial.Session).Meta.SessionInfo
	reselected := pickPiRoute(b, current, other.RouteID, "high")
	replay := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, local)
	require.That(t, replay == done && replay.SelectionVersion == seen.SelectionVersion && replay.RouteID == local.RouteID && replay.Thinking == local.Thinking, replay, done)
	local.ExpectedSelectionVersion = &reselected.SelectionVersion
	a.fails(proto.CodeConflict, proto.MethodSessionSubmit, local)

	prompts, settings := 0, 0
	for _, row := range edgeRows(t, filepath.Join(f.root, "wire.jsonl")) {
		if cmd, ok := row["command"].(map[string]any); ok && cmd["type"] == "prompt" {
			prompts++
			require.That(t, cmd["message"] == local.Text, cmd)
		}
		if row["kind"] == "settings_at_prompt" {
			settings++
			require.That(t, row["model"] == "fixture-model" && row["thinking"] == local.Thinking, row)
		}
	}
	require.That(t, prompts == 1 && settings == 1, prompts, settings)
}
