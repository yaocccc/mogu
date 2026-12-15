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
	"github.com/yaocccc/mogu/internal/require"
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
	require.NoError(t, err)
	return fixture{root: root, agent: agent}.serve(t, daemon.Config{Token: "secret", Cwd: root, AgentDir: agent, Pi: bin, IdleTimeout: idle})
}

func (f fixture) serve(t *testing.T, cfg daemon.Config) fixture {
	t.Helper()
	s, err := daemon.New(cfg)
	require.NoError(t, err)
	srv := httptest.NewServer(s.LocalHandler())
	t.Cleanup(func() { s.Close(); srv.Close() })
	f.s, f.url = s, "ws"+strings.TrimPrefix(srv.URL, "http")+proto.WSPath
	return f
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
	require.NoError(t, err)
	c.SetReadLimit(16 << 20)
	t.Cleanup(func() { c.CloseNow() })
	return &wire{t: t, c: c, replies: map[uint64]proto.Frame{}}
}
func (w *wire) send(method string, v any) uint64 {
	w.t.Helper()
	w.next++
	b, err := json.Marshal(v)
	require.NoError(w.t, err)
	if v == nil {
		b = nil
	}
	f, err := json.Marshal(proto.Frame{ID: w.next, Method: method, Params: b})
	require.NoError(w.t, err)
	ctx, cancel := context.WithTimeout(w.t.Context(), 2*time.Second)
	defer cancel()
	require.NoError(w.t, w.c.Write(ctx, websocket.MessageText, f))
	return w.next
}
func (w *wire) read() {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.t.Context(), 8*time.Second)
	defer cancel()
	_, b, err := w.c.Read(ctx)
	require.NoError(w.t, err)
	var f proto.Frame
	require.NoError(w.t, json.Unmarshal(b, &f))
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
				require.NoError(w.t, json.Unmarshal(f.Result, v))
			}
			return nil
		}
		w.read()
	}
}
func (w *wire) mustWait(id uint64, v any) {
	w.t.Helper()
	if err := w.wait(id, v); err != nil {
		w.t.Fatal(err)
	}
}
func (w *wire) call(method string, params, v any) {
	w.t.Helper()
	if e := w.wait(w.send(method, params), v); e != nil {
		w.t.Fatalf("%s: %s: %v", method, e.Code, e)
	}
}

// Decode each reply into a fresh value. Unmarshalling over an earlier
// result keeps omitted fields, even across reordered slices of sessions.
func callResult[T any](w *wire, method string, params any) (v T) {
	w.t.Helper()
	w.call(method, params, &v)
	return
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
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{})
	if opened.Session.Phase != proto.PhaseLive {
		w.t.Fatalf("new: %+v", opened)
	}
	return opened.Session
}
func (w *wire) snapshot(h string) proto.Snapshot {
	w.t.Helper()
	return callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: h})
}
func pidOf(t *testing.T, i proto.SessionInfo) int {
	n, err := strconv.Atoi(i.NativeID)
	require.NoError(t, err)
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
	require.Thatf(t, err != nil && resp.StatusCode == 401, "wrong token accepted: %v", err)
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, info.AgentDir == f.agent && info.Protocol == proto.Version, info)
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
				require.NoError(t, json.Unmarshal(ev.Data, &p))
				delta = delta || len(p.Deltas) > 0
				require.NoError(t, r.s.Apply(p))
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
	require.That(t, wb.Meta.Status == proto.StatusWaiting && len(wb.Meta.Dialogs) == 1, wb.Meta)
	a.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session})
	yes := true
	answer := proto.DialogResponse{Session: i.Session, Dialog: "fixture-dialog", Confirmed: &yes}
	a.call(proto.MethodSessionDialog, answer, nil)
	b.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	a.mustWait(promptID, nil)
	b.call(proto.MethodSessionUnsubscribe, ref, nil)
	a.events = nil
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	gone(t, pidOf(t, i))
	// A saved session stays a read-only view for its remaining subscriber and
	// leaves the running list; it is not closed.
	if hasEvent(a.events, proto.EventSessionClosed) || a.snapshot(i.Session).Meta.Phase != proto.PhaseCold {
		t.Fatal("closing Pi of a watched saved session dropped its view")
	}
	live := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
	require.Thatf(t, len(live.Sessions) == 0, "stopped session still listed as running: %+v", live)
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

// A regular file in place of the old registry makes access to files below
// it fail even as root. Operations must not remove or replace it either.
func blockOldSessionLocks(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, ".config", "mogu", "locks")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte("untouched"), 0600))
	t.Cleanup(func() {
		data, err := os.ReadFile(path)
		require.That(t, err == nil && string(data) == "untouched", err)
	})
}

