//go:build linux

package daemon_test

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type fixture struct {
	root, agent, url string
	s                *daemon.Server
}

const fakeRPCScript = "../../tests/fake_rpc.py"

func enableRPCOverrides(t *testing.T) {
	t.Helper()
	t.Setenv("MOGU_TEST_RPC_OVERRIDES", "1")
}

func fixtureScript(t testing.TB, path string) string {
	t.Helper()
	bin, err := filepath.Abs(path)
	require.NoError(t, err)
	return bin
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// wrappedFixtureBin writes a per-test /bin/sh launcher that exports test-scoped
// environment variables and execs target in place (preserving PID), avoiding
// process-global t.Setenv calls so fixture tests can run in parallel.
func wrappedFixtureBin(t testing.TB, dir, name, target string, env map[string]string) string {
	t.Helper()
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	for _, k := range keys {
		b.WriteString("export ")
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(shellQuote(env[k]))
		b.WriteByte('\n')
	}
	b.WriteString("exec ")
	b.WriteString(shellQuote(target))
	b.WriteString(" \"$@\"\n")
	bin := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(bin, []byte(b.String()), 0700))
	return bin
}

// withFixtureEnv layers additional environment variables onto every configured
// backend wrapper without touching process-global environment variables.
func withFixtureEnv(t testing.TB, c *daemon.Config, env map[string]string) {
	t.Helper()
	for i := range c.BackendConfigs {
		if c.BackendConfigs[i].Bin == "" {
			continue
		}
		name := "wrap-" + strconv.Itoa(i) + "-" + c.BackendConfigs[i].ID
		c.BackendConfigs[i].Bin = wrappedFixtureBin(t, c.Cwd, name, c.BackendConfigs[i].Bin, env)
	}
}

func fakePiHome(t *testing.T) (root, agent string) {
	t.Helper()
	root = t.TempDir()
	agent = filepath.Join(root, "agent")
	t.Setenv("HOME", root)
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	return root, agent
}

func setup(t *testing.T, idle time.Duration) fixture {
	t.Helper()
	return setupPi(t, idle, fakeRPCScript)
}

func setupPi(t *testing.T, idle time.Duration, pi string) fixture {
	t.Helper()
	return setupWith(t, pi, func(c *daemon.Config) { c.IdleTimeout = idle })
}

func setupWith(t *testing.T, pi string, edit func(*daemon.Config)) fixture {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	state := filepath.Join(root, "state")
	target := fixtureScript(t, cmp.Or(pi, fakeRPCScript))
	bin := wrappedFixtureBin(t, root, "pi-fixture", target, map[string]string{
		"HOME":                root,
		"MOGU_TEST_DIR":       root,
		"PI_CODING_AGENT_DIR": agent,
	})
	cfg := daemon.Config{
		Token:          "secret",
		Cwd:            root,
		StateDir:       state,
		NoPlanUsage:    true,
		BackendConfigs: daemon.FixturePiBackend(agent, bin),
	}
	daemon.SetConfigHome(&cfg, root)
	edit(&cfg)
	return fixture{root: root, agent: agent}.serve(t, cfg)
}

// newWireDaemon starts an isolated, parallel-safe daemon without t.Setenv or
// subprocess backends. Callers that need a backend pass cfg.Backends or
// explicit cfg.BackendConfigs with their own Root.
func newWireDaemon(t *testing.T, edit ...func(*daemon.Config)) fixture {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, "state")
	require.NoError(t, os.Mkdir(state, 0700))
	reg, err := driver.NewRegistry()
	require.NoError(t, err)
	cfg := daemon.Config{
		Token:       "secret",
		Cwd:         root,
		StateDir:    state,
		Backends:    reg,
		NoPlanUsage: true,
	}
	daemon.SetConfigHome(&cfg, root)
	for _, fn := range edit {
		if fn != nil {
			fn(&cfg)
		}
	}
	return fixture{root: root}.serve(t, cfg)
}

