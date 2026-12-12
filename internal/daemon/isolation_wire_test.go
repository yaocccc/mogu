//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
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

func TestMultiBackendIsolatedModelListWire(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "pi")
	cx := filepath.Join(root, "cx")
	for _, d := range []string{agent, cx} {
		if e := os.Mkdir(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", cx)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t.Setenv("MOGU_TEST_DIR", root)
	bin, e := filepath.Abs("../../tests/fake_rpc.py")
	if e != nil {
		t.Fatal(e)
	}
	peer := filepath.Join(root, "slow-peer")
	if e := os.WriteFile(peer, []byte(blockedModelPeer), 0700); e != nil {
		t.Fatal(e)
	}
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model"}, map[string]any{"id": "fixture-second"}}}}})
	f, _ := recoveryDaemon(t, daemon.Config{Token: "secret", StateDir: filepath.Join(root, "state"), Cwd: root, AgentDir: agent, NoPlanUsage: true, DefaultBackend: "pi", BackendConfigs: []daemon.BackendConfig{{ID: "slow", Driver: "codex", Root: cx, Bin: peer, Enabled: true}, {ID: "pi", Driver: "pi", Root: agent, Bin: bin, Enabled: true}}})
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
	var all proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, preview, &all)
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
	if slow == "" || pi == "" || second == "" {
		t.Fatal(all.Routes)
	}
	var o proto.SessionOpened
	a.call(proto.MethodSessionNew, proto.SessionNewParams{RouteID: pi, CreationID: "healthy", Cwd: root}, &o)
	h := o.Session.Session
	base := a.snapshot(h).Meta.SelectionVersion
	var version proto.SelectionResult
	selectRoute := func(id string, v uint64) proto.SelectRouteParams {
		return proto.SelectRouteParams{Session: h, RouteID: id, ExpectedSelectionVersion: &v}
	}
	if count("model/list") != 1 {
		t.Fatal("create consulted unrelated model/list")
	}
	// The same connection can subscribe and answer an approval while its preview
	// remains outstanding. Select and send each revalidate the Pi instance only.
	hold := filepath.Join(cx, "hold")
	if e := os.WriteFile(hold, nil, 0600); e != nil {
		t.Fatal(e)
	}
	picker := a.send(proto.MethodModelsPreview, preview)
	waitFor(t, time.Second, "native model/list entered", func() bool { return count("model/list") == 2 })
	a.call(proto.MethodSessionSelectRoute, selectRoute(second, base), &version)
	submit := a.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: second, Intent: "next", ExpectedSelectionVersion: &version.SelectionVersion, OperationID: "ask-on-pi", Text: "/ask"})
	waitFor(t, time.Second, "Pi approval before hanging catalog returns", func() bool { return len(b.snapshot(h).Meta.Dialogs) == 1 })
	yes := true
	epoch := b.snapshot(h).Meta.BindingEpoch
	a.call(proto.MethodSessionDialog, proto.DialogResponse{Session: h, Dialog: "fixture-dialog", BindingEpoch: &epoch, Confirmed: &yes}, nil)
	var op proto.OperationStatus
	if e := a.wait(submit, &op); e != nil || op.State != "accepted" || op.RouteID != second {
		t.Fatal(e, op)
	}
	if _, done := a.replies[picker]; done {
		t.Fatal("input/approval stalled behind preview")
	}
	if count("model/list") != 2 {
		t.Fatal("dispatch consulted unrelated model/list")
	}
	var partial proto.ModelsPreviewResult
	if e := a.wait(picker, &partial); e != nil || len(partial.Routes) != 2 || slices.ContainsFunc(partial.Routes, func(r proto.ModelRoute) bool { return r.BackendID != "pi" }) {
		t.Fatal(e, partial.Routes)
	}
	// A late success from the slow instance cannot overwrite another selection.
	late := a.send(proto.MethodSessionSelectRoute, selectRoute(slow, version.SelectionVersion))
	waitFor(t, time.Second, "native selection lookup entered", func() bool { return count("model/list") == 3 })
	latePicker := b.send(proto.MethodSessionModels, proto.SessionRef{Session: h})
	waitFor(t, time.Second, "session picker entered", func() bool { return count("model/list") == 4 })
	b.call(proto.MethodSessionSelectRoute, selectRoute(pi, version.SelectionVersion), &version)
	if e := os.Remove(hold); e != nil {
		t.Fatal(e)
	}
	if e := a.wait(late, nil); e == nil || !strings.Contains(fmt.Sprint(e), "selection_conflict") {
		t.Fatalf("late selection: %v", e)
	}
	if e := b.wait(latePicker, nil); e == nil || !strings.Contains(fmt.Sprint(e), "selection_conflict") {
		t.Fatalf("late picker: %v", e)
	}
	meta := a.snapshot(h).Meta
	if meta.SelectedRoute != pi || meta.SelectionVersion != version.SelectionVersion || count("turn/start") != 0 {
		t.Fatal(meta.SelectedRoute, meta.SelectionVersion)
	}
	var unknown, located proto.SessionSummary
	waitFor(t, time.Second, "unlocated and following native page", func() bool {
		var list proto.SessionsListResult
		a.call(proto.MethodSessionsList, proto.SessionsListParams{}, &list)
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
	if o.Session.Cwd != "" || !o.Session.ReadOnly || o.Session.LogicalID == located.LogicalID {
		t.Fatal(o)
	}
	before := count("model/list")
	a.fails(proto.CodeUnavailable, proto.MethodSessionModels, proto.SessionRef{Session: o.Session.Session})
	a.fails(proto.CodeUnavailable, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: o.Session.Session, RouteID: pi, ExpectedSelectionVersion: &o.Session.SelectionVersion})
	if before != count("model/list") || count("thread/start") != 0 || count("thread/resume") != 0 || count("turn/start") != 0 {
		t.Fatal("unlocated row acquired a writer")
	}
}
