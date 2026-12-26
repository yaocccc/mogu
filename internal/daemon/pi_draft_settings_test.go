//go:build linux

package daemon_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func piDraftFixture(t *testing.T, extraEnv map[string]string) edgeFixture {
	t.Helper()
	env := map[string]string{"MOGU_TEST_RPC_OVERRIDES": "1"}
	for k, v := range extraEnv {
		env[k] = v
	}
	return refreshNoiseFixtureWithEnv(t, env)
}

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
	e.requirePiInputs(t)
}

func TestPiDraftConfirmsOvertakenSettings(t *testing.T) {
	t.Parallel()
	e := refreshNoiseFixtureWithEnv(t, map[string]string{"MOGU_TEST_THINKING_EVENTS": "1"})
	v := piDraftParams(t, e)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, v)
	checkPiDraftCalls(t, e, 2)
	m := e.w.snapshot(o.Session.Session).Meta
	require.That(t, m.Model.Provider == "test" && m.Model.ID == "fixture-model" && m.Thinking == v.Thinking, m)
	e.submitCompleted(t, m.Session, e.pi, "next", "first")
	e.requirePiInputs(t, "first")
	require.That(t, commands(t, e.root, "set_model") == 1 && commands(t, e.root, "set_thinking_level") == 1, "submit repeated settings")
	row, ok := promptSettings(t, e.root)
	require.That(t, ok && row.Model == m.Model.ID && row.Thinking == v.Thinking, row)
}

func TestPiDraftBoundsSettingsRetries(t *testing.T) {
	t.Parallel()
	e := refreshNoiseFixtureWithEnv(t, map[string]string{"MOGU_TEST_THINKING_EVENTS": "10"})
	v := piDraftParams(t, e)
	for range 2 { // a replay must not restart the writer or retry the setters
		err := e.w.wait(e.w.send(proto.MethodSessionNew, v), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "creation_unconfirmed", err)
	}
	checkPiDraftCalls(t, e, 3)
}

func TestPiDraftRejectsUnverifiedSettings(t *testing.T) {
	t.Parallel()
	for name, state := range map[string]any{
		"no_model":  map[string]any{"model": nil},
		"model":     map[string]any{"model": map[string]string{"provider": "test", "id": "fixture-second"}},
		"thinking":  map[string]any{"thinkingLevel": "low"},
		"overtaken": map[string]any{"thinkingLevel": "low"},
		"missing":   map[string]any{"thinkingLevel": nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reads := 1
			var env map[string]string
			if name == "missing" || name == "overtaken" {
				env = map[string]string{"MOGU_TEST_THINKING_EVENTS": "1"}
				// Only a complete overtaken read can justify a retry.
				if name == "overtaken" {
					reads++
				}
			}
			e := piDraftFixture(t, env)
			e.overrideRPC(t, map[string]any{"state": state})
			v := piDraftParams(t, e)
			failure := e.w.wait(e.w.send(proto.MethodSessionNew, v), nil)
			require.That(t, failure != nil && failure.Code == proto.CodeUnavailable && failure.Reason == "creation_unconfirmed", failure)
			checkPiDraftCalls(t, e, reads)
		})
	}
}

// Even when thinking is not selected, a routed draft needs a complete
// get_state to certify its model. It must not write a thinking level.
func TestPiDraftModelOnly(t *testing.T) {
	t.Parallel()
	for name, state := range map[string]map[string]any{
		"confirmed": nil,
		"different": {"model": map[string]string{"provider": "test", "id": "fixture-second"}},
		"missing":   {"model": nil},
		"no_level":  {"thinkingLevel": nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := piDraftFixture(t, nil)
			if state != nil {
				e.overrideRPC(t, map[string]any{"state": state})
			}
			v := piDraftParams(t, e)
			v.Thinking = ""
			var opened proto.SessionOpened
			err := e.w.wait(e.w.send(proto.MethodSessionNew, v), &opened)
			require.That(t, commands(t, e.root, "set_model") == 1 && commands(t, e.root, "set_thinking_level") == 0, "unexpected setters")
			require.That(t, starts(t, e.root) == 1, "writer restarted")
			e.requirePiInputs(t)
			if state != nil {
				require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "creation_unconfirmed", err)
				return
			}
			require.That(t, err == nil, err)
			m := e.w.snapshot(opened.Session.Session).Meta
			require.That(t, m.Model.Provider == "test" && m.Model.ID == "fixture-model", m)
		})
	}
}