func TestLegacyRenameDuringPiStartup(t *testing.T) {
	// Hold the resumed Pi before its first reply, without racing a timer.
	fake, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	t.Setenv("MOGU_TEST_FAKE_PI", fake)
	bin := filepath.Join(t.TempDir(), "pi")
	require.NoError(t, os.WriteFile(bin, []byte(`#!/bin/sh
while [ -e "$MOGU_TEST_DIR/gate" ]; do sleep .01; done
exec "$MOGU_TEST_FAKE_PI" "$@"
`), 0700))
	f := setupPi(t, 0, bin)
	a, b := f.connect(t), f.connect(t) // neither negotiates logicalSessionsV1
	i := saved(t, a)
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	ref := proto.SessionRef{Session: opened.Session.Session}
	before, err := os.ReadFile(i.File)
	require.NoError(t, err)
	gate := filepath.Join(f.root, "gate")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	t.Cleanup(func() { _ = os.Remove(gate) })
	start := a.send(proto.MethodSessionModels, ref)
	b.until(ref.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseStarting })
	rename := proto.SessionsRenameParams{File: i.File, Name: "new name"}
	b.fails(proto.CodeBusy, proto.MethodSessionsRename, rename)
	after, err := os.ReadFile(i.File)
	require.NoError(t, err)
	require.That(t, string(after) == string(before), "rename appended to the file during startup")

	require.NoError(t, os.Remove(gate))
	a.mustWait(start, nil)
	b.call(proto.MethodSessionsRename, rename, nil)
	require.That(t, commands(t, f.root, "set_session_name") == 1 && a.snapshot(ref.Session).Meta.Name == rename.Name, "live rename not confirmed by Pi")
}

func TestColdOpenMutationAndMethodsWithoutSessionLocks(t *testing.T) {
	f := setup(t, 0)
	blockOldSessionLocks(t, f.root)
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
	require.That(t, !cold.Meta.ReadOnly && cold.Meta.Owner == "" && !opened.Session.ReadOnly && opened.Session.Owner == "", cold.Meta)
	models := callResult[proto.ModelsResult](a, proto.MethodSessionModels, ref)
	require.That(t, len(models.Models) == 2, models)
	live := a.snapshot(ref.Session).Meta
	require.That(t, !live.ReadOnly && live.Owner == "" && live.Phase == proto.PhaseLive, live)
	a.call(proto.MethodSessionSetModel, proto.SetModelParams{Session: ref.Session, Provider: "test", ID: "fixture-second"}, nil)
	levels := callResult[proto.ThinkingLevelsResult](a, proto.MethodSessionThinkingLevels, ref)
	require.That(t, len(levels.Levels) != 0, levels)
	a.call(proto.MethodSessionSetThinking, proto.SetThinkingParams{Session: ref.Session, Level: "high"}, nil)
	a.call(proto.MethodSessionCommands, ref, nil)
	a.call(proto.MethodSessionCompact, proto.CompactParams{Session: ref.Session}, nil)
	a.call(proto.MethodSessionAbort, ref, nil)
	a.call(proto.MethodSessionDequeue, ref, nil)
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "new name"}, nil)
	snap := a.snapshot(ref.Session)
	require.That(t, snap.Meta.Name == "new name" && snap.Meta.Model.ID == "fixture-second" && snap.Meta.Thinking == "high", snap.Meta)
	list := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root})
	require.That(t, len(list.Sessions) == 1 && list.Sessions[0].Session == ref.Session, list)
	dirs := callResult[proto.DirsResult](a, proto.MethodSessionsDirs, proto.DirsParams{})
	require.That(t, reflect.DeepEqual(dirs.Dirs, []string{f.root}), dirs)
	a.call(proto.MethodFSDirs, proto.FSDirsParams{Path: "~/"}, nil)
	files := callResult[proto.FSFilesResult](a, proto.MethodFSFiles, proto.FSFilesParams{Session: ref.Session, Query: "wire.jsonl", Limit: 1})
	require.That(t, reflect.DeepEqual(files.Files, []string{"wire.jsonl"}), files)
	var draft proto.FSFilesResult // a draft: by cwd, no session
	a.call(proto.MethodFSFiles, proto.FSFilesParams{Cwd: f.root, Query: "wire.jsonl", Limit: 1}, &draft)
	require.That(t, reflect.DeepEqual(draft.Files, []string{"wire.jsonl"}), draft)
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: ref.Session}, nil)
	link := filepath.Join(filepath.Dir(i.File), "link.jsonl")
	require.NoError(t, os.Symlink(i.File, link))
	a.fails(proto.CodeBadRequest, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: link})
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "offline"}, nil)
	raw, err := os.ReadFile(i.File)
	require.That(t, err == nil && strings.Count(string(raw), `"name":"offline"`) == 1, "rename not applied exactly once")
	a.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: i.File}, nil)
	if _, err := os.Stat(i.File); !os.IsNotExist(err) {
		t.Fatal("file not deleted")
	}
}
func starts(t *testing.T, root string) int {
	b, err := os.ReadFile(filepath.Join(root, "wire.jsonl"))
	require.NoError(t, err)
	return strings.Count(string(b), `"kind": "start"`)
}
func TestIdleAndShutdown(t *testing.T) {
	f := setup(t, 100*time.Millisecond)
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	time.Sleep(250 * time.Millisecond)
	require.That(t, b.snapshot(i.Session).Meta.Phase == proto.PhaseLive, "released subscribed writer")
	b.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: i.Session}, nil)
	a.c.CloseNow()
	deadline := time.Now().Add(5 * time.Second)
	for {
		l := callResult[proto.SessionsLive](b, proto.MethodSessionsLive, nil)
		if len(l.Sessions) == 0 {
			break
		}
		require.Thatf(t, !time.Now().After(deadline), "idle reclaim timed out: %+v", l)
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
	require.NoError(t, err)
	_, err = fmt.Fprintln(file, `{"type":"extension_ui_request","id":"timed","method":"input","timeout":60}`)
	file.Close()
	require.NoError(t, err)
	saw := false
	for {
		a.read()
		ev := a.events[len(a.events)-1]
		if ev.Event != proto.EventSessionPatch {
			continue
		}
		var p proto.Patch
		require.NoError(t, json.Unmarshal(ev.Data, &p))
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
