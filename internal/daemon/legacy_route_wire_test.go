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
	require.That(t, o.Session.Session == i.Session && o.Session.LogicalID != "" && o.Session.NativeID == i.NativeID, o)
	models := callResult[proto.ModelsResult](b, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	for _, r := range models.Routes {
		if r.Model != models.Current.ID {
			return a, b, o.Session, r
		}
	}
	t.Fatal("fixture missing second model")
	return nil, nil, i, proto.ModelRoute{}
}

// A cold commands writer needs a verified native settings record.
func requirePiFenced(w *wire, h string) {
	w.t.Helper()
	err := w.wait(w.send(proto.MethodSessionCommands, proto.SessionRef{Session: h}), nil)
	require.That(w.t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "logical_session_required", err)
}

// Hold a native setter response after the effect. A different input cannot replace the in-flight settings.
func TestMultiBackendPiLateReceipt(t *testing.T) {
	t.Parallel()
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
	input := a.submitParams(h, "frozen settings")
	input.Thinking = "high"
	pending := a.send(proto.MethodSessionSubmit, input)
	waitFor(t, 3*time.Second, "native setter response held", func() bool { _, e := os.Stat(filepath.Join(f.root, "holding")); return e == nil })
	other := input
	other.RouteID = r.RouteID
	b.fails(proto.CodeConflict, proto.MethodSessionSubmit, other)
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "release"), nil, 0600))
	var op proto.OperationStatus
	a.mustWait(pending, &op)
	require.That(t, op.State == "accepted" && op.OperationID == input.OperationID, op)
	a.waitCompleted(t, &op, input.OperationID, 5*time.Second, "frozen turn settled")
	require.That(t, op.RouteID == input.RouteID && op.Thinking == "high", op)
	row, ok := promptSettings(t, f.root)
	require.That(t, ok && row.Model == "fixture-model" && row.Thinking == "high" && commands(t, f.root, "prompt") == 1, row)
	s := b.snapshot(h.Session)
	require.That(t, s.Meta.Model.ID == "fixture-model" && s.Meta.Thinking == "high", s.Meta)
	b.call(proto.MethodSessionCommands, proto.SessionRef{Session: h.Session}, nil)
}

func TestMultiBackendConfirmedPiSettings(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"model", "thinking"} {
		t.Run(field, func(t *testing.T) {
			f := setup(t, 0)
			a, b, h, r := piRoutePair(t, f)
			route, level := r.RouteID, ""
			if field == "thinking" {
				route, level = a.piRoute, "high"
			}
			in := a.submitParams(h, "test")
			in.RouteID, in.Thinking = route, level
			op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, in)
			b.waitCompleted(t, &op, op.OperationID, 5*time.Second, "routed operation terminal")
			o := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID})
			require.That(t, o.Session.Session == h.Session && o.Session.NativeID == h.NativeID, o)
			b.call(proto.MethodSessionCommands, proto.SessionRef{Session: h.Session}, nil)
			l := liveList(b)
			require.That(t, len(l) == 1 && l[0].Session == h.Session && starts(t, f.root) == 1, l)
			m := b.snapshot(h.Session).Meta
			require.That(t, op.RouteID == route && op.Thinking == level, op)
			if field == "model" {
				require.That(t, m.Model.ID == r.Model && m.Model.Provider == r.Provider, m)
			} else {
				require.That(t, m.Thinking == level, m)
			}
		})
	}
}

func TestMultiBackendPiAppliedRestart(t *testing.T) {
	t.Parallel()
	for _, applied := range []bool{false, true} {
		t.Run(fmt.Sprint(applied), func(t *testing.T) {
			t.Parallel()
			f := setupWith(t, "", func(cfg *daemon.Config) { cfg.StateDir = filepath.Join(cfg.Cwd, "state") })
			a, b, h, r := piRoutePair(t, f)
			if applied {
				in := a.submitParams(h, "apply before restart")
				in.RouteID = r.RouteID
				op := callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, in)
				b.waitCompleted(t, &op, op.OperationID, 5*time.Second, "Pi route applied")
				a.call(proto.MethodSessionCommands, proto.SessionRef{Session: h.Session}, nil)
			} else {
				requirePiFenced(a, h.Session)
			}
			a.c.CloseNow()
			b.c.CloseNow()
			require.NoError(t, f.s.Close())
			bin := wrappedFixtureBin(t, f.root, "pi-restart", fixtureScript(t, fakeRPCScript), map[string]string{
				"HOME":                f.root,
				"MOGU_TEST_DIR":       f.root,
				"PI_CODING_AGENT_DIR": f.agent,
			})
			cfg := daemon.Config{Token: "secret", Cwd: f.root, StateDir: filepath.Join(f.root, "state"), NoPlanUsage: true, BackendConfigs: daemon.FixturePiBackend(f.agent, bin)}
			daemon.SetConfigHome(&cfg, f.root)
			second := f.serve(t, cfg)
			w := second.connect(t)
			o := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID})
			require.That(t, o.Session.LogicalID == h.LogicalID && o.Session.Phase == proto.PhaseCold, o)
			if !applied {
				requirePiFenced(w, o.Session.Session)
				require.That(t, starts(t, f.root) == 1 && commands(t, f.root, "prompt") == 0, "unapplied route started Pi")
				return
			}
			// The certificate permits startup, but the fixture does not persist
			// model switches. The first get_state must revoke it before reuse.
			w.call(proto.MethodSessionCommands, proto.SessionRef{Session: o.Session.Session}, nil)
			m := w.snapshot(o.Session.Session).Meta
			require.That(t, m.Model.ID == "fixture-model" && m.ActiveRoute == "", m)
			requirePiFenced(w, o.Session.Session)
			require.That(t, starts(t, f.root) == 2 && commands(t, f.root, "prompt") == 1, "unexpected replay after drift")
		})
	}
}
