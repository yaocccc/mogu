//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Codex Fast mode (pi-goui hostui instance_mode.go): one desired level per
// daemon, restored on each writer, saved by one writer.

func setupCodex(t *testing.T, cfg map[string]any) fixture {
	t.Helper()
	t.Setenv("MOGU_TEST_FAST", "persistent")
	f := setup(t, 0)
	f.codex(t, cfg)
	return f
}

// restart replaces the server with a new one on the same directories.
func (f fixture) restart(t *testing.T) fixture {
	t.Helper()
	f.s.Close()
	return f.serve(t, daemon.Config{Token: "secret", Cwd: f.root, BackendConfigs: daemon.FixturePiBackend(f.agent, fixtureScript(t, fakeRPCScript))})
}

func (f fixture) codex(t *testing.T, cfg map[string]any) {
	t.Helper()
	writeJSON(t, filepath.Join(f.root, "codex.json"), cfg)
}

// Fresh writers use the child PID as NativeID. Reopened sessions retain
// their original ID, so compare across all children (empty i) on reopen.
func codexCalls(t *testing.T, f fixture, i proto.SessionInfo) []string {
	t.Helper()
	var out []string
	for _, row := range edgeRows(t, filepath.Join(f.root, "wire.jsonl")) {
		cmd, _ := row["command"].(map[string]any)
		message, _ := cmd["message"].(string)
		raw, ok := strings.CutPrefix(message, "/pi-ui-rpc ")
		if !ok || cmd["type"] != "prompt" || i.Session != "" && int(row["pid"].(float64)) != pidOf(t, i) {
			continue
		}
		var req struct {
			Method string
			Params struct{ Level string }
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &req))
		if method, ok := strings.CutPrefix(req.Method, "codex-fast."); ok {
			out = append(out, method+" "+req.Params.Level)
		}
	}
	return out
}

func savedLevel(t *testing.T, f fixture) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.agent, "codex-fast.json"))
	if os.IsNotExist(err) {
		return ""
	}
	var v struct{ Level string }
	require.Thatf(t, err == nil && json.Unmarshal(raw, &v) == nil, "codex-fast.json: %v %s", err, raw)
	return v.Level
}

func (w *wire) fastState() proto.SpeedState {
	w.t.Helper()
	states := callResult[[]proto.SpeedState](w, proto.MethodSpeedList, nil)
	require.That(w.t, len(states) == 1 && states[0].BackendID == "pi", states)
	return states[0]
}

func (w *wire) fastChanged(level string) {
	w.t.Helper()
	for {
		for _, e := range w.events {
			var st proto.SpeedState
			if e.Event == proto.EventSpeedChanged && json.Unmarshal(e.Data, &st) == nil && st.Level == level {
				return
			}
		}
		w.read()
	}
}

func fastIs(level string) func(proto.Snapshot) bool {
	return func(s proto.Snapshot) bool { return s.Meta.Speed == level }
}

func (w *wire) createFastWriter() proto.SessionInfo {
	w.t.Helper()
	i := w.create()
	w.until(i.Session, 2*time.Second, fastIs("fast"))
	return i
}

func TestFastStartupDefaultAndSharedLevel(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	writeJSON(t, filepath.Join(f.agent, "codex-fast.json"), map[string]any{"fast": true}) // Pi's boolean setting
	f = f.restart(t)                                                                      // read at daemon start
	a, b := f.connect(t), f.connect(t)
	initial := b.fastState()
	require.Thatf(t, initial.Level == "fast" && initial.BackendID == "pi" && initial.Revision > 0, "startup default: %+v", initial)
	i, j := a.create(), a.create()
	for _, s := range []proto.SessionInfo{i, j} {
		a.until(s.Session, 2*time.Second, fastIs("fast"))
		// A saved default is restored in memory, never written again.
		calls := codexCalls(t, f, s)
		require.Thatf(t, slices.Equal(calls, []string{"get ", "apply fast"}), "start calls: %v", calls)
	}
	st := callResult[proto.SpeedState](a, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "ultrafast"})
	require.Thatf(t, st.Level == "ultrafast" && savedLevel(t, f) == "ultrafast", "set: %+v or unexpected saved level", st)
	b.fastChanged("ultrafast")
	for _, s := range []proto.SessionInfo{i, j} {
		b.until(s.Session, 2*time.Second, fastIs("ultrafast"))
	}
	// One writer saves, the other restores the level in memory only.
	all := append(codexCalls(t, f, i), codexCalls(t, f, j)...)
	require.Thatf(t, countCalls(all, "set ultrafast") == 1 && slices.Contains(all, "apply ultrafast"), "set/apply split: %v", all)
	a.fails(proto.CodeBadRequest, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "warp"})
	a.turn(i, "fixture")
}

