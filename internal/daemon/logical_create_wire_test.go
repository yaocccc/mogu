//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// This test subprocess has two deliberate boundaries: native data can be
// visible before get_state is returned, or a live get_state receipt can be
// returned with no disk header. It never executes tools or calls a model.
const delayedPi = `#!/usr/bin/env python3
import os,json,pathlib,sys,time,threading
root=pathlib.Path(os.environ['MOGU_TEST_DIR']).resolve()
f=pathlib.Path(sys.argv[sys.argv.index('--session')+1]).resolve()
assert f.is_relative_to(root) and f.stat().st_size==0
id=str(os.getpid()); entries=[]
models=[{'provider':'test','id':'fixture-model','reasoning':True}]
model=None
def save():
    if not entries:
        entries.append({'type':'message','id':'u','message':{'role':'user','content':'fixture','timestamp':1}})
        with f.open('a') as out:
            for item in [{'type':'session','version':3,'id':id,'cwd':os.getcwd()}]+entries:
                out.write(json.dumps(item)+'\n')
if (root/'partial').exists():
    f.write_text('{"type":')
    def finish_header():
        while (root/'partial').exists(): time.sleep(.005)
        msg={'type':'message','id':'u','message':{'role':'user','content':'fixture','timestamp':1}}
        entries.append(msg)
        with f.open('a') as out:
            out.write('"session","version":3,"id":'+json.dumps(id)+',"cwd":'+json.dumps(os.getcwd())+'}\n'+json.dumps(msg)+'\n')
    threading.Thread(target=finish_header,daemon=True).start()
if (root/'gate').exists():
    save()
    (root/'waiting').write_text(str(f))
    while (root/'gate').exists(): time.sleep(.005)
for line in sys.stdin:
    q=json.loads(line); typ=q['type']; data={}; ok=True
    if typ=='get_state': data={'sessionFile':str(f),'sessionId':id,'cwd':os.getcwd(),'model':model,'thinkingLevel':'off','isStreaming':False,'isCompacting':False,'pendingMessageCount':0}
    elif typ=='get_available_models': data={'models':models}
    elif typ=='set_model':
        model=next(m for m in models if m['provider']==q['provider'] and m['id']==q['modelId'])
        data={'model':model}
    elif typ=='get_entries': data={'entries':entries,'leafId':'u' if entries else None}
    elif typ=='get_commands': data={'commands':[]}
    elif typ=='get_session_stats': data={'tokens':{'total':0},'cost':0}
    elif typ=='prompt': (root/('native-prompt-'+id)).touch(); save(); data={'disposition':'handled'}
    else: ok=False
    print(json.dumps({'type':'response','command':typ,'id':q['id'],'success':ok,'data':data,'error':'' if ok else 'Unsupported fake command: '+typ}),flush=True)
`

func delayedFixture(t *testing.T) fixture {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fixture")
	require.NoError(t, os.WriteFile(bin, []byte(delayedPi), 0700))
	return setupWith(t, bin, func(c *daemon.Config) { c.NoPlanUsage = true })
}
func TestMultiBackendCreateBeforeNativeReceipt(t *testing.T) {
	t.Parallel()
	f := delayedFixture(t)
	a, b := f.connectLogicalPair(t)
	gate := filepath.Join(f.root, "gate")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	t.Cleanup(func() { _ = os.Remove(gate) })
	req := a.send(proto.MethodSessionNew, a.piDraft())
	var file string
	waitFor(t, 5*time.Second, "native file before receipt", func() bool {
		p, e := os.ReadFile(filepath.Join(f.root, "waiting"))
		file = string(p)
		return e == nil && file != ""
	})
	// This record is in the same namespace AND cwd and ordered after the
	// in-flight native path. Seeing it in a complete scan proves a pass ran.
	sibling := filepath.Join(filepath.Dir(file), "zzz.jsonl")
	raw := fmt.Sprintf("{\"type\":\"session\",\"id\":\"independent\",\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"s\",\"message\":{\"role\":\"user\"}}\n", f.root)
	require.NoError(t, os.WriteFile(sibling, []byte(raw), 0600))
	b.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	waitFor(t, 5*time.Second, "complete scan while receipt withheld", func() bool {
		r := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, nil)
		require.That(t, len(r.Sessions) <= 1, "premature publication", r)
		return len(r.Discovery) == 1 && r.Discovery[0].Complete && len(r.Sessions) == 1 && r.Sessions[0].File == sibling
	})
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: file})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: file, Force: true})
	require.NoError(t, os.Remove(gate))
	var opened proto.SessionOpened
	a.mustWait(req, &opened)
	alias := callResult[proto.SessionOpened](b, proto.MethodSessionOpen, proto.SessionOpenParams{File: file})
	require.That(t, alias.Session.LogicalID != "" && alias.Session.LogicalID == opened.Session.LogicalID && alias.Session.Session == opened.Session.Session, alias, opened)
	rows := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, nil)
	require.That(t, len(rows.Sessions) == 2, rows)
}

func TestMultiBackendPartialPiHeader(t *testing.T) {
	t.Parallel()
	f := delayedFixture(t)
	a, b := f.connectLogicalPair(t)
	gate := filepath.Join(f.root, "partial")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	i := a.create()
	require.That(t, a.wait(a.send(proto.MethodSessionSubmit, a.submitParams(i, "not yet")), nil) != nil,
		"partial header authorized input")
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	require.NoError(t, os.Remove(gate))
	waitFor(t, 5*time.Second, "same live actor after partial header completed", func() bool {
		r := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, nil)
		return len(r.Sessions) == 1 && r.Sessions[0].Session == i.Session && r.Sessions[0].NativeID == i.NativeID && r.Sessions[0].LogicalID != ""
	})
	_, e := os.Stat(filepath.Join(f.root, "native-prompt-"+i.NativeID))
	require.That(t, os.IsNotExist(e), "replayed input", e)
}

