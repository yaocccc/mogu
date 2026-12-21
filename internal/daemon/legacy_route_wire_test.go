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

func piRoutePair(t *testing.T, f fixture) (*wire, *wire, proto.SessionInfo, proto.ModelRoute) {
	t.Helper()
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	o := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	require.That(t, o.Session.Session == i.Session && o.Session.LogicalID != "" && o.Session.SelectedRoute == i.SelectedRoute, o)
	models := callResult[proto.ModelsResult](b, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	for _, r := range models.Routes {
		if r.Model != models.Current.ID {
			return a, b, o.Session, r
		}
	}
	t.Fatal("fixture missing second model")
	return nil, nil, i, proto.ModelRoute{}
}

func pickPiRoute(w *wire, h proto.SessionInfo, route, thinking string) proto.SessionInfo {
	w.t.Helper()
	v := callResult[proto.SelectionResult](w, proto.MethodSessionSelectRoute, proto.SelectRouteParams{
		Session: h.Session, RouteID: route, Thinking: thinking, ExpectedSelectionVersion: &h.SelectionVersion,
	})
	require.That(w.t, v.SelectionVersion > h.SelectionVersion, v)
	current := w.snapshot(h.Session).Meta.SessionInfo
	require.That(w.t, current.SelectionVersion == v.SelectionVersion && current.SelectedRoute == route && current.SelectedThinking == thinking, current)
	return current
}

// session.commands can acquire a direct Pi writer. Unlike session.models,
// it needs a pi_applied certificate for this generation of the selection.
func requirePiFenced(w *wire, h string) {
	w.t.Helper()
	err := w.wait(w.send(proto.MethodSessionCommands, proto.SessionRef{Session: h}), nil)
	require.That(w.t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "logical_session_required", err)
}

// Gate a native receipt after the effect, not before dispatch. A different
// WebSocket can commit a selection while this actor awaits the old reply.
func TestMultiBackendPiLateReceipt(t *testing.T) {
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
	a, b, h, r := piRoutePair(t, f)
	frozen := pickPiRoute(a, h, h.SelectedRoute, "high")
	input := submitParams(frozen, "frozen settings")
	pending := a.send(proto.MethodSessionSubmit, input)
	waitFor(t, 3*time.Second, "native setter response held", func() bool { _, e := os.Stat(filepath.Join(f.root, "holding")); return e == nil })
	current := pickPiRoute(b, frozen, r.RouteID, "")
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "release"), nil, 0600))
	var op proto.OperationStatus
	a.mustWait(pending, &op)
	require.That(t, op.State == "accepted" && op.OperationID == input.OperationID, op)
	a.waitCompleted(t, &op, input.OperationID, 5*time.Second, "frozen turn settled")
	require.That(t, op.RouteID == frozen.SelectedRoute && op.SelectionVersion == frozen.SelectionVersion && op.Thinking == "high", op)
	row, ok := promptSettings(t, f.root)
	require.That(t, ok && row.Model == "fixture-model" && row.Thinking == "high" && commands(t, f.root, "prompt") == 1, row)
	s := b.snapshot(h.Session)
	require.That(t, s.Meta.SelectedRoute == r.RouteID && s.Meta.SelectionVersion == current.SelectionVersion && s.Meta.SelectedThinking == "" && s.Meta.Thinking == "high", s.Meta)
	// The late receipt is valid for its frozen turn, not for the newer selection.
	requirePiFenced(a, h.Session)
}

func TestMultiBackendConfirmedPiSelection(t *testing.T) {
	for _, field := range []string{"model", "thinking"} {
		t.Run(field, func(t *testing.T) {
			f := setup(t, 0)
			a, b, h, r := piRoutePair(t, f)
			route, level := r.RouteID, ""
			if field == "thinking" {
				route, level = h.SelectedRoute, "high"
			}
			selected := pickPiRoute(a, h, route, level)
			requirePiFenced(b, h.Session)
			op := a.turn(selected, "test")
			b.waitCompleted(t, &op, op.OperationID, 5*time.Second, "routed operation terminal")
			o := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID})
			require.That(t, o.Session.Session == h.Session && o.Session.SelectionVersion == selected.SelectionVersion, o)
			b.call(proto.MethodSessionCommands, proto.SessionRef{Session: h.Session}, nil)
			l := liveList(b)
			require.That(t, len(l) == 1 && l[0].Session == h.Session && starts(t, f.root) == 1, l)
			m := b.snapshot(h.Session).Meta
			require.That(t, m.SelectedRoute == route && m.SelectedThinking == level, m)
			if field == "model" {
				require.That(t, m.Model.ID == r.Model && m.Model.Provider == r.Provider, m)
			} else {
				require.That(t, m.Thinking == level, m)
			}
			stale := proto.SelectRouteParams{Session: h.Session, RouteID: h.SelectedRoute, ExpectedSelectionVersion: &h.SelectionVersion}
			err := b.wait(b.send(proto.MethodSessionSelectRoute, stale), nil)
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "selection_conflict", err)
		})
	}
}

func TestMultiBackendPiAppliedRestart(t *testing.T) {
	for _, applied := range []bool{false, true} {
		t.Run(fmt.Sprint(applied), func(t *testing.T) {
			f := setupWith(t, "", func(cfg *daemon.Config) { cfg.StateDir = filepath.Join(cfg.Cwd, "state") })
			a, b, h, r := piRoutePair(t, f)
			selected := pickPiRoute(b, h, r.RouteID, "")
			if applied {
				op := b.turn(selected, "apply before restart")
				b.waitCompleted(t, &op, op.OperationID, 5*time.Second, "Pi route applied")
				a.call(proto.MethodSessionCommands, proto.SessionRef{Session: h.Session}, nil)
			} else {
				requirePiFenced(a, h.Session)
			}
			a.c.CloseNow()
			b.c.CloseNow()
			require.NoError(t, f.s.Close())
			second := f.serve(t, daemon.Config{Token: "secret", Cwd: f.root, StateDir: filepath.Join(f.root, "state"), BackendConfigs: daemon.FixturePiBackend(f.agent, fixtureScript(t, fakeRPCScript))})
			w := second.connect(t)
			o := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID})
			require.That(t, o.Session.SelectedRoute == r.RouteID && o.Session.SelectionVersion == selected.SelectionVersion, o)
			if !applied {
				requirePiFenced(w, o.Session.Session)
				require.That(t, starts(t, f.root) == 1 && commands(t, f.root, "prompt") == 0, "unapplied route started Pi")
				return
			}
			// The certificate permits startup, but the fixture does not persist
			// model switches. The first get_state must revoke it before reuse.
			w.call(proto.MethodSessionCommands, proto.SessionRef{Session: o.Session.Session}, nil)
			m := w.snapshot(o.Session.Session).Meta
			require.That(t, m.Model.ID == "fixture-model" && m.SelectedRoute == r.RouteID && m.ActiveRoute == "", m)
			requirePiFenced(w, o.Session.Session)
			require.That(t, starts(t, f.root) == 2 && commands(t, f.root, "prompt") == 1, "unexpected replay after drift")
		})
	}
}