// pi-goui choose: without a writer the level only changes in memory; the
// next writer saves it, later ones restore it.
func TestFastChosenWithoutWriterIsSavedByNextWriter(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil)
	st := callResult[proto.SpeedState](a, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "fast"})
	require.Thatf(t, st.Level == "fast" && savedLevel(t, f) == "", "choose: %+v or unexpected saved level", st)
	b.fastChanged("fast")
	_, err := os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, os.IsNotExist(err), "choosing a mode started Pi")
	calls := codexCalls(t, f, a.createFastWriter())
	require.Thatf(t, slices.Equal(calls, []string{"get ", "set fast"}) && savedLevel(t, f) == "fast", "first writer: %v", calls)
	calls = codexCalls(t, f, a.createFastWriter())
	require.Thatf(t, slices.Equal(calls, []string{"get ", "apply fast"}), "second writer saved again: %v", calls)
}

// A Pi without the capability runs normally and shows no mode.
func TestFastCapabilityMissingOrAbsent(t *testing.T) {
	for _, mode := range []string{"missing", "absent"} {
		t.Run(mode, func(t *testing.T) {
			f := setupCodex(t, map[string]any{"mode": mode})
			a := f.connect(t)
			i := a.create()
			s := a.snapshot(i.Session)
			require.Thatf(t, s.Meta.Speed == "" && s.Meta.Error == "", "meta: %+v", s.Meta)
			a.turn(i, "fixture")
			// No writer can save it: the level is only chosen.
			st := callResult[proto.SpeedState](a, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "ultrafast"})
			require.Thatf(t, st.Level == "ultrafast" && savedLevel(t, f) == "", "set: %+v", st)
			want := []string{"get "}
			if mode == "absent" {
				want = nil
			}
			calls := codexCalls(t, f, i)
			require.Thatf(t, slices.Equal(calls, want), "calls on a writer without the capability: %v", calls)
		})
	}
}

func promptSent(t *testing.T, f fixture, text string) bool {
	t.Helper()
	return slices.ContainsFunc(wireCommands(t, f.root, "prompt"), func(cmd map[string]any) bool {
		return cmd["message"] == text
	})
}

// A capability that cannot restore the level (older codex-fast without apply)
// keeps the writer usable but never sends a prompt at a stale level; the
// preparation is retried before each prompt.
func TestFastRestoreFailureBlocksPromptsOnly(t *testing.T) {
	f := setupCodex(t, map[string]any{"mode": "noapply"})
	a := f.connect(t)
	i := a.create()
	s := a.snapshot(i.Session)
	require.Thatf(t, s.Meta.Phase == proto.PhaseLive && s.Meta.Speed == "", "writer: %+v", s.Meta)
	blocked := submitParams(i, "blocked")
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, blocked)
	require.That(t, op.OperationID == blocked.OperationID && op.State == "failed" && op.Reason == "preparation_failed" && !promptSent(t, f, blocked.Text), op)
	calls := codexCalls(t, f, i)
	require.That(t, countCalls(calls, "apply normal") == 2, "missing restore attempt at startup or submit", calls)
	models := callResult[proto.ModelsResult](a, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	require.That(t, len(models.Routes) == 2 && models.Current.ID == "fixture-model", models)
	f.codex(t, map[string]any{"mode": "normal"})
	op = a.turn(i, "retried")
	require.That(t, promptSent(t, f, "retried") && a.snapshot(i.Session).Meta.Speed == "normal", "preparation not retried before the prompt")

	// Direct commands require a confirmed route. Reopen the settled session
	// with restore broken again so only fast preparation can block them.
	a.waitCompleted(t, &op, op.OperationID, 5*time.Second, "retried turn settled")
	a.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	gone(t, pidOf(t, i))
	f.codex(t, map[string]any{"mode": "noapply"})
	i = callResult[proto.SessionOpened](a, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID}).Session
	before := countCalls(codexCalls(t, f, proto.SessionInfo{}), "apply normal")
	commands := callResult[proto.CommandsResult](a, proto.MethodSessionCommands, proto.SessionRef{Session: i.Session})
	require.That(t, len(commands.Commands) == 1 && commands.Commands[0].Name == "pi-ui-rpc", commands)
	calls = codexCalls(t, f, proto.SessionInfo{})
	require.That(t, countCalls(calls, "apply normal") > before, "missing restore attempt on reopen", calls)
	s = a.snapshot(i.Session)
	require.Thatf(t, s.Meta.Phase == proto.PhaseLive && s.Meta.Speed == "", "reopened writer: %+v", s.Meta)
}

