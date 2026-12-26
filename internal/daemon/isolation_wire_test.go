//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Real stdio: a blocked metadata process cannot see later messages until the
// test releases its gate (or its owner cancels and reaps it). No clock-based
// simulated RPC success and no native execution methods on this peer.
const blockedModelPeer = `#!/usr/bin/env python3
import os,json,sys,time
from pathlib import Path
root=Path(os.environ['CODEX_HOME'])
for line in sys.stdin:
 f=json.loads(line); m=f['method']; p=f.get('params',{})
 if 'id' not in f: continue
 with (root/'calls').open('a') as out: print(m,file=out)
 if m=='initialize': v={'codexHome':str(root),'platformFamily':'unix','platformOs':'linux','userAgent':'fixture'}
 elif m=='model/list':
  while (root/'hold').exists(): time.sleep(.005)
  v={'data':[{'model':'fixture-model','displayName':'Slow','inputModalities':['text']}],'nextCursor':None}
 elif m=='thread/list':
  after=bool(p.get('cursor')); tid='located' if after else 'unlocated'
  v={'data':[{'id':tid,'sessionId':tid,'cwd':str(root.parent) if after else None,'source':'cli','ephemeral':False,'updatedAt':1}], 'nextCursor':None if after else 'next'}
 elif m=='thread/read': v={'thread':{'id':'unlocated','sessionId':'unlocated','cwd':None,'source':'cli','ephemeral':False,'turns':[]}}
 else: sys.exit(1)
 print(json.dumps({'id':f['id'],'result':v}),flush=True)
`

func TestAutoBackendSlowModelPreview(t *testing.T) {
	root, agent, _ := mixedBackendDirs(t, "agent")
	pi, codex := handoffPeerScripts(t)
	t.Setenv("PI_BIN", pi)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.NoError(t, os.Symlink(codex, filepath.Join(root, "codex")))
	require.NoError(t, os.Symlink(fakeAgyScript(t), filepath.Join(root, "agy")))
	require.NoError(t, os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli"), 0700))
	writeTransferModels(t, agent, 65536)

	// The cold network catalog takes longer than the normal directory budget.
	t.Setenv("FAKE_AGY_MODELS_DELAY", "0.25")
	cfg := daemon.Config{
		Token: "secret", Cwd: root, StateDir: filepath.Join(root, "state"),
		AutoBackends: true, NoPlanUsage: true,
	}
	daemon.SetConfigModelProbeBudgets(&cfg, 150*time.Millisecond, 5*time.Second)
	f := fixture{}.serve(t, cfg)
	pv := callResult[proto.ModelsPreviewResult](f.connect(t), proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: root})
	findRoute(t, pv.Routes, "pi", "fixture-model")
	findRoute(t, pv.Routes, "codex", "codex-fixture")
	neon := findRoute(t, pv.Routes, "agy", "gemini-4-neon")
	require.That(t, neon.Available && slices.Equal(neon.Thinking, []string{"low", "medium", "high", "xhigh"}), neon)
}

