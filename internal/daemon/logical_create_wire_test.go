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
    if typ=='get_state': data={'sessionFile':str(f),'sessionId':id,'cwd':os.getcwd(),'isStreaming':False,'isCompacting':False,'pendingMessageCount':0}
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
	if err := os.WriteFile(bin, []byte(delayedPi), 0700); err != nil {
		t.Fatal(err)
	}
	return setupWith(t, bin, func(c *daemon.Config) { c.NoPlanUsage = true })
}
func TestMultiBackendCreateBeforeNativeReceipt(t *testing.T) {
	f := delayedFixture(t)
	a, b := f.connect(t), f.connect(t)
	enableLogical(b)
	gate := filepath.Join(f.root, "gate")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(gate) })
	req := a.send(proto.MethodSessionNew, proto.SessionNewParams{})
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
	if e := os.WriteFile(sibling, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	b.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	waitFor(t, 5*time.Second, "complete scan while receipt withheld", func() bool {
		var r proto.SessionsListResult
		b.call(proto.MethodSessionsList, nil, &r)
		if len(r.Sessions) > 1 {
			t.Fatal("premature publication", r)
		}
		return len(r.Discovery) == 1 && r.Discovery[0].Complete && len(r.Sessions) == 1 && r.Sessions[0].File == sibling
	})
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: file})
	b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: file, Force: true})
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	var opened proto.SessionOpened
	if e := a.wait(req, &opened); e != nil {
		t.Fatal(e)
	}
	var alias proto.SessionOpened
	b.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: file}, &alias)
	if alias.Session.LogicalID == "" || alias.Session.Session != opened.Session.Session {
		t.Fatal(alias, opened)
	}
	var rows proto.SessionsListResult
	b.call(proto.MethodSessionsList, nil, &rows)
	if len(rows.Sessions) != 2 {
		t.Fatal(rows)
	}
}

func TestMultiBackendPartialPiHeader(t *testing.T) {
	f := delayedFixture(t)
	a, b := f.connect(t), f.connect(t)
	enableLogical(b)
	gate := filepath.Join(f.root, "partial")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	i := a.create()
	if e := a.wait(a.send(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "not yet"}), nil); e == nil {
		t.Fatal("partial header authorized input")
	}
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	if e := os.Remove(gate); e != nil {
		t.Fatal(e)
	}
	waitFor(t, 5*time.Second, "same live actor after partial header completed", func() bool {
		var r proto.SessionsListResult
		b.call(proto.MethodSessionsList, nil, &r)
		return len(r.Sessions) == 1 && r.Sessions[0].Session == i.Session && r.Sessions[0].NativeID == i.NativeID && r.Sessions[0].LogicalID != ""
	})
	if _, e := os.Stat(filepath.Join(f.root, "native-prompt-"+i.NativeID)); !os.IsNotExist(e) {
		t.Fatal("replayed input", e)
	}
}

func TestMultiBackendRenamedPiDraftCannotBind(t *testing.T) {
	f := delayedFixture(t)
	a, b := f.connect(t), f.connect(t)
	enableLogical(b)
	i := a.create()
	moved := filepath.Join(filepath.Dir(i.File), "elsewhere.jsonl")
	if err := os.Rename(i.File, moved); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf("{\"type\":\"session\",\"id\":%q,\"cwd\":%q}\n{\"type\":\"message\",\"id\":\"x\",\"message\":{\"role\":\"user\"}}\n", i.NativeID, f.root)
	for _, p := range []string{moved, i.File} {
		if err := os.WriteFile(p, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: p})
		b.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: p, Force: true})
	}
	if err := a.wait(a.send(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "refuse"}), nil); err == nil {
		t.Fatal("replacement accepted")
	}
	if _, err := os.Stat(filepath.Join(f.root, "native-prompt-"+i.NativeID)); !os.IsNotExist(err) {
		t.Fatal("unexpected native dispatch", err)
	}
	var ls proto.SessionsListResult
	b.call(proto.MethodSessionsList, nil, &ls)
	if len(ls.Sessions) != 0 {
		t.Fatal(ls)
	}
}

func TestMultiBackendDelayedPiDoubleDraft(t *testing.T) {
	f := delayedFixture(t)
	a, b, watch := f.connect(t), f.connect(t), f.connect(t)
	enableLogical(watch)
	x, y := a.create(), b.create()
	if filepath.Dir(x.File) != filepath.Dir(y.File) || x.File == y.File {
		t.Fatal(x, y)
	}
	for _, i := range []proto.SessionInfo{x, y} {
		st, e := os.Stat(i.File)
		if e != nil || st.Size() != 0 {
			t.Fatal("not a delayed header", e)
		}
	}
	var rows proto.SessionsListResult
	watch.call(proto.MethodSessionsList, nil, &rows)
	if len(rows.Sessions) != 0 {
		t.Fatal("published empty draft", rows)
	}
	b.fails(proto.CodeUnavailable, proto.MethodSessionOpen, proto.SessionOpenParams{File: x.File})
	b.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: x.Session, Text: "not mine"})
	if st, e := os.Stat(x.File); e != nil || st.Size() != 0 {
		t.Fatal("foreign prompt wrote", e)
	}
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: x.Session, Text: "owned"}, nil)
	b.call(proto.MethodSessionPrompt, proto.PromptParams{Session: y.Session, Text: "owned"}, nil)
	waitFor(t, 5*time.Second, "delayed append without native event", func() bool {
		rows = proto.SessionsListResult{}
		watch.call(proto.MethodSessionsList, nil, &rows)
		return len(rows.Sessions) == 2
	})
	m := map[string]string{}
	for _, r := range rows.Sessions {
		m[r.File] = r.LogicalID
	}
	if m[x.File] == "" || m[y.File] == "" || m[x.File] == m[y.File] {
		t.Fatal(rows)
	}
	for _, i := range []proto.SessionInfo{x, y} {
		var got proto.SessionOpened
		watch.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m[i.File]}, &got)
		if got.Session.Session != i.Session || got.Session.NativeID != i.NativeID {
			t.Fatal(got, i)
		}
	}
}