// A failed save does not block the writer: it runs at the chosen level and
// the next writer tries to save again (pi-goui Prepare).
func TestFastFailedSaveLeavesItToNextWriter(t *testing.T) {
	f := setupCodex(t, map[string]any{"mode": "readonly"})
	a := f.connect(t)
	a.call(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "fast"}, nil)
	calls := codexCalls(t, f, a.createFastWriter())
	require.Thatf(t, slices.Equal(calls, []string{"get ", "set fast", "apply fast"}) && savedLevel(t, f) == "", "failed save: %v", calls)
	f.codex(t, map[string]any{"mode": "normal"})
	calls = codexCalls(t, f, a.create())
	require.Thatf(t, slices.Equal(calls, []string{"get ", "set fast"}) && savedLevel(t, f) == "fast", "next writer: %v", calls)
	// An explicit save that the capability rejects is reported, not chosen.
	f.codex(t, map[string]any{"mode": "readonly"})
	e := a.wait(a.send(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "ultrafast"}), nil)
	require.Thatf(t, e != nil && e.Code == proto.CodeBackend && strings.Contains(e.Message, "Save Codex mode failed") && a.fastState().Level == "fast", "rejected save: %+v", e)
}

// A save whose outcome is unknown is never sent again automatically.
func TestFastUnknownSaveNotRetried(t *testing.T) {
	defer daemon.SetFastTimeout(300 * time.Millisecond)()
	f := setupCodex(t, map[string]any{"hang": []string{"codex-fast.set"}})
	a := f.connect(t)
	a.call(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "fast"}, nil)
	i, j := a.createFastWriter(), a.createFastWriter()
	all := append(codexCalls(t, f, i), codexCalls(t, f, j)...)
	require.Thatf(t, countCalls(all, "set fast") == 1, "save repeated: %v", all)
	e := a.wait(a.send(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "normal"}), nil)
	require.Thatf(t, e != nil && e.Code == proto.CodeUnknown, "unknown outcome reported as %+v", e)
}

// codex.settings-saved (e.g. /codex-fast inside one Pi) becomes the daemon's
// level and the other writers restore it.
func TestFastSavedFactSharedWithOtherWriters(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	a := f.connect(t)
	i, j := a.create(), a.create()
	a.until(j.Session, 2*time.Second, fastIs("normal"))
	fact, _ := json.Marshal(map[string]any{"name": "codex.settings-saved", "data": map[string]string{"level": "ultrafast"}})
	line, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "method": "notify", "message": "pi-goui:event:v1:" + string(fact)})
	f.control(t, i, string(line))
	a.fastChanged("ultrafast")
	a.until(j.Session, 2*time.Second, fastIs("ultrafast"))
	calls := codexCalls(t, f, j)
	require.Thatf(t, slices.Contains(calls, "apply ultrafast") && !slices.Contains(calls, "set ultrafast"), "other writer: %v", calls)
}

// An unreadable startup default never invents a level; fixing it recovers.
func TestFastUnknownStartupDefault(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	writeJSON(t, filepath.Join(f.agent, "codex-fast.json"), map[string]any{"level": "future"})
	f = f.restart(t)
	a := f.connect(t)
	st := a.fastState()
	require.Thatf(t, st.Level == "" && st.BackendID == "pi" && st.Revision > 0, "invented: %+v", st)
	err := a.wait(a.send(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "fast"}), nil)
	require.That(t, err != nil && err.Code == proto.CodeBackend && strings.Contains(err.Message, "startup default"), err)
	i := a.create()
	blocked := submitParams(i, "blocked")
	op := callResult[proto.OperationStatus](a, proto.MethodSessionSubmit, blocked)
	require.That(t, op.OperationID == blocked.OperationID && op.State == "failed" && op.Reason == "preparation_failed" && !promptSent(t, f, blocked.Text), op)
	writeJSON(t, filepath.Join(f.agent, "codex-fast.json"), map[string]any{"level": "fast"})
	a.turn(i, "fixture")
	require.That(t, promptSent(t, f, "fixture") && a.fastState().Level == "fast" && a.snapshot(i.Session).Meta.Speed == "fast", "fixed default not adopted")
}

