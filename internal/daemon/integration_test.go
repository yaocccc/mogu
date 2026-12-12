//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

type fixture struct {
	root, agent, url string
	s                *daemon.Server
}

func setup(t *testing.T, idle time.Duration) fixture {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	t.Setenv("HOME", root)
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t.Setenv("MOGU_STATE_DIR", filepath.Join(root, "state"))
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	if err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Config{Token: "secret", Cwd: root, AgentDir: agent, Pi: bin, IdleTimeout: idle})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.LocalHandler())
	t.Cleanup(func() { s.Close(); srv.Close() })
	return fixture{root, agent, "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath, s}
}

type wire struct {
	t       testing.TB
	c       *websocket.Conn
	next    uint64
	events  []proto.Frame
	replies map[uint64]proto.Frame
}

func (f fixture) connect(t testing.TB) *wire {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, f.url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer secret"}}})
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(16 << 20)
	t.Cleanup(func() { c.CloseNow() })
	return &wire{t: t, c: c, replies: map[uint64]proto.Frame{}}
}
func (w *wire) send(method string, v any) uint64 {
	w.t.Helper()
	w.next++
	b, err := json.Marshal(v)
	if err != nil {
		w.t.Fatal(err)
	}
	if v == nil {
		b = nil
	}
	f, err := json.Marshal(proto.Frame{ID: w.next, Method: method, Params: b})
	if err != nil {
		w.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(w.t.Context(), 2*time.Second)
	defer cancel()
	if err = w.c.Write(ctx, websocket.MessageText, f); err != nil {
		w.t.Fatal(err)
	}
	return w.next
}
func (w *wire) read() {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.t.Context(), 8*time.Second)
	defer cancel()
	_, b, err := w.c.Read(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	var f proto.Frame
	if err = json.Unmarshal(b, &f); err != nil {
		w.t.Fatal(err)
	}
	if f.Event != "" {
		w.events = append(w.events, f)
	} else {
		w.replies[f.ID] = f
	}
}
func (w *wire) wait(id uint64, v any) *proto.Error {
	w.t.Helper()
	for {
		if f, ok := w.replies[id]; ok {
			delete(w.replies, id)
			if f.Error != nil {
				return f.Error
			}
			if v != nil {
				if err := json.Unmarshal(f.Result, v); err != nil {
					w.t.Fatal(err)
				}
			}
			return nil
		}
		w.read()
	}
}
func (w *wire) call(method string, params, v any) {
	w.t.Helper()
	if e := w.wait(w.send(method, params), v); e != nil {
		w.t.Fatalf("%s: %s: %v", method, e.Code, e)
	}
}
func (w *wire) fails(code, method string, params any) {
	w.t.Helper()
	e := w.wait(w.send(method, params), nil)
	if e == nil || e.Code != code {
		w.t.Fatalf("%s: got %+v want %s", method, e, code)
	}
}
func (w *wire) create() proto.SessionInfo {
	w.t.Helper()
	var opened proto.SessionOpened
	w.call(proto.MethodSessionNew, proto.SessionNewParams{}, &opened)
	if opened.Session.Phase != proto.PhaseLive {
		w.t.Fatalf("new: %+v", opened)
	}
	return opened.Session
}
func (w *wire) snapshot(h string) proto.Snapshot {
	w.t.Helper()
	var s proto.Snapshot
	w.call(proto.MethodSessionSubscribe, proto.SessionRef{Session: h}, &s)
	return s
}
func pidOf(t *testing.T, i proto.SessionInfo) int {
	n, err := strconv.Atoi(i.NativeID)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
func gone(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("owned child %d still present: %v", pid, err)
	}
}
func stringify(v any) string { b, _ := json.Marshal(v); return string(b) }
func TestAuthAndDispatch(t *testing.T) {
	f := setup(t, 0)
	_, resp, err := websocket.Dial(t.Context(), f.url+"?token=wrong", nil)
	if err == nil || resp.StatusCode != 401 {
		t.Fatalf("wrong token accepted: %v", err)
	}
	w := f.connect(t)
	var info proto.DaemonInfo
	w.call(proto.MethodDaemonInfo, nil, &info)
	if info.AgentDir != f.agent || info.Protocol != proto.Version {
		t.Fatal(info)
	}
	w.fails(proto.CodeUnknownMethod, "made.up", nil)
	w.fails(proto.CodeBadRequest, proto.MethodSessionOpen, proto.SessionOpenParams{File: "/outside.jsonl"})
	w.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, proto.SessionRef{Session: "missing"})
}
func TestStreamSharedSnapshotAndDialog(t *testing.T) {
	f := setup(t, 0)
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil) // handshake and registration complete before creation
	i := a.create()
	ref := proto.SessionRef{Session: i.Session}
	s1, s2 := a.snapshot(i.Session), b.snapshot(i.Session)
	if !hasEvent(a.events, proto.EventSessionsLive) || !hasEvent(b.events, proto.EventSessionsLive) {
		t.Fatal("open handles not broadcast to unfiltered connections")
	}
	a.events, b.events = nil, nil
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "fixture"}, nil)
	for !hasEvent(a.events, proto.EventSessionsChanged) {
		a.read()
	}
	for _, r := range []struct {
		w *wire
		s *proto.Snapshot
	}{{a, &s1}, {b, &s2}} {
		want := r.w.snapshot(i.Session)
		delta := false
		for _, ev := range r.w.events {
			if ev.Event == proto.EventSessionPatch {
				var p proto.Patch
				if err := json.Unmarshal(ev.Data, &p); err != nil {
					t.Fatal(err)
				}
				delta = delta || len(p.Deltas) > 0
				if err := r.s.Apply(p); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !delta || r.s.Revision <= 1 || stringify(*r.s) != stringify(want) || !strings.Contains(stringify(want.Items), "Fixture prompt completed") {
			t.Fatalf("delta=%v revision=%d want=%d equality=%v", delta, r.s.Revision, want.Revision, stringify(*r.s) == stringify(want))
		}
	}
	// Leave a prompt waiting inside Pi and answer via the same connection. The
	// other subscriber sees the pending dialog and gets not_found for a late answer.
	a.events = nil
	promptID := a.send(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "/ask"})
	for !strings.Contains(stringify(a.events), "fixture-dialog") {
		a.read()
	}
	wb := b.snapshot(i.Session)
	if wb.Meta.Status != proto.StatusWaiting || len(wb.Meta.Dialogs) != 1 {
		t.Fatal(wb.Meta)
	}
	a.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session})
	yes := true
	answer := proto.DialogResponse{Session: i.Session, Dialog: "fixture-dialog", Confirmed: &yes}
	a.call(proto.MethodSessionDialog, answer, nil)
	b.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	if e := a.wait(promptID, nil); e != nil {
		t.Fatal(e)
	}
	b.call(proto.MethodSessionUnsubscribe, ref, nil)
	a.events = nil
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	gone(t, pidOf(t, i))
	// A saved session stays a read-only view for its remaining subscriber and
	// leaves the running list; it is not closed.
	if hasEvent(a.events, proto.EventSessionClosed) || a.snapshot(i.Session).Meta.Phase != proto.PhaseCold {
		t.Fatal("closing Pi of a watched saved session dropped its view")
	}
	var live proto.SessionsLive
	a.call(proto.MethodSessionsLive, nil, &live)
	if len(live.Sessions) != 0 {
		t.Fatalf("stopped session still listed as running: %+v", live)
	}
	a.call(proto.MethodSessionUnsubscribe, ref, nil)
	a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
}
func hasEvent(es []proto.Frame, name string) bool {
	for _, e := range es {
		if e.Event == name {
			return true
		}
	}
	return false
}
func TestColdOpenLockMutationAndMethods(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	p := pidOf(t, i)
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	gone(t, p)
	before := starts(t, f.root)
	var opened, again proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &opened)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File}, &again)
	ref := proto.SessionRef{Session: opened.Session.Session}
	cold := a.snapshot(ref.Session)
	if again.Session.Session != ref.Session || cold.Meta.Phase != proto.PhaseCold || len(cold.Items) == 0 || before != starts(t, f.root) {
		t.Fatal("opening history spawned Pi or lost its transcript")
	}
	release := externalLease(t, f.agent, i.File)
	a.fails(proto.CodeReadOnly, proto.MethodSessionModels, ref)
	if !a.snapshot(ref.Session).Meta.ReadOnly {
		t.Fatal("missing lock owner")
	}
	release()
	var models proto.ModelsResult
	a.call(proto.MethodSessionModels, ref, &models)
	if len(models.Models) != 2 {
		t.Fatal(models)
	}
	a.call(proto.MethodSessionSetModel, proto.SetModelParams{Session: ref.Session, Provider: "test", ID: "fixture-second"}, nil)
	var levels proto.ThinkingLevelsResult
	a.call(proto.MethodSessionThinkingLevels, ref, &levels)
	if len(levels.Levels) == 0 {
		t.Fatal(levels)
	}
	a.call(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: ref.Session, Level: "high"}, nil)
	a.call(proto.MethodSessionCommands, ref, nil)
	a.call(proto.MethodSessionCompact, proto.CompactParams{Session: ref.Session}, nil)
	a.call(proto.MethodSessionAbort, ref, nil)
	a.call(proto.MethodSessionDequeue, ref, nil)
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "new name"}, nil)
	snap := a.snapshot(ref.Session)
	if snap.Meta.Name != "new name" || snap.Meta.Model.ID != "fixture-second" || snap.Meta.Thinking != "high" {
		t.Fatal(snap.Meta)
	}
	var list proto.SessionsListResult
	a.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root}, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].Session != ref.Session {
		t.Fatal(list)
	}
	var dirs proto.DirsResult
	a.call(proto.MethodSessionsDirs, proto.DirsParams{}, &dirs)
	if !reflect.DeepEqual(dirs.Dirs, []string{f.root}) {
		t.Fatal(dirs)
	}
	a.call(proto.MethodFSDirs, proto.FSDirsParams{Path: "~/"}, nil)
	var files proto.FSFilesResult
	a.call(proto.MethodFSFiles, proto.FSFilesParams{Session: ref.Session, Query: "wire.jsonl", Limit: 1}, &files)
	if !reflect.DeepEqual(files.Files, []string{"wire.jsonl"}) {
		t.Fatal(files)
	}
	var draft proto.FSFilesResult // a draft: by cwd, no session
	a.call(proto.MethodFSFiles, proto.FSFilesParams{Cwd: f.root, Query: "wire.jsonl", Limit: 1}, &draft)
	if !reflect.DeepEqual(draft.Files, []string{"wire.jsonl"}) {
		t.Fatal(draft)
	}
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: ref.Session}, nil)
	link := filepath.Join(filepath.Dir(i.File), "link.jsonl")
	if err := os.Symlink(i.File, link); err != nil {
		t.Fatal(err)
	}
	a.fails(proto.CodeBadRequest, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: link})
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "offline"}, nil)
	a.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: i.File}, nil)
	if _, err := os.Stat(i.File); !os.IsNotExist(err) {
		t.Fatal("file not deleted")
	}
}
func starts(t *testing.T, root string) int {
	b, err := os.ReadFile(filepath.Join(root, "wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), `"kind": "start"`)
}
func TestIdleAndShutdown(t *testing.T) {
	f := setup(t, 100*time.Millisecond)
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	time.Sleep(250 * time.Millisecond)
	if b.snapshot(i.Session).Meta.Phase != proto.PhaseLive {
		t.Fatal("released subscribed writer")
	}
	b.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: i.Session}, nil)
	a.c.CloseNow()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var l proto.SessionsLive
		b.call(proto.MethodSessionsLive, nil, &l)
		if len(l.Sessions) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("idle reclaim timed out: %+v", l)
		}
		time.Sleep(30 * time.Millisecond)
	}
	gone(t, pidOf(t, i))
	// Nobody watched it: the reclaimed handle is gone, not left as a view.
	b.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, proto.SessionRef{Session: i.Session})
	j, k := b.create(), b.create()
	b.call(proto.MethodDaemonShutdown, nil, nil)
	select {
	case <-f.s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown ignored")
	}
	f.s.Close()
	gone(t, pidOf(t, j))
	gone(t, pidOf(t, k))
}
func TestExpiredDialog(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	file, err := os.OpenFile(filepath.Join(f.root, fmt.Sprintf("control-%d.jsonl", pidOf(t, i))), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintln(file, `{"type":"extension_ui_request","id":"timed","method":"input","timeout":60}`)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	saw := false
	for {
		a.read()
		ev := a.events[len(a.events)-1]
		if ev.Event != proto.EventSessionPatch {
			continue
		}
		var p proto.Patch
		if err = json.Unmarshal(ev.Data, &p); err != nil {
			t.Fatal(err)
		}
		if p.Meta == nil {
			continue
		}
		if len(p.Meta.Dialogs) > 0 {
			saw = true
		} else if saw {
			break
		}
	}
	a.fails(proto.CodeNotFound, proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: "timed", Cancelled: true})
}
