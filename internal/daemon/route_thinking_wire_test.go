//go:build linux

package daemon_test

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Pi re-derives the thinking level on set_model. A route asking for the
// level the old model already had must still set it after the switch.
func TestPiRouteSetsSameThinkingAfterModelSwitch(t *testing.T) {
	f := setup(t, 0)
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{
		map[string]any{"id": "fixture-model", "reasoning": true},
		map[string]any{"id": "fixture-second", "reasoning": true},
	}}}})
	w := f.connect(t)
	w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	require.That(t, len(preview.Routes) == 2, preview)
	a, b := preview.Routes[0], preview.Routes[1]
	require.That(t, a.Model == "fixture-model" && b.Model == "fixture-second", a, b)
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: a.RouteID, CreationID: "pi-draft", Cwd: f.root})
	m := w.snapshot(opened.Session.Session).Meta
	// fixture_rpc starts at medium; switching to the second model resets it.
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "model-thinking"), []byte(`{"fixture-second":"low"}`), 0600))
	var selection proto.SelectionResult
	w.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: m.Session, RouteID: b.RouteID, Thinking: "medium", ExpectedSelectionVersion: &m.SelectionVersion}, &selection)
	var op proto.OperationStatus
	w.call(proto.MethodSessionSubmit, proto.SubmitParams{OperationID: "same-level", RouteID: b.RouteID, Session: m.Session, ExpectedSelectionVersion: &selection.SelectionVersion, Intent: "next", Text: "fixture input"}, &op)
	require.That(t, op.State == "accepted", op)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if row, ok := promptSettings(t, f.root); ok {
			require.That(t, row.Model == b.Model && row.Thinking == "medium", row)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("prompt never reached Pi")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type promptSettingsRow struct{ Kind, Model, Thinking string }

func promptSettings(t *testing.T, root string) (promptSettingsRow, bool) {
	t.Helper()
	log, err := os.Open(filepath.Join(root, "wire.jsonl"))
	if os.IsNotExist(err) {
		return promptSettingsRow{}, false
	}
	require.NoError(t, err)
	defer log.Close()
	sc := bufio.NewScanner(log)
	for sc.Scan() {
		var row promptSettingsRow
		require.NoError(t, json.Unmarshal(sc.Bytes(), &row))
		if row.Kind == "settings_at_prompt" {
			return row, true
		}
	}
	require.NoError(t, sc.Err())
	return promptSettingsRow{}, false
}