// Callers own the shutdown order and any explicit restart.
func (f fixture) listen(t testing.TB, cfg daemon.Config) (fixture, *httptest.Server) {
	t.Helper()
	s, err := daemon.New(cfg)
	require.NoError(t, err)
	srv := httptest.NewServer(s.LocalHandler())
	f.s, f.url = s, "ws"+strings.TrimPrefix(srv.URL, "http")+proto.WSPath
	return f, srv
}

func (f fixture) serve(t *testing.T, cfg daemon.Config) fixture {
	t.Helper()
	f, srv := f.listen(t, cfg)
	t.Cleanup(func() { f.s.Close(); srv.Close() })
	return f
}

type wire struct {
	t       testing.TB
	agent   string
	piRoute string
	c       *websocket.Conn
	next    uint64
	events  []proto.Frame
	replies map[uint64]proto.Frame
}

func (f fixture) connect(t testing.TB) *wire {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, f.url, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": []string{"Bearer secret"}},
		Subprotocols: []string{proto.RPCSubprotocol},
	})
	require.NoError(t, err)
	c.SetReadLimit(16 << 20)
	t.Cleanup(func() { c.CloseNow() })
	return &wire{t: t, agent: f.agent, c: c, replies: map[uint64]proto.Frame{}}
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
func readWireEvent[T any](w *wire, name string) (value T) {
	w.t.Helper()
	for {
		n := len(w.events)
		w.read()
		if len(w.events) > n && w.events[n].Event == name {
			require.NoError(w.t, json.Unmarshal(w.events[n].Data, &value))
			return
		}
	}
}

func (w *wire) readWireReply(id uint64) proto.Frame {
	w.t.Helper()
	for {
		if f, ok := w.replies[id]; ok {
			return f
		}
		w.read()
	}
}

func (w *wire) wait(id uint64, v any) *proto.Error {
	w.t.Helper()
	f := w.readWireReply(id)
	delete(w.replies, id)
	if f.Error == nil && v != nil {
		require.NoError(w.t, json.Unmarshal(f.Result, v))
	}
	return f.Error
}
func (w *wire) mustWait(id uint64, v any) {
	w.t.Helper()
	err := w.wait(id, v)
	require.That(w.t, err == nil, err)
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
	require.Thatf(w.t, e != nil && e.Code == code, "%s: got %+v want %s", method, e, code)
}

// piDraft uses the public catalog, including the test's own models when
// present. Do not start a writer or subscribe as a side effect of lookup.
func (w *wire) piDraft() proto.SessionNewParams {
	w.t.Helper()
	require.That(w.t, filepath.IsAbs(w.agent), "missing fixture agent")
	path := filepath.Join(w.agent, "models.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		require.NoError(w.t, os.MkdirAll(w.agent, 0700))
		require.NoError(w.t, os.WriteFile(path, []byte(`{"providers":{"test":{"models":[{"id":"fixture-model","reasoning":true},{"id":"fixture-second","reasoning":true}]}}}`), 0600))
	}
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, nil)
	for _, row := range preview.Routes {
		if row.Model == "fixture-model" && row.Available {
			w.piRoute = row.RouteID
			return proto.SessionNewParams{CreationID: rand.Text(), RouteID: row.RouteID}
		}
	}
	w.t.Fatalf("missing fixture-model: %+v", preview.Routes)
	return proto.SessionNewParams{}
}

func (w *wire) submitParams(i proto.SessionInfo, text string) proto.SubmitParams {
	w.t.Helper()
	if w.piRoute == "" {
		w.piDraft()
	}
	return proto.SubmitParams{OperationID: rand.Text(), Intent: "next", Text: text, Session: i.Session, RouteID: w.piRoute}
}

func (w *wire) turn(i proto.SessionInfo, text string) proto.OperationStatus {
	w.t.Helper()
	q := w.submitParams(i, text)
	op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, q)
	require.That(w.t, op.OperationID == q.OperationID && op.State == "accepted", op)
	return op
}

