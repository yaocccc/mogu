//go:build linux

package daemon_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func piDraftParams(t *testing.T, e edgeFixture) proto.SessionNewParams {
	t.Helper()
	// The cold catalog must advertise the requested level before session.new.
	writeJSON(t, filepath.Join(e.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{
		map[string]any{"id": "fixture-model", "reasoning": true},
	}}}})
	return proto.SessionNewParams{CreationID: "pi-draft", RouteID: e.pi, Thinking: "high", Cwd: e.root}
}

func checkPiDraftCalls(t *testing.T, e edgeFixture, reads int) {
	t.Helper()
	var setters []string
	afterSetters := 0
	for _, row := range edgeRows(t, filepath.Join(e.root, "wire.jsonl")) {
		cmd, _ := row["command"].(map[string]any)
		switch cmd["type"] {
		case "set_model", "set_thinking_level":
			setters = append(setters, cmd["type"].(string))
		case "get_state":
			if len(setters) == 2 {
				afterSetters++
			}
		}
	}
	require.That(t, starts(t, e.root) == 1, "writer restarted")
	require.That(t, slices.Equal(setters, []string{"set_model", "set_thinking_level"}), setters)
	require.That(t, afterSetters == reads, afterSetters, reads)
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 0, inputs)
}

func TestPiDraftConfirmsOvertakenSettings(t *testing.T) {
	t.Setenv("MOGU_TEST_THINKING_EVENTS", "1")
	e := refreshNoiseFixture(t)
	v := piDraftParams(t, e)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v)
	checkPiDraftCalls(t, e, 2)
	m := e.w.snapshot(o.Session.Session).Meta
	require.That(t, m.Model.Provider == "test" && m.Model.ID == "fixture-model" && m.Thinking == v.Thinking, m)
	e.submit(m.Session, e.pi, "next", "first", m.SelectionVersion, "accepted")
	e.await(t, "next", "completed")
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first"}), inputs)
	require.That(t, commands(t, e.root, "set_model") == 1 && commands(t, e.root, "set_thinking_level") == 1, "submit repeated settings")
	row, ok := promptSettings(t, e.root)
	require.That(t, ok && row.Model == m.Model.ID && row.Thinking == v.Thinking, row)
}

func TestPiDraftBoundsSettingsRetries(t *testing.T) {
	t.Setenv("MOGU_TEST_THINKING_EVENTS", "10")
	e := refreshNoiseFixture(t)
	v := piDraftParams(t, e)
	for range 2 { // a replay must not restart the writer or retry the setters
		err := e.w.wait(e.w.send(proto.MethodSessionNew, v), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "creation_unconfirmed", err)
	}
	checkPiDraftCalls(t, e, 3)
}

func TestPiDraftRejectsUnverifiedSettings(t *testing.T) {
	for name, state := range map[string]any{
		"model":    map[string]any{"model": map[string]string{"provider": "test", "id": "fixture-second"}},
		"thinking": map[string]any{"thinkingLevel": "low"},
		"missing":  map[string]any{"thinkingLevel": nil},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "missing" {
				// An overtaken read without a live level cannot justify a retry.
				t.Setenv("MOGU_TEST_THINKING_EVENTS", "1")
			}
			bin, err := filepath.Abs("../../tests/fake_daemon_cases.py")
			require.NoError(t, err)
			e := edgeBackendFixture(t, false, func(c *daemon.Config) { c.BackendConfigs[0].Bin = bin })
			e.proxy(t, map[string]any{"state": state})
			v := piDraftParams(t, e)
			failure := e.w.wait(e.w.send(proto.MethodSessionNew, v), nil)
			require.That(t, failure != nil && failure.Reason == "creation_unconfirmed", failure)
			checkPiDraftCalls(t, e, 1)
		})
	}
}
