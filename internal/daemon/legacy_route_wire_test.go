//go:build linux

package daemon_test

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func legacyPair(t *testing.T, f fixture) (*wire, *wire, proto.SessionInfo, proto.ModelRoute) {
	t.Helper()
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	b.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	var o proto.SessionOpened
	b.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &o)
	var models proto.ModelsResult
	b.call(proto.MethodSessionModels, proto.SessionRef{Session: i.Session}, &models)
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
	fake, e := filepath.Abs("../../tests/fake_rpc.py")
	if e != nil {
		t.Fatal(e)
	}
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
	if e = os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	f := setupPi(t, 0, bin)
	a, b, h, r := legacyPair(t, f)
	setter := a.send(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: h.Session, Level: "high"})
	waitFor(t, 3*time.Second, "native setter response held", func() bool { _, e := os.Stat(filepath.Join(f.root, "holding")); return e == nil })
	var v proto.SelectionResult
	b.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &h.SelectionVersion}, &v)
	if e = os.WriteFile(filepath.Join(f.root, "release"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	if err := a.wait(setter, nil); err == nil || err.Reason != "selection_conflict" {
		t.Fatal(err)
	}
	s := b.snapshot(h.Session)
	if s.Meta.SelectedRoute != r.RouteID || s.Meta.SelectionVersion != v.SelectionVersion || s.Meta.Thinking != "high" {
		t.Fatal(s.Meta)
	}
	a.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: h.File})
	a.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: h.Session, Text: "never send"})
	var l proto.SessionsLive
	a.call(proto.MethodSessionsLive, nil, &l)
	if len(l.Sessions) != 0 {
		t.Fatal(l)
	}
}

func TestMultiBackendConfirmedRoutedPiRestoresLegacy(t *testing.T) {
	f := setup(t, 0)
	a, b, h, r := legacyPair(t, f)
	var v proto.SelectionResult
	b.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &h.SelectionVersion}, &v)
	var op proto.OperationStatus
	b.call(proto.MethodSessionSubmit, proto.SubmitParams{OperationID: "native", Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &v.SelectionVersion, Intent: "next", Text: "test"}, &op)
	waitFor(t, 5*time.Second, "routed operation terminal", func() bool {
		b.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: "native"}, &op)
		return op.State == "completed"
	})
	// operations.get reads the durable ledger directly. Round-trip through
	// the actor as well before asserting its published live projection.
	var o proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: h.File}, &o)
	if o.Session.Session != h.Session {
		t.Fatal(o)
	}
	var l proto.SessionsLive
	a.call(proto.MethodSessionsLive, nil, &l)
	if len(l.Sessions) != 1 || l.Sessions[0].Session != h.Session {
		t.Fatal(l)
	}
	a.call(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: o.Session.Session, Level: "high"}, nil)
	s := b.snapshot(h.Session)
	if s.Meta.SelectedRoute != r.RouteID || s.Meta.SelectedThinking != "high" || s.Meta.SelectionVersion <= v.SelectionVersion || starts(t, f.root) != 1 {
		t.Fatal(s.Meta)
	}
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
				if version <= h.SelectionVersion || s.Meta.SelectedRoute != r.RouteID {
					t.Fatal(s.Meta)
				}
			} else {
				var v proto.SelectionResult
				routed.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: h.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &h.SelectionVersion}, &v)
				version = v.SelectionVersion
			}
			var l proto.SessionsLive
			old.call(proto.MethodSessionsLive, nil, &l)
			if (len(l.Sessions) == 1) != applied {
				t.Fatal(l)
			}
			old.c.CloseNow()
			routed.c.CloseNow()
			if e := f.s.Close(); e != nil {
				t.Fatal(e)
			}
			bin, e := filepath.Abs("../../tests/fake_rpc.py")
			if e != nil {
				t.Fatal(e)
			}
			s, e := daemon.New(daemon.Config{Token: "secret", Cwd: f.root, AgentDir: f.agent, StateDir: filepath.Join(f.root, "state"), Pi: bin})
			if e != nil {
				t.Fatal(e)
			}
			srv := httptest.NewServer(s.LocalHandler())
			t.Cleanup(func() { s.Close(); srv.Close() })
			second := fixture{f.root, f.agent, "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath, s}
			a, b := second.connect(t), second.connect(t)
			enableLogical(b)
			var o proto.SessionOpened
			b.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID}, &o)
			if o.Session.SelectedRoute != r.RouteID || o.Session.SelectionVersion != version {
				t.Fatal(o)
			}
			alias := proto.SessionOpenParams{File: h.File}
			if !applied {
				a.fails(proto.CodeUnavailable, proto.MethodSessionOpen, alias)
				a.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: h.File, Name: "not applied"})
				return
			}
			var oldOpen proto.SessionOpened
			a.call(proto.MethodSessionOpen, alias, &oldOpen)
			if o.Session.Session != oldOpen.Session.Session {
				t.Fatal(oldOpen)
			}
			// The fake process deliberately does not save model switches in its native
			// file. Its newly started get_state disagrees with the prior certificate.
			a.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: o.Session.Session, Text: "never send after drift"})
			if commands(t, second.root, "prompt") != 0 {
				t.Fatal("wrong-route prompt reached restarted Pi")
			}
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
			var opened proto.SessionOpened
			routed.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: h.File}, &opened)
			if opened.Session.Session != h.Session || opened.Session.LogicalID == "" {
				t.Fatalf("expected shared indexed handle, got %+v", opened.Session)
			}
			var models proto.ModelsResult
			routed.call(proto.MethodSessionModels, proto.SessionRef{Session: h.Session}, &models)
			var original, target proto.ModelRoute
			for _, r := range models.Routes {
				if r.Model == models.Current.ID {
					original = r
				} else {
					target = r
				}
			}
			if original.RouteID == "" || target.RouteID == "" {
				t.Fatal(models)
			}
			if setter == proto.MethodSessionSetModel {
				legacy.call(setter, proto.SetModelParams{Session: h.Session, Provider: target.Provider, ID: target.Model}, nil)
			} else {
				legacy.call(setter, proto.SetThinkingParams{Session: h.Session, Level: "high"}, nil)
			}
			snap := routed.snapshot(h.Session)
			if setter == proto.MethodSessionSetModel && snap.Meta.Model.ID != target.Model || setter == proto.MethodSessionSetThinking && snap.Meta.Thinking != "high" {
				t.Fatal("setter did not apply to the shared live binding")
			}
			v := proto.SelectRouteParams{Session: h.Session, RouteID: original.RouteID, ExpectedSelectionVersion: &opened.Session.SelectionVersion}
			err := routed.wait(routed.send(proto.MethodSessionSelectRoute, v), nil)
			if err == nil || err.Code != proto.CodeUnavailable || err.Reason != "selection_conflict" {
				t.Fatalf("stale selection version %d after confirmed %s: got %v, want unavailable/selection_conflict", opened.Session.SelectionVersion, setter, err)
			}
		})
	}
}