// Subscribed callers can wait for the settlement that follows acceptance
// before testing the next idle-only action.
func (w *wire) waitPiTurn(op proto.OperationStatus) {
	w.t.Helper()
	require.That(w.t, op.State == "accepted", op)
	for {
		done := readWireEvent[proto.OperationStatus](w, proto.EventSessionOperationChanged)
		if done.OperationID == op.OperationID {
			require.That(w.t, done.State == "completed", done)
			return
		}
	}
}

func (w *wire) secondPiInput(i proto.SessionInfo, text string) proto.SubmitParams {
	w.t.Helper()
	models := callResult[proto.ModelsResult](w, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	require.That(w.t, len(models.Models) == 2, models)
	for _, r := range models.Routes {
		if r.Available && r.Model == "fixture-second" {
			require.That(w.t, slices.Contains(r.Thinking, "high"), r)
			return proto.SubmitParams{Session: i.Session, RouteID: r.RouteID, Thinking: "high", OperationID: rand.Text(), Text: text, Intent: "next"}
		}
	}
	w.t.Fatalf("missing fixture-second: %+v", models.Routes)
	return proto.SubmitParams{}
}

func (w *wire) create() proto.SessionInfo {
	w.t.Helper()
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, w.piDraft())
	require.Thatf(w.t, opened.Session.Phase == proto.PhaseLive, "new: %+v", opened)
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
	err := syscall.Kill(pid, 0)
	require.Thatf(t, errors.Is(err, syscall.ESRCH), "owned child %d still present: %v", pid, err)
}
func stringify(v any) string { b, _ := json.Marshal(v); return string(b) }
func TestAuthAndDispatch(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	_, resp, err := websocket.Dial(t.Context(), f.url+"?token=wrong", &websocket.DialOptions{Subprotocols: []string{proto.RPCSubprotocol}})
	require.Thatf(t, err != nil && resp.StatusCode == 401, "wrong token accepted: %v", err)
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, info.AgentDir == f.agent && info.Protocol == proto.Version, info)
	w.fails(proto.CodeUnknownMethod, "made.up", nil)
	w.fails(proto.CodeBadRequest, proto.MethodSessionOpen, proto.SessionOpenParams{File: "/outside.jsonl"})
	w.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, proto.SessionRef{Session: "missing"})
}
func TestStreamSharedSnapshotAndDialog(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_ACK", "gated")
	f := setup(t, 0)
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil) // handshake and registration complete before creation
	i := a.create()
	ref := proto.SessionRef{Session: i.Session}
	s1, s2 := a.snapshot(i.Session), b.snapshot(i.Session)
	require.That(t, hasEvent(a.events, proto.EventSessionsLive) && hasEvent(b.events, proto.EventSessionsLive),
		"open handles not broadcast to unfiltered connections")
	a.events, b.events = nil, nil
	accepted := a.turn(i, "fixture")
	f.control(t, i, `{"type":"fixture_release_stream"}`)
	a.waitPiTurn(accepted)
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
	ask := a.submitParams(i, "/ask")
	promptID := a.send(proto.MethodSessionSubmit, ask)
	var pending proto.Dialog
	for pending.ID == "" {
		patch := readWireEvent[proto.Patch](a, proto.EventSessionPatch)
		if patch.Meta != nil && len(patch.Meta.Dialogs) > 0 {
			pending = patch.Meta.Dialogs[0]
		}
	}
	wb := b.snapshot(i.Session)
	require.That(t, wb.Meta.Status == proto.StatusWaiting && len(wb.Meta.Dialogs) == 1, wb.Meta)
	a.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session})
	yes := true
	require.That(t, pending.ID != "fixture-dialog" && pending.ID == wb.Meta.Dialogs[0].ID, pending)
	answer := proto.DialogResponse{Session: i.Session, Dialog: pending.ID, BindingEpoch: &pending.BindingEpoch, Confirmed: &yes}
	a.call(proto.MethodSessionDialog, answer, nil)
	b.fails(proto.CodeNotFound, proto.MethodSessionDialog, answer)
	var op proto.OperationStatus
	a.mustWait(promptID, &op)
	require.That(t, op.OperationID == ask.OperationID && op.State == "completed", op)
	b.call(proto.MethodSessionUnsubscribe, ref, nil)
	a.events = nil
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	gone(t, pidOf(t, i))
	// A saved session stays a read-only view for its remaining subscriber and
	// leaves the running list; it is not closed.
	require.That(t, !hasEvent(a.events, proto.EventSessionClosed) && a.snapshot(i.Session).Meta.Phase == proto.PhaseCold,
		"closing Pi of a watched saved session dropped its view")
	live := callResult[proto.SessionsLive](a, proto.MethodSessionsLive, nil)
	require.Thatf(t, len(live.Sessions) == 0, "stopped session still listed as running: %+v", live)
	a.call(proto.MethodSessionUnsubscribe, ref, nil)
	a.fails(proto.CodeNotFound, proto.MethodSessionSubscribe, ref)
}
func hasEvent(es []proto.Frame, name string) bool {
	return slices.ContainsFunc(es, func(e proto.Frame) bool { return e.Event == name })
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

func TestFileRenameDuringPiStartup(t *testing.T) {
	t.Parallel()
	// Hold the resumed Pi before its first reply, without racing a timer.
	fake := fixtureScript(t, fakeRPCScript)
	bin := filepath.Join(t.TempDir(), "pi")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nwhile [ -e \"$MOGU_TEST_DIR/gate\" ]; do sleep .01; done\nexec "+shellQuote(fake)+" \"$@\"\n"), 0700))
	f := setupPi(t, 0, bin)
	a, b := f.connect(t), f.connect(t)
	// A settled turn verifies the native settings, so commands can resume Pi
	// without a pending submit independently fencing the rename.
	i := appliedPiSession(t, a)
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	ref := proto.SessionRef{Session: opened.Session.Session}
	before, err := os.ReadFile(i.File)
	require.NoError(t, err)
	gate := filepath.Join(f.root, "gate")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	t.Cleanup(func() { _ = os.Remove(gate) })
	start := a.send(proto.MethodSessionCommands, ref)
	b.until(ref.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseStarting })
	rename := proto.SessionsRenameParams{File: i.File, Name: "new name"}
	b.call(proto.MethodSessionsRename, rename, nil)
	require.That(t, b.snapshot(ref.Session).Meta.Name == rename.Name, "alias missing during startup")
	after, err := os.ReadFile(i.File)
	require.NoError(t, err)
	require.That(t, string(after) == string(before), "rename appended to the file during startup")

	require.NoError(t, os.Remove(gate))
	a.mustWait(start, nil)
	require.That(t, a.snapshot(ref.Session).Meta.Name == rename.Name, "startup lost alias")
	rename.Name = "live alias"
	b.call(proto.MethodSessionsRename, rename, nil)
	require.That(t, commands(t, f.root, "set_session_name") == 0 && a.snapshot(ref.Session).Meta.Name == rename.Name, "live alias reached Pi")
}