// session.models also reports the enabledModels subset (pi-goui default list).
func TestSessionModelsScoped(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	m := callResult[proto.ModelsResult](a, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	require.Thatf(t, len(m.Routes) == 2 && len(m.Models) == 2 && m.Scoped == nil, "unscoped: %+v", m)
	writeJSON(t, filepath.Join(f.agent, "settings.json"), map[string]any{"enabledModels": []string{"test/*second:high"}})
	a.call(proto.MethodSessionModels, proto.SessionRef{Session: i.Session}, &m)
	require.Thatf(t, len(m.Routes) == 1 && m.Routes[0].Model == "fixture-second" && len(m.Models) == 2 && len(m.Scoped) == 1 && m.Scoped[0] == (view.ModelInfo{ID: "fixture-second", Name: "fixture-second", Provider: "test", ContextWindow: 200000}), "scoped: %+v", m)
}

func countCalls(calls []string, call string) int {
	n := 0
	for _, c := range calls {
		if c == call {
			n++
		}
	}
	return n
}

// Wait for the child to park a specific save before mutating memory or
// disk. Release it even on an assertion failure; later saves run normally.
func (f fixture) waitForSave(t *testing.T) func() {
	t.Helper()
	var child proto.SessionInfo
	waitFor(t, 3*time.Second, "native pre-commit gate", func() bool {
		for _, row := range edgeRows(t, filepath.Join(f.root, "wire.jsonl")) {
			if row["kind"] == "speed_before_save" {
				child.NativeID = strconv.Itoa(int(row["pid"].(float64)))
				return true
			}
		}
		return false
	})
	release := sync.OnceFunc(func() {
		f.codex(t, map[string]any{})
		f.control(t, child, `{"type":"fixture_commit_speed"}`)
	})
	t.Cleanup(release)
	return func() {
		t.Helper()
		_, err := os.Stat(filepath.Join(f.agent, "codex-fast.json"))
		require.That(t, os.IsNotExist(err), "save reached disk before release", err)
		release()
	}
}

// Two clients set the level at once while the first save is in flight: one
// save reaches the disk, the other request fails with busy, and the daemon,
// the file, the live writer and a restarted daemon all agree.
func TestFastConcurrentSetsSaveOneAtATime(t *testing.T) {
	f := setupCodex(t, map[string]any{"holdSave": true})
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	a.until(i.Session, 2*time.Second, fastIs("normal"))
	id := a.send(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "fast"})
	release := f.waitForSave(t)
	b.fails(proto.CodeBusy, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "ultrafast"})
	require.That(t, b.fastState().Level == "normal", "daemon published the save before release")
	release()
	var st proto.SpeedState
	a.mustWait(id, &st)
	require.That(t, st.Level == "fast" && savedLevel(t, f) == st.Level && b.fastState().Level == st.Level, st)
	a.until(i.Session, 2*time.Second, fastIs("fast"))
	all := codexCalls(t, f, proto.SessionInfo{})
	require.That(t, slices.Equal(all, []string{"get ", "apply normal", "set fast"}), all)

	// The slot is free again. Restart at a non-default level to prove a disk read.
	for _, level := range []string{"normal", "ultrafast"} {
		st = callResult[proto.SpeedState](b, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: level})
		require.Thatf(t, st.Level == level && savedLevel(t, f) == level, "later set: %+v or unexpected saved level", st)
		a.until(i.Session, 2*time.Second, fastIs(level))
	}
	f = f.restart(t)
	st = f.connect(t).fastState()
	require.Thatf(t, st.Level == "ultrafast", "restart read %+v", st)
}

// A level chosen without a writer is saved by exactly one of several writers
// that start together; the others only restore it, and a speed.set meanwhile
// reports busy instead of racing the save.
func TestFastPendingLevelSavedOnceByConcurrentWriters(t *testing.T) {
	f := setupCodex(t, map[string]any{"holdSave": true})
	a, b := f.connect(t), f.connect(t)
	a.call(proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "fast"}, nil) // no writer: chosen only
	first, second := a.piDraft(), b.piDraft()
	na := a.send(proto.MethodSessionNew, first)
	release := f.waitForSave(t)
	j := callResult[proto.SessionOpened](b, proto.MethodSessionNew, second).Session
	b.until(j.Session, 3*time.Second, fastIs("fast"))
	calls := codexCalls(t, f, j)
	require.That(t, slices.Equal(calls, []string{"get ", "apply fast"}), calls)
	b.fails(proto.CodeBusy, proto.MethodSpeedSet, proto.SpeedSetParams{BackendID: "pi", Level: "ultrafast"})
	release()

	var opened proto.SessionOpened
	a.mustWait(na, &opened)
	i := opened.Session
	require.That(t, pidOf(t, i) != pidOf(t, j), i.NativeID, j.NativeID)
	a.until(i.Session, 3*time.Second, fastIs("fast"))
	b.until(j.Session, 3*time.Second, fastIs("fast"))
	calls = codexCalls(t, f, i)
	require.That(t, slices.Equal(calls, []string{"get ", "set fast"}), calls)
	all := codexCalls(t, f, proto.SessionInfo{})
	require.Thatf(t, slices.Equal(all, []string{"get ", "set fast", "get ", "apply fast"}) && savedLevel(t, f) == "fast", "calls %v, expected saved fast level", all)
	// Nothing is pending any more: a third writer only restores.
	calls = codexCalls(t, f, a.createFastWriter())
	require.Thatf(t, slices.Equal(calls, []string{"get ", "apply fast"}), "third writer: %v", calls)
}