func TestMultiBackendIsolatedModelListWire(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	agent := filepath.Join(root, "pi")
	cx := filepath.Join(root, "cx")
	for _, d := range []string{agent, cx} {
		require.NoError(t, os.Mkdir(d, 0700))
	}
	env := map[string]string{
		"HOME":                root,
		"CODEX_HOME":          cx,
		"PI_CODING_AGENT_DIR": agent,
		"MOGU_TEST_DIR":       root,
	}
	bin := wrappedFixtureBin(t, root, "pi-iso", fixtureScript(t, fakeRPCScript), env)
	peerTarget := filepath.Join(root, "slow-peer")
	require.NoError(t, os.WriteFile(peerTarget, []byte(blockedModelPeer), 0700))
	peer := wrappedFixtureBin(t, root, "cx-iso", peerTarget, env)
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model"}, map[string]any{"id": "fixture-second"}}}}})
	cfg := daemon.Config{Token: "secret", StateDir: filepath.Join(root, "state"), Cwd: root, NoPlanUsage: true, BackendConfigs: []daemon.BackendConfig{{ID: "slow", Driver: "codex", Root: cx, Bin: peer, Enabled: true}, {ID: "pi", Driver: "pi", Root: agent, Bin: bin, Enabled: true}}}
	daemon.SetConfigHome(&cfg, root)
	daemon.SetConfigModelProbeBudgets(&cfg, 1500*time.Millisecond, 2*time.Second)
	f, _ := recoveryDaemon(t, cfg)
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	count := func(method string) int {
		raw, _ := os.ReadFile(filepath.Join(cx, "calls"))
		n := 0
		for _, m := range strings.Fields(string(raw)) {
			if m == method {
				n++
			}
		}
		return n
	}
	preview := proto.ModelsPreviewParams{Cwd: root}
	all := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, preview)
	var pi, second, slow string
	for _, r := range all.Routes {
		switch {
		case r.BackendID == "slow":
			slow = r.RouteID
		case r.Model == "fixture-model":
			pi = r.RouteID
		case r.Model == "fixture-second":
			second = r.RouteID
		}
	}
	require.That(t, slow != "" && pi != "" && second != "", all.Routes)
	o := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{RouteID: pi, CreationID: "healthy", Cwd: root})
	h := o.Session.Session
	a.snapshot(h)
	require.That(t, count("model/list") == 1, "create consulted unrelated model/list")
	// The same connection can subscribe and answer an approval while its preview
	// remains outstanding. Select and send each revalidate the Pi instance only.
	hold := filepath.Join(cx, "hold")
	require.NoError(t, os.WriteFile(hold, nil, 0600))
	picker := a.send(proto.MethodModelsPreview, preview)
	waitFor(t, time.Second, "native model/list entered", func() bool { return count("model/list") == 2 })
	submit := a.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: second, Intent: "next", OperationID: "ask-on-pi", Text: "/ask"})
	waitFor(t, time.Second, "Pi approval before hanging catalog returns", func() bool { return len(b.snapshot(h).Meta.Dialogs) == 1 })
	yes := true
	dialog := b.snapshot(h).Meta.Dialogs[0]
	a.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: dialog.ID, BindingEpoch: &dialog.BindingEpoch, Confirmed: &yes}, nil)
	var op proto.OperationStatus
	e := a.wait(submit, &op)
	require.That(t, e == nil && op.State == "completed" && op.RouteID == second, e, op)
	_, done := a.replies[picker]
	require.That(t, !done, "input/approval stalled behind preview")
	require.That(t, count("model/list") == 2, "dispatch consulted unrelated model/list")
	var partial proto.ModelsPreviewResult
	e = a.wait(picker, &partial)
	require.That(t, e == nil && len(partial.Routes) == 2 && !slices.ContainsFunc(partial.Routes, func(r proto.ModelRoute) bool { return r.BackendID != "pi" }),
		e, partial.Routes)
	// Cross-instance submission and session.models never consult the slow foreign instance.
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: slow, Intent: "next", OperationID: "wrong-owner", Text: "blocked"})
	var sessionModels proto.ModelsResult
	b.call(proto.MethodSessionModels, proto.SessionRef{Session: h}, &sessionModels)
	require.That(t, len(sessionModels.Routes) == 2 && !slices.ContainsFunc(sessionModels.Routes, func(r proto.ModelRoute) bool { return r.BackendID != "pi" }), sessionModels.Routes)
	b.call(proto.MethodSessionModels, proto.SessionRef{Session: h}, nil)
	require.That(t, count("model/list") == 2, "session.models or foreign submit consulted slow backend")
	require.NoError(t, os.Remove(hold))
	meta := a.snapshot(h).Meta
	require.That(t, meta.Model.ID == "fixture-second" && count("turn/start") == 0, meta.Model)
	var unknown, located proto.SessionSummary
	waitFor(t, time.Second, "unlocated and following native page", func() bool {
		list := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{})
		for _, r := range list.Sessions {
			if r.Source == "slow" {
				if r.Cwd == "" {
					unknown = r
				} else if r.Cwd == root {
					located = r
				}
			}
		}
		return located.LogicalID != "" && unknown.LogicalID != ""
	})
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: unknown.LogicalID}, &o)
	require.That(t, o.Session.Cwd == "" && o.Session.ReadOnly && o.Session.LogicalID != located.LogicalID, o)
	before := count("model/list")
	a.fails(proto.CodeUnavailable, proto.MethodSessionModels, proto.SessionRef{Session: o.Session.Session})
	a.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, proto.SubmitParams{Session: o.Session.Session, RouteID: pi, Intent: "next", OperationID: "unlocated", Text: "blocked"})
	require.That(t, before == count("model/list") && count("thread/start") == 0 && count("thread/resume") == 0 && count("turn/start") == 0,
		"unlocated row acquired a writer")
}