func TestColdOpenMutationAndMethodsWithoutSessionLocks(t *testing.T) {
	t.Parallel()
	f := setup(t, 0)
	blockOldSessionLocks(t, f.root)
	a := f.connect(t)
	i := a.create()
	p := pidOf(t, i)
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	gone(t, p)
	before := starts(t, f.root)
	var opened, again proto.SessionOpened
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}, &opened)
	a.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}, &again)
	ref := proto.SessionRef{Session: opened.Session.Session}
	cold := a.snapshot(ref.Session)
	require.That(t, again.Session.Session == ref.Session && cold.Meta.Phase == proto.PhaseCold && len(cold.Items) != 0 && before == starts(t, f.root),
		"opening history spawned Pi or lost its transcript")
	require.That(t, !cold.Meta.ReadOnly && !opened.Session.ReadOnly, cold.Meta)
	// session.models can serve a cold catalog; a routed turn opens Pi.
	a.waitPiTurn(a.turn(opened.Session, "resume"))
	live := a.snapshot(ref.Session).Meta
	require.That(t, !live.ReadOnly && live.Phase == proto.PhaseLive, live)
	input := a.secondPiInput(live.SessionInfo, "use the new settings")
	a.waitPiTurn(callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, input))
	a.call(proto.MethodSessionCommands, ref, nil)
	a.call(proto.MethodSessionCompact, proto.CompactParams{Session: ref.Session}, nil)
	a.call(proto.MethodSessionAbort, ref, nil)
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "new name"}, nil)
	snap := a.snapshot(ref.Session)
	require.That(t, snap.Meta.Name == "new name" && snap.Meta.Model.ID == "fixture-second" && snap.Meta.Thinking == "high", snap.Meta)
	list := callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root})
	require.That(t, len(list.Sessions) == 1 && list.Sessions[0].Session == ref.Session, list)
	dirs := callResult[proto.DirsResult](a, proto.MethodSessionsDirs, proto.DirsParams{})
	require.That(t, slices.Equal(dirs.Dirs, []string{f.root}), dirs)
	a.call(proto.MethodFSDirs, proto.FSDirsParams{Path: "~/"}, nil)
	for _, q := range []proto.FSFilesParams{
		{Session: ref.Session, Query: "wire.jsonl", Limit: 1},
		{Cwd: f.root, Query: "wire.jsonl", Limit: 1}, // a draft: by cwd, no session
	} {
		files := callResult[proto.FSFilesResult](a, proto.MethodFSFiles, q)
		require.That(t, slices.Equal(files.Files, []string{"wire.jsonl"}), files)
	}
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: ref.Session}, nil)
	link := filepath.Join(filepath.Dir(i.File), "link.jsonl")
	require.NoError(t, os.Symlink(i.File, link))
	a.fails(proto.CodeBadRequest, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: link})
	a.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: i.File, Name: "offline"}, nil)
	raw, err := os.ReadFile(i.File)
	require.That(t, err == nil && !strings.Contains(string(raw), "offline"), "offline rename reached native history")
	list = callResult[proto.SessionsListResult](a, proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root})
	require.That(t, len(list.Sessions) == 1 && list.Sessions[0].Name == "offline", list)
	a.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: i.File}, nil)
	_, err = os.Stat(i.File)
	require.That(t, os.IsNotExist(err), "file not deleted")
}
func starts(t *testing.T, root string) int {
	b, err := os.ReadFile(filepath.Join(root, "wire.jsonl"))
	require.NoError(t, err)
	return strings.Count(string(b), `"kind": "start"`)
}
func TestIdleAndShutdown(t *testing.T) {
	t.Parallel()
	f := setup(t, 250*time.Millisecond)
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	live := a.snapshot(i.Session)
	require.That(t, live.Meta.Phase == proto.PhaseLive && len(live.Items) > 0, live.Meta)
	// Even repeated snapshot reads must not extend the writer's idle period.
	cold := a.until(i.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
	require.That(t, cold.Meta.LogicalID == live.Meta.LogicalID && stringify(cold.Items) == stringify(live.Items), cold)
	require.That(t, len(liveList(b)) == 0, "idle writer still listed")
	gone(t, pidOf(t, i))
	// The subscribed view survives the writer, but not its last unsubscribe.
	a.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: i.Session}, nil)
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
	t.Parallel()
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	a.snapshot(i.Session)
	f.control(t, i, `{"type":"extension_ui_request","id":"timed","method":"input","timeout":60}`)
	var token string
	for {
		p := readWireEvent[proto.Patch](a, proto.EventSessionPatch)
		if p.Meta == nil {
			continue
		}
		if len(p.Meta.Dialogs) > 0 {
			token = p.Meta.Dialogs[0].ID
		} else if token != "" {
			break
		}
	}
	a.fails(proto.CodeNotFound, proto.MethodSessionDialog, proto.DialogResponse{Session: i.Session, Dialog: token, Cancelled: true})
}
