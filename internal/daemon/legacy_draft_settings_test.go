//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A client without modelRoutes may ask for a model, a level, both or
// neither. Each requested field must match the final identity-checked
// get_state; an unrequested one is not checked, even if get_state omits it.
func TestLegacyDraftConfirmsRequestedSettings(t *testing.T) {
	low := map[string]any{"thinkingLevel": "low"}
	otherModel := map[string]any{"model": map[string]string{"provider": "test", "id": "fixture-model"}}
	noLevel := map[string]any{"thinkingLevel": nil}
	noModel := map[string]any{"model": nil}
	for _, tc := range []struct {
		name            string
		model, thinking string
		state           map[string]any
		ok              bool
	}{
		{"none", "", "", nil, true},
		{"thinking", "", "high", nil, true},
		{"thinking_mismatch", "", "high", low, false},
		{"thinking_missing", "", "high", noLevel, false},
		{"thinking_without_model", "", "high", noModel, true},
		{"model", "fixture-second", "", nil, true},
		{"model_mismatch", "fixture-second", "", otherModel, false},
		{"model_missing", "fixture-second", "", noModel, false},
		{"model_without_level", "fixture-second", "", noLevel, true},
		{"both", "fixture-second", "high", nil, true},
		{"both_level_mismatch", "fixture-second", "high", low, false},
	} {
		for _, events := range []string{"0", "1"} {
			t.Run(tc.name+"/events="+events, func(t *testing.T) {
				t.Setenv("MOGU_TEST_THINKING_EVENTS", events)
				bin, err := filepath.Abs("../../tests/fake_daemon_cases.py")
				require.NoError(t, err)
				e := edgeBackendFixture(t, false, func(c *daemon.Config) { c.BackendConfigs[0].Bin = bin })
				if tc.state != nil {
					e.proxy(t, map[string]any{"state": tc.state})
				}
				w := e.connect(t)
				v := proto.SessionNewParams{Cwd: e.root, Thinking: tc.thinking}
				if tc.model != "" {
					v.Provider, v.ModelID = "test", tc.model
				}
				var o proto.SessionOpened
				failure := w.wait(w.send(proto.MethodSessionNew, v), &o)
				setModel, setThinking := 0, 0
				if tc.model != "" {
					setModel = 1
				}
				if tc.thinking != "" {
					setThinking = 1
				}
				// Never repeat a setter, restart the writer or send a prompt.
				require.That(t, commands(t, e.root, "set_model") == setModel && commands(t, e.root, "set_thinking_level") == setThinking, "setters")
				require.That(t, starts(t, e.root) == 1, "writer restarted")
				_, inputs := e.piCalls(t)
				require.That(t, len(inputs) == 0, inputs)
				if !tc.ok {
					require.That(t, failure != nil && failure.Code == proto.CodeUnknown, failure)
					return
				}
				require.That(t, failure == nil, failure)
				m := w.snapshot(o.Session.Session).Meta
				require.That(t, tc.model == "" || m.Model.Provider == "test" && m.Model.ID == tc.model, m.Model)
				require.That(t, tc.thinking == "" || m.Thinking == tc.thinking, m.Thinking)
			})
		}
	}
}