func TestMultiBackendRenamedPiDraftCannotBind(t *testing.T) {
	t.Parallel()
	f := delayedFixture(t)
	a, b := f.connectLogicalPair(t)
	i := a.create()
	moved := filepath.Join(filepath.Dir(i.File), "elsewhere.jsonl")
	require.NoError(t, os.Rename(i.File, moved))
	raw := fmt.Sprintf("{\"type\":\"session\",\"id\":%q,\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"x\",\"message\":{\"role\":\"user\"}}\n", i.NativeID, f.root)
	for _, p := range []string{moved, i.File} {
		require.NoError(t, os.WriteFile(p, []byte(raw), 0600))
		b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: p})
		b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: p, Force: true})
	}
	require.That(t, a.wait(a.send(proto.MethodSessionSubmit, a.submitParams(i, "refuse")), nil) != nil, "replacement accepted")
	_, err := os.Stat(filepath.Join(f.root, "native-prompt-"+i.NativeID))
	require.That(t, os.IsNotExist(err), "unexpected native dispatch", err)
	ls := callResult[proto.SessionsListResult](b, proto.MethodSessionsList, nil)
	require.That(t, len(ls.Sessions) == 0, ls)
}

func TestMultiBackendDelayedPiDoubleDraft(t *testing.T) {
	t.Parallel()
	f := delayedFixture(t)
	a, b, watch := f.connect(t), f.connect(t), f.connect(t)
	x, y := a.create(), b.create()
	require.That(t, filepath.Dir(x.File) == filepath.Dir(y.File) && x.File != y.File, x, y)
	for _, i := range []proto.SessionInfo{x, y} {
		st, e := os.Stat(i.File)
		require.That(t, e == nil && st.Size() == 0, "not a delayed header", e)
	}
	rows := callResult[proto.SessionsListResult](watch, proto.MethodSessionsList, nil)
	require.That(t, len(rows.Sessions) == 0, "published empty draft", rows)
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: x.File})
	err := b.wait(b.send(proto.MethodSessionSubmit, b.submitParams(x, "not mine")), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "identity_pending", err)
	st, e := os.Stat(x.File)
	require.That(t, e == nil && st.Size() == 0, "foreign prompt wrote", e)
	// This fixture saves the header and acknowledges handled without
	// starting a native turn. No terminal event will follow.
	for w, i := range map[*wire]proto.SessionInfo{a: x, b: y} {
		q := w.submitParams(i, "owned")
		op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, q)
		require.That(t, op.OperationID == q.OperationID && op.State == "completed", op)
	}
	waitFor(t, 5*time.Second, "delayed append without native event", func() bool {
		rows = callResult[proto.SessionsListResult](watch, proto.MethodSessionsList, nil)
		return len(rows.Sessions) == 2
	})
	m := map[string]string{}
	for _, r := range rows.Sessions {
		m[r.File] = r.LogicalID
	}
	require.That(t, m[x.File] != "" && m[y.File] != "" && m[x.File] != m[y.File] && m[x.File] == x.LogicalID && m[y.File] == y.LogicalID, rows)
	for _, i := range []proto.SessionInfo{x, y} {
		got := callResult[proto.SessionOpened](watch, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m[i.File]})
		require.That(t, got.Session.Session == i.Session && got.Session.NativeID == i.NativeID, got, i)
	}
}

func TestMultiBackendCreateRecoveryBeforeDiscovery(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	agent, state := filepath.Join(root, "agent"), filepath.Join(root, "state")
	pending, other := filepath.Join(root, "pending"), filepath.Join(root, "unrelated")
	ns := filepath.Join(agent, "sessions")
	file := func(name, cwd string) string {
		t.Helper()
		dir := filepath.Join(ns, name)
		for _, p := range []string{dir, cwd} {
			require.NoError(t, os.MkdirAll(p, 0700))
		}
		path := filepath.Join(dir, name+".jsonl")
		require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf("{\"type\":\"session\",\"id\":%q,\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"u\",\"message\":{\"role\":\"user\",\"content\":\"fixture\"}}\n", name, cwd)), 0600))
		return path
	}
	uncertain := file("unknown", pending)
	otherFile := file("independent", other)
	index, err := catalog.Open(state, backend.IndexFormat())
	require.NoError(t, err)
	_, err = index.BeginCreate(t.Context(), catalog.Intent{OperationID: "unfinished", Instance: "pi", Kind: "pi", Namespace: ns, CWD: pending})
	require.NoError(t, index.Close())
	require.NoError(t, err)
	f, stop := startLogicalWire(t, daemon.Config{BackendConfigs: daemon.FixturePiBackend(agent, fixtureScript(t, fakeRPCScript)), Token: "secret", Cwd: root, StateDir: state, NoPlanUsage: true})
	t.Cleanup(stop)
	peer, observer := f.connectLogicalPair(t)
	var list proto.SessionsListResult
	for {
		list = callResult[proto.SessionsListResult](observer, proto.MethodSessionsList, nil)
		if len(list.Discovery) == 1 && list.Discovery[0].Complete {
			break
		}
		for !hasEvent(observer.events, proto.EventSessionsChanged) {
			observer.read()
		}
		observer.events = nil
	}
	require.Thatf(t, len(list.Sessions) == 1 && list.Sessions[0].File == otherFile, "recovery promoted ambiguous candidate or blocked unrelated cwd: %+v", list)
	peer.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: uncertain, Name: "must not write"})
	peer.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: uncertain, Force: true})
	peer.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: uncertain})
	require.That(t, len(liveList(observer)) == 0, "recovery started an execution session")
}
