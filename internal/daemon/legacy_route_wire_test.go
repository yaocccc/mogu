//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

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
				e := piProxyFixture(t)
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

func legacyPair(t *testing.T, f fixture) (*wire, *wire, proto.SessionInfo, proto.ModelRoute) {
	t.Helper()
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	b.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	o := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	models := callResult[proto.ModelsResult](b, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	for _, r := range models.Routes {
		if r.Model != models.Current.ID {
			return a, b, o.Session, r
		}
	}
	t.Fatal("fixture missing second model")
	return nil, nil, i, proto.ModelRoute{}
}

// Gate a native receipt after the effect, not before dispatch. A different
// WebSocket can commit a selection while this actor awaits the old reply.
func TestMultiBackendLegacyLateReceipt(t *testing.T) {
	fake := fixtureScript(t, fakeRPCScript)
	bin := filepath.Join(t.TempDir(), "gate")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import json,os,pathlib,sys,subprocess,time
root=pathlib.Path(os.environ['MOGU_TEST_DIR']);p=subprocess.Popen([sys.executable,%q,*sys.argv[1:]],stdin=sys.stdin,stdout=subprocess.PIPE)
for line in p.stdout:
    v=json.loads(line)
    if v.get('command')=='set_thinking_level' and v.get('type')=='response':
        (root/'holding').touch()
        while not (root/'release').exists(): time.sleep(.005)
    sys.stdout.buffer.write(line);sys.stdout.buffer.flush()
`, fake)
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	f := setupPi(t, 0, bin)
	a, b, h, r := legacyPair(t, f)
	setter := a.send(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: h.Session, Level: "high"})
	waitFor(t, 3*time.Second, "native setter response held", func() bool { _, e := os.Stat(filepath.Join(f.root, "holding")); return e == nil })
	v := callResult[proto.SelectionResult](b, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &h.SelectionVersion})
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "release"), nil, 0600))
	err := a.wait(setter, nil)
	require.That(t, err != nil && err.Reason == "selection_conflict", err)
	s := b.snapshot(h.Session)
	require.That(t, s.Meta.SelectedRoute == r.RouteID && s.Meta.SelectionVersion == v.SelectionVersion && s.Meta.Thinking == "high", s.Meta)
	a.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: h.File})
	a.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: h.Session, Text: "never send"})
	l := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
	require.That(t, len(l.Sessions) == 0, l)
}

func TestMultiBackendConfirmedRoutedPiRestoresLegacy(t *testing.T) {
	f := setup(t, 0)
	a, b, h, r := legacyPair(t, f)
	v := callResult[proto.SelectionResult](b, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &h.SelectionVersion})
	op := callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, proto.SubmitParams{OperationID: "native", Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &v.SelectionVersion, Intent: "next", Text: "test"})
	b.waitCompleted(t, &op, "native", 5*time.Second, "routed operation terminal")
	// operations.get reads the durable ledger directly. Round-trip through
	// the actor as well before asserting its published live projection.
	o := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: h.File})
	require.That(t, o.Session.Session == h.Session, o)
	l := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
	require.That(t, len(l.Sessions) == 1 && l.Sessions[0].Session == h.Session, l)
	a.call(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: o.Session.Session, Level: "high"}, nil)
	s := b.snapshot(h.Session)
	require.That(t, s.Meta.SelectedRoute == r.RouteID && s.Meta.SelectedThinking == "high" && s.Meta.SelectionVersion > v.SelectionVersion && starts(t, f.root) == 1,
		s.Meta)
}

func TestMultiBackendPiAppliedRestart(t *testing.T) {
	for _, applied := range []bool{false, true} {
		t.Run(fmt.Sprint(applied), func(t *testing.T) {
			f := setupWith(t, "", func(cfg *daemon.Config) { cfg.StateDir = filepath.Join(cfg.Cwd, "state") })
			old, routed, h, r := legacyPair(t, f)
			var version uint64
			if applied {
				old.call(proto.MethodSessionSetModel, proto.SetModelParams{Session: h.Session, Provider: r.Provider, ID: r.Model}, nil)
				s := routed.snapshot(h.Session)
				version = s.Meta.SelectionVersion
				require.That(t, version > h.SelectionVersion && s.Meta.SelectedRoute == r.RouteID, s.Meta)
			} else {
				v := callResult[proto.SelectionResult](routed, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &h.SelectionVersion})
				version = v.SelectionVersion
			}
			l := callResult[proto.SessionsLive](old, proto.MethodSessionsLive, nil)
			require.That(t, (len(l.Sessions) == 1) == applied, l)
			old.c.CloseNow()
			routed.c.CloseNow()
			require.NoError(t, f.s.Close())
			second := f.serve(t, daemon.Config{Token: "secret", Cwd: f.root, AgentDir: f.agent, StateDir: filepath.Join(f.root, "state"), Pi: fixtureScript(t, fakeRPCScript)})
			a, b := second.connectLogicalPair(t)
			o := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID})
			require.That(t, o.Session.SelectedRoute == r.RouteID && o.Session.SelectionVersion == version, o)
			alias := proto.SessionOpenParams{File: h.File}
			if !applied {
				a.fails(proto.CodeUnavailable, proto.MethodSessionOpen, alias)
				a.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: h.File, Name: "not applied"})
				return
			}
			oldOpen := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, alias)
			require.That(t, o.Session.Session == oldOpen.Session.Session, oldOpen)
			// The fake process deliberately does not save model switches in its native
			// file. Its newly started get_state disagrees with the prior certificate.
			a.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: o.Session.Session, Text: "never send after drift"})
			require.That(t, commands(t, second.root, "prompt") == 0, "wrong-route prompt reached restarted Pi")
			a.fails(proto.CodeUnavailable, proto.MethodSessionOpen, alias)
		})
	}
}

// Hold a routed client's edit open while the legacy client changes the same
// Pi binding. Its stale edit must lose even after the setter's reply returned.
func TestMultiBackendLegacySetterInvalidatesStaleSelection(t *testing.T) {
	for _, setter := range []string{proto.MethodSessionSetModel, proto.MethodSessionSetThinking} {
		t.Run(setter, func(t *testing.T) {
			f := setup(t, 0)
			legacy, routed := f.connect(t), f.connect(t)
			h := legacy.create()
			routed.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
			opened := callResult[proto.SessionOpened](routed, proto.MethodSessionOpen, proto.SessionOpenParams{File: h.File})
			require.Thatf(t, opened.Session.Session == h.Session && opened.Session.LogicalID != "", "expected shared indexed handle, got %+v", opened.Session)
			models := callResult[proto.ModelsResult](routed, proto.MethodSessionModels, proto.SessionRef{Session: h.Session})
			var original, target proto.ModelRoute
			for _, r := range models.Routes {
				if r.Model == models.Current.ID {
					original = r
				} else {
					target = r
				}
			}
			require.That(t, original.RouteID != "" && target.RouteID != "", models)
			if setter == proto.MethodSessionSetModel {
				legacy.call(setter, proto.SetModelParams{Session: h.Session, Provider: target.Provider, ID: target.Model}, nil)
			} else {
				legacy.call(setter, proto.SetThinkingParams{Session: h.Session, Level: "high"}, nil)
			}
			snap := routed.snapshot(h.Session)
			require.That(t, !(setter == proto.MethodSessionSetModel && snap.Meta.Model.ID != target.Model) && !(setter == proto.MethodSessionSetThinking && snap.Meta.Thinking != "high"), "setter did not apply to the shared live binding")
			v := proto.SelectRouteParams{Session: h.Session, RouteID: original.RouteID, ExpectedSelectionVersion: &opened.Session.SelectionVersion}
			err := routed.wait(routed.send(proto.MethodSessionSelectRoute, v), nil)
			require.Thatf(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "selection_conflict",
				"stale selection version %d after confirmed %s: got %v, want unavailable/selection_conflict", opened.Session.SelectionVersion, setter, err)
		})
	}
}
